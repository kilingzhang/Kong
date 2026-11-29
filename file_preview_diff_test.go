package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"kong/internal/agentproto"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func hasTextFragment(tt *testpreview.Tester, sub string) bool {
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, sub) {
			return true
		}
	}
	return false
}

func TestFilePreviewPendingAddFileDiffApprovalLifecycleAndModes(t *testing.T) {
	_, a, proj, s1, _, _, readme, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()

	latePath := filepath.Join(proj.RootPath, "late-night.txt")
	if fileExistsOnDisk(latePath) {
		t.Fatalf("expected %s to be absent before approval", latePath)
	}

	rawLines := []string{
		"深夜改完最后一行代码，手还停在键盘上。",
		"程序已经跑通了，你却又点开一个文件。",
		"这时窗外传来第一辆公交车的声音。",
		"你终于合上电脑，明天见。",
	}
	diffText := "@@ -0,0 +1,4 @@\n+" + strings.Join(rawLines, "\n+")

	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: s1.ID, TurnID: "t-add"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "user_message", SessionID: s1.ID, TurnID: "t-add", ItemID: "u-add", Text: "写到文件里"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: s1.ID,
		TurnID:    "t-add",
		Item: &agentproto.TurnItem{
			ID:     "fc-add-1",
			Kind:   "file_change",
			Status: "running",
			Changes: []agentproto.FileChangeMeta{{
				Path:      "late-night.txt",
				Kind:      "add",
				Additions: 4,
				Diff:      diffText,
			}},
		},
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: s1.ID,
		Request: &agentproto.PendingRequest{
			ID:        "req-add-1",
			SessionID: s1.ID,
			TurnID:    "t-add",
			ItemID:    "fc-add-1",
			Kind:      agentproto.PendingRequestFileChange,
			GrantRoot: proj.RootPath,
			Changes: []agentproto.FileChangeMeta{{
				Path:      "late-night.txt",
				Kind:      "add",
				Additions: 4,
				Diff:      diffText,
			}},
		},
	})
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	if !hasTextFragment(tt, a.msg().AgentToolDiffAdded()) || !hasTextFragment(tt, "+4") {
		t.Fatalf("expected approval card to display Added badge and +4, texts=%v", tt.Texts())
	}

	// Click "查看变更" -> Frame 0 must open right-split Diff view (never "未找到文件").
	click(t, tt, a.msg().AgentReqViewDiff())
	rightBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if rightBlk == nil {
		t.Fatal("expected right-split file preview pane to open on View Diff click")
	}
	fp := a.paneMaps.filePreviews[rightBlk.ID]
	if fp == nil || !fp.isShowingDiff() {
		t.Fatalf("expected preview pane to show Diff mode on frame 0, fp=%+v", fp)
	}
	if len(fp.diffView.diffRows) != 5 || fp.diffView.diffAdditions != 4 || fp.diffView.diffDeletions != 0 {
		t.Fatalf("unexpected diffRows=%d adds=%d dels=%d", len(fp.diffView.diffRows), fp.diffView.diffAdditions, fp.diffView.diffDeletions)
	}
	if hasTextFragment(tt, a.msg().FilePreviewNotFoundTitle()) || hasTextFragment(tt, "File Not Found") {
		t.Fatalf("pending add diff must never show File Not Found, texts=%v", tt.Texts())
	}
	if !hasTextFragment(tt, rawLines[0]) || !hasTextFragment(tt, a.msg().FilePreviewNotOnDiskYet()) {
		t.Fatalf("expected added file diff line and pending-write status, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewRevealInFinder()); ok {
		t.Fatal("Reveal in Finder should be hidden before pending file exists on disk")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewModeSource()); ok {
		t.Fatal("Source mode switch should stay hidden until file exists on disk")
	}

	// Word Wrap toggle & Copy Diff 1.5s feedback timer.
	if !fp.softWrap {
		t.Fatal("expected Diff view to default to Word Wrap")
	}
	click(t, tt, a.msg().FilePreviewToggleWrap())
	tt.Frame()
	if fp.softWrap {
		t.Fatal("expected Toggle Word Wrap in Diff view to disable fp.softWrap")
	}
	click(t, tt, a.msg().FilePreviewToggleWrap())
	tt.Frame()
	if !fp.softWrap {
		t.Fatal("expected second Toggle Word Wrap click to re-enable fp.softWrap")
	}

	click(t, tt, a.msg().AgentCopyDiff())
	if got := tt.Clipboard(); got != diffText {
		t.Fatalf("copied diff = %q, want %q", got, diffText)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopiedMessage()); !ok {
		t.Fatal("expected immediate Copied feedback after Copy Diff")
	}
	tt.Advance(1600 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopiedMessage()); ok {
		t.Fatal("expected Copy Diff feedback to revert after 1.5s")
	}

	// Simulate user approval -> file written to disk -> item_completed updates open pane live.
	diskBody := strings.Join(rawLines, "\n") + "\n"
	if err := os.WriteFile(latePath, []byte(diskBody), 0o644); err != nil {
		t.Fatal(err)
	}
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: s1.ID, RequestID: "req-add-1"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s1.ID,
		TurnID:    "t-add",
		ItemID:    "fc-add-1",
		Status:    "file_change",
		Item: &agentproto.TurnItem{
			ID:     "fc-add-1",
			Kind:   "file_change",
			Status: "completed",
			Changes: []agentproto.FileChangeMeta{{
				Path:      "late-night.txt",
				Kind:      "add",
				Additions: 4,
				Diff:      diffText,
			}},
		},
	})
	tt.Frame()

	if !fp.isShowingDiff() {
		t.Fatal("expected completed file write to keep open pane in Diff mode instead of snapping away")
	}
	if hasTextFragment(tt, a.msg().FilePreviewNotOnDiskYet()) {
		t.Fatalf("expected footer pending-write label to update to byte size after completion, texts=%v", tt.Texts())
	}
	if !hasTextFragment(tt, formatByteSize(int64(len(diskBody)))) {
		t.Fatalf("expected footer byte size %q after completion, texts=%v", formatByteSize(int64(len(diskBody))), tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewRevealInFinder()); !ok {
		t.Fatal("expected Reveal in Finder action once file is written on disk")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewModeSource()); !ok {
		t.Fatal("expected [Diff | Source] switch once file is written on disk")
	}

	// Switch Source <-> Diff cleanly.
	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	if fp.isShowingDiff() || fp.edState.Buffer == nil || !strings.Contains(fp.textContent, rawLines[0]) {
		t.Fatalf("expected Source mode to show full disk file buffer, showingDiff=%v", fp.isShowingDiff())
	}
	click(t, tt, a.msg().FilePreviewModeDiff())
	tt.Frame()
	if !fp.isShowingDiff() {
		t.Fatal("expected clicking Diff segment to switch back to Diff view")
	}

	// Language switch updates Diff labels live.
	a.prefs.Interface.Language = "en"
	tt.Frame()
	if !hasTextFragment(tt, a.msg().FilePreviewModeDiff()) || !hasTextFragment(tt, a.msg().FilePreviewModeSource()) || !hasTextFragment(tt, a.msg().AgentToolDiffAdded()) {
		t.Fatalf("expected live English localization in Diff inspector, texts=%v", tt.Texts())
	}
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()

	// Markdown file with diff exposes 3-way [Diff | Preview | Source].
	mdDiff := "@@ -1,1 +1,2 @@\n # Project Notes\n+Added line from patch"
	mdTarget, ok := makeFileChangePreviewTarget(agentproto.FileChangeMeta{
		Path:      readme,
		Kind:      "update",
		Additions: 1,
		Diff:      mdDiff,
	}, proj.RootPath)
	if !ok {
		t.Fatal("expected markdown file change target to resolve")
	}
	a.openFilePreviewFromBlock(rightBlk.ID, proj.RootPath, mdTarget)
	tt.Frame()
	if !fp.isShowingDiff() {
		t.Fatal("expected markdown change to open in Diff mode")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewJumpTarget(fmt.Sprintf("%d", fp.targetLine))); ok {
		t.Fatal("expected L<n> jump pill to remain hidden while viewing Diff")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewModeDiff()); !ok {
		t.Fatal("expected Diff segment on markdown file with diff")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewModeRendered()); !ok {
		t.Fatal("expected Preview segment on markdown file with diff")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewModeSource()); !ok {
		t.Fatal("expected Source segment on markdown file with diff")
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	if fp.isShowingDiff() || !fp.mdView.mdPreviewMode {
		t.Fatal("expected Preview segment to show rendered markdown")
	}
	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	if fp.isShowingDiff() || fp.mdView.mdPreviewMode {
		t.Fatal("expected Source segment to show markdown source")
	}
	click(t, tt, a.msg().FilePreviewModeDiff())
	tt.Frame()
	if !fp.isShowingDiff() {
		t.Fatal("expected Diff segment to switch back to markdown diff")
	}

	// Animation Style: Off / ReduceMotion suppresses entrance animation frame loop.
	prevMotion := a.motion
	a.motion = int(kit.MotionOff)
	a.openFilePreviewFromBlock(rightBlk.ID, proj.RootPath, filePreviewTarget{
		Path:          latePath,
		DiffKind:      "add",
		DiffAdditions: 4,
		Diff:          diffText,
		PreferDiff:    true,
	})
	tt.Frame()
	if !fp.mediaView.entranceAt.IsZero() {
		t.Fatal("expected Animation Style Off to skip entrance animation")
	}
	a.motion = prevMotion

	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.openFilePreviewFromBlock(rightBlk.ID, proj.RootPath, filePreviewTarget{
		Path:          readme,
		DiffKind:      "update",
		DiffAdditions: 1,
		Diff:          mdDiff,
		PreferDiff:    true,
	})
	tt.Frame()
	if !fp.mediaView.entranceAt.IsZero() {
		t.Fatal("expected ReduceMotion to skip entrance animation")
	}
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
}

func TestFilePreviewDeletedMovedLegacyRawAndApprovalMerge(t *testing.T) {
	// Verify Markdown "+ item" bullet under legacy raw add vs normalized diff + move footer cleanup.
	mdAdd := agentproto.FileChangeMeta{Path: "notes.md", Kind: "add", Diff: "+ bullet one\n- bullet two\n"}
	rows, hasHunks, adds, dels := parseFileChangeDiffRows(mdAdd)
	if !hasHunks || adds != 2 || dels != 0 || len(rows) != 3 || rows[1].raw != "++ bullet one" {
		t.Fatalf("unexpected raw md add parse: hasHunks=%v adds=%d dels=%d rows=%+v", hasHunks, adds, dels, rows)
	}
	if cleaned := agentCleanUnifiedDiff("@@ -1,1 +1,1 @@\n-a\n+b\n\nMoved to: new/loc.go"); strings.Contains(cleaned, "Moved to:") {
		t.Fatalf("expected Moved to footer to be stripped, got %q", cleaned)
	}

	// Verify approval fallback merges missing Diff from matching session turn item.
	sv := &agentSessionView{
		itemByID: map[string]*agentRenderItem{
			"item-merge": {
				ID:   "item-merge",
				Kind: "file_change",
				Changes: []agentproto.FileChangeMeta{{
					Path: "new.go",
					Kind: "add",
					Diff: "package main\nfunc hi() {}\n",
				}},
			},
		},
	}
	mergedReq := resolveAgentPendingRequestItemFallback(sv, agentproto.PendingRequest{
		Kind:   agentproto.PendingRequestFileChange,
		ItemID: "item-merge",
		Changes: []agentproto.FileChangeMeta{{
			Path: "new.go",
			Kind: "add",
		}},
	})
	if len(mergedReq.Changes) != 1 || mergedReq.Changes[0].Diff == "" {
		t.Fatalf("expected approval fallback to merge Diff from item, got %+v", mergedReq.Changes)
	}

	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()

	// Legacy un-normalized delete item (file absent on disk, Additions/Deletions = 0, raw body).
	deletedPath := filepath.Join(proj.RootPath, "removed-old.go")
	if fileExistsOnDisk(deletedPath) {
		t.Fatalf("expected %s not to exist", deletedPath)
	}
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: s1.ID, TurnID: "t-del"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "user_message", SessionID: s1.ID, TurnID: "t-del", ItemID: "u-del", Text: "删掉旧文件"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s1.ID,
		TurnID:    "t-del",
		ItemID:    "fc-del-1",
		Status:    "file_change",
		Item: &agentproto.TurnItem{
			ID:     "fc-del-1",
			Kind:   "file_change",
			Status: "completed",
			Changes: []agentproto.FileChangeMeta{{
				Path: "removed-old.go",
				Kind: "delete",
				Diff: "package legacy\n\nfunc oldFn() {}\n",
			}},
		},
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: s1.ID, TurnID: "t-del", Status: "completed"})
	tt.Frame()

	// Expand trace group + step if collapsed and click removed-old.go in the diff card.
	svDel := a.agent.ensureSessionView(s1.ID)
	stepLabel := agentToolStepLabel(a.msg(), proj.RootPath, svDel.itemByID["fc-del-1"])
	if _, ok := tt.AccessByRole(ui.RoleButton, "removed-old.go"); !ok {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && (strings.Contains(info.Name, "1 步") || strings.Contains(info.Name, "1 step")) {
				tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
				tt.Advance(250 * time.Millisecond)
				tt.Frame()
				break
			}
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "removed-old.go"); !ok {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == stepLabel {
				tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
				tt.Advance(250 * time.Millisecond)
				tt.Frame()
				break
			}
		}
	}
	click(t, tt, "removed-old.go")
	rightBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if rightBlk == nil {
		t.Fatal("expected deleted file diff click to open right-split preview")
	}
	fp := a.paneMaps.filePreviews[rightBlk.ID]
	if fp == nil || !fp.isShowingDiff() || fp.diffView.diffDeletions != 3 {
		t.Fatalf("expected deleted file preview in Diff mode with 3 deletions, fp=%+v", fp)
	}
	if hasTextFragment(tt, a.msg().FilePreviewNotFoundTitle()) {
		t.Fatalf("deleted file Diff must not render File Not Found, texts=%v", tt.Texts())
	}
	if !hasTextFragment(tt, "package legacy") {
		t.Fatalf("expected deleted file lines in Diff view, texts=%v", tt.Texts())
	}

	// Empty 0-line added file also renders empty-diff card instead of File Not Found.
	emptyTarget, ok := makeFileChangePreviewTarget(agentproto.FileChangeMeta{
		Path: "empty.txt",
		Kind: "add",
		Diff: "",
	}, proj.RootPath)
	if !ok {
		t.Fatal("expected empty add target")
	}
	a.openFilePreviewFromBlock(rightBlk.ID, proj.RootPath, emptyTarget)
	tt.Frame()
	if !fp.isShowingDiff() || !hasTextFragment(tt, a.msg().FilePreviewEmptyDiffBody()) {
		t.Fatalf("expected 0-line add diff to show EmptyDiffBody card, texts=%v", tt.Texts())
	}
	if hasTextFragment(tt, a.msg().FilePreviewNotFoundTitle()) {
		t.Fatalf("0-line add diff must never show File Not Found, texts=%v", tt.Texts())
	}
}

