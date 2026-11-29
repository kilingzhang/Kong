//go:build !ios && !android

package main

import (
	"kong/internal/ui/kit"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/chat/gitpanel"
)

func TestMobileInlineDiffReviewAnnotationsAndComposerInjection(t *testing.T) {
	a, _, proj, _, chatBlk, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()

	// Create a Git Changes block inside the active window and seed a sample diff.
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	diffBlk := &UIBlock{
		ID:               "blk-git-review",
		Kind:             blockKindGitChanges,
		ProjectID:        proj.ID,
		ServerID:         localServerID,
		OwnerChatBlockID: chatBlk.ID,
	}
	wl.Blocks[diffBlk.ID] = diffBlk
	win.Layers[0].Layout = &SplitNode{
		ID:        "n-split",
		Direction: "horizontal",
		Percent:   50,
		First:     &SplitNode{ID: "n-chat", BlockID: chatBlk.ID},
		Second:    &SplitNode{ID: "n-git", BlockID: diffBlk.ID},
	}
	win.FocusedBlockID = diffBlk.ID

	gp := a.gitPanel().EnsurePane(diffBlk.ID)
	gp.ServerID = localServerID
	gp.RootPath = proj.RootPath
	gp.HasLoaded = true
	gp.SelectedPath = "mobile_app.go"
	gp.Summary = kongrpc.FSGitSummaryOutput{
		IsRepo:         true,
		Root:           proj.RootPath,
		ChangedFiles:   1,
		TotalAdditions: 2,
		TotalDeletions: 1,
		Files: []kongrpc.FSGitFileChange{
			{Path: "mobile_app.go", Status: "M", Additions: 2, Deletions: 1},
		},
	}
	sampleDiff := strings.Join([]string{
		"diff --git a/mobile_app.go b/mobile_app.go",
		"--- a/mobile_app.go",
		"+++ b/mobile_app.go",
		"@@ -10,3 +10,4 @@ func run() {",
		" \tinitUI()",
		"-\toldCall()",
		"+\tnewCall()",
		"+\tverifyState()",
	}, "\n")
	gp.FileDiffs["mobile_app.go"] = &gitpanel.FileDiffCache{
		Data: kit.ParsePatchPreview(sampleDiff),
	}

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// 1. Tap line 11 gutter button to open inline comment sheet.
	gutterBtn, ok := tt.AccessByRole(ui.RoleButton, tx.GitReviewAnnotateLine("11"))
	if !ok {
		t.Fatalf("expected diff line gutter button %q", tx.GitReviewAnnotateLine("11"))
	}
	tt.ClickAt(gutterBtn.Bounds.X+gutterBtn.Bounds.W/2, gutterBtn.Bounds.Y+gutterBtn.Bounds.H/2)
	tt.Frame()
	tt.Frame()

	if !a.gitPanel().Review.EditorOpen {
		t.Fatal("expected inline diff review comment editor sheet to open on gutter tap")
	}

	// Extend range to line 12 (+1 line) and write a review comment.
	plusBtn, ok := tt.AccessByRole(ui.RoleButton, "+")
	if !ok {
		t.Fatal("expected range end + stepper button in comment sheet")
	}
	tt.ClickAt(plusBtn.Bounds.X+plusBtn.Bounds.W/2, plusBtn.Bounds.Y+plusBtn.Bounds.H/2)
	a.gitPanel().Review.EditorDraft = "Guard nil error before calling verifyState"
	tt.Frame()

	saveBtn, ok := tt.AccessByRole(ui.RoleButton, tx.GitReviewSaveComment())
	if !ok {
		t.Fatal("expected Save button in diff review comment sheet")
	}
	tt.ClickAt(saveBtn.Bounds.X+saveBtn.Bounds.W/2, saveBtn.Bounds.Y+saveBtn.Bounds.H/2)
	tt.Frame()
	tt.Frame()

	// 2. Inline comment card, multi-line range highlight check, header comment badge, and bottom review bar appear.
	scopeKey := gitpanel.ReviewScopeKey(localServerID, proj.RootPath)
	if !a.gitPanel().IsDiffRowInReviewRange(scopeKey, "mobile_app.go", kit.DiffRow{Kind: "add", NewLine: 11}) ||
		!a.gitPanel().IsDiffRowInReviewRange(scopeKey, "mobile_app.go", kit.DiffRow{Kind: "add", NewLine: 12}) {
		t.Fatal("expected both lines 11 and 12 highlighted inside multi-line review range")
	}
	if a.gitPanel().IsDiffRowInReviewRange(scopeKey, "mobile_app.go", kit.DiffRow{Kind: "context", OldLine: 10, NewLine: 10}) {
		t.Fatal("expected line 10 outside review range")
	}
	if _, ok := tt.Find("Guard nil error before calling verifyState"); !ok {
		t.Fatal("expected saved inline review comment card visible in diff")
	}
	if _, ok := tt.Find(tx.GitReviewCommentCount(1)); !ok {
		t.Fatalf("expected comment count badge %q visible in diff header/bar", tx.GitReviewCommentCount(1))
	}
	sendBtn, ok := tt.AccessByRole(ui.RoleButton, tx.GitReviewSendToAgent())
	if !ok {
		t.Fatal("expected Send to agent button in bottom review bar")
	}

	// 3. Tapping Send to agent injects structured Markdown review into chat composer and clears pending comments.
	tt.ClickAt(sendBtn.Bounds.X+sendBtn.Bounds.W/2, sendBtn.Bounds.Y+sendBtn.Bounds.H/2)
	tt.Frame()

	pv := a.chatCtrl().State.EnsurePaneView(chatBlk.ID)
	if !strings.Contains(pv.Draft, "mobile_app.go:11-12") || !strings.Contains(pv.Draft, "Guard nil error before calling verifyState") {
		t.Fatalf("expected structured review comment injected into chat composer draft, got:\n%s", pv.Draft)
	}
	if len(a.gitPanel().ReviewCommentsForScope(gitpanel.ReviewScopeKey(localServerID, proj.RootPath))) != 0 {
		t.Fatal("expected pending diff review comments cleared after sending to composer")
	}
}
