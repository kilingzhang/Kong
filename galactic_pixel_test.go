package main

import (
	chat "kong/internal/ui/chat"
	"encoding/json"
	"image"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	settingsui "kong/internal/ui/settings"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

func regionDiffCount(a, b image.Image, r image.Rectangle) int {
	if a == nil || b == nil {
		return -1
	}
	ab := a.Bounds().Intersect(b.Bounds()).Intersect(r)
	diffs := 0
	for y := ab.Min.Y; y < ab.Max.Y; y++ {
		for x := ab.Min.X; x < ab.Max.X; x++ {
			if a.At(x, y) != b.At(x, y) {
				diffs++
			}
		}
	}
	return diffs
}

func TestGalacticPixelDefaultThemesAndAccents(t *testing.T) {
	defs := prefs.DefaultThemePreferences()
	if defs.DarkID != "obsidian-dusk" || defs.LightID != "starlight-mist" {
		t.Fatalf("unexpected default theme pair: %+v", defs)
	}

	themes, err := bundledThemes()
	if err != nil {
		t.Fatal(err)
	}
	if len(themes) < 4 || themes[0].ID != "starlight-mist" || themes[1].ID != "obsidian-dusk" {
		t.Fatalf("expected Starlight Mist / Obsidian Dusk first in bundledThemes, got [%s, %s]", themes[0].ID, themes[1].ID)
	}
	if themes[0].Name != "Starlight Mist" || themes[1].Name != "Obsidian Dusk" {
		t.Fatalf("unexpected default theme names: [%q, %q]", themes[0].Name, themes[1].Name)
	}
	for _, theme := range themes {
		lower := strings.ToLower(theme.Name)
		if strings.Contains(lower, "pixel") || strings.Contains(lower, "galactic") {
			t.Fatalf("bundled theme %q (%s) must use pure color-palette naming without Pixel or Galactic", theme.Name, theme.ID)
		}
	}

	// Legacy galactic-pixel-* theme IDs normalize cleanly to Starlight Mist / Obsidian Dusk.
	if prefs.NormalizeThemeID("galactic-pixel-light") != "starlight-mist" || prefs.NormalizeThemeID("galactic-pixel-dark") != "obsidian-dusk" {
		t.Fatalf("legacy theme ID normalization failed")
	}
	a := newApp()
	a.prefs.Themes.LightID = "galactic-pixel-light"
	a.prefs.Themes.DarkID = "galactic-pixel-dark"
	if got := settingsui.SelectedThemeID(a.prefs.Themes, false); got != "starlight-mist" {
		t.Fatalf("SelectedThemeID(light) with legacy pref = %q, want starlight-mist", got)
	}
	if got := settingsui.SelectedThemeID(a.prefs.Themes, true); got != "obsidian-dusk" {
		t.Fatalf("SelectedThemeID(dark) with legacy pref = %q, want obsidian-dusk", got)
	}
	if lt, ok := a.findTheme("galactic-pixel-light"); !ok || lt.ID != "starlight-mist" {
		t.Fatalf("findTheme(galactic-pixel-light) = (%q, %v), want (starlight-mist, true)", lt.ID, ok)
	}
	if dt, ok := a.findTheme("galactic-pixel-dark"); !ok || dt.ID != "obsidian-dusk" {
		t.Fatalf("findTheme(galactic-pixel-dark) = (%q, %v), want (obsidian-dusk, true)", dt.ID, ok)
	}
	a.prefs.Themes = prefs.DefaultThemePreferences()

	if _, ok := a.findTheme("warm-clay-light"); !ok {
		t.Fatal("warm-clay-light should remain available in bundled themes")
	}
	if _, ok := a.findTheme("warm-clay-dark"); !ok {
		t.Fatal("warm-clay-dark should remain available in bundled themes")
	}

	for _, dark := range []bool{false, true} {
		p := a.themePalette(dark, kit.Colors(dark))
		primary, secondary, tertiary := kit.PixelAccents(dark, p)
		if primary.R <= primary.B {
			t.Fatalf("dark=%v expected default primary coral R > B, got %+v", dark, primary)
		}
		if secondary.B <= secondary.G {
			t.Fatalf("dark=%v expected default pixel secondary B > G, got %+v", dark, secondary)
		}
		if tertiary.B < tertiary.R {
			t.Fatalf("dark=%v expected default pixel tertiary B >= R, got %+v", dark, tertiary)
		}
	}
}

func TestPixelFrameworkDynamicThemePalette(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	_, snap, err := h.svc.AddProject("Pixel-Dynamic-Themes", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	gm, ok := a.findTheme("deep-signal")
	if !ok {
		t.Fatal("deep-signal theme missing from bundled catalog")
	}
	ca, ok := a.findTheme("copper-dusk")
	if !ok {
		t.Fatal("copper-dusk theme missing from bundled catalog")
	}

	lightP0 := a.themePalette(false, kit.Colors(false))
	darkP0 := a.themePalette(true, kit.Colors(true))
	l0a, l0b, l0c := kit.PixelAccents(false, lightP0)
	d0a, d0b, d0c := kit.PixelAccents(true, darkP0)

	a.selectTheme(gm)
	a.selectTheme(ca)

	lightP1 := a.themePalette(false, kit.Colors(false))
	darkP1 := a.themePalette(true, kit.Colors(true))
	l1a, l1b, l1c := kit.PixelAccents(false, lightP1)
	d1a, d1b, d1c := kit.PixelAccents(true, darkP1)
	if l1a == l0a || l1b == l0b || l1c == l0c {
		t.Fatalf("expected Deep Signal to re-color light pixelAccents: default=(%v,%v,%v) switched=(%v,%v,%v)", l0a, l0b, l0c, l1a, l1b, l1c)
	}
	if d1a == d0a || d1b == d0b || d1c == d0c {
		t.Fatalf("expected Copper Dusk to re-color dark pixelAccents: default=(%v,%v,%v) switched=(%v,%v,%v)", d0a, d0b, d0c, d1a, d1b, d1c)
	}

	// Render pixel backdrop + Kong mark + planet badge under default vs alternate themes.
	renderPair := func(dark bool, pal kit.Palette) image.Image {
		pt := testpreview.NewTester(t, func(c *ui.Context) {
			ui.Box(c).Size(120, 120).Children(func() {
				kit.RenderPixelChoiceBackdrop(c, dark, pal)
				ui.Row(c).Padding(16).Gap(10).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelKongMark(c, 48, dark, pal, false, true)
					kit.RenderPixelPlanetBadge(c, 36, dark, pal)
				})
			})
		}, 120, 120)
		pt.SetDark(dark)
		pt.Frame()
		return pt.Image()
	}
	if diff := imageDiffCount(renderPair(false, lightP0), renderPair(false, lightP1)); diff <= 200 {
		t.Fatalf("expected light theme switch (Starlight Mist -> Deep Signal) to re-color pixel sprites and choice backdrop, diff=%d", diff)
	}
	if diff := imageDiffCount(renderPair(true, darkP0), renderPair(true, darkP1)); diff <= 200 {
		t.Fatalf("expected dark theme switch (Obsidian Dusk -> Copper Dusk) to re-color pixel sprites and choice backdrop, diff=%d", diff)
	}

	// Verify Draft cosmos canvas dynamically re-colors when switching Dark theme Obsidian Dusk -> Copper Dusk.
	od, ok := a.findTheme("obsidian-dusk")
	if !ok {
		t.Fatal("obsidian-dusk theme missing")
	}
	sm, ok := a.findTheme("starlight-mist")
	if !ok {
		t.Fatal("starlight-mist theme missing")
	}
	a.selectTheme(od)
	a.selectTheme(sm)
	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()
	cosmosRect := image.Rect(360, 140, 920, 440)
	cosmosDefault := tt.Image()

	a.selectTheme(ca)
	tt.Frame()
	cosmosAmber := tt.Image()
	if diff := regionDiffCount(cosmosDefault, cosmosAmber, cosmosRect); diff <= 100 {
		t.Fatalf("expected Draft cosmos canvas to dynamically re-color from Obsidian Dusk to Copper Dusk, diff=%d", diff)
	}

	// Verify Settings -> Appearance procedural previews re-color on theme switch.
	a.selectTheme(od)
	st := testpreview.NewTester(t, a.settingsView, 893, 572)
	st.SetDark(true)
	st.Frame()
	click(t, st, "Appearance")
	st.Frame()
	ifaceDefault := st.Image()

	a.selectTheme(ca)
	st.Frame()
	ifaceAmber := st.Image()
	if diff := imageDiffCount(ifaceDefault, ifaceAmber); diff <= 200 {
		t.Fatalf("expected Settings -> Appearance procedural previews to re-color on theme switch, diff=%d", diff)
	}
}

