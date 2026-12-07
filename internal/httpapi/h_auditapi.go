// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/audit/sealer"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// Choice for startVerification (see the report): the app role cannot write
// audit.verification_runs and has no signing key, so the API cannot run
// verifier.Run itself. It records a request in app.settings (section
// auditVerifyRequestSection) that the worker honours with Audit.VerifyNow. The
// run row is written by the worker; GET on the returned id resolves to it.
const auditVerifyRequestSection = "audit_verify_request"

// auditVerifyWindow bounds how long a request or a "running" row blocks a new request.
const auditVerifyWindow = time.Hour

func auditUnavailable() *ProblemError {
	return &ProblemError{Status: http.StatusServiceUnavailable, Code: "unavailable", RetryAfterSeconds: 30}
}

// ---------------------------------------------------------------- cursors

func auditLimit(p *int) int {
	switch {
	case p == nil || *p <= 0:
		return 50
	case *p > 200:
		return 200
	}
	return *p
}

func auditBadCursor() *ProblemError {
	return validation("cursor", "invalid", "the cursor is not valid")
}

func auditEncodeCursor(parts ...string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

func auditDecodeCursor(c *string, n int) ([]string, error) {
	if c == nil || *c == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(*c)
	// Postgres text rejects invalid UTF-8 and NUL; a forged cursor is a 400, not a 500.
	if err != nil || !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return nil, auditBadCursor()
	}
	parts := strings.Split(string(b), "|")
	if len(parts) != n {
		return nil, auditBadCursor()
	}
	return parts, nil
}

// ---------------------------------------------------------------- filters

type auditFilter struct {
	actorUserID, username, clientID, projectID, q, pathPrefix, ip, sessionRef string
	transferID, correlationID                                                 string
	eventTypes, categories, sources, outcomes                                 []string
	from, to                                                                  *time.Time
}

func auditOpenUUID(u gen.Uuid) string { return ids.String(pgtype.UUID{Bytes: u, Valid: true}) }

func auditStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func auditFilterFromParams(p gen.ListAuditEventsParams) (auditFilter, error) {
	f := auditFilter{username: auditStr(p.Username), q: auditStr(p.Q), pathPrefix: auditStr(p.PathPrefix), ip: auditStr(p.Ip),
		sessionRef: auditStr(p.SessionRef), from: p.From, to: p.To}
	for _, x := range []struct {
		dst *string
		src *gen.Uuid
	}{{&f.actorUserID, p.ActorUserId}, {&f.clientID, p.ClientId}, {&f.projectID, p.ProjectId}, {&f.transferID, p.TransferId}, {&f.correlationID, p.CorrelationId}} {
		if x.src != nil {
			*x.dst = auditOpenUUID(*x.src)
		}
	}
	f.eventTypes = grantsDeref(p.EventType)
	f.categories = grantsDeref(p.Category)
	f.sources = grantsDeref(p.Source)
	for _, o := range grantsDeref(p.Outcome) {
		f.outcomes = append(f.outcomes, string(o))
	}
	return f, f.validate()
}

func auditFilterFromBody(b *gen.AuditFilter) (auditFilter, error) {
	var f auditFilter
	if b == nil {
		return f, nil
	}
	f = auditFilter{username: auditStr(b.Username), q: auditStr(b.Q), pathPrefix: auditStr(b.PathPrefix), ip: auditStr(b.Ip),
		sessionRef: auditStr(b.SessionRef), from: b.From, to: b.To,
		eventTypes: grantsDeref(b.EventTypes), categories: grantsDeref(b.Categories), sources: grantsDeref(b.Sources)}
	for _, x := range []struct {
		dst *string
		src *gen.Uuid
	}{{&f.actorUserID, b.ActorUserId}, {&f.clientID, b.ClientId}, {&f.projectID, b.ProjectId}, {&f.transferID, b.TransferId}, {&f.correlationID, b.CorrelationId}} {
		if x.src != nil {
			*x.dst = auditOpenUUID(*x.src)
		}
	}
	for _, o := range grantsDeref(b.Outcomes) {
		f.outcomes = append(f.outcomes, string(o))
	}
	return f, f.validate()
}

func (f auditFilter) validate() error {
	if f.ip != "" {
		if _, err := netip.ParsePrefix(f.ip); err != nil {
			if _, err := netip.ParseAddr(f.ip); err != nil {
				return validation("ip", "invalid", "not an IP address or CIDR")
			}
		}
	}
	for _, o := range f.outcomes {
		switch o {
		case "success", "failure", "denied", "partial", "unknown":
		default:
			return validation("outcome", "invalid", "unknown outcome")
		}
	}
	if f.from != nil && f.to != nil && !f.to.After(*f.from) {
		return validation("to", "invalid", "to must be after from")
	}
	return nil
}

func (f auditFilter) empty() bool {
	return f.actorUserID == "" && f.username == "" && f.clientID == "" && f.projectID == "" && f.q == "" && f.pathPrefix == "" &&
		f.ip == "" && f.sessionRef == "" && f.transferID == "" && f.correlationID == "" && len(f.eventTypes) == 0 &&
		len(f.categories) == 0 && len(f.sources) == 0 && len(f.outcomes) == 0
}

func (f auditFilter) asMap() map[string]any {
	m := map[string]any{}
	add := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	add("actor_user_id", f.actorUserID)
	add("username", f.username)
	add("client_id", f.clientID)
	add("project_id", f.projectID)
	add("q", f.q)
	add("path_prefix", f.pathPrefix)
	add("ip", f.ip)
	add("session_ref", f.sessionRef)
	add("transfer_id", f.transferID)
	add("correlation_id", f.correlationID)
	for k, v := range map[string][]string{"event_types": f.eventTypes, "categories": f.categories, "sources": f.sources, "outcomes": f.outcomes} {
		if len(v) > 0 {
			m[k] = v
		}
	}
	if f.from != nil {
		m["from"] = f.from.UTC().Format(time.RFC3339)
	}
	if f.to != nil {
		m["to"] = f.to.UTC().Format(time.RFC3339)
	}
	return m
}

func auditLikeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// where builds the WHERE conditions (without the keyword) and appends args.
func (f auditFilter) where(args *[]any) []string {
	var conds []string
	arg := func(v any) string {
		*args = append(*args, v)
		return "$" + strconv.Itoa(len(*args))
	}
	if f.actorUserID != "" {
		conds = append(conds, "e.actor_user_id = "+arg(f.actorUserID)+"::uuid")
	}
	if f.username != "" {
		conds = append(conds, "e.actor_username ILIKE "+arg(auditLikeEscape(f.username)+"%"))
	}
	if f.clientID != "" {
		conds = append(conds, "e.client_id = "+arg(f.clientID)+"::uuid")
	}
	if f.projectID != "" {
		conds = append(conds, "e.project_id = "+arg(f.projectID)+"::uuid")
	}
	if f.q != "" {
		a := arg("%" + auditLikeEscape(f.q) + "%")
		conds = append(conds, "(e.object_name ILIKE "+a+" OR e.object_path ILIKE "+a+" OR e.actor_username ILIKE "+a+" OR e.event_type ILIKE "+a+")")
	}
	if f.pathPrefix != "" {
		conds = append(conds, "e.object_path LIKE "+arg(auditLikeEscape(f.pathPrefix)+"%"))
	}
	if len(f.eventTypes) > 0 {
		conds = append(conds, "e.event_type = ANY("+arg(f.eventTypes)+"::text[])")
	}
	if len(f.categories) > 0 {
		conds = append(conds, "e.category = ANY("+arg(f.categories)+"::text[])")
	}
	if len(f.sources) > 0 {
		conds = append(conds, "e.source = ANY("+arg(f.sources)+"::text[])")
	}
	if len(f.outcomes) > 0 {
		conds = append(conds, "e.outcome = ANY("+arg(f.outcomes)+"::text[])")
	}
	if f.ip != "" {
		if strings.Contains(f.ip, "/") {
			conds = append(conds, "e.source_ip <<= "+arg(f.ip)+"::inet")
		} else {
			conds = append(conds, "e.source_ip = "+arg(f.ip)+"::inet")
		}
	}
	if f.from != nil {
		conds = append(conds, "e.recorded_at >= "+arg(f.from.UTC())+"::timestamptz")
	}
	if f.to != nil {
		conds = append(conds, "e.recorded_at < "+arg(f.to.UTC())+"::timestamptz")
	}
	if f.transferID != "" {
		conds = append(conds, "e.transfer_id = "+arg(f.transferID)+"::uuid")
	}
	if f.sessionRef != "" {
		conds = append(conds, "e.session_ref = "+arg(f.sessionRef))
	}
	if f.correlationID != "" {
		conds = append(conds, "e.correlation_id = "+arg(f.correlationID)+"::uuid")
	}
	return conds
}

// ---------------------------------------------------------------- rows

const auditSelect = `SELECT e.id::text, e.recorded_at, e.occurred_at, e.event_type, e.category, e.outcome, e.severity,
  e.actor_type, e.actor_user_id::text, e.actor_username, e.actor_kind, e.actor_role,
  COALESCE(du.display_name, CASE WHEN e.actor_type = 'share_link' THEN 'Share link visitor' || COALESCE(' (' || NULLIF(sl.label, '') || ')', '') END),
  e.client_id::text, cl.name, e.project_id::text, p.code::text, p.name,
  e.object_type, e.object_id::text, e.object_name, e.object_path, e.target_path,
  e.source, host(e.source_ip), e.chain_seq, e.failure_reason, e.metadata::text, e.previous_value::text, e.new_value::text,
  e.user_agent, e.session_ref, e.request_id, e.correlation_id::text, e.transfer_id::text,
  e.content_hash, e.prev_hash, e.chain_hash, e.sealed_at, e.schema_version
FROM audit.events e
LEFT JOIN app.users du ON du.id = e.actor_user_id
LEFT JOIN app.share_links sl ON e.actor_type = 'share_link' AND sl.id::text = substr(e.actor_username, 7) AND e.actor_username LIKE 'share:%'
LEFT JOIN app.clients cl ON cl.id = e.client_id
LEFT JOIN app.projects p ON p.id = e.project_id`

type auditRow struct {
	id                                                          string
	recordedAt, occurredAt                                      time.Time
	eventType, category, outcome, severity, actorType           string
	actorUserID, actorUsername, actorKind, actorRole, actorName *string
	clientID, clientName, projectID, projectCode, projectName   *string
	objectType, objectID, objectName, objectPath, targetPath    *string
	source                                                      string
	sourceIP                                                    *string
	chainSeq                                                    *int64
	failure                                                     *string
	metadata                                                    string
	prevValue, newValue                                         *string
	userAgent, sessionRef, requestID, correlationID, transferID *string
	contentHash, prevHash, chainHash                            []byte
	sealedAt                                                    *time.Time
	schemaVersion                                               int16
}

func (r *auditRow) scan(rows pgx.Rows) error {
	return rows.Scan(&r.id, &r.recordedAt, &r.occurredAt, &r.eventType, &r.category, &r.outcome, &r.severity,
		&r.actorType, &r.actorUserID, &r.actorUsername, &r.actorKind, &r.actorRole, &r.actorName,
		&r.clientID, &r.clientName, &r.projectID, &r.projectCode, &r.projectName,
		&r.objectType, &r.objectID, &r.objectName, &r.objectPath, &r.targetPath,
		&r.source, &r.sourceIP, &r.chainSeq, &r.failure, &r.metadata, &r.prevValue, &r.newValue,
		&r.userAgent, &r.sessionRef, &r.requestID, &r.correlationID, &r.transferID,
		&r.contentHash, &r.prevHash, &r.chainHash, &r.sealedAt, &r.schemaVersion)
}

func auditUUIDp(s *string) *gen.Uuid {
	if s == nil || *s == "" {
		return nil
	}
	return grantsUUIDPtr(*s)
}

func auditChannel(source string) gen.Channel {
	switch source {
	case "web", "api":
		return gen.ChannelWeb
	case "sftp", "scp":
		return gen.ChannelSftp
	case "ftp":
		return gen.ChannelFtp
	case "ftps":
		return gen.ChannelFtps
	case "webdav":
		return gen.ChannelWebdav
	case "share":
		return gen.ChannelShare
	}
	return gen.ChannelSystem
}

