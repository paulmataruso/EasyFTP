// SPDX-License-Identifier: AGPL-3.0-only

// Package bootstrap provisions SFTPGo's service identity: the minimal
// `easyftp-svc` admin and its API key.
//
// Mechanism (verified against SFTPGo v2.7.6, see docs/architecture/file-transfer.md
// section 3): SFTPGo can only take a default admin password from the environment
// (SFTPGO_DEFAULT_ADMIN_PASSWORD), and an admin cannot disable itself, so a
// bootstrap admin that is later disabled needs a second super-admin. Instead
// `easyftp init` writes a data-provider load file (bootstrap.json, passed to
// `sftpgo serve --loaddata-from`) that already contains the final state: the
// `easyftp-svc` admin (random, discarded password) and an API key whose
// bcrypt hash is the only thing in the file. The key itself lives in the
// sftpgo_api_key secret file. No default admin, no super-admin, no
// bootstrap password and no secret in an environment variable ever exists.
package bootstrap

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/crypto/bcrypt"
)

// ServiceAdmin is the only SFTPGo admin EasyFTP ever creates.
const ServiceAdmin = "easyftp-svc"

// DumpFile is the load file's name inside the rendered sftpgo config dir.
const DumpFile = "bootstrap.json"

// ServicePermissions is the least privilege the app and worker need: manage
// users and folders, list and close connections, quota usage and defender. No
// `*` (which is also what admin and API key management require), no
// view_status, no system or event permissions.
var ServicePermissions = []string{
	"add_users", "edit_users", "del_users", "view_users",
	"view_conns", "close_conns",
	"manage_folders", "quota_scans",
	"manage_defender", "view_defender",
}

const (
	idLen     = 22
	secretLen = 30
	alnum     = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	// bcryptCost matches SFTPGo's default; the API key has 178 bits of entropy.
	bcryptCost = 10
)

func randAlnum(n int) (string, error) {
	var b strings.Builder
	max := big.NewInt(int64(len(alnum)))
	for i := 0; i < n; i++ {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(alnum[v.Int64()])
	}
	return b.String(), nil
}

// NewKey generates an API key in SFTPGo's format, "<id>.<secret>".
func NewKey() (string, error) {
	id, err := randAlnum(idLen)
	if err != nil {
		return "", err
	}
	sec, err := randAlnum(secretLen)
	if err != nil {
		return "", err
	}
	return id + "." + sec, nil
}

// ParseKey splits and validates a key. A file holding anything else (an empty
// file, the random token older `init` runs wrote) is not a usable key.
func ParseKey(key string) (id, secret string, err error) {
	key = strings.TrimSpace(key)
	id, secret, ok := strings.Cut(key, ".")
	if !ok || len(id) != idLen || len(secret) != secretLen || strings.Trim(id+secret, alnum) != "" {
		return "", "", errors.New("not an SFTPGo API key (want <22 chars>.<30 chars>)")
	}
	return id, secret, nil
}

// Dump renders the SFTPGo load file for key: the service admin with a random
// password nobody knows, and the key's bcrypt hash (SFTPGo stores bcrypt of
// the secret part; verified on v2.7.6). Loaded with --loaddata-mode 1, so
// existing admins and keys are never modified.
func Dump(key string) ([]byte, error) {
	id, secret, err := ParseKey(key)
	if err != nil {
		return nil, err
	}
	pw, err := randAlnum(40)
	if err != nil {
		return nil, err
	}
	pwHash, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	if err != nil {
		return nil, err
	}
	keyHash, err := bcrypt.GenerateFromPassword([]byte(secret), bcryptCost)
	if err != nil {
		return nil, err
	}
	d := map[string]any{
		"version": 19,
		"admins": []any{map[string]any{
			"id": 1, "username": ServiceAdmin, "password": string(pwHash), "status": 1,
			"permissions": ServicePermissions,
			"filters":     map[string]any{"allow_api_key_auth": true},
			"description": "EasyFTP service identity (managed by easyftp; do not edit)",
		}},
		"api_keys": []any{map[string]any{
			"id": id, "name": ServiceAdmin, "key": string(keyHash), "scope": 1, "admin": ServiceAdmin,
			"description": "EasyFTP service API key (hash only)",
		}},
	}
	return json.MarshalIndent(d, "", "  ")
}

// WriteFileAtomic writes data to path through a temporary file in the same
// directory, applies mode and (when gid >= 0) the group, and renames it over
// path. Ownership changes are best-effort for non-root callers.
func WriteFileAtomic(path string, data []byte, mode os.FileMode, gid int) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	if gid >= 0 {
		if err := os.Chown(tmp.Name(), 0, gid); err != nil && !errors.Is(err, syscall.EPERM) {
			return err
		}
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
