// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	sftpgoclient "github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// dashboardFS reports the filesystem that holds the data directory
// (EASYFTP_DATA_ROOT, default /data, falling back to /).
func dashboardFS() gen.FilesystemUsage {
	var st syscall.Statfs_t
	dir := os.Getenv("EASYFTP_DATA_ROOT")
	if dir == "" {
		dir = "/data"
	}
	if err := syscall.Statfs(dir, &st); err != nil {
		if err := syscall.Statfs("/", &st); err != nil {
			return gen.FilesystemUsage{}
		}
	}
	total := int64(st.Blocks) * int64(st.Bsize)
	free := int64(st.Bavail) * int64(st.Bsize)
	fu := gen.FilesystemUsage{TotalBytes: total, FreeBytes: free, UsedBytes: total - free}
	if total > 0 {
		fu.FreePercent = ptr(float32(float64(free) / float64(total) * 100))
	}
	return fu
}

// ------------------------------------------------------------- dashboard

func dashSeverity(l killswitch.Level) gen.Severity {
	if l == killswitch.Tripped {
		return gen.SeverityCritical
	}
	return gen.SeverityWarning
}

// GetDashboard implements GET /admin/dashboard.
func (s *Server) GetDashboard(ctx context.Context, _ gen.GetDashboardRequestObject) (gen.GetDashboardResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.grantsRequireAny(ctx, companyCaps...)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	d := gen.Dashboard{GeneratedAt: now, InsecureTransport: s.d.TLSMode == "http", Attention: []gen.AttentionItem{},
		RecentActivity: []gen.AuditEventSummary{}, Services: []gen.ServiceState{}, StorageByProject: []gen.StorageByProject{}}
	d.Sessions.ByChannel = map[string]int{}
	d.Storage = dashboardFS()

	// Services.
	svc := func(name string, st gen.ServiceStateState, detail string) {
		var dp *string
		if detail != "" {
			dp = &detail
		}
		d.Services = append(d.Services, gen.ServiceState{Name: name, State: st, Detail: dp})
	}
	svc("web", gen.ServiceStateStateOk, "")
	if err := s.d.DB.QueryRow(ctx, "SELECT 1").Scan(new(int)); err != nil {
		svc("database", gen.ServiceStateStateDown, "database unreachable")
	} else {
		svc("database", gen.ServiceStateStateOk, "")
	}
	if s.d.SFTPGo == nil {
		svc("sftpgo", gen.ServiceStateStateDisabled, "not configured")
	} else {
		hctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if err := s.d.SFTPGo.Healthz(hctx); err != nil {
			svc("sftpgo", gen.ServiceStateStateDown, "SFTPGo is not answering")
		} else {
			svc("sftpgo", gen.ServiceStateStateOk, "")
		}
		cancel()
	}
	var beat *time.Time
	if err := s.d.DB.QueryRow(ctx, "SELECT max(beat_at) FROM app.worker_heartbeats").Scan(&beat); err == nil {
		switch {
		case beat == nil:
			svc("worker", gen.ServiceStateStateDown, "no heartbeat yet")
		case now.Sub(*beat) > 2*time.Minute:
			svc("worker", gen.ServiceStateStateDown, "last heartbeat "+now.Sub(*beat).Round(time.Second).String()+" ago")
		default:
			svc("worker", gen.ServiceStateStateOk, "")
		}
	}

	// Counts and the email backlog.
	counts, err := s.q.GrantsAPIDashboardCounts(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	if mailOK, err := s.emailConfigured(ctx); err != nil {
		return nil, mapErr(err)
	} else if !mailOK {
		svc("smtp", gen.ServiceStateStateDisabled, "Email isn't set up")
	} else if counts.OutboxFailed > 0 {
		svc("smtp", gen.ServiceStateStateDegraded, fmt.Sprintf("%d emails failed, %d waiting", counts.OutboxFailed, counts.OutboxPending))
	} else if counts.OutboxPending > 0 {
		svc("smtp", gen.ServiceStateStateOk, fmt.Sprintf("%d emails waiting", counts.OutboxPending))
	} else {
		svc("smtp", gen.ServiceStateStateOk, "")
	}
	attn := func(kind gen.AttentionItemKind, sev gen.Severity, title, detail string) {
		it := gen.AttentionItem{Id: string(kind), Kind: kind, Severity: sev, Title: title, OccurredAt: now}
		if detail != "" {
			it.Detail = &detail
		}
		d.Attention = append(d.Attention, it)
	}
	if counts.UsersInvited > 0 {
		attn(gen.InvitationPending, gen.SeverityInfo, invitationsWaiting(counts.UsersInvited), "")
	}
	if d.InsecureTransport {
		attn(gen.InsecureTransport, gen.SeverityWarning, "The portal is served over plain HTTP", "")
	}
	if d.Storage.FreePercent != nil && *d.Storage.FreePercent < 10 {
		attn(gen.DiskLow, gen.SeverityWarning, "Disk space is running low", fmt.Sprintf("%.1f%% free", *d.Storage.FreePercent))
	}

	// Audit integrity (sections are filtered by capability).
	if authz.Can(subj, authz.CapAuditView) {
		st, err := s.auditStatus(ctx)
		if err != nil {
			return nil, mapErr(err)
		}
		d.Audit = st
		if st.State == gen.AuditStatusStateMismatch {
			attn(gen.AuditMismatch, gen.SeverityCritical, "The audit chain failed verification", "")
		}
		if st.OldestUnsealedAgeSeconds != nil && *st.OldestUnsealedAgeSeconds > 30 {
			attn(gen.SealerLag, gen.SeverityWarning, "Audit sealing is behind", fmt.Sprintf("oldest unsealed event is %d s old", *st.OldestUnsealedAgeSeconds))
		}
		rows, err := s.d.DB.Query(ctx, auditSelect+` WHERE e.category = 'security' OR e.outcome IN ('failure','denied')
			ORDER BY e.recorded_at DESC, e.id DESC LIMIT 10`)
		if err != nil {
			return nil, mapErr(err)
		}
		for rows.Next() {
			var r auditRow
			if err := r.scan(rows); err != nil {
				rows.Close()
				return nil, mapErr(err)
			}
			d.RecentActivity = append(d.RecentActivity, r.summary())
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, mapErr(err)
		}
	} else {
		d.Audit = gen.AuditStatus{State: gen.AuditStatusStateUnverified}
	}
	if ks, st, ok := s.auditKillSwitchOf(); ok {
		d.Audit.KillSwitch = ks
		if st.Level == killswitch.Tripped || st.Level == killswitch.Degraded {
			attn(gen.KillSwitch, dashSeverity(st.Level), "Audit kill switch: "+string(st.Level), st.Reason)
		}
	}

	// Sessions by channel.
	if authz.Can(subj, authz.CapSecurityManage) {
		live, err := s.dashboardSessions(ctx, "")
		if err != nil {
			return nil, mapErr(err)
		}
		for _, ls := range live {
			d.Sessions.ByChannel[string(ls.Channel)]++
			d.Sessions.Total++
		}
	}

	// Transfers today (UTC day) from the transfer ledger.
	var files, failed int
	var bytes int64
	if err := s.d.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'completed'), COALESCE(sum(bytes_transferred) FILTER (WHERE state = 'completed'), 0),
		count(*) FILTER (WHERE state = 'failed') FROM app.transfers WHERE started_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'`).
		Scan(&files, &bytes, &failed); err != nil {
		return nil, mapErr(err)
	}
	d.TransfersToday.Files, d.TransfersToday.Bytes, d.TransfersToday.Failed = files, bytes, &failed

	// Storage by project, from the usage rollup.
	if authz.Can(subj, authz.CapProjectsViewAll) || authz.Can(subj, authz.CapSettingsManage) {
		usage, err := s.q.GrantsAPIProjectUsage(ctx)
		if err != nil {
			return nil, mapErr(err)
		}
		all := dashboardProjects(usage)
		for _, p := range all {
			if p.QuotaPercent != nil && *p.QuotaPercent >= 90 {
				attn(gen.QuotaHigh, gen.SeverityWarning, p.Project.Name+" is near its quota", fmt.Sprintf("%.0f%% used", *p.QuotaPercent))
			}
		}
		if len(all) > 5 {
			all = all[:5]
		}
		d.StorageByProject = all
	}
	return gen.GetDashboard200JSONResponse(d), nil
}

