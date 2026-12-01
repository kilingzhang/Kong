package pathfmt

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUnmarshalLenientJSON(t *testing.T) {
	raw := []byte("\xef\xbb\xbf{\n  // line comment\n  \"a\": \"hello // world\", /* block */\n  \"b\": [1, 2,],\n}\n")
	var doc struct {
		A string `json:"a"`
		B []int  `json:"b"`
	}
	if err := UnmarshalLenientJSON(raw, &doc); err != nil {
		t.Fatalf("UnmarshalLenientJSON: %v", err)
	}
	if doc.A != "hello // world" || len(doc.B) != 2 || doc.B[1] != 2 {
		t.Fatalf("unexpected decoded doc: %+v", doc)
	}
}

func TestMainCheckoutRootWorktree(t *testing.T) {
	tmp := t.TempDir()
	mainRoot := filepath.Join(tmp, "main-repo")
	gitCommon := filepath.Join(mainRoot, ".git")
	worktreeMeta := filepath.Join(gitCommon, "worktrees", "wt1")
	if err := os.MkdirAll(worktreeMeta, 0o755); err != nil {
		t.Fatal(err)
	}
	wtRoot := filepath.Join(tmp, "wt1")
	wtSub := filepath.Join(wtRoot, "sub", "dir")
	if err := os.MkdirAll(wtSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeMeta, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+worktreeMeta+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := MainCheckoutRoot(wtSub); got != mainRoot {
		t.Fatalf("MainCheckoutRoot(worktree) = %q, want %q", got, mainRoot)
	}
	if got := CanonicalHomePath(wtSub + "/./"); got == "" {
		t.Fatal("CanonicalHomePath returned empty")
	}
}

func TestMainCheckoutRootWorktreePreservesUnicodeWhitespace(t *testing.T) {
	tmp := t.TempDir()
	mainRoot := filepath.Join(tmp, "repo\u00a0name")
	gitCommon := filepath.Join(mainRoot, ".git")
	worktreeMeta := filepath.Join(gitCommon, "worktrees", "wt\u3000")
	if err := os.MkdirAll(worktreeMeta, 0o755); err != nil {
		t.Fatal(err)
	}
	wtRoot := filepath.Join(tmp, "wt-unicode")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeMeta, "commondir"), []byte("../..\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+worktreeMeta+"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := MainCheckoutRoot(wtRoot); got != mainRoot {
		t.Fatalf("MainCheckoutRoot(unicode worktree) = %q, want %q", got, mainRoot)
	}
}
