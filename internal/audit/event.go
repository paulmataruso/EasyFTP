// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// SchemaVersion is the current content schema (audit.events.schema_version).
const SchemaVersion = 1

// tsLayout is the canonical timestamp form: RFC 3339, UTC, exactly six
// fractional digits (audit-system.md section 5.2).
const tsLayout = "2006-01-02T15:04:05.000000Z"

// Event mirrors a row of audit.events. For every optional text/uuid column the
// empty string means SQL NULL (and hashes as JSON null); an invalid
// SourceIP means NULL; a nil details map means NULL (Metadata: {}).
//
// Chain fields (ContentHash is written by the writer; ChainSeq, PrevHash,
// ChainHash, SealedAt only by the sealer) are not part of the hashed content,
// except that RecordedAt, ID and ChainSeq are bound into the chain hash.
type Event struct {
	ID          string // UUIDv7, lowercase
	RecordedAt  time.Time
	OccurredAt  time.Time
	ContentHash []byte // 32 bytes, SHA-256(JCS(content))

	ChainSeq  int64 // 0 = unsealed
	PrevHash  []byte
	ChainHash []byte
	SealedAt  time.Time

	EventType string
	Category  string
	Outcome   Outcome
	Severity  Severity

	ActorType     ActorType
	ActorUserID   string
	ActorUsername string
	ActorKind     string
	ActorRole     string

	ClientID  string
	ProjectID string

	ObjectType string
	ObjectID   string
	ObjectName string
	ObjectPath string
	TargetPath string

	PreviousValue map[string]any
	NewValue      map[string]any

	Source        Source
	SourceIP      netip.Addr
	UserAgent     string
	SessionRef    string
	RequestID     string
	CorrelationID string
	TransferID    string

	FailureReason string
	Metadata      map[string]any
	SchemaVer     int16
}

func ts(t time.Time) string { return t.UTC().Format(tsLayout) }

