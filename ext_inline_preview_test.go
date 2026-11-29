package main

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
)

func TestInlineArtideckPreviewDisclosureAndRetry(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	blk.SessionID = "review-session"
	root := t.TempDir()
	history := &agentRenderItem{ID: "old", ArtifactCard: &agentproto.ArtifactCardMeta{
		PluginID: "artideck", Kind: "artboard", Slug: "old", Title: "Previous review", ProjectRoot: root,
	}}
	latest := &agentRenderItem{ID: "current", ArtifactCard: &agentproto.ArtifactCardMeta{
		PluginID: "artideck", Kind: "document", Slug: "current", Title: "Current review", ProjectRoot: root,
	}}
	sv := a.agent.ensureSessionView(blk.SessionID)
	sv.ArtideckReviewItems = map[string]*agentRenderItem{"artboard/old": history, "document/current": latest}
	renderSession := true
	autoOpen := true
	tt := ui.NewTester(func(c *ui.Context) {
		if !renderSession {
			return
		}
		sv.LatestArtideckReview = nil
		if autoOpen {
			sv.LatestArtideckReview = latest
		}
		a.subsystems.extUI.ReconcileInlineArtideckChoice(blk.ID)
		theme := c.Theme()
		p := a.themePalette(theme.Dark, kit.Colors(theme.Dark))
		tx := a.tx(c)
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			a.subsystems.extUI.RenderArtifactCard(c, extensionsui.ArtifactCardRenderOpts{
				Theme: theme, Palette: p, CardBorder: p.Border, Secondary: p.Muted,
				Tx: tx, BlockID: blk.ID, ItemKey: agentchat.ItemKey(history), Card: history.ArtifactCard, StatusLabel: "Approved",
			})
			a.subsystems.extUI.RenderArtifactCard(c, extensionsui.ArtifactCardRenderOpts{
				Theme: theme, Palette: p, CardBorder: p.Border, Secondary: p.Muted,
				Tx: tx, BlockID: blk.ID, ItemKey: agentchat.ItemKey(latest), Card: latest.ArtifactCard, AutoOpen: autoOpen, StatusLabel: "Awaiting review",
			})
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
	if len(a.subsystems.extUI.InlineArtideck.Previews) != 1 || !tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatalf("expected only the latest review to open and present a retryable failure: %v", tt.Texts())
	}
	clickButton("Retry")
	if len(a.subsystems.extUI.InlineArtideck.Previews) != 1 {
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
	if len(a.subsystems.extUI.InlineArtideck.Previews) != 2 || !tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatalf("expected a manually opened history card: %v", tt.Texts())
	}
	renderSession = false
	blk.SessionID = "different-session"
	tt.Frame()
	renderSession = true
	blk.SessionID = "review-session"
	tt.Frame()
	if len(a.subsystems.extUI.InlineArtideck.Previews) != 2 || !tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatalf("returning to the session did not restore the selected preview: %v", tt.Texts())
	}
	autoOpen = false
	history.ArtifactCard.Status = "submitted"
	history.ArtifactCard.Feedback = &agentproto.ArtifactFeedbackReceipt{EventID: "submitted-review", SubmittedAtMs: 1}
	tt.Frame()
	if tt.HasText(a.msg().RpBrowserConnectionUnavailable()) {
		t.Fatal("a submitted review stayed open after explicit disclosure")
	}
	btn, ok = tt.AccessByRole(ui.RoleButton, "Open Preview")
	if !ok || btn.Offscreen {
		t.Fatal("submitted review cannot be reopened")
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	if !tt.HasText(a.msg().RpBrowserConnectionUnavailable()) || len(a.subsystems.extUI.InlineArtideck.Previews) != 2 {
		t.Fatal("manual reopen of submitted review did not reuse its page")
	}
	autoOpen = true
	latest.ArtifactCard.Round++
	tt.Frame()
	if choice := a.subsystems.extUI.InlineArtideck.Choices[blk.SessionID]; choice.Open != (extensionsui.InlineArtideckKey{}) {
		t.Fatal("a previous manual disclosure suppressed the new review round")
	}
}

func TestInlineArtideckPreviewCacheScopeAndOpaqueAlias(t *testing.T) {
	a := newApp()
	t.Cleanup(func() { a.nodeBridge.CloseExtPlugin("") })
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	root := t.TempDir()
	card := agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "document", Slug: "opaque", ProjectRoot: root}
	makePage := func(card agentproto.ArtifactCardMeta) *extensionsui.InlineArtideckPreview {
		p := a.subsystems.extUI.ArtifactPreviewFor(blk.ID, localServerID, card)
		return a.subsystems.extUI.EnsureInlineArtideckPreview(p, a.subsystems.extUI.InlineArtideckArtifactKey(p))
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
	for _, page := range []*extensionsui.InlineArtideckPreview{first, second} {
		u, err := a.nodeBridge.EnsureExtOriginURL(a.gwMgr().ServerClientFor, localServerID, kongrpc.PluginIssueViewTicketInput{PluginID: card.PluginID, ProjectRoot: root, RouteKind: "hub", Subpath: "document/" + card.Slug}, kongrpc.PluginIssueViewTicketOutput{Ticket: "ticket"})
		if err != nil {
			t.Fatal(err)
		}
		page.Surface.BrowserURL = u
	}
	for i := 0; i < extensionsui.MaxCachedInlineArtideckPreviews-1; i++ {
		makePage(agentproto.ArtifactCardMeta{
			PluginID: "artideck", Kind: "document", Slug: fmt.Sprintf("new-%d", i), ProjectRoot: root,
		})
	}
	if len(a.subsystems.extUI.InlineArtideck.Previews) != extensionsui.MaxCachedInlineArtideckPreviews || a.subsystems.extUI.InlineArtideck.Previews[first.Key] != nil {
		t.Fatal("preview cache did not evict the least recently used page")
	}
	bridgeKey := [3]string{localServerID, card.PluginID, root}
	if !a.nodeBridge.HasExtInstance(bridgeKey) {
		t.Fatal("eviction closed an origin still required by another preview")
	}
	a.subsystems.extUI.CloseInlineArtideckSession(blk.SessionID)
	if a.nodeBridge.HasExtInstance(bridgeKey) || len(a.subsystems.extUI.InlineArtideck.Previews) != 0 {
		t.Fatal("session cleanup did not close its idle previews and origin")
	}
}

func TestInlineArtideckPreviewAdaptiveHeightAndResize(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	blk.SessionID = "adaptive-height-session"

	pv := a.agent.ensurePaneView(blk.ID)
	card := agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "document", Slug: "spec", Title: "Spec", ProjectRoot: t.TempDir()}
	preview := a.subsystems.extUI.ArtifactPreviewFor(blk.ID, localServerID, card)
	page := a.subsystems.extUI.EnsureInlineArtideckPreview(preview, a.subsystems.extUI.InlineArtideckArtifactKey(preview))

	var gotTall, gotLaptop, gotSplit, gotMobile, gotCustom, gotErr float32
	tt := ui.NewTester(func(c *ui.Context) {
		pv.composerH = 140
		pv.mdLayout.chatViewportBounds = ui.Rect{W: 900, H: 1160}
		gotTall, _, _ = a.subsystems.extUI.InlineArtideckPreviewHeight(c, blk.ID, page, 44, false)

		pv.mdLayout.chatViewportBounds = ui.Rect{W: 900, H: 736}
		gotLaptop, _, _ = a.subsystems.extUI.InlineArtideckPreviewHeight(c, blk.ID, page, 44, false)

		pv.composerH = 0
		pv.mdLayout.chatViewportBounds = ui.Rect{W: 900, H: 360}
		gotSplit, _, _ = a.subsystems.extUI.InlineArtideckPreviewHeight(c, blk.ID, page, 44, false)

		pv.mdLayout.chatViewportBounds = ui.Rect{W: 390, H: 600}
		gotMobile, _, _ = a.subsystems.extUI.InlineArtideckPreviewHeight(c, blk.ID, page, 48, true)

		pv.mdLayout.chatViewportBounds = ui.Rect{W: 900, H: 1000}
		page.CustomHeight = 840
		gotCustom, _, _ = a.subsystems.extUI.InlineArtideckPreviewHeight(c, blk.ID, page, 44, false)

		page.Surface.BrowserErr = "boom"
		gotErr, _, _ = a.subsystems.extUI.InlineArtideckPreviewHeight(c, blk.ID, page, 44, false)
		page.Surface.BrowserErr = ""
		page.CustomHeight = 0
	}, 1000, 1200)
	tt.Frame()

	if gotTall <= 700 || gotTall > 760 {
		t.Fatalf("tall desktop viewport height = %.1f, want (700, 760]", gotTall)
	}
	if gotLaptop < 400 || gotLaptop > 470 {
		t.Fatalf("laptop viewport height (with floating composer) = %.1f, want [400, 470]", gotLaptop)
	}
	if gotSplit < 240 || gotSplit > 290 {
		t.Fatalf("split desktop viewport height = %.1f, want [240, 290]", gotSplit)
	}
	if gotMobile <= 400 || gotMobile > 460 {
		t.Fatalf("mobile viewport height = %.1f, want (400, 460]", gotMobile)
	}
	if gotCustom != 840 {
		t.Fatalf("custom dragged height = %.1f, want 840", gotCustom)
	}
	if gotErr != 102 {
		t.Fatalf("error state height = %.1f, want 102", gotErr)
	}
}

