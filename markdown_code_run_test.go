package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	markdownui "kong/internal/ui/chat/markdown"
	"kong/internal/ui/kit"
)

func TestExtractShellCodeBlockCommand(t *testing.T) {
	cases := []struct {
		name string
		lang string
		code string
		want string
		ok   bool
	}{
		{
			name: "bash single command strips trailing newline",
			lang: "bash",
			code: "asc web auth login --apple-id '你的 Apple 账号邮箱'\n",
			want: "asc web auth login --apple-id '你的 Apple 账号邮箱'",
			ok:   true,
		},
		{
			name: "bash strips top-level comments and blank lines",
			lang: "Bash",
			code: "\n# 重新登录 App Store Connect\nasc web auth login --apple-id 'user@example.com'\n\n",
			want: "asc web auth login --apple-id 'user@example.com'",
			ok:   true,
		},
		{
			name: "shell strips leading dollar prompt",
			lang: "sh",
			code: "$ cd /tmp\n$ ls -la\n",
			want: "cd /tmp\nls -la",
			ok:   true,
		},
		{
			name: "console extracts prompt commands and skips output",
			lang: "console",
			code: "$ asc web auth login \\\n  --apple-id 'user@example.com'\nPassword:\nLogged in successfully\n",
			want: "asc web auth login \\\n  --apple-id 'user@example.com'",
			ok:   true,
		},
		{
			name: "heredoc preserves comments and blank lines inside body",
			lang: "zsh",
			code: "cat <<'EOF' > /tmp/demo.txt\n# keep comment inside heredoc\n\nhello world\nEOF\n",
			want: "cat <<'EOF' > /tmp/demo.txt\n# keep comment inside heredoc\n\nhello world\nEOF",
			ok:   true,
		},
		{
			name: "multiline single-quoted script preserves comment",
			lang: "bash",
			code: "python3 -c '\n# inside python\nprint(42)\n'\n",
			want: "python3 -c '\n# inside python\nprint(42)\n'",
			ok:   true,
		},
		{
			name: "comment-only shell block is not runnable",
			lang: "bash",
			code: "# only explanation\n\n# second comment\n",
			want: "",
			ok:   false,
		},
		{
			name: "non-shell language ignored",
			lang: "go",
			code: "fmt.Println(\"hi\")\n",
			want: "",
			ok:   false,
		},
		{
			name: "untagged fence ignored",
			lang: "",
			code: "echo hello\n",
			want: "",
			ok:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := markdownui.ExtractShellCodeBlockCommand(tc.lang, tc.code)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("extractShellCodeBlockCommand(%q, %q) = (%q, %v), want (%q, %v)", tc.lang, tc.code, got, ok, tc.want, tc.ok)
			}
			if strings.HasSuffix(got, "\n") || strings.HasSuffix(got, "\r") {
				t.Fatalf("extracted command must never end with newline: %q", got)
			}
		})
	}
}

