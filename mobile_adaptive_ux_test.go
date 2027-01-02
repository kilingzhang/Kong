package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/ui/workspace"

	"context"

	"encoding/json"
	"fmt"

	"kong/internal/agentproto"

	"path/filepath"

	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"kong/internal/ui/kit"
)

func newMobileAdaptiveTestApp(t *testing.T, desktop bool) (*app, *agentsvc.Service, agentproto.Project, agentproto.Session, *UIBlock, *chat.SessionView) {
	t.Helper()
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	d := desktop
	a.wsCtrl().NavB.PlatformDesktopOverride = &d
	projDir := t.TempDir()
	tr := &testMockTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{
				"requiresOpenaiAuth": false,
				"account": map[string]any{
					"type":     "chatgpt",
					"email":    "dev@example.com",
					"planType": "plus",
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":                     "gpt-5.4",
						"model":                  "gpt-5.4",
						"displayName":            "GPT-5.4",
						"description":            "Coding model",
						"hidden":                 false,
						"isDefault":              true,
						"defaultReasoningEffort": "medium",
						"supportedReasoningEfforts": []any{
							map[string]any{"reasoningEffort": "low", "description": "Low"},
							map[string]any{"reasoningEffort": "medium", "description": "Medium"},
							map[string]any{"reasoningEffort": "high", "description": "High"},
						},
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start", "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               projDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload("thr-mobile", projDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{
					"id":     "turn-mobile",
					"status": "inProgress",
					"items":  []any{},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/steer":
			b, _ := json.Marshal(map[string]any{"turnId": "turn-mobile"})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	drv := codex.NewDriver(codex.Options{Service: svc})
	svc.RegisterDriver(drv)
	if err := drv.EnsureProcessReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.setTestAgentService(svc)

	proj, _, err := svc.AddProject("KongAdaptive", projDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snapshot, err := svc.CreateSession(proj.ID, "Adaptive Layout Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snapshot)
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	blk.ProjectID = proj.ID
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)

	a.wsCtrl().NavA.PhoneOnSessionList = false
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Verify mobile layout"},
		{ID: "c1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test ./...", Output: "ok  kong\nline 2"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Mobile and iPad layout updated cleanly."},
	}
	sv.Disclosures.ExpandedThoughts["t1"] = true
	sv.Disclosures.ExpandedTools["c1"] = true
	sv.LatestTurnID = "t1"
	sv.ContentSeq++
	return a, svc, proj, sess, blk, sv
}

func mobileRectsOverlap(a, b ui.Rect) bool {
	return a.W > 0 && a.H > 0 && b.W > 0 && b.H > 0 &&
		a.X < b.X+b.W && b.X < a.X+a.W &&
		a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

func TestMobileViewportProfileAndPointerFlipStability(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	var c *ui.Context
	byTouch := func() (on bool) { c.Do(func() { on = ui.Untrack(kit.UsesTouchControls) }); return on }
	tt := ui.NewTesterWith(func() { c = ui.Current(); a.view() }, 820, 1180, ui.TesterOptions{Now: time.Now(), Preferences: coarsePrefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()

	if a.viewport.WidthClass != kit.ViewportWidthMedium || !a.viewport.SlideOverInspector || a.viewport.SinglePane || a.viewport.IsShort() {
		t.Fatalf("unexpected 820x1180 ViewportProfile: %+v", a.viewport)
	}
	if a.viewport.HWBottom != 20 || a.viewport.IMEHeight != 0 || a.viewport.KeyboardOpen {
		t.Fatalf("expected hardware bottom bar inset without IME, got %+v", a.viewport)
	}
	if !byTouch() {
		t.Fatal("expected coarse pointer to enable useTouchUI")
	}

	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true})
	tt.Frame()
	if byTouch() || a.viewport.WidthClass != kit.ViewportWidthMedium {
		t.Fatalf("expected useTouchUI=false on fine pointer flip, got touch=%v vp=%+v", byTouch(), a.viewport)
	}
	tt.SetPreferences(coarsePrefs)
	tt.Frame()
	if !byTouch() {
		t.Fatalf("expected useTouchUI=true after flip back, vp=%+v", a.viewport)
	}

	tt.Resize(390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.Frame()
	tt.SetInsets(47, 0, 336, 0)
	tt.Frame()
	if a.viewport.WidthClass != kit.ViewportWidthCompact || !a.viewport.SinglePane || !a.viewport.KeyboardOpen || a.viewport.SafeBottom != 336 || a.viewport.IMEHeight != 302 || a.viewport.HWBottom != 34 {
		t.Fatalf("unexpected compact IME ViewportProfile: %+v", a.viewport)
	}

	tt.Resize(844, 390)
	tt.SetInsets(0, 47, 21, 47)
	tt.Frame()
	if !a.viewport.IsShort() || !a.viewport.SinglePane {
		t.Fatalf("expected Short SinglePane on 844x390 landscape, got %+v", a.viewport)
	}

	tt.Resize(1180, 820)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	if a.viewport.WidthClass != kit.ViewportWidthExpanded || a.viewport.SinglePane || a.viewport.SlideOverInspector || a.wsCtrl().NavA.CompactWorkspace {
		t.Fatalf("expected Expanded dual-pane profile on 1180x820, got %+v compact=%v", a.viewport, a.wsCtrl().NavA.CompactWorkspace)
	}
}

func selectAssistantTextForCitation(t *testing.T, tt *ui.Tester, needle string) {
	t.Helper()
	bounds := wordsAt(t, tt, needle)
	y := bounds.Y + bounds.H/2
	tt.Press(ui.Point{X: bounds.X + 24, Y: y}, 0)
	tt.MoveTo(ui.Point{X: bounds.X + bounds.W*0.72, Y: y})
	tt.Release(ui.Point{X: bounds.X + bounds.W*0.72, Y: y})
	tt.Frame()
}

func TestMobileIMEComposerCitationAndAdaptiveDialog(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.tx()
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 390, 844, ui.TesterOptions{Now: time.Now(), Preferences: coarsePrefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(47, 0, 34, 0)
	tt.Frame()

	if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.SetInsets(47, 0, 336, 0)
	tt.Frame()
	tt.Frame()
	selectAssistantTextForCitation(t, tt, "Mobile and iPad layout")

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	if !a.viewport.KeyboardOpen || a.viewport.SafeBottom != 336 || a.viewport.IMEHeight != 302 || a.viewport.HWBottom != 34 {
		t.Fatalf("expected open IME (SafeBottom=336 HW=34 IME=302), got %+v", a.viewport)
	}
	if chat.CitationSelectionFor(pv) == nil {
		t.Fatal("expected citation selection to be captured above open IME")
	}
	sendInfo, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSend())
	if !ok {
		t.Fatalf("expected composer Send button %q", tx.AgentSend())
	}
	const visibleBottomY = float32(844 - 336)
	if sendInfo.Bounds.Y+sendInfo.Bounds.H > visibleBottomY+1 {
		t.Fatalf("composer Send button extends under IME (bottom=%.1f > %.1f)", sendInfo.Bounds.Y+sendInfo.Bounds.H, visibleBottomY)
	}
	citeInfo, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCiteSelection())
	if !ok {
		t.Fatalf("expected cite-selection pill %q when text is selected", tx.AgentCiteSelection())
	}
	if mobileRectsOverlap(citeInfo.Bounds, sendInfo.Bounds) {
		t.Fatalf("cite-selection button %+v overlaps composer Send button %+v", citeInfo.Bounds, sendInfo.Bounds)
	}
	if citeInfo.Bounds.Y+citeInfo.Bounds.H > visibleBottomY+1 {
		t.Fatalf("cite-selection pill extends under IME: %+v", citeInfo.Bounds)
	}

	a.subsystems.devices.OpenAddRemoteHostModal()
	tt.Frame()
	tt.Frame()
	saveBtn, ok := tt.AccessByRole(ui.RoleButton, tx.RemoteSaveHost())
	if !ok {
		t.Fatalf("expected modal primary action %q above IME", tx.RemoteSaveHost())
	}
	if saveBtn.Bounds.Y+saveBtn.Bounds.H > visibleBottomY+1 || saveBtn.Bounds.H < 40 {
		t.Fatalf("adaptive dialog Save button clipped or undersized under IME: %+v", saveBtn.Bounds)
	}
}

func TestMobileShortLandscapeComposer(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.tx()
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 844, 390, ui.TesterOptions{Now: time.Now(), Preferences: coarsePrefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(0, 47, 21, 47)
	tt.Frame()
	tt.Frame()

	if !a.viewport.IsShort() || !a.viewport.SinglePane {
		t.Fatalf("expected Short SinglePane on 844x390 landscape, got %+v", a.viewport)
	}
	attachBtn, ok := tt.AccessNamed(tx.AgentAttachFiles())
	if !ok {
		t.Fatalf("expected compact composer attach button %q", tx.AgentAttachFiles())
	}
	menuBtn, ok := tt.AccessByRole(ui.RoleButton, tx.LayoutPaneActions())
	if !ok {
		t.Fatalf("expected the chat's menu %q on 844x390 landscape", tx.LayoutPaneActions())
	}
	if attachBtn.Bounds.X < 47 || menuBtn.Bounds.X+menuBtn.Bounds.W > 844-47+1 {
		t.Fatalf("landscape composer controls clipped safe area: attach=%+v menu=%+v", attachBtn.Bounds, menuBtn.Bounds)
	}
	if attachBtn.Bounds.Y+attachBtn.Bounds.H > 390-21+1 || menuBtn.Bounds.Y+menuBtn.Bounds.H > 390-21+1 {
		t.Fatalf("landscape composer clipped bottom safe area: attach=%+v menu=%+v", attachBtn.Bounds, menuBtn.Bounds)
	}
}

func TestMobileTapWrappedChatLinkOpensBrowser(t *testing.T) {
	a, _, _, _, _, sv := newMobileAdaptiveTestApp(t, false)
	const link = "http://127.0.0.1:8765/index.html"
	sv.Items[len(sv.Items)-1].Text = "I put the two screens side by side and opened the page in a Keel tab, in the background: " + link
	sv.ContentSeq++
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: coarsePrefs})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// The link starts at the end of one line and ends at the start of the next.
	for _, at := range []struct{ fromLeft, down float32 }{{0.9, 0.25}, {0.06, 0.75}} {
		node, ok := tt.AccessByRole(ui.RoleLink, link)
		if !ok || node.Bounds.H < 30 {
			t.Fatalf("expected a link wrapped onto two lines, got %+v (found %v)", node.Bounds, ok)
		}
		x, y := node.Bounds.X+node.Bounds.W*at.fromLeft, node.Bounds.Y+node.Bounds.H*at.down
		tt.Advance(time.Second)
		tt.FingerDown(ui.Point{X: x, Y: y})
		tt.FingerUp(ui.Point{X: x, Y: y})
		tt.Frame()
		if page := a.subsystems.browser.MobilePreview; page == nil || page.BrowserURL != link {
			t.Fatalf("tap at (%.0f, %.0f) on the link did not open it: %+v", x, y, page)
		}
		a.subsystems.browser.CloseMobilePreview()
		tt.Frame()
		tt.Frame()
	}
}

func TestMobileDockedComposerTrackScrollThreeInputs(t *testing.T) {
	for _, reduceMotion := range []bool{false, true} {
		name := "motion_on"
		if reduceMotion {
			name = "motion_off"
		}
		t.Run(name, func(t *testing.T) {
			a, svc, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
			if reduceMotion {
				a.motion = int(kit.MotionOff)
				a.prefs.Interface.Motion = int(kit.MotionOff)
			} else {
				a.motion = int(kit.MotionNatural)
				a.prefs.Interface.Motion = int(kit.MotionNatural)
			}
			projDir := t.TempDir()
			proj2, _, err := svc.AddProject("MobileScroll", projDir)
			if err != nil {
				t.Fatal(err)
			}
			_ = proj2
			sv, pv := seedLongScrollSession(t, a, sess.ID, projDir, 18)
			a.chatCtrl().SwitchBlockSession(blk, sess.ID)
			tx := a.tx()

			tt := ui.NewTesterWith(a.inWindow(), 390, 844, ui.TesterOptions{
				Now:         time.Now(),
				Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: reduceMotion},
				Dark:        true,
			})
			t.Cleanup(tt.Close)
			tt.SetInsets(47, 0, 34, 0)
			tt.Frame()
			tt.Frame()
			if !a.viewport.DockedComposer {
				t.Fatalf("expected DockedComposer=true in mobile touch chat, got %+v", a.viewport)
			}
			if !pv.Follows() || pv.Scroll.MaxY() <= 120 {
				t.Fatalf("expected pinned bottom with scrollable history, pinned=%v maxY=%.1f", pv.Follows(), pv.Scroll.MaxY())
			}
			inR, ok := tt.Find(tx.AgentComposerPlaceholder())
			if !ok {
				t.Fatal("missing docked composer placeholder")
			}
			vp := messagesAt(pv)
			cx := vp.X + vp.W/2
			cy := min(vp.Y+vp.H*0.5, inR.Y-60)

			tt.MoveTo(ui.Point{X: cx, Y: cy})
			tt.Wheel(ui.Point{X: cx, Y: cy}, 0, -140, false, 0)
			tt.Advance(220 * time.Millisecond)
			tt.Frame()
			if pv.Follows() {
				t.Fatalf("mouse wheel up should unpin on mobile docked composer (Y=%.1f MaxY=%.1f)", pv.Scroll.Y(), pv.Scroll.MaxY())
			}
			last := sv.Items[len(sv.Items)-1]
			last.Text += "\nStreaming delta 1."
			sv.ContentSeq++
			tt.Frame()
			if pv.Follows() {
				t.Fatal("streaming delta snapped scroll back to bottom after wheel unpin")
			}
			tt.Wheel(ui.Point{X: cx, Y: cy}, 0, 450, false, 0)
			tt.Advance(220 * time.Millisecond)
			tt.Frame()
			if !pv.Follows() {
				t.Fatalf("mouse wheel down should re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y(), pv.Scroll.MaxY())
			}

			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollBegan})
			for range 4 {
				tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: -12, Precise: true, Phase: ui.ScrollMoved})
			}
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
			tt.Advance(220 * time.Millisecond)
			tt.Frame()
			if pv.Follows() {
				t.Fatal("phased small-step swipe upward should unpin")
			}
			last.Text += "\nStreaming delta 2."
			sv.ContentSeq++
			tt.Frame()
			if pv.Follows() {
				t.Fatal("streaming delta snapped back during phased swipe unpin")
			}
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 260, Precise: true, Phase: ui.ScrollBegan})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
			tt.Advance(220 * time.Millisecond)
			tt.Frame()
			if !pv.Follows() {
				t.Fatalf("phased swipe down should re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y(), pv.Scroll.MaxY())
			}

			barX := vp.X + vp.W - 7
			thumbY := inR.Y - 40
			tt.MoveTo(ui.Point{X: barX, Y: thumbY})
			tt.Frame()
			tt.Press(ui.Point{X: barX, Y: thumbY}, 0)
			tt.Frame()
			tt.MoveTo(ui.Point{X: barX, Y: thumbY - 110})
			tt.Frame()
			tt.Release(ui.Point{X: barX, Y: thumbY - 110})
			tt.Frame()
			if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-40 {
				t.Fatalf("scrollbar drag up should unpin (Y=%.1f MaxY=%.1f pinned=%v)", pv.Scroll.Y(), pv.Scroll.MaxY(), pv.Follows())
			}
			tt.Press(ui.Point{X: barX, Y: thumbY - 110}, 0)
			tt.Frame()
			tt.MoveTo(ui.Point{X: barX, Y: vp.Y + vp.H - 10})
			tt.Frame()
			tt.Release(ui.Point{X: barX, Y: vp.Y + vp.H - 10})
			tt.Frame()
			if !pv.Follows() {
				t.Fatalf("scrollbar drag down should re-pin (Y=%.1f MaxY=%.1f)", pv.Scroll.Y(), pv.Scroll.MaxY())
			}
		})
	}
}

