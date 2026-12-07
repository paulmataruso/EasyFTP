// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authnstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// acctRevokedByUser is the revoke reason of a user signing out their own sessions.
const acctRevokedByUser = "revoked_by_user"

// acctProtocolOrder is the stable display order of protocols.
var acctProtocolOrder = []string{"sftp", "ftps", "ftp", "webdav"}

func acctValidProtocol(p string) bool {
	for _, x := range acctProtocolOrder {
		if x == p {
			return true
		}
	}
	return false
}

// acctPG converts a generated uuid to the store type.
func acctPG(u gen.Uuid) pgtype.UUID { return pgtype.UUID{Bytes: u, Valid: true} }

// acctProtocolSettings is the global `protocols` settings section.
type acctProtocolSettings struct {
	enabled     map[string]bool
	port        map[string]int
	fingerprint string
	webdavURL   string
}

// acctGlobalProtocols loads the `protocols` section. Defaults when the section or
// a key is missing: SFTP, FTPS and WebDAV on, plain FTP off (D4).
func (c *core) acctGlobalProtocols(ctx context.Context) (acctProtocolSettings, error) {
	ps := acctProtocolSettings{
		enabled: map[string]bool{"sftp": true, "ftps": true, "ftp": false, "webdav": true},
		port:    map[string]int{},
	}
	row, err := c.q.GetSettingsSection(ctx, "protocols")
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ps, nil
		}
		return ps, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(row.Value, &doc); err != nil {
		return ps, nil // an unreadable document falls back to the defaults
	}
	for _, k := range acctProtocolOrder {
		var v struct {
			Enabled            *bool  `json:"enabled"`
			Port               int    `json:"port"`
			HostKeyFingerprint string `json:"host_key_fingerprint"`
			URL                string `json:"url"`
		}
		raw, ok := doc[k]
		if !ok || json.Unmarshal(raw, &v) != nil {
			continue
		}
		if v.Enabled != nil {
			ps.enabled[k] = *v.Enabled
		}
		if v.Port > 0 {
			ps.port[k] = v.Port
		}
		if k == "sftp" {
			ps.fingerprint = v.HostKeyFingerprint
		}
		if k == "webdav" {
			ps.webdavURL = v.URL
		}
	}
	return ps, nil
}

// acctProtocolsAvailable is the protocols a user may use: the user's
// allowed_protocols, intersected with the client's (for client users) and with
// the globally enabled protocols. Web is always allowed and never listed.
func (c *core) acctProtocolsAvailable(ctx context.Context, userProtocols []string, clientID pgtype.UUID) ([]gen.Protocol, error) {
	gs, err := c.acctGlobalProtocols(ctx)
	if err != nil {
		return nil, err
	}
	return c.acctProtocolsAvailableWith(ctx, gs, userProtocols, clientID)
}

func (c *core) acctProtocolsAvailableWith(ctx context.Context, gs acctProtocolSettings, userProtocols []string, clientID pgtype.UUID) ([]gen.Protocol, error) {
	allowed := map[string]bool{}
	for _, p := range userProtocols {
		allowed[p] = true
	}
	if clientID.Valid {
		cl, err := c.q.GetClient(ctx, clientID)
		if err != nil {
			return nil, err
		}
		cp := map[string]bool{}
		for _, p := range cl.AllowedProtocols {
			cp[p] = true
		}
		for p := range allowed {
			if !cp[p] {
				delete(allowed, p)
			}
		}
	}
	out := []gen.Protocol{}
	for _, p := range acctProtocolOrder {
		if allowed[p] && gs.enabled[p] {
			out = append(out, gen.Protocol(p))
		}
	}
	return out, nil
}

// ------------------------------------------------------------------ profile