func TestFilePreviewDiffTrackScrollWheelSwipeAndScrollbarDrag(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()

	var bodyLines []string
	for i := 1; i <= 80; i++ {
		bodyLines = append(bodyLines, fmt.Sprintf("+func generatedHelper%02d(input string) string { return input + \"-extra-wide-line-to-verify-horizontal-unwrapped-overflow-%02d\" }", i, i))
	}
	diffText := "@@ -0,0 +1,80 @@\n" + strings.Join(bodyLines, "\n")

	tgt, ok := makeFileChangePreviewTarget(agentproto.FileChangeMeta{
		Path:      "big_generated.go",
		Kind:      "add",
		Additions: 80,
		Diff:      diffText,
	}, proj.RootPath)
	if !ok {
		t.Fatal("expected target")
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	var leafIDs []string
	collectLeafBlockIDs(win.Layers[0].Layout, &leafIDs)
	a.openFilePreviewFromBlock(leafIDs[0], proj.RootPath, tgt)
	tt.Frame()

	rightBlk := findTiledBlockByKind(wl, win, blockKindFilePreview)
	if rightBlk == nil {
		t.Fatal("missing right preview block")
	}
	fp := a.paneMaps.filePreviews[rightBlk.ID]
	if fp == nil || !fp.isShowingDiff() || fp.diffView.diffScroll.MaxY <= 100 {
		t.Fatalf("expected scrollable diff pane with MaxY>100, fp=%v MaxY=%.1f", fp != nil, fp.diffView.diffScroll.MaxY)
	}
	if !fp.softWrap || fp.diffView.diffScroll.MaxX > 1 {
		t.Fatalf("expected Diff view to default to Word Wrap without horizontal overflow, softWrap=%v MaxX=%.1f", fp.softWrap, fp.diffView.diffScroll.MaxX)
	}
	click(t, tt, a.msg().FilePreviewToggleWrap())
	tt.Frame()
	if fp.softWrap || fp.diffView.diffScroll.MaxX <= 10 {
		t.Fatalf("expected unwrapped long lines to produce horizontal scroll MaxX>10, softWrap=%v MaxX=%.1f", fp.softWrap, fp.diffView.diffScroll.MaxX)
	}

	_, rightBounds := splitPaneBounds(t, tt, a.msg().ContentPaneLabel())
	midX := rightBounds.X + rightBounds.W*0.5
	midY := rightBounds.Y + rightBounds.H*0.5

	// Input (a): Mouse wheel down then back up.
	tt.Wheel(midX, midY, 0, 220)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.Y <= 20 {
		t.Fatalf("expected wheel down to scroll diff view, Y=%.1f MaxY=%.1f", fp.diffView.diffScroll.Y, fp.diffView.diffScroll.MaxY)
	}
	tt.Wheel(midX, midY, 0, -400)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.Y > 1 {
		t.Fatalf("expected wheel up to return to top, Y=%.1f", fp.diffView.diffScroll.Y)
	}

	// Input (b): Small-step trackpad swipes down and back up.
	for step := 0; step < 6; step++ {
		tt.Scroll(midX, midY, 0, 18)
		tt.Frame()
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.Y <= 15 {
		t.Fatalf("expected small trackpad swipes down to advance diffScroll.Y, Y=%.1f", fp.diffView.diffScroll.Y)
	}
	tt.Scroll(midX, midY, 0, -300)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.Y > 1 {
		t.Fatalf("expected trackpad swipe up to return to top, Y=%.1f", fp.diffView.diffScroll.Y)
	}

	// Input (c): Vertical scrollbar thumb drag down and back up.
	trackX := rightBounds.X + rightBounds.W - 5
	thumbStartY := rightBounds.Y + 86
	tt.Move(trackX, thumbStartY)
	tt.Frame()
	tt.Press(trackX, thumbStartY)
	tt.Frame()
	tt.Move(trackX, thumbStartY+180)
	tt.Frame()
	tt.Release(trackX, thumbStartY+180)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.Y <= 30 {
		t.Fatalf("expected scrollbar thumb drag down to scroll diff, Y=%.1f MaxY=%.1f (trackX=%.1f thumbY=%.1f)", fp.diffView.diffScroll.Y, fp.diffView.diffScroll.MaxY, trackX, thumbStartY)
	}
	tt.Move(trackX, thumbStartY+180)
	tt.Frame()
	tt.Press(trackX, thumbStartY+180)
	tt.Frame()
	tt.Move(trackX, thumbStartY-20)
	tt.Frame()
	tt.Release(trackX, thumbStartY-20)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.Y > 10 {
		t.Fatalf("expected dragging scrollbar back up near top to reduce Y, Y=%.1f", fp.diffView.diffScroll.Y)
	}

	// Horizontal scroll when not wrapped, then Word Wrap collapses MaxX.
	tt.Wheel(midX, midY, 140, 0)
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.X <= 5 {
		t.Fatalf("expected horizontal wheel on unwrapped diff to increase ScrollX, X=%.1f MaxX=%.1f", fp.diffView.diffScroll.X, fp.diffView.diffScroll.MaxX)
	}
	click(t, tt, a.msg().FilePreviewToggleWrap())
	tt.Frame()
	if !fp.softWrap || fp.diffView.diffScroll.MaxX > 1 {
		t.Fatalf("expected Word Wrap to eliminate horizontal overflow, softWrap=%v MaxX=%.1f", fp.softWrap, fp.diffView.diffScroll.MaxX)
	}
}

func TestTurnDiffPreviewLocalizesTitleAndFollowsUpdates(t *testing.T) {
	_, a, _, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	diff1 := "@@ -0,0 +1,1 @@\n+first revision line\n"
	diff2 := "@@ -0,0 +1,2 @@\n+first revision line\n+second revision line\n"
	a.agent.ensureSessionView(s1.ID).turnDiff = diff1
	a.agentOpenTurnDiffPreview(chatID, s1.ID, a.msg())
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing turn diff preview block")
	}
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp == nil || !fp.isShowingDiff() || fp.turnDiffSessionID != s1.ID {
		t.Fatalf("turn diff preview state = %+v", fp)
	}
	if blk.TurnDiffSessionID != s1.ID {
		t.Fatalf("block turn diff marker = %q, want %q", blk.TurnDiffSessionID, s1.ID)
	}
	if !hasTextFragment(tt, "Turn Changes") {
		t.Fatalf("English turn diff title missing, texts=%v", tt.Texts())
	}
	if hasTextFragment(tt, a.msg().FilePreviewNotOnDiskYet()) {
		t.Fatalf("turn diff footer must not claim the file is pending write, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyPath()); ok {
		t.Fatal("turn diff pane should not offer Copy Path for a virtual file")
	}
	navEntry, ok := a.currentWorkspaceNavEntry()
	if !ok || navEntry.TurnDiffSessionID != s1.ID {
		t.Fatalf("turn diff nav entry = %+v, want session %q", navEntry, s1.ID)
	}

	floatID := a.floatBlockToNewLayer(a.ensureLayout(), blk)
	if floatID == "" {
		t.Fatal("failed to float the turn diff preview")
	}
	tt.Frame()
	floatFP := a.paneMaps.filePreviews[floatID]
	if floatFP == nil || floatFP.turnDiffSessionID != s1.ID {
		t.Fatalf("floated turn diff preview state = %+v", floatFP)
	}

	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_diff_updated", SessionID: s1.ID, Text: diff2})
	tt.Frame()
	for name, pane := range map[string]*filePreviewPane{"tiled": fp, "floating": floatFP} {
		if pane.diffView.diffRaw != diff2 {
			t.Fatalf("%s pane diff = %q, want the updated diff", name, pane.diffView.diffRaw)
		}
		if len(pane.diffView.diffRows) == 0 {
			t.Fatalf("%s pane did not parse the updated diff", name)
		}
	}
	if !hasTextFragment(tt, "second revision line") {
		t.Fatalf("updated diff content missing, texts=%v", tt.Texts())
	}

	diff3 := "@@ -0,0 +1,1 @@\n+hydrated revision line\n"
	a.applyAgentHydrateResult(agentproto.HydrateResult{
		Session:  agentproto.Session{ID: s1.ID},
		TurnDiff: diff3,
	})
	tt.Frame()
	for name, pane := range map[string]*filePreviewPane{"tiled": fp, "floating": floatFP} {
		if pane.diffView.diffRaw != diff3 {
			t.Fatalf("%s pane diff after hydrate = %q, want the hydrated diff", name, pane.diffView.diffRaw)
		}
	}
	if !hasTextFragment(tt, "hydrated revision line") {
		t.Fatalf("hydrated diff content missing, texts=%v", tt.Texts())
	}

	a.applyNavEntry(navEntry)
	tt.Frame()
	if fp.diffView.diffRaw != diff3 || fp.turnDiffSessionID != s1.ID {
		t.Fatalf("navigating back to the turn diff restored %+v, want the hydrated live diff", fp)
	}

	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if !hasTextFragment(tt, "本轮代码变更") {
		t.Fatalf("localized turn diff title missing, texts=%v", tt.Texts())
	}
	if hasTextFragment(tt, "Turn Changes") {
		t.Fatalf("stale English turn diff title still rendered, texts=%v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "turn-diff-zh-live.png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_diff_updated", SessionID: s1.ID, Text: ""})
	tt.Frame()
	if !hasTextFragment(tt, a.msg().FilePreviewEmptyDiffBody()) {
		t.Fatalf("empty turn diff should show the empty diff card, texts=%v", tt.Texts())
	}
	if hasTextFragment(tt, a.msg().FilePreviewNotFoundTitle()) {
		t.Fatalf("empty turn diff must not fall back to File Not Found, texts=%v", tt.Texts())
	}
}

func TestFilePreviewFloatFromHeaderKeepsCurrentContent(t *testing.T) {
	_, a, proj, s1, _, _, readme, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	diffText := "@@ -0,0 +1,2 @@\n+first line of the turn diff\n+second line of the turn diff\n"
	tgt, ok := makeFileChangePreviewTarget(agentproto.FileChangeMeta{
		Path:      "late-night.txt",
		Kind:      "add",
		Additions: 2,
		Diff:      diffText,
	}, proj.RootPath)
	if !ok {
		t.Fatal("expected turn diff target")
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, tgt)
	tt.Frame()
	srcBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if srcBlk == nil {
		t.Fatal("missing tiled preview block")
	}
	srcFP := a.paneMaps.filePreviews[srcBlk.ID]
	if srcFP == nil || !srcFP.isShowingDiff() {
		t.Fatalf("expected the source pane to show the turn diff, fp=%+v", srcFP)
	}

	before := make(map[string]bool)
	for id := range a.ensureLayout().Blocks {
		before[id] = true
	}
	var floatBtn *ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleButton || info.Name != a.msg().LayoutAddFloat() {
			continue
		}
		info := info
		if floatBtn == nil || info.Bounds.X > floatBtn.Bounds.X {
			floatBtn = &info
		}
	}
	if floatBtn == nil {
		t.Fatal("missing + Float header action on the preview pane")
	}
	tt.ClickAt(floatBtn.Bounds.X+floatBtn.Bounds.W/2, floatBtn.Bounds.Y+floatBtn.Bounds.H/2)
	tt.Frame()
	newID := ""
	for id := range a.ensureLayout().Blocks {
		if !before[id] {
			newID = id
			break
		}
	}
	if newID == "" {
		t.Fatal("float header action produced no block")
	}
	newBlk := a.ensureLayout().Blocks[newID]
	if newBlk == nil || newBlk.Kind != blockKindFilePreview {
		t.Fatalf("floated block = %+v, want a file preview", newBlk)
	}
	if newBlk.FilePath != srcBlk.FilePath {
		t.Fatalf("floated preview path = %q, want %q", newBlk.FilePath, srcBlk.FilePath)
	}
	inFloating := false
	for _, layer := range a.ensureLayout().activeWindow().Layers {
		if layer.Kind != layerKindFloating {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		if slices.Contains(ids, newID) {
			inFloating = true
			break
		}
	}
	if !inFloating {
		t.Fatal("expected the copied preview to live in a floating layer")
	}
	fp := a.paneMaps.filePreviews[newID]
	if fp == nil || !fp.isShowingDiff() || fp.diffView.diffRaw != srcFP.diffView.diffRaw {
		t.Fatalf("floated preview lost the turn diff, fp=%+v", fp)
	}
	if !hasTextFragment(tt, "first line of the turn diff") {
		t.Fatalf("floated diff content missing, texts=%v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file-preview-float-turn-diff.png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if !a.ensureLayout().closeBlock(newID) {
		t.Fatal("failed to close the floated diff pane")
	}
	tt.Frame()

	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: readme})
	tt.Frame()
	mdBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if mdBlk == nil {
		t.Fatal("missing rendered markdown preview block")
	}
	beforeMD := make(map[string]bool)
	for id := range a.ensureLayout().Blocks {
		beforeMD[id] = true
	}
	floatBtn = nil
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleButton || info.Name != a.msg().LayoutAddFloat() {
			continue
		}
		info := info
		if floatBtn == nil || info.Bounds.X > floatBtn.Bounds.X {
			floatBtn = &info
		}
	}
	if floatBtn == nil {
		t.Fatal("missing + Float header action on the rendered markdown pane")
	}
	tt.ClickAt(floatBtn.Bounds.X+floatBtn.Bounds.W/2, floatBtn.Bounds.Y+floatBtn.Bounds.H/2)
	tt.Frame()
	mdID := ""
	for id := range a.ensureLayout().Blocks {
		if !beforeMD[id] {
			mdID = id
			break
		}
	}
	if mdID == "" {
		t.Fatal("float header action produced no markdown block")
	}
	mdFP := a.paneMaps.filePreviews[mdID]
	if mdFP == nil || mdFP.kind != fileKindMarkdown || !mdFP.mdView.mdPreviewMode {
		t.Fatalf("floated markdown pane should keep the rendered view, fp=%+v", mdFP)
	}
	if !hasTextFragment(tt, "Kong Workspace") {
		t.Fatalf("floated markdown content missing, texts=%v", tt.Texts())
	}
}

func TestFloatPaneShortcutCopiesPreviewWhenOnlyTiledPane(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	diffText := "@@ -0,0 +1,2 @@\n+shortcut float first line\n+shortcut float second line\n"
	tgt, ok := makeFileChangePreviewTarget(agentproto.FileChangeMeta{
		Path:      "shortcut-float.txt",
		Kind:      "add",
		Additions: 2,
		Diff:      diffText,
	}, proj.RootPath)
	if !ok {
		t.Fatal("expected turn diff target")
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, tgt)
	tt.Frame()
	previewBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if previewBlk == nil {
		t.Fatal("missing tiled preview block")
	}
	if !a.ensureLayout().closeBlock(chatID) {
		t.Fatal("failed to close the chat pane")
	}
	tt.Frame()
	win := a.ensureLayout().activeWindow()
	if win.FocusedBlockID != previewBlk.ID {
		t.Fatalf("focused block = %q, want the remaining preview %q", win.FocusedBlockID, previewBlk.ID)
	}
	srcFP := a.paneMaps.filePreviews[previewBlk.ID]
	if srcFP == nil || !srcFP.isShowingDiff() {
		t.Fatalf("expected the preview to show the diff, fp=%+v", srcFP)
	}

	before := make(map[string]bool)
	for id := range a.ensureLayout().Blocks {
		before[id] = true
	}
	if !a.executeShortcut("pane.float") {
		t.Fatal("pane.float shortcut returned false")
	}
	tt.Frame()
	newID := ""
	for id := range a.ensureLayout().Blocks {
		if !before[id] {
			newID = id
			break
		}
	}
	if newID == "" {
		t.Fatal("pane.float shortcut produced no floating copy")
	}
	nb := a.ensureLayout().Blocks[newID]
	if nb == nil || nb.Kind != blockKindFilePreview || nb.FilePath != previewBlk.FilePath {
		t.Fatalf("floated block = %+v, want a preview of %q", nb, previewBlk.FilePath)
	}
	fp := a.paneMaps.filePreviews[newID]
	if fp == nil || !fp.isShowingDiff() || fp.diffView.diffRaw != srcFP.diffView.diffRaw {
		t.Fatalf("floated preview lost the diff, fp=%+v", fp)
	}
	if !hasTextFragment(tt, "shortcut float first line") {
		t.Fatalf("floated diff content missing, texts=%v", tt.Texts())
	}
	if a.ensureLayout().Blocks[previewBlk.ID] == nil {
		t.Fatal("floating the only tiled pane must keep the original pane")
	}
}

func TestFilePreviewDiffHeadlessSnapshots(t *testing.T) {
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

	_, a, proj, s1, _, svcGo, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()

	diffText := "@@ -0,0 +1,5 @@\n+深夜改完最后一行代码，手还停在键盘上。\n+程序已经跑通了，你却又点开一个文件。\n+那里有个变量名不太顺眼，还有一段逻辑似乎能再短一点。\n+这时窗外传来第一辆公交车的声音。\n+你终于合上电脑。那个变量名，明天应该也还在。"
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: s1.ID, TurnID: "t-snap-diff"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s1.ID,
		TurnID:    "t-snap-diff",
		ItemID:    "u-snap-diff",
		Status:    "user",
		Text:      "写到文件里",
		Item: &agentproto.TurnItem{
			ID:     "u-snap-diff",
			Kind:   "user",
			Status: "completed",
			Text:   "写到文件里",
		},
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: s1.ID,
		Request: &agentproto.PendingRequest{
			ID:        "req-snap-diff",
			SessionID: s1.ID,
			TurnID:    "t-snap-diff",
			ItemID:    "fc-snap-diff",
			Kind:      agentproto.PendingRequestFileChange,
			GrantRoot: proj.RootPath,
			Changes: []agentproto.FileChangeMeta{{
				Path:      "late-night.txt",
				Kind:      "add",
				Additions: 5,
				Diff:      diffText,
			}},
		},
	})
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	// 0. Attached composer tray standalone (Light Classic Warm Clay + Dark Glass).
	a.material = 1
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	saveSnapshot("tray-pending-add-light-classic-zh", tt)

	a.material = 0
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot("tray-pending-add-dark-glass-zh", tt)

	click(t, tt, a.msg().AgentReqViewDiff())
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	// 1. Light Glass (zh-Hans, pending add file diff)
	a.material = 0
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	saveSnapshot("diff-pending-add-light-glass-zh", tt)

	// 2. Dark Glass (zh-Hans, pending add file diff)
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot("diff-pending-add-dark-glass-zh", tt)

	// 3. Light Classic (zh-Hans, after approval completes and disk file exists -> [变更 | 源码])
	latePath := filepath.Join(proj.RootPath, "late-night.txt")
	if err := os.WriteFile(latePath, []byte("深夜改完最后一行代码，手还停在键盘上。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s1.ID,
		TurnID:    "t-snap-diff",
		ItemID:    "fc-snap-diff",
		Status:    "file_change",
		Item: &agentproto.TurnItem{
			ID:     "fc-snap-diff",
			Kind:   "file_change",
			Status: "completed",
			Changes: []agentproto.FileChangeMeta{{
				Path:      "late-night.txt",
				Kind:      "add",
				Additions: 5,
				Diff:      diffText,
			}},
		},
	})
	a.material = 1
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	saveSnapshot("diff-completed-mode-switch-light-classic-zh", tt)

	// 4. Dark Classic (English, Go update patch with + / - lines)
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	rightBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if goTgt, ok := makeFileChangePreviewTarget(agentproto.FileChangeMeta{
		Path:      svcGo,
		Kind:      "update",
		Additions: 2,
		Deletions: 1,
		Diff:      "@@ -10,4 +10,5 @@\n package codexsvc\n-func oldRunner() {}\n+func newRunner() {\n+    normalizeFileChangeDiff(\"add\", \"\", false)\n+}",
	}, proj.RootPath); ok && rightBlk != nil {
		a.openFilePreviewFromBlock(rightBlk.ID, proj.RootPath, goTgt)
	}
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	saveSnapshot("diff-update-dark-classic-en", tt)
}

