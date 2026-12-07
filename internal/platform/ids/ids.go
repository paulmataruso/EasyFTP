// SPDX-License-Identifier: AGPL-3.0-only

// Package ids generates and converts EasyFTP identifiers. Every primary key
// is a UUIDv7 (RFC 9562) generated in Go, so ids sort by creation time and
// cursor pagination can order by id alone.
package ids

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// ErrInvalid is returned by Parse for malformed UUID text.
var ErrInvalid = errors.New("ids: invalid uuid")

// gen holds the monotonic state (RFC 9562 section 6.2, method 1: a 12-bit
// counter in rand_a, reseeded each new millisecond).
var gen struct {
	mu      sync.Mutex
	lastMs  int64
	counter uint16
}

// now is replaceable in tests.
var now = time.Now

func fillRandom(b []byte) {
	if _, err := rand.Read(b); err != nil {
		panic("ids: crypto/rand failed: " + err.Error())
	}
}

// NewUUID returns a new UUIDv7. Values from one process are strictly
// increasing, including within the same millisecond and across clock steps
// backwards.
func NewUUID() pgtype.UUID {
	gen.mu.Lock()
	ms := now().UnixMilli()
	switch {
	case ms > gen.lastMs:
		gen.lastMs = ms
		var r [2]byte
		fillRandom(r[:])
		gen.counter = binary.BigEndian.Uint16(r[:]) & 0x07ff // top bit clear: headroom for increments
	default:
		gen.counter++
		if gen.counter > 0x0fff { // counter exhausted: borrow the next millisecond
			gen.lastMs++
			gen.counter = 0
		}
	}
	ts, ctr := uint64(gen.lastMs), gen.counter
	gen.mu.Unlock()

	var u [16]byte
	fillRandom(u[6:]) // fills rand_a, rand_b; rand_a is overwritten below
	u[0], u[1], u[2] = byte(ts>>40), byte(ts>>32), byte(ts>>24)
	u[3], u[4], u[5] = byte(ts>>16), byte(ts>>8), byte(ts)
	u[6] = 0x70 | byte(ctr>>8)
	u[7] = byte(ctr)
	u[8] = 0x80 | (u[8] & 0x3f)
	return pgtype.UUID{Bytes: u, Valid: true}
}

// New returns a new UUIDv7 in canonical text form.
func New() string { return String(NewUUID()) }

// String renders u as canonical lowercase text; an invalid (NULL) UUID is "".
func String(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	var b [36]byte
	hex.Encode(b[0:8], u.Bytes[0:4])
	b[8] = '-'
	hex.Encode(b[9:13], u.Bytes[4:6])
	b[13] = '-'
	hex.Encode(b[14:18], u.Bytes[6:8])
	b[18] = '-'
	hex.Encode(b[19:23], u.Bytes[8:10])
	b[23] = '-'
	hex.Encode(b[24:36], u.Bytes[10:16])
	return string(b[:])
}

// Parse reads the canonical 36-character form (either case).
func Parse(s string) (pgtype.UUID, error) {
	var u pgtype.UUID
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return u, ErrInvalid
	}
	raw := s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:36]
	if _, err := hex.Decode(u.Bytes[:], []byte(raw)); err != nil {
		return pgtype.UUID{}, ErrInvalid
	}
	u.Valid = true
	return u, nil
}

// MustParse is Parse that panics; for tests and constants.
func MustParse(s string) pgtype.UUID {
	u, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// Valid reports whether s is a well-formed UUID.
func Valid(s string) bool { _, err := Parse(s); return err == nil }

// Nullable converts s to a pgtype.UUID, mapping "" to NULL.
func Nullable(s string) (pgtype.UUID, error) {
	if s == "" {
		return pgtype.UUID{}, nil
	}
	return Parse(s)
}

// Version returns the UUID version nibble.
func Version(u pgtype.UUID) int { return int(u.Bytes[6] >> 4) }

// Time extracts the creation time embedded in a UUIDv7.
func Time(u pgtype.UUID) time.Time {
	ms := int64(u.Bytes[0])<<40 | int64(u.Bytes[1])<<32 | int64(u.Bytes[2])<<24 |
		int64(u.Bytes[3])<<16 | int64(u.Bytes[4])<<8 | int64(u.Bytes[5])
	return time.UnixMilli(ms).UTC()
}
