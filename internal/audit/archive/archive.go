// SPDX-License-Identifier: AGPL-3.0-only

// Package archive maintains the monthly partitions of audit.events: it keeps
// future partitions created, exports partitions that have left the online
// window as verified bundles (audit.ExportWriter), drops them through the
// SECURITY DEFINER function, and purges archives past the retention period.
//
// A partition is only dropped after (1) the bundle was written and fsynced,
// (2) it was re-read and verified offline exactly as an auditor would
// (audit.VerifyBundle, signatures and chain), (3) the database function
// re-derived the partition's facts and recorded the archive row, and (4) the
// file's SHA-256 was confirmed. The database function refuses otherwise.
package archive

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
)

// DB is the worker pool.
type DB interface {
	auditdb.Querier
	writer.Beginner
}

// Archiver exports and drops old partitions.
type Archiver struct {
	DB             DB
	Pub            ed25519.PublicKey
	Dir            string // /srv/easyftp/audit-archive
	OnlineMonths   int    // default 24
	RetentionYears int    // default 7
	Log            *slog.Logger
}

func (a *Archiver) online() int {
	if a.OnlineMonths > 0 {
		return a.OnlineMonths
	}
	return 24
}

func (a *Archiver) retention() int {
	if a.RetentionYears > 0 {
		return a.RetentionYears
	}
	return 7
}

func (a *Archiver) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

var partName = regexp.MustCompile(`^events_([0-9]{4})_([0-9]{2})$`)

// MonthOf parses events_YYYY_MM into the first instant of that UTC month.
func MonthOf(name string) (time.Time, error) {
	m := partName.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, fmt.Errorf("archive: %q is not a monthly audit partition", name)
	}
	t, err := time.Parse("2006-01", m[1]+"-"+m[2])
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// EnsurePartitions creates monthly partitions up to ahead months in the future.
func (a *Archiver) EnsurePartitions(ctx context.Context, ahead int) (int, error) {
	var n int
	if err := a.DB.QueryRow(ctx, `SELECT audit.ensure_partitions($1)`, ahead).Scan(&n); err != nil {
		return 0, fmt.Errorf("archive: ensure partitions: %w", err)
	}
	return n, nil
}

