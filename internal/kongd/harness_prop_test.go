//go:build !ios && !android

package kongd

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// propTempDirs hands out a fresh empty directory per call, all of them under
// one t.TempDir(). rapid.T has no TempDir of its own, and every rapid check
// needs a state directory nothing else has touched.
func propTempDirs(t *testing.T) func() string {
	t.Helper()
	base := t.TempDir()
	n := 0
	return func() string {
		n++
		dir := filepath.Join(base, strconv.Itoa(n))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("create state dir: %v", err)
		}
		return dir
	}
}