func auditSummaryText(eventType string) string {
	s := strings.NewReplacer(".", " ", "_", " ").Replace(eventType)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (r *auditRow) actor() gen.AuditActor {
	a := gen.AuditActor{Type: gen.AuditActorType(r.actorType), Username: r.actorUsername, DisplayName: r.actorName,
		Kind: r.actorKind, Role: r.actorRole, UserId: auditUUIDp(r.actorUserID)}
	if r.actorType == "share_link" && r.actorUsername != nil && strings.HasPrefix(*r.actorUsername, "share:") {
		a.ShareId = auditUUIDp(ptr(strings.TrimPrefix(*r.actorUsername, "share:")))
	}
	if r.actorType == "user" && r.clientID != nil && r.clientName != nil && (r.actorKind != nil && *r.actorKind == "client") {
		a.Client = &gen.ClientRef{Id: *grantsUUIDPtr(*r.clientID), Name: *r.clientName}
	}
	return a
}

func (r *auditRow) clientRef() *gen.ClientRef {
	if r.clientID == nil || r.clientName == nil {
		return nil
	}
	return &gen.ClientRef{Id: *grantsUUIDPtr(*r.clientID), Name: *r.clientName}
}

func (r *auditRow) projectRef() *gen.ProjectRef {
	if r.projectID == nil || r.projectName == nil {
		return nil
	}
	return &gen.ProjectRef{Id: *grantsUUIDPtr(*r.projectID), Name: *r.projectName, Code: r.projectCode}
}

func (r *auditRow) object() *gen.AuditObject {
	if r.objectType == nil && r.objectID == nil && r.objectName == nil && r.objectPath == nil && r.targetPath == nil {
		return nil
	}
	return &gen.AuditObject{Type: r.objectType, Id: auditUUIDp(r.objectID), Name: r.objectName, Path: r.objectPath, TargetPath: r.targetPath}
}

func (r *auditRow) metaMap() map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal([]byte(r.metadata), &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func (r *auditRow) completeness() *string {
	if v, ok := r.metaMap()["completeness"].(string); ok {
		return &v
	}
	return nil
}

func (r *auditRow) summary() gen.AuditEventSummary {
	return gen.AuditEventSummary{
		Actor: r.actor(), Category: gen.AuditEventSummaryCategory(r.category), ChainSeq: r.chainSeq, Channel: ptr(auditChannel(r.source)),
		Client: r.clientRef(), Completeness: r.completeness(), EventType: r.eventType, FailureReason: r.failure,
		Id: *grantsUUIDPtr(r.id), Object: r.object(), OccurredAt: r.occurredAt.UTC(), Outcome: gen.Outcome(r.outcome),
		Project: r.projectRef(), RecordedAt: r.recordedAt.UTC(), Severity: gen.Severity(r.severity),
		Source: gen.AuditEventSummarySource(r.source), SourceIp: r.sourceIP, Summary: ptr(auditSummaryText(r.eventType)),
	}
}

func auditJSONMap(s *string) *map[string]any {
	if s == nil {
		return nil
	}
	m := map[string]any{}
	if json.Unmarshal([]byte(*s), &m) != nil {
		return nil
	}
	return &m
}

func auditHex(b []byte) *string {
	if len(b) == 0 {
		return nil
	}
	return ptr(hex.EncodeToString(b))
}

func (r *auditRow) detail() gen.AuditEventDetail {
	d := gen.AuditEventDetail{
		Actor: r.actor(), Category: gen.AuditEventDetailCategory(r.category), ChainSeq: r.chainSeq, Channel: ptr(auditChannel(r.source)),
		Client: r.clientRef(), Completeness: r.completeness(), CorrelationId: auditUUIDp(r.correlationID), EventType: r.eventType,
		FailureReason: r.failure, Id: *grantsUUIDPtr(r.id), Metadata: r.metaMap(), NewValue: auditJSONMap(r.newValue), Object: r.object(),
		OccurredAt: r.occurredAt.UTC(), Outcome: gen.Outcome(r.outcome), PreviousValue: auditJSONMap(r.prevValue), Project: r.projectRef(),
		RecordedAt: r.recordedAt.UTC(), RequestId: r.requestID, SchemaVersion: ptr(int(r.schemaVersion)), SessionRef: r.sessionRef,
		Severity: gen.Severity(r.severity), Source: gen.AuditEventDetailSource(r.source), SourceIp: r.sourceIP,
		Summary: ptr(auditSummaryText(r.eventType)), TransferId: auditUUIDp(r.transferID), UserAgent: r.userAgent,
	}
	d.Integrity = gen.AuditIntegrity{ChainHash: auditHex(r.chainHash), ChainSeq: r.chainSeq, ContentHash: hex.EncodeToString(r.contentHash),
		PrevHash: auditHex(r.prevHash), Sealed: r.chainSeq != nil, SealedAt: r.sealedAt}
	return d
}

// ---------------------------------------------------------- accessed marker

var (
	auditAccessSeen  sync.Map
	auditAccessCount atomic.Int64
)

// auditNoteAccess emits audit.accessed the first time a session reads the audit
// log. It fails closed: when the event cannot be written the read is refused.
func (s *Server) auditNoteAccess(ctx context.Context) error {
	sess, ok := authn.SessionFromContext(ctx)
	if !ok {
		return errUnauthenticated()
	}
	if _, seen := auditAccessSeen.Load(sess.ID); seen {
		return nil
	}
	ev := auditlog.New(ctx, "audit.accessed", audit.OutcomeSuccess)
	if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
		return mapErr(err)
	}
	if auditAccessCount.Add(1) > 20000 {
		auditAccessSeen.Clear()
		auditAccessCount.Store(0)
	}
	auditAccessSeen.Store(sess.ID, struct{}{})
	return nil
}

// ---------------------------------------------------------------- events

// ListAuditEvents implements GET /admin/audit/events.
func (s *Server) ListAuditEvents(ctx context.Context, req gen.ListAuditEventsRequestObject) (gen.ListAuditEventsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapAuditView); err != nil {
		return nil, err
	}
	f, err := auditFilterFromParams(req.Params)
	if err != nil {
		return nil, err
	}
	cur, err := auditDecodeCursor(req.Params.Cursor, 2)
	if err != nil {
		return nil, err
	}
	if err := s.auditNoteAccess(ctx); err != nil {
		return nil, err
	}
	limit := auditLimit(req.Params.Limit)
	var args []any
	conds := f.where(&args)
	countConds := append([]string(nil), conds...)
	countArgs := append([]any(nil), args...)
	if cur != nil {
		us, err := strconv.ParseInt(cur[0], 10, 64)
		if err != nil || !ids.Valid(cur[1]) {
			return nil, auditBadCursor()
		}
		args = append(args, time.UnixMicro(us).UTC(), cur[1])
		conds = append(conds, fmt.Sprintf("(e.recorded_at, e.id) < ($%d::timestamptz, $%d::uuid)", len(args)-1, len(args)))
	}
	q := auditSelect
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit+1)
	q += fmt.Sprintf(" ORDER BY e.recorded_at DESC, e.id DESC LIMIT $%d", len(args))
	rows, err := s.d.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	page := gen.AuditEventPage{Items: []gen.AuditEventSummary{}}
	var last auditRow
	for rows.Next() {
		var r auditRow
		if err := r.scan(rows); err != nil {
			return nil, mapErr(err)
		}
		if len(page.Items) == limit {
			page.NextCursor = ptr(auditEncodeCursor(strconv.FormatInt(last.recordedAt.UnixMicro(), 10), last.id))
			break
		}
		page.Items = append(page.Items, r.summary())
		last = r
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	rows.Close()
	if req.Params.IncludeTotal != nil && *req.Params.IncludeTotal && f.from != nil && f.to != nil {
		cq := "SELECT count(*) FROM audit.events e"
		if len(countConds) > 0 {
			cq += " WHERE " + strings.Join(countConds, " AND ")
		}
		var n int64
		if err := s.d.DB.QueryRow(ctx, cq, countArgs...).Scan(&n); err != nil {
			return nil, mapErr(err)
		}
		page.TotalEstimate = &n
	}
	return gen.ListAuditEvents200JSONResponse(page), nil
}

