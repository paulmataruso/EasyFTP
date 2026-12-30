// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// Errors of the filesystem layer.
var (
	ErrSymlink = errors.New("files: symlink or special file refused")
	ErrExists  = errors.New("files: destination exists")
)

// FS is the safe filesystem layer. Every operation goes through one os.Root
// opened on DATA_ROOT, so ".." escapes and symlinks that leave the root are
// refused by the kernel-backed openat resolution; on top of that every
// user-influenced path is lstat-walked and any symlink component is refused
// outright (EasyFTP never creates or follows symlinks, storage.md 3.4).
//
// One root for projects/, trash/, versions/, quarantine/ and staging/ is what
// makes cross-area moves (live -> trash, staging -> live) plain Root.Rename
// calls: the data root is one filesystem (storage.md principle 4).
type FS struct {
	root *os.Root
	dir  string
}

// OpenFS opens (and prepares) the data root.
func OpenFS(dataRoot string) (*FS, error) {
	if err := os.MkdirAll(dataRoot, 0o750); err != nil {
		return nil, err
	}
	for _, d := range []string{"projects", "trash", "versions", "quarantine", "staging/tus", "staging/sftpgo-tmp", "previews", "encrypted"} {
		if err := os.MkdirAll(filepath.Join(dataRoot, d), 0o750); err != nil {
			return nil, err
		}
	}
	r, err := os.OpenRoot(dataRoot)
	if err != nil {
		return nil, err
	}
	return &FS{root: r, dir: dataRoot}, nil
}

// Close releases the root.
func (f *FS) Close() error { return f.root.Close() }

// Dir is the data root directory.
func (f *FS) Dir() string { return f.dir }

// Root exposes the underlying os.Root for packages that need a read-only view (previews).
func (f *FS) Root() *os.Root { return f.root }

// Area-relative path builders. key is projects.storage_key, p a canonical
// project path ("/A/b.txt"; "/" for the project root).
func liveRel(key, p string) string {
	base := "projects/" + key + "/files"
	if p == "/" || p == "" {
		return base
	}
	return base + p
}
func trashRel(key, id string) string   { return "trash/" + key + "/" + id }
func versionRel(key, id string) string { return "versions/" + key + "/" + id }
func quarantineRel(id string) string   { return "quarantine/" + id }

// StagingRel resolves a staging file given relative to DATA_ROOT/staging or as an
// absolute path inside DATA_ROOT/staging; anything else is refused.
func (f *FS) StagingRel(p string) (string, error) {
	if filepath.IsAbs(p) {
		rel, err := filepath.Rel(f.dir, p)
		if err != nil || !strings.HasPrefix(rel, "staging"+string(filepath.Separator)) {
			return "", fmt.Errorf("files: staging path %q is outside the staging area", p)
		}
		p = rel
	} else {
		p = "staging/" + p
	}
	c := path.Clean(filepath.ToSlash(p))
	if !strings.HasPrefix(c, "staging/") || strings.Contains(c, "..") {
		return "", fmt.Errorf("files: staging path %q is outside the staging area", p)
	}
	return c, nil
}

// checkNoSymlinks lstat-walks rel and refuses symlinks and special files on the way.
func (f *FS) checkNoSymlinks(rel string) error {
	parts := strings.Split(rel, "/")
	for i := range parts {
		fi, err := f.root.Lstat(strings.Join(parts[:i+1], "/"))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // creation paths: later components do not exist yet
			}
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlink, strings.Join(parts[:i+1], "/"))
		}
	}
	return nil
}

// Lstat returns file info without following symlinks.
func (f *FS) Lstat(rel string) (fs.FileInfo, error) {
	if err := f.checkNoSymlinks(rel); err != nil {
		return nil, err
	}
	return f.root.Lstat(rel)
}

// Exists reports whether rel exists (symlinks count as existing).
func (f *FS) Exists(rel string) (bool, error) {
	_, err := f.root.Lstat(rel)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Open opens a regular file for reading (O_NOFOLLOW on the leaf).
func (f *FS) Open(rel string) (*os.File, error) {
	if err := f.checkNoSymlinks(rel); err != nil {
		return nil, err
	}
	fh, err := f.root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	fi, err := fh.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = fh.Close()
		if err == nil {
			err = fmt.Errorf("%w: not a regular file", ErrSymlink)
		}
		return nil, err
	}
	return fh, nil
}

// MkdirAll creates directories under the root (mode 0750).
func (f *FS) MkdirAll(rel string) error {
	if err := f.checkNoSymlinks(rel); err != nil {
		return err
	}
	return f.root.MkdirAll(rel, 0o750)
}

// Mkdir creates one directory and fails if it exists.
func (f *FS) Mkdir(rel string) error {
	if err := f.checkNoSymlinks(rel); err != nil {
		return err
	}
	return f.root.Mkdir(rel, 0o750)
}

// Remove removes a file or empty directory.
func (f *FS) Remove(rel string) error { return f.root.Remove(rel) }

// RemoveAll removes a tree (no symlink following).
func (f *FS) RemoveAll(rel string) error { return f.root.RemoveAll(rel) }

// ReadDir lists a directory.
func (f *FS) ReadDir(rel string) ([]fs.DirEntry, error) {
	if err := f.checkNoSymlinks(rel); err != nil {
		return nil, err
	}
	d, err := f.root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.ReadDir(-1)
}

