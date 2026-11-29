package main

import (
	"context"
	"encoding/json"
	"kong/internal/client/previewfs"
	"kong/internal/ui/kit"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
)

var filePreviewGitCacheForTest = previewfs.NewGitCache()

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

	caller := (&explorerHost{a: a}).PreviewNodeCaller(localServerID)
	info := previewfs.LoadGitFileInfo(filePreviewGitCacheForTest, caller, kit.QualifyServerEntityID(localServerID, filepath.Clean(path)), path, time.Now())
	if info.RepoRoot != dir || !info.Tracked || info.Status != "M" {
		t.Fatalf("modified git info via gateway = %+v", info)
	}
	diff, kind, err := previewfs.LoadGitDiff(caller, info, path)
	if err != nil || kind != "update" || !strings.Contains(diff, "+two") {
		t.Fatalf("git diff kind=%q err=%v diff=%q", kind, err, diff)
	}

	untracked := filepath.Join(dir, "new.txt")
	uinfo := previewfs.LoadGitFileInfo(filePreviewGitCacheForTest, caller, kit.QualifyServerEntityID(localServerID, filepath.Clean(untracked)), untracked, time.Now())
	if uinfo.Status != "U" || uinfo.Tracked {
		t.Fatalf("untracked git info via gateway = %+v", uinfo)
	}
	udiff, ukind, err := previewfs.LoadGitDiff(caller, uinfo, untracked)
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
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: path})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	var gitBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, a.msg().FilePreviewGitModified()) {
			gitBtn = info
			break
		}
	}
	if gitBtn.Bounds.W <= 0 {
		t.Fatalf("missing git modified button, texts=%v", tt.Texts())
	}
	tt.ClickAt(gitBtn.Bounds.X+gitBtn.Bounds.W/2, gitBtn.Bounds.Y+gitBtn.Bounds.H/2)
	tt.Frame()
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok || !snap.ShowingDiff || !tt.HasText("+two") {
		t.Fatalf("git diff view = %+v (ok=%v) texts=%v", snap, ok, tt.Texts())
	}
}

func TestFilePreviewCopyAsContextHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	path := filepath.Join(proj.RootPath, "context.md")
	if err := os.WriteFile(path, []byte("# Context\n\nUse this.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: path})
	tt.Frame()
	click(t, tt, a.msg().FilePreviewCopyAsContext())
	if got := tt.Clipboard(); !strings.Contains(got, path) || !strings.Contains(got, "```md") || !strings.Contains(got, "Use this.") {
		t.Fatalf("clipboard = %q", got)
	}

	cfgPath := filepath.Join(proj.RootPath, "settings.json")
	if err := os.WriteFile(cfgPath, []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: cfgPath})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewCopyAsContext()); ok {
		t.Fatal("config must not offer copy as context")
	}
}
