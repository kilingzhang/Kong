//go:build !ios && !android

package services

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadLogTailLineBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	var content strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&content, "line-%03d\n", i)
	}
	if err := os.WriteFile(path, []byte(content.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	text, truncated, err := readLogTail(path, 10)
	if err != nil {
		t.Fatalf("readLogTail: %v", err)
	}
	if !truncated {
		t.Fatal("expected truncation for a 10-line tail of 100 lines")
	}
	lines := strings.Split(text, "\n")
	if len(lines) != 10 || lines[0] != "line-091" || lines[9] != "line-100" {
		t.Fatalf("tail = %q", text)
	}

	all, truncated, err := readLogTail(path, 200)
	if err != nil {
		t.Fatalf("readLogTail all: %v", err)
	}
	if truncated {
		t.Fatal("unexpected truncation when the request covers the whole file")
	}
	if got := len(strings.Split(all, "\n")); got != 100 {
		t.Fatalf("line count = %d, want 100", got)
	}
}

func TestReadLogTailBoundsFileWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	prefix := strings.Repeat("A", logTailWindow+4096)
	content := prefix + "\nfirst-kept\nsecond\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	text, truncated, err := readLogTail(path, 20)
	if err != nil {
		t.Fatalf("readLogTail: %v", err)
	}
	if !truncated {
		t.Fatal("expected truncation for a file larger than the tail window")
	}
	if len(text) > logTailWindow {
		t.Fatalf("tail length = %d, want <= %d", len(text), logTailWindow)
	}
	if strings.Contains(text, "AAAA") {
		t.Fatalf("tail leaked the partial leading line: %.80q", text)
	}
	if text != "first-kept\nsecond" {
		t.Fatalf("tail = %q, want complete trailing lines", text)
	}

	lastLine, truncated, err := readLogTail(path, 1)
	if err != nil {
		t.Fatalf("readLogTail last line: %v", err)
	}
	if !truncated || lastLine != "second" {
		t.Fatalf("last line = %q, truncated = %v", lastLine, truncated)
	}
}

func TestReadLogTailMissingAndEmpty(t *testing.T) {
	text, truncated, err := readLogTail(filepath.Join(t.TempDir(), "missing.log"), 20)
	if err != nil || text != "" || truncated {
		t.Fatalf("missing log = %q, %v, %v", text, truncated, err)
	}

	path := filepath.Join(t.TempDir(), "empty.log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	text, truncated, err = readLogTail(path, 20)
	if err != nil || text != "" || truncated {
		t.Fatalf("empty log = %q, %v, %v", text, truncated, err)
	}
}