func nz(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// contentMap is the fixed field list hashed into content_hash. Every key is
// always present (null when empty) so that adding/removing a value is a change.
func (e *Event) contentMap() map[string]any {
	var ip any
	if e.SourceIP.IsValid() {
		ip = e.SourceIP.String()
	}
	md := e.Metadata
	if md == nil {
		md = map[string]any{}
	}
	ver := int(e.SchemaVer)
	if ver == 0 {
		ver = SchemaVersion
	}
	pv, nv := any(nil), any(nil)
	if e.PreviousValue != nil {
		pv = e.PreviousValue
	}
	if e.NewValue != nil {
		nv = e.NewValue
	}
	return map[string]any{
		"id": e.ID, "occurred_at": ts(e.OccurredAt),
		"event_type": e.EventType, "category": e.Category,
		"outcome": string(e.Outcome), "severity": string(e.Severity),
		"actor_type": string(e.ActorType), "actor_user_id": nz(e.ActorUserID), "actor_username": nz(e.ActorUsername),
		"actor_kind": nz(e.ActorKind), "actor_role": nz(e.ActorRole),
		"client_id": nz(e.ClientID), "project_id": nz(e.ProjectID),
		"object_type": nz(e.ObjectType), "object_id": nz(e.ObjectID), "object_name": nz(e.ObjectName),
		"object_path": nz(e.ObjectPath), "target_path": nz(e.TargetPath),
		"previous_value": pv, "new_value": nv,
		"source": string(e.Source), "source_ip": ip, "user_agent": nz(e.UserAgent),
		"session_ref": nz(e.SessionRef), "request_id": nz(e.RequestID),
		"correlation_id": nz(e.CorrelationID), "transfer_id": nz(e.TransferID),
		"failure_reason": nz(e.FailureReason), "metadata": md, "schema_version": ver,
	}
}

// CanonicalContent returns JCS(content fields). It fails if the details contain
// a float, an out-of-range integer, NUL or invalid UTF-8.
func (e *Event) CanonicalContent() ([]byte, error) {
	if err := checkStrings(e); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(e.contentMap())
	if err != nil {
		return nil, fmt.Errorf("audit: marshal content: %w", err)
	}
	return Canonicalize(raw)
}

// ComputeContentHash returns SHA-256(JCS(content)).
func (e *Event) ComputeContentHash() (Hash, error) {
	c, err := e.CanonicalContent()
	if err != nil {
		return Hash{}, err
	}
	return sha256.Sum256(c), nil
}

// checkStrings rejects invalid UTF-8 up front: encoding/json would silently
// replace it with U+FFFD and hide the difference.
func checkStrings(e *Event) error {
	for _, s := range []string{e.ID, e.EventType, e.Category, string(e.Outcome), string(e.Severity), string(e.ActorType),
		e.ActorUserID, e.ActorUsername, e.ActorKind, e.ActorRole, e.ClientID, e.ProjectID, e.ObjectType, e.ObjectID,
		e.ObjectName, e.ObjectPath, e.TargetPath, string(e.Source), e.UserAgent, e.SessionRef, e.RequestID,
		e.CorrelationID, e.TransferID, e.FailureReason} {
		if !utf8.ValidString(s) {
			return fmt.Errorf("%w: invalid UTF-8 in text field", ErrCanonical)
		}
	}
	for _, m := range []map[string]any{e.PreviousValue, e.NewValue, e.Metadata} {
		if err := checkUTF8Tree(m, 0); err != nil {
			return err
		}
	}
	return nil
}

func checkUTF8Tree(v any, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("%w: nesting deeper than %d", ErrCanonical, maxDepth)
	}
	switch x := v.(type) {
	case string:
		if !utf8.ValidString(x) {
			return fmt.Errorf("%w: invalid UTF-8 in details", ErrCanonical)
		}
	case map[string]any:
		for k, e := range x {
			if !utf8.ValidString(k) {
				return fmt.Errorf("%w: invalid UTF-8 in details key", ErrCanonical)
			}
			if err := checkUTF8Tree(e, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range x {
			if err := checkUTF8Tree(e, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// Redact scrubs secrets from the details maps and the free-text fields
// (failure_reason, user_agent). Idempotent. Paths and names are left intact.
func (e *Event) Redact() error {
	var err error
	if e.PreviousValue, err = RedactMap(e.PreviousValue); err != nil {
		return err
	}
	if e.NewValue, err = RedactMap(e.NewValue); err != nil {
		return err
	}
	if e.Metadata, err = RedactMap(e.Metadata); err != nil {
		return err
	}
	e.FailureReason = RedactString(e.FailureReason)
	e.UserAgent = RedactString(e.UserAgent)
	return nil
}

// Prepare is the writer pipeline: normalise, redact, validate against the
// catalogue and compute ContentHash. The result is ready for INSERT.
// RecordedAt may be zero (the database clock fills it); chain fields must be
// unset.
func (e *Event) Prepare() error {
	e.OccurredAt = e.OccurredAt.UTC().Truncate(time.Microsecond)
	if !e.RecordedAt.IsZero() {
		e.RecordedAt = e.RecordedAt.UTC().Truncate(time.Microsecond)
	}
	if e.SchemaVer == 0 {
		e.SchemaVer = SchemaVersion
	}
	if e.Metadata == nil {
		e.Metadata = map[string]any{}
	}
	if err := e.Redact(); err != nil {
		return err
	}
	if e.ChainSeq != 0 || len(e.PrevHash) != 0 || len(e.ChainHash) != 0 || !e.SealedAt.IsZero() {
		return errors.New("audit: writer must not set chain fields")
	}
	if err := e.Validate(); err != nil {
		return err
	}
	h, err := e.ComputeContentHash()
	if err != nil {
		return err
	}
	e.ContentHash = h[:]
	return nil
}

// ValidationError lists every problem found in an event.
type ValidationError struct{ Problems []string }

func (v *ValidationError) Error() string {
	return "audit: invalid event: " + strings.Join(v.Problems, "; ")
}

func (e *Event) fieldValue(name string) string {
	switch name {
	case FClientID:
		return e.ClientID
	case FProjectID:
		return e.ProjectID
	case FObjectType:
		return e.ObjectType
	case FObjectID:
		return e.ObjectID
	case FObjectPath:
		return e.ObjectPath
	case FTargetPath:
		return e.TargetPath
	case FTransferID:
		return e.TransferID
	case FCorrelationID:
		return e.CorrelationID
	case FSessionRef:
		return e.SessionRef
	case FSourceIP:
		if e.SourceIP.IsValid() {
			return e.SourceIP.String()
		}
	}
	return ""
}

// Validate checks the event against its catalogue declaration and the column
// constraints of database.md section 5. It does not check chain fields.
func (e *Event) Validate() error {
	var p []string
	add := func(f string, a ...any) { p = append(p, fmt.Sprintf(f, a...)) }

	d, ok := Lookup(e.EventType)
	switch {
	case ok:
	case IsReserved(e.EventType):
		add("event_type %q is reserved but not yet defined", e.EventType)
	default:
		add("event_type %q is not in the catalogue", e.EventType)
	}
	if ok && e.Category != d.Category {
		add("category %q does not match %q declared for %s", e.Category, d.Category, e.EventType)
	}
	if !slices.Contains(allCategories, e.Category) {
		add("unknown category %q", e.Category)
	}
	if !IsUUIDv7(e.ID) {
		add("id must be a lowercase UUIDv7")
	}
	for name, v := range map[string]string{"actor_user_id": e.ActorUserID, "client_id": e.ClientID, "project_id": e.ProjectID,
		"object_id": e.ObjectID, "correlation_id": e.CorrelationID, "transfer_id": e.TransferID} {
		if v != "" {
			if _, err := parseUUID(v); err != nil {
				add("%s: %v", name, err)
			}
		}
	}
	if !slices.Contains(allOutcomes, e.Outcome) {
		add("invalid outcome %q", e.Outcome)
	}
	if !slices.Contains(allSeverities, e.Severity) {
		add("invalid severity %q", e.Severity)
	}
	if !slices.Contains(allActors, e.ActorType) {
		add("invalid actor_type %q", e.ActorType)
	}
	if !slices.Contains(allSources, e.Source) {
		add("invalid source %q", e.Source)
	}
	if e.OccurredAt.IsZero() {
		add("occurred_at is required")
	}
	if y := e.OccurredAt.UTC().Year(); !e.OccurredAt.IsZero() && (y < 2000 || y > 9999) {
		add("occurred_at year out of range")
	}
	if e.SourceIP.IsValid() && e.SourceIP.Zone() != "" {
		add("source_ip must not carry a zone")
	}
	if e.ActorType == ActorUser && e.ActorUserID == "" {
		add("actor_type=user requires actor_user_id")
	}
	if e.ActorType != ActorUser && e.ActorUserID != "" {
		add("actor_user_id only valid for actor_type=user")
	}
	if e.SchemaVer < 1 {
		add("schema_version must be >= 1")
	}
	for name, v := range map[string]string{"actor_username": e.ActorUsername, "actor_kind": e.ActorKind, "actor_role": e.ActorRole,
		"object_type": e.ObjectType, "object_name": e.ObjectName, "object_path": e.ObjectPath, "target_path": e.TargetPath,
		"user_agent": e.UserAgent, "session_ref": e.SessionRef, "request_id": e.RequestID, "failure_reason": e.FailureReason, "event_type": e.EventType} {
		if strings.ContainsRune(v, 0) {
			add("%s contains NUL", name)
		}
		if !utf8.ValidString(v) {
			add("%s is not valid UTF-8", name)
		}
	}
	if ok {
		if !slices.Contains(d.ActorTypes, e.ActorType) {
			add("actor_type %q not allowed for %s (allowed: %v)", e.ActorType, e.EventType, d.ActorTypes)
		}
		if !slices.Contains(d.Outcomes, e.Outcome) {
			add("outcome %q not allowed for %s (allowed: %v)", e.Outcome, e.EventType, d.Outcomes)
		}
		for _, f := range d.RequiredFields {
			if e.fieldValue(f) == "" {
				add("%s is required for %s", f, e.EventType)
			}
		}
		for _, k := range d.RequiredMetadata {
			if _, present := e.Metadata[k]; !present {
				add("metadata.%s is required for %s", k, e.EventType)
			}
		}
		for k, v := range e.Metadata {
			if !d.allowsMetadata(k) {
				add("metadata key %q is not allowed for %s", k, e.EventType)
			}
			if en, has := d.MetadataEnums[k]; has {
				if s, isStr := v.(string); !isStr || !slices.Contains(en, s) {
					add("metadata.%s must be one of %v", k, en)
				}
			}
		}
	}
	switch e.Outcome {
	case OutcomeFailure, OutcomeDenied, OutcomeUnknown:
		if e.FailureReason == "" {
			add("failure_reason is required when outcome is %s", e.Outcome)
		}
	}
	for name, m := range map[string]map[string]any{"previous_value": e.PreviousValue, "new_value": e.NewValue, "metadata": e.Metadata} {
		if m == nil {
			continue
		}
		if err := checkDetailTypes(m, 0); err != nil {
			add("%s: %v", name, err)
		}
	}
	if len(p) > 0 {
		slices.Sort(p)
		return &ValidationError{Problems: p}
	}
	if _, err := e.CanonicalContent(); err != nil {
		return err
	}
	return nil
}

// checkDetailTypes enforces "strings, integers, booleans, null, arrays and
// objects; no floats" and rejects NUL early with a precise message.
func checkDetailTypes(v any, depth int) error {
	if depth > maxDepth {
		return errors.New("nesting too deep")
	}
	switch x := v.(type) {
	case nil, bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		if s, ok := x.(string); ok && strings.ContainsRune(s, 0) {
			return errors.New("NUL character")
		}
	case json.Number:
		if _, err := Canonicalize([]byte(x)); err != nil {
			return fmt.Errorf("number %q not an allowed integer", string(x))
		}
	case float32, float64:
		return fmt.Errorf("floats are not allowed (got %v)", x)
	case map[string]any:
		for k, e := range x {
			if strings.ContainsRune(k, 0) {
				return errors.New("NUL character in key")
			}
			if err := checkDetailTypes(e, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range x {
			if err := checkDetailTypes(e, depth+1); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported type %T", v)
	}
	return nil
}

// ---- JSON wire form (export / API) ----

type wireEvent struct {
	ID            string         `json:"id"`
	RecordedAt    string         `json:"recorded_at"`
	OccurredAt    string         `json:"occurred_at"`
	ContentHash   string         `json:"content_hash"`
	ChainSeq      *int64         `json:"chain_seq"`
	PrevHash      *string        `json:"prev_hash"`
	ChainHash     *string        `json:"chain_hash"`
	SealedAt      *string        `json:"sealed_at"`
	EventType     string         `json:"event_type"`
	Category      string         `json:"category"`
	Outcome       string         `json:"outcome"`
	Severity      string         `json:"severity"`
	ActorType     string         `json:"actor_type"`
	ActorUserID   *string        `json:"actor_user_id"`
	ActorUsername *string        `json:"actor_username"`
	ActorKind     *string        `json:"actor_kind"`
	ActorRole     *string        `json:"actor_role"`
	ClientID      *string        `json:"client_id"`
	ProjectID     *string        `json:"project_id"`
	ObjectType    *string        `json:"object_type"`
	ObjectID      *string        `json:"object_id"`
	ObjectName    *string        `json:"object_name"`
	ObjectPath    *string        `json:"object_path"`
	TargetPath    *string        `json:"target_path"`
	PreviousValue map[string]any `json:"previous_value"`
	NewValue      map[string]any `json:"new_value"`
	Source        string         `json:"source"`
	SourceIP      *string        `json:"source_ip"`
	UserAgent     *string        `json:"user_agent"`
	SessionRef    *string        `json:"session_ref"`
	RequestID     *string        `json:"request_id"`
	CorrelationID *string        `json:"correlation_id"`
	TransferID    *string        `json:"transfer_id"`
	FailureReason *string        `json:"failure_reason"`
	Metadata      map[string]any `json:"metadata"`
	SchemaVersion int16          `json:"schema_version"`
}

func sp(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func ps(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// MarshalJSON emits the wire form: column names, null for empty optionals,
// hex for hashes, canonical timestamps. It is lossless with respect to the
// content hash.
func (e Event) MarshalJSON() ([]byte, error) {
	w := wireEvent{
		ID: e.ID, RecordedAt: ts(e.RecordedAt), OccurredAt: ts(e.OccurredAt),
		ContentHash: hex.EncodeToString(e.ContentHash),
		EventType:   e.EventType, Category: e.Category, Outcome: string(e.Outcome), Severity: string(e.Severity),
		ActorType: string(e.ActorType), ActorUserID: sp(e.ActorUserID), ActorUsername: sp(e.ActorUsername),
		ActorKind: sp(e.ActorKind), ActorRole: sp(e.ActorRole), ClientID: sp(e.ClientID), ProjectID: sp(e.ProjectID),
		ObjectType: sp(e.ObjectType), ObjectID: sp(e.ObjectID), ObjectName: sp(e.ObjectName), ObjectPath: sp(e.ObjectPath),
		TargetPath: sp(e.TargetPath), PreviousValue: e.PreviousValue, NewValue: e.NewValue,
		Source: string(e.Source), UserAgent: sp(e.UserAgent), SessionRef: sp(e.SessionRef), RequestID: sp(e.RequestID),
		CorrelationID: sp(e.CorrelationID), TransferID: sp(e.TransferID), FailureReason: sp(e.FailureReason),
		Metadata: e.Metadata, SchemaVersion: e.SchemaVer,
	}
	if w.Metadata == nil {
		w.Metadata = map[string]any{}
	}
	if e.SourceIP.IsValid() {
		s := e.SourceIP.String()
		w.SourceIP = &s
	}
	if e.ChainSeq != 0 {
		w.ChainSeq = &e.ChainSeq
		ph, ch := hex.EncodeToString(e.PrevHash), hex.EncodeToString(e.ChainHash)
		w.PrevHash, w.ChainHash = &ph, &ch
		if !e.SealedAt.IsZero() {
			s := ts(e.SealedAt)
			w.SealedAt = &s
		}
	}
	return json.Marshal(w)
}

func parseTS(s string) (time.Time, error) {
	t, err := time.Parse(tsLayout, s)
	if err != nil {
		return t, fmt.Errorf("audit: bad timestamp %q: %w", s, err)
	}
	return t.UTC(), nil
}

// UnmarshalJSON parses the wire form strictly (unknown fields rejected,
// numbers kept exact as integers).
func (e *Event) UnmarshalJSON(b []byte) error {
	var w wireEvent
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("audit: trailing data after event")
	}
	var err error
	*e = Event{
		ID: w.ID, EventType: w.EventType, Category: w.Category, Outcome: Outcome(w.Outcome), Severity: Severity(w.Severity),
		ActorType: ActorType(w.ActorType), ActorUserID: ps(w.ActorUserID), ActorUsername: ps(w.ActorUsername),
		ActorKind: ps(w.ActorKind), ActorRole: ps(w.ActorRole), ClientID: ps(w.ClientID), ProjectID: ps(w.ProjectID),
		ObjectType: ps(w.ObjectType), ObjectID: ps(w.ObjectID), ObjectName: ps(w.ObjectName), ObjectPath: ps(w.ObjectPath),
		TargetPath: ps(w.TargetPath), PreviousValue: w.PreviousValue, NewValue: w.NewValue, Source: Source(w.Source),
		UserAgent: ps(w.UserAgent), SessionRef: ps(w.SessionRef), RequestID: ps(w.RequestID),
		CorrelationID: ps(w.CorrelationID), TransferID: ps(w.TransferID), FailureReason: ps(w.FailureReason),
		Metadata: w.Metadata, SchemaVer: w.SchemaVersion,
	}
	if e.RecordedAt, err = parseTS(w.RecordedAt); err != nil {
		return err
	}
	if e.OccurredAt, err = parseTS(w.OccurredAt); err != nil {
		return err
	}
	if e.ContentHash, err = hex.DecodeString(w.ContentHash); err != nil {
		return fmt.Errorf("audit: content_hash: %w", err)
	}
	if w.SourceIP != nil {
		if e.SourceIP, err = netip.ParseAddr(*w.SourceIP); err != nil {
			return err
		}
	}
	if w.ChainSeq != nil {
		e.ChainSeq = *w.ChainSeq
		if e.PrevHash, err = hex.DecodeString(ps(w.PrevHash)); err != nil {
			return fmt.Errorf("audit: prev_hash: %w", err)
		}
		if e.ChainHash, err = hex.DecodeString(ps(w.ChainHash)); err != nil {
			return fmt.Errorf("audit: chain_hash: %w", err)
		}
		if w.SealedAt != nil {
			if e.SealedAt, err = parseTS(*w.SealedAt); err != nil {
				return err
			}
		}
	}
	return nil
}