func TestMobileStreamingInputUX(t *testing.T) {
	for _, reduceMotion := range []bool{false, true} {
		modeName := "animated"
		if reduceMotion {
			modeName = "reduced-motion"
		}
		t.Run(modeName, func(t *testing.T) {
			a, _, _, blk, sv, streamAns := seedLongStreamingMobileApp(t, "en")
			a.prefs.Interface.FollowUpBehavior = "queue" // this test covers the Queue button
			if reduceMotion {
				a.motion = int(kit.MotionOff)
				a.prefs.Interface.Motion = int(kit.MotionOff)
			}
			tx := a.tx()
			prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: reduceMotion}
			tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: true})
			t.Cleanup(tt.Close)
			tt.SetInsets(59, 0, 34, 0)
			tt.Frame()
			tt.Frame()

			pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
			if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
				t.Fatalf("focus composer: %v", err)
			}
			pv.CompFocus.ComposerFocused = true
			tt.SetInsets(59, 0, 336, 0)
			pv.Draft = "Line 1: checking long streaming follow-up\nLine 2: second line\nLine 3: third line\nLine 4: fourth line\nLine 5: fifth line"
			pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 1000, Text: pv.Draft}
			streamAns.Text += "Additional streaming paragraph arriving while typing.\n"
			sv.ContentSeq++
			tt.Frame()
			tt.Frame()
			tallComposerH := pv.ComposerH
			if messagesAt(pv).H < 170 {
				t.Fatalf("expected >=170pt streaming viewport above IME with multiline draft, got %.1f (composerH=%.1f)", messagesAt(pv).H, pv.ComposerH)
			}

			pv.Draft = "Short line"
			pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 1000, Text: pv.Draft}
			tt.Frame()
			tt.Frame()
			if !pv.CompFocus.ComposerFocused {
				t.Fatal("deleting lines in composer while streaming unexpectedly blurred composer focus")
			}
			if pv.ComposerH >= tallComposerH {
				t.Fatalf("expected composerH to shrink after deleting lines: before=%.1f after=%.1f", tallComposerH, pv.ComposerH)
			}
			if !pv.Follows() {
				t.Fatal("expected the timeline to stay with the streaming turn after the composer shrank")
			}

			stopInfo, okStop := tt.AccessByRole(ui.RoleButton, tx.AgentStop())
			queueInfo, okQueue := tt.AccessByRole(ui.RoleButton, tx.AgentQueueButton())
			if !okStop || !okQueue {
				t.Fatalf("expected Stop and Queue buttons while streaming with draft, stop=%v queue=%v", okStop, okQueue)
			}
			if queueInfo.Bounds.X < stopInfo.Bounds.X+stopInfo.Bounds.W+6 {
				t.Fatalf("expected Queue pill safely to the right of Stop button, stop=%+v queue=%+v", stopInfo.Bounds, queueInfo.Bounds)
			}

			sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
				{ID: "q-1", Prompt: "Queued follow-up #1 checking compact collapsed bar."},
				{ID: "q-2", Prompt: "Queued follow-up #2 checking stacked card layout."},
			}
			pv.Draft = "Line 1 follow-up\nLine 2 follow-up\nLine 3 follow-up"
			pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 1000, Text: pv.Draft}
			sv.ContentSeq++
			for range 12 {
				tt.Advance(30 * time.Millisecond)
				tt.Frame()
			}
			if messagesAt(pv).H < 180 {
				t.Fatalf("expected >=180pt streaming viewport with collapsed queue + 3-line draft + IME, got %.1f", messagesAt(pv).H)
			}

			if err := tt.Click(tx.AgentQueueDeckTitle(2)); err != nil {
				t.Fatalf("expand compact queue bar: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if !pv.CompFocus.ComposerFocused {
				t.Fatal("expanding queued turns bar should preserve composer focus")
			}
			if btn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueDeckTitle(2)); !ok {
				t.Fatal("expected collapse button in expanded mobile queue header")
			} else {
				tt.FingerDown(ui.Point{X: btn.Bounds.X + btn.Bounds.W/2, Y: btn.Bounds.Y + btn.Bounds.H/2})
				tt.Frame()
				tt.FingerUp(ui.Point{X: btn.Bounds.X + btn.Bounds.W/2, Y: btn.Bounds.Y + btn.Bounds.H/2})
				tt.Frame()
				tt.Frame()
			}
			if !pv.CompFocus.ComposerFocused {
				t.Fatal("collapsing queued turns bar should preserve composer focus")
			}

			collapsedH := pv.ComposerH
			if err := tt.Click(tx.AgentComposerExpandInput()); err != nil {
				t.Fatalf("expand multiline editor: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if !pv.CompFocus.ComposerExpanded || pv.ComposerH <= collapsedH+30 {
				t.Fatalf("expected expanded multiline editor to grow composerH (%.1f -> %.1f), expanded=%v", collapsedH, pv.ComposerH, pv.CompFocus.ComposerExpanded)
			}
			if !pv.CompFocus.ComposerFocused {
				t.Fatal("expanding multiline editor should preserve composer focus")
			}
			if err := tt.Click(tx.AgentComposerCollapseInput()); err != nil {
				t.Fatalf("collapse multiline editor: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if pv.CompFocus.ComposerExpanded {
				t.Fatal("expected multiline editor collapsed after toggle")
			}

			pv.Scroll.ScrollTo(0, max(0, pv.Scroll.MaxY()-300))
			for range 12 {
				tt.Advance(30 * time.Millisecond)
				tt.Frame()
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentJumpToLatest()); !ok {
				t.Fatal("expected live-streaming Jump-to-Latest pill when scrolled up mid-stream")
			}
			if err := tt.Click(tx.AgentJumpToLatest()); err != nil {
				t.Fatalf("tap Jump-to-Latest: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if !pv.Follows() {
				t.Fatal("expected tapping Jump-to-Latest to re-pin timeline to bottom")
			}
			if pv.Draft == "" {
				t.Fatal("expected tapping Jump-to-Latest to preserve user draft")
			}

			tt.Resize(375, 667)
			tt.SetInsets(20, 0, 260, 0)
			tt.Frame()
			tt.Frame()
			if messagesAt(pv).H < 130 {
				t.Fatalf("expected >=130pt streaming viewport on iPhone SE with IME + queue + multiline draft, got %.1f", messagesAt(pv).H)
			}

			tt.Resize(852, 393)
			tt.SetInsets(0, 59, 175, 59)
			tt.Frame()
			tt.Frame()
			if messagesAt(pv).H < 40 {
				t.Fatalf("expected >=40pt streaming viewport in landscape with IME + queue + multiline draft, got %.1f", messagesAt(pv).H)
			}

			tt.SetInsets(0, 59, 21, 59)
			tt.Frame()
			tt.Frame()
			if pv.Scroll.Y() > pv.Scroll.MaxY()+1 {
				t.Fatalf("expected scroll.Y clamped to MaxY after IME dismiss, got Y=%.1f MaxY=%.1f", pv.Scroll.Y(), pv.Scroll.MaxY())
			}
		})
	}
}

