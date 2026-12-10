package pathfmt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/kongproto"
)

// ProductionStateDir returns the user's default Kong state directory,
// ignoring KONG_STATE_DIR overrides.
func ProductionStateDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(base, "Kong"), nil
}

func DefaultStateDir() (string, error) {
	if v := strings.TrimSpace(os.Getenv(kongproto.EnvStateDir)); v != "" {
		return filepath.Clean(v), nil
	}
	return ProductionStateDir()
}

// sameStateDir reports whether two state directory paths name the same
// directory, tolerating symlinked spellings of the same path.
func SameStateDir(a, b string) bool {
	ca := filepath.Clean(strings.TrimSpace(a))
	cb := filepath.Clean(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	sa, errA := os.Stat(ca)
	sb, errB := os.Stat(cb)
	if errA == nil && errB == nil {
		return os.SameFile(sa, sb)
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && ra == rb
}

// IsIsolatedStateDir reports whether stateDir (or KONG_STATE_DIR when empty)
// points outside the user's production Kong state directory.
func IsIsolatedStateDir(stateDir string) bool {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv(kongproto.EnvStateDir))
	}
	if dir == "" {
		return false
	}
	prod, err := ProductionStateDir()
	if err != nil {
		return false
	}
	return !SameStateDir(dir, prod)
}

func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// IsClientLocalAttachmentPath reports whether pth resides under client-private
// mobile, temporary, or Kong state directories rather than a remote workspace tree.
func IsClientLocalAttachmentPath(stateDir, pth string) bool {
	clean := filepath.Clean(strings.TrimSpace(pth))
	if clean == "" {
		return false
	}
	if strings.HasPrefix(clean, "/private/var/mobile/") {
		return true
	}
	sep := string(filepath.Separator)
	for _, root := range []string{os.TempDir(), stateDir} {
		base := filepath.Clean(strings.TrimSpace(root))
		if base == "" || base == "/" || base == "." {
			continue
		}
		if clean == base || strings.HasPrefix(clean, strings.TrimRight(base, sep)+sep) {
			return true
		}
	}
	return false
}