// UpdateProfile implements PATCH /account/profile.
func (s *Server) UpdateProfile(ctx context.Context, req gen.UpdateProfileRequestObject) (gen.UpdateProfileResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	var name pgtype.Text
	var theme string
	var fields []string
	if req.Body.DisplayName != nil {
		n := strings.TrimSpace(*req.Body.DisplayName)
		if n == "" || len([]rune(n)) > 200 {
			return nil, validation("display_name", "invalid", "Enter a name up to 200 characters")
		}
		name = pgtype.Text{String: n, Valid: true}
		fields = append(fields, "display_name")
	}
	if req.Body.Preferences != nil && req.Body.Preferences.Theme != nil {
		if !req.Body.Preferences.Theme.Valid() {
			return nil, validation("preferences.theme", "invalid", "Choose light, dark or system")
		}
		theme = string(*req.Body.Preferences.Theme)
		fields = append(fields, "theme")
	}
	if len(fields) == 0 {
		return nil, validation("body", "empty", "Provide display_name or preferences")
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	clientID := s.clientIDOf(ctx, p.User.ID)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if name.Valid {
			if _, err := q.UpdateUser(ctx, sqlc.UpdateUserParams{ID: uid, DisplayName: name}); err != nil {
				return err
			}
		}
		if theme != "" {
			if err := q.SetUserTheme(ctx, sqlc.SetUserThemeParams{ID: uid, ThemePreference: theme}); err != nil {
				return err
			}
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.updated", audit.OutcomeSuccess,
			auditlog.Object("user", p.User.ID, p.User.Username), auditlog.Client(clientID), auditlog.Meta("fields", fields)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	if name.Valid {
		s.prop.UserChanged(p.User.ID) // the display name is part of the protocol account
	}
	info, err := s.sessionInfo(ctx, p.User, p.Session)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateProfile200JSONResponse(info.User), nil
}

// ----------------------------------------------------------------- sessions

// acctDescribeUA reduces a user agent to "Browser on OS".
func acctDescribeUA(ua string) string {
	if ua == "" {
		return "Unknown browser"
	}
	browser := "Browser"
	for _, b := range []struct{ token, name string }{
		{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"}, {"CriOS/", "Chrome"},
		{"Safari/", "Safari"}, {"curl/", "curl"},
	} {
		if strings.Contains(ua, b.token) {
			browser = b.name
			break
		}
	}
	osName := ""
	for _, o := range []struct{ token, name string }{
		{"Windows", "Windows"}, {"Android", "Android"}, {"iPhone", "iOS"}, {"iPad", "iOS"},
		{"Mac OS X", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	} {
		if strings.Contains(ua, o.token) {
			osName = o.name
			break
		}
	}
	if osName == "" {
		return browser
	}
	return browser + " on " + osName
}

func acctHostOnly(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

// acctProtocolChannel maps an SFTPGo protocol name to the API channel.
func acctProtocolChannel(p string, ftpEnabled bool) gen.Channel {
	switch strings.ToUpper(p) {
	case "SFTP", "SCP", "SSH":
		return gen.ChannelSftp
	case "DAV", "WEBDAV":
		return gen.ChannelWebdav
	case "FTP":
		if ftpEnabled {
			return gen.ChannelFtp
		}
		return gen.ChannelFtps
	}
	return gen.ChannelSystem
}

// acctOwnConnections lists the user's live protocol connections (best effort).
func (s *Server) acctOwnConnections(ctx context.Context, username string) []gen.AccountSession {
	if s.d.SFTPGo == nil {
		return nil
	}
	conns, err := s.d.SFTPGo.ListConnections(ctx)
	if err != nil {
		s.logger().Warn("list protocol connections failed", "err", err)
		return nil
	}
	ftp := false
	if gs, err := s.acctGlobalProtocols(ctx); err == nil {
		ftp = gs.enabled["ftp"]
	}
	var out []gen.AccountSession
	for _, cn := range conns {
		if !strings.EqualFold(cn.Username, username) {
			continue
		}
		it := gen.AccountSession{
			Id: cn.ConnectionID, Channel: acctProtocolChannel(cn.Protocol, ftp),
			StartedAt: time.UnixMilli(cn.ConnectionTime).UTC(), LastActiveAt: time.UnixMilli(cn.LastActivity).UTC(),
		}
		if cn.LastActivity == 0 {
			it.LastActiveAt = it.StartedAt
		}
		if cn.ClientVersion != "" {
			it.ClientDescription = ptr(cn.ClientVersion)
		}
		if cn.RemoteAddress != "" {
			it.Ip = ptr(acctHostOnly(cn.RemoteAddress))
		}
		out = append(out, it)
	}
	return out
}

// ListAccountSessions implements GET /account/sessions.
func (s *Server) ListAccountSessions(ctx context.Context, _ gen.ListAccountSessionsRequestObject) (gen.ListAccountSessionsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	rows, err := s.q.ListSessionsForUser(ctx, uid)
	if err != nil {
		return nil, mapErr(err)
	}
	items := []gen.AccountSession{}
	for _, r := range rows {
		id := ids.String(r.ID)
		it := gen.AccountSession{
			Id: id, Channel: gen.ChannelWeb, ClientDescription: ptr(acctDescribeUA(r.UserAgent.String)),
			StartedAt: r.CreatedAt.Time.UTC(), LastActiveAt: r.LastSeenAt.Time.UTC(), Current: id == p.Session.ID,
		}
		if r.Ip != nil {
			it.Ip = ptr(r.Ip.String())
		}
		items = append(items, it)
	}
	items = append(items, s.acctOwnConnections(ctx, p.User.Username)...)
	return gen.ListAccountSessions200JSONResponse{Items: items}, nil
}

// RevokeOtherSessions implements DELETE /account/sessions.
func (s *Server) RevokeOtherSessions(ctx context.Context, _ gen.RevokeOtherSessionsRequestObject) (gen.RevokeOtherSessionsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	clientID := s.clientIDOf(ctx, p.User.ID)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		n, err := authnstore.NewSessions(tx).RevokeAllForUser(ctx, p.User.ID, acctRevokedByUser, s.now(), p.Session.ID)
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.session.revoked", audit.OutcomeSuccess,
			auditlog.Client(clientID), auditlog.Object("user", p.User.ID, p.User.Username), auditlog.Meta("session_count", n)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	if s.d.SFTPGo != nil {
		if _, err := s.d.SFTPGo.CloseUserConnections(ctx, p.User.Username); err != nil {
			s.logger().Warn("close protocol connections failed", "err", err)
		}
	}
	return gen.RevokeOtherSessions204Response{}, nil
}

// RevokeAccountSession implements DELETE /account/sessions/{session_id}: own
// web sessions, or one of the caller's live protocol connections.
func (s *Server) RevokeAccountSession(ctx context.Context, req gen.RevokeAccountSessionRequestObject) (gen.RevokeAccountSessionResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	clientID := s.clientIDOf(ctx, p.User.ID)
	web := false
	var sid pgtype.UUID
	if id, perr := ids.Parse(req.SessionId); perr == nil {
		if row, gerr := s.q.GetSessionForUser(ctx, sqlc.GetSessionForUserParams{ID: id, UserID: uid}); gerr == nil && !row.RevokedAt.Valid {
			web, sid = true, id
		}
	}
	protocol := false
	if !web {
		for _, c := range s.acctOwnConnections(ctx, p.User.Username) {
			if c.Id == req.SessionId {
				protocol = true
			}
		}
		if !protocol {
			return nil, errNotFound()
		}
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if web {
			n, err := store.Queries(tx).RevokeSession(ctx, sqlc.RevokeSessionParams{
				ID: sid, UserID: uid, Reason: pgtype.Text{String: acctRevokedByUser, Valid: true}})
			if err != nil {
				return err
			}
			if n == 0 {
				return store.ErrNotFound
			}
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.session.revoked", audit.OutcomeSuccess,
			auditlog.Client(clientID), auditlog.Object("user", p.User.ID, p.User.Username), auditlog.Meta("session_count", 1)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	if web && req.SessionId == p.Session.ID {
		s.reauth.drop(p.Session.ID)
	}
	if protocol && s.d.SFTPGo != nil {
		if err := s.d.SFTPGo.CloseConnection(ctx, req.SessionId); err != nil {
			s.logger().Warn("close protocol connection failed", "err", err)
		}
	}
	return gen.RevokeAccountSession204Response{}, nil
}

// ---------------------------------------------------------- connection info

// acctEndpoint is where clients reach the protocols.
type acctEndpoint struct {
	host                           string
	sftpPort, ftpsPort, ftpPort    int
	webdavURL, webURL, fingerprint string
}

func acctEnvInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return def
}

// acctEndpoint derives host and ports. The public host comes from the public
// URL; ports come from the `protocols` settings section when the operator set
// them, else from the same EASYFTP_* variables internal/platform/config reads
// (Deps carries only PublicURL, so the config values are not otherwise
// reachable from here).
func (c *core) acctEndpoint(gs acctProtocolSettings) acctEndpoint {
	e := acctEndpoint{webURL: strings.TrimRight(c.d.PublicURL, "/"), fingerprint: gs.fingerprint}
	if u, err := url.Parse(c.d.PublicURL); err == nil {
		e.host = u.Hostname()
	}
	e.sftpPort = acctEnvInt("EASYFTP_SFTP_PORT", 2222)
	e.ftpPort = acctEnvInt("EASYFTP_FTP_PORT", 21)
	e.ftpsPort = e.ftpPort
	if n := acctEnvInt("EASYFTP_FTPS_IMPLICIT_PORT", 0); n > 0 {
		e.ftpsPort = n
	}
	for k, dst := range map[string]*int{"sftp": &e.sftpPort, "ftps": &e.ftpsPort, "ftp": &e.ftpPort} {
		if n := gs.port[k]; n > 0 {
			*dst = n
		}
	}
	e.webdavURL = gs.webdavURL
	if e.webdavURL == "" && e.webURL != "" {
		e.webdavURL = e.webURL + "/dav/"
	}
	return e
}

// GetConnectionInfo implements GET /account/connection-info.
func (s *Server) GetConnectionInfo(ctx context.Context, _ gen.GetConnectionInfoRequestObject) (gen.GetConnectionInfoResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	u, err := s.q.GetUser(ctx, uid)
	if err != nil {
		return nil, mapErr(err)
	}
	gs, err := s.acctGlobalProtocols(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	avail, err := s.acctProtocolsAvailableWith(ctx, gs, u.AllowedProtocols, u.ClientID)
	if err != nil {
		return nil, mapErr(err)
	}
	on := map[string]bool{}
	for _, a := range avail {
		on[string(a)] = true
	}
	ep := s.acctEndpoint(gs)
	endpoint := func(proto string, port int) gen.ConnectionEndpoint {
		e := gen.ConnectionEndpoint{Enabled: on[proto]}
		if e.Enabled {
			if ep.host != "" {
				e.Host = ptr(ep.host)
			}
			e.Port = ptr(port)
		}
		return e
	}
	info := gen.ConnectionInfo{Username: u.Username, Sftp: endpoint("sftp", ep.sftpPort), Ftps: endpoint("ftps", ep.ftpsPort),
		Webdav: gen.ConnectionEndpoint{Enabled: on["webdav"]}}
	if ep.webURL != "" {
		info.WebUrl = ptr(ep.webURL)
	}
	if info.Sftp.Enabled && ep.fingerprint != "" {
		info.Sftp.HostKeyFingerprint = ptr(ep.fingerprint)
	}
	if info.Ftps.Enabled {
		info.Ftps.Encryption = ptr("explicit_tls_required")
		if os.Getenv("EASYFTP_FTPS_IMPLICIT_PORT") != "" && acctEnvInt("EASYFTP_FTPS_IMPLICIT_PORT", 0) == ep.ftpsPort {
			info.Ftps.Encryption = ptr("implicit_tls")
		}
	}
	if info.Webdav.Enabled && ep.webdavURL != "" {
		info.Webdav.Url = ptr(ep.webdavURL)
	}
	if on["ftp"] {
		f := endpoint("ftp", ep.ftpPort)
		info.Ftp = &f
	}
	for _, st := range []string{"published", "live"} {
		if b, err := s.q.GetBrandingState(ctx, st); err == nil {
			if b.SupportEmail.Valid && b.SupportEmail.String != "" {
				info.SupportEmail = ptr(b.SupportEmail.String)
			}
			if b.SupportPhone.Valid && b.SupportPhone.String != "" {
				info.SupportPhone = ptr(b.SupportPhone.String)
			}
			break
		}
	}
	return gen.GetConnectionInfo200JSONResponse(info), nil
}
