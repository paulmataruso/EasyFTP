// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

var errBadUUID = errors.New("audit: invalid uuid (want lowercase 8-4-4-4-12 hex)")

// parseUUID accepts only the canonical lowercase textual form, which is the
// form hashed into the chain (audit-system.md section 5.2).
func parseUUID(s string) ([16]byte, error) {
	var u [16]byte
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return u, errBadUUID
	}
	for i := 0; i < 36; i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return u, errBadUUID
		}
	}
	b, err := hex.DecodeString(s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:])
	if err != nil {
		return u, errBadUUID
	}
	copy(u[:], b)
	return u, nil
}

// IsUUIDv7 reports whether s is a canonical lowercase UUIDv7.
func IsUUIDv7(s string) bool {
	u, err := parseUUID(s)
	return err == nil && u[6]>>4 == 7 && u[8]>>6 == 2
}

// NewUUIDv7 returns a fresh lowercase UUIDv7 whose timestamp is t.
func NewUUIDv7(t time.Time) string {
	var u [16]byte
	ms := uint64(t.UnixMilli())
	u[0], u[1], u[2], u[3], u[4], u[5] = byte(ms>>40), byte(ms>>32), byte(ms>>24), byte(ms>>16), byte(ms>>8), byte(ms)
	if _, err := rand.Read(u[6:]); err != nil {
		panic(err)
	}
	u[6] = u[6]&0x0f | 0x70
	u[8] = u[8]&0x3f | 0x80
	h := hex.EncodeToString(u[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
