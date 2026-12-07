// SPDX-License-Identifier: AGPL-3.0-only

package gen

import (
	"bytes"
	"encoding/json"
	"time"
)

// NullableTime is a date-time that tells "absent" from an explicit null, for
// PATCH bodies: Set is true when the key was present; Value is nil for null.
// Referenced from the spec with x-go-type.
type NullableTime struct {
	Set   bool
	Value *time.Time
}

func (n *NullableTime) UnmarshalJSON(b []byte) error {
	n.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		n.Value = nil
		return nil
	}
	var t time.Time
	if err := json.Unmarshal(b, &t); err != nil {
		return err
	}
	n.Value = &t
	return nil
}

func (n NullableTime) MarshalJSON() ([]byte, error) {
	if n.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(n.Value)
}