// GetAuditEvent implements GET /admin/audit/events/{event_id}.
func (s *Server) GetAuditEvent(ctx context.Context, req gen.GetAuditEventRequestObject) (gen.GetAuditEventResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapAuditView); err != nil {
		return nil, err
	}
	rows, err := s.d.DB.Query(ctx, auditSelect+" WHERE e.id = $1::uuid LIMIT 1", auditOpenUUID(req.EventId))
	if err != nil {
		return nil, mapErr(err)
	}
	var r auditRow
	found := false
	for rows.Next() {
		if err := r.scan(rows); err != nil {
			rows.Close()
			return nil, mapErr(err)
		}
		found = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	if !found {
		return nil, errNotFound()
	}
	d := r.detail()
	if r.chainSeq != nil {
		var cp *int64
		if err := s.d.DB.QueryRow(ctx, `SELECT min(chain_seq) FROM audit.checkpoints WHERE chain_seq >= $1`, *r.chainSeq).Scan(&cp); err != nil {
			return nil, mapErr(err)
		}
		d.Integrity.CheckpointSeq = cp
		var okTo, badFrom *int64
		if err := s.d.DB.QueryRow(ctx, `SELECT max(to_seq) FILTER (WHERE result = 'ok'), min(first_bad_seq) FILTER (WHERE result = 'mismatch')
			FROM audit.verification_runs WHERE finished_at IS NOT NULL`).Scan(&okTo, &badFrom); err != nil {
			return nil, mapErr(err)
		}
		v := gen.AuditIntegrityVerificationUnverified
		switch {
		case badFrom != nil && *badFrom <= *r.chainSeq:
			v = gen.AuditIntegrityVerificationMismatch
		case okTo != nil && *okTo >= *r.chainSeq:
			v = gen.AuditIntegrityVerificationVerified
		}
		d.Integrity.Verification = &v
	}
	return gen.GetAuditEvent200JSONResponse(d), nil
}

// ListAuditEventTypes implements GET /admin/audit/event-types.
func (s *Server) ListAuditEventTypes(ctx context.Context, _ gen.ListAuditEventTypesRequestObject) (gen.ListAuditEventTypesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapAuditView); err != nil {
		return nil, err
	}
	defs := audit.Defs()
	items := make([]gen.EventTypeInfo, 0, len(defs))
	for _, d := range defs {
		items = append(items, gen.EventTypeInfo{Category: d.Category, ClientVisible: d.ClientVisible, DefaultSeverity: gen.Severity(d.Severity),
			Description: ptr(auditSummaryText(d.Type)), EventType: d.Type})
	}
	return gen.ListAuditEventTypes200JSONResponse{Items: items}, nil
}

// ---------------------------------------------------------------- status

type (
	auditLastCP = struct {
		AnchoredAt *time.Time `json:"anchored_at"`
		ChainSeq   *int64     `json:"chain_seq,omitempty"`
		SignedAt   *time.Time `json:"signed_at,omitempty"`
	}
	auditKillState = struct {
		Active bool       `json:"active"`
		Reason *string    `json:"reason"`
		Since  *time.Time `json:"since"`
	}
	auditMetric = struct {
		Detail *string                     `json:"detail"`
		Key    string                      `json:"key"`
		Level  gen.AuditHealthMetricsLevel `json:"level"`
		Unit   *string                     `json:"unit,omitempty"`
		Value  float32                     `json:"value"`
	}
)

// auditKillSwitchOf maps the monitor state; nil means unknown (no field).
func (s *Server) auditKillSwitchOf() (*auditKillState, killswitch.State, bool) {
	if s.d.Kill == nil {
		return nil, killswitch.State{}, false
	}
	st := s.d.Kill.State()
	ks := &auditKillState{Active: st.Level == killswitch.Tripped}
	if st.Reason != "" {
		ks.Reason = ptr(st.Reason)
	}
	if !st.Since.IsZero() {
		ks.Since = ptr(st.Since.UTC())
	}
	return ks, st, true
}

type auditRuns struct {
	lastResult   string
	lastAt       *time.Time
	lastBad      *int64
	lastVerified *int64
	running      bool
	pending      bool
}

func (s *Server) auditRunsState(ctx context.Context) (auditRuns, error) {
	var a auditRuns
	err := s.d.DB.QueryRow(ctx, `SELECT COALESCE(r.result, ''), r.finished_at, r.first_bad_seq,
		(SELECT max(to_seq) FROM audit.verification_runs WHERE result = 'ok'),
		EXISTS (SELECT 1 FROM audit.verification_runs WHERE result = 'running' AND started_at > now() - make_interval(secs => $1))
		FROM (SELECT 1) one LEFT JOIN LATERAL (SELECT result, finished_at, first_bad_seq FROM audit.verification_runs
		  WHERE finished_at IS NOT NULL ORDER BY finished_at DESC LIMIT 1) r ON true`, auditVerifyWindow.Seconds()).
		Scan(&a.lastResult, &a.lastAt, &a.lastBad, &a.lastVerified, &a.running)
	if err != nil {
		return a, err
	}
	_, pend, err := s.auditPendingRequest(ctx, s.d.DB)
	a.pending = pend
	return a, err
}