func TestInlineArtideckCardUsesResolvedTitleOverOpaqueID(t *testing.T) {
	a := newApp()
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	root := t.TempDir()
	card := agentproto.ArtifactCardMeta{
		PluginID:    "artideck",
		Kind:        "document",
		Slug:        "E4eV65etY9OClkCE0JjMC",
		Title:       "document / E4eV65etY9OClkCE0JjMC",
		ProjectRoot: root,
	}
	preview := a.subsystems.extUI.ArtifactPreviewFor(blk.ID, localServerID, card)
	if got := a.subsystems.extUI.ResolvedInlineArtideckTitle(preview); got != "document / E4eV65etY9OClkCE0JjMC" {
		t.Fatalf("initial title = %q", got)
	}
	a.subsystems.extUI.RememberInlineArtideckTitle(preview, "Kong 通用会话翻译插件设计规范")
	if got := a.subsystems.extUI.ResolvedInlineArtideckTitle(preview); got != "Kong 通用会话翻译插件设计规范" {
		t.Fatalf("resolved title = %q, want %q", got, "Kong 通用会话翻译插件设计规范")
	}
}

func TestInlineArtideckRevealFromPinnedBottomStaysAtCard(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, proj, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	sv := a.agent.ensureSessionView(sessID)
	artItem := &agentRenderItem{
		ID:        "art-doc-1",
		UIKey:     "art-doc-1",
		TurnID:    "t-0",
		Kind:      agentproto.TurnItemKindExtensionArtifact,
		Completed: true,
		Status:    "completed",
		ArtifactCard: &agentproto.ArtifactCardMeta{
			ID:          "art-artideck-document-SdS69ImT5fQoRBwZzVboX",
			PluginID:    "artideck",
			Kind:        "document",
			Slug:        "SdS69ImT5fQoRBwZzVboX",
			Title:       "document / SdS69ImT5fQoRBwZzVboX",
			ProjectRoot: proj.RootPath,
			Status:      "submitted",
			Feedback:    &agentproto.ArtifactFeedbackReceipt{EventID: "ev-1", SubmittedAtMs: 1000, Summary: "submitted"},
		},
	}
	items := []*agentRenderItem{
		{ID: "u-0", UIKey: "u-0", TurnID: "t-0", Kind: "user", Text: "Draft the design doc.", Completed: true},
		{ID: "a-0", UIKey: "a-0", TurnID: "t-0", Kind: "assistant", Text: "Created review document.", Completed: true},
		artItem,
	}
	for i := 1; i <= 5; i++ {
		items = append(items,
			&agentRenderItem{
				ID: fmt.Sprintf("u-%d", i), UIKey: fmt.Sprintf("u-%d", i), TurnID: fmt.Sprintf("t-%d", i),
				Kind: "user", Text: fmt.Sprintf("Follow-up question %d with enough text to scroll past the inline Artideck card.", i), Completed: true,
			},
			&agentRenderItem{
				ID: fmt.Sprintf("a-%d", i), UIKey: fmt.Sprintf("a-%d", i), TurnID: fmt.Sprintf("t-%d", i),
				Kind: "assistant", Text: fmt.Sprintf("Detailed response %d with multiple sentences explaining architecture, trade-offs, and http://localhost:27320/document/SdS69ImT5fQoRBwZzVboX for review.", i), Completed: true,
			},
		)
	}
	// Active thinking turn at the bottom, matching the live streaming state.
	items = append(items,
		&agentRenderItem{ID: "u-live", UIKey: "u-live", TurnID: "t-live", Kind: "user", Text: "Apply feedback.", Completed: true},
		&agentRenderItem{ID: "th-live", UIKey: "th-live", TurnID: "t-live", Kind: "thought", Text: "Working on updates...", Status: "running"},
	)
	for _, it := range items {
		sv.IndexRenderItem(it)
	}
	sv.Items = items
	sv.Status = "running"
	sv.ActiveTurnID = "t-live"
	sv.ContentSeq++

	pv := a.agent.ensurePaneView(blkID)
	pv.creating.pinnedBottom = true
	pv.scroll.Y = 1e9
	tt.Frame()
	tt.Frame()

	if !pv.creating.pinnedBottom || pv.scroll.MaxY < 200 || pv.scroll.MaxY-pv.scroll.Y > 2 {
		t.Fatalf("expected timeline pinned at bottom before link click: pinned=%v Y=%.1f MaxY=%.1f", pv.creating.pinnedBottom, pv.scroll.Y, pv.scroll.MaxY)
	}

	if !a.subsystems.extUI.OpenArtifactLink(blkID, "", "http://localhost:27320/document/SdS69ImT5fQoRBwZzVboX") {
		t.Fatal("expected Artideck artifact link to be handled")
	}

	// Frame 1 executes ScrollIntoView; Frame 2 & 3 simulate subsequent frames and
	// live streaming updates that previously snapped the viewport back to bottom.
	tt.Frame()
	frame1Y := pv.scroll.Y
	tt.Frame()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	if pv.creating.pinnedBottom {
		t.Fatalf("expected pinnedBottom=false after revealing inline Artideck card (frame1Y=%.1f finalY=%.1f MaxY=%.1f)", frame1Y, pv.scroll.Y, pv.scroll.MaxY)
	}
	if pv.scroll.MaxY-pv.scroll.Y < 100 {
		t.Fatalf("expected viewport to stay scrolled up at inline Artideck card instead of snapping back to bottom: frame1Y=%.1f finalY=%.1f MaxY=%.1f", frame1Y, pv.scroll.Y, pv.scroll.MaxY)
	}
}

