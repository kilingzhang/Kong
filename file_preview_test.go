package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/testpreview"
)

func clickFileLink(t *testing.T, tt *testpreview.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err == nil {
		return
	}
	// Markdown links with inline LinkIcon prepend U+FFFC (object replacement) + U+2060 (word joiner).
	if err := tt.Click("\uFFFC\u2060" + label); err != nil {
		t.Fatal(err)
	}
}

func setupFilePreviewFixtures(t *testing.T, repoDir string) (serviceGoPath, readmePath, imagePath, binPath string) {
	t.Helper()

	serviceGoPath = filepath.Join(repoDir, "internal", "codexsvc", "service.go")
	if err := os.MkdirAll(filepath.Dir(serviceGoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var src strings.Builder
	src.WriteString("package codexsvc\n\n")
	for ln := 3; ln <= 1200; ln++ {
		switch ln {
		case 349:
			src.WriteString("func HydrateSession(id string) string { // MARK_LINE_349")
		case 660:
			src.WriteString("\tconst approvalPolicy = \"on-request\" // MARK_LINE_660")
		case 1090:
			src.WriteString("\treturn formatHistoryTurn(turnID) // MARK_LINE_1090")
		default:
			fmt.Fprintf(&src, "var generatedLine%04d = %d", ln, ln)
		}
		if ln < 1200 {
			src.WriteByte('\n')
		}
	}
	if err := os.WriteFile(serviceGoPath, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	readmePath = filepath.Join(repoDir, "README.md")
	var md strings.Builder
	md.WriteString("# Kong Workspace\n\nRendered overview paragraph.\n\n")
	for i := 5; i <= 60; i++ {
		if i == 45 {
			md.WriteString("## Line 45 Section Anchor\n")
		} else {
			fmt.Fprintf(&md, "- Documentation item %02d in README\n", i)
		}
	}
	if err := os.WriteFile(readmePath, []byte(md.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	imagePath = filepath.Join(repoDir, "logo.png")
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 72, G: 132, B: 238, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imagePath, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	binPath = filepath.Join(repoDir, "payload.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 0x50, 0x4e, 0x00, 0x01, 0x02, 0x03}, 0o644); err != nil {
		t.Fatal(err)
	}
	return serviceGoPath, readmePath, imagePath, binPath
}

func setupFilePreviewAgentApp(t *testing.T, lang string) (*agentTestHarness, *app, agentproto.Project, agentproto.Session, agentproto.Session, string, string, string, string) {
	t.Helper()
	h := newAgentTestHarness(t, nil)
	repoDir := h.repoDir
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}
	svcGo, readme, imgPath, binPath := setupFilePreviewFixtures(t, repoDir)

	a := newApp()
	a.prefs.Interface.Language = lang
	a.prefs.Interface.Scheme = 1
	a.material = 0
	a.motion = int(kit.MotionOff) // deterministic 1-frame settle unless explicitly testing motion
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
		Models: []agentproto.ModelOption{
			{
				ID:                     "gpt-6.1-sol",
				Model:                  "gpt-6.1-sol",
				DisplayName:            "GPT-6.1-Sol",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	}

	proj, _, err := h.svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := h.svc.CreateSession(proj.ID, "理解下当前项目", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := h.svc.CreateSession(proj.ID, "跟进改动", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	return h, a, proj, s1, s2, svcGo, readme, imgPath, binPath
}

func findTiledBlockByKind(wl *workspaceLayout, win *WorkspaceWindow, kind string) *UIBlock {
	for _, layer := range win.Layers {
		if layer.Kind != layerKindTiled {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == kind {
				return blk
			}
		}
	}
	return nil
}

func assertLineVisibleAndHighlighted(t *testing.T, a *app, tt *testpreview.Tester, blockID string, wantLine1Based int) {
	t.Helper()
	for i := 0; i < 3 && tt.FramePending(); i++ {
		tt.Frame()
	}
	snap, ok := a.explorer().PreviewSnapshot(blockID)
	if !ok || snap.TargetLine != wantLine1Based {
		t.Fatalf("snap.TargetLine = %d (ok=%v), want %d", snap.TargetLine, ok, wantLine1Based)
	}
	wantStatus := a.msg().FilePreviewStatusCursor(strconv.Itoa(wantLine1Based), strconv.Itoa(max(1, snap.TargetCol)))
	if !tt.HasText(wantStatus) {
		t.Fatalf("expected cursor footer %q, texts=%v", wantStatus, tt.Texts())
	}
}

func TestParseFilePreviewTargetAndInlineCodeLinks(t *testing.T) {
	root := t.TempDir()
	relGo := filepath.Join(root, "internal", "codexsvc", "service.go")
	if err := os.MkdirAll(filepath.Dir(relGo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(relGo, []byte("package codexsvc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeFile := filepath.Join(root, "Makefile")
	if err := os.WriteFile(makeFile, []byte("all:\n\techo ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	absPath := "/abs/dir/service.go"
	cases := []struct {
		raw     string
		wantOK  bool
		want    kit.FilePreviewTarget
		relRoot string
	}{
		{
			raw:    "/abs/dir/service.go:1090",
			wantOK: true,
			want:   kit.FilePreviewTarget{Path: absPath, Line: 1090},
		},
		{
			raw:    "/abs/dir/service.go:42:9",
			wantOK: true,
			want:   kit.FilePreviewTarget{Path: absPath, Line: 42, Col: 9},
		},
		{
			raw:    "/abs/dir/service.go:10-25",
			wantOK: true,
			want:   kit.FilePreviewTarget{Path: absPath, Line: 10, EndLine: 25},
		},
		{
			raw:    "/abs/dir/service.go#L88-L96",
			wantOK: true,
			want:   kit.FilePreviewTarget{Path: absPath, Line: 88, EndLine: 96},
		},
		{
			raw:    "file:///abs/dir/service.go#L1090",
			wantOK: true,
			want:   kit.FilePreviewTarget{Path: absPath, Line: 1090},
		},
		{
			raw:    "file:///abs/dir/service.go#L12C4",
			wantOK: true,
			want:   kit.FilePreviewTarget{Path: absPath, Line: 12, Col: 4},
		},
		{
			raw:    "file:///abs/dir/service.go?line=349",
			wantOK: true,
			want:   kit.FilePreviewTarget{Path: absPath, Line: 349},
		},
		{
			raw:     "internal/codexsvc/service.go:349",
			relRoot: root,
			wantOK:  true,
			want:    kit.FilePreviewTarget{Path: relGo, Line: 349},
		},
		{
			raw:     "../../etc/passwd:1",
			relRoot: root,
			wantOK:  false,
		},
		{
			raw:    "https://openai.com/docs:10",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		got, ok := kit.ParseFilePreviewTarget(tc.raw, tc.relRoot)
		if ok != tc.wantOK {
			t.Fatalf("parseFilePreviewTarget(%q) ok=%v, want %v (got=%+v)", tc.raw, ok, tc.wantOK, got)
		}
		if ok && got != tc.want {
			t.Fatalf("parseFilePreviewTarget(%q) = %+v, want %+v", tc.raw, got, tc.want)
		}
	}

	rt := kit.FilePreviewTarget{Path: "/abs/dir/service.go", Line: 10, EndLine: 25}
	encoded := kit.EncodeFilePreviewURL(rt)
	decoded, ok := kit.ParseFilePreviewTarget(encoded, "")
	if !ok || decoded != rt {
		t.Fatalf("encode/decode round-trip(%q) = (%+v, %v), want %+v", encoded, decoded, ok, rt)
	}

	exists := func(p string) bool { return kit.FileExistsOnDisk(p) }
	if got, ok := kit.ResolveInlineCodeFileTarget("internal/codexsvc/service.go:1090", root, exists); !ok || got.Path != relGo || got.Line != 1090 {
		t.Fatalf("inline service.go:1090 = (%+v, %v)", got, ok)
	}
	if got, ok := kit.ResolveInlineCodeFileTarget("Makefile:12", root, exists); !ok || got.Path != makeFile || got.Line != 12 {
		t.Fatalf("inline Makefile:12 = (%+v, %v)", got, ok)
	}
	for _, reject := range []string{"HydrateSession", "ui.Tester", "12:30", "https://openai.com", ""} {
		if got, ok := kit.ResolveInlineCodeFileTarget(reject, root, exists); ok {
			t.Fatalf("inline code %q should be rejected, got %+v", reject, got)
		}
	}
}

func TestAgentFileLinkOpensRightSplitJumpsToLineAndReusesPane(t *testing.T) {
	h, a, _, s1, s2, svcGo, readme, _, _ := setupFilePreviewAgentApp(t, "en")

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	assistantBody := fmt.Sprintf(
		"Key findings in project:\n\n1. History turns need tool conversion. See [service.go:1090](%s:1090).\n\n2. Startup hydration fallback. See [service.go:349](%s:349).\n\n3. Approval policy inline: `internal/codexsvc/service.go:660` and [README.md](%s).\n",
		svcGo, svcGo, readme,
	)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: s1.ID, TurnID: "t-fp"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "user_message", SessionID: s1.ID, TurnID: "t-fp", ItemID: "u-fp", Text: "理解下当前项目"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "item_completed",
		SessionID:  s1.ID,
		TurnID:     "t-fp",
		ItemID:     "a-fp",
		Status:     "assistant",
		DurationMs: 1200,
		Text:       assistantBody,
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: s1.ID, TurnID: "t-fp", Status: "completed"})
	tt.Frame()

	// 1. Click service.go:1090 -> opens right split preview and centers line 1090.
	clickFileLink(t, tt, "service.go:1090")

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	var leafIDs []string
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &leafIDs)
	if len(leafIDs) != 2 {
		t.Fatalf("expected 2 tiled leaves after clicking file link, got %d (%v)", len(leafIDs), leafIDs)
	}
	if win.Layers[0].Layout.Direction != "horizontal" {
		t.Fatalf("expected horizontal split, got %q", win.Layers[0].Layout.Direction)
	}
	leftBlk := wl.Blocks[leafIDs[0]]
	rightBlk := wl.Blocks[leafIDs[1]]
	if leftBlk.Kind != blockKindAgentChat || rightBlk.Kind != blockKindFilePreview {
		t.Fatalf("unexpected split block kinds: left=%q right=%q", leftBlk.Kind, rightBlk.Kind)
	}
	if rightBlk.FilePath != svcGo {
		t.Fatalf("rightBlk.FilePath = %q, want %q", rightBlk.FilePath, svcGo)
	}

	leftBounds, rightBounds := splitPaneBounds(t, tt, a.msg().ContentPaneLabel())
	if rightBounds.X <= leftBounds.X {
		t.Fatalf("expected preview pane to right of chat pane: left=%+v right=%+v", leftBounds, rightBounds)
	}

	if snap, ok := a.explorer().PreviewSnapshot(rightBlk.ID); !ok || snap.Path != svcGo {
		t.Fatalf("missing filePreviewPane snapshot: %+v ok=%v", snap, ok)
	}
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 1090)

	if !tt.HasText("internal") || !tt.HasText("codexsvc") || !tt.HasText("L1090") || !tt.HasText("1200 lines") || !tt.HasText("Ln 1090, Col 1") {
		t.Fatalf("missing expected preview chrome/footer texts in %v", tt.Texts())
	}

	// 2. Click service.go:349 -> reuses existing right preview pane and jumps to line 349.
	clickFileLink(t, tt, "service.go:349")
	leafIDs = nil
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &leafIDs)
	if len(leafIDs) != 2 {
		t.Fatalf("expected right preview pane reuse (2 leaves), got %d", len(leafIDs))
	}
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 349)

	// 3. Scroll preview back to top, then click L349 jump pill to re-center.
	for range 12 {
		tt.Wheel(rightBounds.X+rightBounds.W/2, rightBounds.Y+rightBounds.H/2, 0, -400)
		tt.Frame()
	}
	click(t, tt, a.msg().FilePreviewJumpTarget("349"))
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 349)

	// 4. Click inline code file reference `internal/codexsvc/service.go:660`.
	click(t, tt, "internal/codexsvc/service.go:660")
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 660)

	// 5. While right preview pane is focused, clicking another session parks
	// the whole split layout with the session it belongs to, instead of
	// leaving the preview behind in the new session's tab.
	win.FocusedBlockID = rightBlk.ID
	tt.Frame()
	click(t, tt, s2.Title)
	if leftBlk.SessionID != s2.ID {
		t.Fatalf("left chat pane SessionID = %q, want %q", leftBlk.SessionID, s2.ID)
	}
	if wl.Blocks[rightBlk.ID] != nil {
		t.Fatalf("expected preview pane to leave the window with session %q, still live: %+v", s1.ID, rightBlk)
	}
	leafIDs = nil
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &leafIDs)
	if len(leafIDs) != 1 || leafIDs[0] != leftBlk.ID {
		t.Fatalf("expected a clean chat-only layout for session %q, got %v", s2.ID, leafIDs)
	}
	stash := a.wsCtrl().SessionLayouts[kit.SessionPaneOwnerKey(s1.ID, "", "")]
	if stash == nil || stash.Blocks[rightBlk.ID] == nil {
		t.Fatalf("expected preview pane parked under session %q, stash=%+v", s1.ID, stash)
	}
	if _, ok := a.explorer().PreviewSnapshot(rightBlk.ID); rightBlk.FilePath != svcGo || !ok {
		t.Fatalf("expected parked preview to keep its file and state, got blk=%+v ok=%v", rightBlk, ok)
	}

	// Switching back to the session restores the same preview pane.
	click(t, tt, s1.Title)
	tt.Frame()
	if leftBlk.SessionID != s1.ID {
		t.Fatalf("left chat pane SessionID = %q, want %q", leftBlk.SessionID, s1.ID)
	}
	if wl.Blocks[rightBlk.ID] == nil || rightBlk.FilePath != svcGo {
		t.Fatalf("expected preview pane restored with session %q, got %+v", s1.ID, rightBlk)
	}
	leafIDs = nil
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &leafIDs)
	if len(leafIDs) != 2 || !slices.Contains(leafIDs, rightBlk.ID) {
		t.Fatalf("expected restored chat+preview split, got %v", leafIDs)
	}
	_ = h
}

func TestFilePreviewMarkdownModesFindWrapCopyTimerAndFallbacks(t *testing.T) {
	_, a, proj, s1, _, svcGo, readme, imgPath, binPath := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	// 1. Open README.md without line -> defaults to Rendered Preview; switch to Code; open README.md:45 -> stays in Preview and the jump pill opens Code at the target line.
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: readme})
	tt.Frame()
	rightBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if rightBlk == nil {
		t.Fatal("missing right preview block")
	}
	snap, _ := a.explorer().PreviewSnapshot(rightBlk.ID)
	if snap.KindName != "markdown" || !snap.MarkdownPreviewMode {
		t.Fatalf("expected Markdown rendered mode by default, got %+v", snap)
	}
	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if snap.MarkdownPreviewMode {
		t.Fatal("expected Source button to switch Markdown preview to source editor")
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if !snap.MarkdownPreviewMode {
		t.Fatal("expected Preview button to switch back to rendered Markdown")
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: readme, Line: 45})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if !snap.MarkdownPreviewMode {
		t.Fatal("expected opening README.md:45 to keep the default Rendered Preview mode")
	}
	click(t, tt, a.msg().FilePreviewJumpTarget("45"))
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if snap.MarkdownPreviewMode {
		t.Fatal("expected the L45 jump pill to switch to Source mode")
	}
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 45)

	tt.SetSize(1024, 682)
	tt.Frame()
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: readme, Line: 45, EndLine: 46, PreferSource: true})
	tt.Frame()
	_, pane := splitPaneBounds(t, tt, a.msg().ContentPaneLabel())
	for _, label := range []string{a.msg().FilePreviewModeSource(), a.msg().AgentCopyPath(), a.msg().FilePreviewJumpRange("45", "46")} {
		button, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || button.Bounds.X < pane.X || button.Bounds.X+button.Bounds.W > pane.X+pane.W+1 {
			t.Fatalf("button %q overflows narrow preview: button=%+v pane=%+v", label, button.Bounds, pane)
		}
	}
	tt.SetSize(1100, 760)
	tt.Frame()

	// 2. Word Wrap defaults on, then toggles off and back on; Find overlay, Go-To-Line overlay, Copy Path + 1.5s feedback timer on service.go:1090.
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: svcGo, Line: 1090})
	tt.Frame()
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 1090)

	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if !snap.SoftWrap {
		t.Fatal("expected Word Wrap to be enabled by default")
	}
	click(t, tt, a.msg().FilePreviewToggleWrap())
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if snap.SoftWrap {
		t.Fatal("expected Word Wrap toggle to disable SoftWrap")
	}
	click(t, tt, a.msg().FilePreviewToggleWrap())
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if !snap.SoftWrap {
		t.Fatal("expected second Word Wrap toggle to re-enable SoftWrap")
	}

	click(t, tt, a.msg().FilePreviewFind())
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTextField, a.msg().FilePreviewFind()); !ok {
		t.Fatal("expected the reference app Find bar input to open")
	}
	// Close Find bar (first close button in Find bar, or find all matching Close Pane controls).
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.msg().LayoutClosePane() && info.Bounds.Y > 60 {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			break
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleTextField, a.msg().FilePreviewFind()); ok {
		t.Fatal("expected Find bar to close")
	}

	// Go-to-line bar opened via footer cursor pill.
	var cursorBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.msg().FilePreviewGoToLine() {
			cursorBtn = info
			break
		}
	}
	if cursorBtn.Bounds.W <= 0 {
		t.Fatal("missing Go to Line cursor footer button")
	}
	tt.ClickAt(cursorBtn.Bounds.X+cursorBtn.Bounds.W/2, cursorBtn.Bounds.Y+cursorBtn.Bounds.H/2)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTextField, a.msg().FilePreviewGoToLine()); !ok {
		t.Fatal("expected the reference app Go-To-Line overlay input to open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Copy Path button -> clipboard & 1.5s timer reset.
	click(t, tt, a.msg().AgentCopyPath())
	if got := tt.Clipboard(); got != svcGo {
		t.Fatalf("clipboard = %q, want %q", got, svcGo)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewCopiedPath()); !ok {
		t.Fatal("expected Copied feedback label immediately after Copy Path")
	}
	tt.Advance(1600 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewCopiedPath()); ok {
		t.Fatal("expected Copied feedback to revert after 1.5s")
	}

	// 3. Image preview, missing file, directory, binary fallback states.
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: imgPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if snap.KindName != "image" || !tt.HasText("64 × 48 px") {
		t.Fatalf("expected image preview (64 × 48 px), got snap=%+v texts=%v", snap, tt.Texts())
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: filepath.Join(proj.RootPath, "missing.go"), Line: 12})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if snap.KindName != "not_found" || !tt.HasText(a.msg().FilePreviewNotFoundTitle()) {
		t.Fatalf("expected File Not Found card, got snap=%+v", snap)
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: proj.RootPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if snap.KindName != "directory" || !tt.HasText(a.msg().FilePreviewDirectoryTitle()) {
		t.Fatalf("expected Folder card, got snap=%+v", snap)
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: binPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(rightBlk.ID)
	if snap.KindName != "binary" || !tt.HasText(a.msg().FilePreviewBinaryTitle()) {
		t.Fatalf("expected Binary File card, got snap=%+v", snap)
	}

	// 4. Close right split pane -> deletes preview state and restores 1 leaf.
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	win.FocusedBlockID = rightBlk.ID
	tt.Frame()
	click(t, tt, a.msg().LayoutClosePane())
	var remaining []string
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &remaining)
	if len(remaining) != 1 || remaining[0] != chatID {
		t.Fatalf("expected single chat pane remaining after close, got %v", remaining)
	}
	if _, ok := a.explorer().PreviewSnapshot(rightBlk.ID); ok {
		t.Fatal("expected filePreviews map entry to be cleaned up on close")
	}
}

func TestFilePreviewImageClickOpensOverlay(t *testing.T) {
	_, a, proj, sess, _, _, _, imagePath, _ := setupFilePreviewAgentApp(t, "en")
	data := makeM2TestPNG(1280, 800, color.RGBA{R: 72, G: 132, B: 238, A: 255})
	if err := os.WriteFile(imagePath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	a.explorer().OpenFilePreviewFromBlock(win.FocusedBlockID, proj.RootPath, kit.FilePreviewTarget{Path: imagePath})
	tt.Frame()
	pane := findTiledBlockByKind(wl, win, blockKindFilePreview)
	if pane == nil {
		t.Fatal("expected an image preview split")
	}
	name := filepath.Base(imagePath)
	tile, ok := tt.AccessByRole(ui.RoleButton, name)
	if !ok || tile.Bounds.W <= 0 || tile.Bounds.H <= 0 {
		t.Fatalf("expected a clickable image labelled %q", name)
	}
	x, y := tile.Bounds.X+tile.Bounds.W/2, tile.Bounds.Y+tile.Bounds.H/2
	tt.ClickAt(tile.Bounds.X-20, y)
	tt.Frame()
	if a.media().ImagePreview.Open {
		t.Fatal("clicking next to the image opened the overlay")
	}
	saveMMRenderSnapshot(t, tt, "file_preview_image_split.png")

	var loadedImgSrc ui.ImageSource
	for _, dismiss := range []struct {
		name string
		run  func()
	}{
		{"Escape", func() { tt.Key(0, ui.KeyEscape) }},
		{"backdrop", func() { tt.ClickAt(6, 6) }},
		{"close button", func() { click(t, tt, a.msg().AgentImagePreviewClose()) }},
	} {
		tt.ClickAt(x, y)
		tt.Frame()
		preview := a.media().ImagePreview
		if loadedImgSrc == nil {
			loadedImgSrc = preview.Src
		}
		if !preview.Open || preview.Src == nil || preview.Src != loadedImgSrc || preview.Label != name ||
			preview.Width != 1280 || preview.Height != 800 || preview.Size != int64(len(data)) {
			t.Fatalf("expected the loaded split image and its metadata in the shared preview, got %+v", preview)
		}
		dialog, ok := tt.AccessByRole(ui.RoleDialog, a.msg().AgentImagePreviewTitle())
		if !ok || dialog.Bounds.W <= tile.Bounds.W {
			t.Fatalf("expected the shared dialog to exceed the split image width, got %+v", dialog.Bounds)
		}
		if dismiss.name == "Escape" {
			saveMMRenderSnapshot(t, tt, "file_preview_image_overlay.png")
			tx := a.msg()
			st := &a.media().ImagePreview
			click(t, tt, tx.AgentImagePreviewZoomIn())
			tt.Frame()
			if st.Zoom <= 1 || st.Scroll.MaxX <= 0 || st.Scroll.MaxY <= 0 {
				t.Fatalf("expected the enlarged image to pan on both axes, zoom=%v scroll=%+v", st.Zoom, st.Scroll)
			}
			scrollY := st.Scroll.Y
			tt.Wheel(dialog.Bounds.X+dialog.Bounds.W/2, dialog.Bounds.Y+dialog.Bounds.H/2, 0, 40)
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if st.Scroll.Y == scrollY {
				t.Fatal("expected scrolling to reveal another part of the enlarged image")
			}
			saveMMRenderSnapshot(t, tt, "file_preview_image_zoomed.png")
			click(t, tt, tx.AgentImagePreviewFit())
			click(t, tt, tx.AgentImagePreviewZoomOut())
			tt.Frame()
			if st.Zoom >= 1 || st.Scroll.X != 0 || st.Scroll.Y != 0 {
				t.Fatalf("expected the image to shrink without retaining the pan position, zoom=%v scroll=%+v", st.Zoom, st.Scroll)
			}
		}
		dismiss.run()
		tt.Frame()
		if a.media().ImagePreview.Open || a.media().ImagePreview.Src != nil {
			t.Fatalf("expected %s to close the overlay and release its reference to the image", dismiss.name)
		}
		if snap, ok := a.explorer().PreviewSnapshot(pane.ID); findTiledBlockByKind(wl, win, blockKindFilePreview) != pane || !ok || snap.Path != imagePath {
			t.Fatalf("%s changed the underlying image split", dismiss.name)
		}
	}
}

func TestFilePreviewMarkdownLinkUpdatesPaneTitle(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	docsDir := filepath.Join(proj.RootPath, "docs")
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	aPath := filepath.Join(docsDir, "a.md")
	bPath := filepath.Join(docsDir, "b.md")
	if err := os.WriteFile(aPath, []byte("# A\n\n[Open B](b.md)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("# B doc\n\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: aPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok || snap.Path != aPath {
		t.Fatalf("initial preview path = %+v ok=%v", snap, ok)
	}

	link, ok := tt.AccessByRole(ui.RoleLink, "Open B")
	if !ok {
		t.Fatalf("missing markdown link, texts=%v", tt.Texts())
	}
	tt.ClickAt(link.Bounds.X+link.Bounds.W/2, link.Bounds.Y+link.Bounds.H/2)
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.Path != bPath {
		t.Fatalf("preview path after link click = %q, want %q", snap.Path, bPath)
	}
	if blk.FilePath != bPath {
		t.Fatalf("pane title path = %q, want %q", blk.FilePath, bPath)
	}
	if !tt.HasText("b.md") {
		t.Fatalf("pane title did not follow the linked file, texts=%v", tt.Texts())
	}
}

func TestFilePreviewDefaultsToRenderedAndWrap(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	docPath := filepath.Join(proj.RootPath, "docs", "guide.md")
	if err := os.MkdirAll(filepath.Dir(docPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var doc strings.Builder
	for ln := 1; ln <= 24; ln++ {
		fmt.Fprintf(&doc, "Guide line %02d\n", ln)
	}
	if err := os.WriteFile(docPath, []byte(doc.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: docPath, Line: 12})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok || snap.KindName != "markdown" || !snap.MarkdownPreviewMode {
		t.Fatalf("expected a line-linked Markdown file to open in Rendered Preview, snap=%+v ok=%v", snap, ok)
	}
	if !snap.SoftWrap {
		t.Fatalf("expected Word Wrap on by default, snap=%+v", snap)
	}

	click(t, tt, a.msg().FilePreviewJumpTarget("12"))
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.MarkdownPreviewMode {
		t.Fatal("expected the L12 jump pill to open the Source view")
	}
	assertLineVisibleAndHighlighted(t, a, tt, blk.ID, 12)

	csvPath := filepath.Join(proj.RootPath, "docs", "scores.csv")
	if err := os.WriteFile(csvPath, []byte("name,score\nAda,36\nCara,41\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: csvPath, Line: 2})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "csv" || !tt.HasText("Ada") {
		t.Fatalf("expected a line-linked CSV file to open in table preview, snap=%+v texts=%v", snap, tt.Texts())
	}
}

func TestFilePreviewLocalizationMotionOffAndGlassClassicSurfaces(t *testing.T) {
	_, a, proj, s1, _, svcGo, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	// 1. Entrance animation with motionSnappy settles cleanly and motionOff/ReduceMotion finishes at frame 0.
	a.motion = int(kit.MotionSnappy)
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: svcGo, Line: 1090})
	tt.Frame()
	rightBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	tt.Advance(180 * time.Millisecond)
	tt.Frame()
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 1090)

	a.motion = int(kit.MotionOff)
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: filepath.Join(proj.RootPath, "README.md")})
	tt.Frame()
	if snap, ok := a.explorer().PreviewSnapshot(rightBlk.ID); !ok || !snap.MarkdownPreviewMode {
		t.Fatal("expected Markdown preview mode on README")
	}
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: svcGo, Line: 1090})
	tt.Frame()
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 1090)

	// 2. Live EN -> zh-Hans language switching updates inspector/footer/jump labels immediately.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if !tt.HasText("共 1200 行") || !tt.HasText("第 1090 行，第 1 列") {
		t.Fatalf("expected Simplified Chinese preview footer strings, got texts=%v", tt.Texts())
	}
	wantJumpLabel := a.msg().FilePreviewJumpTarget("1090")
	if _, ok := tt.AccessByRole(ui.RoleButton, wantJumpLabel); !ok {
		t.Fatalf("expected localized jump pill label %q", wantJumpLabel)
	}

	// 3. Narrow 900x600 window keeps pane split non-negative and within bounds.
	tt.SetSize(900, 600)
	tt.Frame()
	leftBounds, rightBounds := splitPaneBounds(t, tt, a.msg().ContentPaneLabel())
	if leftBounds.W < 150 || rightBounds.W < 150 || rightBounds.X+rightBounds.W > 901 {
		t.Fatalf("unexpected narrow 900x600 split bounds: left=%+v right=%+v", leftBounds, rightBounds)
	}
	tt.SetSize(1100, 760)
	tt.Frame()

	// 4. Transparent editor Background preserves Glass & Classic Light/Dark surfaces across active/inactive panes.
	a.prefs.Interface.FadeInactive = "Surface & Content"
	for _, mat := range []int{0, 1} {
		a.material = mat
		for _, scheme := range []int{1, 2} {
			a.prefs.Interface.Scheme = scheme
			dark := scheme == 2
			tt.SetDark(dark)
			tt.Frame()

			p := a.themePalette(dark, kit.Colors(dark))
			theme := &ui.Theme{Dark: dark}
			edTheme := kit.AppEditorTheme(theme, p)
			if edTheme.Background.A != 0 || edTheme.Background.R == 0 {
				t.Fatalf("mat=%d dark=%v: expected non-zero RGB transparent editor Background so resolve() doesn't fill opaque, got %+v", mat, dark, edTheme.Background)
			}
			activeBg, _ := a.wsCtrl().PaneSurfaceStyle(theme, p, false, true)
			inactiveBg, fade := a.wsCtrl().PaneSurfaceStyle(theme, p, false, false)
			if activeBg == inactiveBg || !fade {
				t.Fatalf("mat=%d dark=%v: expected distinct active (%v) and inactive (%v) pane surfaces with fade=%v", mat, dark, activeBg, inactiveBg, fade)
			}
		}
	}
}

