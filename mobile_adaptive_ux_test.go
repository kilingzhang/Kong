//go:build !ios && !android

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"kong/internal/ui/kit"
)

func newMobileAdaptiveTestApp(t *testing.T, desktop bool) (*app, *agentsvc.Service, agentproto.Project, agentproto.Session, *UIBlock, *agentSessionView) {
	t.Helper()
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	d := desktop
	a.compactNavB.platformDesktopOverride = &d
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
	a.applyAgentIndex(snapshot)
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	blk.ProjectID = proj.ID
	a.switchBlockSession(blk, sess.ID)
	// Thread-focused mobile tests start inside the seeded session; fresh app
	// startup defaults to phoneOnSessionList=true (verified separately).
	a.compactNavA.phoneOnSessionList = false
	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydration.hydrated = true
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Verify mobile layout"},
		{ID: "c1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test ./...", Output: "ok  kong\nline 2"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Mobile and iPad layout updated cleanly."},
	}
	sv.disclosures.expandedThoughts["t1"] = true
	sv.disclosures.expandedTools["c1"] = true
	sv.latestTurnID = "t1"
	sv.contentSeq++
	return a, svc, proj, sess, blk, sv
}

func saveMobileRenderPNG(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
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

func mobileRectsOverlap(a, b ui.Rect) bool {
	return a.W > 0 && a.H > 0 && b.W > 0 && b.H > 0 &&
		a.X < b.X+b.W && b.X < a.X+a.W &&
		a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

func TestMobileViewportProfileAndPointerFlipStability(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	var lastTouch bool
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.view(c)
		lastTouch = a.useTouchUI(c)
	}, 820, 1180, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()

	if a.viewport.WidthClass != kit.ViewportWidthMedium || !a.viewport.SlideOverInspector || a.viewport.SinglePane || a.viewport.IsShort() {
		t.Fatalf("unexpected 820x1180 ViewportProfile: %+v", a.viewport)
	}
	if a.viewport.HWBottom != 20 || a.viewport.IMEHeight != 0 || a.viewport.KeyboardOpen {
		t.Fatalf("expected hardware bottom bar inset without IME, got %+v", a.viewport)
	}
	if !lastTouch {
		t.Fatal("expected coarse pointer to enable useTouchUI")
	}

	pv := a.agent.ensurePaneView(blk.ID)
	pv.mdLayout.turnHeights["t1"] = 184

	// Flip pointer to mouse (Magic Keyboard) and back to coarse touch on 820x1180.
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true})
	tt.Frame()
	if lastTouch || a.viewport.WidthClass != kit.ViewportWidthMedium {
		t.Fatalf("expected useTouchUI=false on fine pointer flip, got touch=%v vp=%+v", lastTouch, a.viewport)
	}
	if pv.mdLayout.turnHeights["t1"] != 184 {
		t.Fatalf("pointer flip wiped turnHeights cache: got %.1f want 184", pv.mdLayout.turnHeights["t1"])
	}
	tt.SetPreferences(coarsePrefs)
	tt.Frame()
	if !lastTouch || pv.mdLayout.turnHeights["t1"] != 184 {
		t.Fatalf("expected useTouchUI=true and intact turnHeights after flip back, touch=%v vp=%+v h=%.1f", lastTouch, a.viewport, pv.mdLayout.turnHeights["t1"])
	}

	// Compact portrait with IME open (>=120pt bottom inset).
	tt.SetSize(390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.Frame()
	tt.SetInsets(47, 0, 336, 0)
	tt.Frame()
	if a.viewport.WidthClass != kit.ViewportWidthCompact || !a.viewport.SinglePane || !a.viewport.KeyboardOpen || a.viewport.SafeBottom != 336 || a.viewport.IMEHeight != 302 || a.viewport.HWBottom != 34 {
		t.Fatalf("unexpected compact IME ViewportProfile: %+v", a.viewport)
	}

	// Short landscape.
	tt.SetSize(844, 390)
	tt.SetInsets(0, 47, 21, 47)
	tt.Frame()
	if !a.viewport.IsShort() || !a.viewport.SinglePane {
		t.Fatalf("expected Short SinglePane on 844x390 landscape, got %+v", a.viewport)
	}

	// Expanded iPad landscape.
	tt.SetSize(1180, 820)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	if a.viewport.WidthClass != kit.ViewportWidthExpanded || a.viewport.SinglePane || a.viewport.SlideOverInspector || a.compactNavA.compactWorkspace {
		t.Fatalf("expected Expanded dual-pane profile on 1180x820, got %+v compact=%v", a.viewport, a.compactNavA.compactWorkspace)
	}
}

func selectAssistantTextForCitation(t *testing.T, tt *ui.Tester, needle string) {
	t.Helper()
	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, needle) {
			bounds, found = info.Bounds, true
			break
		}
	}
	if !found {
		t.Fatalf("assistant text containing %q not found in access tree", needle)
	}
	y := bounds.Y + bounds.H/2
	tt.Press(bounds.X+24, y)
	tt.Move(bounds.X+bounds.W*0.72, y)
	tt.Release(bounds.X+bounds.W*0.72, y)
	tt.Frame()
}

