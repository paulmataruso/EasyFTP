// SPDX-License-Identifier: AGPL-3.0-only

package auditlog

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// PGWriter is the default Writer: it prepares the event and INSERTs the
// non-chain columns into audit.events in the caller's transaction (chain
// columns belong to audit.seal_batch()). The integrator may swap it for
// internal/audit/writer behind the same interface.
type PGWriter struct{}

// NewPGWriter returns the default writer.
func NewPGWriter() *PGWriter { return &PGWriter{} }

const insertEvent = `INSERT INTO audit.events (
  id, occurred_at, content_hash, event_type, category, outcome, severity,
  actor_type, actor_user_id, actor_username, actor_kind, actor_role, client_id, project_id,
  object_type, object_id, object_name, object_path, target_path, previous_value, new_value,
  source, source_ip, user_agent, session_ref, request_id, correlation_id, transfer_id,
  failure_reason, metadata, schema_version
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31)`

func uuidArg(s string) (pgtype.UUID, error) {
	if s == "" {
		return pgtype.UUID{}, nil
	}
	return ids.Parse(s)
}

func textArg(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func jsonArg(m map[string]any) ([]byte, error) {
	if m == nil {
		return nil, nil
	}
	return json.Marshal(m)
}

// Write implements Writer.
func (PGWriter) Write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
	if err := ev.Prepare(); err != nil {
		return err
	}
	var u [6]pgtype.UUID
	for i, s := range []string{ev.ActorUserID, ev.ClientID, ev.ProjectID, ev.ObjectID, ev.CorrelationID, ev.TransferID} {
		v, err := uuidArg(s)
		if err != nil {
			return fmt.Errorf("auditlog: bad uuid: %w", err)
		}
		u[i] = v
	}
	prev, err := jsonArg(ev.PreviousValue)
	if err != nil {
		return err
	}
	nv, err := jsonArg(ev.NewValue)
	if err != nil {
		return err
	}
	md, err := jsonArg(ev.Metadata)
	if err != nil {
		return err
	}
	var ip any
	if ev.SourceIP.IsValid() {
		ip = ev.SourceIP
	}
	id, err := ids.Parse(ev.ID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, insertEvent,
		id, ev.OccurredAt, ev.ContentHash, ev.EventType, ev.Category, string(ev.Outcome), string(ev.Severity),
		string(ev.ActorType), u[0], textArg(ev.ActorUsername), textArg(ev.ActorKind), textArg(ev.ActorRole), u[1], u[2],
		textArg(ev.ObjectType), u[3], textArg(ev.ObjectName), textArg(ev.ObjectPath), textArg(ev.TargetPath), prev, nv,
		string(ev.Source), ip, textArg(ev.UserAgent), textArg(ev.SessionRef), textArg(ev.RequestID), u[4], u[5],
		textArg(ev.FailureReason), md, int16(ev.SchemaVer))
	return err
}
