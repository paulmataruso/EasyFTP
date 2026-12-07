// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ManifestFormat is bumped when the backup layout changes incompatibly.
const ManifestFormat = 1

// ManifestName is the manifest file inside a backup directory.
const ManifestName = "manifest.json"

// Part is one file (or tree digest) of a backup.
type Part struct {
	Name   string `json:"name"`           // file or directory name inside the backup
	Kind   string `json:"kind"`           // config, audit-archive, db-app, db-sftpgo, data
	SHA256 string `json:"sha256"`         // file digest, or tree digest for mode "tree"
	Bytes  int64  `json:"bytes"`          // size of the file (0 for a tree)
	Mode   string `json:"mode,omitempty"` // "file" (default) or "tree"
	Note   string `json:"note,omitempty"`
}

// ChainHead is the audit chain position.
type ChainHead struct {
	Seq  int64  `json:"seq"`
	Hash string `json:"hash"` // hex
}

// Manifest describes a backup.
type Manifest struct {
	Format        int        `json:"format"`
	CreatedAt     string     `json:"created_at"` // RFC 3339 UTC
	EasyFTP       string     `json:"easyftp_version"`
	Commit        string     `json:"easyftp_commit"`
	Postgres      string     `json:"postgres_version"`
	SchemaVersion int64      `json:"schema_version"` // applied migration version
	AuditHead     *ChainHead `json:"audit_head,omitempty"`
	TLSMode       string     `json:"tls_mode,omitempty"`
	DataMode      string     `json:"data_mode"` // none, tar, rsync
	Parts         []Part     `json:"parts"`
	Warnings      []string   `json:"warnings,omitempty"`
}

// Part returns the part of the given kind.
func (m *Manifest) Part(kind string) *Part {
	for i := range m.Parts {
		if m.Parts[i].Kind == kind {
			return &m.Parts[i]
		}
	}
	return nil
}

// HashFile returns the SHA-256 hex digest and size of a file.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// ReadManifest loads <dir>/manifest.json.
func ReadManifest(dir string) (*Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if m.Format != ManifestFormat {
		return nil, fmt.Errorf("unsupported backup format %d (this binary reads format %d)", m.Format, ManifestFormat)
	}
	return &m, nil
}

// WriteManifest writes the manifest atomically with mode 0600.
func WriteManifest(dir string, m *Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+ManifestName+".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, ManifestName))
}

// VerifyParts recomputes every part digest and returns one error per mismatch
// or missing part.
func VerifyParts(dir string, m *Manifest) []error {
	var errs []error
	for _, p := range m.Parts {
		path := filepath.Join(dir, p.Name)
		var sum string
		var err error
		if p.Mode == "tree" {
			sum, err = TreeDigest(path)
		} else {
			sum, _, err = HashFile(path)
		}
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", p.Name, err))
		case sum != p.SHA256:
			errs = append(errs, fmt.Errorf("%s: sha256 mismatch (manifest %s, actual %s)", p.Name, short(p.SHA256), short(sum)))
		}
	}
	return errs
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// CheckSchema refuses a backup whose schema is newer than the binary supports.
func CheckSchema(backupVersion, binaryLatest int64) error {
	if backupVersion > binaryLatest {
		return fmt.Errorf("backup schema version %d is newer than this binary supports (%d): upgrade easyftp before restoring",
			backupVersion, binaryLatest)
	}
	return nil
}

// CheckHead enforces that the restored chain head equals or extends the
// manifest's. restored is the head after restore; hashAtManifestSeq is the
// chain hash the restored chain holds at manifest.Seq (hex, "" if absent).
func CheckHead(manifest, restored *ChainHead, hashAtManifestSeq string) error {
	if manifest == nil {
		return nil
	}
	if restored == nil || restored.Seq < manifest.Seq {
		return fmt.Errorf("restored audit chain (head %v) is shorter than the backup's (seq %d)", restored, manifest.Seq)
	}
	if restored.Seq == manifest.Seq && restored.Hash != manifest.Hash {
		return fmt.Errorf("audit chain head differs at seq %d: backup %s, restored %s", manifest.Seq, short(manifest.Hash), short(restored.Hash))
	}
	if hashAtManifestSeq != manifest.Hash {
		return fmt.Errorf("restored chain does not contain the backup's head at seq %d (hash %s, expected %s)",
			manifest.Seq, short(hashAtManifestSeq), short(manifest.Hash))
	}
	return nil
}
