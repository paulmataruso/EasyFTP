// SPDX-License-Identifier: AGPL-3.0-only

package witness

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"path"
	"strings"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

// Sessions is the SFTPGo REST surface the transfer reconciler needs
// (*client.Client).
type Sessions interface {
	ListConnections(ctx context.Context) ([]client.Connection, error)
	GetUser(ctx context.Context, username string) (*userdef.User, error)
}

// TransferReconciler drives protocol transfers to a terminal state (goal G5).
//
//  1. An in-flight transfer older than LongRunning that has no open transfer row
//     (its pre-upload/pre-download event never landed) is backfilled with a
//     started event.
//  2. An open transfer row older than StaleAfter whose SFTPGo session has gone,
//     or that is no longer in the session's active transfers, never got a
//     terminal event. It is closed with outcome unknown and a reason: the
//     upload is "abandoned", the download "interrupted". A transfer the log
//     witness saw finish is already closed by the witness.
type TransferReconciler struct {
	DB          Pool
	Rec         *capture.Recorder
	SFTPGo      Sessions
	LongRunning time.Duration // default 60 s
	StaleAfter  time.Duration // default 10 min; keep well above the witness grace
	Now         func() time.Time
	Log         *slog.Logger
}

func (r *TransferReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *TransferReconciler) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func dur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Run does one reconciliation pass.
func (r *TransferReconciler) Run(ctx context.Context) error {
	conns, err := r.SFTPGo.ListConnections(ctx)
	if err != nil {
		return fmt.Errorf("list sftpgo connections: %w", err)
	}
	live := map[string]client.Connection{}
	for _, c := range conns {
		live[c.ConnectionID] = c
	}
	now := r.now()
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// 1. active transfers with no started record
	for _, c := range conns {
		for _, at := range c.ActiveTransfers {
			started := time.UnixMilli(at.StartTime)
			if at.OperationType != "upload" && at.OperationType != "download" || now.Sub(started) < dur(r.LongRunning, time.Minute) {
				continue
			}
			note(r.ensureStarted(ctx, c, at, started))
		}
	}

	// 2. stale open rows
	rows, err := r.staleRows(ctx, now.Add(-dur(r.StaleAfter, 10*time.Minute)))
	if err != nil {
		return err
	}
	for _, row := range rows {
		if c, ok := live[row.session]; ok && hasActive(c, row) {
			continue // still running
		}
		note(r.closeRow(ctx, row, live[row.session].ConnectionID != ""))
	}
	return firstErr
}

type openRow struct {
	id, direction, source, userID, projectID, clientID, path, session, ip string
	username, kind, role                                                  string
	started                                                               time.Time
}

func hasActive(c client.Connection, row openRow) bool {
	for _, at := range c.ActiveTransfers {
		if at.OperationType == row.direction && strings.HasSuffix(at.VirtualPath, row.path) {
			return true
		}
	}
	return false
}

func (r *TransferReconciler) staleRows(ctx context.Context, before time.Time) ([]openRow, error) {
	rs, err := r.queryRows(ctx, `SELECT t.id::text, t.direction, t.source, coalesce(t.user_id::text,''), t.project_id::text,
		p.primary_client_id::text, t.path, coalesce(t.external_ref,''), coalesce(host(t.client_ip),''),
		coalesce(u.username::text,''), coalesce(u.kind,''), t.started_at
		FROM app.transfers t JOIN app.projects p ON p.id = t.project_id LEFT JOIN app.users u ON u.id = t.user_id
		WHERE t.state IN ('started','in_progress','finalizing') AND t.source IN ('sftp','scp','ftp','ftps','webdav')
		  AND t.started_at < $1 ORDER BY t.started_at LIMIT 500`, before)
	return rs, err
}

