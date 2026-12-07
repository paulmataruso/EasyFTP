// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/provision"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

func unavailable() *ProblemError {
	return &ProblemError{Status: http.StatusServiceUnavailable, Code: "unavailable", RetryAfterSeconds: 5}
}

func versionConflict() *ProblemError {
	return &ProblemError{Status: http.StatusConflict, Code: "version_conflict"}
}

// ------------------------------------------------------------ documents

// secretKeyName reports whether an anchoring config key holds a secret.
func secretKeyName(k string) bool {
	l := strings.ToLower(k)
	if strings.HasSuffix(l, "_enc") || strings.HasSuffix(l, "_set") {
		return false
	}
	for _, w := range []string{"password", "secret", "token", "key", "credential"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// storedValue is the JSON kept in app.settings.value: the section's own
// fields only (no envelope, no read-only fields), secrets sealed as *_enc.
type storedValue = map[string]any

func toMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	return m, json.Unmarshal(b, &m)
}

func stripEnvelope(m map[string]any) {
	for _, k := range []string{"section", "version", "updated_at", "updated_by"} {
		delete(m, k)
	}
}

// settingRow is a section as stored (version 0: never written, defaults).
type settingRow struct {
	value     map[string]any
	version   int
	updatedAt time.Time
	updatedBy pgtype.UUID
}

func (s *Server) loadSection(ctx context.Context, q *sqlc.Queries, name string) (settingRow, error) {
	row, err := q.GetSettingsSection(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return settingRow{}, nil
	}
	if err != nil {
		return settingRow{}, err
	}
	r := settingRow{value: map[string]any{}, version: int(row.Version), updatedBy: row.UpdatedBy}
	if row.UpdatedAt.Valid {
		r.updatedAt = row.UpdatedAt.Time
	}
	return r, json.Unmarshal(row.Value, &r.value)
}

// effective overlays the stored value on the section defaults.
func (s *Server) effective(def secDef, r settingRow) (section, map[string]any, error) {
	sec := def.create(s)
	if r.value != nil {
		b, _ := json.Marshal(r.value)
		_ = json.Unmarshal(b, sec) // lenient: stored data may predate new fields
	}
	m, err := toMap(sec)
	if err != nil {
		return nil, nil, err
	}
	stripEnvelope(m)
	return sec, m, nil
}

// publicDoc renders the API document: envelope, computed read-only fields,
// and secrets reduced to *_set flags. stored carries the sealed secrets.
func (s *Server) publicDoc(ctx context.Context, q *sqlc.Queries, name string, m map[string]any, stored map[string]any, r settingRow) (map[string]any, error) {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	delete(out, "smtp_password")
	switch name {
	case "email":
		enc, _ := stored["smtp_password_enc"].(string)
		out["smtp_password_set"] = enc != ""
	case "transport":
		mode, _ := out["tls_mode"].(string)
		out["pending_apply"] = mode != s.d.TLSMode
		v := os.Getenv("EASYFTP_ALLOW_INSECURE_HTTP")
		out["allow_insecure_http"] = v == "1" || strings.EqualFold(v, "true")
	case "audit":
		if an, ok := out["anchoring"].(map[string]any); ok {
			cfg, _ := an["config"].(map[string]any)
			pub := map[string]any{}
			for k, v := range cfg {
				if secretKeyName(k) || strings.HasSuffix(strings.ToLower(k), "_enc") {
					continue
				}
				pub[k] = v
			}
			if sa, ok := stored["anchoring"].(map[string]any); ok {
				sc, _ := sa["config"].(map[string]any)
				for k, v := range sc {
					if strings.HasSuffix(k, "_enc") && v != "" {
						pub[strings.TrimSuffix(k, "_enc")+"_set"] = true
					}
				}
			}
			an["config"] = pub
		}
	}
	out["section"] = name
	out["version"] = r.version
	if !r.updatedAt.IsZero() {
		out["updated_at"] = r.updatedAt.UTC()
	}
	out["updated_by"] = nil
	if r.updatedBy.Valid {
		if u, err := q.GetUser(ctx, r.updatedBy); err == nil {
			out["updated_by"] = gen.UserRef{Id: gen.Uuid(u.ID.Bytes), DisplayName: u.DisplayName, Username: &u.Username}
		}
	}
	return out, nil
}

func (s *Server) readDoc(ctx context.Context, q *sqlc.Queries, name string) (gen.SettingsDocument, map[string]any, error) {
	def := settingsDefs[name]
	r, err := s.loadSection(ctx, q, name)
	if err != nil {
		return gen.SettingsDocument{}, nil, err
	}
	_, m, err := s.effective(def, r)
	if err != nil {
		return gen.SettingsDocument{}, nil, err
	}
	pub, err := s.publicDoc(ctx, q, name, m, r.value, r)
	if err != nil {
		return gen.SettingsDocument{}, nil, err
	}
	b, err := json.Marshal(pub)
	if err != nil {
		return gen.SettingsDocument{}, nil, err
	}
	var doc gen.SettingsDocument
	return doc, pub, doc.UnmarshalJSON(b)
}

// settingsSubject authorises a section: capability first (404 on denial),
// then, for writes, step-up.
func (s *Server) settingsAuthorize(ctx context.Context, name string, write bool) (secDef, error) {
	def, ok := settingsDefs[name]
	if !ok {
		markDecided(ctx)
		return def, errNotFound()
	}
	if _, err := s.requireCapability(ctx, def.cap); err != nil {
		return def, err
	}
	if write && def.stepUp {
		if err := s.requireStepUp(ctx); err != nil {
			return def, err
		}
	}
	return def, nil
}

// ------------------------------------------------------------ operations

// ListSettings implements GET /admin/settings.
func (s *Server) ListSettings(ctx context.Context, _ gen.ListSettingsRequestObject) (gen.ListSettingsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	markDecided(ctx)
	if _, ok := authn.UserFromContext(ctx); !ok {
		return nil, errUnauthenticated()
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	items := []gen.SettingsDocument{}
	for _, name := range settingsOrder {
		if !authz.Can(subj, settingsDefs[name].cap) {
			continue
		}
		doc, _, err := s.readDoc(ctx, s.q, name)
		if err != nil {
			return nil, mapErr(err)
		}
		items = append(items, doc)
	}
	if len(items) == 0 {
		return nil, s.authz.deny(ctx, "capability:settings")
	}
	return gen.ListSettings200JSONResponse(gen.SettingsList{Items: items}), nil
}

// GetSettings implements GET /admin/settings/{section}.
func (s *Server) GetSettings(ctx context.Context, req gen.GetSettingsRequestObject) (gen.GetSettingsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	name := string(req.Section)
	if _, err := s.settingsAuthorize(ctx, name, false); err != nil {
		return nil, err
	}
	doc, _, err := s.readDoc(ctx, s.q, name)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetSettings200JSONResponse(doc), nil
}

func fieldsProblem(errs vErrs) *ProblemError {
	return &ProblemError{Status: http.StatusBadRequest, Code: "validation_failed", Errors: errs}
}

// UpdateSettings implements PUT /admin/settings/{section}.
func (s *Server) UpdateSettings(ctx context.Context, req gen.UpdateSettingsRequestObject) (gen.UpdateSettingsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	name := string(req.Section)
	def, err := s.settingsAuthorize(ctx, name, true)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "request body is required")
	}
	raw, err := req.Body.MarshalJSON()
	if err != nil {
		return nil, validation("body", "invalid", "malformed settings document")
	}
	var env struct {
		Section string `json:"section"`
		Version *int   `json:"version"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, validation("body", "invalid", "malformed settings document")
	}
	if env.Section != name {
		return nil, validation("section", "mismatch", "section must match the path")
	}
	if env.Version == nil || *env.Version < 0 {
		return nil, validation("version", "required", "version is required")
	}
	sec := def.create(s)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(sec); err != nil {
		return nil, validation("body", "invalid", "invalid settings document: "+err.Error())
	}
	var errs vErrs
	sec.validate(&errs)
	if len(errs) > 0 {
		return nil, fieldsProblem(errs)
	}
	if ss, ok := sec.(*securitySection); ok && ss.AdminAreaIPAllowlistEnabled {
		if out, err := s.wouldLockOutAdmin(ctx, s.q, nil, nil); err != nil {
			return nil, mapErr(err)
		} else if out {
			return nil, lockedOut()
		}
	}
	newMap, err := toMap(sec)
	if err != nil {
		return nil, mapErr(err)
	}
	stripEnvelope(newMap)
	userID := ""
	if u, ok := authn.UserFromContext(ctx); ok {
		userID = u.ID
	}
	actor, _ := ids.Parse(userID)

	var result map[string]any
	var prevPub map[string]any
	var enteredHTTP bool
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := s.loadSection(ctx, q, name)
		if err != nil {
			return err
		}
		if cur.version != *env.Version {
			return versionConflict()
		}
		_, curMap, err := s.effective(def, cur)
		if err != nil {
			return err
		}
		stored, err := s.sealSecrets(name, sec, newMap, cur.value)
		if err != nil {
			return err
		}
		val, err := json.Marshal(stored)
		if err != nil {
			return err
		}
		var written sqlc.AppSetting
		if cur.version == 0 {
			written, err = q.InsertSettingsSection(ctx, sqlc.InsertSettingsSectionParams{Section: name, Value: val, UpdatedBy: actor})
			if errors.Is(err, store.ErrConflict) {
				return versionConflict()
			}
		} else {
			written, err = q.UpdateSettingsSection(ctx, sqlc.UpdateSettingsSectionParams{
				Section: name, Value: val, ExpectedVersion: int32(cur.version), UpdatedBy: actor})
			if errors.Is(err, store.ErrNotFound) {
				return versionConflict()
			}
		}
		if err != nil {
			return err
		}
		newRow := settingRow{value: stored, version: int(written.Version), updatedAt: written.UpdatedAt.Time, updatedBy: written.UpdatedBy}
		pubOld, err := s.publicDoc(ctx, q, name, curMap, cur.value, cur)
		if err != nil {
			return err
		}
		pubNew, err := s.publicDoc(ctx, q, name, newMap, stored, newRow)
		if err != nil {
			return err
		}
		prevPub, result = pubOld, pubNew
		var changed []string
		for k, v := range pubNew {
			switch k {
			case "section", "version", "updated_at", "updated_by":
				continue
			}
			if ov, _ := json.Marshal(pubOld[k]); !bytes.Equal(ov, mustJSON(v)) {
				changed = append(changed, k)
			}
		}
		slices.Sort(changed)
		evType := "admin.settings.changed"
		if name == "audit" {
			evType = "audit.settings.changed"
		}
		opts := []auditlog.Option{auditlog.Object("settings", "", name), auditlog.Meta("section", name),
			auditlog.Meta("fields", changed), auditlog.Previous(auditValue(pubOld)), auditlog.NewValue(auditValue(pubNew))}
		evs := []*audit.Event{auditlog.New(ctx, evType, audit.OutcomeSuccess, opts...)}
		if name == "transport" && newMap["tls_mode"] == "http" && curMap["tls_mode"] != "http" {
			enteredHTTP = true
			evs = append(evs, auditlog.New(ctx, "security.insecure_transport", audit.OutcomeSuccess,
				auditlog.System(), auditlog.Meta("mode", "http"), auditlog.Meta("note", "switched by an administrator")))
		}
		return s.writeAudit(ctx, tx, evs...)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	_ = prevPub
	_ = enteredHTTP
	if name == "protocols" {
		s.reconcileAsync()
	}
	switch name {
	case "security":
		if err := s.applySecurity(ctx); err != nil {
			s.logger().Warn("security settings not applied", "err", err)
		}
		s.reconcileAsync() // the protocol allow-list switch changes every account's IP policy
	case "session":
		if err := s.applySession(ctx); err != nil {
			s.logger().Warn("session settings not applied", "err", err)
		}
	}
	b, err := json.Marshal(result)
	if err != nil {
		return nil, mapErr(err)
	}
	var doc gen.SettingsDocument
	if err := doc.UnmarshalJSON(b); err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateSettings200JSONResponse(doc), nil
}

func cloneMap(m map[string]any) (map[string]any, error) {
	out := map[string]any{}
	return out, json.Unmarshal(mustJSON(m), &out)
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func auditValue(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if k == "updated_by" || k == "updated_at" {
			continue
		}
		out[k] = v
	}
	return out
}

// sealSecrets builds the stored value: write-only secrets are encrypted
// (AES-256-GCM through MailService.SealPassword) and kept as *_enc; omitted
// secrets keep their previous ciphertext.
func (s *Server) sealSecrets(name string, sec section, newMap, prev map[string]any) (map[string]any, error) {
	out, err := cloneMap(newMap)
	if err != nil {
		return nil, err
	}
	seal := func(pw string) (string, error) {
		if s.d.Ext.Mail == nil {
			return "", unavailable()
		}
		return s.d.Ext.Mail.SealPassword(pw)
	}
	switch name {
	case "email":
		delete(out, "smtp_password")
		prevEnc, _ := prev["smtp_password_enc"].(string)
		switch pw := sec.(*emailSection).SMTPPassword; {
		case pw == nil:
			if prevEnc != "" {
				out["smtp_password_enc"] = prevEnc
			}
		case *pw != "":
			enc, err := seal(*pw)
			if err != nil {
				return nil, err
			}
			out["smtp_password_enc"] = enc
		}
	case "audit":
		an, _ := out["anchoring"].(map[string]any)
		cfg, _ := an["config"].(map[string]any)
		var prevCfg map[string]any
		if pa, ok := prev["anchoring"].(map[string]any); ok {
			prevCfg, _ = pa["config"].(map[string]any)
		}
		next := map[string]any{}
		for k, v := range cfg {
			switch {
			case strings.HasSuffix(k, "_set") || strings.HasSuffix(k, "_enc"):
				// echoed flags and client-supplied ciphertext are never trusted
			case secretKeyName(k):
				if str, ok := v.(string); ok && str != "" {
					enc, err := seal(str)
					if err != nil {
						return nil, err
					}
					next[k+"_enc"] = enc
				}
			default:
				next[k] = v
			}
		}
		for k, v := range prevCfg { // keep sealed secrets the client did not resend
			if strings.HasSuffix(k, "_enc") {
				if _, resent := cfg[strings.TrimSuffix(k, "_enc")]; !resent {
					next[k] = v
				}
			}
		}
		an["config"] = next
	}
	return out, nil
}

// reconcileAsync asks SFTPGo propagation to reconcile after a protocol change.
func (s *Server) reconcileAsync() {
	var run func(context.Context) error
	switch p := s.prop.(type) {
	case interface{ Reconcile(context.Context) error }:
		run = p.Reconcile
	case interface {
		Reconcile(context.Context) (provision.Report, error)
	}:
		run = func(ctx context.Context) error { _, err := p.Reconcile(ctx); return err }
	default:
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := run(ctx); err != nil {
			s.core.logger().Warn("reconcile after protocols change failed", "err", err)
		}
	}()
}

// ------------------------------------------------------------ transport status

type transportStatusResp struct {
	gen.TransportStatus
	PendingApply bool `json:"pending_apply"`
}

func (r transportStatusResp) VisitGetTransportStatusResponse(w http.ResponseWriter) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, err = w.Write(b)
	return err
}

// GetTransportStatus implements GET /admin/transport/status.
func (s *Server) GetTransportStatus(ctx context.Context, _ gen.GetTransportStatusRequestObject) (gen.GetTransportStatusResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProtocolsManage); err != nil {
		return nil, err
	}
	tr, err := s.loadSection(ctx, s.q, "transport")
	if err != nil {
		return nil, mapErr(err)
	}
	pending := false
	if mode, _ := tr.value["tls_mode"].(string); mode != "" && mode != s.d.TLSMode {
		pending = true
	}
	pr, err := s.loadSection(ctx, s.q, "protocols")
	if err != nil {
		return nil, mapErr(err)
	}
	_, pm, err := s.effective(settingsDefs["protocols"], pr)
	if err != nil {
		return nil, mapErr(err)
	}
	engine := "ok"
	detail := ""
	if s.d.SFTPGo == nil {
		engine, detail = "degraded", "SFTPGo status is not available"
	} else if err := s.d.SFTPGo.Healthz(ctx); err != nil {
		engine, detail = "down", "SFTPGo is not responding"
	}
	mk := func(name string, on bool) gen.ServiceState {
		st := gen.ServiceState{Name: name, State: gen.ServiceStateState(engine)}
		if !on {
			st.State = gen.ServiceStateState("disabled")
		} else if detail != "" {
			d := detail
			st.Detail = &d
		}
		return st
	}
	enabled := func(k string) bool {
		m, _ := pm[k].(map[string]any)
		b, _ := m["enabled"].(bool)
		return b
	}
	services := []gen.ServiceState{mk("sftp", enabled("sftp")), mk("ftps", enabled("ftps")), mk("ftp", enabled("ftp")), mk("webdav", enabled("webdav")), mk("sftpgo", true)}
	return transportStatusResp{
		TransportStatus: gen.TransportStatus{TlsMode: gen.TlsMode(s.d.TLSMode), PublicUrl: s.d.PublicURL,
			InsecureTransport: s.d.TLSMode == "http", Services: &services},
		PendingApply: pending,
	}, nil
}

// ------------------------------------------------------------ IP rules

func ipRuleView(r sqlc.ListIpRulesAdminRow) gen.IpRule {
	out := gen.IpRule{Id: gen.Uuid(r.ID.Bytes), Cidr: r.Cidr.String(), Action: gen.IpRuleAction(r.Action),
		Scope: gen.IpRuleScope(r.Scope), CreatedAt: r.CreatedAt.Time.UTC()}
	if r.Note.Valid {
		out.Note = &r.Note.String
	}
	if r.CreatedBy.Valid && r.CreatorName.Valid {
		ref := gen.UserRef{Id: gen.Uuid(r.CreatedBy.Bytes), DisplayName: r.CreatorName.String}
		if r.CreatorUsername.Valid {
			ref.Username = &r.CreatorUsername.String
		}
		out.CreatedBy = &ref
	}
	return out
}

func ipRuleAuditValue(cidr, action, scope, note string) map[string]any {
	return map[string]any{"cidr": cidr, "action": action, "scope": scope, "note": note}
}

// ListIpRules implements GET /admin/ip-rules.
func (s *Server) ListIpRules(ctx context.Context, _ gen.ListIpRulesRequestObject) (gen.ListIpRulesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSecurityManage); err != nil {
		return nil, err
	}
	rows, err := s.q.ListIpRulesAdmin(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	items := make([]gen.IpRule, 0, len(rows))
	for _, r := range rows {
		items = append(items, ipRuleView(r))
	}
	return gen.ListIpRules200JSONResponse(gen.IpRuleList{Items: items}), nil
}

// validateIPRule parses and checks a rule; the caller's address must not be
// locked out by a deny rule on the web scopes.
func (s *Server) validateIPRule(ctx context.Context, b gen.IpRuleWrite, replace pgIDer) (netip.Prefix, string, error) {
	var errs vErrs
	txt := strings.TrimSpace(b.Cidr)
	p, err := netip.ParsePrefix(txt)
	if err != nil {
		a, aerr := netip.ParseAddr(txt)
		if aerr != nil {
			errs.add("cidr", "invalid_cidr", "must be an IP address or CIDR such as 203.0.113.0/24")
		} else {
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
	} else if p.Masked() != p {
		errs.add("cidr", "invalid_cidr", "host bits are set; use "+p.Masked().String())
	}
	errs2 := vErrs{}
	errs2.oneOf("action", string(b.Action), "allow", "deny")
	errs2.oneOf("scope", string(b.Scope), "web", "protocols", "all", "admin_web")
	errs = append(errs, errs2...)
	note := ""
	if b.Note != nil {
		note = strings.TrimSpace(*b.Note)
		if len(note) > 200 {
			errs.add("note", "too_long", "at most 200 characters")
		}
	}
	if len(errs) > 0 {
		return p, note, fieldsProblem(errs)
	}
	if b.Action == "deny" && b.Scope != "protocols" {
		if ip := clientIPFrom(ctx); ip.IsValid() && p.Contains(ip.Unmap()) {
			return p, note, lockedOut()
		}
	}
	// With the admin-area allow-list on, the rule as it would be stored must
	// still let the caller in.
	if on, err := s.adminAllowlistOn(ctx); err != nil {
		return p, note, err
	} else if on {
		var extra *ipRule
		if adminScope(string(b.Scope)) {
			extra = &ipRule{prefix: p, allow: b.Action == "allow"}
		}
		if out, err := s.wouldLockOutAdmin(ctx, s.q, replace, extra); err != nil {
			return p, note, err
		} else if out {
			return p, note, lockedOut()
		}
	}
	return p, note, nil
}

func (s *Server) ipRuleAudit(ctx context.Context, tx pgx.Tx, verb string, id pgtype.UUID, prev, next map[string]any, cidr, rule string) error {
	opts := []auditlog.Option{auditlog.Object("ip_rule", ids.String(id), cidr), auditlog.Meta("cidr", cidr),
		auditlog.Meta("rule", rule), auditlog.Meta("action", verb)}
	if prev != nil {
		opts = append(opts, auditlog.Previous(prev))
	}
	if next != nil {
		opts = append(opts, auditlog.NewValue(next))
	}
	return s.writeAudit(ctx, tx, auditlog.New(ctx, "admin.ip_rule.changed", audit.OutcomeSuccess, opts...))
}

// CreateIpRule implements POST /admin/ip-rules.
func (s *Server) CreateIpRule(ctx context.Context, req gen.CreateIpRuleRequestObject) (gen.CreateIpRuleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSecurityManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "request body is required")
	}
	p, note, err := s.validateIPRule(ctx, *req.Body, nil)
	if err != nil {
		return nil, err
	}
	actor, _ := ids.Parse(authnUserID(ctx))
	id := ids.NewUUID()
	var view gen.IpRule
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if _, err := q.InsertIpRule(ctx, sqlc.InsertIpRuleParams{ID: id, Cidr: p, Action: string(req.Body.Action),
			Scope: string(req.Body.Scope), Note: store.Text(note), CreatedBy: actor}); err != nil {
			return err
		}
		row, err := q.GetIpRuleAdmin(ctx, id)
		if err != nil {
			return err
		}
		view = ipRuleView(sqlc.ListIpRulesAdminRow(row))
		return s.ipRuleAudit(ctx, tx, "created", id, nil, ipRuleAuditValue(p.String(), string(req.Body.Action), string(req.Body.Scope), note), p.String(), string(req.Body.Action))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.reconcileAsync()
	return gen.CreateIpRule201JSONResponse(view), nil
}

func authnUserID(ctx context.Context) string {
	if u, ok := authn.UserFromContext(ctx); ok {
		return u.ID
	}
	return ""
}

// UpdateIpRule implements PUT /admin/ip-rules/{ip_rule_id}.
func (s *Server) UpdateIpRule(ctx context.Context, req gen.UpdateIpRuleRequestObject) (gen.UpdateIpRuleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSecurityManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "request body is required")
	}
	p, note, err := s.validateIPRule(ctx, *req.Body, uuidBytes(req.IpRuleId))
	if err != nil {
		return nil, err
	}
	id := pgtype.UUID{Bytes: req.IpRuleId, Valid: true}
	var view gen.IpRule
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		old, err := q.GetIpRuleAdmin(ctx, id)
		if err != nil {
			return err
		}
		if _, err := q.UpdateIpRule(ctx, sqlc.UpdateIpRuleParams{ID: id, Cidr: p, Action: string(req.Body.Action),
			Scope: string(req.Body.Scope), Note: store.Text(note)}); err != nil {
			return err
		}
		row, err := q.GetIpRuleAdmin(ctx, id)
		if err != nil {
			return err
		}
		view = ipRuleView(sqlc.ListIpRulesAdminRow(row))
		return s.ipRuleAudit(ctx, tx, "updated", id,
			ipRuleAuditValue(old.Cidr.String(), old.Action, old.Scope, old.Note.String),
			ipRuleAuditValue(p.String(), string(req.Body.Action), string(req.Body.Scope), note), p.String(), string(req.Body.Action))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.reconcileAsync()
	return gen.UpdateIpRule200JSONResponse(view), nil
}

// DeleteIpRule implements DELETE /admin/ip-rules/{ip_rule_id}.
func (s *Server) DeleteIpRule(ctx context.Context, req gen.DeleteIpRuleRequestObject) (gen.DeleteIpRuleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSecurityManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	id := pgtype.UUID{Bytes: req.IpRuleId, Valid: true}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if on, err := s.adminAllowlistOn(ctx); err != nil {
			return err
		} else if on {
			if out, err := s.wouldLockOutAdmin(ctx, store.Queries(tx), uuidBytes(req.IpRuleId), nil); err != nil {
				return err
			} else if out {
				return lockedOut()
			}
		}
		old, err := store.Queries(tx).DeleteIpRule(ctx, id)
		if err != nil {
			return err
		}
		return s.ipRuleAudit(ctx, tx, "deleted", id, ipRuleAuditValue(old.Cidr.String(), old.Action, old.Scope, old.Note.String), nil, old.Cidr.String(), old.Action)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.reconcileAsync()
	return gen.DeleteIpRule204Response{}, nil
}

// ------------------------------------------------------------ email operations

var emailRe = func(a string) bool {
	return strings.Count(a, "@") == 1 && len(a) <= 254 && !strings.ContainsAny(a, " \r\n<>,;")
}

// SendTestEmail implements POST /admin/settings/email/test.
func (s *Server) SendTestEmail(ctx context.Context, req gen.SendTestEmailRequestObject) (gen.SendTestEmailResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSettingsManage); err != nil {
		return nil, err
	}
	if req.Body == nil || !emailRe(strings.TrimSpace(req.Body.To)) {
		return nil, validation("to", "invalid_email", "must be an email address")
	}
	if s.d.Ext.Mail == nil {
		return nil, unavailable()
	}
	if ok, retry := s.limits.allow("testmail|"+authnUserID(ctx), 5, time.Minute); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	res := gen.TestEmailResult{Sent: true}
	if err := s.d.Ext.Mail.Test(ctx, strings.TrimSpace(req.Body.To)); err != nil {
		msg := err.Error()
		if len(msg) > 300 {
			msg = msg[:300]
		}
		res = gen.TestEmailResult{Sent: false, Error: &msg}
	}
	return gen.SendTestEmail200JSONResponse(res), nil
}

// ListEmailOutbox implements GET /admin/email/outbox.
func (s *Server) ListEmailOutbox(ctx context.Context, req gen.ListEmailOutboxRequestObject) (gen.ListEmailOutboxResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSettingsManage); err != nil {
		return nil, err
	}
	pp := store.PageParams{}
	if req.Params.Cursor != nil {
		pp.Cursor = *req.Params.Cursor
	}
	if req.Params.Limit != nil {
		pp.Limit = *req.Params.Limit
	}
	after, err := pp.After()
	if err != nil {
		return nil, validation("cursor", "invalid", "invalid cursor")
	}
	q := ""
	if req.Params.Q != nil {
		q = *req.Params.Q
	}
	rows, err := s.q.ListEmailOutboxPage(ctx, sqlc.ListEmailOutboxPageParams{After: after, Q: store.Like(q), Lim: pp.Lim()})
	if err != nil {
		return nil, mapErr(err)
	}
	page := store.NewPage(rows, pp, func(r sqlc.ListEmailOutboxPageRow) pgtype.UUID { return r.ID })
	out := gen.EmailOutboxItemPage{Items: make([]gen.EmailOutboxItem, 0, len(page.Items))}
	for _, r := range page.Items {
		it := gen.EmailOutboxItem{Id: gen.Uuid(r.ID.Bytes), ToAddress: r.ToAddress, Template: r.Template,
			Status: gen.EmailOutboxItemStatus(r.Status), Attempts: int(r.Attempts), CreatedAt: r.CreatedAt.Time.UTC()}
		if r.NextAttemptAt.Valid {
			t := r.NextAttemptAt.Time.UTC()
			it.NextAttemptAt = &t
		}
		if r.SentAt.Valid {
			t := r.SentAt.Time.UTC()
			it.SentAt = &t
		}
		if r.LastError.Valid {
			it.LastError = &r.LastError.String
		}
		out.Items = append(out.Items, it)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return gen.ListEmailOutbox200JSONResponse(out), nil
}

// RetryEmail implements POST /admin/email/outbox/{outbox_id}/retry.
func (s *Server) RetryEmail(ctx context.Context, req gen.RetryEmailRequestObject) (gen.RetryEmailResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSettingsManage); err != nil {
		return nil, err
	}
	if s.d.Ext.Mail == nil {
		return nil, unavailable()
	}
	id := pgtype.UUID{Bytes: req.OutboxId, Valid: true}
	n, err := s.d.Ext.Mail.Retry(ctx, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if n == 0 {
		if _, err := s.q.GetEmailOutboxStatus(ctx, id); err != nil {
			return nil, mapErr(err)
		}
		return nil, &ProblemError{Status: http.StatusConflict, Code: "not_retryable"}
	}
	return gen.RetryEmail202JSONResponse(gen.Accepted{Accepted: gen.True}), nil
}