func TestMobileIMEComposerCitationAndAdaptiveDialog(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(47, 0, 34, 0)
	tt.Frame()

	// Raise soft keyboard (bottom=336 -> HWBottom=34 + IMEHeight=302) and select text to show citation pill.
	if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.SetInsets(47, 0, 336, 0)
	tt.Frame()
	tt.Frame()
	selectAssistantTextForCitation(t, tt, "Mobile and iPad layout")

	pv := a.agent.ensurePaneView(blk.ID)
	if !a.viewport.KeyboardOpen || a.viewport.SafeBottom != 336 || a.viewport.IMEHeight != 302 || a.viewport.HWBottom != 34 {
		t.Fatalf("expected open IME (SafeBottom=336 HW=34 IME=302), got %+v", a.viewport)
	}
	if citationSelectionFor(pv) == nil {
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

	// Open an adaptive modal above IME and verify its Save footer button remains visible above IME.
	a.openAddRemoteHostModal()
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
	tx := a.msg()
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 844, 390, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(0, 47, 21, 47)
	tt.Frame()
	tt.Frame()

	if !a.viewport.IsShort() || !a.viewport.SinglePane {
		t.Fatalf("expected Short SinglePane on 844x390 landscape, got %+v", a.viewport)
	}
	attachBtn, ok := tt.Access(tx.AgentAttachFiles())
	if !ok {
		t.Fatalf("expected compact composer attach button %q", tx.AgentAttachFiles())
	}
	sendBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSend())
	if !ok {
		t.Fatalf("expected Send button %q on 844x390 landscape", tx.AgentSend())
	}
	if attachBtn.Bounds.X < 47 || sendBtn.Bounds.X+sendBtn.Bounds.W > 844-47+1 {
		t.Fatalf("landscape composer controls clipped safe area: attach=%+v send=%+v", attachBtn.Bounds, sendBtn.Bounds)
	}
	if attachBtn.Bounds.Y+attachBtn.Bounds.H > 390-21+1 || sendBtn.Bounds.Y+sendBtn.Bounds.H > 390-21+1 {
		t.Fatalf("landscape composer clipped bottom safe area: attach=%+v send=%+v", attachBtn.Bounds, sendBtn.Bounds)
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
			a.switchBlockSession(blk, sess.ID)
			tx := a.msg()

			tt := ui.NewTesterWith(a.view, 390, 844, ui.TesterOptions{
				Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: reduceMotion},
				Dark:        true,
			})
			tt.SetInsets(47, 0, 34, 0)
			tt.Frame()
			tt.Frame()
			if !a.viewport.DockedComposer {
				t.Fatalf("expected DockedComposer=true in mobile touch chat, got %+v", a.viewport)
			}
			if !pv.creating.pinnedBottom || pv.scroll.MaxY <= 120 {
				t.Fatalf("expected pinned bottom with scrollable history, pinned=%v maxY=%.1f", pv.creating.pinnedBottom, pv.scroll.MaxY)
			}
			inR, ok := tt.Find(tx.AgentComposerPlaceholder())
			if !ok {
				t.Fatal("missing docked composer placeholder")
			}
			vp := pv.mdLayout.chatViewportBounds
			cx := vp.X + vp.W/2
			cy := min(vp.Y+vp.H*0.5, inR.Y-60)

			// 1. Mouse wheel upward unpins and stays unpinned on streaming updates; downward re-pins.
			tt.Move(cx, cy)
			tt.Wheel(cx, cy, 0, -140)
			tt.Advance(220 * time.Millisecond)
			tt.Frame()
			if pv.creating.pinnedBottom {
				t.Fatalf("mouse wheel up should unpin on mobile docked composer (Y=%.1f MaxY=%.1f)", pv.scroll.Y, pv.scroll.MaxY)
			}
			last := sv.items[len(sv.items)-1]
			last.Text += "\nStreaming delta 1."
			sv.contentSeq++
			tt.Frame()
			if pv.creating.pinnedBottom {
				t.Fatal("streaming delta snapped scroll back to bottom after wheel unpin")
			}
			tt.Wheel(cx, cy, 0, 450)
			tt.Advance(220 * time.Millisecond)
			tt.Frame()
			if !pv.creating.pinnedBottom {
				t.Fatalf("mouse wheel down should re-pin (Y=%.1f MaxY=%.1f)", pv.scroll.Y, pv.scroll.MaxY)
			}

			// 2. Small-step trackpad swipes upward unpin and stay unpinned while streaming, then down re-pins.
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
			for range 4 {
				tt.ScrollPhase(cx, cy, 0, -12, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
			}
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
			tt.Advance(220 * time.Millisecond)
			tt.Frame()
			if pv.creating.pinnedBottom {
				t.Fatal("phased small-step swipe upward should unpin")
			}
			last.Text += "\nStreaming delta 2."
			sv.contentSeq++
			tt.Frame()
			if pv.creating.pinnedBottom {
				t.Fatal("streaming delta snapped back during phased swipe unpin")
			}
			tt.ScrollPhase(cx, cy, 0, 260, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
			tt.ScrollPhase(cx, cy, 0, 0, ui.ScrollPhaseNone, ui.ScrollPhaseEnded)
			tt.Advance(220 * time.Millisecond)
			tt.Frame()
			if !pv.creating.pinnedBottom {
				t.Fatalf("phased swipe down should re-pin (Y=%.1f MaxY=%.1f)", pv.scroll.Y, pv.scroll.MaxY)
			}

			// 3. Scrollbar thumb drag up unpins and dragging back down re-pins.
			barX := vp.X + vp.W - 7
			thumbY := inR.Y - 40
			tt.Move(barX, thumbY)
			tt.Frame()
			tt.Press(barX, thumbY)
			tt.Frame()
			tt.Move(barX, thumbY-110)
			tt.Frame()
			tt.Release(barX, thumbY-110)
			tt.Frame()
			if pv.creating.pinnedBottom || pv.scroll.Y >= pv.scroll.MaxY-40 {
				t.Fatalf("scrollbar drag up should unpin (Y=%.1f MaxY=%.1f pinned=%v)", pv.scroll.Y, pv.scroll.MaxY, pv.creating.pinnedBottom)
			}
			tt.Press(barX, thumbY-110)
			tt.Frame()
			tt.Move(barX, vp.Y+vp.H-10)
			tt.Frame()
			tt.Release(barX, vp.Y+vp.H-10)
			tt.Frame()
			if !pv.creating.pinnedBottom {
				t.Fatalf("scrollbar drag down should re-pin (Y=%.1f MaxY=%.1f)", pv.scroll.Y, pv.scroll.MaxY)
			}
		})
	}
}

