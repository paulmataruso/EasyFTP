// SPDX-License-Identifier: AGPL-3.0-only

// Package auditdb is the thin PostgreSQL access layer shared by the audit
// sealer, verifier, archiver and CLI: reading sealed events back as
// audit.Event values, the chain head, and checkpoints.
package auditdb

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/platform/config"
)

// Querier is satisfied by *pgxpool.Pool, *pgxpool.Conn and pgx.Tx.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Head is audit.chain_head.
type Head struct {
	Seq            int64
	Hash           audit.Hash
	InstallationID string
}

// Genesis is the chain origin for this installation.
func (h Head) Genesis() audit.Hash { return audit.Genesis(h.InstallationID) }

// GetHead reads the chain head.
func GetHead(ctx context.Context, q Querier) (Head, error) {
	var h Head
	var hb []byte
	if err := q.QueryRow(ctx, `SELECT last_seq, last_hash, installation_id FROM audit.chain_head WHERE id`).
		Scan(&h.Seq, &hb, &h.InstallationID); err != nil {
		return h, fmt.Errorf("auditdb: read chain head: %w", err)
	}
	var err error
	if h.Hash, err = audit.HashFromBytes(hb); err != nil {
		return h, err
	}
	return h, nil
}

// EventColumns is the SELECT list ScanEvent expects.
const EventColumns = `id::text, recorded_at, occurred_at, content_hash, chain_seq, prev_hash, chain_hash, sealed_at,
  event_type, category, outcome, severity, actor_type, actor_user_id::text, actor_username, actor_kind, actor_role,
  client_id::text, project_id::text, object_type, object_id::text, object_name, object_path, target_path,
  previous_value::text, new_value::text, source, host(source_ip), user_agent, session_ref, request_id,
  correlation_id::text, transfer_id::text, failure_reason, metadata::text, schema_version`

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func jsonMap(p *string) (map[string]any, error) {
	if p == nil {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(*p)))
	dec.UseNumber() // integers must round-trip exactly; floats are not allowed in content
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// ScanEvent reads one row selected with EventColumns.
func ScanEvent(rows pgx.Rows) (*audit.Event, error) {
	var (
		e                                                          audit.Event
		seq                                                        *int64
		sealedAt                                                   *time.Time
		actorUser, actorName, actorKind, actorRole                 *string
		client, project, objType, objID, objName, objPath, tgtPath *string
		prev, next, ip, ua, sess, req, corr, xfer, fail, meta      *string
		outcome, severity, actorType, source                       string
	)
	if err := rows.Scan(&e.ID, &e.RecordedAt, &e.OccurredAt, &e.ContentHash, &seq, &e.PrevHash, &e.ChainHash, &sealedAt,
		&e.EventType, &e.Category, &outcome, &severity, &actorType, &actorUser, &actorName, &actorKind, &actorRole,
		&client, &project, &objType, &objID, &objName, &objPath, &tgtPath,
		&prev, &next, &source, &ip, &ua, &sess, &req, &corr, &xfer, &fail, &meta, &e.SchemaVer); err != nil {
		return nil, err
	}
	e.RecordedAt, e.OccurredAt = e.RecordedAt.UTC(), e.OccurredAt.UTC()
	e.Outcome, e.Severity, e.ActorType, e.Source = audit.Outcome(outcome), audit.Severity(severity), audit.ActorType(actorType), audit.Source(source)
	if seq != nil {
		e.ChainSeq = *seq
	}
	if sealedAt != nil {
		e.SealedAt = sealedAt.UTC()
	}
	e.ActorUserID, e.ActorUsername, e.ActorKind, e.ActorRole = str(actorUser), str(actorName), str(actorKind), str(actorRole)
	e.ClientID, e.ProjectID = str(client), str(project)
	e.ObjectType, e.ObjectID, e.ObjectName, e.ObjectPath, e.TargetPath = str(objType), str(objID), str(objName), str(objPath), str(tgtPath)
	e.UserAgent, e.SessionRef, e.RequestID, e.CorrelationID, e.TransferID, e.FailureReason = str(ua), str(sess), str(req), str(corr), str(xfer), str(fail)
	var err error
	if ip != nil {
		if e.SourceIP, err = netip.ParseAddr(*ip); err != nil {
			return nil, fmt.Errorf("source_ip: %w", err)
		}
	}
	if e.PreviousValue, err = jsonMap(prev); err != nil {
		return nil, fmt.Errorf("previous_value: %w", err)
	}
	if e.NewValue, err = jsonMap(next); err != nil {
		return nil, fmt.Errorf("new_value: %w", err)
	}
	if e.Metadata, err = jsonMap(meta); err != nil {
		return nil, fmt.Errorf("metadata: %w", err)
	}
	return &e, nil
}