func TestGalacticPixelCosmosSquareTilesAndMoonlet(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.chatCtrl().State.CosmosSeedOverride = 42
	a.setTestAgentService(h.svc)
	_, snap, err := h.svc.AddProject("Cosmos-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	// Verify sapphire moonlet / star belt hues inside central cosmos viewport.
	img0 := tt.Image()
	cosmosRect := image.Rect(360, 140, 920, 440)
	sapphirePixels := 0
	for y := cosmosRect.Min.Y; y < cosmosRect.Max.Y; y++ {
		for x := cosmosRect.Min.X; x < cosmosRect.Max.X; x++ {
			c := img0.RGBAAt(x, y)
			if int(c.B) > int(c.R)+25 && c.B > 130 {
				sapphirePixels++
			}
		}
	}
	if sapphirePixels < 8 {
		t.Fatalf("expected restored sapphire moonlet / stars in Obsidian Dusk cosmos, found %d sapphire pixels", sapphirePixels)
	}

	// Dynamic cosmos advances cleanly when motion is enabled.
	for range 4 {
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
	}
	img1 := tt.Image()
	if diff := regionDiffCount(img0, img1, cosmosRect); diff <= 20 {
		t.Fatalf("expected square-pixel cosmos to animate over 240ms, diff=%d", diff)
	}

	// MotionOff disables idle cosmos animation.
	a.motion = int(kit.MotionOff)
	tt.Frame()
	off0 := tt.Image()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	off1 := tt.Image()
	if diff := imageDiffCount(off0, off1); diff != 0 {
		t.Fatalf("expected zero pixel diff under MotionOff, got %d", diff)
	}

	// OS ReduceMotion also keeps cosmos strictly static even under Snappy.
	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	rm0 := tt.Image()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	rm1 := tt.Image()
	if diff := imageDiffCount(rm0, rm1); diff != 0 {
		t.Fatalf("expected zero pixel diff under ReduceMotion, got %d", diff)
	}
}

func TestGalacticPixelSpritesMotionAndTurnGlint(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Sprites-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sRun, snap, err := h.svc.CreateSession(proj.ID, "Orbit Run", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().SetAgentSessionStatus(sRun.ID, "running", "")

	sv := a.chatCtrl().State.EnsureSessionView(sRun.ID)
	sv.Hydration.Hydrated = true
	sv.ActiveTurnID = "t1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Run build"},
		{ID: "cmd1", TurnID: "t1", Kind: "command", Completed: false, Status: "running", Command: "go test ./..."},
	}
	sv.ContentSeq++
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	a.chatCtrl().BindActivePaneToSession(sRun.ID)

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	if !sv.Disclosures.TraceWasRunning["t1"] {
		t.Fatal("expected traceWasRunning[\"t1\"] recorded while trace item is running")
	}

	// Orbital spinner + pulsing sidebar Kong mark advance across 95ms.
	run0 := tt.Image()
	tt.Advance(95 * time.Millisecond)
	tt.Frame()
	run1 := tt.Image()
	if diff := imageDiffCount(run0, run1); diff == 0 {
		t.Fatal("expected sidebar orbital spinner and Kong mark to animate across 95ms")
	}

	// MotionOff + ReduceMotion render static constellation cross with zero animation diffs.
	a.motion = int(kit.MotionOff)
	tt.Frame()
	m0 := tt.Image()
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(m0, tt.Image()); diff != 0 {
		t.Fatalf("expected zero spinner/brand animation diffs under MotionOff, got %d", diff)
	}

	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	r0 := tt.Image()
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(r0, tt.Image()); diff != 0 {
		t.Fatalf("expected zero spinner/brand animation diffs under ReduceMotion, got %d", diff)
	}

	// Under ReduceMotion/MotionOff, completing a trace must NOT trigger turn glint.
	sv.ActiveTurnID = ""
	sv.Items[1].Completed = true
	sv.Items[1].Status = "completed"
	sv.Items[1].DurationMs = 850
	sv.Items[1].Actions = []agentproto.CommandActionMeta{{Kind: "read", Path: "pixel_sprites.go"}}
	sv.ContentSeq++
	a.chatCtrl().SetAgentSessionStatus(sRun.ID, "idle", "")
	tt.Frame()
	if len(sv.Disclosures.TraceCompletedAt) != 0 {
		t.Fatalf("expected zero turn glint under ReduceMotion, got %+v", sv.Disclosures.TraceCompletedAt)
	}

	// Reset and verify one-shot 240ms turn-complete glint under Snappy motion.
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	sv.ActiveTurnID = "t2"
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Text: "Verify glint"},
		&chat.AgentRenderItem{ID: "cmd2", TurnID: "t2", Kind: "command", Completed: false, Status: "running", Command: "go vet ."},
	)
	sv.ContentSeq++
	tt.Frame()

	sv.ActiveTurnID = ""
	sv.Items[3].Completed = true
	sv.Items[3].Status = "completed"
	sv.Items[3].DurationMs = 420
	sv.Items[3].Actions = []agentproto.CommandActionMeta{{Kind: "read", Path: "codex_ui.go"}}
	sv.ContentSeq++
	tt.Frame()

	if _, ok := sv.Disclosures.TraceCompletedAt["t2"]; !ok {
		t.Fatal("expected traceCompletedAt[\"t2\"] recorded for one-shot 240ms glint")
	}
	glint0 := tt.Image()
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	glint1 := tt.Image()
	if diff := regionDiffCount(glint0, glint1, image.Rect(280, 60, 1080, 620)); diff == 0 {
		t.Fatal("expected active 240ms turn-complete glint to animate across 90ms")
	}

	// Settle completely after 240ms.
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if len(sv.Disclosures.TraceCompletedAt) != 0 {
		t.Fatalf("expected turn glint to clear after 240ms, got %+v", sv.Disclosures.TraceCompletedAt)
	}
}