func (s *Server) auditStatus(ctx context.Context) (gen.AuditStatus, error) {
	st := gen.AuditStatus{}
	lag, err := sealer.GetLag(ctx, s.d.DB)
	if err != nil {
		return st, err
	}
	st.UnsealedCount = int(lag.Backlog)
	if lag.Backlog > 0 {
		st.OldestUnsealedAgeSeconds = ptr(int(lag.Oldest.Seconds()))
	}
	runs, err := s.auditRunsState(ctx)
	if err != nil {
		return st, err
	}
	st.LastVerificationAt, st.FirstBadSeq, st.LastVerifiedSeq = runs.lastAt, nil, runs.lastVerified
	switch {
	case runs.running || runs.pending:
		st.State = gen.AuditStatusStateVerifying
	case runs.lastResult == "ok":
		st.State = gen.AuditStatusStateVerified
	case runs.lastResult == "mismatch":
		st.State, st.FirstBadSeq = gen.AuditStatusStateMismatch, runs.lastBad
	case runs.lastResult == "error":
		st.State = gen.AuditStatusStateError
	default:
		st.State = gen.AuditStatusStateUnverified
	}
	cp, err := s.auditLastCheckpoint(ctx)
	if err != nil {
		return st, err
	}
	st.LastCheckpoint = cp
	if ks, _, ok := s.auditKillSwitchOf(); ok {
		st.KillSwitch = ks
	}
	return st, nil
}

func (s *Server) auditLastCheckpoint(ctx context.Context) (*auditLastCP, error) {
	var seq int64
	var created time.Time
	var anchored *time.Time
	err := s.d.DB.QueryRow(ctx, `SELECT c.chain_seq, c.created_at, COALESCE(c.anchored_at, (SELECT max(a.anchored_at) FROM audit.checkpoint_anchors a WHERE a.chain_seq = c.chain_seq))
		FROM audit.checkpoints c ORDER BY c.chain_seq DESC LIMIT 1`).Scan(&seq, &created, &anchored)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if anchored != nil {
		anchored = ptr(anchored.UTC())
	}
	return &auditLastCP{AnchoredAt: anchored, ChainSeq: &seq, SignedAt: ptr(created.UTC())}, nil
}

// GetAuditStatus implements GET /admin/audit/status.
func (s *Server) GetAuditStatus(ctx context.Context, _ gen.GetAuditStatusRequestObject) (gen.GetAuditStatusResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapAuditView); err != nil {
		return nil, err
	}
	st, err := s.auditStatus(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetAuditStatus200JSONResponse(st), nil
}

// GetAuditHealth implements GET /admin/audit/health.
func (s *Server) GetAuditHealth(ctx context.Context, _ gen.GetAuditHealthRequestObject) (gen.GetAuditHealthResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapAuditView); err != nil {
		return nil, err
	}
	st, err := s.auditStatus(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	h := gen.AuditHealth{Status: st, Metrics: []auditMetric{}}
	lvl := func(v float64, warn, crit float64) gen.AuditHealthMetricsLevel {
		switch {
		case v >= crit:
			return gen.AuditHealthMetricsLevelCritical
		case v >= warn:
			return gen.AuditHealthMetricsLevelWarning
		}
		return gen.AuditHealthMetricsLevelOk
	}
	oldest := 0.0
	if st.OldestUnsealedAgeSeconds != nil {
		oldest = float64(*st.OldestUnsealedAgeSeconds)
	}
	h.Metrics = append(h.Metrics,
		auditMetric{Key: "sealer_backlog", Value: float32(st.UnsealedCount), Unit: ptr("events"), Level: lvl(oldest, 30, 60),
			Detail: ptr(fmt.Sprintf("oldest unsealed event is %.0f s old", oldest))})
	cpAge := 0.0
	cpDetail := "no checkpoint yet"
	if st.LastCheckpoint != nil && st.LastCheckpoint.SignedAt != nil {
		cpAge = s.now().Sub(*st.LastCheckpoint.SignedAt).Seconds()
		cpDetail = "age of the last signed checkpoint"
	}
	cpLevel := lvl(cpAge, 7200, 4*7200)
	if st.LastCheckpoint == nil && st.UnsealedCount == 0 {
		cpLevel = gen.AuditHealthMetricsLevelOk
	}
	h.Metrics = append(h.Metrics, auditMetric{Key: "checkpoint_age", Value: float32(cpAge), Unit: ptr("seconds"), Level: cpLevel, Detail: &cpDetail})
	anchorAge, anchorDetail := 0.0, "no anchored checkpoint yet"
	if st.LastCheckpoint != nil && st.LastCheckpoint.AnchoredAt != nil {
		anchorAge, anchorDetail = s.now().Sub(*st.LastCheckpoint.AnchoredAt).Seconds(), "age of the last anchored checkpoint"
	}
	h.Metrics = append(h.Metrics, auditMetric{Key: "anchor_age", Value: float32(anchorAge), Unit: ptr("seconds"), Level: gen.AuditHealthMetricsLevelOk, Detail: &anchorDetail})
	km := auditMetric{Key: "kill_switch"}
	if _, ks, ok := s.auditKillSwitchOf(); !ok {
		km.Level, km.Detail = gen.AuditHealthMetricsLevelWarning, ptr("unknown")
	} else {
		switch ks.Level {
		case killswitch.Tripped:
			km.Level, km.Value = gen.AuditHealthMetricsLevelCritical, 1
		case killswitch.Degraded:
			km.Level = gen.AuditHealthMetricsLevelWarning
		default:
			km.Level = gen.AuditHealthMetricsLevelOk
		}
		if ks.Reason != "" {
			km.Detail = ptr(ks.Reason)
		} else {
			km.Detail = ptr(string(ks.Level))
		}
	}
	h.Metrics = append(h.Metrics, km)
	return gen.GetAuditHealth200JSONResponse(h), nil
}

// ------------------------------------------------------------ verification