func TestInlineArtideckRevealFromOffscreenCollapsedTurn(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, proj, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	sv := a.agent.ensureSessionView(sessID)
	var items []*agentRenderItem
	// Add 14 turns (> collapseMinTurns=8) with the Artideck card in turn 2 so turn 2
	// is eligible for offscreen virtualization while scrolled to the bottom.
	for i := 0; i < 14; i++ {
		tid := fmt.Sprintf("t-%d", i)
		items = append(items,
			&agentRenderItem{
				ID: fmt.Sprintf("u-%d", i), UIKey: fmt.Sprintf("u-%d", i), TurnID: tid,
				Kind: "user", Text: fmt.Sprintf("Turn %d user prompt with context to ensure vertical overflow.", i), Completed: true,
			},
			&agentRenderItem{
				ID: fmt.Sprintf("a-%d", i), UIKey: fmt.Sprintf("a-%d", i), TurnID: tid,
				Kind: "assistant", Text: fmt.Sprintf("Turn %d assistant reply with several lines of explanation so each turn has substantial height in the chat timeline.", i), Completed: true,
			},
		)
		if i == 2 {
			items = append(items, &agentRenderItem{
				ID:        "art-doc-offscreen",
				UIKey:     "art-doc-offscreen",
				TurnID:    tid,
				Kind:      agentproto.TurnItemKindExtensionArtifact,
				Completed: true,
				Status:    "completed",
				ArtifactCard: &agentproto.ArtifactCardMeta{
					ID:          "art-artideck-document-OffscreenDoc123",
					PluginID:    "artideck",
					Kind:        "document",
					Slug:        "OffscreenDoc123",
					Title:       "Offscreen Artideck Spec",
					ProjectRoot: proj.RootPath,
					Status:      "submitted",
					Feedback:    &agentproto.ArtifactFeedbackReceipt{EventID: "ev-off", SubmittedAtMs: 1000, Summary: "submitted"},
				},
			})
		}
	}
	for _, it := range items {
		sv.IndexRenderItem(it)
	}
	sv.Items = items
	sv.ContentSeq++

	pv := a.agent.ensurePaneView(blkID)
	pv.creating.pinnedBottom = true
	pv.scroll.Y = 1e9
	// Render enough frames to populate turnHeights and collapse offscreen turns.
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if !pv.creating.pinnedBottom || pv.scroll.MaxY < 500 || pv.scroll.MaxY-pv.scroll.Y > 2 {
		t.Fatalf("expected overflowing timeline pinned at bottom: pinned=%v Y=%.1f MaxY=%.1f", pv.creating.pinnedBottom, pv.scroll.Y, pv.scroll.MaxY)
	}

	if !a.subsystems.extUI.OpenArtifactLink(blkID, "", "http://localhost:27320/document/OffscreenDoc123") {
		t.Fatal("expected offscreen Artideck artifact link to be handled")
	}

	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if pv.creating.pinnedBottom {
		t.Fatalf("expected pinnedBottom=false after revealing offscreen inline Artideck card: Y=%.1f MaxY=%.1f", pv.scroll.Y, pv.scroll.MaxY)
	}
	if pv.scroll.MaxY-pv.scroll.Y < 300 {
		t.Fatalf("expected viewport to scroll up to offscreen Artideck card and stay there: Y=%.1f MaxY=%.1f", pv.scroll.Y, pv.scroll.MaxY)
	}
}

