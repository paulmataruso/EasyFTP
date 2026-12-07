// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Hash is a SHA-256 digest.
type Hash [32]byte

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

// Bytes returns a copy suitable for a bytea column.
func (h Hash) Bytes() []byte { return append([]byte(nil), h[:]...) }

// HashFromBytes converts a 32-byte slice.
func HashFromBytes(b []byte) (Hash, error) {
	var h Hash
	if len(b) != len(h) {
		return h, fmt.Errorf("audit: hash must be 32 bytes, got %d", len(b))
	}
	copy(h[:], b)
	return h, nil
}

// ParseHash parses 64 hex characters.
func ParseHash(s string) (Hash, error) {
	b, err := hex.DecodeString(s)
	if err != nil {
		return Hash{}, fmt.Errorf("audit: bad hash hex: %w", err)
	}
	return HashFromBytes(b)
}

// GenesisPrefix is the domain-separation string of the genesis hash.
const GenesisPrefix = "easyftp-audit-genesis-v1"

// Genesis = SHA-256("easyftp-audit-genesis-v1" || installation_id). The doc
// does not fix the encoding of installation_id; we use its UTF-8 bytes as
// stored (the installation UUID in its canonical lowercase text form).
func Genesis(installationID string) Hash {
	return sha256.Sum256([]byte(GenesisPrefix + installationID))
}

func micros(t time.Time) int64 { return t.UnixMicro() }

// ComputeEntryHash implements
//
//	chain_hash_i = SHA-256( chain_hash_{i-1} || content_hash_i || int64be(seq_i)
//	                        || int64be(recorded_at_i us) || uuid_bytes(id_i) )
//
// id must be the canonical lowercase UUID text. recordedAt is truncated to
// microseconds, the precision of timestamptz.
func ComputeEntryHash(prev, content Hash, seq int64, recordedAt time.Time, id string) (Hash, error) {
	u, err := parseUUID(id)
	if err != nil {
		return Hash{}, err
	}
	var buf [32 + 32 + 8 + 8 + 16]byte
	copy(buf[0:], prev[:])
	copy(buf[32:], content[:])
	binary.BigEndian.PutUint64(buf[64:], uint64(seq))
	binary.BigEndian.PutUint64(buf[72:], uint64(micros(recordedAt)))
	copy(buf[80:], u[:])
	return sha256.Sum256(buf[:]), nil
}

// ChainBuilder extends the chain one event at a time. It mirrors what
// audit.seal_batch() does in SQL, and is used by tests, exports and tooling.
// Not safe for concurrent use.
type ChainBuilder struct {
	seq  int64
	hash Hash
}

// NewChainBuilder starts a chain at the genesis value (next sequence is 1).
func NewChainBuilder(genesis Hash) *ChainBuilder { return &ChainBuilder{hash: genesis} }

// ResumeChainBuilder continues after the chain head (audit.chain_head).
func ResumeChainBuilder(lastSeq int64, lastHash Hash) (*ChainBuilder, error) {
	if lastSeq < 0 {
		return nil, errors.New("audit: negative sequence")
	}
	return &ChainBuilder{seq: lastSeq, hash: lastHash}, nil
}

// Head returns the last sequence number and chain hash.
func (b *ChainBuilder) Head() (int64, Hash) { return b.seq, b.hash }

// Seal assigns the next sequence number and chain hash to e. e.ContentHash
// must be present (as written by Prepare) and is trusted, exactly as the SQL
// sealer trusts the stored column; verification recomputes it.
func (b *ChainBuilder) Seal(e *Event, sealedAt time.Time) error {
	content, err := HashFromBytes(e.ContentHash)
	if err != nil {
		return fmt.Errorf("audit: seal: content_hash: %w", err)
	}
	if e.RecordedAt.IsZero() {
		return errors.New("audit: seal: recorded_at unset")
	}
	if e.ChainSeq != 0 {
		return errors.New("audit: seal: event already sealed")
	}
	next := b.seq + 1
	h, err := ComputeEntryHash(b.hash, content, next, e.RecordedAt, e.ID)
	if err != nil {
		return err
	}
	e.ChainSeq, e.PrevHash, e.ChainHash = next, b.hash.Bytes(), h.Bytes()
	e.SealedAt = sealedAt.UTC().Truncate(time.Microsecond)
	b.seq, b.hash = next, h
	return nil
}

func hashEqual(a, b []byte) bool { return len(a) == len(b) && subtle.ConstantTimeCompare(a, b) == 1 }