func (r *TransferReconciler) queryRows(ctx context.Context, sql string, args ...any) ([]openRow, error) {
	rows, err := r.DB.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []openRow
	for rows.Next() {
		var o openRow
		if err := rows.Scan(&o.id, &o.direction, &o.source, &o.userID, &o.projectID, &o.clientID, &o.path, &o.session, &o.ip,
			&o.username, &o.kind, &o.started); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// closeRow writes the terminal event of an orphaned transfer and closes its row.
func (r *TransferReconciler) closeRow(ctx context.Context, o openRow, sessionAlive bool) error {
	typ := "file.upload.abandoned"
	if o.direction == "download" {
		typ = "file.download.interrupted"
	}
	reason := "session_ended_without_completion"
	if sessionAlive {
		reason = "transfer_ended_without_completion"
	}
	rq := writer.Request{ActorType: audit.ActorSystem, Source: "reconciler", UserAgent: "sftpgo", SessionRef: o.session, ClientID: o.clientID}
	if o.userID != "" {
		rq = writer.Request{ActorType: audit.ActorUser, ActorUserID: o.userID, ActorUsername: o.username, ActorKind: o.kind,
			ClientID: o.clientID, Source: "reconciler", UserAgent: "sftpgo", SessionRef: o.session}
	}
	if a, err := netip.ParseAddr(o.ip); err == nil {
		rq.IP = a
	}
	ev := writer.NewEvent(writer.WithRequest(ctx, rq), typ)
	ev.Outcome, ev.FailureReason = audit.OutcomeUnknown, reason
	ev.ClientID, ev.ProjectID, ev.ObjectType, ev.ObjectPath, ev.ObjectName = o.clientID, o.projectID, "file", o.path, path.Base(o.path)
	ev.TransferID = o.id
	ev.Metadata = map[string]any{"recovered": true, "protocol": o.source, "reason": reason}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	// Close the row first and only if still open: a concurrent terminal event wins.
	tag, err := tx.Exec(ctx, `UPDATE app.transfers SET state = 'unknown', ended_at = now(), error = $2
		WHERE id = $1::uuid AND state IN ('started','in_progress','finalizing')`, o.id, reason)
	if err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}
	if tag.RowsAffected() == 0 {
		return tx.Rollback(ctx)
	}
	if err := writer.Write(ctx, tx, ev); err != nil {
		return err // rolled back by the writer: the row stays open for the next pass
	}
	return tx.Commit(ctx)
}

// ensureStarted backfills the started event of an in-flight transfer that has
// no open transfer row.
func (r *TransferReconciler) ensureStarted(ctx context.Context, c client.Connection, at client.ActiveTransfer, started time.Time) error {
	dir := at.OperationType
	var n int
	err := r.DB.QueryRow(ctx, `SELECT count(*) FROM app.transfers WHERE external_ref = $1 AND direction = $2
		AND right($3, length(path)) = path AND started_at >= $4::timestamptz - interval '1 hour'`,
		c.ConnectionID, dir, at.VirtualPath, started).Scan(&n)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	u, err := r.SFTPGo.GetUser(ctx, c.Username)
	if err != nil {
		return err
	}
	fsPath, ok := fsPathFor(u, at.VirtualPath)
	if !ok {
		return fmt.Errorf("transfer path %q is outside every virtual folder of %s", at.VirtualPath, c.Username)
	}
	action := capture.ActPreUpload
	if dir == "download" {
		action = capture.ActPreDownload
	}
	op := capture.Op{Action: action, Username: c.Username, FSPath: fsPath, VPath: at.VirtualPath, Protocol: c.Protocol,
		IP: hostOf(c.RemoteAddress), SessionID: c.ConnectionID, Status: 1, TS: started.UTC(), HookNS: started.UnixNano(), Recovered: true}
	if _, err := r.Rec.Record(ctx, op, false, nil); err != nil {
		return fmt.Errorf("backfill started event: %w", err)
	}
	return nil
}

func hostOf(addr string) string {
	if ap, err := netip.ParseAddrPort(addr); err == nil {
		return ap.Addr().Unmap().String()
	}
	return addr
}

// fsPathFor maps a virtual path to the real path with the user's virtual
// folders (the inverse of userdef.MappedPath, longest prefix wins).
func fsPathFor(u *userdef.User, vpath string) (string, bool) {
	best, bestLen := "", -1
	for _, vf := range u.VirtualFolders {
		vp := strings.TrimRight(vf.VirtualPath, "/")
		if (vpath == vp || strings.HasPrefix(vpath, vp+"/")) && len(vp) > bestLen {
			best, bestLen = strings.TrimRight(vf.MappedPath, "/")+strings.TrimPrefix(vpath, vp), len(vp)
		}
	}
	return best, bestLen >= 0
}