func TestMobileOnboardingAndScreensaver(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()
	a.reopenOnboarding()

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(47, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// Step 1: centered layout without desktop 92pt dead left margin.
	heroR, ok := tt.Find(tx.OnboardingHeroSubtitle())
	if !ok {
		t.Fatalf("missing onboarding hero subtitle %q", tx.OnboardingHeroSubtitle())
	}
	leftGap := heroR.X
	rightGap := 390 - (heroR.X + heroR.W)
	if math.Abs(float64(leftGap-rightGap)) > 16 {
		t.Fatalf("onboarding step 1 looks shifted by traffic-light inset: left=%.1f right=%.1f", leftGap, rightGap)
	}

	// Step 2: 2x2 motion choices fit within phone viewport width.
	if err := tt.Click(tx.OnboardingGetStarted()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.subsystems.onboarding.step != 1 {
		t.Fatalf("expected onboarding step=1, got %d", a.subsystems.onboarding.step)
	}
	offR, ok := tt.AccessByRole(ui.RoleButton, tx.MotionOff())
	if !ok || offR.Bounds.X < 0 || offR.Bounds.X+offR.Bounds.W > 390 {
		t.Fatalf("expected Step 2 motion Off button inside 390pt viewport, got %+v ok=%v", offR.Bounds, ok)
	}

	// Step 3: Mobile Remote Pairing Hub renders global Add Host modal above onboarding.
	if err := tt.Click(tx.OnboardingContinue()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.subsystems.onboarding.step != 2 {
		t.Fatalf("expected onboarding step=2, got %d", a.subsystems.onboarding.step)
	}
	for _, label := range []string{tx.RemoteScanQR(), tx.RemotePastePairing(), tx.RemoteAddHost()} {
		btn, found := tt.AccessByRole(ui.RoleButton, label)
		if !found || btn.Bounds.H < kit.MinTouchTarget {
			t.Fatalf("expected >=44pt mobile pairing action %q on onboarding step 3, got found=%v bounds=%+v", label, found, btn.Bounds)
		}
	}
	if err := tt.Click(tx.RemoteAddHost()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.subsystems.remoteHostsUI.editorOpen {
		t.Fatal("expected Add Host click on mobile onboarding step 3 to open remoteHostsUI editor modal")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RemoteSaveHost()); !ok {
		t.Fatal("expected global remote host modal Save button visible during mobile onboarding")
	}

	// Dismiss onboarding & test Screensaver 44pt exit button + upward swipe dismiss.
	a.subsystems.remoteHostsUI.editorOpen = false
	a.subsystems.onboarding.open = false
	a.subsystems.screensaver.open = true
	tt.Frame()
	tt.Frame()
	exitBtn, ok := tt.AccessByRole(ui.RoleButton, tx.ScreensaverExitButton())
	if !ok || exitBtn.Bounds.H < kit.MinTouchTarget || exitBtn.Bounds.Y < 47 {
		t.Fatalf("expected safe-area >=44pt screensaver exit button, got ok=%v bounds=%+v", ok, exitBtn.Bounds)
	}
	tt.TouchDown(1, 200, 700)
	tt.TouchMove(1, 200, 620)
	tt.TouchUp(1, 200, 580)
	tt.Frame()
	if a.subsystems.screensaver.open {
		t.Fatal("expected upward swipe (-dy >= 48) to close screensaver")
	}
}

func TestMobileAndTabletSettingsNavigation(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()
	a.openSettings()

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(47, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	if !a.settings.showCategories {
		t.Fatal("expected mobile Settings to start on category list")
	}
	for _, hidden := range []string{tx.CatShortcuts()} {
		if tt.HasText(hidden) {
			t.Fatalf("desktop-only category %q leaked into mobile Settings", hidden)
		}
	}
	ifaceCat, ok := tt.AccessByRole(ui.RoleTab, tx.CatGeneral())
	if !ok || ifaceCat.Bounds.H < 48 {
		t.Fatalf("expected >=48pt mobile Settings category row, got ok=%v bounds=%+v", ok, ifaceCat.Bounds)
	}
	if err := tt.Click(tx.CatGeneral()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settings.showCategories {
		t.Fatal("tapping General category should push detail view")
	}
	if !tt.HasText(tx.LanguageLabel()) {
		t.Fatalf("expected %q in mobile General settings detail", tx.LanguageLabel())
	}
	for _, macOnly := range []string{tx.InterfaceToolbarLayout(), tx.InterfaceShowAppIcon()} {
		if tt.HasText(macOnly) {
			t.Fatalf("macOS-only option %q leaked into mobile General settings", macOnly)
		}
	}

	// Left-edge swipe pops back to category list.
	tt.TouchDown(2, 10, 420)
	tt.TouchMove(2, 140, 422)
	tt.TouchUp(2, 180, 422)
	tt.Frame()
	if !a.settings.showCategories {
		t.Fatal("left-edge swipe should pop mobile Settings detail back to category list")
	}

	// iPad Medium (820x1180) renders centered split dialog with categories + detail together.
	tt.SetSize(820, 1180)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.CatGeneral()) || !tt.HasText(tx.LanguageLabel()) {
		t.Fatal("expected centered split Settings dialog on 820x1180 iPad to show categories and detail simultaneously")
	}
}

func TestMobileExplorerIndentAndFilePreviewOverflow(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()
	root := t.TempDir()
	longName := "very_long_adaptive_responsive_controller_filename.go"
	var samplePath string

	blk.Kind = blockKindExplorer
	blk.ExplorerRoot = root
	blk.ExplorerExpanded = make(map[string]bool)
	ep := a.ensureExplorerPane(blk.ID)
	ep.serverID = localServerID
	ep.reset(root)

	curDir := root
	for d := 0; d <= 11; d++ {
		dirName := fmt.Sprintf("d%02d", d)
		nextDir := filepath.Join(curDir, dirName)
		fileName := fmt.Sprintf("file-d%02d.txt", d)
		filePath := filepath.Join(curDir, fileName)
		if err := os.MkdirAll(nextDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filePath, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		entries := []explorerEntry{
			{Name: dirName, Path: nextDir, IsDir: true},
			{Name: fileName, Path: filePath},
		}
		if d == 11 {
			samplePath = filepath.Join(curDir, longName)
			if err := os.WriteFile(samplePath, []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			entries = append(entries, explorerEntry{Name: longName, Path: samplePath})
		}
		ep.dirs[curDir] = &explorerDirData{Entries: entries}
		blk.ExplorerExpanded[nextDir] = true
		curDir = nextDir
	}
	ep.dirs[curDir] = &explorerDirData{}

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(47, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	rDir8, okDir8 := tt.Find("d08")
	r9, ok9 := tt.Find("file-d09.txt")
	r11, ok11 := tt.Find("file-d11.txt")
	if !okDir8 || !ok9 || !ok11 {
		t.Fatalf("expected deep explorer rows visible, okDir8=%v ok9=%v ok11=%v texts=%v", okDir8, ok9, ok11, tt.Texts())
	}
	if math.Abs(float64(r9.X-r11.X)) > 1 {
		t.Fatalf("expected explorer indent capped at depth 8: depth9.X=%.1f depth11.X=%.1f", r9.X, r11.X)
	}
	if r9.Y-rDir8.Y < 44 {
		t.Fatalf("expected >=44pt touch Explorer row height stride, got d08.Y=%.1f file-d09.Y=%.1f", rDir8.Y, r9.Y)
	}

	// Open File Preview with long filename and narrow barW (<520) -> overflow button & truncated basename.
	a.openFilePreviewFromBlock(blk.ID, root, filePreviewTarget{Path: samplePath})
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	moreBtn, ok := tt.Access(tx.FilePreviewMoreActions())
	if !ok || moreBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected >=44pt File Preview overflow button %q on 390pt viewport, got ok=%v bounds=%+v", tx.FilePreviewMoreActions(), ok, moreBtn.Bounds)
	}
	var sawHeaderTitle bool
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "very_long") {
			sawHeaderTitle = true
			break
		}
	}
	if !sawHeaderTitle {
		t.Fatalf("expected truncated basename header visible instead of squeezed to zero, texts=%v", tt.Texts())
	}
}

func TestTerminalTouchAccessoryBar(t *testing.T) {
	if got := terminalMobileCols(350, 8, false); got != 80 {
		t.Fatalf("expected minimum 80 cols when fit-screen disabled, got %d", got)
	}
	if got := terminalMobileCols(350, 8, true); got != 43 {
		t.Fatalf("expected 43 cols in fit-screen mode, got %d", got)
	}
	if got := terminalMobileCols(1200, 8, false); got != 150 {
		t.Fatalf("expected 150 cols on wide screen, got %d", got)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	tx := a.msg()
	var st terminalTouchState
	type keyEvt struct {
		code rune
		mods vt.KeyMod
	}
	var keys []keyEvt
	var texts []string
	var pasted []string
	focusCount := 0
	dismissCount := 0

	act := terminalTouchBarActions{
		SendKey:  func(code rune, mods vt.KeyMod) { keys = append(keys, keyEvt{code: code, mods: mods}) },
		SendText: func(text string) { texts = append(texts, text) },
		Paste:    func(text string) { pasted = append(pasted, text) },
		Focus:    func() { focusCount++ },
		Dismiss:  func() { dismissCount++ },
	}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.renderTerminalTouchAccessoryBar(c, p, &st, act)
	}, 390, 80, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, Dark: true})
	tt.Frame()

	// Sticky Ctrl + text input dispatches ('c', vt.ModCtrl) and clears Ctrl.
	if err := tt.Click(tx.TerminalKeyControl()); err != nil {
		t.Fatal(err)
	}
	if !st.Control {
		t.Fatal("expected sticky Ctrl active after tap")
	}
	st.dispatchTextInput("c", act.SendKey, act.SendText)
	if st.Control || len(keys) != 1 || keys[0].code != 'c' || keys[0].mods != vt.ModCtrl {
		t.Fatalf("unexpected sticky Ctrl dispatch: st=%+v keys=%+v", st, keys)
	}

	// Tap visible keys on 390pt viewport, then scroll horizontally across the accessory bar for trailing keys.
	tt.SetClipboard("ls -la")
	visibleKeys := []string{
		tx.TerminalKeyCtrlC(), tx.TerminalKeyCtrlD(), "↑", "↓",
	}
	for _, label := range visibleKeys {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
	}
	// Scroll ScrollHorizontal bar rightward (+dx) to reveal arrow/symbol/Paste/Dismiss keys.
	tt.Move(200, 24)
	tt.Scroll(200, 24, 240, 0)
	tt.Frame()
	for _, label := range []string{"←", "→", "/", "-", "|"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click scrolled key %q: %v", label, err)
		}
	}
	tt.Move(200, 24)
	tt.Scroll(200, 24, 260, 0)
	tt.Frame()
	for _, label := range []string{"~", tx.TerminalKeyPaste(), tx.TerminalKeyDismissKB()} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click trailing key %q: %v", label, err)
		}
	}
	if len(pasted) != 1 || pasted[0] != "ls -la" {
		t.Fatalf("expected Paste callback to receive clipboard payload, got %v", pasted)
	}
	if len(texts) != 4 || strings.Join(texts, "") != "/-|~" {
		t.Fatalf("expected literal symbol bar outputs '/-|~', got %v", texts)
	}
	if dismissCount != 1 {
		t.Fatalf("expected Dismiss KB callback once, got %d", dismissCount)
	}
	if focusCount == 0 {
		t.Fatal("expected accessory key presses to keep terminal focus")
	}
}

func TestMobileAdaptiveRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RESPONSIVE_RENDER_DIR")
	if dir == "" {
		t.Skip("set KONG_RESPONSIVE_RENDER_DIR to write mobile/tablet visual verification PNGs")
	}
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}

	// 1-4: Phone viewports + IME open + landscape short.
	a, _, proj, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	samplePath := filepath.Join(proj.RootPath, "adaptive_preview_sample.go")
	if err := os.WriteFile(samplePath, []byte("package main\n\nfunc adaptiveLayoutCheck() string {\n\treturn \"ok\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTesterWith(a.view, 375, 667, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(20, 0, 0, 0)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "375x667_compact", tt)

	tt.SetSize(390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "390x844_portrait", tt)

	tt.SetInsets(47, 0, 336, 0)
	tt.Frame()
	tt.Frame()
	selectAssistantTextForCitation(t, tt, "Mobile and iPad layout")
	saveMobileRenderPNG(t, dir, "390x844_ime336", tt)
	a.clearCitationSelectionFor(a.agent.ensurePaneView(blk.ID))

	tt.SetSize(844, 390)
	tt.SetInsets(0, 47, 21, 47)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "844x390_landscape_short", tt)

	// 5-7: iPad Mini, Slide-Over Inspector on 820x1180, Expanded 1180x820.
	wl := a.ensureLayout()
	a.openFilePreviewFromBlock(blk.ID, proj.RootPath, filePreviewTarget{Path: samplePath})
	wl.activeWindow().FocusedBlockID = blk.ID

	tt.SetSize(744, 1133)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	saveMobileRenderPNG(t, dir, "744x1133_ipad_mini", tt)

	tt.SetSize(820, 1180)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "820x1180_ipad_slideover", tt)

	tt.SetSize(1180, 820)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "1180x820_ipad_expanded", tt)

	// 8: Mobile Onboarding Step 3.
	aOnb, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	aOnb.reopenOnboarding()
	aOnb.subsystems.onboarding.step = 2
	ttOnb := ui.NewTesterWith(aOnb.view, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	ttOnb.SetInsets(47, 0, 34, 0)
	ttOnb.Frame()
	ttOnb.Frame()
	saveMobileRenderPNG(t, dir, "390x844_mobile_onboarding_step3", ttOnb)

	// 9: Mobile Settings.
	aSet, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	aSet.openSettings()
	ttSet := ui.NewTesterWith(aSet.view, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	ttSet.SetInsets(47, 0, 34, 0)
	ttSet.Frame()
	ttSet.Frame()
	saveMobileRenderPNG(t, dir, "390x844_mobile_settings", ttSet)
}

func TestMobile16ProLandscapeAndIME(t *testing.T) {
	dir := os.Getenv("KONG_16PRO_RENDER_DIR")
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	a, _, _, _, blk, sv := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Audit landscape 852x393pt safe areas and chat layout"},
		{ID: "c1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test ./...", Output: "ok  kong\t0.42s"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "| Surface | Portrait (393pt) | Landscape (852pt) |\n| --- | --- | --- |\n| Composer | Docked / Safe Bottom | Safe Left & Right (59pt) |\n\n```go\nfunc checkSafeArea(c *ui.Context) (float32, float32) {\n\t_, right, bottom, left := c.SafeArea()\n\treturn left + right, bottom\n}\n```\nDone."},
	}
	sv.contentSeq++

	// 1. iPhone 16 Pro Landscape (852x393pt, @3x, Dynamic Island left=59, right=59, bottom=21).
	a.prefs.Interface.Scheme = 1
	ttLand := ui.NewTesterWith(a.view, 852, 393, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	ttLand.SetScale(3)
	ttLand.SetInsets(0, 59, 21, 59)
	ttLand.Frame()
	ttLand.Frame()

	attachBtn, ok := ttLand.Access(tx.AgentAttachFiles())
	if !ok {
		t.Fatalf("expected compact composer attach button %q on 852x393", tx.AgentAttachFiles())
	}
	sendBtn, ok := ttLand.AccessByRole(ui.RoleButton, tx.AgentSend())
	if !ok {
		t.Fatalf("expected Send button %q on 852x393", tx.AgentSend())
	}
	if attachBtn.Bounds.X < 59-0.5 || sendBtn.Bounds.X+sendBtn.Bounds.W > 852-59+0.5 {
		t.Fatalf("iPhone 16 Pro landscape controls crossed 59pt safe area: attach=%+v send=%+v", attachBtn.Bounds, sendBtn.Bounds)
	}
	if sendBtn.Bounds.Y+sendBtn.Bounds.H > 393-21+0.5 {
		t.Fatalf("iPhone 16 Pro landscape send button crossed 21pt bottom indicator: %+v", sendBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "34-landscape-chat", ttLand)

	a.prefs.Interface.Scheme = 2
	ttLand.SetDark(true)
	ttLand.Frame()
	ttLand.Frame()
	saveMobileRenderPNG(t, dir, "34b-landscape-chat-dark", ttLand)

	// 2. iPhone 16 Pro Portrait (393x852pt, @3x) with IME open (SafeTop=59, SafeBottom=336).
	a.prefs.Interface.Scheme = 1
	ttPort := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	ttPort.SetScale(3)
	ttPort.SetInsets(59, 0, 336, 0)
	ttPort.Frame()
	ttPort.Frame()
	pv := a.agent.ensurePaneView(blk.ID)
	if pv.mdLayout.mdOptsLight == nil || !pv.mdLayout.mdOptsLight.WrapCode || pv.mdLayout.mdOptsLight.Theme == nil || pv.mdLayout.mdOptsLight.Theme.TableMaxColumn < 12 || pv.mdLayout.mdOptsLight.Theme.TableMaxColumn > 16 {
		t.Fatalf("expected compact mobile Markdown wrap & readable table column width (12-16em), got %+v", pv.mdLayout.mdOptsLight)
	}
	saveMobileRenderPNG(t, dir, "14b-chat-composer-ime336", ttPort)

	// 3. Model & Effort sheet above IME.
	pv.pickerUI.modelPickerOpen = true
	ttPort.Frame()
	ttPort.Frame()
	saveMobileRenderPNG(t, dir, "17b-model-effort-ime336", ttPort)
	pv.pickerUI.modelPickerOpen = false

	// 4. Add Remote Host sheet above IME.
	a.openAddRemoteHostModal()
	ttPort.Frame()
	ttPort.Frame()
	saveBtn, ok := ttPort.AccessByRole(ui.RoleButton, tx.RemoteSaveHost())
	if !ok || saveBtn.Bounds.Y+saveBtn.Bounds.H > 852-336+1 {
		t.Fatalf("Save Host button clipped under IME: ok=%v bounds=%+v", ok, saveBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "08b-host-editor-ime336", ttPort)
	a.subsystems.remoteHostsUI.editorOpen = false

	// 5. Verify docked composer jump-to-latest pill stays directly above docked composer, not mid-screen.
	origItems := append([]*agentRenderItem(nil), sv.items...)
	for i := 0; i < 6; i++ {
		sv.items = append(sv.items, &agentRenderItem{
			ID:        fmt.Sprintf("extra-%d", i),
			TurnID:    "t1",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text:      "Filler paragraph ensuring vertical timeline overflow so scrolled jump-to-latest positioning can be measured accurately on compact mobile viewports.",
		})
	}
	sv.contentSeq++
	ttPort.SetInsets(59, 0, 34, 0)
	ttPort.Frame()
	ttPort.Frame()
	pv.creating.pinnedBottom = false
	pv.scroll.Y = 0
	ttPort.Frame()
	ttPort.Frame()
	jumpBtn, ok := ttPort.AccessByRole(ui.RoleButton, tx.AgentJumpToLatest())
	if !ok || jumpBtn.Bounds.Y <= 550 || jumpBtn.Bounds.Y+jumpBtn.Bounds.H >= 852-34 {
		t.Fatalf("expected docked jump-to-latest pill above docked composer (>550 and <818), got ok=%v bounds=%+v (maxY=%v)", ok, jumpBtn.Bounds, pv.scroll.MaxY)
	}
	pv.creating.pinnedBottom = true
	sv.items = origItems
	sv.contentSeq++
}

func TestMobileRealIOSFingerGestures(t *testing.T) {
	dir := os.Getenv("KONG_16PRO_RENDER_DIR")

	dragFinger := func(tt *ui.Tester, x0, y0, x1, y1 float32, midCheck func()) {
		tt.FingerDown(x0, y0)
		tt.Frame()
		for i := 1; i <= 5; i++ {
			frac := float32(i) / 5
			tt.FingerMove(x0+(x1-x0)*frac, y0+(y1-y0)*frac)
		}
		tt.Frame()
		if midCheck != nil {
			midCheck()
		}
		tt.FingerUp(x1, y1)
		tt.Frame()
	}
	settleFrames := func(tt *ui.Tester) {
		for range 25 {
			tt.Advance(20 * time.Millisecond)
		}
		tt.Frame()
	}

	for _, reduceMotion := range []bool{false, true} {
		modeName := "animated"
		if reduceMotion {
			modeName = "reduced-motion"
		}
		t.Run(modeName, func(t *testing.T) {
			a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
			prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: reduceMotion}
			tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
			tt.SetInsets(59, 0, 34, 0)
			tt.Frame()
			tt.Frame()

			// Left-edge 1:1 finger swipe right from Thread peeks Session List and pops back to root (no side drawer on phones).
			dragFinger(tt, 20, 420, 290, 422, func() {
				if a.compactNavB.phoneRootPopOffset.X <= 80 {
					t.Fatalf("[%s] expected live 1:1 thread swipe-back tracking, offset=%+v", modeName, a.compactNavB.phoneRootPopOffset)
				}
			})
			settleFrames(tt)
			if !a.compactNavA.phoneOnSessionList || a.compactNavA.compactSidebarOpen {
				t.Fatalf("[%s] expected phone thread swipe-back to land on standalone Session List (no drawer), onList=%v drawer=%v",
					modeName, a.compactNavA.phoneOnSessionList, a.compactNavA.compactSidebarOpen)
			}

			// Tapping a session card on the standalone Session List pushes into the Thread view.
			if err := tt.Click("Adaptive Layout Thread"); err != nil {
				t.Fatalf("[%s] tap session row on standalone Session List: %v", modeName, err)
			}
			settleFrames(tt)
			if a.compactNavA.phoneOnSessionList {
				t.Fatalf("[%s] expected tapping session row to enter Thread view", modeName)
			}
		})
	}

	// Narrow <760pt desktop window: two-finger trackpad scroll right opens drawer anywhere (when no back history),
	// and two-finger scroll left closes it.
	aDesk, _, _, _, _, _ := newMobileAdaptiveTestApp(t, true)
	ttDesk := ui.NewTesterWith(aDesk.view, 620, 800, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerFine},
		Dark:        true,
	})
	ttDesk.Frame()
	ttDesk.Frame()
	if !aDesk.compactNavA.compactWorkspace || aDesk.compactNavA.compactSidebarOpen {
		t.Fatalf("expected narrow 620pt desktop window in compact mode with closed drawer, compact=%v open=%v", aDesk.compactNavA.compactWorkspace, aDesk.compactNavA.compactSidebarOpen)
	}
	ttDesk.Scroll(260, 400, -120, 0)
	ttDesk.Frame()
	if !aDesk.compactNavA.compactSidebarOpen {
		t.Fatal("expected two-finger trackpad scroll right at x=260 to open compact drawer")
	}
	ttDesk.Scroll(200, 400, 120, 0)
	ttDesk.Frame()
	if aDesk.compactNavA.compactSidebarOpen {
		t.Fatal("expected two-finger trackpad scroll left to close compact drawer")
	}

	// Main iPhone 16 Pro real-finger suite (Reduced Motion = true for deterministic single-frame settles).
	a, _, proj, _, blk, sv := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()
	if err := os.WriteFile(filepath.Join(proj.RootPath, "sample.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if err := os.WriteFile(filepath.Join(proj.RootPath, fmt.Sprintf("file_%d.go", i)), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetScale(3)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// 1. Secondary pane (Explorer) pull-to-refresh, header swipe pane cycle, and 1:1 swipe-right pop.
	a.openExplorerInWorkspace(blk.ID, proj.RootPath)
	tt.Frame()
	tt.Frame()
	wl := a.ensureLayout()
	win := wl.activeWindow()
	expID := win.FocusedBlockID
	if expID == "" || expID == blk.ID {
		t.Fatalf("expected Explorer block focused on phone, got %q (primary %q)", expID, blk.ID)
	}
	ep := a.ensureExplorerPane(expID)
	epBefore := ep.refreshSeq
	dragFinger(tt, 196, 170, 196, 380, nil)
	if (runtime.GOOS == "ios" || runtime.GOOS == "android") && ep.refreshSeq <= epBefore {
		t.Fatalf("expected Explorer pull-to-refresh triggered, seq %d->%d", epBefore, ep.refreshSeq)
	}
	if ep.refresh.Refreshing {
		t.Fatalf("expected Explorer refresh state settled, still Refreshing")
	}

	// Header horizontal swipe switches back to primary chat pane, then back to Explorer, then body swipe-right pops.
	dragFinger(tt, 290, 82, 160, 82, nil)
	if win.FocusedBlockID != blk.ID {
		t.Fatalf("expected phone header horizontal swipe to switch pane back to %q, got %q", blk.ID, win.FocusedBlockID)
	}
	win.FocusedBlockID = expID
	tt.Frame()
	tt.Frame()
	dragFinger(tt, 48, 420, 290, 424, nil)
	if win.FocusedBlockID != blk.ID {
		t.Fatalf("expected Explorer body swipe-right to pop to primary %q, got %q", blk.ID, win.FocusedBlockID)
	}

	// 2. iPad Medium (820x1180) Slide-Over Inspector 1:1 swipe-right dismiss.
	tt.SetScale(2)
	tt.SetSize(820, 1180)
	tt.SetInsets(24, 0, 20, 0)
	a.setSlideOverInspectorOpen(win, true)
	win.FocusedBlockID = expID
	tt.Frame()
	tt.Frame()
	if !a.isSlideOverInspectorOpen(win) {
		t.Fatal("expected iPad slide-over inspector open before swipe dismiss")
	}
	dragFinger(tt, 430, 420, 770, 424, nil)
	if a.isSlideOverInspectorOpen(win) {
		t.Fatal("expected swipe-right on iPad slide-over inspector to dismiss it")
	}
	a.popToPrimaryPane()

	// Back to iPhone 16 Pro @3x.
	tt.SetSize(393, 852)
	tt.SetScale(3)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// 3. Adaptive Bottom Sheets (Quick Switcher + Add Remote Host) & Model Picker Expand + Dismiss.
	a.agent.paletteNav.paletteOpen = true
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "20b-quick-palette-grabber", tt)
	palNode, ok := tt.Access(tx.PaletteTitle())
	if !ok {
		t.Fatalf("missing Quick Palette panel %q", tx.PaletteTitle())
	}
	dragFinger(tt, 196, palNode.Bounds.Y+16, 196, palNode.Bounds.Y+180, nil)
	if a.agent.paletteNav.paletteOpen {
		t.Fatal("expected downward drag on Quick Palette sheet to dismiss it")
	}

	a.openAddRemoteHostModal()
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "08c-host-editor-grabber", tt)
	hostTitle, ok := tt.Access(tx.RemoteAddHostTitle())
	if !ok {
		t.Fatalf("missing Add Remote Host sheet title %q", tx.RemoteAddHostTitle())
	}
	dragFinger(tt, hostTitle.Bounds.X+40, hostTitle.Bounds.Y+8, hostTitle.Bounds.X+40, hostTitle.Bounds.Y+170, nil)
	if a.subsystems.remoteHostsUI.editorOpen {
		t.Fatal("expected downward drag on Add Remote Host sheet to dismiss it")
	}

	pv := a.agent.ensurePaneView(blk.ID)
	pv.pickerUI.modelPickerOpen = true
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "17c-model-effort-grabber", tt)
	grabNode, ok := tt.AccessByRole(ui.RoleButton, tx.AgentModelPickerLabel())
	if !ok {
		t.Fatalf("missing Model & Effort grabber %q", tx.AgentModelPickerLabel())
	}
	initialGrabY := grabNode.Bounds.Y
	dragFinger(tt, 196, initialGrabY+10, 196, initialGrabY-62, nil)
	if !pv.pickerUI.modelPickerOpen {
		t.Fatal("expected upward drag on Model & Effort sheet to keep it open and expand detent")
	}
	grabNodeExpanded, ok := tt.AccessByRole(ui.RoleButton, tx.AgentModelPickerLabel())
	if ok && grabNodeExpanded.Bounds.Y > initialGrabY {
		t.Fatalf("expected expanded sheet grabber Y <= %v, got %v", initialGrabY, grabNodeExpanded.Bounds.Y)
	}
	startY := initialGrabY + 10
	if ok {
		startY = grabNodeExpanded.Bounds.Y + 10
	}
	dragFinger(tt, 196, startY, 196, startY+175, nil)
	if pv.pickerUI.modelPickerOpen {
		t.Fatal("expected downward drag on Model & Effort sheet to dismiss it")
	}

	// 4. Standalone Session List Pull-to-Refresh (overscroll bounce only active on ios/android builds; verify refresh hook settles cleanly on darwin too).
	a.compactNavA.phoneOnSessionList = true
	tt.Frame()
	tt.Frame()
	sbBefore := a.agent.sidebarShelves.sidebarRefreshSeq
	dragFinger(tt, 140, 260, 140, 480, nil)
	if (runtime.GOOS == "ios" || runtime.GOOS == "android") && a.agent.sidebarShelves.sidebarRefreshSeq <= sbBefore {
		t.Fatalf("expected session list PullToRefresh triggered, seq %d->%d", sbBefore, a.agent.sidebarShelves.sidebarRefreshSeq)
	}
	a.agent.sidebarShelves.sidebarRefresh.Refreshing = true
	a.triggerSidebarPullRefresh()
	if a.agent.sidebarShelves.sidebarRefreshSeq <= sbBefore || a.agent.sidebarShelves.sidebarRefresh.Refreshing {
		t.Fatalf("expected session list refresh hook to increment & settle cleanly, seq %d->%d refreshing=%v", sbBefore, a.agent.sidebarShelves.sidebarRefreshSeq, a.agent.sidebarShelves.sidebarRefresh.Refreshing)
	}
	a.compactNavA.phoneOnSessionList = false
	tt.Frame()

	// 5. Chat timeline downward pan blurs focused composer.
	origItems := append([]*agentRenderItem(nil), sv.items...)
	for i := 0; i < 14; i++ {
		sv.items = append(sv.items, &agentRenderItem{
			ID:        fmt.Sprintf("gesture-fill-%d", i),
			TurnID:    "t1",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text:      "Timeline filler item verifying that pulling downward in an overflowing chat timeline dismisses the software keyboard cleanly.",
		})
	}
	sv.contentSeq++
	pv.creating.pinnedBottom = true
	pv.scroll.Y = 1e6
	tt.Frame()
	tt.Frame()
	if pv.scroll.MaxY <= 100 {
		t.Fatalf("expected overflowing chat timeline for keyboard dismiss test, maxY=%v", pv.scroll.MaxY)
	}
	if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	if !pv.compFocus.composerFocused {
		t.Fatal("expected composer focused before downward chat pan")
	}
	dragFinger(tt, 196, 200, 196, 360, nil)
	if pv.compFocus.composerFocused {
		t.Fatal("expected downward finger pan in chat timeline to blur focused composer")
	}
	sv.items = origItems
	sv.contentSeq++

	// 6. Stacked Mobile Settings: slider protection + left-edge back + full-width non-slider back + root swipe-right close.
	a.openSettings()
	tt.Frame()
	tt.Frame()
	if err := tt.Click(tx.CatAppearance()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settings.showCategories {
		t.Fatal("expected tapping Appearance category to push detail page")
	}
	scaleSlider, ok := tt.AccessByRole(ui.RoleSlider, tx.InterfaceTextSize())
	if !ok {
		t.Fatalf("missing Text Size slider %q", tx.InterfaceTextSize())
	}
	dragFinger(tt, scaleSlider.Bounds.X+scaleSlider.Bounds.W*0.3, scaleSlider.Bounds.Y+scaleSlider.Bounds.H/2,
		scaleSlider.Bounds.X+scaleSlider.Bounds.W*0.8, scaleSlider.Bounds.Y+scaleSlider.Bounds.H/2, nil)
	if a.settings.showCategories {
		t.Fatal("dragging StepSlider inside Appearance settings must not trigger swipe-back")
	}
	dragFinger(tt, 12, 420, 290, 422, nil)
	if !a.settings.showCategories {
		t.Fatal("left-edge swipe-right inside Appearance settings must pop back to category list")
	}
	if err := tt.Click(tx.CatGeneral()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	dragFinger(tt, 140, 420, 355, 422, nil)
	if !a.settings.showCategories {
		t.Fatal("full-width swipe-right inside non-slider Notifications settings must pop back to category list")
	}
	dragFinger(tt, 120, 420, 355, 422, nil)
	if a.settings.inWindowOpen {
		t.Fatal("swipe-right on stacked Settings category list must close Settings")
	}

	// 7. Phone Usage 1:1 swipe-right dismiss.
	a.openUsage()
	tt.Frame()
	tt.Frame()
	if !a.usage.open {
		t.Fatal("expected Usage open")
	}
	dragFinger(tt, 48, 300, 330, 304, nil)
	if a.usage.open {
		t.Fatal("expected swipe-right on phone Usage to dismiss it")
	}

	// 8. Onboarding horizontal step swipe.
	a.reopenOnboarding()
	a.setOnboardingStep(onboardStepWelcome, tt.Now())
	tt.Frame()
	tt.Frame()
	dragFinger(tt, 310, 420, 90, 422, nil)
	if a.subsystems.onboarding.step != onboardStepAppearance {
		t.Fatalf("expected swipe-left on Onboarding Welcome step to advance to step 1, got %d", a.subsystems.onboarding.step)
	}
	dragFinger(tt, 90, 420, 310, 422, nil)
	if a.subsystems.onboarding.step != onboardStepWelcome {
		t.Fatalf("expected swipe-right on Onboarding Appearance step to return to step 0, got %d", a.subsystems.onboarding.step)
	}
	a.subsystems.onboarding.open = false
	tt.Frame()

	// 9. Image Preview pinch zoom + swipe-up dismiss.
	var imgBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 80, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 80; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 48, G: 120, B: 220, A: 255})
		}
	}
	if err := png.Encode(&imgBuf, img); err != nil {
		t.Fatal(err)
	}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imgBuf.Bytes())
	a.agentPreviewMedia(blk.ID, "", agentproto.MediaInput{Kind: agentproto.MediaKindImage, URL: dataURL}, "gesture-sample.png")
	tt.Frame()
	tt.Frame()
	if !a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected image preview lightbox open")
	}
	tt.Pinch(196, 426, 2.0)
	tt.Frame()
	if a.agent.mediaModals.imagePreview.zoom < 1.8 {
		t.Fatalf("expected pinch zoom >= 1.8, got %v", a.agent.mediaModals.imagePreview.zoom)
	}
	a.agent.mediaModals.imagePreview.zoom = 1
	tt.Frame()
	dragFinger(tt, 196, 480, 196, 300, nil)
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected upward swipe on 1x image preview lightbox to dismiss it")
	}

	// 10. Screensaver finger swipe-up unlock.
	a.subsystems.screensaver.open = true
	tt.Frame()
	tt.Frame()
	dragFinger(tt, 196, 700, 196, 500, nil)
	if a.subsystems.screensaver.open {
		t.Fatal("expected upward finger swipe on screensaver to unlock and close it")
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
			if reduceMotion {
				a.motion = int(kit.MotionOff)
				a.prefs.Interface.Motion = int(kit.MotionOff)
			}
			tx := a.msg()
			prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: reduceMotion}
			tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
			tt.SetInsets(59, 0, 34, 0)
			tt.Frame()
			tt.Frame()

			// 1. Focus composer & raise IME (336pt) while streaming tokens.
			pv := a.agent.ensurePaneView(blk.ID)
			if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
				t.Fatalf("focus composer: %v", err)
			}
			pv.compFocus.composerFocused = true
			tt.SetInsets(59, 0, 336, 0)
			pv.draft = "Line 1: checking long streaming follow-up\nLine 2: second line\nLine 3: third line\nLine 4: fourth line\nLine 5: fifth line"
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: 1000, Text: pv.draft}
			streamAns.Text += "Additional streaming paragraph arriving while typing.\n"
			sv.contentSeq++
			tt.Frame()
			tt.Frame()
			tallComposerH := pv.composerH
			if pv.scrollAnchor.lastViewportH < 170 {
				t.Fatalf("expected >=170pt streaming viewport above IME with multiline draft, got %.1f (composerH=%.1f)", pv.scrollAnchor.lastViewportH, pv.composerH)
			}

			// 2. Deleting lines shrinks composerH & scroll.MaxY; must NOT accidentally blur composer focus.
			pv.draft = "Short line"
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: 1000, Text: pv.draft}
			tt.Frame()
			tt.Frame()
			if !pv.compFocus.composerFocused {
				t.Fatal("deleting lines in composer while streaming unexpectedly blurred composer focus")
			}
			if pv.composerH >= tallComposerH {
				t.Fatalf("expected composerH to shrink after deleting lines: before=%.1f after=%.1f", tallComposerH, pv.composerH)
			}
			if !pv.creating.pinnedBottom {
				t.Fatal("expected streaming timeline to remain pinnedBottom after composer shrank")
			}

			// 3. Touch running action cluster: Queue pill sits right of Stop button with clear separation.
			stopInfo, okStop := tt.AccessByRole(ui.RoleButton, tx.AgentStop())
			queueInfo, okQueue := tt.AccessByRole(ui.RoleButton, tx.AgentQueueButton())
			if !okStop || !okQueue {
				t.Fatalf("expected Stop and Queue buttons while streaming with draft, stop=%v queue=%v", okStop, okQueue)
			}
			if queueInfo.Bounds.X < stopInfo.Bounds.X+stopInfo.Bounds.W+6 {
				t.Fatalf("expected Queue pill safely to the right of Stop button, stop=%+v queue=%+v", stopInfo.Bounds, queueInfo.Bounds)
			}

			// 4. With 2 queued turns + multiline draft + IME, queue auto-collapses so live stream stays readable.
			sv.schedUI.queuedTurns = []agentproto.QueuedTurn{
				{ID: "q-1", Prompt: "Queued follow-up #1 checking compact collapsed bar."},
				{ID: "q-2", Prompt: "Queued follow-up #2 checking stacked card layout."},
			}
			pv.draft = "Line 1 follow-up\nLine 2 follow-up\nLine 3 follow-up"
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: 1000, Text: pv.draft}
			sv.contentSeq++
			for range 12 {
				tt.Advance(30 * time.Millisecond)
				tt.Frame()
			}
			if pv.scrollAnchor.lastViewportH < 180 {
				t.Fatalf("expected >=180pt streaming viewport with collapsed queue + 3-line draft + IME, got %.1f", pv.scrollAnchor.lastViewportH)
			}

			// Tap collapsed queue bar to expand, then collapse back — focus must stay intact.
			if err := tt.Click(tx.AgentQueueDeckTitle(2)); err != nil {
				t.Fatalf("expand compact queue bar: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if !pv.compFocus.composerFocused {
				t.Fatal("expanding queued turns bar should preserve composer focus")
			}
			if btn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueDeckTitle(2)); !ok {
				t.Fatal("expected collapse button in expanded mobile queue header")
			} else {
				tt.FingerDown(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
				tt.Frame()
				tt.FingerUp(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
				tt.Frame()
				tt.Frame()
			}
			if !pv.compFocus.composerFocused {
				t.Fatal("collapsing queued turns bar should preserve composer focus")
			}

			// 5. Expand/Collapse multiline editor toggle grows composerH cleanly and keeps focus.
			collapsedH := pv.composerH
			if err := tt.Click(tx.AgentComposerExpandInput()); err != nil {
				t.Fatalf("expand multiline editor: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if !pv.compFocus.composerExpanded || pv.composerH <= collapsedH+30 {
				t.Fatalf("expected expanded multiline editor to grow composerH (%.1f -> %.1f), expanded=%v", collapsedH, pv.composerH, pv.compFocus.composerExpanded)
			}
			if !pv.compFocus.composerFocused {
				t.Fatal("expanding multiline editor should preserve composer focus")
			}
			if err := tt.Click(tx.AgentComposerCollapseInput()); err != nil {
				t.Fatalf("collapse multiline editor: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if pv.compFocus.composerExpanded {
				t.Fatal("expected multiline editor collapsed after toggle")
			}

			// 6. Scroll up mid-stream unpins TrackScroll, shows live-streaming Jump-to-Latest pill, and tapping re-pins without wiping draft.
			pv.creating.pinnedBottom = false
			pv.scroll.Y = max(0, pv.scroll.MaxY-300)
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
			if !pv.creating.pinnedBottom {
				t.Fatal("expected tapping Jump-to-Latest to re-pin timeline to bottom")
			}
			if pv.draft == "" {
				t.Fatal("expected tapping Jump-to-Latest to preserve user draft")
			}

			// 7. iPhone SE (375x667) & iPhone Landscape (852x393) height budgets with IME + queued turns.
			tt.SetSize(375, 667)
			tt.SetInsets(20, 0, 260, 0)
			tt.Frame()
			tt.Frame()
			if pv.scrollAnchor.lastViewportH < 130 {
				t.Fatalf("expected >=130pt streaming viewport on iPhone SE with IME + queue + multiline draft, got %.1f", pv.scrollAnchor.lastViewportH)
			}

			tt.SetSize(852, 393)
			tt.SetInsets(0, 59, 175, 59)
			tt.Frame()
			tt.Frame()
			if pv.scrollAnchor.lastViewportH < 40 {
				t.Fatalf("expected >=40pt streaming viewport in landscape with IME + queue + multiline draft, got %.1f", pv.scrollAnchor.lastViewportH)
			}

			// Dismissing landscape IME must clamp scroll.Y <= scroll.MaxY (no empty void below last turn).
			tt.SetInsets(0, 59, 21, 59)
			tt.Frame()
			tt.Frame()
			if pv.scroll.Y > pv.scroll.MaxY+1 {
				t.Fatalf("expected scroll.Y clamped to MaxY after IME dismiss, got Y=%.1f MaxY=%.1f", pv.scroll.Y, pv.scroll.MaxY)
			}
		})
	}
}

