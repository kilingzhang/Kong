package main

import (
	"os"
	"path/filepath"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/ui/kit"
)

// TestSplitPanesFollowSessionSwitch covers the tab rule: auxiliary splits a
// session tab opened stay with that session. Switching the tab to another
// session leaves a clean chat pane and parks the previews; switching back
// restores the exact layout, split ratio, and preview state.
func TestSplitPanesFollowSessionSwitch(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	tmp := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: filepath.Join(tmp, "state")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	dirA := filepath.Join(tmp, "repo-a")
	dirB := filepath.Join(tmp, "repo-b")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if real, err := filepath.EvalSymlinks(dirA); err == nil {
		dirA = real
	}
	if real, err := filepath.EvalSymlinks(dirB); err == nil {
		dirB = real
	}
	projA, _, err := svc.AddProject("Alpha", dirA)
	if err != nil {
		t.Fatal(err)
	}
	projB, _, err := svc.AddProject("Beta", dirB)
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := svc.CreateSession(projA.ID, "Session Alpha", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sessB, snap, err := svc.CreateSession(projB.ID, "Session Beta", "", "")
	if err != nil {
		t.Fatal(err)
	}
	samplePath := filepath.Join(projA.RootPath, "sample.go")
	if err := os.WriteFile(samplePath, []byte("package sample\n\nfunc Hello() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	floatPath := filepath.Join(projA.RootPath, "notes.md")
	if err := os.WriteFile(floatPath, []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.AutoBalance = false
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1280, 800)
	a.chatCtrl().BindActivePaneToSession(sessA.ID)
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatID := win.FocusedBlockID
	if chat := wl.Blocks[chatID]; chat == nil || chat.Kind != blockKindAgentChat || chat.SessionID != sessA.ID {
		t.Fatalf("expected session %q in the chat pane, got %+v", sessA.ID, chat)
	}

	// Build the session's workspace: one file preview split plus one floating
	// preview, each with recognizable pane state.
	a.explorer().OpenFilePreviewFromBlock(chatID, projA.RootPath, kit.FilePreviewTarget{Path: samplePath, Line: 3})
	previewBlk := findTiledBlockByKind(wl, win, blockKindFilePreview)
	if previewBlk == nil {
		t.Fatal("expected an open file preview split")
	}
	previewID := previewBlk.ID
	floatID := wl.AddFloatingLayer(blockKindFilePreview)
	if floatID == "" {
		t.Fatal("expected a floating preview pane")
	}
	floatBlk := wl.Blocks[floatID]
	a.explorer().OpenPreviewTarget(floatID, kit.FilePreviewTarget{Path: floatPath}, projA.RootPath)
	_ = floatBlk
	win.FocusedBlockID = chatID
	tt.Frame()

	// Switching the tab to another session parks every auxiliary pane with
	// the session that opened them.
	a.chatCtrl().BindActivePaneToSession(sessB.ID)
	tt.Frame()

	if blk := wl.Blocks[chatID]; blk == nil || blk.SessionID != sessB.ID {
		t.Fatalf("expected chat pane switched to session %q, got %+v", sessB.ID, blk)
	}
	if win.FocusedBlockID != chatID {
		t.Fatalf("expected focus back on the chat pane, got %q", win.FocusedBlockID)
	}
	var live []string
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &live)
	if len(live) != 1 || live[0] != chatID {
		t.Fatalf("expected clean chat-only layout for session %q, got %v", sessB.ID, live)
	}
	if wl.Blocks[previewID] != nil || wl.Blocks[floatID] != nil {
		t.Fatalf("expected previews to leave session %q, still live", sessB.ID)
	}
	if len(win.Layers) != 1 {
		t.Fatalf("expected floating layer parked too, got %d layers", len(win.Layers))
	}
	stash := a.wsCtrl().SessionLayouts[kit.SessionPaneOwnerKey(sessA.ID, "", "")]
	if stash == nil {
		t.Fatal("expected the session layout parked under session alpha")
	}
	if stash.Blocks[previewID] == nil || stash.Blocks[floatID] == nil {
		t.Fatalf("expected both previews parked under session alpha, got %v", stash.Blocks)
	}
	if len(stash.FloatingLayers) != 1 {
		t.Fatalf("expected one parked floating layer, got %d", len(stash.FloatingLayers))
	}
	if previewBlk.FilePath != samplePath || floatBlk.FilePath != floatPath {
		t.Fatalf("expected parked previews to keep their files, got %q and %q", previewBlk.FilePath, floatBlk.FilePath)
	}
	_, okPreview := a.explorer().PreviewSnapshot(previewID)
	_, okFloat := a.explorer().PreviewSnapshot(floatID)
	if !okPreview || !okFloat {
		t.Fatal("expected parked previews to keep their loaded state")
	}

	// Switching back restores the same previews and split ratio.
	a.chatCtrl().BindActivePaneToSession(sessA.ID)
	tt.Frame()

	if blk := wl.Blocks[chatID]; blk == nil || blk.SessionID != sessA.ID {
		t.Fatalf("expected chat pane back on session %q, got %+v", sessA.ID, blk)
	}
	if wl.Blocks[previewID] == nil || wl.Blocks[previewID].FilePath != samplePath {
		t.Fatalf("expected sample.go preview restored, got %+v", wl.Blocks[previewID])
	}
	if wl.Blocks[floatID] == nil || wl.Blocks[floatID].FilePath != floatPath {
		t.Fatalf("expected floating notes.md preview restored, got %+v", wl.Blocks[floatID])
	}
	if len(win.Layers) != 2 {
		t.Fatalf("expected floating layer restored, got %d layers", len(win.Layers))
	}
	root := win.Layers[0].Layout
	if root == nil || root.Direction != "horizontal" || root.Percent != kit.GoldenSplitPct {
		t.Fatalf("expected restored golden-ratio chat/preview split, got %+v", root)
	}
}

// TestArbitraryFutureBlockKindFollowsOwningSessionAutomatically proves that any
// new split or float pane kind inherits its owning session automatically from
// UIBlock without adding kind-specific switch branches.
func TestArbitraryFutureBlockKindFollowsOwningSessionAutomatically(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	tmp := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: filepath.Join(tmp, "state")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("FutureKind", tmp)
	if err != nil {
		t.Fatal(err)
	}
	sessPeer, _, err := svc.CreateSession(proj.ID, "Peer Chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := svc.CreateSession(proj.ID, "Session Alpha", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sessB, snap, err := svc.CreateSession(proj.ID, "Session Beta", "", "")
	if err != nil {
		t.Fatal(err)
	}

	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.AutoBalance = false
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	leftID := win.FocusedBlockID
	wl.Blocks[leftID].SessionID = sessPeer.ID

	rightID := wl.SplitBlockSideWithPercent(leftID, "right", blockKindAgentChat, 50)
	if rightID == "" {
		t.Fatal("failed to create second primary chat split")
	}
	wl.Blocks[rightID].SessionID = sessA.ID
	win.FocusedBlockID = rightID

	const futureKind = "future-canvas-pane"
	futureID := wl.SplitBlockSideWithPercent(rightID, "right", futureKind, 62)
	if futureID == "" {
		t.Fatal("failed to split hypothetical future pane kind")
	}
	futureBlk := wl.Blocks[futureID]
	if futureBlk == nil || futureBlk.OwnerSessionID != sessA.ID {
		t.Fatalf("expected hypothetical future block to inherit OwnerSessionID=%q automatically, got %+v", sessA.ID, futureBlk)
	}

	// Switch while focus is inside the unknown future pane itself.
	win.FocusedBlockID = futureID
	a.chatCtrl().BindActivePaneToSession(sessB.ID)

	if wl.Blocks[leftID].SessionID != sessPeer.ID {
		t.Fatalf("unrelated peer pane changed to %q", wl.Blocks[leftID].SessionID)
	}
	if wl.Blocks[rightID].SessionID != sessB.ID {
		t.Fatalf("expected owning chat pane switched to %q, got %q", sessB.ID, wl.Blocks[rightID].SessionID)
	}
	if win.FocusedBlockID != rightID {
		t.Fatalf("expected focus on owning chat pane %q, got %q", rightID, win.FocusedBlockID)
	}
	if wl.Blocks[futureID] != nil {
		t.Fatal("future pane stayed in live layout instead of parking with sessA")
	}
	stash := a.wsCtrl().SessionLayouts[kit.SessionPaneOwnerKey(sessA.ID, "", "")]
	if stash == nil || stash.Blocks[futureID] != futureBlk {
		t.Fatalf("expected future pane parked under %q, stash=%+v", sessA.ID, stash)
	}

	// Switch right pane back to sessA -> future pane restores with its 62% split intact.
	a.chatCtrl().BindActivePaneToSession(sessA.ID)
	if wl.Blocks[futureID] != futureBlk {
		t.Fatalf("expected future pane restored under %q, got %+v", sessA.ID, wl.Blocks[futureID])
	}
	restoredSplit := kit.FindSplitParent(win.Layers[0].Layout, rightID)
	if restoredSplit == nil || restoredSplit.Second.BlockID != futureID || restoredSplit.Percent != 62 {
		t.Fatalf("expected restored 62%% split for future pane, got %+v", restoredSplit)
	}
}

func TestMultiChatPreviewExplorerAndDraftPromotionFollowOwner(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h, a, proj, sessA, sessB, _, readme, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	tt.SetSize(1440, 860)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	draftBlk := wl.Blocks[win.FocusedBlockID]
	if draftBlk == nil || draftBlk.SessionID != "" {
		t.Fatalf("expected initial focused draft pane, got %+v", draftBlk)
	}

	// Open both FilePreview and Explorer from the draft pane, then promote draft -> live session.
	a.explorer().OpenFilePreviewFromBlock(draftBlk.ID, proj.RootPath, kit.FilePreviewTarget{Path: readme})
	a.explorer().OpenExplorerInWorkspace(draftBlk.ID, "")
	previewA := findTiledBlockByKind(wl, win, blockKindFilePreview)
	explorerA := findTiledBlockByKind(wl, win, blockKindExplorer)
	if previewA == nil || explorerA == nil {
		t.Fatalf("expected FilePreview and Explorer opened from draft, preview=%v explorer=%v", previewA, explorerA)
	}
	if previewA.OwnerChatBlockID != draftBlk.ID || explorerA.OwnerChatBlockID != draftBlk.ID {
		t.Fatalf("expected both auxiliary panes bound to draft %q, got preview=%q explorer=%q", draftBlk.ID, previewA.OwnerChatBlockID, explorerA.OwnerChatBlockID)
	}

	a.wsCtrl().PromoteDraftPanesToSession(draftBlk, sessA.ID)
	a.chatCtrl().SwitchBlockSession(draftBlk, sessA.ID)
	if previewA.OwnerSessionID != sessA.ID || previewA.OwnerChatBlockID != "" {
		t.Fatalf("expected promoted FilePreview owner=%q, got %+v", sessA.ID, previewA)
	}
	if explorerA.OwnerSessionID != sessA.ID || explorerA.OwnerChatBlockID != "" {
		t.Fatalf("expected promoted Explorer owner=%q, got %+v", sessA.ID, explorerA)
	}

	// Open a second primary chat pane (sessB) and open its own Explorer without hijacking sessA's Explorer.
	chatB := wl.SplitBlockSideWithPercent(draftBlk.ID, "left", blockKindAgentChat, 50)
	wl.Blocks[chatB].SessionID = sessB.ID
	win.FocusedBlockID = chatB
	a.explorer().OpenExplorerInWorkspace(chatB, "")

	explorerCount := 0
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if b := wl.Blocks[id]; b != nil && b.Kind == blockKindExplorer {
			explorerCount++
		}
	}
	if explorerCount != 2 {
		t.Fatalf("expected sessA and sessB in a 2-chat window each to own an Explorer pane, got %d", explorerCount)
	}

	// Switching sessB away parks only sessB's Explorer while sessA keeps its Preview + Explorer.
	otherSess, _, err := h.svc.CreateSession(proj.ID, "Session Gamma", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().BindWorkspaceSession(otherSess.ID, chatB)
	if wl.Blocks[previewA.ID] == nil || wl.Blocks[explorerA.ID] == nil {
		t.Fatal("switching sessB away unexpectedly parked sessA's auxiliary panes")
	}
}
