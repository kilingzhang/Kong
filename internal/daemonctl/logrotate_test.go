package daemonctl

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotateServerLogWithLimits(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "endpoint.log")
	if err := os.WriteFile(active, bytes.Repeat([]byte("x"), 400), 0600); err != nil {
		t.Fatal(err)
	}
	RotateServerLogWithLimits(active, 256, 2, 1000)

	if _, err := os.Stat(active); !os.IsNotExist(err) {
		t.Fatalf("active log should be rotated away, stat err=%v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	compressed := 0
	total := int64(0)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		total += info.Size()
		if strings.HasSuffix(entry.Name(), ".log.gz") {
			compressed++
		}
	}
	if compressed != 1 {
		t.Fatalf("expected one compressed rotated log, got %d", compressed)
	}
	if total > 1000 {
		t.Fatalf("server log total %d exceeds cap 1000", total)
	}
}
