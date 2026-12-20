// Package source reads bounded files from a read-only staging tree.
package source

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const MaxFileBytes = 1 << 20

func Digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func ValidPath(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}

// CheckRoot rejects symbolic links anywhere in the absolute root path.
func CheckRoot(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	for current := abs; ; current = filepath.Dir(current) {
		if err := checkPath(filepath.Dir(current), filepath.Base(current), fs.ModeDir); err != nil {
			return err
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	return nil
}

// Read assumes the staging tree is stable while it is inspected and opened.
func Read(root, name string, limit int) ([]byte, error) {
	if !ValidPath(name) {
		return nil, fmt.Errorf("invalid relative path %q", name)
	}
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		if err := checkPath(root, filepath.Join(parts[:i]...), fs.ModeDir); err != nil {
			return nil, err
		}
	}
	if err := checkPath(root, filepath.FromSlash(name), 0); err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%w (%d bytes available)", ErrLimit, limit)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("invalid UTF-8")
	}
	return data, nil
}

var ErrLimit = fmt.Errorf("input byte limit exceeded")

func checkPath(root, name string, want fs.FileMode) error {
	st, err := os.Lstat(filepath.Join(root, name))
	if err != nil {
		return err
	}
	if st.Mode().Type() != want {
		return fmt.Errorf("%q has unexpected file type %v", name, st.Mode().Type())
	}
	return nil
}