// Partitions lists the live monthly partitions, oldest first.
func (a *Archiver) Partitions(ctx context.Context) ([]string, error) {
	rows, err := a.DB.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'audit.events'::regclass AND c.relname ~ '^events_[0-9]{4}_[0-9]{2}$' ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Done describes one archived and dropped partition.
type Done struct {
	Partition string
	Events    int64
	Path      string
	SHA256    string
}

// ArchiveDue archives the partitions older than the online window, oldest
// first, stopping at the first failure (later partitions must follow the
// chain order).
func (a *Archiver) ArchiveDue(ctx context.Context, now time.Time) ([]Done, error) {
	parts, err := a.Partitions(ctx)
	if err != nil {
		return nil, err
	}
	cutoff := now.UTC().AddDate(0, -a.online(), 0)
	var done []Done
	for _, p := range parts {
		start, err := MonthOf(p)
		if err != nil {
			continue
		}
		if !start.AddDate(0, 1, 0).Before(cutoff) && !start.AddDate(0, 1, 0).Equal(cutoff) {
			break // this and every later partition is still inside the online window
		}
		d, err := a.ArchivePartition(ctx, p)
		if err != nil {
			return done, fmt.Errorf("archive %s: %w", p, err)
		}
		done = append(done, *d)
	}
	return done, nil
}

// ArchivePartition exports, verifies, registers and drops one partition.
func (a *Archiver) ArchivePartition(ctx context.Context, partition string) (*Done, error) {
	if _, err := MonthOf(partition); err != nil {
		return nil, err
	}
	qp := `audit."` + partition + `"` // validated by MonthOf: digits only
	var count, unsealed int64
	if err := a.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE chain_seq IS NULL) FROM `+qp).Scan(&count, &unsealed); err != nil {
		return nil, err
	}
	if unsealed > 0 {
		return nil, fmt.Errorf("%d event(s) not yet sealed", unsealed)
	}
	d := &Done{Partition: partition, Events: count}
	var sum []byte
	if count > 0 {
		path, s, err := a.export(ctx, partition)
		if err != nil {
			return nil, err
		}
		d.Path, sum = path, s
		d.SHA256 = hex.EncodeToString(s)
	}
	var pathArg any
	if d.Path != "" {
		pathArg = d.Path
	}
	var regCount int64
	var regLast []byte
	if err := a.DB.QueryRow(ctx, `SELECT event_count, last_hash FROM audit.register_archive($1, $2, $3)`, partition, pathArg, sum).Scan(&regCount, &regLast); err != nil {
		return nil, fmt.Errorf("register archive: %w", err)
	}
	if regCount != count {
		return nil, fmt.Errorf("archive record counts %d events, export holds %d", regCount, count)
	}
	if d.Path != "" {
		// Re-read the file once more after registration: the hash must still match.
		again, err := fileSHA(d.Path)
		if err != nil || hex.EncodeToString(again) != d.SHA256 {
			return nil, errors.New("exported file changed after verification")
		}
	}
	if _, err := a.DB.Exec(ctx, `SELECT audit.mark_archive_verified($1, $2)`, partition, sum); err != nil {
		return nil, fmt.Errorf("mark archive verified: %w", err)
	}
	ev := writer.SystemEvent("audit.archive.created", "worker")
	ev.Metadata = map[string]any{"partition": partition, "path": d.Path, "events": count}
	if err := writer.Record(ctx, a.DB, ev); err != nil {
		return nil, fmt.Errorf("record archive event: %w", err)
	}
	if _, err := a.DB.Exec(ctx, `SELECT audit.drop_archived_partition($1, make_interval(months => $2))`, partition, a.online()); err != nil {
		return nil, fmt.Errorf("drop partition: %w", err)
	}
	ev = writer.SystemEvent("audit.partition.dropped", "worker")
	ev.Metadata = map[string]any{"partition": partition, "events": count}
	if err := writer.Record(ctx, a.DB, ev); err != nil {
		a.log().Error("audit: recording partition.dropped failed", "partition", partition, "err", err)
	}
	a.log().Info("audit partition archived and dropped", "partition", partition, "events", count, "path", d.Path)
	return d, nil
}

func fileSHA(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// export writes <Dir>/<partition>.jsonl atomically and verifies it offline.
func (a *Archiver) export(ctx context.Context, partition string) (path string, sum []byte, err error) {
	if a.Dir == "" {
		return "", nil, errors.New("archive directory not configured")
	}
	if err := os.MkdirAll(a.Dir, 0o750); err != nil {
		return "", nil, err
	}
	head, err := auditdb.GetHead(ctx, a.DB)
	if err != nil {
		return "", nil, err
	}
	var first, last int64
	var firstPrev []byte
	if err := a.DB.QueryRow(ctx, `SELECT min(chain_seq), max(chain_seq) FROM `+`audit."`+partition+`"`).Scan(&first, &last); err != nil {
		return "", nil, err
	}
	if err := a.DB.QueryRow(ctx, `SELECT prev_hash FROM audit."`+partition+`" WHERE chain_seq = $1`, first).Scan(&firstPrev); err != nil {
		return "", nil, err
	}
	fp, err := audit.HashFromBytes(firstPrev)
	if err != nil {
		return "", nil, err
	}
	cps, err := auditdb.LoadCheckpoints(ctx, a.DB, first-1) // includes the one at the segment's start point, if any
	if err != nil {
		return "", nil, err
	}
	final := filepath.Join(a.Dir, partition+".jsonl")
	tmp := final + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	hdr := audit.BundleHeader{InstallationID: head.InstallationID, Genesis: head.Genesis().String(),
		FirstSeq: first, FirstPrevHash: fp.String()}
	if len(a.Pub) == ed25519.PublicKeySize {
		hdr.KeyFingerprint = audit.Fingerprint(a.Pub)
	}
	ew, err := audit.NewExportWriter(f, hdr)
	if err != nil {
		return "", nil, err
	}
	for _, c := range cps {
		if c.ChainSeq <= last {
			if err = ew.WriteCheckpoint(c); err != nil {
				return "", nil, err
			}
		}
	}
	var n int64
	for e, serr := range auditdb.StreamPartition(ctx, a.DB, partition) {
		if serr != nil {
			err = serr
			return "", nil, err
		}
		if err = ew.WriteEvent(e); err != nil {
			return "", nil, err
		}
		n++
	}
	if err = ew.Close(); err != nil {
		return "", nil, err
	}
	if err = f.Sync(); err != nil {
		return "", nil, err
	}
	if err = f.Close(); err != nil {
		return "", nil, err
	}
	// Verify the written file like an auditor would, before it is trusted.
	vf, err := os.Open(tmp)
	if err != nil {
		return "", nil, err
	}
	g := head.Genesis()
	rep, _, verr := audit.VerifyBundle(vf, a.Pub, audit.BundleVerifyOptions{ExpectedGenesis: &g})
	vf.Close()
	switch {
	case verr != nil:
		err = fmt.Errorf("verify exported bundle: %w", verr)
	case !rep.OK:
		err = fmt.Errorf("exported bundle failed verification: %s at seq %d", rep.Failures[0].Kind, rep.Failures[0].Seq)
	case rep.EventsChecked != n || rep.LastVerifiedSeq != last:
		err = fmt.Errorf("exported bundle covers %d events up to seq %d, expected %d up to %d", rep.EventsChecked, rep.LastVerifiedSeq, n, last)
	}
	if err != nil {
		os.Remove(tmp)
		return "", nil, err
	}
	if err = os.Rename(tmp, final); err != nil {
		return "", nil, err
	}
	if dir, derr := os.Open(a.Dir); derr == nil {
		_ = dir.Sync()
		dir.Close()
	}
	sum, err = fileSHA(final)
	if err != nil {
		return "", nil, err
	}
	return final, sum, nil
}

// PurgeExpired deletes the archive files of partitions whose whole month is
// older than the retention period. The database refuses earlier purges (and
// never less than 365 days), so a misconfigured value cannot destroy records.
func (a *Archiver) PurgeExpired(ctx context.Context) ([]string, error) {
	rows, err := a.DB.Query(ctx, `SELECT partition_name, file_path FROM audit.archives
		WHERE dropped_at IS NOT NULL AND purged_at IS NULL AND range_end < now() - make_interval(years => $1)
		ORDER BY range_start`, a.retention())
	if err != nil {
		return nil, err
	}
	type item struct {
		name string
		path *string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.name, &it.path); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	rows.Close()
	var purged []string
	for _, it := range items {
		if _, err := a.DB.Exec(ctx, `SELECT audit.mark_archive_purged($1, make_interval(years => $2))`, it.name, a.retention()); err != nil {
			return purged, fmt.Errorf("purge %s: %w", it.name, err)
		}
		if it.path != nil {
			if err := os.Remove(*it.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				a.log().Error("audit: removing purged archive file failed", "path", *it.path, "err", err)
			}
		}
		purged = append(purged, it.name)
	}
	return purged, nil
}