func TestGalacticPixelComposerSendSparksAndPopover(t *testing.T) {
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request",
				"cwd":            h.repoDir,
				"thread":         mockThreadPayload("thr-gp", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-gp", "status": "completed", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	}

	proj, _, err := h.svc.AddProject("Spark-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Spark Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Hello Kong"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Ready."},
	}
	sv.ContentSeq++
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	// Open Model·Effort popover and verify entrance state + instant ⌘K Quick Palette.
	click(t, tt, "Default Model · Medium")
	if pv.PickerUI.ModelPickerOpenedAt.IsZero() {
		t.Fatal("expected modelPickerOpenedAt stamped when opening Model·Effort popover")
	}
	pop0 := tt.Image()
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	pop1 := tt.Image()
	if diff := imageDiffCount(pop0, pop1); diff == 0 {
		t.Fatal("expected Model·Effort popover entrance animation to progress over 60ms")
	}
	tt.Advance(140 * time.Millisecond)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	if !tt.HasText(a.msg().PaletteTitle()) {
		t.Fatal("expected ⌘K Quick Palette to open instantaneously in 1 frame")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Trigger composer Send spark burst (<200ms) and verify crisp square-pixel particles + clean settle.
	pv.Draft = "launch pixel spark"
	tt.Frame()
	click(t, tt, a.msg().AgentSend())
	if pv.LastSendAt.IsZero() {
		t.Fatal("expected lastSendAt stamped on Send")
	}
	sendArea := image.Rect(700, 520, 1080, 740)
	tt.Advance(30 * time.Millisecond)
	tt.Frame()
	s0 := tt.Image()
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	s1 := tt.Image()
	if diff := regionDiffCount(s0, s1, sendArea); diff == 0 {
		t.Fatal("expected composer Send pixel spark burst to animate across 30..110ms")
	}
	tt.Advance(140 * time.Millisecond)
	tt.Frame()
	if !pv.LastSendAt.IsZero() {
		t.Fatalf("expected composer Send spark burst to finish by 250ms, lastSendAt=%v", pv.LastSendAt)
	}

	// Verify MotionOff skips Send spark burst completely.
	a.motion = int(kit.MotionOff)
	pv.Draft = "static send"
	tt.Frame()
	click(t, tt, a.msg().AgentSend())
	if !pv.LastSendAt.IsZero() {
		t.Fatal("expected MotionOff Send to skip lastSendAt timer")
	}
}

func TestGalacticPixelNotificationsAndInterfacePreviews(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Toast-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Settled Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Verify settled toast animation."},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 200, Text: "Done."},
	}
	sv.ContentSeq++
	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	// Toast notification enters over 180ms with status pixel sprite and dismisses cleanly.
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:      "gp-toast",
		Title:   "Deploy Ready",
		Body:    "All checks passed",
		Status:  "done",
		Persist: true,
	})
	tt.Frame()
	if !tt.HasText("Deploy Ready") || !tt.HasText("All checks passed") {
		t.Fatal("expected notification overlay title and body")
	}
	t0 := tt.Image()
	tt.Advance(70 * time.Millisecond)
	tt.Frame()
	t1 := tt.Image()
	if diff := imageDiffCount(t0, t1); diff == 0 {
		t.Fatal("expected notification toast entrance animation over 70ms")
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	settled0 := tt.Image()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(settled0, tt.Image()); diff != 0 {
		t.Fatalf("expected settled toast to produce zero frame diffs after 220ms, diff=%d", diff)
	}

	click(t, tt, a.msg().NotifDismiss())
	tt.Frame()
	if a.shell().Notices.Toast != nil || tt.HasText("Deploy Ready") {
		t.Fatal("expected compact NotifDismiss button to clear toast")
	}

	// Under ReduceMotion, notification toast appears settled on frame 0 with zero animation diffs.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:      "gp-toast-rm",
		Title:   "Build Finished",
		Body:    "Static banner",
		Status:  "error",
		Persist: true,
	})
	tt.Frame()
	rm0 := tt.Image()
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(rm0, tt.Image()); diff != 0 {
		t.Fatalf("expected zero toast animation diff under ReduceMotion, got %d", diff)
	}

	// Verify Settings Appearance procedural previews & Themes catalog + bilingual search keywords.
	st760 := testpreview.NewTester(t, a.settingsView, 760, 572)
	st760.SetDark(true)
	st760.Frame()
	click(t, st760, "Appearance")
	a.settings.NavigateSubpage("appearance_advanced")
	st760.Frame()
	st760.Scroll(500, 300, 0, 1500)
	st760.Advance(500 * time.Millisecond)
	st760.Frame()
	snappyRect, okSnappy := st760.Find(a.msg().MotionSnappy())
	naturalRect, okNatural := st760.Find(a.msg().MotionNatural())
	if !okSnappy || snappyRect.W < 64 || !okNatural || naturalRect.W < 64 {
		t.Fatalf("expected English Animation style segments >= 64px wide at 760px Settings width: snappy=(%v,%+v) natural=(%v,%+v)", okSnappy, snappyRect, okNatural, naturalRect)
	}
	if naturalRect.X+naturalRect.W > 740 {
		t.Fatalf("expected Animation style segments to fit comfortably inside 760px Settings window, natural=%+v", naturalRect)
	}

	st := testpreview.NewTester(t, a.settingsView, 893, 572)
	st.SetDark(true)
	st.Frame()
	click(t, st, "Appearance")
	st.Frame()
	if !st.HasText(a.msg().SchemeAuto()) {
		t.Fatal("expected Scheme procedural preview choices in Settings -> Appearance")
	}

	for range 8 {
		if st.HasText("Obsidian Dusk") && st.HasText("Warm Clay Dark") {
			break
		}
		st.Scroll(500, 300, 0, 400)
		st.Frame()
	}
	if !st.HasText("Obsidian Dusk") || !st.HasText("Warm Clay Dark") {
		t.Fatalf("expected Obsidian Dusk and Warm Clay themes in Settings -> Appearance, texts=%v", st.Texts())
	}
	if st.HasText("Galactic Pixel Dark") || st.HasText("Galactic Pixel Light") {
		t.Fatalf("expected no Galactic Pixel theme names in Settings -> Appearance, texts=%v", st.Texts())
	}
	a.settings.NavigateSubpage("appearance_advanced")
	st.Frame()
	if !st.HasText(a.msg().MaterialGlass()) {
		t.Fatal("expected Material procedural preview choices in Settings -> Appearance -> Advanced")
	}

	a.settings.Nav.Query = "obsidian dusk"
	st.Frame()
	if !st.HasText(a.msg().CatAppearance()) {
		t.Fatal("expected English search 'obsidian dusk' to match Appearance")
	}

	a.settings.Nav.Query = "pixel"
	st.Frame()
	if !st.HasText(a.msg().CatGeneral()) && !st.HasText(a.msg().CatAppearance()) {
		t.Fatal("expected English search 'pixel' to match General/Appearance")
	}

	a.setLanguage("zh-Hans")
	a.settings.Nav.Query = "黑曜"
	st.Frame()
	if !st.HasText(a.msg().CatAppearance()) {
		t.Fatal("expected Chinese search '黑曜' to match Appearance")
	}

	a.settings.Nav.Query = "像素"
	st.Frame()
	if !st.HasText(a.msg().CatGeneral()) && !st.HasText(a.msg().CatAppearance()) {
		t.Fatal("expected Chinese search '像素' to match General/Appearance")
	}
}