func TestMobile16ProLongScrollSwipeDrag(t *testing.T) {
	drag := func(tt *ui.Tester, x0, y0, x1, y1 float32) {
		tt.FingerDown(x0, y0)
		tt.Frame()
		for i := 1; i <= 8; i++ {
			u := float32(i) / 8
			tt.Advance(20 * time.Millisecond)
			tt.FingerMove(x0+(x1-x0)*u, y0+(y1-y0)*u)
			tt.Frame()
		}
		tt.FingerUp(x1, y1)
		for range 8 {
			tt.Advance(25 * time.Millisecond)
			tt.Frame()
		}
	}

	a, proj, _, blk, _ := seed16ProLongContentApp(t)
	tx := a.msg()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// 1. Mid-screen horizontal drag right in long chat must NOT accidentally pop to Session List or open any drawer.
	drag(tt, 140, 420, 320, 422)
	if a.compactNavA.phoneOnSessionList || a.compactNavA.compactSidebarOpen {
		t.Fatalf("mid-screen horizontal drag right in chat unexpectedly left Thread, onList=%v drawer=%v", a.compactNavA.phoneOnSessionList, a.compactNavA.compactSidebarOpen)
	}

	// 2. Left-edge swipe right pops to standalone 28-session list; diagonal vertical swipes scroll list cleanly.
	drag(tt, 14, 420, 310, 422)
	if !a.compactNavA.phoneOnSessionList || a.compactNavA.compactSidebarOpen {
		t.Fatalf("expected left-edge swipe right to pop to standalone Session List (no drawer), onList=%v drawer=%v", a.compactNavA.phoneOnSessionList, a.compactNavA.compactSidebarOpen)
	}
	drag(tt, 190, 620, 156, 260)
	drag(tt, 190, 620, 158, 240)
	if !a.compactNavA.phoneOnSessionList {
		t.Fatal("diagonal vertical scrolling inside standalone Session List unexpectedly left list")
	}
	if a.agent.sidebarShelves.sidebarListScroll.Y <= 100 {
		t.Fatalf("expected 28-session list to scroll on touch drag, got Y=%.1f MaxY=%.1f",
			a.agent.sidebarShelves.sidebarListScroll.Y, a.agent.sidebarShelves.sidebarListScroll.MaxY)
	}

	// Tap "Kong" brand header scrolls long Session List smoothly back to top.
	if err := tt.Click("Kong"); err != nil {
		t.Fatalf("tap Kong header to scroll session list to top: %v", err)
	}
	tt.Frame()
	if a.agent.sidebarShelves.sidebarListScroll.Y > 1 {
		t.Fatalf("expected tapping Kong brand header to scroll session list back to top, got Y=%.1f", a.agent.sidebarShelves.sidebarListScroll.Y)
	}
	a.compactNavA.phoneOnSessionList = false
	tt.Frame()

	// 3. Model Picker sheet with 16 models: scroll down then back up inside model list must NOT dismiss sheet.
	a.agent.providerStat.daemon.Models = nil
	for i := 1; i <= 16; i++ {
		a.agent.providerStat.daemon.Models = append(a.agent.providerStat.daemon.Models, agentproto.ModelOption{
			ID:               fmt.Sprintf("gpt-5.%d-codex", i),
			Model:            fmt.Sprintf("gpt-5.%d-codex", i),
			DisplayName:      fmt.Sprintf("GPT-5.%d Codex", i),
			SupportedEfforts: []string{"low", "medium", "high"},
		})
	}
	pv := a.agent.ensurePaneView(blk.ID)
	pv.pickerUI.modelPickerOpen = true
	tt.Frame()
	tt.Frame()
	drag(tt, 196, 720, 196, 490)
	drag(tt, 196, 720, 196, 490)
	drag(tt, 196, 540, 196, 760)
	if !pv.pickerUI.modelPickerOpen {
		t.Fatal("scrolling back up mid-list in Model Picker sheet unexpectedly dismissed it")
	}
	pv.pickerUI.modelPickerOpen = false
	tt.Frame()

	// 4. Right Panel with wide code: mid-screen horizontal pan right must NOT pop panel; left-edge swipe MUST pop.
	fpath := filepath.Join(proj.RootPath, "module_01_scroll_controller.go")
	a.openRightPanelSurface(blk.ID, rpKindFile, fpath)
	tt.Frame()
	tt.Frame()
	win := a.ensureLayout().activeWindow()
	rpID := win.FocusedBlockID
	if rpID == "" || rpID == blk.ID {
		t.Fatalf("expected Right Panel focused, got %q", rpID)
	}
	drag(tt, 120, 420, 310, 422)
	if win.FocusedBlockID != rpID {
		t.Fatal("mid-screen horizontal pan right inside Right Panel unexpectedly popped back to primary chat")
	}
	drag(tt, 16, 420, 300, 422)
	if win.FocusedBlockID != blk.ID {
		t.Fatalf("expected left-edge swipe right on Right Panel to pop back to primary %q, got %q", blk.ID, win.FocusedBlockID)
	}

	// 5. Settings long detail page: scroll down, then tap header title to scroll back to top.
	a.openSettings()
	tt.Frame()
	if err := tt.Click(tx.CatGeneral()); err != nil {
		t.Fatalf("open General settings: %v", err)
	}
	a.settings.navigateSubpage("shortcuts")
	tt.Frame()
	drag(tt, 196, 680, 196, 240)
	drag(tt, 196, 680, 196, 240)
	if a.settings.detailScroll.Y <= 100 {
		t.Fatalf("expected Shortcuts settings to scroll down, got Y=%.1f MaxY=%.1f", a.settings.detailScroll.Y, a.settings.detailScroll.MaxY)
	}
	if err := tt.Click(tx.CatShortcuts()); err != nil {
		t.Fatalf("tap Shortcuts title to scroll to top: %v", err)
	}
	tt.Frame()
	if a.settings.detailScroll.Y > 1 {
		t.Fatalf("expected tapping Settings detail title to scroll back to top, got Y=%.1f", a.settings.detailScroll.Y)
	}
	a.settings.inWindowOpen = false
}