func auditRunFrom(rows pgx.Row) (gen.VerificationRun, error) {
	var id, result string
	var started time.Time
	var finished *time.Time
	var from, to, bad *int64
	var detail *string
	if err := rows.Scan(&id, &started, &finished, &from, &to, &result, &bad, &detail); err != nil {
		return gen.VerificationRun{}, err
	}
	if finished != nil {
		finished = ptr(finished.UTC())
	}
	return gen.VerificationRun{Id: *grantsUUIDPtr(id), StartedAt: started.UTC(), FinishedAt: finished, FromSeq: from, ToSeq: to,
		Result: gen.VerificationRunResult(result), FirstBadSeq: bad, Detail: auditJSONMap(detail)}, nil
}

const auditRunCols = `SELECT id::text, started_at, finished_at, from_seq, to_seq, result, first_bad_seq, detail::text FROM audit.verification_runs`

func (s *Server) auditVerifyCaps(ctx context.Context) error {
	_, err := s.grantsRequireAny(ctx, authz.CapAuditView, authz.CapAuditVerify)
	return err
}

// ListVerificationRuns implements GET /admin/audit/verification-runs.
func (s *Server) ListVerificationRuns(ctx context.Context, req gen.ListVerificationRunsRequestObject) (gen.ListVerificationRunsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if err := s.auditVerifyCaps(ctx); err != nil {
		return nil, err
	}
	cur, err := auditDecodeCursor(req.Params.Cursor, 1)
	if err != nil {
		return nil, err
	}
	limit := auditLimit(req.Params.Limit)
	q, args := auditRunCols, []any{}
	if cur != nil {
		if !ids.Valid(cur[0]) {
			return nil, auditBadCursor()
		}
		q += " WHERE id < $1::uuid"
		args = append(args, cur[0])
	}
	args = append(args, limit+1)
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d", len(args))
	rows, err := s.d.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	page := gen.VerificationRunPage{Items: []gen.VerificationRun{}}
	for rows.Next() {
		r, err := auditRunFrom(rows)
		if err != nil {
			return nil, mapErr(err)
		}
		if len(page.Items) == limit {
			page.NextCursor = ptr(auditEncodeCursor(auditOpenUUID(page.Items[len(page.Items)-1].Id)))
			break
		}
		page.Items = append(page.Items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return gen.ListVerificationRuns200JSONResponse(page), nil
}

type auditVerifyRequest struct {
	ID          string    `json:"id"`
	RequestedAt time.Time `json:"requested_at"`
	RequestedBy string    `json:"requested_by"`
	Full        bool      `json:"full"`
	FromSeq     int64     `json:"from_seq,omitempty"`
}

// auditPendingRequest returns the stored request and whether it is still waiting
// for the worker (no run started since it was made, and it is not stale).
func (s *Server) auditPendingRequest(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (auditVerifyRequest, bool, error) {
	var raw []byte
	var r auditVerifyRequest
	err := db.QueryRow(ctx, `SELECT value FROM app.settings WHERE section = $1`, auditVerifyRequestSection).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if json.Unmarshal(raw, &r) != nil || r.ID == "" {
		return r, false, nil
	}
	if s.now().Sub(r.RequestedAt) > auditVerifyWindow {
		return r, false, nil
	}
	var started bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit.verification_runs WHERE started_at >= $1)`, r.RequestedAt).Scan(&started); err != nil {
		return r, false, err
	}
	return r, !started, nil
}

// StartVerification implements POST /admin/audit/verification-runs.
func (s *Server) StartVerification(ctx context.Context, req gen.StartVerificationRequestObject) (gen.StartVerificationResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapAuditVerify)
	if err != nil {
		return nil, err
	}
	r := auditVerifyRequest{ID: audit.NewUUIDv7(s.now()), RequestedAt: s.now().UTC().Truncate(time.Microsecond), RequestedBy: subj.User.ID}
	if b := req.Body; b != nil {
		if b.FromSeq != nil {
			if *b.FromSeq < 0 {
				return nil, validation("from_seq", "invalid", "from_seq must not be negative")
			}
			r.FromSeq = *b.FromSeq
		}
		r.Full = b.Full != nil && *b.Full
	}
	raw, _ := json.Marshal(r)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		// Serialise concurrent requests on the settings row.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, auditVerifyRequestSection); err != nil {
			return err
		}
		var running bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit.verification_runs WHERE result = 'running' AND started_at > now() - make_interval(secs => $1))`,
			auditVerifyWindow.Seconds()).Scan(&running); err != nil {
			return err
		}
		_, pending, err := s.auditPendingRequest(ctx, tx)
		if err != nil {
			return err
		}
		if running || pending {
			return &ProblemError{Status: http.StatusConflict, Code: "verification_running"}
		}
		uid := ids.MustParse(subj.User.ID)
		_, err = tx.Exec(ctx, `INSERT INTO app.settings (section, value, version, updated_at, updated_by) VALUES ($1, $2::jsonb, 1, now(), $3)
			ON CONFLICT (section) DO UPDATE SET value = EXCLUDED.value, version = app.settings.version + 1, updated_at = now(), updated_by = EXCLUDED.updated_by`,
			auditVerifyRequestSection, string(raw), uid)
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.StartVerification202JSONResponse(gen.VerificationRun{Id: *grantsUUIDPtr(r.ID), StartedAt: r.RequestedAt, Result: gen.VerificationRunResultRunning,
		FromSeq: auditSeqPtr(r.FromSeq)}), nil
}

func auditSeqPtr(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	return &v
}

// GetVerificationRun implements GET /admin/audit/verification-runs/{run_id}.
func (s *Server) GetVerificationRun(ctx context.Context, req gen.GetVerificationRunRequestObject) (gen.GetVerificationRunResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if err := s.auditVerifyCaps(ctx); err != nil {
		return nil, err
	}
	id := auditOpenUUID(req.RunId)
	run, err := auditRunFrom(s.d.DB.QueryRow(ctx, auditRunCols+" WHERE id = $1::uuid", id))
	if err == nil {
		return gen.GetVerificationRun200JSONResponse(run), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, mapErr(err)
	}
	// The id of a request the worker has not started yet, or has started under its own run id.
	r, _, perr := s.auditPendingRequest(ctx, s.d.DB)
	if perr != nil {
		return nil, mapErr(perr)
	}
	if r.ID != id || s.now().Sub(r.RequestedAt) > auditVerifyWindow {
		return nil, errNotFound()
	}
	run, err = auditRunFrom(s.d.DB.QueryRow(ctx, auditRunCols+" WHERE started_at >= $1 ORDER BY started_at LIMIT 1", r.RequestedAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.GetVerificationRun200JSONResponse(gen.VerificationRun{Id: req.RunId, StartedAt: r.RequestedAt.UTC(), Result: gen.VerificationRunResultRunning,
			FromSeq: auditSeqPtr(r.FromSeq)}), nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	run.Id = req.RunId
	return gen.GetVerificationRun200JSONResponse(run), nil
}

// ------------------------------------------------------------- kill switch

// DeactivateKillSwitch implements POST /admin/audit/kill-switch/deactivate.
//
// The Monitor re-evaluates the audit store itself and releases the switch as
// soon as the cause is gone; there is no operator override. The endpoint is
// the operator's acknowledgement: it refuses (409 audit_unhealthy) while the
// monitor is still tripped, otherwise it records the deactivation.
func (s *Server) DeactivateKillSwitch(ctx context.Context, _ gen.DeactivateKillSwitchRequestObject) (gen.DeactivateKillSwitchResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapAuditSettings)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	if s.d.Kill == nil {
		return nil, auditUnavailable()
	}
	st := s.d.Kill.State()
	if st.Level == killswitch.Tripped {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "audit_unhealthy", Detail: st.Reason}
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "security.kill_switch.deactivated", audit.OutcomeSuccess,
			auditlog.Meta("deactivated_by", subj.User.DisplayName)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	status, err := s.auditStatus(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.DeactivateKillSwitch200JSONResponse(status), nil
}

// ------------------------------------------------------------------ export

// ExportAudit implements POST /admin/audit/export (streaming; never buffered).
func (s *Server) ExportAudit(ctx context.Context, req gen.ExportAuditRequestObject) (gen.ExportAuditResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapAuditExport)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "request body required")
	}
	format := req.Body.Format
	switch format {
	case gen.Csv, gen.Jsonl, gen.Bundle:
	default:
		return nil, validation("format", "invalid", "format must be csv, jsonl or bundle")
	}
	f, err := auditFilterFromBody(req.Body.Filter)
	if err != nil {
		return nil, err
	}
	if format == gen.Bundle && !f.empty() {
		return nil, validation("filter", "bundle_range_only", "a bundle is a contiguous chain segment: only from and to apply")
	}
	if ok, retry := s.limits.allow("audit-export|"+subj.User.ID, 5, time.Minute); !ok {
		return nil, tooMany("rate_limited", retry)
	}

	// Prepare everything that can fail before the stream starts.
	var stream func(w io.Writer) error
	var ext, ctype string
	switch format {
	case gen.Bundle:
		ext, ctype = "zip", "application/zip"
		stream, err = s.auditBundleStream(ctx, f)
		if err != nil {
			return nil, err
		}
	case gen.Jsonl:
		ext, ctype = "jsonl", "application/x-ndjson"
		stream = func(w io.Writer) error { return s.auditRowsStream(ctx, f, w, false) }
	default:
		ext, ctype = "csv", "text/csv"
		stream = func(w io.Writer) error { return s.auditRowsStream(ctx, f, w, true) }
	}

	// Audit-of-audit: the export and its filter are recorded before any byte is sent.
	err = s.tx(ctx, func(tx pgx.Tx) error {
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "audit.exported", audit.OutcomeSuccess,
			auditlog.Meta("format", string(format)), auditlog.Meta("filter", f.asMap())))
	})
	if err != nil {
		return nil, mapErr(err)
	}

	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(stream(pw)) }()
	now := s.now()
	to := f.to
	if to == nil {
		to = &now
	}
	name := "audit-" + auditStamp(f.from, "start") + "-" + auditStamp(to, "") + "." + ext
	h := gen.ExportAudit200ResponseHeaders{ContentDisposition: ptr(`attachment; filename="` + name + `"`)}
	switch ctype {
	case "application/zip":
		return gen.ExportAudit200ApplicationzipResponse{Body: pr, Headers: h}, nil
	case "text/csv":
		return gen.ExportAudit200TextcsvResponse{Body: pr, Headers: h}, nil
	}
	return gen.ExportAudit200ApplicationxNdjsonResponse{Body: pr, Headers: h}, nil
}