// Rename moves src to dst, replacing a file at dst (atomic, same filesystem).
func (f *FS) Rename(src, dst string) error {
	if err := f.checkNoSymlinks(src); err != nil {
		return err
	}
	if err := f.checkNoSymlinks(dst); err != nil {
		return err
	}
	return f.root.Rename(src, dst)
}

// RenameNoReplace moves src to dst and fails with ErrExists when dst exists.
// Files use link+unlink (link fails on EEXIST atomically); directories use an
// existence check followed by rename, which cannot replace a non-empty
// directory and runs under the project advisory lock.
func (f *FS) RenameNoReplace(src, dst string) error {
	if err := f.checkNoSymlinks(src); err != nil {
		return err
	}
	if err := f.checkNoSymlinks(dst); err != nil {
		return err
	}
	fi, err := f.root.Lstat(src)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		if ok, err := f.Exists(dst); err != nil {
			return err
		} else if ok {
			return ErrExists
		}
		return f.root.Rename(src, dst)
	}
	if err := f.root.Link(src, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrExists
		}
		return err
	}
	if err := f.root.Remove(src); err != nil {
		_ = f.root.Remove(dst)
		return err
	}
	return nil
}

// CopyTree copies a file or directory tree from src to a not-yet-existing dst
// through a temporary sibling in staging so a partial copy never appears at dst.
// Symlinks and special files inside the tree are refused. Files are reflink-cloned
// when the filesystem supports it.
func (f *FS) CopyTree(src, dst string) error {
	if err := f.checkNoSymlinks(src); err != nil {
		return err
	}
	if err := f.checkNoSymlinks(dst); err != nil {
		return err
	}
	tmp := "staging/sftpgo-tmp/.copy-" + ids.New()
	if err := f.copyRec(src, tmp); err != nil {
		_ = f.root.RemoveAll(tmp)
		return err
	}
	if err := f.RenameNoReplace(tmp, dst); err != nil {
		_ = f.root.RemoveAll(tmp)
		return err
	}
	return nil
}

func (f *FS) copyRec(src, dst string) error {
	fi, err := f.root.Lstat(src)
	if err != nil {
		return err
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("%w: %s", ErrSymlink, src)
	case fi.IsDir():
		if err := f.root.Mkdir(dst, 0o750); err != nil {
			return err
		}
		d, err := f.root.Open(src)
		if err != nil {
			return err
		}
		ents, err := d.ReadDir(-1)
		_ = d.Close()
		if err != nil {
			return err
		}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".sftpgo-upload.") {
				continue
			}
			if err := f.copyRec(src+"/"+e.Name(), dst+"/"+e.Name()); err != nil {
				return err
			}
		}
		return nil
	case fi.Mode().IsRegular():
		return f.CopyFile(src, dst)
	}
	return fmt.Errorf("%w: %s", ErrSymlink, src)
}

// CopyFile copies one regular file to a new path (reflink when possible).
func (f *FS) CopyFile(src, dst string) error {
	in, err := f.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := f.root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return err
	}
	if err := cloneFile(out, in); err != nil {
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			_ = f.root.Remove(dst)
			return err
		}
	}
	if err := out.Close(); err != nil {
		_ = f.root.Remove(dst)
		return err
	}
	return nil
}

// FileInfo is what the index records about a regular file.
type FileInfo struct {
	Size   int64
	MTime  int64 // unix nanoseconds
	Inode  uint64
	SHA256 []byte
	Mime   string
}

// Stat returns size, mtime and inode of an entry without following symlinks.
func (f *FS) Stat(rel string) (size int64, mtimeNS int64, inode uint64, isDir bool, err error) {
	fi, err := f.Lstat(rel)
	if err != nil {
		return 0, 0, 0, false, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 || (!fi.IsDir() && !fi.Mode().IsRegular()) {
		return 0, 0, 0, false, fmt.Errorf("%w: %s", ErrSymlink, rel)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		inode = st.Ino
	}
	return fi.Size(), fi.ModTime().UnixNano(), inode, fi.IsDir(), nil
}

// Inspect hashes a regular file (sha256), sniffs its MIME type and returns its stat data.
func (f *FS) Inspect(rel string) (*FileInfo, error) {
	fh, err := f.Open(rel)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	fi, err := fh.Stat()
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	head := make([]byte, 512)
	n, _ := io.ReadFull(fh, head)
	head = head[:n]
	h.Write(head)
	if _, err := io.Copy(h, fh); err != nil {
		return nil, err
	}
	out := &FileInfo{Size: fi.Size(), MTime: fi.ModTime().UnixNano(), SHA256: h.Sum(nil), Mime: detectMime(rel, head)}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		out.Inode = st.Ino
	}
	return out, nil
}

func detectMime(name string, head []byte) string {
	if t := mime.TypeByExtension(strings.ToLower(path.Ext(name))); t != "" {
		if i := strings.IndexByte(t, ';'); i > 0 {
			t = t[:i]
		}
		return t
	}
	t := http.DetectContentType(head)
	if i := strings.IndexByte(t, ';'); i > 0 {
		t = t[:i]
	}
	return t
}