func TestMobileHeaderButtonProportionsAndMargins(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}

	// Exact iPhone Pro Max dimensions from TestFlight feedback (440x956pt, SafeTop=62, SafeBottom=34, zh-Hans Dark).
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.openSettings()
	tx := a.msg()
	tt := ui.NewTesterWith(a.view, 440, 956, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetScale(2)
	tt.SetInsets(62, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	doneBtn, ok := tt.AccessByRole(ui.RoleButton, tx.SettingsDone())
	if !ok {
		t.Fatalf("expected Settings Done button %q", tx.SettingsDone())
	}
	if doneBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected Settings Done hit height >= %dpt, got %.1fpt", kit.MinTouchTarget, doneBtn.Bounds.H)
	}
	// Header is 54pt tall starting at SafeTop=62, so a 44pt centered hit button
	// starts at 62+5=67 and leaves 5pt clear above the 0.5pt hairline at y=116
	// (while its visible 32pt capsule leaves 11pt top and 11pt bottom).
	const safeTop = float32(62)
	const expectedHeaderH = float32(54)
	if topGap := doneBtn.Bounds.Y - safeTop; topGap < 4 || topGap > 7 {
		t.Fatalf("expected balanced top inset for Done button inside 54pt header, got Y=%.1f (topGap=%.1f)", doneBtn.Bounds.Y, topGap)
	}
	if botGap := (safeTop + expectedHeaderH) - (doneBtn.Bounds.Y + doneBtn.Bounds.H); botGap < 4 || botGap > 7 {
		t.Fatalf("expected balanced bottom clearance above hairline for Done button, got bottomGap=%.1f", botGap)
	}
	if rightMargin := 440 - (doneBtn.Bounds.X + doneBtn.Bounds.W); rightMargin < 15 || rightMargin > 17 {
		t.Fatalf("expected Done button aligned to 16pt right rail, got rightMargin=%.1f (bounds=%+v)", rightMargin, doneBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "mobile_settings_categories_zh_dark", tt)

	// Navigate into General detail subpage and verify both Back and Done buttons.
	if err := tt.Click(tx.CatGeneral()); err != nil {
		t.Fatalf("open General settings: %v", err)
	}
	tt.Frame()
	tt.Frame()
	backBtn, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack())
	if !ok || backBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected >=44pt Settings detail back button, got ok=%v bounds=%+v", ok, backBtn.Bounds)
	}
	doneDetail, ok := tt.AccessByRole(ui.RoleButton, tx.SettingsDone())
	if !ok || doneDetail.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected >=44pt Settings detail Done button, got ok=%v bounds=%+v", ok, doneDetail.Bounds)
	}
	if backBtn.Bounds.X+backBtn.Bounds.W >= doneDetail.Bounds.X {
		t.Fatalf("Settings detail Back and Done buttons overlap: back=%+v done=%+v", backBtn.Bounds, doneDetail.Bounds)
	}
	saveMobileRenderPNG(t, dir, "mobile_settings_detail_zh_dark", tt)

	// Verify English light mode at 390x844 as well.
	aLight, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	aLight.prefs.Interface.Language = "en"
	aLight.prefs.Interface.Scheme = 1
	aLight.openSettings()
	ttLight := ui.NewTesterWith(aLight.view, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	ttLight.SetScale(2)
	ttLight.SetInsets(59, 0, 34, 0)
	ttLight.Frame()
	ttLight.Frame()
	saveMobileRenderPNG(t, dir, "mobile_settings_categories_en_light", ttLight)

	// Verify Usage mobile topbar controls & margins.
	a.settings.inWindowOpen = false
	a.usage.open = true
	tt.Frame()
	tt.Frame()
	for _, label := range []string{tx.UsageClose(), tx.UsageRefresh()} {
		btn, found := tt.AccessByRole(ui.RoleButton, label)
		if !found || btn.Bounds.H < kit.MinTouchTarget {
			t.Fatalf("expected >=44pt Usage topbar button %q, got found=%v bounds=%+v", label, found, btn.Bounds)
		}
	}
	saveMobileRenderPNG(t, dir, "mobile_usage_zh_dark", tt)

	// Verify Onboarding mobile topbar controls & margins.
	a.usage.open = false
	a.reopenOnboarding()
	tt.Frame()
	tt.Frame()
	skipLabel := tx.OnboardingSkip()
	if a.subsystems.onboarding.replay {
		skipLabel = tx.OnboardingClose()
	}
	skipBtn, ok := tt.AccessByRole(ui.RoleButton, skipLabel)
	if !ok || skipBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected >=44pt Onboarding topbar button %q, got ok=%v bounds=%+v", skipLabel, ok, skipBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "mobile_onboarding_zh_dark", tt)
}