func auditStamp(t *time.Time, def string) string {
	if t == nil {
		return def
	}
	return t.UTC().Format("20060102T150405Z")
}

// auditCSVCell neutralises spreadsheet formula injection.
func auditCSVCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func auditS(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (s *Server) auditRowsStream(ctx context.Context, f auditFilter, w io.Writer, asCSV bool) error {
	var args []any
	conds := f.where(&args)
	q := auditSelect
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY e.recorded_at, e.id"
	rows, err := s.d.DB.Query(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var cw *csv.Writer
	var enc *json.Encoder
	if asCSV {
		cw = csv.NewWriter(w)
		_ = cw.Write([]string{"id", "recorded_at", "occurred_at", "event_type", "category", "outcome", "severity", "actor_type", "actor_user_id",
			"actor_username", "client_id", "project_id", "object_type", "object_id", "object_name", "object_path", "target_path", "source",
			"source_ip", "session_ref", "request_id", "chain_seq", "failure_reason", "metadata"})
	} else {
		enc = json.NewEncoder(w)
	}
	for rows.Next() {
		var r auditRow
		if err := r.scan(rows); err != nil {
			return err
		}
		if asCSV {
			seq := ""
			if r.chainSeq != nil {
				seq = strconv.FormatInt(*r.chainSeq, 10)
			}
			err = cw.Write([]string{r.id, r.recordedAt.UTC().Format(time.RFC3339Nano), r.occurredAt.UTC().Format(time.RFC3339Nano), r.eventType,
				r.category, r.outcome, r.severity, r.actorType, auditS(r.actorUserID), auditCSVCell(auditS(r.actorUsername)), auditS(r.clientID), auditS(r.projectID),
				auditS(r.objectType), auditS(r.objectID), auditCSVCell(auditS(r.objectName)), auditCSVCell(auditS(r.objectPath)), auditCSVCell(auditS(r.targetPath)),
				r.source, auditS(r.sourceIP), auditS(r.sessionRef), auditS(r.requestID), seq, auditCSVCell(auditS(r.failure)), auditCSVCell(r.metadata)})
		} else {
			err = enc.Encode(r.detail())
		}
		if err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if cw != nil {
		cw.Flush()
		return cw.Error()
	}
	return nil
}

// auditBundleStream resolves the chain segment up front (errors surface as problems)
// and returns the function that writes the zip.
func (s *Server) auditBundleStream(ctx context.Context, f auditFilter) (func(io.Writer) error, error) {
	var first, last *int64
	var from, to any
	if f.from != nil {
		from = f.from.UTC()
	}
	if f.to != nil {
		to = f.to.UTC()
	}
	if err := s.d.DB.QueryRow(ctx, `SELECT min(chain_seq), max(chain_seq) FROM audit.events WHERE chain_seq IS NOT NULL
		AND ($1::timestamptz IS NULL OR recorded_at >= $1) AND ($2::timestamptz IS NULL OR recorded_at < $2)`, from, to).Scan(&first, &last); err != nil {
		return nil, mapErr(err)
	}
	if first == nil || last == nil {
		return nil, validation("from", "empty", "no sealed events in the range")
	}
	head, err := auditdb.GetHead(ctx, s.d.DB)
	if err != nil {
		return nil, mapErr(err)
	}
	prev, err := auditdb.ChainHashAt(ctx, s.d.DB, *first-1)
	if err != nil {
		return nil, mapErr(err)
	}
	cps, err := auditdb.LoadCheckpoints(ctx, s.d.DB, *first)
	if err != nil {
		return nil, mapErr(err)
	}
	hdr := audit.BundleHeader{InstallationID: head.InstallationID, Genesis: head.Genesis().String(), FirstSeq: *first, FirstPrevHash: prev.String()}
	lastSeq := *last
	return func(w io.Writer) error {
		zw := zip.NewWriter(w)
		entry, err := zw.Create("audit-bundle.jsonl")
		if err != nil {
			return err
		}
		ew, err := audit.NewExportWriter(entry, hdr)
		if err != nil {
			return err
		}
		for _, c := range cps {
			if c.ChainSeq > lastSeq {
				break
			}
			if err := ew.WriteCheckpoint(c); err != nil {
				return err
			}
		}
		for e, err := range auditdb.StreamEvents(ctx, s.d.DB, hdr.FirstSeq-1, lastSeq) {
			if err != nil {
				return err
			}
			if err := ew.WriteEvent(e); err != nil {
				return err
			}
		}
		if err := ew.Close(); err != nil {
			return err
		}
		return zw.Close()
	}, nil
}

// -------------------------------------------------- checkpoints and archives

// ListAuditCheckpoints implements GET /admin/audit/checkpoints.
func (s *Server) ListAuditCheckpoints(ctx context.Context, req gen.ListAuditCheckpointsRequestObject) (gen.ListAuditCheckpointsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapAuditView); err != nil {
		return nil, err
	}
	cur, err := auditDecodeCursor(req.Params.Cursor, 1)
	if err != nil {
		return nil, err
	}
	limit := auditLimit(req.Params.Limit)
	var after any
	if cur != nil {
		n, err := strconv.ParseInt(cur[0], 10, 64)
		if err != nil {
			return nil, auditBadCursor()
		}
		after = n
	}
	rows, err := s.d.DB.Query(ctx, `SELECT c.chain_seq, c.chain_hash, c.created_at, c.key_id,
		COALESCE(c.anchor_kind, a.sink), COALESCE(c.anchor_ref, a.ref), COALESCE(c.anchored_at, a.anchored_at)
		FROM audit.checkpoints c LEFT JOIN LATERAL (SELECT sink, ref, anchored_at FROM audit.checkpoint_anchors
		  WHERE chain_seq = c.chain_seq ORDER BY anchored_at DESC LIMIT 1) a ON true
		WHERE ($1::bigint IS NULL OR c.chain_seq < $1) ORDER BY c.chain_seq DESC LIMIT $2`, after, limit+1)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	page := gen.AuditCheckpointPage{Items: []gen.AuditCheckpoint{}}
	for rows.Next() {
		var c gen.AuditCheckpoint
		var hash []byte
		var created time.Time
		var kind, ref *string
		var at *time.Time
		if err := rows.Scan(&c.ChainSeq, &hash, &created, &c.KeyId, &kind, &ref, &at); err != nil {
			return nil, mapErr(err)
		}
		if len(page.Items) == limit {
			page.NextCursor = ptr(auditEncodeCursor(strconv.FormatInt(page.Items[len(page.Items)-1].ChainSeq, 10)))
			break
		}
		c.ChainHash, c.CreatedAt, c.AnchorKind, c.AnchorRef = hex.EncodeToString(hash), created.UTC(), kind, ref
		if at != nil {
			c.AnchoredAt = ptr(at.UTC())
		}
		page.Items = append(page.Items, c)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return gen.ListAuditCheckpoints200JSONResponse(page), nil
}

// ListAuditArchives implements GET /admin/audit/archives.
func (s *Server) ListAuditArchives(ctx context.Context, req gen.ListAuditArchivesRequestObject) (gen.ListAuditArchivesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapAuditSettings); err != nil {
		return nil, err
	}
	cur, err := auditDecodeCursor(req.Params.Cursor, 1)
	if err != nil {
		return nil, err
	}
	limit := auditLimit(req.Params.Limit)
	var after any
	if cur != nil {
		after = cur[0]
	}
	rows, err := s.d.DB.Query(ctx, `SELECT partition_name, range_start, range_end, first_seq, last_seq, event_count, exported_at, verified_at, dropped_at
		FROM audit.archives WHERE ($1::text IS NULL OR partition_name < $1) ORDER BY partition_name DESC LIMIT $2`, after, limit+1)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	page := gen.AuditArchivePage{Items: []gen.AuditArchive{}}
	for rows.Next() {
		var a gen.AuditArchive
		var rs, re, ex, ve, dr *time.Time
		if err := rows.Scan(&a.PartitionName, &rs, &re, &a.FirstSeq, &a.LastSeq, &a.EventCount, &ex, &ve, &dr); err != nil {
			return nil, mapErr(err)
		}
		if len(page.Items) == limit {
			page.NextCursor = ptr(auditEncodeCursor(page.Items[len(page.Items)-1].PartitionName))
			break
		}
		utc := func(t *time.Time) *time.Time {
			if t == nil {
				return nil
			}
			return ptr(t.UTC())
		}
		a.RangeStart, a.RangeEnd, a.ExportedAt, a.VerifiedAt, a.DroppedAt = utc(rs), utc(re), utc(ex), utc(ve), utc(dr)
		page.Items = append(page.Items, a)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return gen.ListAuditArchives200JSONResponse(page), nil
}