func dashboardProjects(usage []sqlc.GrantsAPIProjectUsageRow) []gen.StorageByProject {
	var total int64
	for _, u := range usage {
		total += u.LiveBytes + u.TrashBytes + u.VersionsBytes + u.QuarantineBytes
	}
	out := make([]gen.StorageByProject, 0, len(usage))
	for _, u := range usage {
		b := u.LiveBytes + u.TrashBytes + u.VersionsBytes + u.QuarantineBytes
		sp := gen.StorageByProject{Bytes: b, Project: gen.ProjectRef{Id: gen.Uuid(u.ID.Bytes), Name: u.Name, Code: ptr(u.Code)}}
		if total > 0 {
			sp.PercentOfTotal = float32(float64(b) / float64(total) * 100)
		}
		if u.QuotaBytes.Valid {
			q := u.QuotaBytes.Int64
			sp.QuotaBytes = &q
			sp.QuotaPercent = ptr(float32(float64(b) / float64(q) * 100))
		}
		out = append(out, sp)
	}
	return out
}

// ------------------------------------------------------------- storage

// GetStorageOverview implements GET /admin/storage. The sizes come from the
// project_usage rollup (the file index's incremental totals), never a scan.
func (s *Server) GetStorageOverview(ctx context.Context, _ gen.GetStorageOverviewRequestObject) (gen.GetStorageOverviewResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSettingsManage); err != nil {
		return nil, err
	}
	usage, err := s.q.GrantsAPIProjectUsage(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	out := gen.StorageOverview{Filesystem: dashboardFS(), Projects: dashboardProjects(usage)}
	var live, trash, versions, quarantine int64
	for _, u := range usage {
		live, trash, versions, quarantine = live+u.LiveBytes, trash+u.TrashBytes, versions+u.VersionsBytes, quarantine+u.QuarantineBytes
	}
	out.Totals.LiveBytes, out.Totals.TrashBytes, out.Totals.VersionsBytes, out.Totals.QuarantineBytes = &live, &trash, &versions, &quarantine
	return gen.GetStorageOverview200JSONResponse(out), nil
}