func TestMobile16ProLongScrollSwipeDrag(t *testing.T) {
	drag := func(tt *ui.Tester, x0, y0, x1, y1 float32) {
		tt.FingerDown(ui.Point{X: x0, Y: y0})
		tt.Frame()
		for i := 1; i <= 8; i++ {
			u := float32(i) / 8
			tt.Advance(20 * time.Millisecond)
			tt.FingerMove(ui.Point{X: x0 + (x1-x0)*u, Y: y0 + (y1-y0)*u})
			tt.Frame()
		}
		tt.FingerUp(ui.Point{X: x1, Y: y1})
		for range 8 {
			tt.Advance(25 * time.Millisecond)
			tt.Frame()
		}
	}

	a, proj, _, blk, _ := seed16ProLongContentApp(t)
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	tx := a.tx()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	drag(tt, 140, 420, 320, 422)
	if !a.wsCtrl().NavA.PhoneOnSessionList || a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatalf("expected a swipe right from mid-screen to go back to the Session List (no drawer), onList=%v drawer=%v", a.wsCtrl().NavA.PhoneOnSessionList, a.wsCtrl().NavA.CompactSidebarOpen)
	}
	a.wsCtrl().NavA.PhoneOnSessionList = false
	tt.Frame()
	tt.Frame()

	drag(tt, 14, 420, 310, 422)
	if !a.wsCtrl().NavA.PhoneOnSessionList || a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatalf("expected left-edge swipe right to pop to standalone Session List (no drawer), onList=%v drawer=%v", a.wsCtrl().NavA.PhoneOnSessionList, a.wsCtrl().NavA.CompactSidebarOpen)
	}
	showAllPhoneSessions(a)
	tt.Frame()
	tt.Frame()
	drag(tt, 190, 620, 156, 260)
	drag(tt, 190, 620, 158, 240)
	if !a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("diagonal vertical scrolling inside standalone Session List unexpectedly left list")
	}
	if a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y() <= 100 {
		t.Fatalf("expected 28-session list to scroll on touch drag, got Y=%.1f MaxY=%.1f",
			a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y(), a.chatCtrl().State.SidebarShelves.SidebarListScroll.MaxY())
	}

	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileTabSessions())
	tt.Frame()
	if a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y() > 1 {
		t.Fatalf("expected tapping Kong brand header to scroll session list back to top, got Y=%.1f", a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y())
	}
	a.wsCtrl().NavA.PhoneOnSessionList = false
	tt.Frame()

	a.chatCtrl().State.ProviderStat.Daemon.Models = nil
	for i := 1; i <= 16; i++ {
		a.chatCtrl().State.ProviderStat.Daemon.Models = append(a.chatCtrl().State.ProviderStat.Daemon.Models, agentproto.ModelOption{
			ID:               fmt.Sprintf("gpt-5.%d-codex", i),
			Model:            fmt.Sprintf("gpt-5.%d-codex", i),
			DisplayName:      fmt.Sprintf("GPT-5.%d Codex", i),
			SupportedEfforts: []string{"low", "medium", "high"},
		})
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.Models.Open = true
	tt.Frame()
	tt.Frame()
	drag(tt, 196, 720, 196, 490)
	drag(tt, 196, 720, 196, 490)
	drag(tt, 196, 540, 196, 760)
	if !pv.PickerUI.Models.Open {
		t.Fatal("scrolling back up mid-list in Model Picker sheet unexpectedly dismissed it")
	}
	pv.PickerUI.Models.Open = false
	tt.Frame()

	fpath := filepath.Join(proj.RootPath, "module_01_scroll_controller.go")
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	for _, from := range []float32{120, 16} {
		a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindFile, fpath)
		tt.Frame()
		tt.Frame()
		if rpID := win.FocusedBlockID; rpID == "" || rpID == blk.ID {
			t.Fatalf("expected Right Panel focused, got %q", rpID)
		}
		drag(tt, from, 420, 310, 422)
		if win.FocusedBlockID != blk.ID {
			t.Fatalf("expected a swipe right from %.0f on the Right Panel to go back to primary %q, got %q", from, blk.ID, win.FocusedBlockID)
		}
	}

	a.openSettings()
	tt.Frame()
	if err := tt.Click(tx.CatGeneral()); err != nil {
		t.Fatalf("open General settings: %v", err)
	}
	a.settings.NavigateSubpage("shortcuts")
	tt.Frame()
	drag(tt, 196, 680, 196, 240)
	drag(tt, 196, 680, 196, 240)
	if a.settings.PageScroll().Y() <= 100 {
		t.Fatalf("expected Shortcuts settings to scroll down, got Y=%.1f MaxY=%.1f", a.settings.PageScroll().Y(), a.settings.PageScroll().MaxY())
	}
	if err := tt.Click(tx.CatShortcuts()); err != nil {
		t.Fatalf("tap Shortcuts title to scroll to top: %v", err)
	}
	tt.Frame()
	if a.settings.PageScroll().Y() > 1 {
		t.Fatalf("expected tapping Settings detail title to scroll back to top, got Y=%.1f", a.settings.PageScroll().Y())
	}
	a.settings.Window.InWindowOpen = false
}
