package main

import (
	"github.com/egoist/mygo/ui"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestWorkbenchEndToEndUIAndKeepAlive(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	explorerTestTree(t, proj.RootPath)
	tx := locales.In("en")

	tempDir := t.TempDir()
	tempBase := filepath.Base(tempDir)
	tempFile := filepath.Join(tempDir, "notes.txt")
	if err := os.WriteFile(tempFile, []byte("hello standalone workbench\nline 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	initialProjCount := len(a.chatCtrl().AgentUserProjects())

	// Open an unregistered folder directly into standalone workbench mode.
	rpID := a.wsCtrl().OpenDirWorkbench(localServerID, tempDir, "")
	if rpID == "" {
		t.Fatal("expected standalone workbench block ID")
	}
	if len(a.chatCtrl().AgentUserProjects()) != initialProjCount {
		t.Fatalf("opening temp directory workbench must not add to project list before sending AI chat")
	}
	tt.Frame()

	wb := a.wsCtrl().WorkbenchContainingBlock(rpID)
	if wb == nil {
		t.Fatal("expected WorkbenchContainingBlock")
	}

	// Render full UI with sidebar Workbenches strip and workbench topbar controls.
	if _, ok := tt.Find(tx.WorkbenchStripHeading()); !ok {
		t.Fatalf("expected %q heading in sidebar Workbenches strip", tx.WorkbenchStripHeading())
	}
	if _, ok := tt.Find(tempBase); !ok {
		t.Fatalf("expected open workbench entry %q in sidebar Workbenches strip", tempBase)
	}
	if _, ok := tt.Find(tx.WorkbenchAIChatButton()); !ok {
		t.Fatalf("expected %q toggle button in standalone workbench topbar", tx.WorkbenchAIChatButton())
	}

	// AddToChat works even when docked AI is collapsed.
	expHost := &explorerHost{a: a}
	if !expHost.CanAddToChat(rpID) {
		t.Fatal("expected CanAddToChat true for standalone workbench")
	}
	a.wsCtrl().OpenFileInRightPanel(rpID, tempDir, kit.FilePreviewTarget{Path: tempFile})
	tt.Frame()

	// Click the AI Chat toggle button via real UI hit testing.
	if err := tt.Click(tx.WorkbenchAIChatButton()); err != nil {
		t.Fatalf("click AI Chat toggle: %v", err)
	}
	tt.Frame()
	dockID := wb.DockedChatID
	if dockID == "" || !wb.ChatOpen {
		t.Fatal("expected clicking AI Chat toggle to open docked AI split")
	}
	if _, ok := tt.Find(tx.WorkbenchNewDraftChat()); !ok {
		t.Fatalf("expected %q session switcher button in docked AI header", tx.WorkbenchNewDraftChat())
	}
	if _, ok := tt.Find(tx.WorkbenchHideAIButton()); !ok {
		t.Fatalf("expected %q button in docked AI header", tx.WorkbenchHideAIButton())
	}

	// Verify file link/citation from explorer can still target docked chat when open.
	if !expHost.CanAddToChat(rpID) {
		t.Fatal("expected CanAddToChat true when docked AI is open")
	}

	// Pressing Cmd+W while focused on docked AI collapses ONLY AI split.
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	win.FocusedBlockID = dockID
	if !a.closeFocusedPane() {
		t.Fatal("closeFocusedPane should collapse docked AI")
	}
	tt.Frame()
	if wb.ChatOpen || a.wsCtrl().ActiveWorkbench(win) == nil {
		t.Fatalf("expected docked AI collapsed while workbench stayed open, got ChatOpen=%v", wb.ChatOpen)
	}

	// Switching to a registered session parks workbench cleanly and restores session view.
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	if a.wsCtrl().ActiveWorkbench(win) != nil {
		t.Fatal("expected BindActivePaneToSession to park active workbench")
	}
	if a.wsCtrl().IsWorkbenchActive(wb.Key) || a.wsCtrl().Workbenches[wb.Key] == nil {
		t.Fatal("expected workbench kept alive in background")
	}
	if _, ok := tt.Find(tx.WorkbenchStatusBackground()); !ok {
		t.Fatalf("expected %q status on parked workbench row in sidebar strip", tx.WorkbenchStatusBackground())
	}

	// Click parked workbench in sidebar strip to bring it back to foreground.
	if info, ok := tt.AccessNamed(tempBase); !ok {
		t.Fatalf("missing accessible workbench row %q in sidebar", tempBase)
	} else {
		tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	}
	tt.Frame()
	if a.wsCtrl().ActiveWorkbench(win) == nil || a.wsCtrl().ActiveWorkbench(win).Key != wb.Key {
		t.Fatalf("expected workbench %q active again after clicking sidebar row", wb.Key)
	}
	win.FocusedBlockID = rpID
	rp := a.wsCtrl().RightPanels[rpID]
	for len(rp.Surfaces) > 0 {
		if !a.closeFocusedPane() {
			t.Fatal("expected closeFocusedPane to close tab in standalone workbench")
		}
		tt.Frame()
	}
	if a.wsCtrl().ActiveWorkbench(win) == nil {
		t.Fatal("closing last tab must keep standalone workbench open on empty launcher")
	}
	// One more Cmd+W on empty launcher closes the standalone workbench back to primary session view.
	if !a.closeFocusedPane() {
		t.Fatal("expected closeFocusedPane on empty workbench launcher to close workbench")
	}
	tt.Frame()
	if len(a.wsCtrl().Workbenches) != 0 || a.wsCtrl().ActiveWorkbench(win) != nil {
		t.Fatalf("expected workbench closed completely, got %v", a.wsCtrl().Workbenches)
	}
	_ = agentproto.Project{}
}

func TestWorkbenchHostModeAndSidebarClose(t *testing.T) {
	_, a, _, _, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tx := locales.In("en")
	tt := newTester(t, a)
	tt.Frame()

	// Host workbench opens with Terminal/Files launcher support without needing a directory first.
	hostRPID := a.wsCtrl().OpenHostWorkbench("@srv-remote", "")
	if hostRPID == "" {
		t.Fatal("expected host workbench block ID")
	}
	tt.Frame()
	wb := a.wsCtrl().WorkbenchContainingBlock(hostRPID)
	if wb == nil || wb.Mode != kit.WorkbenchModeHost {
		t.Fatalf("expected host workbench, got %+v", wb)
	}
	expHost := &explorerHost{a: a}
	if !expHost.CanAddToChat(hostRPID) {
		t.Fatal("expected CanAddToChat true for host workbench")
	}

	// Click the sidebar strip Close Workbench button (smallest X among matching Close Workbench buttons).
	var closeRect struct {
		x, y, w, h float32
		found      bool
	}
	for _, item := range tt.AccessAll() {
		if item.Name == tx.WorkbenchClose() && item.Bounds.W > 0 {
			if !closeRect.found || item.Bounds.X < closeRect.x {
				closeRect.x, closeRect.y, closeRect.w, closeRect.h = item.Bounds.X, item.Bounds.Y, item.Bounds.W, item.Bounds.H
				closeRect.found = true
			}
		}
	}
	if !closeRect.found {
		t.Fatalf("expected %q button in sidebar strip", tx.WorkbenchClose())
	}
	tt.ClickAt(ui.Point{X: closeRect.x + closeRect.w/2, Y: closeRect.y + closeRect.h/2})
	tt.Frame()
	if len(a.wsCtrl().Workbenches) != 0 {
		t.Fatalf("expected host workbench closed via sidebar strip button")
	}
}