// ------------------------------------------------------------ live sessions

func dashChannel(protocol string) (gen.Channel, bool) {
	switch strings.ToUpper(protocol) {
	case "SFTP", "SCP", "SSH":
		return gen.ChannelSftp, true
	case "FTP":
		return gen.ChannelFtp, true
	case "DAV", "WEBDAV":
		return gen.ChannelWebdav, true
	}
	return "", false
}

type dashLive struct {
	gen.LiveSession
	userID string
}

// dashboardSessions lists the live web sessions and protocol connections,
// newest first, optionally for one user id. A protocol connection whose
// username is not an EasyFTP user is left out.
func (s *Server) dashboardSessions(ctx context.Context, userID string) ([]dashLive, error) {
	var out []dashLive
	var uf pgtype.UUID
	if userID != "" {
		uf = ids.MustParse(userID)
	}
	web, err := s.q.GrantsAPIListWebSessions(ctx, uf)
	if err != nil {
		return nil, err
	}
	for _, w := range web {
		ls := gen.LiveSession{Channel: gen.ChannelWeb, Id: ids.String(w.ID), StartedAt: w.CreatedAt.Time.UTC(), LastActiveAt: ptr(w.LastSeenAt.Time.UTC())}
		if w.Ip != nil {
			ls.Ip = ptr(w.Ip.String())
		}
		ls.User.Id, ls.User.DisplayName, ls.User.Kind = gen.Uuid(w.UserID.Bytes), w.DisplayName, gen.UserKind(w.Kind)
		if w.ClientName.Valid {
			ls.User.Organisation = ptr(w.ClientName.String)
		}
		out = append(out, dashLive{ls, ids.String(w.UserID)})
	}
	if s.d.SFTPGo != nil {
		conns, err := s.d.SFTPGo.ListConnections(ctx)
		if err != nil {
			return nil, err
		}
		users := map[string]*sqlc.GrantsAPIUserByUsernameRow{}
		for _, c := range conns {
			ch, ok := dashChannel(c.Protocol)
			if !ok {
				continue
			}
			u, seen := users[c.Username]
			if !seen {
				row, err := s.q.GrantsAPIUserByUsername(ctx, c.Username)
				if err == nil {
					u = &row
				} else if !errors.Is(err, store.ErrNotFound) {
					return nil, err
				}
				users[c.Username] = u
			}
			if u == nil || (userID != "" && ids.String(u.ID) != userID) {
				continue
			}
			ls := gen.LiveSession{Channel: ch, Id: c.ConnectionID, StartedAt: time.UnixMilli(c.ConnectionTime).UTC(),
				LastActiveAt: ptr(time.UnixMilli(c.LastActivity).UTC())}
			if c.RemoteAddress != "" {
				ls.Ip = ptr(c.RemoteAddress)
			}
			ls.User.Id, ls.User.DisplayName, ls.User.Kind = gen.Uuid(u.ID.Bytes), u.DisplayName, gen.UserKind(u.Kind)
			if u.ClientName.Valid {
				ls.User.Organisation = ptr(u.ClientName.String)
			}
			if n := len(c.ActiveTransfers); n > 0 {
				t := c.ActiveTransfers[0]
				verb := "Downloading"
				if t.OperationType == "upload" {
					verb = "Uploading"
				}
				ls.CurrentActivity = ptr(verb + " " + t.VirtualPath)
			}
			out = append(out, dashLive{ls, ids.String(u.ID)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.After(out[j].StartedAt)
		}
		return out[i].Id > out[j].Id
	})
	return out, nil
}

// ListLiveSessions implements GET /admin/sessions.
func (s *Server) ListLiveSessions(ctx context.Context, req gen.ListLiveSessionsRequestObject) (gen.ListLiveSessionsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSecurityManage); err != nil {
		return nil, err
	}
	cur, err := auditDecodeCursor(req.Params.Cursor, 2)
	if err != nil {
		return nil, err
	}
	var cursorAt int64
	var cursorID string
	if cur != nil {
		if cursorAt, err = strconv.ParseInt(cur[0], 10, 64); err != nil {
			return nil, auditBadCursor()
		}
		cursorID = cur[1]
	}
	var uid string
	if req.Params.UserId != nil {
		uid = auditOpenUUID(*req.Params.UserId)
	}
	all, err := s.dashboardSessions(ctx, uid)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		var pe *ProblemError
		if !errors.As(err, &pe) {
			s.logger().Warn("live sessions: SFTPGo unavailable", "err", err)
			return nil, auditUnavailable()
		}
		return nil, err
	}
	limit := auditLimit(req.Params.Limit)
	page := gen.LiveSessionPage{Items: []gen.LiveSession{}}
	byChannel := map[string]int{}
	for _, ls := range all {
		byChannel[string(ls.Channel)]++
	}
	page.ByChannel = &byChannel
	for _, ls := range all {
		if req.Params.Channel != nil && ls.Channel != *req.Params.Channel {
			continue
		}
		page.Total++
		if cur != nil {
			at := ls.StartedAt.UnixMicro()
			if at > cursorAt || (at == cursorAt && ls.Id >= cursorID) {
				continue
			}
		}
		if len(page.Items) == limit {
			if page.NextCursor == nil {
				last := page.Items[len(page.Items)-1]
				page.NextCursor = ptr(auditEncodeCursor(strconv.FormatInt(last.StartedAt.UnixMicro(), 10), last.Id))
			}
			continue
		}
		page.Items = append(page.Items, ls.LiveSession)
	}
	if cur != nil {
		// Total counts the whole filtered set, not just the remainder.
		page.Total = 0
		for _, ls := range all {
			if req.Params.Channel == nil || ls.Channel == *req.Params.Channel {
				page.Total++
			}
		}
	}
	return gen.ListLiveSessions200JSONResponse(page), nil
}

