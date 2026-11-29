package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/kongrpc"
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
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp := &filePreviewPane{path: path, textContent: "package main\n"}
	got := (&app{}).filePreviewContextText(fp)
	if !strings.Contains(got, path) || !strings.Contains(got, "```go") || !strings.Contains(got, "package main") {
		t.Fatalf("context text = %q", got)
	}
}

func gitTestRepo(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"config", "commit.gpgsign", "false"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
}

func TestGitFileInfoAndDiff(t *testing.T) {
	dir := t.TempDir()
	gitTestRepo(t, dir)
	path := filepath.Join(dir, "note.md")
	if err := os.WriteFile(path, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	run("add", "note.md")
	run("commit", "-m", "initial")

	// Test client-side Git diff/info strictly over GatewayClient (kongd fs.git_info & fs.git_diff).
	a := newApp()
	gw := newFakeGateway("host:git-node")
	gw.Handle("fs.git_info", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongrpc.FSGitInfoOutput{IsRepo: true, Root: dir, Files: map[string]string{"note.md": "M", "new.txt": "?"}}, nil
	})
	gw.Handle("fs.git_diff", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongrpc.FSGitDiffOutput{Diff: "+two\n"}, nil
	})
	gw.Handle("fs.read", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongrpc.FSReadOutput{Content: "fresh\n"}, nil
	})
	a.setTestGateway(gw)

	info := a.loadGitFileInfoForServer(localServerID, path, time.Now())
	if info.RepoRoot != dir || !info.Tracked || info.Status != "M" {
		t.Fatalf("modified git info via gateway = %+v", info)
	}
	diff, kind, err := a.filePreviewGitDiffForServer(localServerID, info, path)
	if err != nil || kind != "update" || !strings.Contains(diff, "+two") {
		t.Fatalf("git diff kind=%q err=%v diff=%q", kind, err, diff)
	}

	untracked := filepath.Join(dir, "new.txt")
	uinfo := a.loadGitFileInfoForServer(localServerID, untracked, time.Now())
	if uinfo.Status != "U" || uinfo.Tracked {
		t.Fatalf("untracked git info via gateway = %+v", uinfo)
	}
	udiff, ukind, err := a.filePreviewGitDiffForServer(localServerID, uinfo, untracked)
	if err != nil || ukind != "add" || !strings.Contains(udiff, "fresh") {
		t.Fatalf("untracked diff kind=%q err=%v diff=%q", ukind, err, udiff)
	}
}

func TestFilePreviewGitDiffActionHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	gitDir := filepath.Join(proj.RootPath, "git-diff")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitTestRepo(t, gitDir)
	path := filepath.Join(gitDir, "note.md")
	if err := os.WriteFile(path, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", gitDir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	run("add", "note.md")
	run("commit", "-m", "initial")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: path})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp == nil || fp.git.Status != "M" {
		t.Fatalf("git state = %+v", fp)
	}
	a.openFilePreviewGitDiff(fp)
	tt.Frame()
	if !fp.isShowingDiff() || !strings.Contains(fp.diffView.diffRaw, "+two") {
		t.Fatalf("git diff view = showing %v raw %q", fp.isShowingDiff(), fp.diffView.diffRaw)
	}
}

func TestFilePreviewCopyAsContextHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	path := filepath.Join(proj.RootPath, "context.md")
	if err := os.WriteFile(path, []byte("# Context\n\nUse this.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: path})
	tt.Frame()
	click(t, tt, a.msg().FilePreviewCopyAsContext())
	if got := tt.Clipboard(); !strings.Contains(got, path) || !strings.Contains(got, "```md") || !strings.Contains(got, "Use this.") {
		t.Fatalf("clipboard = %q", got)
	}

	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp == nil || !filePreviewCanCopyContext(fp) {
		t.Fatal("markdown should allow copy as context")
	}
	fp.kind = fileKindConfig
	if filePreviewCanCopyContext(fp) {
		t.Fatal("config must not offer copy as context")
	}
}