func TestAttachedComposerTrayMicroPreviewAndSparkSettle(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	a.motion = int(kit.MotionNatural)
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()

	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: s1.ID, TurnID: "t-tray"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s1.ID,
		TurnID:    "t-tray",
		ItemID:    "u-tray",
		Status:    "user",
		Text:      "写到文件里",
		Item: &agentproto.TurnItem{
			ID:     "u-tray",
			Kind:   "user",
			Status: "completed",
			Text:   "写到文件里",
		},
	})
	tt.Frame()

	inRectClosed, okClosed := tt.Find(a.msg().AgentComposerPlaceholder())
	if !okClosed {
		t.Fatalf("expected composer placeholder when closed, texts=%v", tt.Texts())
	}

	rawLines := []string{
		"深夜改完最后一行代码，手还停在键盘上。",
		"程序已经跑通了，你却又点开一个文件。",
		"那里有个变量名不太顺眼，还有一段逻辑似乎能再短一点。",
		"这时窗外传来第一辆公交车的声音。",
		"你终于合上电脑。那个变量名，明天应该也还在。",
	}
	diffText := "@@ -0,0 +1,5 @@\n+" + strings.Join(rawLines, "\n+")

	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: s1.ID,
		Request: &agentproto.PendingRequest{
			ID:        "req-tray-1",
			SessionID: s1.ID,
			TurnID:    "t-tray",
			ItemID:    "fc-tray-1",
			Kind:      agentproto.PendingRequestFileChange,
			GrantRoot: proj.RootPath,
			Changes: []agentproto.FileChangeMeta{{
				Path:      "late-night.txt",
				Kind:      "add",
				Additions: 5,
				Diff:      diffText,
			}},
		},
	})
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	// 1. Unified composer island: tray sits directly above composer-in with anchored bottom (Delta Y <= 1.5pt).
	inRectOpen, okOpen := tt.Find(a.msg().AgentComposerPlaceholder())
	trayHdrRect, okHdr := tt.Find(a.msg().AgentReqFileChangeTitle())
	if !okOpen || !okHdr {
		t.Fatalf("expected tray header & composer input when open, texts=%v", tt.Texts())
	}
	if math.Abs(float64((inRectOpen.Y+inRectOpen.H)-(inRectClosed.Y+inRectClosed.H))) > 1.5 {
		t.Fatalf("expected composer bottom anchored while attached tray open: closed=%+v open=%+v", inRectClosed, inRectOpen)
	}
	if trayHdrRect.Y >= inRectOpen.Y-20 {
		t.Fatalf("expected attached tray header above composer input: hdr=%+v in=%+v", trayHdrRect, inRectOpen)
	}

	// 2. Inline diff micro-preview renders first 4 lines + overflow hint, and clicking it opens split Diff view.
	firstLineRect, hasFirstLine := tt.Find(rawLines[0])
	if !hasFirstLine || !hasTextFragment(tt, "+1") {
		t.Fatalf("expected inline diff micro-preview with first line and +1 overflow, texts=%v", tt.Texts())
	}
	tt.ClickAt(firstLineRect.X+firstLineRect.W/2, firstLineRect.Y+firstLineRect.H/2)
	tt.Frame()
	rightBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if rightBlk == nil || a.paneMaps.filePreviews[rightBlk.ID] == nil || !a.paneMaps.filePreviews[rightBlk.ID].isShowingDiff() {
		t.Fatalf("expected clicking inline diff micro-preview to open right-split Diff view")
	}

	// 3. Clicking Allow Once triggers 200ms spark burst, then resolves & settles with zero idle redraws.
	click(t, tt, a.msg().AgentReqAllowOnce())
	st := getAgentDeckUIState(a, blkID, false)
	if st == nil || st.burstAt.IsZero() {
		t.Fatalf("expected approval spark burst to trigger on primary accept click")
	}
	tt.Advance(40 * time.Millisecond)
	tt.Frame()
	if !tt.FramePending() {
		t.Fatalf("expected active animation frame while spark burst is in progress")
	}

	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: s1.ID, RequestID: "req-tray-1", Outcome: "accepted"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: s1.ID, TurnID: "t-tray", Status: "completed"})
	tt.Frame()
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	tt.Frame()
	if !st.burstAt.IsZero() {
		t.Fatalf("expected spark burst state to clear after 200ms window")
	}
	if tt.FramePending() {
		t.Fatalf("expected zero idle RequestFrame pending once attached tray collapse and spark burst settled")
	}
}