func TestGalacticPixelRenderSnapshots(t *testing.T) {
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(tt *testpreview.Tester, name string) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(renderDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	h := newAgentTestHarness(t, nil)
	if err := os.MkdirAll(filepath.Join(h.repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(h.repoDir, ".git", "HEAD"), []byte("ref: refs/heads/feat/pixel-framework\n"), 0o644)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	}

	proj, _, err := h.svc.AddProject("Kong-Pixel", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sRun, _, err := h.svc.CreateSession(proj.ID, "Orbit Pixel Spinner", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sDone, snap, err := h.svc.CreateSession(proj.ID, "Nebula Surface Pass", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().SetAgentSessionStatus(sRun.ID, "running", "")

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Advance(200 * time.Millisecond)
	save(tt, "gp-01-draft-dark-cosmos.png")

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Advance(120 * time.Millisecond)
	save(tt, "gp-02-draft-light-cosmos.png")

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sDone.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sDone.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Audit pixel surface contrast, orbital spinner, and toast sprite."},
		{ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", DurationMs: 420, Command: "go vet .", Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: "pixel_sprites.go"}}},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 900, Text: "Verified Obsidian Dusk `#10131E` and Starlight Mist `#F6F7FB` canvases with crisp square-pixel sprites."},
	}
	sv.ContentSeq++
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:     "snap-toast",
		Title:  "Verification Passed",
		Body:   "Pixel framework checks green",
		Status: "done",
	})
	tt.Advance(220 * time.Millisecond)
	save(tt, "gp-03-active-trace-toast-dark.png")

	st := testpreview.NewTester(t, a.settingsView, 893, 572)
	st.SetDark(true)
	st.Frame()
	click(t, st, "Appearance")
	save(st, "gp-04-settings-interface-dark.png")

	st760 := testpreview.NewTester(t, a.settingsView, 760, 572)
	st760.SetDark(true)
	st760.Frame()
	click(t, st760, "Appearance")
	a.settings.NavigateSubpage("appearance_advanced")
	st760.Frame()
	st760.Scroll(500, 300, 0, 1500)
	st760.Advance(500 * time.Millisecond)
	save(st760, "gp-04b-settings-interface-animation-dark.png")

	st.SetDark(false)
	for range 8 {
		if st.HasText(a.msg().ThemesSelectLabel("Obsidian Dusk")) {
			break
		}
		st.Scroll(500, 300, 0, 400)
		st.Frame()
	}
	save(st, "gp-05-settings-themes-light.png")

	ob := newApp()
	ob.prefs.Interface.Language = "en"
	ob.prefs.Interface.Scheme = 2
	ob.shell().StartOnboarding(false)
	obt := newTester(t, ob)
	obt.SetDark(true)
	obt.Advance(300 * time.Millisecond)
	save(obt, "gp-06-onboarding-dark.png")
}

func TestDesignComplianceAlignmentAndEffortThemeCoupling(t *testing.T) {
	if settingsui.SidebarWidth != 212 {
		t.Fatalf("expected settingsui.SidebarWidth=212 matching DESIGN.md golden-third ratio, got %.1f", settingsui.SidebarWidth)
	}

	// 1. projectBadgeColors dynamically derives muted/bright badge pairs per theme.
	a := newApp()
	a.prefs.Interface.Language = "en"
	pObsidian := a.themePalette(true, kit.Colors(true))
	a.prefs.Themes.DarkID = "copper-dusk"
	pAmber := a.themePalette(true, kit.Colors(true))
	bgObs, fgObs := kit.ProjectBadgeColors(true, pObsidian, "Kong")
	bgAmb, fgAmb := kit.ProjectBadgeColors(true, pAmber, "Kong")
	if bgObs == bgAmb && fgObs == fgAmb {
		t.Fatalf("expected projectBadgeColors to adapt between obsidian-dusk and copper-dusk: %v/%v", bgObs, fgObs)
	}

	// 2. Animation Style: Off snaps a.segmented and settingsSwitch in 1 frame with zero follow-up diffs.
	a = newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	st := testpreview.NewTester(t, a.settingsView, 893, 572)
	st.SetDark(true)
	st.Frame()
	click(t, st, "Appearance")
	st.Frame()
	click(t, st, "Dark")
	st.Frame()
	imgAfterClick := st.Image()
	st.Advance(40 * time.Millisecond)
	st.Frame()
	if diff := imageDiffCount(imgAfterClick, st.Image()); diff != 0 {
		t.Fatalf("expected Animation Style: Off to snap segmented choice in 1 frame (diff=%d)", diff)
	}

	// Toggle switch under Animation Style: Off -> 0 diffs after first settled frame.
	click(t, st, "General")
	st.Frame()
	click(t, st, a.msg().NotifShowSystem())
	st.Frame()
	swImg := st.Image()
	st.Advance(40 * time.Millisecond)
	st.Frame()
	if diff := imageDiffCount(swImg, st.Image()); diff != 0 {
		t.Fatalf("expected Animation Style: Off to snap settingsSwitch in 1 frame (diff=%d)", diff)
	}

	// 3. Effort Slider top-stop HD-2D bloom & theme re-coloring (Obsidian Dusk -> Copper Dusk).
	h := newAgentTestHarness(t, nil)
	ea := newApp()
	ea.prefs.Interface.Language = "en"
	ea.motion = int(kit.MotionOff)
	ea.setTestAgentService(h.svc)
	ea.chatCtrl().State.ProviderStat.DaemonLoaded = true
	ea.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high", "xhigh"}},
		},
	}
	proj, _, err := h.svc.AddProject("EffortRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	_, snap, err := h.svc.CreateSession(proj.ID, "Effort Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ea.chatCtrl().ApplyAgentIndex(snap)
	ett := newTester(t, ea)
	ett.SetSize(920, 620)
	ett.SetDark(true)
	ett.SetVibrancy(false)
	ett.Frame()

	// Select top effort stop directly and open Model·Effort popover.
	blk := ea.chatCtrl().PrimaryChatBlockInWindow(ea.wsCtrl().EnsureLayout().ActiveWindow())
	if blk == nil {
		t.Fatal("missing primary chat block")
	}
	pv := ea.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.EffortOverride = "xhigh"
	pv.PickerUI.ModelPickerOpen = true
	ett.Frame()

	sliderInfo, ok := ett.AccessByRole(ui.RoleSlider, ea.msg().AgentEffortGroupLabel())
	if !ok {
		t.Fatal("missing Effort RoleSlider inside Model·Effort popover")
	}
	// Under Animation Style: Off, settled top-stop bloom still renders statically with zero frame diffs.
	sl0 := ett.Image()
	ett.Advance(100 * time.Millisecond)
	ett.Frame()
	sr := image.Rect(int(sliderInfo.Bounds.X)-10, int(sliderInfo.Bounds.Y)-20, int(sliderInfo.Bounds.X+sliderInfo.Bounds.W)+10, int(sliderInfo.Bounds.Y+sliderInfo.Bounds.H)+20)
	if diff := regionDiffCount(sl0, ett.Image(), sr); diff != 0 {
		t.Fatalf("expected static Effort Slider top-stop bloom under Animation Style: Off (diff=%d)", diff)
	}

	// Switch theme to Copper Dusk: Effort Slider bloom & galaxy track must recolor dynamically.
	ea.prefs.Themes.DarkID = "copper-dusk"
	ett.Frame()
	if diff := regionDiffCount(sl0, ett.Image(), sr); diff < 40 {
		t.Fatalf("expected Effort Slider bloom/track colors to adapt to Copper Dusk theme, region diff=%d", diff)
	}
}

func TestHD2DFullOpticalPixelAndOverdriveMode(t *testing.T) {
	// 1. prefs.Preferences persistence & normalize round-trip for motion modes 0..3 (preserving 2 == motionOff, 3 == motionOverdrive).
	prefPath := filepath.Join(t.TempDir(), "prefs.json")
	for _, m := range []int{0, 1, 2, 3} {
		prefs := prefs.Default()
		prefs.Interface.Motion = m
		if err := writePreferences(prefPath, prefs); err != nil {
			t.Fatalf("writePreferences(%d): %v", m, err)
		}
		got, err := readPreferences(prefPath)
		if err != nil {
			t.Fatalf("readPreferences(%d): %v", m, err)
		}
		if got.Interface.Motion != m {
			t.Fatalf("motion %d round-trip mismatch: got %d", m, got.Interface.Motion)
		}
	}
	if int(kit.MotionSnappy) != 0 || int(kit.MotionNatural) != 1 || int(kit.MotionOff) != 2 || int(kit.MotionOverdrive) != 3 {
		t.Fatalf("motion enum mismatch: snappy=%d natural=%d off=%d overdrive=%d", kit.MotionSnappy, kit.MotionNatural, kit.MotionOff, kit.MotionOverdrive)
	}

	// 2. Settings 4-stop Animation style segmented selector (EN & zh-Hans) at 760px & 900px widths.
	sa := newApp()
	sa.prefs.Interface.Language = "en"
	sa.motion = int(kit.MotionSnappy)
	st := testpreview.NewTester(t, sa.settingsView, 760, 572)
	st.SetDark(true)
	st.Frame()
	click(t, st, "Appearance")
	sa.settings.NavigateSubpage("appearance_advanced")
	st.Frame()
	st.Scroll(500, 300, 0, 1500)
	st.Advance(500 * time.Millisecond)
	st.Frame()

	odRect, okOD := st.Find(sa.msg().MotionOverdrive())
	offRect, okOff := st.Find(sa.msg().MotionOff())
	if !okOD || !okOff || odRect.W <= 20 || offRect.W <= 20 {
		t.Fatalf("expected Overdrive and Off segments in Settings -> Appearance -> Advanced, od=(%v,%+v) off=(%v,%+v)", okOD, odRect, okOff, offRect)
	}
	if offRect.X+offRect.W > 745 {
		t.Fatalf("expected 4-segment Animation style to fit cleanly inside 760px Settings window: off=%+v", offRect)
	}
	st.ClickAt(odRect.X+odRect.W*0.5, odRect.Y+odRect.H*0.5)
	st.Frame()
	if sa.motion != int(kit.MotionOverdrive) {
		t.Fatalf("clicking Overdrive expected a.motion=%d, got %d", kit.MotionOverdrive, sa.motion)
	}
	st.ClickAt(offRect.X+offRect.W*0.5, offRect.Y+offRect.H*0.5)
	st.Frame()
	if sa.motion != int(kit.MotionOff) {
		t.Fatalf("clicking Off expected a.motion=%d, got %d", kit.MotionOff, sa.motion)
	}

	// Switch to zh-Hans and set Overdrive for Settings + Updates dithered download bar verification.
	sa.setLanguage("zh-Hans")
	sa.motion = int(kit.MotionOverdrive)
	sa.shell().Updater.Phase = shellui.UpdatePhaseDownloading
	sa.shell().Updater.AvailableVersion = "v2.4.0"
	sa.shell().Updater.ProgressPct = 68
	st.SetSize(900, 717)
	st.Frame()
	if !st.HasText(sa.msg().MotionOverdrive()) || sa.msg().MotionOverdrive() != "超载" {
		t.Fatalf("expected zh-Hans Overdrive segment '超载', texts=%v", st.Texts())
	}
	// Open Updates subpage to verify HD-2D dithered download bar settles cleanly to 0 idle timers.
	sa.settings.Navigate(1)
	sa.settings.NavigateSubpage("updates")
	st.Frame()
	st.Advance(300 * time.Millisecond)
	st.Frame()
	if st.FramePending() {
		t.Fatal("expected Updates subpage with settled download bar to stop requesting frames when idle")
	}

	// Onboarding Step 2 4-segment selector + Welcome HD-2D badge.
	oa := newApp()
	oa.prefs.Interface.Language = "en"
	oa.motion = int(kit.MotionOff)
	oa.shell().StartOnboarding(false)
	ott := newTester(t, oa)
	ott.SetSize(920, 620)
	ott.SetDark(true)
	ott.SetVibrancy(false)
	ott.Frame()
	welcomeOff0 := ott.Image()
	ott.Advance(120 * time.Millisecond)
	ott.Frame()
	if diff := imageDiffCount(welcomeOff0, ott.Image()); diff != 0 {
		t.Fatalf("expected Onboarding Welcome HD-2D badge + fluid to be deterministic with 0 diff under MotionOff (diff=%d)", diff)
	}
	// Go to Step 2 and click Overdrive segment.
	oa.shell().SetOnboardingStep(shellui.OnboardStepAppearance, ott.Now())
	ott.Frame()
	obOD, okObOD := ott.Find(oa.msg().MotionOverdrive())
	if !okObOD || obOD.W <= 20 {
		t.Fatalf("expected Overdrive segment on Onboarding Step 2, got (%v, %+v)", okObOD, obOD)
	}
	ott.ClickAt(obOD.X+obOD.W*0.5, obOD.Y+obOD.H*0.5)
	ott.Frame()
	if oa.motion != int(kit.MotionOverdrive) {
		t.Fatalf("clicking Overdrive on Onboarding expected a.motion=%d, got %d", kit.MotionOverdrive, oa.motion)
	}

	// 3. Composer HD-2D Focus Glow, Send Shockwave Overdrive, Theme Coupling, and Zero-Idle Settle.
	h := newAgentTestHarness(t, nil)
	ca := newApp()
	ca.prefs.Interface.Language = "en"
	ca.motion = int(kit.MotionOverdrive)
	ca.setTestAgentService(h.svc)
	ca.chatCtrl().State.ProviderStat.DaemonLoaded = true
	ca.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high", "xhigh"}},
		},
	}
	proj, _, err := h.svc.AddProject("HD2DRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "HD2D Launch Bay", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ca.chatCtrl().ApplyAgentIndex(snap)
	ctt := newTester(t, ca)
	ctt.SetSize(960, 640)
	ctt.SetDark(true)
	ctt.SetVibrancy(false)
	ctt.Frame()

	blk := ca.chatCtrl().PrimaryChatBlockInWindow(ca.wsCtrl().EnsureLayout().ActiveWindow())
	if blk == nil {
		t.Fatal("missing primary chat block")
	}
	pv := ca.chatCtrl().State.EnsurePaneView(blk.ID)
	sv := ca.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Verify HD-2D optical pixel composer and token bar."},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 420, Text: "Settled session ready for HD-2D verification."},
	}
	sv.ContentSeq++
	ctxLimit := int64(200000)
	sv.TokenUsage = &agentproto.TokenUsageSnapshot{
		ModelContextWindow:  &ctxLimit,
		TotalTokens:         162000,
		InputTokens:         52000,
		CachedInputTokens:   90000,
		OutputTokens:        20000,
		LastTurnTotalTokens: 162000,
	}
	ctt.Frame()
	ctt.Advance(250 * time.Millisecond)
	ctt.Frame()
	if ctt.FramePending() {
		t.Fatal("expected settled completed session to have 0 idle pending frames before interaction")
	}

	inRect, okIn := ctt.Find(ca.msg().AgentComposerPlaceholder())
	if !okIn {
		t.Fatal("missing composer input")
	}
	compRect := image.Rect(max(0, int(inRect.X)-24), max(0, int(inRect.Y)-24), int(inRect.X+inRect.W)+64, int(inRect.Y+inRect.H)+64)

	// Fire Send Shockwave Overdrive while unfocused & confirm it animates then cleanly settles to 0 pending frames.
	pv.LastSendAt = ctt.Now()
	ctt.Frame()
	if !ctt.FramePending() {
		t.Fatal("expected Overdrive Send shockwave to schedule animation frames while active")
	}
	imgBurstStart := ctt.Image()
	ctt.Advance(80 * time.Millisecond)
	ctt.Frame()
	if diff := regionDiffCount(imgBurstStart, ctt.Image(), compRect); diff < 12 {
		t.Fatalf("expected Overdrive Send shockwave burst to render mid-flight pixel changes (diff=%d)", diff)
	}
	ctt.Advance(180 * time.Millisecond)
	ctt.Frame()
	if !pv.LastSendAt.IsZero() {
		t.Fatal("expected pv.lastSendAt to clear after 220ms shockwave settles")
	}
	if ctt.FramePending() {
		t.Fatal("expected Composer Send shockwave to settle with 0 pending frames")
	}

	// Trigger Composer Focus -> crisp optical crystal focus border & corner brackets with 0 animation on corners.
	imgBeforeFocus := ctt.Image()
	ctt.ClickAt(inRect.X+24, inRect.Y+10)
	ctt.Frame()
	compCorner := image.Rect(max(0, int(inRect.X)-15), max(0, int(inRect.Y)-15), int(inRect.X)-2, int(inRect.Y)-4)
	if diff := regionDiffCount(imgBeforeFocus, ctt.Image(), compCorner); diff == 0 {
		t.Fatalf("expected focusing composer to paint optical crystal rim & corner bracket (diff=%d)", diff)
	}
	imgFocusSettled := ctt.Image()
	ctt.Advance(150 * time.Millisecond)
	ctt.Frame()
	if diff := regionDiffCount(imgFocusSettled, ctt.Image(), compCorner); diff != 0 {
		t.Fatalf("expected focused composer optical corner rim to stay static with 0 idle animation (diff=%d)", diff)
	}

	// Theme recoloring check on focused Composer + high-utilization pixel context ring: Obsidian Dusk -> Copper Dusk.
	imgObsidian := ctt.Image()
	ca.prefs.Themes.DarkID = "copper-dusk"
	ctt.Frame()
	if diff := regionDiffCount(imgObsidian, ctt.Image(), compRect); diff < 40 {
		t.Fatalf("expected focused Composer optical crystal rim & theme pixels to adapt to Copper Dusk (diff=%d)", diff)
	}
	ca.prefs.Themes.DarkID = "obsidian-dusk"
	ctt.Frame()

	// 4. Optional KONG_RENDER_DIR HD-2D PNG visual snapshots.
	if renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); renderDir != "" {
		_ = os.MkdirAll(renderDir, 0o755)
		savePNG := func(tt *testpreview.Tester, name string) {
			t.Helper()
			tt.Frame()
			f, err := os.Create(filepath.Join(renderDir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}

		// Onboarding Welcome & Appearance Step 2 HD-2D (Overdrive, Obsidian Dusk).
		oa.motion = int(kit.MotionOverdrive)
		oa.shell().SetOnboardingStep(shellui.OnboardStepWelcome, ott.Now())
		ott.Advance(100 * time.Millisecond)
		savePNG(ott, "hd2d-onboarding-welcome.png")

		oa.shell().SetOnboardingStep(shellui.OnboardStepAppearance, ott.Now())
		ott.Advance(300 * time.Millisecond)
		savePNG(ott, "hd2d-onboarding-step2-en.png")

		// Settings -> Interface Overdrive & Updates download dithered bar.
		st.SetSize(900, 556)
		sa.setLanguage("en")
		sa.settings.Navigate(1)
		sa.settings.NavigateSubpage("updates")
		savePNG(st, "hd2d-settings-updates-dither.png")

		// Active Composer Focused + Context Popover Open + Copper Dusk theme.
		ca.prefs.Themes.DarkID = "obsidian-dusk"
		ctt.ClickAt(inRect.X+24, inRect.Y+10)
		pv.ReqDeck.ContextPopoverOpen = true
		ctt.Frame()
		ctt.Advance(300 * time.Millisecond)
		savePNG(ctt, "hd2d-composer-context-obsidian.png")

		ca.prefs.Themes.DarkID = "copper-dusk"
		savePNG(ctt, "hd2d-composer-context-amber.png")
	}
}

func TestGoldenRatioProportionsAndSplits(t *testing.T) {
	// 1. Canonical φ constants & harmonic relationships.
	if math.Abs(float64(kit.GoldenPhi-(1+kit.GoldenInv))) > 1e-4 {
		t.Fatalf("phi identity broken: phi=%.6f 1+inv=%.6f", kit.GoldenPhi, 1+kit.GoldenInv)
	}
	if math.Abs(float64(kit.GoldenInv+kit.GoldenMinor-1)) > 1e-4 {
		t.Fatalf("golden partition broken: inv=%.6f minor=%.6f", kit.GoldenInv, kit.GoldenMinor)
	}
	if math.Abs(float64(kit.GoldenThird-(2*kit.GoldenInv-1))) > 1e-4 {
		t.Fatalf("golden third broken: third=%.6f", kit.GoldenThird)
	}

	// 2. Fibonacci metrics ladder, φ⁻³ sidebars, and golden window options.
	mc := kit.Metrics(false)
	mf := kit.Metrics(true)
	if mc.SidebarWidth != 288 || mc.WindowRadius != 13 || mc.FloatingRadius != 13 || mc.TabRadius != 8 ||
		mc.ContentInset != 21 || mc.SettingsHeadingTop != 21 || mc.SettingsHeadingGap != 8 {
		t.Fatalf("unexpected compact UIMetrics: %+v", mc)
	}
	if mf.ContentInset != 34 {
		t.Fatalf("expected comfortable ContentInset=34 (Fibonacci), got %.1f", mf.ContentInset)
	}
	if settingsui.SidebarWidth != 212 {
		t.Fatalf("expected settingsui.SidebarWidth=212 (900*phi^-3), got %.1f", settingsui.SidebarWidth)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	opts := a.settingsWindowOptions()
	if opts.Width != 900 || opts.Height != 556 || opts.MinWidth != 760 || opts.MinHeight != 470 {
		t.Fatalf("unexpected golden Settings window options: %+v", opts)
	}
	if ratio := float64(opts.Width) / float64(opts.Height); math.Abs(ratio-float64(kit.GoldenPhi)) > 0.01 {
		t.Fatalf("expected Settings aspect ratio near %.3f, got %.4f", kit.GoldenPhi, ratio)
	}

	// 3. Energy scale progression: Natural(0.786) < Snappy(1.0) < Overdrive(1.618), Off(0).
	ttc := testpreview.NewTester(t, a.view, 1360, 840)
	ttc.Frame()
	var scNatural, scSnappy, scOverdrive, scOff float32
	checkScale := func(mode kit.MotionMode) float32 {
		a.motion = int(mode)
		ttc.SetPreferences(ui.Preferences{ReduceMotion: false})
		var got float32
		testCtx := testpreview.NewTester(t, func(c *ui.Context) {
			got = a.hd2dEnergyScale(c)
			ui.Box(c).Size(10, 10)
		}, 100, 100)
		testCtx.Frame()
		return got
	}
	scNatural = checkScale(kit.MotionNatural)
	scSnappy = checkScale(kit.MotionSnappy)
	scOverdrive = checkScale(kit.MotionOverdrive)
	scOff = checkScale(kit.MotionOff)
	if math.Abs(float64(scNatural-0.786)) > 1e-3 || scSnappy != 1.0 || math.Abs(float64(scOverdrive-kit.GoldenPhi)) > 1e-4 || scOff != 0 {
		t.Fatalf("unexpected golden energy scales: natural=%.4f snappy=%.4f overdrive=%.4f off=%.4f", scNatural, scSnappy, scOverdrive, scOff)
	}

	// 4. Settings preview cards follow AspectRatio(goldenPhi) & Themes use 120×74 (≈1.62).
	st := testpreview.NewTester(t, a.settingsView, 900, 556)
	st.SetDark(true)
	st.Frame()
	click(t, st, "Appearance")
	st.Frame()
	darkTile, okDark := st.Find("Dark")
	if !okDark || darkTile.W <= 40 {
		t.Fatalf("missing Dark choice tile in golden Settings: ok=%v rect=%+v", okDark, darkTile)
	}
	for range 8 {
		if rect, ok := st.Find(a.msg().ThemesSelectLabel("Obsidian Dusk")); ok && rect.W > 0 && rect.H >= 70 {
			break
		}
		st.Scroll(500, 300, 0, 200)
		st.Frame()
	}
	if themeTileRect, ok := st.Find(a.msg().ThemesSelectLabel("Obsidian Dusk")); !ok || themeTileRect.W != 120 || themeTileRect.H < 70 {
		t.Fatalf("expected theme swatch column width=120: ok=%v rect=%+v", ok, themeTileRect)
	}

	// 5. Golden splits (Split with Terminal, GoldenSplits pref, shortcut pane.golden_ratio cycle, Floating 0.618×0.618).
	mainApp := newApp()
	mainApp.prefs.Interface.Language = "en"
	tt := testpreview.NewTester(t, mainApp.view, 1360, 840)
	tt.Frame()
	click(t, tt, mainApp.msg().WorkspaceToggleTerminalTooltip())
	tt.Frame()
	win := mainApp.layout.ActiveWindow()
	root := win.Layers[0].Layout
	if math.Abs(float64(root.Percent-kit.GoldenSplitPct)) > 0.05 {
		t.Fatalf("expected Toggle terminal golden ratio %.4f, got %.4f", kit.GoldenSplitPct, root.Percent)
	}

	// Test Settings "Apply 61.8 : 38.2" / shortcut pane.golden_ratio 3-state cycle: 61.8 -> 38.2 -> 50 -> 61.8 relative to focused leaf.
	mainApp2 := newApp()
	mainApp2.prefs.Interface.Language = "en"
	mainApp2.prefs.Interface.GoldenSplits = true
	tt2 := testpreview.NewTester(t, mainApp2.view, 1360, 840)
	tt2.Frame()
	mainApp2.executeShortcut("pane.split.right")
	tt2.Frame()
	w2 := mainApp2.layout.ActiveWindow()
	r2 := w2.Layers[0].Layout
	if math.Abs(float64(r2.Percent-kit.GoldenSplitPct)) > 0.05 {
		t.Fatalf("expected GoldenSplits=true horizontal split percent %.4f, got %.4f", kit.GoldenSplitPct, r2.Percent)
	}
	// Focus is on Second leaf (currently 38.2% = wantMinor):
	// 3-state cycle around focused leaf advances wantMinor -> 50 -> wantMajor (focused 61.8%) -> wantMinor (focused 38.2%).
	if !mainApp2.executeShortcut("pane.golden_ratio") {
		t.Fatal("expected pane.golden_ratio shortcut to succeed")
	}
	if math.Abs(float64(r2.Percent-50)) > 0.05 {
		t.Fatalf("expected first pane.golden_ratio from minor (38.2%% focused) to cycle to 50, got %.4f", r2.Percent)
	}
	// Second press gives Focused leaf 61.8% (First = 38.1966%).
	mainApp2.executeShortcut("pane.golden_ratio")
	wantSecondMajor := float64(100 - kit.GoldenSplitPct)
	if math.Abs(float64(r2.Percent)-wantSecondMajor) > 0.05 {
		t.Fatalf("expected second pane.golden_ratio cycle to give focused leaf 61.8%% (First=%.4f), got %.4f", wantSecondMajor, r2.Percent)
	}
	// Third press cycles Focused leaf back to minority (First = 61.8034%).
	mainApp2.executeShortcut("pane.golden_ratio")
	if math.Abs(float64(r2.Percent-kit.GoldenSplitPct)) > 0.05 {
		t.Fatalf("expected third pane.golden_ratio cycle back to %.4f, got %.4f", kit.GoldenSplitPct, r2.Percent)
	}

	// Floating layer uses goldenInv × goldenInv (0.618 × 0.618).
	mainApp2.executeShortcut("pane.float")
	tt2.Frame()
	if len(w2.Layers) < 2 {
		t.Fatalf("expected floating layer added")
	}
	fl := w2.Layers[len(w2.Layers)-1]
	if math.Abs(float64(fl.Bounds[2]-kit.GoldenInv)) > 0.01 || math.Abs(float64(fl.Bounds[3]-kit.GoldenInv)) > 0.01 {
		t.Fatalf("expected floating layer golden 0.618x0.618, got %+v", fl.Bounds)
	}

	// 6. Optional KONG_RENDER_DIR Golden Ratio snapshots.
	if renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); renderDir != "" {
		_ = os.MkdirAll(renderDir, 0o755)
		savePNG := func(tester *testpreview.Tester, name string) {
			t.Helper()
			tester.Frame()
			f, err := os.Create(filepath.Join(renderDir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tester.Image()); err != nil {
				t.Fatal(err)
			}
		}

		// Settings 900x556 Appearance (1.618 aspect cards, 212pt φ⁻³ sidebar).
		click(t, st, "Appearance")
		st.Frame()
		savePNG(st, "golden-settings-900x556.png")

		// Main 1360x840 split 61.8 : 38.2 (288pt φ⁻³ sidebar).
		savePNG(tt, "golden-main-split-1360x840.png")

		// Onboarding 1360x840 (0.382 : 0.618 vertical balance).
		ob := newApp()
		ob.prefs.Interface.Language = "en"
		ob.prefs.Interface.Scheme = 2
		ob.motion = int(kit.MotionOverdrive)
		ob.shell().StartOnboarding(false)
		ott := testpreview.NewTester(t, ob.view, 1360, 840)
		ott.SetDark(true)
		ott.Advance(200 * time.Millisecond)
		savePNG(ott, "golden-onboarding-1360x840.png")
	}
}
