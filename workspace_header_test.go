package main

import (
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/workspace"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func runWorkspaceTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupWorkspaceTestGitRepo(t *testing.T) (repoDir, bareDir string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	root := t.TempDir()
	bareDir = filepath.Join(root, "origin.git")
	repoDir = filepath.Join(root, "Kong")
	runWorkspaceTestGit(t, root, "init", "--bare", bareDir)
	runWorkspaceTestGit(t, root, "init", "-b", "main", repoDir)
	runWorkspaceTestGit(t, repoDir, "config", "user.name", "Test User")
	runWorkspaceTestGit(t, repoDir, "config", "user.email", "test@example.com")

	var bigLines strings.Builder
	for i := 1; i <= 140; i++ {
		fmt.Fprintf(&bigLines, "line %03d initial content\n", i)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte(bigLines.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "package.json"), []byte(`{"scripts":{"dev":"echo dev"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runWorkspaceTestGit(t, repoDir, "add", "main.go", "package.json")
	runWorkspaceTestGit(t, repoDir, "commit", "-m", "initial")
	runWorkspaceTestGit(t, repoDir, "remote", "add", "origin", bareDir)
	runWorkspaceTestGit(t, repoDir, "push", "-u", "origin", "main")

	// Dirty tracked file + untracked file for Changes stats & scrollable diff.
	var edited strings.Builder
	for i := 1; i <= 140; i++ {
		if i%3 == 0 {
			fmt.Fprintf(&edited, "line %03d updated content for scroll testing\n", i)
		} else {
			fmt.Fprintf(&edited, "line %03d initial content\n", i)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte(edited.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "extra.txt"), []byte("new line 1\nnew line 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return repoDir, bareDir
}

func saveWorkspaceSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		return
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f, err := os.Create(filepath.Join(renderDir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestResidentThreadDetailsPanelAndRightPanelSurfaces(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("ZDOTDIR", t.TempDir())
	repoDir, _ := setupWorkspaceTestGitRepo(t)
	otherDir := t.TempDir()

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj1, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	proj2, _, err := svc.AddProject("Sandbox", otherDir)
	if err != nil {
		t.Fatal(err)
	}
	sess1, _, err := svc.CreateSession(proj1.ID, "Session One", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sess2, snap, err := svc.CreateSession(proj2.ID, "Session Two", "", "")
	if err != nil {
		t.Fatal(err)
	}

	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(svc)
	attachTestTerminalKongd(t, a)
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = proj1.ID

	ctxWin := int64(128000)
	sv1 := a.chatCtrl().State.EnsureSessionView(sess1.ID)
	sv1.TokenUsage = &agentproto.TokenUsageSnapshot{
		TotalTokens:         48200,
		LastTurnTotalTokens: 48200,
		ModelContextWindow:  &ctxWin,
	}

	var launched []string
	a.shell().OpenInAppHook = func(appID, dirPath string) error {
		launched = append(launched, appID+":"+dirPath)
		return nil
	}

	tt := newTester(t, a)
	tt.SetSize(1360, 840)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(sess1.ID)
	tt.Frame()

	tx := a.msg()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()

	// 1. Verify 3 T3 Code buttons on Agent Chat header when Right Panel is closed,
	// and confirm Wire Inspector / Remote Desktop are NOT in the top header bar.
	for _, want := range []string{tx.WorkspaceMenuTooltip(), tx.WorkspaceToggleTerminalTooltip(), tx.WorkspaceToggleChangesTooltip()} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected Agent Chat header button %q", want)
		}
	}
	for _, unwanted := range []string{tx.WireInspectorToggleTooltip(), tx.RemoteDesktopSessionTooltip()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, unwanted); ok {
			t.Fatalf("did not expect top header button %q (managed in Right Panel)", unwanted)
		}
	}

	// 2. Click #1 ([=] Toggle thread details) -> opens RESIDENT ThreadDetailsPanel!
	click(t, tt, tx.WorkspaceMenuTooltip())
	if !a.prefs.Interface.ThreadDetailsOpen {
		t.Fatal("expected ThreadDetailsOpen=true after clicking Toggle thread details")
	}
	// Verify main rows + package.json discovered script ("dev") + git rows are visible.
	if !tt.HasText("dev") || !tt.HasText("main") || !tt.HasText(tx.WorkspaceGitActionCommitPush()) || !tt.HasText(tx.GitChangesPaneTitle()) {
		t.Fatal("expected resident ThreadDetailsPanel rows (including discovered 'dev' script) to render")
	}
	saveWorkspaceSnapshot(t, tt, "01-resident-thread-details-light-en")

	// Clicking in the chat canvas or composer MUST NOT close the resident ThreadDetailsPanel!
	tt.ClickAt(420, 320)
	tt.Frame()
	if !a.prefs.Interface.ThreadDetailsOpen || !tt.HasText(tx.WorkspaceGitActionCommitPush()) {
		t.Fatal("resident ThreadDetailsPanel closed unexpectedly when clicking outside in chat canvas!")
	}

	// 3. Test Context Window & Usage Limits visibility toggles (defaultVisible: false -> true).
	a.gwMgr().SetThreadDetailsItemVisible("contextWindow", true)
	a.gwMgr().SetThreadDetailsItemVisible("usageLimits", true)
	tt.Frame()
	if !tt.HasText(tx.TdItemContextWindow()) || !tt.HasText("48k / 128k") || !tt.HasText(tx.TdItemUsageLimits()) {
		t.Fatal("expected Context window and Usage limits sections when enabled")
	}
	saveWorkspaceSnapshot(t, tt, "02-resident-thread-details-context-usage-en")
	a.gwMgr().ResetThreadDetailsVisibility()
	tt.Frame()

	// 3b. Verify clickable Subagent rows under Lineage and absence of bottom chip row above composer.
	subSess := agentproto.Session{
		ID:        "ses_sub_remotehost",
		ProjectID: proj1.ID,
		Title:     "RemoteHost Native",
		Lineage: agentproto.SessionLineage{
			Kind:            agentproto.LineageKindSubagent,
			ParentSessionID: sess1.ID,
		},
		ProviderSubagent: &agentproto.ProviderSubagentMeta{
			Origin:    agentproto.SubagentOriginAppOwned,
			AgentPath: "/root/RemoteHost Native",
			Role:      "explorer",
			Status:    agentproto.SubagentStatusRunning,
		},
	}
	subSnap := a.chatCtrl().State.Index
	subSnap.Sessions = append(append([]agentproto.Session(nil), subSnap.Sessions...), subSess)
	a.chatCtrl().ApplyAgentIndex(subSnap)
	tt.Frame()
	if tt.HasText(tx.AgentSubagentRowLabel()) {
		t.Fatal("did not expect redundant bottom subagent/sidechat chip row above composer")
	}
	if !tt.HasText("RemoteHost Native") {
		t.Fatal("expected subagent row 'RemoteHost Native' in resident ThreadDetailsPanel Lineage section")
	}
	click(t, tt, "RemoteHost Native")
	tt.Frame()
	compID := a.companion().FindCompanionSplitInWindow(win.ID, a.chatCtrl().PrimaryChatBlockInWindow(win).ID, sess1.ID)
	if compBlk := a.wsCtrl().EnsureLayout().Blocks[compID]; compBlk == nil || compBlk.SessionID != subSess.ID {
		t.Fatalf("expected clicking subagent row in ThreadDetailsPanel to open subagent companion pane, got %+v", compBlk)
	}
	a.companion().CloseSideChatPaneBlock(compID)
	tt.Frame()

	// 4. Open In split dropdown -> Finder preference & launch, while resident card stays open!
	click(t, tt, tx.WorkspaceChooseOpenInApp())
	click(t, tt, "Finder")
	if len(launched) != 1 || launched[0] != "finder:"+proj1.RootPath {
		t.Fatalf("unexpected Open In launch: %v", launched)
	}
	if !a.prefs.Interface.ThreadDetailsOpen {
		t.Fatal("resident ThreadDetailsPanel must remain open after Open In action")
	}

	// 5. ProjectScriptEditorDialog modal: add a custom script with "test" icon and run it!
	clickField := func(label string) {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleTextField, label)
		if !ok {
			t.Fatalf("missing text field %q", label)
		}
		tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
		tt.Frame()
	}
	click(t, tt, tx.TdItemScripts())
	click(t, tt, tx.WorkspaceAddProjectScript())
	tt.Frame()
	click(t, tt, tx.TdScriptIconTest())
	clickField(tx.WorkspaceScriptNameLabel())
	tt.Type("Print Token")
	clickField(tx.WorkspaceScriptCommandLabel())
	tt.Type("printf 'KONG_SCRIPT_RAN_OK\\n'")
	saveWorkspaceSnapshot(t, tt, "03-script-editor-modal-en")
	click(t, tt, tx.ServerRelaySave())
	tt.Frame()

	if pGot, ok := a.chatCtrl().AgentFindProject(proj1.ID); !ok || len(pGot.Scripts) != 1 || pGot.Scripts[0].Icon != "test" {
		t.Fatalf("expected persisted script with icon=test, got %+v", pGot.Scripts)
	}
	// Run primary script ("Print Token") in bottom terminal drawer!
	click(t, tt, "Print Token")
	termBlk := a.wsCtrl().FindOwnedTerminalBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win))
	if termBlk == nil {
		t.Fatal("expected bottom terminal split to open after running project script")
	}
	waitTerminalContains(t, tt, a.term.View(termBlk.ID), "KONG_SCRIPT_RAN_OK")
	// Close bottom terminal drawer.
	click(t, tt, tx.WorkspaceToggleTerminalTooltip())
	tt.Frame()

	// 6. Anchored BranchPicker combobox: create and switch branch while resident card stays open!
	var topBranchBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "main" && info.Bounds.Y < 400 {
			topBranchBtn = info
			break
		}
	}
	if topBranchBtn.Name == "" {
		t.Fatal("missing branch row in resident ThreadDetailsPanel")
	}
	tt.ClickAt(topBranchBtn.Bounds.X+topBranchBtn.Bounds.W/2, topBranchBtn.Bounds.Y+topBranchBtn.Bounds.H/2)
	tt.Frame()
	clickField(tx.WorkspaceBranchesTitle())
	tt.Type("feat/ui-v2")
	click(t, tt, tx.WorkspaceCreateBranch("feat/ui-v2"))
	tt.Frame()
	if cur := runWorkspaceTestGit(t, repoDir, "branch", "--show-current"); cur != "feat/ui-v2" {
		t.Fatalf("expected branch feat/ui-v2, got %q", cur)
	}
	// Switch back to main so we can test Default branch badge & Commit on new branch in CommitDialog!
	_, _, _ = a.chatCtrl().AgentGitSummaryForServer(localServerID, repoDir, "HEAD", true)
	tt.Frame()
	var featBranchBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "feat/ui-v2" && info.Bounds.X > 300 && info.Bounds.Y < 400 {
			featBranchBtn = info
			break
		}
	}
	if featBranchBtn.Name == "" {
		t.Fatal("missing feat/ui-v2 branch button in resident ThreadDetailsPanel")
	}
	tt.ClickAt(featBranchBtn.Bounds.X+featBranchBtn.Bounds.W/2, featBranchBtn.Bounds.Y+featBranchBtn.Bounds.H/2)
	tt.Frame()
	var mainOptBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "main" && info.Bounds.X > 300 {
			mainOptBtn = info
			break
		}
	}
	if mainOptBtn.Name == "" {
		t.Fatal("missing main branch option in BranchPicker popover")
	}
	tt.ClickAt(mainOptBtn.Bounds.X+mainOptBtn.Bounds.W/2, mainOptBtn.Bounds.Y+mainOptBtn.Bounds.H/2)
	tt.Frame()
	if cur := runWorkspaceTestGit(t, repoDir, "branch", "--show-current"); cur != "main" {
		t.Fatalf("expected switch back to main, got %q", cur)
	}

	// 7. CommitDialog modal: Default branch badge, selective file checklist, Commit on new branch!
	click(t, tt, tx.WorkspaceGitMenuMore())
	click(t, tt, tx.WorkspaceGitActionCommit())
	tt.Frame()
	if !tt.HasText(tx.TdCommitDialogTitle()) || !tt.HasText(tx.TdCommitDefaultBranchBadge()) || !tt.HasText(tx.TdCommitOnNewBranch()) {
		t.Fatal("expected Commit changes modal with Default branch badge and Commit on new branch")
	}
	// Expand file checklist and deselect extra.txt so ONLY main.go is committed!
	click(t, tt, tx.TdCommitEditFiles())
	tt.Frame()
	click(t, tt, "extra.txt")
	tt.Frame()
	if !tt.HasText(tx.TdCommitFilesHeader(1, 2)) {
		t.Fatal("expected Files (1 of 2) after deselecting extra.txt")
	}
	saveWorkspaceSnapshot(t, tt, "04-commit-dialog-selective-files-en")
	// Click "Commit on new branch" with empty message (auto-generated)!
	click(t, tt, tx.TdCommitOnNewBranch())
	tt.Frame()

	newBranch := runWorkspaceTestGit(t, repoDir, "branch", "--show-current")
	if !strings.HasPrefix(newBranch, "feat/") {
		t.Fatalf("expected Commit on new branch to checkout feat/*, got %q", newBranch)
	}
	// Verify extra.txt is still uncommitted!
	statusLeft := runWorkspaceTestGit(t, repoDir, "status", "--porcelain")
	if !strings.Contains(statusLeft, "extra.txt") || strings.Contains(statusLeft, "main.go") {
		t.Fatalf("expected only extra.txt left dirty after selective commit, got:\n%s", statusLeft)
	}

	// Close resident ThreadDetailsPanel by clicking [=] again so we have a clean view for #2 -> #3!
	click(t, tt, tx.WorkspaceMenuTooltip())
	tt.Frame()
	if a.prefs.Interface.ThreadDetailsOpen {
		t.Fatal("expected clicking [=] again to close resident ThreadDetailsPanel")
	}

	// 8. Click #2 ([|] Toggle right panel) -> opens #3 Right Panel with "Open a surface"!
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win))
	if rpBlk == nil {
		t.Fatal("expected Right Panel (blockKindRightPanel) to open")
	}
	if !tt.HasText(tx.RpOpenASurface()) ||
		!tt.HasText(tx.RpSurfaceBrowser()) ||
		!tt.HasText(tx.RpSurfaceTerminal()) ||
		!tt.HasText(tx.RpSurfaceFiles()) ||
		!tt.HasText(tx.RpSurfaceDiff()) ||
		!tt.HasText(tx.RpSurfacePR()) ||
		!tt.HasText(tx.RpSurfaceLinkedPRs()) ||
		!tt.HasText(tx.RpSurfaceDevice()) ||
		!tt.HasText(tx.RpSurfaceRemoteDesktop()) ||
		!tt.HasText(tx.RpSurfaceSideChat()) ||
		!tt.HasText(tx.RpSurfaceWireInspector()) {
		t.Fatal("expected all 10 surfaces in Right Panel 'Open a surface' launcher")
	}
	// Verify top-bar coordination: there is ONLY ONE "Toggle right panel" button (on Right Panel's top bar, NOT duplicated on Chat header),
	// and neither Wire Inspector nor Remote Desktop is duplicated in the Right Panel top bar!
	rpToggleCount := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == tx.WorkspaceToggleChangesTooltip() {
			rpToggleCount++
		}
		if info.Role == ui.RoleButton && (info.Name == tx.WireInspectorToggleTooltip() || info.Name == tx.RemoteDesktopSessionTooltip()) {
			t.Fatalf("did not expect %q button in Right Panel top bar", info.Name)
		}
	}
	if rpToggleCount != 1 {
		t.Fatalf("expected exactly 1 Toggle right panel button (on RightPanel topbar), got %d", rpToggleCount)
	}
	saveWorkspaceSnapshot(t, tt, "05-right-panel-open-a-surface-light-en")

	// 8b. Open Wire Inspector surface inside Right Panel and verify live open-state tracking.
	click(t, tt, tx.RpSurfaceWireInspector())
	tt.Frame()
	if !a.isWireInspectorOpenForSession(sess1.ID) {
		t.Fatal("expected isWireInspectorOpenForSession=true when Wire Inspector tab is active in Right Panel")
	}
	if rpInit := a.wsCtrl().RightPanels[rpBlk.ID]; rpInit == nil || len(rpInit.Surfaces) != 1 || rpInit.Surfaces[0].Kind != rpKindWire {
		t.Fatalf("expected Wire Inspector tab in Right Panel, got %+v", rpInit)
	}
	a.wsCtrl().CloseAllRightPanelSurfaces(rpBlk.ID, a.wsCtrl().RightPanels[rpBlk.ID])
	tt.Frame()
	if a.isWireInspectorOpenForSession(sess1.ID) {
		t.Fatal("expected isWireInspectorOpenForSession=false after closing Wire Inspector tab in Right Panel")
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win)) != nil {
		t.Fatal("expected Right Panel to close automatically after closing its last tab")
	}

	// Reopen Right Panel via [|] to test launcher -> Files -> file tab flow.
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	rpBlk = a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win))
	if rpBlk == nil {
		t.Fatal("expected Right Panel to reopen via toggle button")
	}

	// 9. Open Files surface -> click main.go -> opens file tab inside Right Panel!
	click(t, tt, tx.RpSurfaceFiles())
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	click(t, tt, "main.go")
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	if rp == nil || len(rp.Surfaces) != 2 || rp.Surfaces[1].Kind != workspace.RPKindFile {
		t.Fatalf("expected Files + main.go file tab inside Right Panel, got %+v", rp)
	}
	saveWorkspaceSnapshot(t, tt, "06-right-panel-files-and-file-tab-en")

	// 10. Add Diff surface via '+' button and test 3-input TrackScroll on rich diff!
	var edited2 strings.Builder
	for i := 1; i <= 140; i++ {
		if i%2 == 0 {
			fmt.Fprintf(&edited2, "line %03d modified for diff scroll test\n", i)
		} else {
			fmt.Fprintf(&edited2, "line %03d initial content\n", i)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte(edited2.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().InvalidateGitStateForRepo(localServerID, repoDir)

	click(t, tt, tx.RpAddSurfaceTooltip())
	tt.Frame()
	click(t, tt, tx.RpSurfaceDiff())
	tt.Frame()

	var diffSubID string
	for _, s := range rp.Surfaces {
		if s.Kind == rpKindDiff {
			diffSubID = s.SubBlockID
		}
	}
	// Select main.go (140 lines) in the Diff file list so diffScroll has MaxY > 0!
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "main.go" && info.Bounds.Y > 70 {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			break
		}
	}
	gp := a.gitPanel().Pane(diffSubID)
	if gp == nil || gp.SplitDrag.DiffScroll.MaxY <= 0 {
		t.Fatalf("expected scrollable diff inside Right Panel Diff tab, got gp=%+v", gp)
	}
	diffBounds := rpBlk.LastBounds
	scrollPtX := diffBounds.X + diffBounds.W*0.65
	scrollPtY := diffBounds.Y + diffBounds.H*0.65

	// 1) Mouse wheel
	tt.Wheel(scrollPtX, scrollPtY, 0, 160)
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	afterWheel := gp.SplitDrag.DiffScroll.Y
	if afterWheel <= 0 {
		t.Fatalf("expected wheel scroll > 0, got %v", afterWheel)
	}
	// 2) Small-step trackpad swipes
	for range 4 {
		tt.Scroll(scrollPtX, scrollPtY, 0, 12)
		tt.Frame()
	}
	tt.Frame()
	if gp.SplitDrag.DiffScroll.Y <= afterWheel {
		t.Fatalf("expected trackpad swipe > %v, got %v", afterWheel, gp.SplitDrag.DiffScroll.Y)
	}
	// 3) Scrollbar thumb drag upward
	tt.SetPreferences(ui.Preferences{TextScale: 1, AlwaysShowScrollbars: true})
	tt.Wheel(scrollPtX, scrollPtY, 0, gp.SplitDrag.DiffScroll.MaxY+400)
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	beforeDrag := gp.SplitDrag.DiffScroll.Y
	barX := diffBounds.X + diffBounds.W - 6
	thumbStartY := diffBounds.Y + diffBounds.H - 36
	tt.Move(barX, thumbStartY)
	tt.Frame()
	tt.Press(barX, thumbStartY)
	tt.Frame()
	tt.Move(barX, diffBounds.Y+180)
	tt.Frame()
	tt.Release(barX, diffBounds.Y+180)
	tt.Frame()
	if gp.SplitDrag.DiffScroll.Y >= beforeDrag {
		t.Fatalf("expected scrollbar drag upward to reduce Y from %v, got %v", beforeDrag, gp.SplitDrag.DiffScroll.Y)
	}
	saveWorkspaceSnapshot(t, tt, "07-right-panel-diff-tab-en")

	// 11. Test Maximize / Restore [↗] on Right Panel!
	click(t, tt, tx.RpMaximizeTooltip())
	tt.Frame()
	if win.ZoomedBlockID != rpBlk.ID {
		t.Fatalf("expected Right Panel zoomed, got ZoomedBlockID=%q", win.ZoomedBlockID)
	}
	click(t, tt, tx.RpRestoreTooltip())
	tt.Frame()
	if win.ZoomedBlockID != "" {
		t.Fatalf("expected Right Panel restored from zoom, got %q", win.ZoomedBlockID)
	}

	// 12. Switch to Dark Glass + zh-Hans with BOTH resident #1 and #3 open!
	// At 1360px with Right Panel open, chat pane is < 980px so inline card yields to popover mode;
	// at wide width (1920px), chat pane stays >= 980px so BOTH resident #1 and #3 fit cleanly.
	a.wsCtrl().CloseAllRightPanelSurfaces(rpBlk.ID, rp)
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win)) != nil {
		t.Fatal("expected closeAllRightPanelSurfaces to auto-close Right Panel")
	}
	a.wsCtrl().ToggleWorkspaceRightPanel(a.chatCtrl().PrimaryChatBlockInWindow(win).ID)
	a.prefs.Interface.ThreadDetailsOpen = true
	a.prefs.Interface.Scheme = 2
	a.material = 0
	tt.SetDark(true)
	a.setLanguage("zh-Hans")
	tt.Frame()
	if tt.HasText(a.msg().WorkspaceGitActionCommit()) {
		t.Fatal("expected inline ThreadDetailsPanel to yield when Right Panel narrows chat pane below 980px")
	}
	tt.SetSize(1920, 840)
	tt.Frame()
	if !tt.HasText(a.msg().RpOpenASurface()) || !tt.HasText(a.msg().WorkspaceGitActionCommit()) {
		t.Fatal("expected both zh-Hans resident ThreadDetailsPanel and Open a surface launcher on wide canvas")
	}
	saveWorkspaceSnapshot(t, tt, "08-both-panels-dark-glass-zh")
	tt.SetSize(1360, 840)
	tt.Frame()

	// 13. Session switch parks and restores RightPanel + its surfaces!
	a.wsCtrl().OpenRightPanelSurface(a.chatCtrl().PrimaryChatBlockInWindow(win).ID, rpKindBrowser, "http://localhost:3000")
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(sess2.ID)
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win)) != nil {
		t.Fatal("expected Session One's RightPanel to park when switching to Session Two")
	}
	a.chatCtrl().BindActivePaneToSession(sess1.ID)
	tt.Frame()
	restoredRP := a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win))
	if restoredRP == nil || len(a.wsCtrl().RightPanels[restoredRP.ID].Surfaces) != 1 {
		t.Fatal("expected Session One's RightPanel and Browser tab to restore on switch back")
	}

	// Close RightPanel via [|] on RightPanel top bar.
	click(t, tt, a.msg().WorkspaceToggleChangesTooltip())
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win)) != nil {
		t.Fatal("expected clicking [|] on RightPanel top bar to close RightPanel")
	}
}

func TestRightPanelTabBarHorizontalScroll(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.setLanguage("zh-Hans")
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := wl.CreateBlock(blockKindAgentChat)
	win.Layers[0].Layout = &SplitNode{BlockID: chatBlk.ID}
	win.FocusedBlockID = chatBlk.ID
	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatBlk.ID)
	rpBlk := wl.Blocks[rpID]
	rp := a.wsCtrl().EnsureRightPanelPane(rpID)

	// Open 7 distinct tabs so the tab strip overflows a 460pt split pane.
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindBrowser, "")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDevice, "")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindFiles, "")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDiff, "")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindPRs, "")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindWire, "")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindBrowser, "http://localhost:3000")

	var scrollRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		a.wsCtrl().RenderRightPanelBlock(c, rpBlk, workspace.RightPanelBlockOpts{Theme: c.Theme(), Pal: p, Met: kit.Metrics(false), ContentPaneW: 460})
		scrollRect = rp.TabScroll.Bounds(c)
	}, 460, 560)
	tt.Frame()
	tt.Frame()

	if rp.TabScroll.MaxX <= 20 {
		t.Fatalf("expected overflowing tab bar MaxX > 20, got MaxX=%v (X=%v)", rp.TabScroll.MaxX, rp.TabScroll.X)
	}
	// Newly opened rightmost tab should have been revealed automatically.
	if rp.TabScroll.X <= 0 {
		t.Fatalf("expected newest tab auto-revealed at right, got X=%v MaxX=%v", rp.TabScroll.X, rp.TabScroll.MaxX)
	}
	// Verify '+' add button and right-side panel toggle stay inside the 460pt viewport.
	tx := a.msg()
	addInfo, ok := tt.AccessByRole(ui.RoleButton, tx.RpAddSurfaceTooltip())
	if !ok || addInfo.Bounds.X+addInfo.Bounds.W > 460 {
		t.Fatalf("expected '+' add button visible inside 460pt viewport, found=%v bounds=%+v", ok, addInfo.Bounds)
	}
	if scrollRect.W <= 0 || scrollRect.H <= 0 {
		t.Fatalf("expected valid tab scroll container bounds, got %+v", scrollRect)
	}
	cx := scrollRect.X + scrollRect.W/2
	cy := scrollRect.Y + scrollRect.H/2

	// 1. Vertical mouse wheel (dy < 0) over the tab strip scrolls left horizontally.
	beforeWheel := rp.TabScroll.X
	tt.Wheel(cx, cy, 0, -120)
	tt.Frame()
	if rp.TabScroll.X >= beforeWheel-1 {
		t.Fatalf("expected vertical wheel up (dy=-120) to scroll tab bar left from %v, got %v", beforeWheel, rp.TabScroll.X)
	}
	afterWheelLeft := rp.TabScroll.X

	// 2. Vertical mouse wheel (dy > 0) scrolls right horizontally.
	tt.Wheel(cx, cy, 0, 80)
	tt.Frame()
	if rp.TabScroll.X <= afterWheelLeft+1 {
		t.Fatalf("expected vertical wheel down (dy=+80) to scroll tab bar right from %v, got %v", afterWheelLeft, rp.TabScroll.X)
	}

	// 3. Horizontal trackpad swipe (dx < 0) scrolls left natively.
	beforeTrackpad := rp.TabScroll.X
	for range 5 {
		tt.Scroll(cx, cy, -18, 0)
		tt.Frame()
	}
	if rp.TabScroll.X >= beforeTrackpad-1 {
		t.Fatalf("expected horizontal swipe (dx<0) to scroll tab bar left from %v, got %v", beforeTrackpad, rp.TabScroll.X)
	}

	// 4. Reusing an earlier off-screen singleton tab (Device) auto-reveals it into view.
	rp.TabScroll.X = rp.TabScroll.MaxX
	tt.Frame()
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDevice, "")
	tt.Frame()
	tt.Frame()
	if rp.TabScroll.X >= rp.TabScroll.MaxX-1 {
		t.Fatalf("expected reusing off-screen Device tab to scroll left into view, X=%v MaxX=%v", rp.TabScroll.X, rp.TabScroll.MaxX)
	}

	saveWorkspaceHeaderSnapshot(t, tt, "09-right-panel-tabbar-hscroll-zh")
}

func saveWorkspaceHeaderSnapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		return
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(renderDir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestAgentChatHeaderForceRefresh(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("ZDOTDIR", t.TempDir())

	var (
		mu        sync.Mutex
		readCalls int
		replyText = "INITIAL_REPLY_V1"
		addTurn2  bool
	)
	mockCwd := t.TempDir()

	h := newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               mockCwd,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id":            "thr-hdr-refresh-1",
					"projectId":     nil,
					"sessionId":     "ws-hdr-refresh",
					"cliVersion":    "0.169.0",
					"createdAt":     1700000000,
					"cwd":           mockCwd,
					"modelProvider": "openai",
					"preview":       "Hello",
					"source":        "exec",
					"status":        map[string]any{"type": "idle"},
					"turns":         []any{},
					"updatedAt":     1700000000,
					"ephemeral":     false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-1", "status": "completed", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			mu.Lock()
			readCalls++
			curReply := replyText
			withTurn2 := addTurn2
			mu.Unlock()
			turns := []any{
				map[string]any{
					"id":     "turn-1",
					"status": "completed",
					"items": []any{
						map[string]any{"type": "userMessage", "id": "u-1", "content": []any{map[string]any{"type": "text", "text": "Hello force refresh"}}},
						map[string]any{"type": "agentMessage", "id": "a-1", "text": curReply},
					},
				},
			}
			if withTurn2 {
				turns = append(turns, map[string]any{
					"id":     "turn-2",
					"status": "completed",
					"items": []any{
						map[string]any{"type": "userMessage", "id": "u-2", "content": []any{map[string]any{"type": "text", "text": "Latest prompt"}}},
						map[string]any{"type": "agentMessage", "id": "a-2", "text": "LATEST_SERVER_MESSAGE_V2"},
					},
				})
			}
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id":            "thr-hdr-refresh-1",
					"projectId":     nil,
					"sessionId":     "ws-hdr-refresh",
					"cliVersion":    "0.169.0",
					"createdAt":     1700000000,
					"cwd":           mockCwd,
					"modelProvider": "openai",
					"preview":       "Hello force refresh",
					"source":        "exec",
					"status":        map[string]any{"type": "idle"},
					"turns":         turns,
					"updatedAt":     1700000001,
					"ephemeral":     false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	})

	proj, _, err := h.svc.AddProject("RefreshRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Force Refresh Test", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.svc.StartTurn(context.Background(), sess.ID, "Hello force refresh", "", ""); err != nil {
		t.Fatal(err)
	}
	snap = h.svc.Index()

	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = proj.ID

	tt := newTester(t, a)
	tt.SetSize(1280, 820)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	tx := a.msg()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	if chatBlk == nil {
		t.Fatal("expected primary chat block")
	}

	// 1. Force refresh button is rendered next to Toggle thread details in the header.
	refreshBtn, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceForceRefreshTooltip())
	if !ok {
		t.Fatalf("expected Force refresh header button %q", tx.WorkspaceForceRefreshTooltip())
	}
	menuBtn, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceMenuTooltip())
	if !ok {
		t.Fatalf("expected Toggle thread details header button %q", tx.WorkspaceMenuTooltip())
	}
	if refreshBtn.Bounds.X >= menuBtn.Bounds.X {
		t.Fatalf("expected force refresh button left of thread details button, got refreshX=%v menuX=%v", refreshBtn.Bounds.X, menuBtn.Bounds.X)
	}

	// Verify initial hydrated content is visible.
	if !tt.HasText("INITIAL_REPLY_V1") {
		t.Fatalf("expected initial reply visible, texts=%v", tt.Texts())
	}

	// 2. Simulate stale/diverged local text (longer than server text) + cached pane turn heights.
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(chatBlk.ID)
	for _, it := range sv.Items {
		if it.Kind == "assistant" {
			it.Text = "STALE_LOCAL_LONGER_TEXT_THAT_MUST_BE_REPLACED_BY_FORCE_REFRESH"
		}
	}
	sv.ContentSeq++
	if pv.MdLayout.TurnHeights == nil {
		pv.MdLayout.TurnHeights = make(map[string]float32)
	}
	pv.MdLayout.TurnHeights["stale-key"] = 123
	tt.Frame()
	if !tt.HasText("STALE_LOCAL_LONGER_TEXT_THAT_MUST_BE_REPLACED_BY_FORCE_REFRESH") {
		t.Fatal("expected stale text to be rendered before clicking force refresh")
	}

	// Update server response to shorter v1 replacement + new turn 2.
	mu.Lock()
	replyText = "FRESH_SHORT"
	addTurn2 = true
	readsBefore := readCalls
	mu.Unlock()

	epochBefore := sv.RenderEpoch
	click(t, tt, tx.WorkspaceForceRefreshTooltip())
	tt.Frame()

	mu.Lock()
	readsAfter := readCalls
	mu.Unlock()
	if readsAfter <= readsBefore {
		t.Fatalf("expected clicking force refresh to invoke backend thread/read, before=%d after=%d", readsBefore, readsAfter)
	}
	if sv.RenderEpoch != epochBefore+1 {
		t.Fatalf("expected renderEpoch to advance on force refresh, before=%d after=%d", epochBefore, sv.RenderEpoch)
	}
	if _, stillCached := pv.MdLayout.TurnHeights["stale-key"]; stillCached {
		t.Fatal("expected force refresh to clear stale cached turnHeights")
	}
	if tt.HasText("STALE_LOCAL_LONGER_TEXT_THAT_MUST_BE_REPLACED_BY_FORCE_REFRESH") {
		t.Fatal("expected stale text to be completely replaced after force refresh")
	}
	if !tt.HasText("FRESH_SHORT") || !tt.HasText("LATEST_SERVER_MESSAGE_V2") {
		t.Fatalf("expected latest messages rendered after force refresh, texts=%v", tt.Texts())
	}

	// Save snapshot with bottom terminal open (matching user screenshot layout) in Light + EN and Dark + zh-Hans.
	a.wsCtrl().ToggleWorkspaceTerminalSplit(chatBlk.ID)
	tt.Frame()
	saveWorkspaceSnapshot(t, tt, "header-force-refresh-light-en")

	// 3. Force refresh button remains on Chat header even when Right Panel is open.
	a.wsCtrl().ToggleWorkspaceRightPanel(chatBlk.ID)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceForceRefreshTooltip()); !ok {
		t.Fatal("expected Force refresh button to stay on Chat header when Right Panel is open")
	}
	a.wsCtrl().ToggleWorkspaceRightPanel(chatBlk.ID)
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	a.setLanguage("zh-Hans")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().WorkspaceForceRefreshTooltip()); !ok {
		t.Fatalf("expected localized zh-Hans force refresh button %q", a.msg().WorkspaceForceRefreshTooltip())
	}
	saveWorkspaceSnapshot(t, tt, "header-force-refresh-dark-zh")
}

func TestRightPanelClosesAutomaticallyWhenLastTabClosed(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	tt := newTester(t, a)
	tt.SetSize(1280, 800)
	tt.Frame()

	tx := a.msg()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	if chatBlk == nil {
		t.Fatal("expected primary chat block")
	}

	// Open two tabs in Right Panel.
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindBrowser, "")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDevice, "")
	tt.Frame()

	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel to be open")
	}
	rpID := rpBlk.ID
	if rp := a.wsCtrl().RightPanels[rpID]; rp == nil || len(rp.Surfaces) != 2 {
		t.Fatalf("expected 2 Right Panel tabs, got %+v", rp)
	}

	// Closing the first tab keeps the Right Panel open with the remaining tab.
	click(t, tt, tx.RpTabClose()+" "+tx.RpSurfaceBrowser())
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) == nil {
		t.Fatal("expected Right Panel to stay open while another tab remains")
	}
	if rp := a.wsCtrl().RightPanels[rpID]; rp == nil || len(rp.Surfaces) != 1 || rp.Surfaces[0].Kind != rpKindDevice {
		t.Fatalf("expected Device tab to remain after closing Browser tab, got %+v", rp)
	}

	// Even when Right Panel is zoomed, closing the last remaining tab closes the sidebar and returns focus to chat.
	wl.ToggleZoom(rpID)
	tt.Frame()
	if win.ZoomedBlockID != rpID {
		t.Fatalf("expected Right Panel zoomed, got %q", win.ZoomedBlockID)
	}
	click(t, tt, tx.RpTabClose()+" "+tx.RpSurfaceDevice())
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatal("expected closing the last tab to automatically close the Right Panel")
	}
	if a.wsCtrl().RightPanels[rpID] != nil {
		t.Fatal("expected closed Right Panel pane state to be cleaned up")
	}
	if win.ZoomedBlockID != "" {
		t.Fatalf("expected ZoomedBlockID cleared after auto-closing Right Panel, got %q", win.ZoomedBlockID)
	}
	if win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected focus to return to chat block %q, got %q", chatBlk.ID, win.FocusedBlockID)
	}

	// Reopening via the Right Panel toggle still opens the empty launcher.
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) == nil || !tt.HasText(tx.RpOpenASurface()) {
		t.Fatal("expected toggling Right Panel open to show the empty launcher")
	}

	// Closing all tabs via closeAllRightPanelSurfaces also auto-closes the Right Panel.
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindBrowser, "")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDevice, "")
	tt.Frame()
	rpBlk = a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	a.wsCtrl().CloseAllRightPanelSurfaces(rpBlk.ID, a.wsCtrl().RightPanels[rpBlk.ID])
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatal("expected closeAllRightPanelSurfaces to automatically close the Right Panel")
	}
}

func TestRightPanelHidePreservesTabsOnReopen(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("HideRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess1, _, err := h.svc.CreateSession(proj.ID, "Session One", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sess2, snap, err := h.svc.CreateSession(proj.ID, "Session Two", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1280, 800)
	a.chatCtrl().BindActivePaneToSession(sess1.ID)
	tt.Frame()

	tx := a.msg()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	if chatBlk == nil {
		t.Fatal("expected primary chat block")
	}

	// Open two tabs and activate the first (Browser).
	browserID := a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindBrowser, "http://localhost:3000")
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindFiles, "")
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel to open")
	}
	rpID := rpBlk.ID
	rp := a.wsCtrl().RightPanels[rpID]
	rp.ActiveSurfaceID = browserID
	tt.Frame()

	// 1. Clicking [|] hides the Right Panel while keeping its tabs intact.
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatal("expected clicking [|] to hide the Right Panel")
	}
	if win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected focus to return to chat %q, got %q", chatBlk.ID, win.FocusedBlockID)
	}
	if wl.Blocks[rpID] != nil {
		t.Fatal("expected hidden Right Panel block removed from active layout blocks")
	}
	if got := a.wsCtrl().RightPanels[rpID]; got == nil || len(got.Surfaces) != 2 {
		t.Fatalf("expected hidden Right Panel to keep its 2 tabs, got %+v", got)
	}

	// 2. Clicking [|] again restores the same Right Panel and both tabs with Browser still active.
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	reopened := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if reopened == nil || reopened.ID != rpID {
		t.Fatalf("expected reopening [|] to restore Right Panel %q, got %+v", rpID, reopened)
	}
	if got := a.wsCtrl().RightPanels[rpID]; got == nil || len(got.Surfaces) != 2 || got.ActiveSurfaceID != browserID {
		t.Fatalf("expected restored Right Panel to preserve 2 tabs and active Browser tab, got %+v", got)
	}

	// 3. Hiding again and opening a new surface restores existing tabs alongside the new one.
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDevice, "")
	tt.Frame()
	reopened = a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if reopened == nil || reopened.ID != rpID {
		t.Fatalf("expected opening a surface while hidden to restore Right Panel %q, got %+v", rpID, reopened)
	}
	if got := a.wsCtrl().RightPanels[rpID]; got == nil || len(got.Surfaces) != 3 {
		t.Fatalf("expected 3 tabs (2 preserved + 1 new Device), got %+v", got)
	}

	// 4. Hiding on Session One, switching to Session Two and back keeps Right Panel hidden until toggled open.
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(sess2.ID)
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win)) != nil {
		t.Fatal("expected Session Two not to show Session One's hidden Right Panel")
	}
	a.chatCtrl().BindActivePaneToSession(sess1.ID)
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win)) != nil {
		t.Fatal("expected Session One's Right Panel to remain hidden after switching back")
	}
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	reopened = a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win))
	if reopened == nil || reopened.ID != rpID || len(a.wsCtrl().RightPanels[rpID].Surfaces) != 3 {
		t.Fatalf("expected toggling Right Panel open after session round-trip to restore all 3 tabs, got blk=%+v rp=%+v", reopened, a.wsCtrl().RightPanels[rpID])
	}

	// 5. Closing all 3 tabs one-by-one via ⌘W destroys the panel so reopening shows the empty launcher.
	for i := range 3 {
		if !a.closeFocusedPane() {
			t.Fatalf("⌘W #%d failed to close Right Panel tab", i+1)
		}
		tt.Frame()
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, a.chatCtrl().PrimaryChatBlockInWindow(win)) != nil {
		t.Fatal("expected Right Panel closed after closing all tabs")
	}
	if len(a.wsCtrl().HiddenRightPanels) != 0 {
		t.Fatalf("expected no hidden Right Panel after closing all tabs, got %d", len(a.wsCtrl().HiddenRightPanels))
	}
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	if !tt.HasText(tx.RpOpenASurface()) {
		t.Fatal("expected reopening Right Panel after closing all tabs to show the empty launcher")
	}
}

func TestRightPanelUXPolishInteractions(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	tt := newTester(t, a)
	tt.SetSize(1280, 800)
	tt.Frame()

	tx := a.msg()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	if chatBlk == nil {
		t.Fatal("expected primary chat block")
	}

	// 1. Open 3 tabs: Browser (with URL), Files, Device.
	browserID := a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindBrowser, "http://localhost:4321")
	filesID := a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindFiles, "")
	deviceID := a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDevice, "")
	tt.Frame()

	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel open")
	}
	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	if rp == nil || len(rp.Surfaces) != 3 {
		t.Fatalf("expected 3 surfaces, got %+v", rp)
	}

	// 2. Hidden Right Panel badge count & localized tooltip on [|].
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	if got := a.wsCtrl().HiddenRightPanelTabCount(win, chatBlk); got != 3 {
		t.Fatalf("expected hiddenRightPanelTabCount=3, got %d", got)
	}
	toggleBtn, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceToggleChangesTooltip())
	if !ok {
		t.Fatalf("expected toggle button with label %q", tx.WorkspaceToggleChangesTooltip())
	}
	wantHiddenTip := tx.WorkspaceToggleChangesHiddenTooltip(3)
	if !strings.Contains(wantHiddenTip, "3") {
		t.Fatalf("unexpected hidden tooltip: %q", wantHiddenTip)
	}
	_ = toggleBtn
	// Reopen via [|].
	click(t, tt, tx.WorkspaceToggleChangesTooltip())
	tt.Frame()
	if got := a.wsCtrl().HiddenRightPanelTabCount(win, chatBlk); got != 0 {
		t.Fatalf("expected hiddenRightPanelTabCount=0 after reopen, got %d", got)
	}

	// 3. Keyboard tab switching in focused Right Panel: Ctrl+Tab, Cmd+Shift+[, Cmd+1..9.
	if rp.ActiveSurfaceID != deviceID {
		t.Fatalf("expected Device active initially, got %q", rp.ActiveSurfaceID)
	}
	if !a.executeShortcut("client.tab.next") {
		t.Fatal("expected Ctrl+Tab to cycle Right Panel tabs")
	}
	tt.Frame()
	if rp.ActiveSurfaceID != browserID {
		t.Fatalf("expected Ctrl+Tab to wrap from Device to Browser %q, got %q", browserID, rp.ActiveSurfaceID)
	}
	if !a.executeShortcut("client.tab.previous") {
		t.Fatal("expected Ctrl+Shift+Tab to cycle Right Panel tabs backward")
	}
	tt.Frame()
	if rp.ActiveSurfaceID != deviceID {
		t.Fatalf("expected Ctrl+Shift+Tab to wrap back to Device %q, got %q", deviceID, rp.ActiveSurfaceID)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
	tt.Frame()
	if rp.ActiveSurfaceID != filesID {
		t.Fatalf("expected Cmd+Shift+[ to select Files %q, got %q", filesID, rp.ActiveSurfaceID)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	tt.Frame()
	if rp.ActiveSurfaceID != deviceID {
		t.Fatalf("expected Cmd+Shift+] to select Device %q, got %q", deviceID, rp.ActiveSurfaceID)
	}
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if rp.ActiveSurfaceID != browserID {
		t.Fatalf("expected Cmd+1 to select Browser %q, got %q", browserID, rp.ActiveSurfaceID)
	}
	tt.Key(ui.Cmd, ui.Key9)
	tt.Frame()
	if rp.ActiveSurfaceID != deviceID {
		t.Fatalf("expected Cmd+9 to select last tab Device %q, got %q", deviceID, rp.ActiveSurfaceID)
	}

	// 4. Cmd+T in focused Right Panel opens "+" menu instead of a new workspace window,
	//    and Esc / single-key shortcut works inside the "+" popover.
	winCountBefore := len(wl.Windows)
	if !a.executeShortcut("client.tab.new") {
		t.Fatal("expected Cmd+T in focused Right Panel to toggle add menu")
	}
	tt.Frame()
	if len(wl.Windows) != winCountBefore {
		t.Fatalf("Cmd+T in focused Right Panel should not add workspace window: before=%d after=%d", winCountBefore, len(wl.Windows))
	}
	if !rp.AddMenuOpen {
		t.Fatal("expected Cmd+T to open Right Panel add menu")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if rp.AddMenuOpen {
		t.Fatal("expected Esc to close Right Panel add menu")
	}
	click(t, tt, tx.RpAddSurfaceTooltip())
	tt.Frame()
	if !rp.AddMenuOpen {
		t.Fatal("expected clicking + to open add menu")
	}
	tt.Key(0, ui.KeyB)
	tt.Frame()
	if rp.AddMenuOpen {
		t.Fatal("expected pressing B in + menu to close menu and open Browser")
	}
	if len(rp.Surfaces) != 4 {
		t.Fatalf("expected 4 tabs after opening Browser via + menu key B, got %d", len(rp.Surfaces))
	}
	extraBrowserID := rp.ActiveSurfaceID
	a.wsCtrl().CloseRightPanelSurface(rpBlk.ID, rp, extraBrowserID)
	tt.Frame()

	// 5. Drag-to-reorder tabs: drag first tab (Browser "localhost:4321") onto third tab (Device).
	browserTab, ok := tt.AccessByRole(ui.RoleButton, "localhost:4321")
	if !ok {
		t.Fatalf("expected Browser tab button 'localhost:4321', texts=%v", tt.Texts())
	}
	deviceTab, ok := tt.AccessByRole(ui.RoleButton, tx.RpSurfaceDevice())
	if !ok {
		t.Fatalf("expected Device tab button %q", tx.RpSurfaceDevice())
	}
	bx := browserTab.Bounds.X + browserTab.Bounds.W/2
	by := browserTab.Bounds.Y + browserTab.Bounds.H/2
	dx := deviceTab.Bounds.X + deviceTab.Bounds.W/2
	dy := deviceTab.Bounds.Y + deviceTab.Bounds.H/2
	tt.Press(bx, by)
	tt.Move(bx+18, by)
	tt.Move(dx, dy)
	tt.Release(dx, dy)
	tt.Frame()
	if len(rp.Surfaces) != 3 || rp.Surfaces[2].ID != browserID {
		t.Fatalf("expected dragging Browser onto Device to reorder Browser to end, got order=[%s,%s,%s]",
			rp.Surfaces[0].ID, rp.Surfaces[1].ID, rp.Surfaces[2].ID)
	}

	// 6. Middle-click on Files tab closes it.
	filesTab, ok := tt.AccessByRole(ui.RoleButton, tx.RpSurfaceFiles())
	if !ok {
		t.Fatalf("expected Files tab button %q", tx.RpSurfaceFiles())
	}
	fx := filesTab.Bounds.X + filesTab.Bounds.W/2
	fy := filesTab.Bounds.Y + filesTab.Bounds.H/2
	tt.PressButton(2, fx, fy)
	tt.ReleaseButton(2, fx, fy)
	tt.Frame()
	if len(rp.Surfaces) != 2 {
		t.Fatalf("expected middle-click to close Files tab leaving 2 tabs, got %d", len(rp.Surfaces))
	}
	for _, s := range rp.Surfaces {
		if s.ID == filesID {
			t.Fatal("Files tab still present after middle-click")
		}
	}

	// 7. Close remaining tabs so Right Panel closes, then Cmd+Shift+T reopens the last closed tab (with URL).
	a.wsCtrl().CloseRightPanelSurface(rpBlk.ID, rp, deviceID)
	a.wsCtrl().CloseRightPanelSurface(rpBlk.ID, rp, browserID)
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatal("expected Right Panel closed after closing all tabs")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	reopenedRP := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if reopenedRP == nil {
		t.Fatal("expected Cmd+Shift+T to reopen Right Panel with last closed tab")
	}
	rp = a.wsCtrl().RightPanels[reopenedRP.ID]
	page, _ := rp.Surfaces[0].Page.(*extensionsui.PageSurface)
	if rp == nil || len(rp.Surfaces) != 1 || rp.Surfaces[0].Kind != rpKindBrowser || page == nil || page.BrowserURL != "http://localhost:4321" {
		t.Fatalf("expected Cmd+Shift+T to restore Browser tab at http://localhost:4321, got %+v", rp)
	}
}