func TestApprovalTrayVisualAuditMatrix(t *testing.T) {
	dir := os.Getenv("KONG_TRAY_AUDIT_DIR")
	if dir == "" {
		t.Skip("KONG_TRAY_AUDIT_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	a.motion = int(kit.MotionOff)

	// Pre-create one chat turn item so idle render has clean bubble layout without background cosmos animation.
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: s1.ID, TurnID: "t-audit"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s1.ID,
		TurnID:    "t-audit",
		ItemID:    "u-audit",
		Status:    "user",
		Text:      "请帮我修改配置并提交发布前检查",
		Item: &agentproto.TurnItem{
			ID:     "u-audit",
			Kind:   "user",
			Status: "completed",
			Text:   "请帮我修改配置并提交发布前检查",
		},
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s1.ID,
		TurnID:    "t-audit",
		ItemID:    "a-audit",
		Status:    "assistant",
		Text:      "我已经准备好变更清单，并等待你的确认。",
		Item: &agentproto.TurnItem{
			ID:     "a-audit",
			Kind:   "assistant",
			Status: "completed",
			Text:   "我已经准备好变更清单，并等待你的确认。",
		},
	})

	writePNG := func(rel string, img image.Image) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, rel), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cropAndSave := func(name string, tt *testpreview.Tester, winW int, rect ui.Rect, padX, padTop, padBot float32) {
		t.Helper()
		img := tt.Image()
		writePNG(name+"_full.png", img)
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		b := img.Bounds()
		scale := float64(b.Dx()) / float64(winW)
		x0 := int(math.Floor(float64(rect.X-padX) * scale))
		y0 := int(math.Floor(float64(rect.Y-padTop) * scale))
		x1 := int(math.Ceil(float64(rect.X+rect.W+padX) * scale))
		y1 := int(math.Ceil(float64(rect.Y+rect.H+padBot) * scale))
		r := image.Rect(x0, y0, x1, y1).Intersect(b)
		if !r.Empty() {
			writePNG(name+"_crop.png", img.SubImage(r))
		}
	}

	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	a.bindActivePaneToSession(s1.ID)

	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	latePath := filepath.Join(proj.RootPath, "late-night.txt")
	diffAdd := "@@ -0,0 +1,5 @@\n+深夜改完最后一行代码，手还停在键盘上。\n+程序已经跑通了，你却又点开一个文件。\n+那里有个变量名不太顺眼，还有一段逻辑似乎能再短一点。\n+这时窗外传来第一辆公交车的声音。\n+你终于合上电脑。那个变量名，明天应该也还在。"
	_ = latePath

	minF := 1.0
	maxF := 10.0

	reqCases := []struct {
		name string
		req  agentproto.PendingRequest
		prep func(pv *agentPaneView)
	}{
		{
			name: "01_filechange_add",
			req: agentproto.PendingRequest{
				ID:        "audit-fc-add",
				Kind:      agentproto.PendingRequestFileChange,
				SessionID: s1.ID,
				GrantRoot: proj.RootPath,
				Changes: []agentproto.FileChangeSummary{{
					Path:      "late-night.txt",
					Kind:      "add",
					Additions: 5,
					Diff:      diffAdd,
				}},
			},
		},
		{
			name: "02_filechange_multi",
			req: agentproto.PendingRequest{
				ID:                "audit-fc-multi",
				Kind:              agentproto.PendingRequestFileChange,
				SessionID:         s1.ID,
				GrantRoot:         proj.RootPath,
				AllowSessionScope: true,
				Reason:            "更新 API 路由与主题样式表，并移除过时脚本",
				Changes: []agentproto.FileChangeSummary{
					{
						Path:      "internal/api/router.go",
						Kind:      "update",
						Additions: 12,
						Deletions: 3,
						Diff:      "@@ -42,4 +42,6 @@\n-    r.Handle(\"/old\", legacyHandler)\n+    r.Handle(\"/v2/health\", healthHandler)\n+    r.Handle(\"/v2/status\", statusHandler)",
					},
					{Path: "web/styles/tray.css", Kind: "update", Additions: 4, Deletions: 2},
					{Path: "scripts/deprecated_sync.sh", Kind: "delete", Deletions: 8},
				},
			},
		},
		{
			name: "03_command_full_4btn",
			req: agentproto.PendingRequest{
				ID:                  "audit-cmd-4btn",
				Kind:                agentproto.PendingRequestCommandExecution,
				SessionID:           s1.ID,
				Command:             "git push origin main --force-with-lease",
				Cwd:                 proj.RootPath,
				Reason:              "需要推送已变基的分支到远程仓库 origin/main",
				AllowSessionScope:   true,
				ExecpolicyAmendment: []string{"git push", "origin"},
			},
		},
		{
			name: "04_permissions_inline_scope",
			req: agentproto.PendingRequest{
				ID:                "audit-perm",
				Kind:              agentproto.PendingRequestPermissions,
				SessionID:         s1.ID,
				AllowSessionScope: true,
				Reason:            "需要访问项目配置目录及发布验证接口以完成环境探测",
				Permissions: &agentproto.PermissionSummary{
					ReadRoots:    []string{proj.RootPath + "/config"},
					WriteRoots:   []string{proj.RootPath + "/dist"},
					NetworkHosts: []string{"api.github.com", "registry.npmjs.org"},
					MacOSSummary: []string{"Automation (System Events)"},
				},
			},
		},
		{
			name: "05_userinput_options_other",
			req: agentproto.PendingRequest{
				ID:        "audit-ui",
				Kind:      agentproto.PendingRequestUserInput,
				SessionID: s1.ID,
				Questions: []agentproto.PendingQuestion{
					{
						ID:       "deploy_mode",
						Header:   "发布策略",
						Question: "选择这次桌面端构建的签名与发布验证路径？",
						IsOther:  true,
						Options: []agentproto.PendingQuestionOption{
							{Label: "先跑 VM 无头验证再构建签名包", Description: "在 cua-pool macOS VM 完成检查后更新 /Applications/Kong.app"},
							{Label: "仅执行本地单元测试", Description: "跳过 GUI 安装，保留当前已安装版本"},
						},
					},
					{
						ID:       "followup",
						Header:   "清理策略",
						Question: "验证完成后是否清理临时日志目录？",
					},
				},
			},
			prep: func(pv *agentPaneView) {
				pv.reqDeck.reqOtherSelected = map[string]bool{"deploy_mode": true}
				pv.reqDeck.reqOtherText = map[string]string{"deploy_mode": "同时保留 Stage 2 对比截图路径"}
			},
		},
		{
			name: "05b_userinput_selected",
			req: agentproto.PendingRequest{
				ID:        "audit-ui-sel",
				Kind:      agentproto.PendingRequestUserInput,
				SessionID: s1.ID,
				Questions: []agentproto.PendingQuestion{
					{
						ID:       "deploy_mode",
						Header:   "发布策略",
						Question: "选择这次桌面端构建的签名与发布验证路径？",
						IsOther:  true,
						Options: []agentproto.PendingQuestionOption{
							{Label: "先跑 VM 无头验证再构建签名包", Description: "在 cua-pool macOS VM 完成检查后更新 /Applications/Kong.app"},
							{Label: "仅执行本地单元测试", Description: "跳过 GUI 安装，保留当前已安装版本"},
						},
					},
					{
						ID:       "followup",
						Header:   "清理策略",
						Question: "验证完成后是否清理临时日志目录？",
					},
				},
			},
			prep: func(pv *agentPaneView) {
				pv.reqDeck.reqDraftAnswers = map[string][]string{"deploy_mode": {"先跑 VM 无头验证再构建签名包"}}
				pv.reqDeck.reqOtherSelected = map[string]bool{}
			},
		},
		{
			name: "06_mcp_url_and_form",
			req: agentproto.PendingRequest{
				ID:             "audit-mcp",
				Kind:           agentproto.PendingRequestMcpElicitation,
				SessionID:      s1.ID,
				ServerName:     "github-release",
				Reason:         "请确认外部授权链接并补充本次发布说明参数",
				ElicitationURL: "https://github.com/login/device?user_code=KONG-9012&redirect_uri=kong://oauth/callback",
				ElicitationFields: []agentproto.ElicitationField{
					{Name: "prerelease", Title: "标记为 Pre-release", Type: "boolean", Default: []string{"true"}},
					{
						Name:     "channel",
						Title:    "分发渠道",
						Type:     "string",
						Required: true,
						Options: []agentproto.ElicitationOption{
							{Value: "canary", Label: "Canary"},
							{Value: "beta", Label: "Beta"},
							{Value: "stable", Label: "Stable"},
						},
						Default: []string{"beta"},
					},
					{
						Name:  "targets",
						Title: "附加产物",
						Type:  "array",
						Options: []agentproto.ElicitationOption{
							{Value: "dsym", Label: "dSYM 符号表"},
							{Value: "sha256", Label: "SHA256 校验"},
						},
						Default: []string{"sha256"},
					},
					{
						Name:     "retries",
						Title:    "重试次数",
						Type:     "integer",
						Required: true,
						MinValue: &minF,
						MaxValue: &maxF,
						Default:  []string{"3"},
					},
				},
			},
		},
	}

	themes := []struct {
		tag      string
		material int
		dark     bool
		lightID  string
		darkID   string
	}{
		{tag: "light", material: 1, dark: false, lightID: "starlight-mist", darkID: "obsidian-dusk"},
		{tag: "warm", material: 0, dark: false, lightID: "warm-clay-light", darkID: "obsidian-dusk"},
		{tag: "dark", material: 0, dark: true, lightID: "starlight-mist", darkID: "obsidian-dusk"},
	}

	for _, th := range themes {
		a.material = th.material
		a.prefs.Themes.LightID = th.lightID
		a.prefs.Themes.DarkID = th.darkID
		if th.dark {
			a.prefs.Interface.Scheme = 2
		} else {
			a.prefs.Interface.Scheme = 1
		}
		tt.SetDark(th.dark)

		for idx, rc := range reqCases {
			reqCopy := rc.req
			a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "request_opened", SessionID: s1.ID, Request: &reqCopy})
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if pv := a.agent.ensurePaneView(blkID); pv != nil && rc.prep != nil {
				rc.prep(pv)
			}
			tt.Frame()
			tt.Frame()

			st := getAgentDeckUIState(a, blkID, false)
			var groupRect ui.Rect
			if st != nil {
				groupRect = st.lastGroupBounds
			}
			cropAndSave(th.tag+"_"+rc.name, tt, 1280, groupRect, 20, 20, 20)
			if idx == 0 {
				cropAndSave(th.tag+"_07_sidebar_badge", tt, 1280, ui.Rect{X: 0, Y: 70, W: 280, H: 220}, 0, 0, 0)
			}

			a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: s1.ID, RequestID: reqCopy.ID, Outcome: "accepted"})
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
		}
	}

	// Narrow 520pt (collapsed sidebar = ~480pt pane) and 380pt ultra-narrow responsive renders.
	a.toggleSidebar()
	narrowSuites := []struct {
		prefix string
		width  int
	}{
		{prefix: "narrow520", width: 520},
		{prefix: "narrow380", width: 380},
	}
	narrowCases := []string{"01_filechange_add", "03_command_full_4btn", "04_permissions_inline_scope", "05_userinput_options_other", "06_mcp_url_and_form"}
	for _, ns := range narrowSuites {
		ttNarrow := testpreview.NewTester(t, a.view, ns.width, 760)
		ttNarrow.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
		for _, th := range themes {
			if th.tag == "warm" {
				continue
			}
			a.material = th.material
			a.prefs.Themes.LightID = th.lightID
			a.prefs.Themes.DarkID = th.darkID
			if th.dark {
				a.prefs.Interface.Scheme = 2
			} else {
				a.prefs.Interface.Scheme = 1
			}
			ttNarrow.SetDark(th.dark)
			for _, wantName := range narrowCases {
				for _, rc := range reqCases {
					if rc.name != wantName {
						continue
					}
					reqCopy := rc.req
					a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "request_opened", SessionID: s1.ID, Request: &reqCopy})
					ttNarrow.Advance(250 * time.Millisecond)
					ttNarrow.Frame()
					if pv := a.agent.ensurePaneView(blkID); pv != nil && rc.prep != nil {
						rc.prep(pv)
					}
					ttNarrow.Frame()
					ttNarrow.Frame()
					st := getAgentDeckUIState(a, blkID, false)
					var groupRect ui.Rect
					if st != nil {
						groupRect = st.lastGroupBounds
					}
					cropAndSave(ns.prefix+"_"+th.tag+"_"+rc.name, ttNarrow, ns.width, groupRect, 12, 16, 16)
					a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: s1.ID, RequestID: reqCopy.ID, Outcome: "accepted"})
					ttNarrow.Advance(250 * time.Millisecond)
					ttNarrow.Frame()
				}
			}
		}
	}
}
