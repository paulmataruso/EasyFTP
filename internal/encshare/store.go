// SPDX-License-Identifier: AGPL-3.0-only

package encshare

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// Dir holds the ciphertext blobs, one file per share, under DATA_ROOT.
const Dir = "encrypted"

// BlobPath is the blob of a share, relative to DATA_ROOT.
func BlobPath(id pgtype.UUID) string { return Dir + "/" + ids.String(id) }

// WriteBlob encrypts into DATA_ROOT/encrypted/<id>: written aside, synced and
// renamed, so a blob is either whole or absent. It returns the blob size.
func WriteBlob(root *os.Root, id pgtype.UUID, r io.Reader, size int64, m Meta, key []byte) (n int64, err error) {
	if err := root.MkdirAll(Dir, 0o750); err != nil {
		return 0, err
	}
	tmp := BlobPath(id) + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = root.Remove(tmp)
		}
	}()
	bw := bufio.NewWriterSize(f, 256<<10)
	if err := Encrypt(bw, r, size, m, key); err != nil {
		return 0, err
	}
	if err := bw.Flush(); err != nil {
		return 0, err
	}
	if err := f.Sync(); err != nil {
		return 0, err
	}
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	return st.Size(), root.Rename(tmp, BlobPath(id))
}

// RemoveBlob deletes a share's blob; a missing one is not an error.
func RemoveBlob(root *os.Root, id pgtype.UUID) error {
	err := root.Remove(BlobPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// orphanAge is how old a blob without a row must be before the sweep removes
// it: well past the time between writing a blob and committing its row.
const orphanAge = 24 * time.Hour

// SweepStore is the database side of the sweep (sqlc.Querier satisfies it).
type SweepStore interface {
	ExpireEncryptedShares(ctx context.Context, now pgtype.Timestamptz) error
	ListDeadEncryptedShares(ctx context.Context, now pgtype.Timestamptz) ([]pgtype.UUID, error)
	MarkEncryptedBlobDeleted(ctx context.Context, arg pgtype.UUID) error
	EncryptedShareExists(ctx context.Context, id pgtype.UUID) (bool, error)
}

// Sweep removes the blobs of expired, revoked and used-up shares, and blobs
// whose row is gone (a deleted project, or a create that died half way). A blob
// that cannot be removed does not stop the others: it is reported in err and
// tried again by the next sweep.
func Sweep(ctx context.Context, q SweepStore, root *os.Root, now time.Time) (removed int, err error) {
	ts := pgtype.Timestamptz{Time: now, Valid: true}
	if err := q.ExpireEncryptedShares(ctx, ts); err != nil {
		return 0, err
	}
	dead, err := q.ListDeadEncryptedShares(ctx, ts)
	if err != nil {
		return 0, err
	}
	var failed []error
	for _, id := range dead {
		if err := RemoveBlob(root, id); err != nil {
			failed = append(failed, err)
			continue
		}
		if err := q.MarkEncryptedBlobDeleted(ctx, id); err != nil {
			return removed, err
		}
		removed++
	}
	entries, err := fs.ReadDir(root.FS(), Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return removed, errors.Join(failed...)
	}
	if err != nil {
		return removed, err
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < orphanAge {
			continue
		}
		name, partial := strings.CutSuffix(e.Name(), ".tmp")
		id, perr := ids.Parse(name)
		if !partial && perr == nil {
			ok, err := q.EncryptedShareExists(ctx, id)
			if err != nil {
				return removed, err
			}
			if ok {
				continue
			}
		}
		if !partial && perr != nil {
			continue // not ours
		}
		if err := root.Remove(Dir + "/" + e.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = append(failed, err)
			continue
		}
		removed++
	}
	return removed, errors.Join(failed...)
}
