package main

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

func TestInlineRyugiPreviewDisclosureAndRetry(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	blk.SessionID = "review-session"
	root := t.TempDir()
	history := &agentRenderItem{ID: "old", ArtifactCard: &agentsvc.ArtifactCardMeta{
		PluginID: "ryugi", Kind: "artboard", Slug: "old", Title: "Previous review", ProjectRoot: root,
	}}
	latest := &agentRenderItem{ID: "current", ArtifactCard: &agentsvc.ArtifactCardMeta{
		PluginID: "ryugi", Kind: "document", Slug: "current", Title: "Current review", ProjectRoot: root,
	}}
	sv := a.agent.ensureSessionView(blk.SessionID)
	sv.ryugiReviewItems = map[string]*agentRenderItem{"artboard/old": history, "document/current": latest}
	renderSession := true
	autoOpen := true
	tt := ui.NewTester(func(c *ui.Context) {
		if !renderSession {
			return
		}
		sv.latestRyugiReview = nil
		if autoOpen {
			sv.latestRyugiReview = latest
		}
		a.reconcileInlineRyugiChoice(blk.ID, sv)
		theme := c.Theme()
		p := a.themePalette(theme.Dark, uiColors(theme.Dark))
		tx := a.tx(c)
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			a.renderAgentExtensionArtifactCard(c, theme, p, agentTones{}, tx, blk.ID, history, false, "Approved")
			a.renderAgentExtensionArtifactCard(c, theme, p, agentTones{}, tx, blk.ID, latest, autoOpen, "Awaiting review")
		})
	}, 460, 760)
	clickButton := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()
	if !tt.HasText("Approved") || !tt.HasText("Awaiting review") {
		t.Fatalf("missing review status: %v", tt.Texts())
	}
	if len(a.extUI.inlineRyugi.previews) != 1 || !tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatalf("expected only the latest review to open and present a retryable failure: %v", tt.Texts())
	}
	clickButton("Retry")
	if len(a.extUI.inlineRyugi.previews) != 1 {
		t.Fatal("retry allocated another preview")
	}
	autoOpen = false
	tt.Frame()
	if tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatal("review transition did not collapse the automatic preview")
	}
	autoOpen = true
	tt.Frame()
	clickButton("Collapse Preview")
	if tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatal("dismissed automatic preview immediately reopened")
	}
	btn, ok := tt.AccessByRole(ui.RoleButton, "Open Preview")
	if !ok || btn.Offscreen {
		t.Fatal("history preview cannot be opened")
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	if len(a.extUI.inlineRyugi.previews) != 2 || !tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatalf("expected a manually opened history card: %v", tt.Texts())
	}
	renderSession = false
	blk.SessionID = "different-session"
	tt.Frame()
	renderSession = true
	blk.SessionID = "review-session"
	tt.Frame()
	if len(a.extUI.inlineRyugi.previews) != 2 || !tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatalf("returning to the session did not restore the selected preview: %v", tt.Texts())
	}
	autoOpen = false
	history.ArtifactCard.Status = "submitted"
	history.ArtifactCard.Feedback = &agentsvc.ArtifactFeedbackReceipt{EventID: "submitted-review", SubmittedAtMs: 1}
	tt.Frame()
	if tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatal("a submitted review stayed open after explicit disclosure")
	}
	btn, ok = tt.AccessByRole(ui.RoleButton, "Open Preview")
	if !ok || btn.Offscreen {
		t.Fatal("submitted review cannot be reopened")
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	if !tt.HasText(a.msg().RpBrowserConnectionUnavailable()) || len(a.extUI.inlineRyugi.previews) != 2 {
		t.Fatal("manual reopen of submitted review did not reuse its page")
	}
	autoOpen = true
	latest.ArtifactCard.Round++
	tt.Frame()
	if choice := a.extUI.inlineRyugi.choices[blk.SessionID]; choice.open != (inlineRyugiKey{}) {
		t.Fatal("a previous manual disclosure suppressed the new review round")
	}
}

func TestInlineRyugiPreviewCacheScopeAndOpaqueAlias(t *testing.T) {
	a := newApp()
	t.Cleanup(func() { a.extUI.bridge.ClosePlugin("") })
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	root := t.TempDir()
	card := agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "opaque", ProjectRoot: root}
	makePage := func(card agentsvc.ArtifactCardMeta) *inlineRyugiPreview {
		p := a.extensionArtifactPreviewFor(blk.ID, localServerID, card)
		return a.ensureInlineRyugiPreview(p, a.inlineRyugiArtifactKey(p))
	}
	blk.SessionID = "review-first"
	first := makePage(card)
	card.OpaqueID, card.Slug = "opaque", "canonical"
	if updated := makePage(card); updated != first {
		t.Fatal("canonical metadata replaced the legacy preview page")
	}
	blk.SessionID = "review-second"
	second := makePage(card)
	if second == first {
		t.Fatal("preview page leaked between sessions")
	}
	for _, page := range []*inlineRyugiPreview{first, second} {
		u, err := a.extUI.bridge.ensureOriginURL(a.serverClientFor, localServerID, kongd.PluginIssueViewTicketInput{PluginID: card.PluginID, ProjectRoot: root, RouteKind: "hub", Subpath: "document/" + card.Slug}, kongd.PluginIssueViewTicketOutput{Ticket: "ticket"})
		if err != nil {
			t.Fatal(err)
		}
		page.surface.BrowserURL = u
	}
	for i := 0; i < maxCachedInlineRyugiPreviews-1; i++ {
		makePage(agentsvc.ArtifactCardMeta{
			PluginID: "ryugi", Kind: "document", Slug: fmt.Sprintf("new-%d", i), ProjectRoot: root,
		})
	}
	if len(a.extUI.inlineRyugi.previews) != maxCachedInlineRyugiPreviews || a.extUI.inlineRyugi.previews[first.key] != nil {
		t.Fatal("preview cache did not evict the least recently used page")
	}
	bridgeKey := [3]string{localServerID, card.PluginID, root}
	if a.extUI.bridge.instances[bridgeKey] == nil {
		t.Fatal("eviction closed an origin still required by another preview")
	}
	a.closeInlineRyugiSession(blk.SessionID)
	if a.extUI.bridge.instances[bridgeKey] != nil || len(a.extUI.inlineRyugi.previews) != 0 {
		t.Fatal("session cleanup did not close its idle previews and origin")
	}
}
