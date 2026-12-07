// SPDX-License-Identifier: AGPL-3.0-only

package initcmd

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/paulmataruso/easyftp/internal/platform/config"
)

// hostKeys writes the SFTP server host keys (OpenSSH format) and their .pub
// files. Regenerating them would make every SFTP client warn about a changed
// host key, so they are never overwritten without --force.
func (w *writer) hostKeys(*config.Config) error {
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	for _, k := range []struct {
		name string
		key  any
	}{{"id_ed25519", edPriv}, {"id_ecdsa", ecPriv}} {
		path := w.join("config", "sftpgo", "keys", k.name)
		block, err := ssh.MarshalPrivateKey(k.key, "")
		if err != nil {
			return fmt.Errorf("marshal %s: %w", k.name, err)
		}
		signer, err := ssh.NewSignerFromKey(k.key)
		if err != nil {
			return err
		}
		wrote, err := w.file(path, "key", pem.EncodeToMemory(block), 0o440, 0, w.opts.GID)
		if err != nil {
			return err
		}
		if wrote {
			if _, err := w.file(path+".pub", "key", ssh.MarshalAuthorizedKey(signer.PublicKey()), 0o444, 0, w.opts.GID); err != nil {
				return err
			}
		}
	}
	return nil
}

// tlsCert writes a self-signed ECDSA P-256 certificate for FTPS. CN and SAN are
// the public hostname or IP.
func (w *writer) tlsCert(cfg *config.Config) error {
	certPath, keyPath := w.join("config", "tls", "cert.pem"), w.join("config", "tls", "key.pem")
	host := w.opts.Hostname
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host, Organization: []string{"EasyFTP"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("create certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	// The pair is written together: a cert without its key is useless.
	wrote, err := w.file(keyPath, "tls", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o440, 0, w.opts.GID)
	if err != nil {
		return err
	}
	if wrote {
		_, err = w.file(certPath, "tls", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o444, 0, w.opts.GID)
		return err
	}
	w.note(certPath, "tls", "kept")
	return nil
}