func TestRightPanelArtideckReloadInUnifiedHeader(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, proj, sess, blkID := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	card := agentproto.ArtifactCardMeta{
		ID:          "art-artideck-document-m0vmlAU333SpnIo2784GS",
		PluginID:    "artideck",
		Kind:        "document",
		Slug:        "m0vmlAU333SpnIo2784GS",
		Title:       "document / m0vmlAU333SpnIo2784GS",
		ProjectRoot: proj.RootPath,
		SessionID:   sess.ID,
		Status:      "review_requested",
	}
	preview := a.subsystems.extUI.ArtifactPreviewFor(blkID, localServerID, card)
	a.subsystems.extUI.RememberInlineArtideckTitle(preview, "Kong 会话 CPU 与内存保护 · 最终审核报告")
	page := a.subsystems.extUI.EnsureInlineArtideckPreview(preview, a.subsystems.extUI.InlineArtideckArtifactKey(preview))
	a.subsystems.extUI.PresentInlineArtideckPreview(blkID, page)
	tt.Frame()
	tt.Frame()

	tx := a.msg()
	reloadNode, ok := tt.Find(tx.RpBrowserReload())
	if !ok {
		t.Fatalf("expected Artideck reload button %q in unified right-panel header", tx.RpBrowserReload())
	}
	maxNode, ok := tt.Find(tx.RpMaximizeTooltip())
	if !ok {
		t.Fatalf("expected right-panel maximize button %q", tx.RpMaximizeTooltip())
	}
	if diff := reloadNode.Y - maxNode.Y; diff < -2 || diff > 2 {
		t.Fatalf("expected reload button aligned in unified top toolbar: reload.Y=%.1f max.Y=%.1f", reloadNode.Y, maxNode.Y)
	}
	if reloadNode.X >= maxNode.X {
		t.Fatalf("expected reload button immediately left of maximize button: reload.X=%.1f max.X=%.1f", reloadNode.X, maxNode.X)
	}
	if !tt.HasText("Kong 会话 CPU 与内存保护 · 最终审核报告") {
		t.Fatalf("expected right-panel tab to display resolved document title, texts=%v", tt.Texts())
	}
}