// StreamEvents yields sealed events with from < chain_seq <= to (to == 0: no
// upper bound) ordered by chain_seq. Rows are streamed, never buffered. The
// query holds one connection until the iterator finishes or is abandoned.
func StreamEvents(ctx context.Context, q Querier, from, to int64) iter.Seq2[*audit.Event, error] {
	return func(yield func(*audit.Event, error) bool) {
		sql := `SELECT ` + EventColumns + ` FROM audit.events WHERE chain_seq > $1`
		args := []any{from}
		if to > 0 {
			sql += ` AND chain_seq <= $2`
			args = append(args, to)
		}
		sql += ` ORDER BY chain_seq`
		rows, err := q.Query(ctx, sql, args...)
		if err != nil {
			yield(nil, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			e, err := ScanEvent(rows)
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(e, nil) {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(nil, err)
		}
	}
}

// StreamPartition yields every event of one partition ordered by chain_seq.
// partition must be an identifier previously validated by the caller.
func StreamPartition(ctx context.Context, q Querier, partition string) iter.Seq2[*audit.Event, error] {
	return func(yield func(*audit.Event, error) bool) {
		rows, err := q.Query(ctx, `SELECT `+EventColumns+` FROM `+pgx.Identifier{"audit", partition}.Sanitize()+` ORDER BY chain_seq`)
		if err != nil {
			yield(nil, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			e, err := ScanEvent(rows)
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(e, nil) {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(nil, err)
		}
	}
}

// ChainHashAt returns the chain hash of event seq (seq 0 = genesis).
func ChainHashAt(ctx context.Context, q Querier, seq int64) (audit.Hash, error) {
	if seq == 0 {
		h, err := GetHead(ctx, q)
		if err != nil {
			return audit.Hash{}, err
		}
		return h.Genesis(), nil
	}
	var b []byte
	if err := q.QueryRow(ctx, `SELECT chain_hash FROM audit.events WHERE chain_seq = $1`, seq).Scan(&b); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// The event may live in a dropped partition: use the archive record.
			if err2 := q.QueryRow(ctx, `SELECT last_hash FROM audit.archives WHERE last_seq = $1 AND dropped_at IS NOT NULL`, seq).Scan(&b); err2 == nil {
				return audit.HashFromBytes(b)
			}
		}
		return audit.Hash{}, fmt.Errorf("auditdb: chain hash at seq %d: %w", seq, err)
	}
	return audit.HashFromBytes(b)
}

// LoadCheckpoints returns checkpoints with chain_seq >= fromSeq, ordered by sequence.
func LoadCheckpoints(ctx context.Context, q Querier, fromSeq int64) ([]audit.Checkpoint, error) {
	rows, err := q.Query(ctx, `SELECT chain_seq, chain_hash, created_at, key_id, signature FROM audit.checkpoints
		WHERE chain_seq >= $1 ORDER BY chain_seq`, fromSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []audit.Checkpoint
	for rows.Next() {
		var c audit.Checkpoint
		var hb []byte
		if err := rows.Scan(&c.ChainSeq, &hb, &c.CreatedAt, &c.KeyID, &c.Signature); err != nil {
			return nil, err
		}
		if c.ChainHash, err = audit.HashFromBytes(hb); err != nil {
			return nil, err
		}
		c.CreatedAt = c.CreatedAt.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// LoadKey reads the Ed25519 signing key from <secretsDir>/audit_signing_key.
func LoadKey(cfg *config.Config) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(filepath.Join(cfg.SecretsDir, config.SecretAuditSignature))
	if err != nil {
		return nil, fmt.Errorf("read audit signing key: %w", err)
	}
	return audit.LoadPrivateKeyPEM(b)
}