func TestFilePreviewHeadlessSnapshots(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveSnapshot := func(name string, tt *testpreview.Tester) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_, a, proj, s1, _, svcGo, readme, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	assistantBody := fmt.Sprintf(
		"我再沿着会话执行和恢复链路看一层，重点判断哪些能力最影响日常使用。\n\n1. **恢复历史完整还原工作过程**\n\n当前恢复路径只保留了基础条目，建议补全工具轨迹。见 [service.go:1090](%s:1090)。\n\n2. **恢复失败与空历史区分**\n\n`HydrateSession` 会在启动失败时返回已有元数据。见 [service.go:349](%s:349) 或 `%s:660`。\n\n3. **项目文档**\n\n参见 [README.md](%s)。\n",
		svcGo, svcGo, "internal/agentsvc/service.go", readme,
	)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: s1.ID, TurnID: "t-snap"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "user_message", SessionID: s1.ID, TurnID: "t-snap", ItemID: "u-snap", Text: "理解下当前项目"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "item_completed",
		SessionID:  s1.ID,
		TurnID:     "t-snap",
		ItemID:     "a-snap",
		Status:     "assistant",
		DurationMs: 1400,
		Text:       assistantBody,
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: s1.ID, TurnID: "t-snap", Status: "completed"})
	tt.Frame()

	clickFileLink(t, tt, "service.go:1090")
	rightBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	assertLineVisibleAndHighlighted(t, a, tt, rightBlk.ID, 1090)

	// 1. Light Glass (zh-Hans, :1090 right split)
	a.material = 0
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	saveSnapshot("file-preview-split-light-glass-zh", tt)

	// 2. Dark Glass (zh-Hans, :1090 right split)
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot("file-preview-split-dark-glass-zh", tt)

	// 3. Light Classic (English, Find bar open)
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.material = 1
	tt.SetDark(false)
	tt.Frame()
	click(t, tt, a.msg().FilePreviewFind())
	tt.Frame()
	saveSnapshot("file-preview-split-light-classic-en", tt)

	// 4. Markdown rendered mode preview
	clickFileLink(t, tt, "README.md")
	tt.Frame()
	a.material = 0
	tt.Frame()
	saveSnapshot("file-preview-markdown-rendered-light", tt)

	_ = proj
}