func TestRightPanelBrowserLoadErrorMatchingAndRenderProcessGone(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	wl := a.ensureLayout()
	blkID := wl.activeWindow().FocusedBlockID
	wl.Blocks[blkID].SessionID = "sess-crash"

	preview := a.subsystems.extUI.ArtifactPreviewFor(blkID, localServerID, agentproto.ArtifactCardMeta{
		PluginID: "artideck", Kind: "document", Slug: "daily-review", Title: "Daily Review",
		ProjectRoot: t.TempDir(), SessionID: "sess-crash",
	})
	page := a.subsystems.extUI.EnsureInlineArtideckPreview(preview, a.subsystems.extUI.InlineArtideckArtifactKey(preview))
	s := page.Surface
	s.BrowserURL = "http://127.0.0.1:54321/document/BF58s1qwquRwjjxxAElf1"

	// Cancelled and frame-load-interrupted errors are ignored; empty URL, trailing slash,
	// and same-origin errors all match so failures are never swallowed into a white box.
	if rightPanelBrowserMatchesLoadError(s, &mygo.LoadError{URL: s.BrowserURL, Code: -999, Description: "cancelled"}) {
		t.Fatal("expected -999 cancelled error to be ignored")
	}
	if rightPanelBrowserMatchesLoadError(s, &mygo.LoadError{URL: s.BrowserURL, Code: 102, Description: "interrupted"}) {
		t.Fatal("expected 102 frame load interrupted to be ignored")
	}
	for _, tc := range []string{
		"",
		s.BrowserURL,
		s.BrowserURL + "/",
		"http://127.0.0.1:54321/embed/document/daily-review",
	} {
		if !rightPanelBrowserMatchesLoadError(s, &mygo.LoadError{URL: tc, Code: -1004, Description: "Could not connect"}) {
			t.Fatalf("expected load error for URL %q to match", tc)
		}
	}
	if rightPanelBrowserMatchesLoadError(s, &mygo.LoadError{URL: "http://127.0.0.1:59999/other", Code: -1004}) {
		t.Fatal("expected unrelated origin load error not to match")
	}

	// Render process termination while hidden clears BrowserURL and increments recovery counter
	// so the card reloads cleanly when next viewed instead of showing a permanent white WebView.
	a.winLifecycle.windowMinimized = true
	a.handleRightPanelBrowserRenderProcessGone(s, nil, "terminated")
	if s.BrowserCrashRecoveries != 1 {
		t.Fatalf("expected BrowserCrashRecoveries=1, got %d", s.BrowserCrashRecoveries)
	}
	if s.BrowserURL != "" {
		t.Fatalf("expected BrowserURL cleared while hidden so next render reloads, got %q", s.BrowserURL)
	}
	if s.BrowserErr != "" {
		t.Fatalf("expected first hidden crash recovery not to set error, got %q", s.BrowserErr)
	}

	// A second crash before load succeeds surfaces BrowserErr instead of looping forever.
	a.handleRightPanelBrowserRenderProcessGone(s, nil, "terminated")
	if s.BrowserErr == "" {
		t.Fatal("expected repeated render process crash to surface BrowserErr with retry UI")
	}
}
