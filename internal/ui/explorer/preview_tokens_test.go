package explorer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEstimateTextTokensAndFormat(t *testing.T) {
	if got := estimateTextTokens(""); got != 0 {
		t.Fatalf("empty tokens = %d", got)
	}
	en := estimateTextTokens("hello world")
	if en < 2 || en > 5 {
		t.Fatalf("English token estimate = %d", en)
	}
	zh := estimateTextTokens("你好世界")
	if zh != 4 {
		t.Fatalf("Chinese token estimate = %d", zh)
	}
	if got := formatTokenCount(840); got != "840" {
		t.Fatalf("format 840 = %q", got)
	}
	if got := formatTokenCount(1234); got != "1.2k" {
		t.Fatalf("format 1234 = %q", got)
	}
	if got := formatTokenCount(23456); got != "23k" {
		t.Fatalf("format 23456 = %q", got)
	}
}

func TestFilePreviewContextText(t *testing.T) {
	ex, _ := newTestController()
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp := &filePreviewPane{path: path, kind: fileKindCode, textContent: "package main\n"}
	got := ex.filePreviewContextText(fp)
	if !strings.Contains(got, path) || !strings.Contains(got, "```go") || !strings.Contains(got, "package main") {
		t.Fatalf("context text = %q", got)
	}
	if !filePreviewCanCopyContext(fp) {
		t.Fatal("code preview should allow copy as context")
	}
	fp.kind = fileKindConfig
	if filePreviewCanCopyContext(fp) {
		t.Fatal("config must not offer copy as context")
	}
}
