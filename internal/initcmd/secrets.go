// SPDX-License-Identifier: AGPL-3.0-only

package initcmd

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"

	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/sftpgo/bootstrap"
)

// randomSecret returns 256 random bits, base64url without padding.
func randomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func signingKeyPEM() ([]byte, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// secrets writes every secret file as root:GID 0440 (group read for the
// runtime UID:GID). Existing files are kept unless Force is set.
func (w *writer) secrets(*config.Config) error {
	for _, name := range config.SecretNames {
		var data []byte
		if name == config.SecretSFTPGoAPIKey {
			if err := w.apiKey(name); err != nil {
				return err
			}
			continue
		}
		if name == config.SecretAuditSignature {
			pemBytes, err := signingKeyPEM()
			if err != nil {
				return fmt.Errorf("generate %s: %w", name, err)
			}
			data = pemBytes
		} else {
			s, err := randomSecret()
			if err != nil {
				return fmt.Errorf("generate %s: %w", name, err)
			}
			data = []byte(s)
		}
		if _, err := w.file(w.join("config", "secrets", name), "secret", data, 0o440, 0, w.opts.GID); err != nil {
			return err
		}
	}
	return nil
}

// apiKey writes the SFTPGo service API key in SFTPGo's "<id>.<secret>" format.
// An existing file is kept only if it holds a well-formed key (older init runs
// wrote a plain random token that SFTPGo can never accept); a new key makes
// the load file (bootstrap.json) be re-rendered too.
func (w *writer) apiKey(name string) error {
	path := w.join("config", "secrets", name)
	if !w.opts.Force {
		if cur, err := config.ReadSecret(w.join("config", "secrets"), name); err == nil {
			if _, _, err := bootstrap.ParseKey(cur); err == nil {
				w.note(path, "secret", "kept")
				return nil
			}
		}
	}
	key, err := bootstrap.NewKey()
	if err != nil {
		return fmt.Errorf("generate %s: %w", name, err)
	}
	force := w.opts.Force
	w.opts.Force = true
	defer func() { w.opts.Force = force }()
	if _, err := w.file(path, "secret", []byte(key), 0o440, 0, w.opts.GID); err != nil {
		return err
	}
	w.newKey = true
	return nil
}
