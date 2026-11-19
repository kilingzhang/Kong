package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRedactSecrets(t *testing.T) {
	cases := []struct {
		in      string
		contain string
		absent  string
	}{
		{`Authorization: Bearer abcdefghijklmnop`, "Authorization: <redacted>", "abcdefghijklmnop"},
		{`api_key=sk-abcdefghijklmnopqrstuvwx`, "api_key=<redacted>", "sk-abcdefghijklmnopqrstuvwx"},
		{`token: ghp_abcdefghijklmnopqrstuvwxyz`, "token: <redacted>", "ghp_abcdefghijklmnopqrstuvwxyz"},
		{`password=hunter2`, "password=<redacted>", "hunter2"},
	}
	for _, tc := range cases {
		got := redactSecrets(tc.in)
		if !strings.Contains(got, tc.contain) {
			t.Fatalf("redactSecrets(%q) = %q, want it to contain %q", tc.in, got, tc.contain)
		}
		if strings.Contains(got, tc.absent) {
			t.Fatalf("redactSecrets(%q) leaked %q: %q", tc.in, tc.absent, got)
		}
	}
}

func TestDiagnosticLogRotationCompresses(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "client.log")
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	fixed := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	runtime := &diagnosticsRuntime{
		logDir:        dir,
		logPath:       logPath,
		logFile:       file,
		maxFileBytes:  256,
		maxTotalBytes: 4096,
		retention:     24 * time.Hour,
		now:           func() time.Time { return fixed },
		logDay:        fixed.Format("2006-01-02"),
	}
	runtime.enabled.Store(true)
	for i := 0; i < 20; i++ {
		runtime.writeEntry("test", "event", map[string]any{"message": strings.Repeat("x", 80), "n": i})
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	compressed := 0
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".log.gz") {
			continue
		}
		compressed++
		path := filepath.Join(dir, entry.Name())
		raw, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := gzip.NewReader(raw)
		if err != nil {
			_ = raw.Close()
			t.Fatalf("rotated log %s is not valid gzip: %v", entry.Name(), err)
		}
		_, _ = io.Copy(io.Discard, reader)
		_ = reader.Close()
		_ = raw.Close()
	}
	if compressed == 0 {
		t.Fatal("expected at least one compressed rotated log")
	}
}

func TestDiagnosticLogPruneHonorsRetentionAndCap(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "client.log")
	if err := os.WriteFile(active, []byte("active"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		path := filepath.Join(dir, fmt.Sprintf("client-%d.log", i))
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 1000), 0600); err != nil {
			t.Fatal(err)
		}
		mod := now.Add(-time.Duration(i) * time.Hour)
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	expired := filepath.Join(dir, "client-expired.log")
	if err := os.WriteFile(expired, bytes.Repeat([]byte("old"), 10), 0600); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-48 * time.Hour)
	if err := os.Chtimes(expired, old, old); err != nil {
		t.Fatal(err)
	}

	runtime := &diagnosticsRuntime{
		logDir:        dir,
		logPath:       active,
		maxTotalBytes: 2500,
		retention:     24 * time.Hour,
	}
	runtime.pruneLocked(now)

	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expired log was not removed: %v", err)
	}
	total := int64(0)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		total += info.Size()
	}
	if total > 2500 {
		t.Fatalf("diagnostics total %d exceeds cap 2500", total)
	}
}
