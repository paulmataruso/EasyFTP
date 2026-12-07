// SPDX-License-Identifier: AGPL-3.0-only

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
)

// ErrKeyInvalid means SFTPGo is up but rejects the key in the secret file. The
// only recovery is `easyftp admin sftpgo-reset` on the host.
var ErrKeyInvalid = errors.New("SFTPGo rejects the API key in the sftpgo_api_key secret file; " +
	"run `easyftp admin sftpgo-reset` on the host to re-provision the service identity")

// Check waits (up to wait) for SFTPGo to answer /healthz, then makes one
// authenticated call with key. It is the whole of `easyftp sftpgo bootstrap`:
// the identity itself is loaded by SFTPGo at startup from the file `easyftp init`
// rendered, so this is a no-op whenever the key is valid, and it never changes
// state. The returned error wraps ErrKeyInvalid for a 401/403.
func Check(ctx context.Context, baseURL, key string, wait time.Duration) error {
	if _, _, err := ParseKey(key); err != nil {
		return fmt.Errorf("%w (secret file content: %v)", ErrKeyInvalid, err)
	}
	c, err := client.New(client.Config{BaseURL: baseURL, APIKey: key, Timeout: 5 * time.Second, MaxRetries: -1})
	if err != nil {
		return err
	}
	deadline := time.Now().Add(wait)
	for {
		err = c.Healthz(ctx)
		if err == nil {
			if _, err = c.ListConnections(ctx); err == nil {
				return nil
			}
			// SFTPGo answers an unknown key id with 400 "the provided api key is not valid" and a
			// known id with a wrong secret with 401; /connections takes no parameters, so any 400 is the key.
			if errors.Is(err, client.ErrUnauthorized) || errors.Is(err, client.ErrBadRequest) {
				return ErrKeyInvalid
			}
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return fmt.Errorf("SFTPGo not ready after %s: %w", wait, err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}
