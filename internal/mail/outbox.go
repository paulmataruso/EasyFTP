// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"net/mail"
	"strings"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Message is one email to enqueue. Data holds the template variables (strings); tokens go here and
// nowhere else. DedupeKey, if set, makes Enqueue idempotent; never build it from a raw token.
type Message struct {
	To        string
	Template  string
	Data      map[string]any
	DedupeKey string
}

// Enqueue inserts the message into the outbox using the caller's transaction (any sqlc.DBTX, normally
// a pgx.Tx), so the email is sent if and only if the business change commits. It reports whether a
// row was inserted; false means the dedupe key already existed.
func Enqueue(ctx context.Context, tx sqlc.DBTX, m Message) (bool, error) {
	if !Known(m.Template) {
		return false, fmt.Errorf("mail: unknown template %q", m.Template)
	}
	a, err := mail.ParseAddress(m.To)
	if err != nil || strings.ContainsAny(m.To, "\r\n") {
		return false, fmt.Errorf("mail: invalid recipient address")
	}
	payload, err := json.Marshal(m.Data)
	if err != nil {
		return false, err
	}
	if m.Data == nil {
		payload = []byte("{}")
	}
	arg := sqlc.EnqueueEmailParams{ID: ids.NewUUID(), ToAddress: a.Address, Template: m.Template, Payload: payload}
	if m.DedupeKey != "" {
		arg.DedupeKey.String, arg.DedupeKey.Valid = m.DedupeKey, true
	}
	n, err := sqlc.New(tx).EnqueueEmail(ctx, arg)
	return n == 1, err
}

// Domain returns the part after @, for logs; the local part is never logged.
func Domain(addr string) string {
	if i := strings.LastIndex(addr, "@"); i >= 0 {
		return strings.ToLower(addr[i+1:])
	}
	return "invalid"
}