func TestRemoteAgentInlineCodeFileLinkOpensRightSplit(t *testing.T) {
	host := startPreviewTestHost(t)

	remoteRoot := filepath.Join(t.TempDir(), "utility-x-cli")
	docRel := "docs/guides/how-to-custom-service/rust-um-rust-demo3.md"
	docAbs := filepath.Join(remoteRoot, filepath.FromSlash(docRel))
	if err := os.MkdirAll(filepath.Dir(docAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docAbs, []byte("# um-rust-demo3\n\nRemote guide line 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{Running: true, HostID: "local-host"}

	hostARec := kongproto.HostRecord{ID: "host-a", Label: "offline-box"}
	hostBRec := kongproto.HostRecord{ID: "gpu-box", Label: "lab-pc-01", Endpoints: []string{"unix://" + host.socket}}
	remoteStatus := host.status
	remoteStatus.HostID = "remote-gpu-host"

	projA := agentproto.Project{ID: "proj-a", Name: "utility-x-cli", RootPath: remoteRoot}
	sessA := agentproto.Session{ID: "sess-a", ProjectID: "proj-a", Title: "Offline session"}
	projB := agentproto.Project{ID: "proj-b", Name: "utility-x-cli", RootPath: remoteRoot}
	sessB := agentproto.Session{ID: "sess-b", ProjectID: "proj-b", Title: "Remote session"}

	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{hostARec, hostBRec}
	a.gw.Nodes["host-a"] = &meshNodeState{ServerConnState: serverConnState{
		Record:    hostARec,
		Connected: false,
		Status:    kongproto.ServerStatus{HostID: "remote-a-host"},
		AgentIndex: gateway.QualifyAgentIndex("host-a", agentproto.IndexSnapshot{
			Projects: []agentproto.Project{projA},
			Sessions: []agentproto.Session{sessA},
		}),
	}}
	a.gw.Nodes["gpu-box"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        hostBRec,
		Client:        host.client,
		Connected:     true,
		TransportKind: "ssh",
		Status:        remoteStatus,
		AgentIndex: gateway.QualifyAgentIndex("gpu-box", agentproto.IndexSnapshot{
			Projects: []agentproto.Project{projB},
			Sessions: []agentproto.Session{sessB},
		}),
	}}
	a.gw.Mu.Unlock()
	a.gwMgr().RebuildMergedAgentIndex()

	if !a.gwMgr().UsesGatewayFS("gpu-box") || a.gwMgr().CanOpenInLocalHostShell("gpu-box") {
		t.Fatal("expected usesGatewayFS(gpu-box) == true")
	}

	qSessA := qualifyServerEntityID("host-a", sessA.ID)
	qSessB := qualifyServerEntityID("gpu-box", sessB.ID)

	tt := newWideTester(t, a)

	// Render host-a first with the identical projectRoot while disconnected,
	// then switch the same pane to gpu-box and verify codeLinkCache isolates by serverID.
	a.chatCtrl().BindActivePaneToSession(qSessA)
	svA := a.chatCtrl().State.EnsureSessionView(qSessA)
	svA.Hydration.Hydrated = true
	svA.Items = []*chat.AgentRenderItem{
		{ID: "u-a", TurnID: "t-a", Kind: "user", Completed: true, Status: "completed", Text: "hi"},
		{ID: "a-a", TurnID: "t-a", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "See `" + docRel + ":1`"},
	}
	svA.ContentSeq++
	tt.Frame()

	a.chatCtrl().BindActivePaneToSession(qSessB)
	svB := a.chatCtrl().State.EnsureSessionView(qSessB)
	svB.Hydration.Hydrated = true
	svB.Items = []*chat.AgentRenderItem{
		{ID: "u-b", TurnID: "t-b", Kind: "user", Completed: true, Status: "completed", Text: "出一份文档"},
		{
			ID:        "a-b",
			TurnID:    "t-b",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text:      "文档已写好：\n\n`" + docRel + ":1`\n\n模板：`web-service/web-service-rs-example`，版本：`v0.6.0`。\n",
		},
	}
	svB.ContentSeq++
	tt.Frame()

	// Non-existent remote inline code tokens stay plain text (not clickable links).
	for _, nonFile := range []string{"web-service/web-service-rs-example", "v0.6.0"} {
		if err := tt.Click(nonFile); err == nil {
			t.Fatalf("expected non-existent remote code token %q to stay non-clickable", nonFile)
		}
	}

	// Clicking the existing remote file inline code reference opens the right split preview at line 1.
	clickFileLink(t, tt, docRel+":1")
	rightBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if rightBlk == nil {
		t.Fatal("expected right split file preview to open for remote inline code file link")
	}
	if rightBlk.FilePath != docAbs {
		t.Fatalf("rightBlk.FilePath = %q, want %q", rightBlk.FilePath, docAbs)
	}
	snap, ok := a.explorer().PreviewSnapshot(rightBlk.ID)
	if !ok || snap.ServerID != "gpu-box" || snap.TargetLine != 1 {
		t.Fatalf("unexpected remote preview pane state: %+v ok=%v", snap, ok)
	}
	if !tt.HasText("Remote guide line 2") {
		t.Fatalf("expected remote markdown preview content to load, texts=%v", tt.Texts())
	}
}

func TestRemoteAgentCodeLinkStatRespectsBackoffAndCachesBadRequest(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var statCalls atomic.Int32
	srv.RegisterMethod("fs.stat", "test stat", false, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongrpc.FSStatInput
		_ = json.Unmarshal(payload, &in)
		statCalls.Add(1)
		switch in.Path {
		case "/bad-path":
			return nil, kongproto.NewAPIError("bad_request", 400, "invalid stat path")
		case "/transient-err":
			return nil, kongproto.NewAPIError("internal_error", 500, "temporary stat failure")
		default:
			return kongrpc.FSStatOutput{Path: in.Path, Exists: true, Kind: "file"}, nil
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, pErr := daemonctl.ProbeStatus(ctx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cli, boot, err := kongrpc.Connect(context.Background(), kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "stat-backoff-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	a := newApp()
	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{Running: true, HostID: "local-host"}
	remoteStatus := boot.ServerStatus
	remoteStatus.HostID = "remote-stat-host"
	hostRec := kongproto.HostRecord{ID: "gpu-box", Label: "gpu-box", Endpoints: []string{"unix://" + cfg.SocketPath}}
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{hostRec}
	a.gw.Nodes["gpu-box"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        hostRec,
		Client:        cli,
		Connected:     true,
		TransportKind: "ssh",
		Status:        remoteStatus,
	}}
	a.gw.Mu.Unlock()

	for _, invalid := range []string{"", "relative/token.go", "/has\x00nul"} {
		if exists, pending := a.gwMgr().AgentCachedFileExistsForServer("gpu-box", invalid); exists || pending {
			t.Fatalf("expected invalid path %q -> (false, false), got (%v, %v)", invalid, exists, pending)
		}
	}
	if statCalls.Load() != 0 {
		t.Fatalf("expected 0 RPC calls for invalid paths, got %d", statCalls.Load())
	}

	for i := 0; i < 15; i++ {
		if exists, pending := a.gwMgr().AgentCachedFileExistsForServer("gpu-box", "/transient-err"); exists || pending {
			t.Fatalf("transient err check %d = (%v, %v), want (false, false)", i, exists, pending)
		}
	}
	if got := statCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 fs.stat call during backoff cooldown (even with loaded=false), got %d", got)
	}

	for i := 0; i < 15; i++ {
		if exists, pending := a.gwMgr().AgentCachedFileExistsForServer("gpu-box", "/bad-path"); exists || pending {
			t.Fatalf("bad_request check %d = (%v, %v), want (false, false)", i, exists, pending)
		}
	}
	if got := statCalls.Load(); got != 2 {
		t.Fatalf("expected exactly 2 total fs.stat calls after caching 400 bad_request, got %d", got)
	}
}
