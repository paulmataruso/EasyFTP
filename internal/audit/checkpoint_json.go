// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"bytes"
	"encoding/json"
)

// MarshalJSON emits the wire form used by bundles and anchor sinks:
// hex hashes and signature, canonical timestamps, null for absent anchor fields.
func (c Checkpoint) MarshalJSON() ([]byte, error) { return json.Marshal(c.wire()) }

// UnmarshalJSON parses the wire form strictly.
func (c *Checkpoint) UnmarshalJSON(b []byte) error {
	var w wireCheckpoint
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return err
	}
	cp, err := w.checkpoint()
	if err != nil {
		return err
	}
	*c = cp
	return nil
}