func isolateTestZshEnv(t *testing.T) {
	t.Helper()
	zdot := filepath.Join(t.TempDir(), "zdot")
	if err := os.MkdirAll(zdot, 0o755); err != nil {
		t.Fatal(err)
	}
	rc := "PS1='kong-test%% '\n"
	if err := os.WriteFile(filepath.Join(zdot, ".zshrc"), []byte(rc), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZDOTDIR", zdot)
}

func TestMarkdownShellCodeBlockRunOpensAndReusesTerminalWithoutEnter(t *testing.T) {
	isolateTestZshEnv(t)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Terminal.ShellMode = "zsh"
	a.prefs.Terminal.CursorBlink = false
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	attachTestTerminalKongd(t, a)

	proj, _, err := h.svc.AddProject("run-shell-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "ASC Auth Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1280, 800)
	tt.SetScale(2)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{
		{
			ID: "u-1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed",
			Text: "Check my App Store Connect session",
		},
		{
			ID: "a-1", TurnID: "turn-1", Kind: "assistant", Completed: true, Status: "completed",
			Text: "Re-authenticate in your terminal:\n\n```bash\nprintf 'STAGE_ONE_%s\\n' READY\n```\n\nReference Go snippet:\n\n```go\npackage demo\n```",
		},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()

	runNodes := findAccessNodesByLabel(tt.AccessAll(), a.msg().CodeBlockRunInTerminal())
	if len(runNodes) != 1 {
		t.Fatalf("expected exactly 1 Run in Terminal button (only bash block, not go block), got %d", len(runNodes))
	}
	if !tt.HasText("Run") {
		t.Fatalf("expected Run button label in code block header; texts=%v", tt.Texts())
	}

	saveRender := func(name string) {
		dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
		if dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	saveRender("01-chat-bash-run-button-light")

	// Click Run: should split a new terminal pane, inherit session & cwd, focus it, and stage command without Enter.
	if err := tt.Click(a.msg().CodeBlockRunInTerminal()); err != nil {
		t.Fatalf("click Run in Terminal: %v", err)
	}

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	termIDs := countTerminalBlocksInWindow(wl, win)
	if len(termIDs) != 1 {
		t.Fatalf("expected 1 terminal split pane after first Run click, got %d (%v)", len(termIDs), termIDs)
	}
	termBlkID := termIDs[0]
	termBlk := wl.Blocks[termBlkID]
	if termBlk == nil || termBlk.AgentSessionID != sess.ID || termBlk.TerminalCwd != proj.RootPath {
		t.Fatalf("unexpected terminal block owner/cwd: %+v (want session=%s cwd=%s)", termBlk, sess.ID, proj.RootPath)
	}
	if win.FocusedBlockID != termBlkID {
		t.Fatalf("expected terminal block %s to be focused, got %s", termBlkID, win.FocusedBlockID)
	}

	v := a.term.View(termBlkID)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		tt.Advance(35 * time.Millisecond)
		tt.Frame()
		if v != nil && v.Term != nil && v.Staging.PendingInput == "" && strings.Contains(v.Term.Text(), "STAGE_ONE_") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if v == nil || v.Term == nil {
		t.Fatal("terminal failed to attach")
	}
	gotScreen := v.Term.Text()
	if !strings.Contains(gotScreen, "printf 'STAGE_ONE_%s\\n' READY") {
		t.Fatalf("expected staged command on prompt line, got:\n%s", gotScreen)
	}
	if strings.Contains(gotScreen, "STAGE_ONE_READY") {
		t.Fatalf("staged command executed prematurely before pressing Enter:\n%s", gotScreen)
	}

	saveRender("02-split-terminal-staged-light")

	// Settle any final mirror redraw and verify zero idle pending frames.
	time.Sleep(80 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero idle pending frames after staging command")
	}

	// Pressing Enter now executes the staged command.
	v.Term.Send([]byte("\r"))
	waitTerminalContains(t, tt, v, "STAGE_ONE_READY")
	time.Sleep(120 * time.Millisecond)
	tt.Frame()

	// Add a second shell block and switch to zh-Hans + Dark mode; clicking Run must reuse the same terminal pane.
	a.setLanguage("zh-Hans")
	a.prefs.Interface.Scheme = 2
	tt.SetLocale("zh-Hans")
	tt.SetDark(true)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "a-2", TurnID: "turn-2", Kind: "assistant", Completed: true, Status: "completed",
		Text: "下一步命令：\n\n```zsh\n# 验证第二步复用分屏\nprintf 'STAGE_TWO_%s\\n' REUSED\n```",
	})
	sv.IndexRenderItem(sv.Items[len(sv.Items)-1])
	sv.ContentSeq++
	tt.Frame()

	zhRunNodes := findAccessNodesByLabel(tt.AccessAll(), a.msg().CodeBlockRunInTerminal())
	if len(zhRunNodes) != 2 {
		t.Fatalf("expected 2 localized Run in Terminal buttons, got %d", len(zhRunNodes))
	}
	if !tt.HasText("运行") {
		t.Fatalf("expected localized 运行 button text; texts=%v", tt.Texts())
	}
	tt.ClickAt(zhRunNodes[1].Bounds.X+zhRunNodes[1].Bounds.W/2, zhRunNodes[1].Bounds.Y+zhRunNodes[1].Bounds.H/2)
	tt.Frame()

	termIDsAfter := countTerminalBlocksInWindow(wl, win)
	if len(termIDsAfter) != 1 || termIDsAfter[0] != termBlkID {
		t.Fatalf("expected second Run click to reuse terminal %s, got %v", termBlkID, termIDsAfter)
	}

	waitTerminalContains(t, tt, v, "printf 'STAGE_TWO_%s\\n' REUSED")
	if strings.Contains(v.Term.Text(), "STAGE_TWO_REUSED") {
		t.Fatalf("second staged command executed prematurely before pressing Enter:\n%s", v.Term.Text())
	}
	saveRender("03-reused-terminal-staged-dark-zh")

	v.Term.Send([]byte("\r"))
	waitTerminalContains(t, tt, v, "STAGE_TWO_REUSED")
}

func TestMarkdownShellCodeBlockRunRestartsExitedTerminalPane(t *testing.T) {
	isolateTestZshEnv(t)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Terminal.ShellMode = "zsh"
	a.prefs.Terminal.ExitBehavior = "keep"
	a.prefs.Terminal.CursorBlink = false
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	attachTestTerminalKongd(t, a)

	proj, _, err := h.svc.AddProject("restart-shell-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Exited Terminal Reuse", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1280, 800)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{
		{
			ID: "a-exit", TurnID: "turn-exit", Kind: "assistant", Completed: true, Status: "completed",
			Text: "```bash\nprintf 'AFTER_RESTART_%s\\n' OK\n```",
		},
	}
	sv.IndexRenderItem(sv.Items[0])
	sv.ContentSeq++
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	if !a.wsCtrl().ToggleWorkspaceTerminalSplit(wl.ActiveWindow().FocusedBlockID) {
		t.Fatal("failed to open terminal split")
	}
	tt.Frame()
	termBlkID := wl.ActiveWindow().FocusedBlockID
	termBlk := wl.Blocks[termBlkID]
	termBlk.TerminalCommand = []string{"/bin/sh", "-c", "printf 'EXITED_ONCE\\n'; exit 0"}
	a.term.RestartBlock(termBlkID)
	tt.Frame()

	v := a.term.View(termBlkID)
	waitTerminalContains(t, tt, v, "EXITED_ONCE")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if v.HasInfo && v.Info.Exited {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !v.HasInfo || !v.Info.Exited {
		t.Fatal("expected terminal session to report Exited")
	}

	// Restore default shell and click Run: must restart the existing pane and stage the command.
	termBlk.TerminalCommand = nil
	if err := tt.Click(a.msg().CodeBlockRunInTerminal()); err != nil {
		t.Fatalf("click Run in Terminal on exited pane: %v", err)
	}
	for time.Now().Before(time.Now().Add(4 * time.Second)) {
		tt.Advance(35 * time.Millisecond)
		tt.Frame()
		if v.Staging.PendingInput == "" && strings.Contains(v.Term.Text(), "AFTER_RESTART_") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := countTerminalBlocksInWindow(wl, wl.ActiveWindow()); len(got) != 1 || got[0] != termBlkID {
		t.Fatalf("expected exited terminal pane %s to be reused in place, got %v", termBlkID, got)
	}
	if strings.Contains(v.Term.Text(), "AFTER_RESTART_OK") {
		t.Fatalf("restarted terminal executed command before Enter:\n%s", v.Term.Text())
	}
	v.Term.Send([]byte("\r"))
	waitTerminalContains(t, tt, v, "AFTER_RESTART_OK")
}

func findAccessNodesByLabel(nodes []ui.AccessInfo, label string) []ui.AccessInfo {
	var out []ui.AccessInfo
	for _, n := range nodes {
		if n.Name == label {
			out = append(out, n)
		}
	}
	return out
}

func countTerminalBlocksInWindow(wl *workspaceLayout, win *WorkspaceWindow) []string {
	var out []string
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindTerminal {
			out = append(out, id)
		}
	}
	return out
}
