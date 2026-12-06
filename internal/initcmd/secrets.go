package initcmd

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"

	"github.com/paulmataruso/easyftp/internal/platform/config"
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