// EndLiveSession implements DELETE /admin/sessions/{session_id}: a web session
// id (UUID) or an SFTPGo connection id.
func (s *Server) EndLiveSession(ctx context.Context, req gen.EndLiveSessionRequestObject) (gen.EndLiveSessionResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSecurityManage); err != nil {
		return nil, err
	}
	sid := req.SessionId
	if sid == "" || len(sid) > 200 {
		return nil, errNotFound()
	}
	// Web sessions are UUIDs and become the event's object; connection ids are
	// SFTPGo strings, recorded in the note with the protocol.
	revoked := func(tx pgx.Tx, id, username, protocol string) error {
		opts := []auditlog.Option{auditlog.Meta("target_username", username), auditlog.Meta("protocol", protocol)}
		if ids.Valid(id) && protocol == "web" {
			opts = append(opts, auditlog.Object("session", id, username))
		} else {
			opts = append(opts, auditlog.Object("session", "", username), auditlog.Meta("note", "connection "+id))
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.session.revoked", audit.OutcomeSuccess, opts...))
	}

	if ids.Valid(sid) {
		pid := ids.MustParse(sid)
		var gone bool
		err := s.tx(ctx, func(tx pgx.Tx) error {
			uid, err := store.Queries(tx).GrantsAPIRevokeWebSession(ctx, pid)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					gone = true
					return nil
				}
				return err
			}
			u, err := store.Queries(tx).GetUser(ctx, uid)
			if err != nil {
				return err
			}
			return revoked(tx, ids.String(pid), u.Username, "web")
		})
		if err != nil {
			return nil, mapErr(err)
		}
		if !gone {
			s.reauth.drop(ids.String(pid))
			return gen.EndLiveSession204Response{}, nil
		}
		// Not a live web session: it may still be a connection id that happens to be a UUID.
	}
	if s.d.SFTPGo == nil {
		return nil, errNotFound()
	}
	conns, err := s.d.SFTPGo.ListConnections(ctx)
	if err != nil {
		s.logger().Warn("end session: SFTPGo unavailable", "err", err)
		return nil, auditUnavailable()
	}
	var found *sftpgoclient.Connection
	for i := range conns {
		if conns[i].ConnectionID == sid {
			found = &conns[i]
			break
		}
	}
	if found == nil {
		return nil, errNotFound()
	}
	err = s.tx(ctx, func(tx pgx.Tx) error { return revoked(tx, sid, found.Username, strings.ToLower(found.Protocol)) })
	if err != nil {
		return nil, mapErr(err)
	}
	if err := s.d.SFTPGo.CloseConnection(ctx, sid); err != nil && !sftpgoclient.IsNotFound(err) {
		s.logger().Warn("end session: closing connection failed", "err", err)
		return nil, &ProblemError{Status: http.StatusServiceUnavailable, Code: "unavailable", RetryAfterSeconds: 5}
	}
	return gen.EndLiveSession204Response{}, nil
}

func invitationsWaiting(n int64) string {
	if n == 1 {
		return "1 invitation is waiting to be accepted"
	}
	return fmt.Sprintf("%d invitations are waiting to be accepted", n)
}
