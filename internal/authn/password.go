// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/text/unicode/norm"
)

// Params are argon2id parameters. Defaults follow security.md §4.1: 64 MiB,
// 3 iterations, parallelism tuned to the host (capped at 4). The Phase 3
// benchmark should tune Threads/Memory so a verify takes ~200-500 ms.
type Params struct {
	MemoryKiB uint32
	Time      uint32
	Threads   uint8
	SaltLen   uint32
	KeyLen    uint32
}

// DefaultParams returns the documented defaults.
func DefaultParams() Params {
	t := runtime.NumCPU()
	if t > 4 {
		t = 4
	}
	if t < 1 {
		t = 1
	}
	return Params{MemoryKiB: 64 * 1024, Time: 3, Threads: uint8(t), SaltLen: 16, KeyLen: 32}
}

// PasswordHasher is the hashing seam used by the Authenticator (tests fake it).
type PasswordHasher interface {
	// Hash returns a PHC string for pw.
	Hash(ctx context.Context, pw string) (string, error)
	// Verify checks pw against encoded in constant time. needsRehash is true
	// when the stored parameters differ from the current ones.
	Verify(ctx context.Context, pw, encoded string) (ok, needsRehash bool, err error)
}

// ErrBusy means the verification concurrency guard rejected the request
// (security.md §4.1): callers answer with the throttle response.
var ErrBusy = errors.New("authn: too many concurrent password verifications")

// ErrInvalidHash means a stored hash could not be parsed.
var ErrInvalidHash = errors.New("authn: invalid password hash encoding")

// Hasher is the argon2id PasswordHasher.
type Hasher struct {
	params Params
	sem    chan struct{}
	// QueueWait is how long a verify waits for a free slot before ErrBusy.
	QueueWait time.Duration
}

// NewHasher builds a Hasher. maxConcurrent bounds simultaneous hash
// computations (memory bound: maxConcurrent x MemoryKiB); <=0 uses 4.
func NewHasher(p Params, maxConcurrent int) *Hasher {
	if maxConcurrent <= 0 {
		maxConcurrent = 4
	}
	return &Hasher{params: p, sem: make(chan struct{}, maxConcurrent), QueueWait: 2 * time.Second}
}

// Params returns the current parameters.
func (h *Hasher) Params() Params { return h.params }

// NormalizePassword applies NFKC (security.md §4.1).
func NormalizePassword(pw string) string { return norm.NFKC.String(pw) }

func (h *Hasher) acquire(ctx context.Context) error {
	select {
	case h.sem <- struct{}{}:
		return nil
	default:
	}
	t := time.NewTimer(h.QueueWait)
	defer t.Stop()
	select {
	case h.sem <- struct{}{}:
		return nil
	case <-t.C:
		return ErrBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hasher) release() { <-h.sem }

// Hash implements PasswordHasher.
func (h *Hasher) Hash(ctx context.Context, pw string) (string, error) {
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()
	salt := make([]byte, h.params.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(NormalizePassword(pw)), salt, h.params.Time, h.params.MemoryKiB, h.params.Threads, h.params.KeyLen)
	return encodePHC(h.params, salt, key), nil
}

// Verify implements PasswordHasher. Verification runs with the parameters
// stored in the hash, then compares in constant time.
func (h *Hasher) Verify(ctx context.Context, pw, encoded string) (bool, bool, error) {
	p, salt, want, err := decodePHC(encoded)
	if err != nil {
		return false, false, err
	}
	if err := h.acquire(ctx); err != nil {
		return false, false, err
	}
	defer h.release()
	got := argon2.IDKey([]byte(NormalizePassword(pw)), salt, p.Time, p.MemoryKiB, p.Threads, uint32(len(want)))
	ok := subtle.ConstantTimeCompare(got, want) == 1
	return ok, ok && h.needsRehash(p, len(salt), len(want)), nil
}

func (h *Hasher) needsRehash(p Params, saltLen, keyLen int) bool {
	return p.MemoryKiB != h.params.MemoryKiB || p.Time != h.params.Time || p.Threads != h.params.Threads ||
		uint32(saltLen) != h.params.SaltLen || uint32(keyLen) != h.params.KeyLen
}

func encodePHC(p Params, salt, key []byte) string {
	e := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.MemoryKiB, p.Time, p.Threads, e.EncodeToString(salt), e.EncodeToString(key))
}

func decodePHC(s string) (p Params, salt, key []byte, err error) {
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, ErrInvalidHash
	}
	var v int
	if _, err = fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return p, nil, nil, ErrInvalidHash
	}
	var m, t uint32
	var th uint8
	if _, err = fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &th); err != nil {
		return p, nil, nil, ErrInvalidHash
	}
	// Bound attacker-influenced (DB-tampered) parameters to avoid resource abuse.
	if m < 8 || m > 1<<21 || t < 1 || t > 20 || th < 1 {
		return p, nil, nil, ErrInvalidHash
	}
	e := base64.RawStdEncoding
	if salt, err = e.DecodeString(parts[4]); err != nil || len(salt) < 8 {
		return p, nil, nil, ErrInvalidHash
	}
	if key, err = e.DecodeString(parts[5]); err != nil || len(key) < 16 {
		return p, nil, nil, ErrInvalidHash
	}
	p = Params{MemoryKiB: m, Time: t, Threads: th, SaltLen: uint32(len(salt)), KeyLen: uint32(len(key))}
	return p, salt, key, nil
}
