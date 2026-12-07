// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// TarTree writes the tree under root into a new 0600 tar file at dest and
// returns its SHA-256 and size. Directories listed in skipContents (relative,
// slash separated) are recorded but their contents are left out. Ownership,
// mode and symlinks are preserved; other special files are skipped.
func TarTree(root, dest string, skipContents map[string]bool) (sum string, size int64, err error) {
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	cw := &countWriter{w: io.MultiWriter(out, h)}
	tw := tar.NewWriter(cw)
	werr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			rel = ""
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		}
		if !info.Mode().IsRegular() && !info.IsDir() && info.Mode()&fs.ModeSymlink == 0 {
			return nil // sockets, fifos, devices
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = rel
		if info.IsDir() {
			hdr.Name = rel + "/"
		}
		if rel == "" {
			hdr.Name = "./"
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			hdr.Uid, hdr.Gid = int(st.Uid), int(st.Gid)
		}
		hdr.Uname, hdr.Gname = "", ""
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(tw, f)
			f.Close()
			if cerr != nil {
				return cerr
			}
		}
		if info.IsDir() && skipContents[rel] {
			return fs.SkipDir
		}
		return nil
	})
	if werr == nil {
		werr = tw.Close()
	}
	if cerr := out.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(dest)
		return "", 0, werr
	}
	return hex.EncodeToString(h.Sum(nil)), cw.n, nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// ExtractTar unpacks a tar made by TarTree into dest (created if needed).
// Entries that would escape dest are rejected. Ownership is restored when
// running as root and silently skipped otherwise.
func ExtractTar(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(filepath.FromSlash(hdr.Name))
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
			return fmt.Errorf("tar entry %q escapes the destination", hdr.Name)
		}
		target := filepath.Join(dest, clean)
		mode := fs.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			// Applied after creation so read-only directories (0550) still get children.
			defer chmodLater(target, mode, hdr.Uid, hdr.Gid)
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			os.Remove(target)
			w, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(w, tr)
			if e := w.Close(); cerr == nil {
				cerr = e
			}
			if cerr != nil {
				return cerr
			}
			if err := os.Chmod(target, mode); err != nil {
				return err
			}
			_ = os.Lchown(target, hdr.Uid, hdr.Gid) // best effort: only root can
		case tar.TypeSymlink:
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
			_ = os.Lchown(target, hdr.Uid, hdr.Gid) // best effort: only root can
		}
	}
}

func chmodLater(path string, mode fs.FileMode, uid, gid int) {
	// Deferred and best effort: there is no caller to report to, and the
	// content is already extracted.
	_ = os.Chmod(path, mode)
	_ = os.Lchown(path, uid, gid)
}

// TreeDigest hashes the sorted listing (path, type, size, mtime) of a tree.
// It is the integrity record for rsync-mode data snapshots, where hashing
// every file would double the backup time; file contents are protected by
// rsync's own transfer checksums.
func TreeDigest(root string) (string, error) {
	var lines []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		size, mtime := info.Size(), info.ModTime().Unix()
		if info.IsDir() {
			size, mtime = 0, 0 // directory size and mtime change with entries
		}
		lines = append(lines, fmt.Sprintf("%s|%o|%d|%d", filepath.ToSlash(rel), info.Mode().Type(), size, mtime))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		_, _ = io.WriteString(h, l+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
