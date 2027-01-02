package main

import (
	"encoding/json"
	"fmt"
	"image"
	"kong/internal/agentproto"
	"math"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

func TestAgentModelPickerStarStaysClearOfScrollbar(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	models := make([]agentproto.ModelOption, 0, 12)
	for i := 1; i <= 12; i++ {
		models = append(models, agentproto.ModelOption{
			Model:                  fmt.Sprintf("model-%02d", i),
			DisplayName:            fmt.Sprintf("Model %02d", i),
			IsDefault:              i == 1,
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
		})
	}
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models:    models,
	}

	if _, snap, err := h.svc.AddProject("Model Picker", h.repoDir); err != nil {
		t.Fatal(err)
	} else {
		a.chatCtrl().ApplyAgentIndex(snap)
	}

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	click(t, tt, "Default Model · Medium")
	drill, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatal("missing model drill-down button")
	}
	tt.ClickAt(ui.Point{X: drill.Bounds.X + drill.Bounds.W/2, Y: drill.Bounds.Y + drill.Bounds.H/2})
	tt.Frame()
	click(t, tt, a.tx().AgentModelShowMore()+" ›")

	if _, ok := tt.AccessByRole(ui.RoleListItem, "Model 10"); !ok {
		t.Fatalf("expected Model 10 in the expanded list, texts=%v", tt.Texts())
	}
	visibleOpt, ok := tt.AccessByRole(ui.RoleListItem, "Model 02")
	if !ok {
		t.Fatalf("expected visible Model 02 in the expanded list, texts=%v", tt.Texts())
	}
	optMidX := visibleOpt.Bounds.X + visibleOpt.Bounds.W/2
	optMidY := visibleOpt.Bounds.Y + visibleOpt.Bounds.H/2
	var scrollArea ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleScroll &&
			info.Bounds.X <= optMidX && optMidX <= info.Bounds.X+info.Bounds.W &&
			info.Bounds.Y <= optMidY && optMidY <= info.Bounds.Y+info.Bounds.H {
			if scrollArea.Role != ui.RoleScroll || info.Bounds.W < scrollArea.Bounds.W {
				scrollArea = info
			}
		}
	}
	if scrollArea.Role != ui.RoleScroll {
		t.Fatal("missing model list scroll area")
	}
	tt.Scroll(ui.Point{X: scrollArea.Bounds.X + scrollArea.Bounds.W/2, Y: scrollArea.Bounds.Y + scrollArea.Bounds.H/2}, 0, 1000)
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "model-picker-refresh-scrolled")

	lessLbl := "‹ " + a.tx().AgentModelShowLess()
	lessBtn, ok := tt.AccessByRole(ui.RoleButton, lessLbl)
	if !ok {
		t.Fatalf("missing centered show-less label, texts=%v", tt.Texts())
	}
	textCenter, ok := inkCenterX(tt.Image(), lessBtn.Bounds)
	if !ok {
		t.Fatal("missing show-less text pixels")
	}
	listCenter := scrollArea.Bounds.X + scrollArea.Bounds.W/2
	if math.Abs(float64(textCenter-listCenter)) > 0.5 {
		t.Fatalf("show-less label is not horizontally centered: label center %v, list center %v", textCenter, listCenter)
	}

	opt, ok := tt.AccessByRole(ui.RoleListItem, "Model 10")
	if !ok {
		t.Fatalf("expected Model 10 after scrolling to the list end, texts=%v", tt.Texts())
	}
	star, ok := starButtonAtY(tt.AccessAll(), a.tx().AgentModelFavoriteAdd(), opt.Bounds.Y+opt.Bounds.H/2)
	if !ok {
		t.Fatalf("expected a star button aligned with Model 10 at %v", opt.Bounds)
	}
	beforeY := star.Bounds.Y

	// Hover first so the overlay scrollbar is shown, as it is when the
	// pointer reaches the star. The right edge of the star must still take
	// the click rather than page the list.
	tt.MoveTo(ui.Point{X: star.Bounds.X + star.Bounds.W - 2, Y: star.Bounds.Y + star.Bounds.H/2})
	tt.Frame()
	tt.ClickAt(ui.Point{X: star.Bounds.X + star.Bounds.W - 2, Y: star.Bounds.Y + star.Bounds.H/2})
	tt.Frame()

	if !a.isFavoriteModel("model-10") {
		t.Fatalf("expected clicking the star's right edge to favorite Model 10, favorites=%v", a.prefs.Interface.FavoriteModels)
	}
	opt, ok = tt.AccessByRole(ui.RoleListItem, "Model 10")
	if !ok {
		t.Fatalf("expected Model 10 to stay in the list after starring, texts=%v", tt.Texts())
	}
	star, ok = starButtonAtY(tt.AccessAll(), a.tx().AgentModelFavoriteRemove(), opt.Bounds.Y+opt.Bounds.H/2)
	if !ok {
		t.Fatalf("expected the filled star aligned with Model 10 at %v", opt.Bounds)
	}
	if math.Abs(float64(star.Bounds.Y-beforeY)) > 0.5 {
		t.Fatalf("star jumped after the click: y %v -> %v", beforeY, star.Bounds.Y)
	}
}

func TestAgentModelPickerNoMatchesCentered(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.PickerUI.Models.Open = true
	pv.PickerUI.Models.ListOpen = true
	pv.PickerUI.Models.Scope = agentproto.EngineCodex
	pv.PickerUI.Models.Query = "definitely-no-such-model"
	tt.Frame()
	tt.Frame()

	msg := a.tx().AgentModelNoMatches()
	empty, ok := tt.AccessByRole(ui.RoleText, msg)
	if !ok {
		t.Fatalf("missing no-matches message %q, texts=%v", msg, tt.Texts())
	}
	textCenterX := empty.Bounds.X + empty.Bounds.W/2
	textCenterY := empty.Bounds.Y + empty.Bounds.H/2

	var scroll ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleScroll {
			continue
		}
		b := info.Bounds
		if textCenterX < b.X || textCenterX > b.X+b.W || textCenterY < b.Y || textCenterY > b.Y+b.H {
			continue
		}
		if scroll.Role != ui.RoleScroll || b.W*b.H < scroll.Bounds.W*scroll.Bounds.H {
			scroll = info
		}
	}
	if scroll.Role != ui.RoleScroll {
		t.Fatalf("missing model list scroll area containing %q at %+v", msg, empty.Bounds)
	}
	scrollCenterX := scroll.Bounds.X + scroll.Bounds.W/2
	scrollCenterY := scroll.Bounds.Y + scroll.Bounds.H/2
	if math.Abs(float64(textCenterX-scrollCenterX)) > 1.5 || math.Abs(float64(textCenterY-scrollCenterY)) > 1.5 {
		t.Fatalf("no-matches state is not centered: text center (%.1f, %.1f), list center (%.1f, %.1f)",
			textCenterX, textCenterY, scrollCenterX, scrollCenterY)
	}
	saveSchedulingRenderSnapshot(t, tt, "model-picker-no-matches-centered")
}

type pickerEmptyAccessTester interface {
	AccessByRole(role ui.AccessRole, name string) (ui.AccessInfo, bool)
	AccessAll() []ui.AccessInfo
}

type pickerEmptyTarget struct {
	role  ui.AccessRole
	label string
}

func TestAgentModelPickerActionEmptyStatesCentered(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.PickerUI.Models.Open = true
	pv.PickerUI.Models.ListOpen = true
	pv.PickerUI.Models.Query = ""

	t.Run("favorites", func(t *testing.T) {
		pv.PickerUI.Models.Scope = chat.ComposerScopeFavorites
		tt.Frame()
		tt.Frame()
		assertModelPickerEmptyCentered(t, tt,
			pickerEmptyTarget{ui.RoleText, a.tx().AgentModelFavoritesEmpty()},
			pickerEmptyTarget{ui.RoleText, a.tx().ComposerPickerFavSubtitle()},
			pickerEmptyTarget{ui.RoleButton, a.tx().ComposerPickerBrowseCurrentFmt("Codex")},
		)
		saveSchedulingRenderSnapshot(t, tt, "model-picker-empty-favorites-centered")
	})

	t.Run("claude login", func(t *testing.T) {
		a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
			Installed:  true,
			Probed:     true,
			AuthStatus: agentproto.ClaudeAuthStatusUnauthenticated,
		})
		pv.PickerUI.Models.Scope = agentproto.EngineClaude
		tt.Frame()
		tt.Frame()
		assertModelPickerEmptyCentered(t, tt,
			pickerEmptyTarget{ui.RoleText, a.tx().ClaudeStatusAuthRequired()},
			pickerEmptyTarget{ui.RoleButton, a.tx().ClaudeBannerSignInAction()},
			pickerEmptyTarget{ui.RoleButton, a.tx().AgyBannerSettingsAction()},
		)
		saveSchedulingRenderSnapshot(t, tt, "model-picker-empty-claude-login-centered")
	})

	t.Run("antigravity login", func(t *testing.T) {
		a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
			Installed: true,
			Account:   agentproto.AccountStatus{SignedIn: false},
		})
		pv.PickerUI.Models.Scope = agentproto.EngineAntigravity
		tt.Frame()
		tt.Frame()
		assertModelPickerEmptyCentered(t, tt,
			pickerEmptyTarget{ui.RoleText, a.tx().AgyStatusAuthRequired()},
			pickerEmptyTarget{ui.RoleButton, a.tx().AgyBannerSignInAction()},
			pickerEmptyTarget{ui.RoleButton, a.tx().AgyBannerSettingsAction()},
		)
		saveSchedulingRenderSnapshot(t, tt, "model-picker-empty-antigravity-login-centered")
	})
}

func assertModelPickerEmptyCentered(t *testing.T, tt pickerEmptyAccessTester, targets ...pickerEmptyTarget) {
	t.Helper()
	if len(targets) == 0 {
		t.Fatal("missing empty-state targets")
	}
	first, ok := tt.AccessByRole(targets[0].role, targets[0].label)
	if !ok {
		t.Fatalf("missing empty-state element %q", targets[0].label)
	}
	firstCenterX := first.Bounds.X + first.Bounds.W/2
	firstCenterY := first.Bounds.Y + first.Bounds.H/2

	var scroll ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleScroll {
			continue
		}
		b := info.Bounds
		if b.W <= 0 || b.H <= 0 {
			continue
		}
		if firstCenterX < b.X || firstCenterX > b.X+b.W || firstCenterY < b.Y || firstCenterY > b.Y+b.H {
			continue
		}
		if scroll.Role != ui.RoleScroll || b.W*b.H < scroll.Bounds.W*scroll.Bounds.H {
			scroll = info
		}
	}
	if scroll.Role != ui.RoleScroll {
		t.Fatalf("missing model list scroll area containing %q", targets[0].label)
	}

	minX, minY := float32(math.MaxFloat32), float32(math.MaxFloat32)
	maxX, maxY := float32(-math.MaxFloat32), float32(-math.MaxFloat32)
	for _, target := range targets {
		found := false
		for _, info := range tt.AccessAll() {
			if info.Role != target.role || info.Name != target.label || !rectInside(info.Bounds, scroll.Bounds) {
				continue
			}
			minX = min(minX, info.Bounds.X)
			minY = min(minY, info.Bounds.Y)
			maxX = max(maxX, info.Bounds.X+info.Bounds.W)
			maxY = max(maxY, info.Bounds.Y+info.Bounds.H)
			found = true
			break
		}
		if !found {
			t.Fatalf("missing empty-state element %q inside model list", target.label)
		}
	}
	groupCenterX := (minX + maxX) / 2
	groupCenterY := (minY + maxY) / 2
	scrollCenterX := scroll.Bounds.X + scroll.Bounds.W/2
	scrollCenterY := scroll.Bounds.Y + scroll.Bounds.H/2
	if math.Abs(float64(groupCenterX-scrollCenterX)) > 1.5 || math.Abs(float64(groupCenterY-scrollCenterY)) > 1.5 {
		t.Fatalf("empty state is not centered: group center (%.1f, %.1f), list center (%.1f, %.1f)",
			groupCenterX, groupCenterY, scrollCenterX, scrollCenterY)
	}
}

func rectInside(inner, outer ui.Rect) bool {
	return inner.X >= outer.X && inner.Y >= outer.Y &&
		inner.X+inner.W <= outer.X+outer.W && inner.Y+inner.H <= outer.Y+outer.H
}

func TestAgentModelPickerRefreshActions(t *testing.T) {
	t.Run("codex", func(t *testing.T) {
		_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
		gw := pickerFakeGateway(t, a)
		openPickerScope(t, a, tt, blkID, agentproto.EngineCodex)

		refreshLbl := a.tx().ExtCliRefreshModelsAction()
		if _, ok := tt.AccessByRole(ui.RoleButton, refreshLbl); !ok {
			t.Fatalf("missing Codex refresh button, texts=%v", tt.Texts())
		}
		saveSchedulingRenderSnapshot(t, tt, "model-picker-refresh-codex")
		before := gw.CallCount("provider.status")
		click(t, tt, refreshLbl)
		waitForPicker(t, tt, "Codex model refresh request", func() bool {
			return gw.CallCount("provider.status") > before
		})
		waitForPicker(t, tt, "refreshed Codex model list", func() bool {
			_, stale := tt.AccessByRole(ui.RoleListItem, "GPT-5.4-Mini")
			_, current := tt.AccessByRole(ui.RoleListItem, "GPT-5.4")
			return !stale && current
		})
	})

	t.Run("claude", func(t *testing.T) {
		_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
		gw := pickerFakeGateway(t, a)
		a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
			Installed:  true,
			Probed:     true,
			AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
			Models: []agentproto.ModelOption{{
				Model:                  "claude-sonnet-4-5",
				DisplayName:            "Claude Sonnet 4.5",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high"},
			}},
		})
		openPickerScope(t, a, tt, blkID, agentproto.EngineClaude)

		refreshLbl := a.tx().ExtCliRefreshModelsAction()
		if _, ok := tt.AccessByRole(ui.RoleButton, refreshLbl); !ok {
			t.Fatalf("missing Claude refresh button, texts=%v", tt.Texts())
		}
		saveSchedulingRenderSnapshot(t, tt, "model-picker-refresh-claude")
		before := gw.CallCount("provider.refresh")
		click(t, tt, refreshLbl)
		waitForPicker(t, tt, "Claude model refresh request", func() bool {
			return gw.CallCount("provider.refresh") > before
		})
		if !pickerCallHasTrue(gw, "provider.refresh", "force") {
			t.Fatalf("Claude refresh was not forced: %+v", gw.Calls())
		}
	})

	t.Run("antigravity", func(t *testing.T) {
		_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
		gw := pickerFakeGateway(t, a)
		a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
			Installed: true,
			Account:   agentproto.AccountStatus{SignedIn: true},
			Models: []agentproto.ModelOption{{
				Model:       "gemini-3-pro",
				DisplayName: "Gemini 3 Pro",
				IsDefault:   true,
			}},
		})
		openPickerScope(t, a, tt, blkID, agentproto.EngineAntigravity)

		refreshLbl := a.tx().ExtCliRefreshModelsAction()
		if _, ok := tt.AccessByRole(ui.RoleButton, refreshLbl); !ok {
			t.Fatalf("missing Antigravity refresh button, texts=%v", tt.Texts())
		}
		saveSchedulingRenderSnapshot(t, tt, "model-picker-refresh-antigravity")
		before := gw.CallCount("provider.refresh")
		click(t, tt, refreshLbl)
		waitForPicker(t, tt, "Antigravity model refresh request", func() bool {
			return gw.CallCount("provider.refresh") > before
		})
		if !pickerCallHasTrue(gw, "provider.refresh", "refresh_models") {
			t.Fatalf("Antigravity refresh did not request models: %+v", gw.Calls())
		}
	})
}

func TestAgentModelPickerRefreshDisabledWhileLoading(t *testing.T) {
	t.Run("codex", func(t *testing.T) {
		_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
		a.chatCtrl().State.ProviderStat.DaemonLoading = true
		t.Cleanup(func() { a.chatCtrl().State.ProviderStat.DaemonLoading = false })
		openPickerScope(t, a, tt, blkID, agentproto.EngineCodex)
		assertPickerRefreshDisabled(t, tt, a.tx().ExtCliRefreshModelsAction())
	})

	t.Run("antigravity", func(t *testing.T) {
		_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
		a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
			Installed: true,
			Account:   agentproto.AccountStatus{SignedIn: true},
			Models: []agentproto.ModelOption{{
				Model:       "gemini-3-pro",
				DisplayName: "Gemini 3 Pro",
				IsDefault:   true,
			}},
		})
		a.chatCtrl().State.ProviderStat.AntigravityLoading = true
		t.Cleanup(func() { a.chatCtrl().State.ProviderStat.AntigravityLoading = false })
		openPickerScope(t, a, tt, blkID, agentproto.EngineAntigravity)
		assertPickerRefreshDisabled(t, tt, a.tx().ExtCliRefreshModelsAction())
	})
}

func TestAgentModelPickerRefreshAbsentInFavorites(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	openPickerScope(t, a, tt, blkID, chat.ComposerScopeFavorites)
	if info, ok := tt.AccessByRole(ui.RoleButton, a.tx().ExtCliRefreshModelsAction()); ok {
		t.Fatalf("favorites picker unexpectedly shows refresh at %+v", info.Bounds)
	}
}

func openPickerScope(t *testing.T, a *app, tt *testpreview.Tester, blkID, scope string) {
	t.Helper()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.PickerUI.Models.Open = true
	pv.PickerUI.Models.ListOpen = true
	pv.PickerUI.Models.Query = ""
	pv.PickerUI.Models.Scope = scope
	tt.Frame()
	tt.Frame()
}

func pickerFakeGateway(t *testing.T, a *app) *FakeGateway {
	t.Helper()
	gw, ok := a.gwMgr().Gateway().(*FakeGateway)
	if !ok {
		t.Fatalf("expected fake gateway, got %T", a.gwMgr().Gateway())
	}
	return gw
}

func pickerCallHasTrue(gw *FakeGateway, method, key string) bool {
	for _, call := range gw.Calls() {
		if call.Method != method {
			continue
		}
		var params map[string]any
		if json.Unmarshal(call.Params, &params) != nil {
			continue
		}
		if value, _ := params[key].(bool); value {
			return true
		}
	}
	return false
}

func waitForPicker(t *testing.T, tt *testpreview.Tester, want string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s, texts=%v", want, tt.Texts())
		}
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
}

func assertPickerRefreshDisabled(t *testing.T, tt *testpreview.Tester, label string) {
	t.Helper()
	info, ok := tt.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatalf("missing refresh button %q, texts=%v", label, tt.Texts())
	}
	if !info.Disabled {
		t.Fatalf("refresh button %q is not disabled while loading", label)
	}
}

func starButtonAtY(all []ui.AccessInfo, label string, y float32) (ui.AccessInfo, bool) {
	for _, info := range all {
		if info.Role != ui.RoleButton || info.Name != label {
			continue
		}
		if math.Abs(float64(info.Bounds.Y+info.Bounds.H/2-y)) <= 1 {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

func inkCenterX(img *image.RGBA, r ui.Rect) (float32, bool) {
	if img == nil {
		return 0, false
	}
	bg := img.RGBAAt(int(r.X)+3, int(r.Y)+3)
	minX, maxX := float64(r.X+r.W), float64(r.X)
	for y := int(r.Y) + 6; y < int(r.Y+r.H)-6; y++ {
		for x := int(r.X) + 12; x < int(r.X+r.W)-12; x++ {
			c := img.RGBAAt(x, y)
			delta := pixelDelta(int(c.R)-int(bg.R)) + pixelDelta(int(c.G)-int(bg.G)) + pixelDelta(int(c.B)-int(bg.B))
			if delta < 60 {
				continue
			}
			minX = math.Min(minX, float64(x))
			maxX = math.Max(maxX, float64(x))
		}
	}
	if minX > maxX {
		return 0, false
	}
	return float32((minX + maxX) / 2), true
}

func pixelDelta(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestMobileModelPickerNoKeyboardTrapAndSearchMode(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)

	// Populate rich Codex + Antigravity model catalogs to match real mobile usage.
	codexModels := make([]agentproto.ModelOption, 0, 8)
	for i := 1; i <= 8; i++ {
		codexModels = append(codexModels, agentproto.ModelOption{
			Model:                  fmt.Sprintf("gpt-5.%d-codex", i),
			DisplayName:            fmt.Sprintf("GPT-5.%d Codex", i),
			IsDefault:              i == 1,
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high", "xhigh"},
		})
	}
	a.chatCtrl().State.ProviderStat.Daemon.Models = codexModels
	a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
		Installed: true,
		Account:   agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		Models: []agentproto.ModelOption{
			{Model: "gemini-4-neon", DisplayName: "Gemini 4 Neon", IsDefault: true, DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high", "xhigh"}},
			{Model: "gemini-4-carbon", DisplayName: "Gemini 4 Carbon", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gemini-4-argon", DisplayName: "Gemini 4 Argon", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen", DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium"}},
			{Model: "orch-neon", DisplayName: "Orchestrator (Neon)", DefaultReasoningEffort: "high", SupportedEfforts: []string{"medium", "high"}},
			{Model: "orch-carbon", DisplayName: "Orchestrator (Carbon)", DefaultReasoningEffort: "high", SupportedEfforts: []string{"medium", "high"}},
		},
	})

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.EngineOverride = agentproto.EngineAntigravity
	pv.PickerUI.ModelOverride = "gemini-4-neon"
	pv.PickerUI.EffortOverride = "high"

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	var c *ui.Context
	focusTakesText := func() bool { return ui.Untrack(c.FocusTakesText) }
	tt := ui.NewTesterWith(func() { c = ui.Current(); a.view() }, 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetScale(3)
	tt.SetInsets(59, 0, 336, 0)
	tt.Frame()
	tt.Frame()

	// 1. Focus composer (soft keyboard open), then open the model picker.
	pv.CompFocus.ComposerFocused = true
	tt.Frame()
	tt.Frame()
	if !focusTakesText() {
		t.Fatal("expected composer to take text focus before opening model picker")
	}

	pv.PickerUI.Models.Open = true
	tt.Frame()
	tt.Frame()
	if focusTakesText() {
		t.Fatal("opening mobile model picker must blur composer and NOT auto-focus search input")
	}

	// Simulate iOS keyboard dismissing (inset 336 -> 34): must NOT bounce focus back onto search!
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	if focusTakesText() {
		t.Fatal("dismissing keyboard while mobile model picker is open must NOT re-focus search input")
	}
	saveMobileRenderPNG(t, dir, "mobile-model-picker-01-browse", tt)

	// The refresh action is pinned below the scroll area, so it stays visible
	// without scrolling the model rows.
	refreshLbl := a.tx().ExtCliRefreshModelsAction()
	refreshBtn, ok := tt.AccessByRole(ui.RoleButton, refreshLbl)
	if !ok {
		t.Fatalf("missing pinned mobile refresh button, texts=%v", tt.Texts())
	}
	if refreshBtn.Bounds.Y < 0 || refreshBtn.Bounds.Y+refreshBtn.Bounds.H > 852 {
		t.Fatalf("mobile refresh button is outside the viewport: %+v", refreshBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "mobile-model-picker-03-refresh", tt)

	// 2. Verify active agent pill (Antigravity) is visible without horizontal scroll,
	//    and at least 5 model rows fit cleanly in browse mode.
	agyPill, ok := tt.AccessByRole(ui.RoleButton, "Antigravity")
	if !ok {
		t.Fatalf("missing active agent pill Antigravity, texts=%v", tt.Texts())
	}
	if agyPill.Bounds.X+agyPill.Bounds.W > 393 {
		t.Fatalf("expected active agent pill Antigravity visible on screen without scrolling, bounds=%+v", agyPill.Bounds)
	}
	if _, ok := tt.AccessByRole(ui.RoleListItem, "Gemini 4 Hydrogen"); !ok {
		t.Fatalf("expected multiple model rows visible in browse mode, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentImageEditorDone()); !ok {
		t.Fatalf("expected Done button in mobile model picker header")
	}

	// 3. Intentionally tap the search input -> keyboard opens, Effort collapses, search rises near top.
	searchField, ok := tt.AccessByRole(ui.RoleTextField, a.tx().AgentModelSearchPlaceholder())
	if !ok {
		t.Fatalf("missing mobile model picker search input")
	}
	browseSearchY := searchField.Bounds.Y
	tt.ClickAt(ui.Point{X: searchField.Bounds.X + searchField.Bounds.W/2, Y: searchField.Bounds.Y + searchField.Bounds.H/2})
	tt.SetInsets(59, 0, 336, 0)
	tt.Frame()
	tt.Frame()
	if !focusTakesText() {
		t.Fatal("expected tapping search input to focus it")
	}
	searchFieldActive, ok := tt.AccessByRole(ui.RoleTextField, a.tx().AgentModelSearchPlaceholder())
	if !ok {
		t.Fatal("missing search input in active search mode")
	}
	if searchFieldActive.Bounds.Y >= browseSearchY-60 {
		t.Fatalf("expected search bar to rise to top when Effort collapses during search (browseY=%.1f activeY=%.1f)", browseSearchY, searchFieldActive.Bounds.Y)
	}
	saveMobileRenderPNG(t, dir, "mobile-model-picker-02-search-ime", tt)

	// Tap Cancel -> clears query, blurs search input, restores Effort section & stays unfocused.
	pv.PickerUI.Models.Query = "carbon"
	tt.Frame()
	cancelBtn, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentRenameCancel())
	if !ok {
		t.Fatalf("expected Cancel button beside search bar while searching")
	}
	tt.ClickAt(ui.Point{X: cancelBtn.Bounds.X + cancelBtn.Bounds.W/2, Y: cancelBtn.Bounds.Y + cancelBtn.Bounds.H/2})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	if focusTakesText() || pv.PickerUI.Models.Query != "" {
		t.Fatalf("expected Cancel to clear query and blur search (focus=%v query=%q)", focusTakesText(), pv.PickerUI.Models.Query)
	}
	if !tt.HasText(a.tx().AgentEffortFaster()) {
		t.Fatal("expected Effort section restored after exiting search mode")
	}

	// 4. Tapping a model row selects it and closes the mobile sheet in one tap.
	opt, ok := tt.AccessByRole(ui.RoleListItem, "Gemini 4 Carbon")
	if !ok {
		t.Fatalf("missing Gemini 4 Carbon row")
	}
	tt.ClickAt(ui.Point{X: opt.Bounds.X + opt.Bounds.W/2, Y: opt.Bounds.Y + opt.Bounds.H/2})
	tt.Frame()
	selectedModel, _, _, _ := a.chatCtrl().AgentResolvePaneTurnOptions(blk, pv)
	if selectedModel != "gemini-4-carbon" || pv.PickerUI.Models.Open {
		t.Fatalf("expected tapping mobile model row to select model and close sheet, model=%q open=%v", selectedModel, pv.PickerUI.Models.Open)
	}

	// 5. Reopen and verify Done button closes cleanly.
	pv.PickerUI.Models.Open = true
	tt.Frame()
	tt.Frame()
	doneBtn, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentImageEditorDone())
	if !ok {
		t.Fatal("missing Done button after reopening")
	}
	tt.ClickAt(ui.Point{X: doneBtn.Bounds.X + doneBtn.Bounds.W/2, Y: doneBtn.Bounds.Y + doneBtn.Bounds.H/2})
	tt.Frame()
	if pv.PickerUI.Models.Open {
		t.Fatal("expected Done button to close mobile model picker sheet")
	}
}

func TestMobileModelPickerRefreshPinnedLandscape(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "en"
	a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
		Installed: true,
		Account:   agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		Models: []agentproto.ModelOption{
			{Model: "gemini-4-neon", DisplayName: "Gemini 4 Neon", IsDefault: true, DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gemini-4-carbon", DisplayName: "Gemini 4 Carbon", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gemini-4-argon", DisplayName: "Gemini 4 Argon", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	})
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.EngineOverride = agentproto.EngineAntigravity
	pv.PickerUI.ModelOverride = "gemini-4-neon"
	pv.PickerUI.EffortOverride = "high"

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 844, 390, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(0, 47, 21, 47)
	tt.Frame()
	tt.Frame()
	if !a.viewport.IsShort() || a.viewport.UsableW < 540 {
		t.Fatalf("expected short landscape viewport, got %+v", a.viewport)
	}

	pv.PickerUI.Models.Open = true
	tt.Frame()
	tt.Frame()
	refresh, ok := tt.AccessByRole(ui.RoleButton, a.tx().ExtCliRefreshModelsAction())
	if !ok {
		t.Fatalf("missing pinned landscape refresh button, texts=%v", tt.Texts())
	}
	if refresh.Bounds.Y+refresh.Bounds.H > 390-21+1 {
		t.Fatalf("landscape refresh button is clipped by the bottom safe area: %+v", refresh.Bounds)
	}
	saveMobileRenderPNG(t, dir, "mobile-model-picker-landscape-refresh", tt)
}

func TestAgentEffortSliderPersistsOnPendingCrossEngineSelection(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentproto.ModelOption{
			{
				Model:                  "auto/deepseek-v4.1-flash",
				DisplayName:            "DeepSeek V4.1 Flash",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"medium", "high", "max", "ultra"},
			},
			{
				Model:                  "auto/glm-5.3-flash",
				DisplayName:            "GLM-5.3-Flash",
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"medium", "high", "max", "ultra"},
			},
		},
	}

	proj, snap, err := h.svc.AddProject("Pending Effort", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Started Antigravity Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Seed a started Antigravity session with a staged cross-engine switch to Codex.
	sess, snap, err = h.svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineAntigravity,
		Model:  "gemini-4-neon",
		Effort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.MessageCount = 2
		return true
	}); err != nil {
		t.Fatal(err)
	}
	sess, snap, err = h.svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineCodex,
		Model:  "",
		Effort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if sess.EffectiveEngine() != agentproto.EngineAntigravity || sess.EffectiveUserSelectionEngine() != agentproto.EngineCodex {
		t.Fatalf("unexpected seeded session engines: live=%q effective=%q", sess.EffectiveEngine(), sess.EffectiveUserSelectionEngine())
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	blk.SessionID = sess.ID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	tt.Frame()
	tt.Frame()

	click(t, tt, "Default Model · High")
	tt.Frame()

	sliderInfo, ok := tt.AccessByRole(ui.RoleSlider, a.tx().AgentEffortGroupLabel())
	if !ok {
		t.Fatalf("expected effort slider inside popover, texts=%v", tt.Texts())
	}
	// Click stop 2 ("max") out of 4 stops (0..3).
	maxFrac := float32(2) / float32(3)
	maxX := sliderInfo.Bounds.X + chat.EffortStopInset + (sliderInfo.Bounds.W-2*chat.EffortStopInset)*maxFrac
	tt.ClickAt(ui.Point{X: maxX, Y: sliderInfo.Bounds.Y + sliderInfo.Bounds.H/2})
	tt.Frame()

	// Wait for agent.session.set_selection to persist and reconcile EffortOverride back to "".
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.pump(a, tt)
		tt.Frame()
		if cur, ok := a.chatCtrl().AgentFindSession(sess.ID); ok &&
			cur.EffectiveUserSelection().Effort == "max" &&
			pv.PickerUI.EffortOverride == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()

	if cur, ok := a.chatCtrl().AgentFindSession(sess.ID); !ok || cur.EffectiveUserSelection().Effort != "max" {
		t.Fatalf("expected pending selection effort to persist as max, got %+v", cur.PendingSelection)
	}
	if pv.PickerUI.EffortOverride != "" {
		t.Fatalf("expected EffortOverride to reconcile after backend persisted max, got %q", pv.PickerUI.EffortOverride)
	}
	if !tt.HasText("Max") {
		t.Fatalf("expected effort popover title to stay 'Max' after reconcile, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Max"); !ok {
		t.Fatalf("expected composer pill to stay 'Default Model · Max' after reconcile, texts=%v", tt.Texts())
	}

	// Also verify selecting a specific model on the pending engine persists after reconcile.
	drillBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatalf("missing model drill button, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: drillBtn.Bounds.X + drillBtn.Bounds.W/2, Y: drillBtn.Bounds.Y + drillBtn.Bounds.H/2})
	tt.Frame()
	opt, ok := tt.AccessByRole(ui.RoleListItem, "GLM-5.3-Flash")
	if !ok {
		t.Fatalf("missing GLM-5.3-Flash option, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: opt.Bounds.X + opt.Bounds.W/2, Y: opt.Bounds.Y + opt.Bounds.H/2})
	tt.Frame()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.pump(a, tt)
		tt.Frame()
		if cur, ok := a.chatCtrl().AgentFindSession(sess.ID); ok &&
			cur.EffectiveUserSelection().Model == "auto/glm-5.3-flash" &&
			pv.PickerUI.ModelOverride == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "GLM-5.3-Flash · Max"); !ok {
		t.Fatalf("expected composer pill to stay 'GLM-5.3-Flash · Max' after model reconcile, texts=%v", tt.Texts())
	}
}

func TestAgentModelPickerRailIconsAligned(t *testing.T) {
	h, a, tt, proj, _, blkID := newM2AppHarness(t, nil)
	a.setLanguage("zh-Hans")
	tt.SetDark(false)
	tt.SetVibrancy(false)

	unstarted, snap, err := h.svc.CreateSession(proj.ID, "Alignment Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(unstarted.ID)
	// The rail lists Antigravity only where it is installed.
	a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
		Installed: true,
		Account:   agentproto.AccountStatus{SignedIn: true},
	})

	a.toggleFavoriteEngineModel(agentproto.EngineCodex, "gpt-5.4")
	openPickerScope(t, a, tt, blkID, chat.ComposerScopeFavorites)
	saveSchedulingRenderSnapshot(t, tt, "model-picker-rail-aligned")

	img := tt.Image()
	if img == nil {
		t.Fatal("missing rendered image")
	}
	all := tt.AccessAll()
	railLabels := []string{
		a.tx().AgentModelFavorites(),
		"Codex",
		"Claude Code",
		"Antigravity",
	}

	measureIconCenterX := func(rowBounds ui.Rect) (float32, bool) {
		// Measure only the leading icon slot on the left of the row (padding 8 + 16 slot).
		iconRect := ui.Rect{X: rowBounds.X + 4, Y: rowBounds.Y + 2, W: 22, H: rowBounds.H - 4}
		bg := img.RGBAAt(int(rowBounds.X)+2, int(rowBounds.Y)+2)
		minX, maxX := float64(iconRect.X+iconRect.W), float64(iconRect.X)
		for y := int(iconRect.Y); y < int(iconRect.Y+iconRect.H); y++ {
			for x := int(iconRect.X); x < int(iconRect.X+iconRect.W); x++ {
				c := img.RGBAAt(x, y)
				delta := pixelDelta(int(c.R)-int(bg.R)) + pixelDelta(int(c.G)-int(bg.G)) + pixelDelta(int(c.B)-int(bg.B))
				if delta < 40 {
					continue
				}
				minX = math.Min(minX, float64(x))
				maxX = math.Max(maxX, float64(x))
			}
		}
		if minX > maxX {
			return 0, false
		}
		return float32((minX + maxX) / 2), true
	}

	measureLabelStartX := func(rowBounds ui.Rect) (float32, bool) {
		// Measure the first ink column of the label text after the 16 DIP icon slot + 6 DIP gap.
		lblRect := ui.Rect{X: rowBounds.X + 26, Y: rowBounds.Y + 4, W: 44, H: rowBounds.H - 8}
		bg := img.RGBAAt(int(rowBounds.X)+2, int(rowBounds.Y)+2)
		for x := int(lblRect.X); x < int(lblRect.X+lblRect.W); x++ {
			for y := int(lblRect.Y); y < int(lblRect.Y+lblRect.H); y++ {
				c := img.RGBAAt(x, y)
				delta := pixelDelta(int(c.R)-int(bg.R)) + pixelDelta(int(c.G)-int(bg.G)) + pixelDelta(int(c.B)-int(bg.B))
				if delta >= 40 {
					return float32(x), true
				}
			}
		}
		return 0, false
	}

	findRailButton := func(lbl string) ui.AccessInfo {
		for _, info := range all {
			if info.Role == ui.RoleButton && info.Name == lbl && info.Bounds.W > 80 && info.Bounds.W < 220 {
				return info
			}
		}
		t.Fatalf("missing rail button %q, texts=%v", lbl, tt.Texts())
		return ui.AccessInfo{}
	}

	var refIconX, refLabelX float32
	for i, lbl := range railLabels {
		btn := findRailButton(lbl)
		icX, ok := measureIconCenterX(btn.Bounds)
		if !ok {
			t.Fatalf("no icon ink found for rail button %q at %+v", lbl, btn.Bounds)
		}
		lblX, ok := measureLabelStartX(btn.Bounds)
		if !ok {
			t.Fatalf("no label ink found for rail button %q at %+v", lbl, btn.Bounds)
		}
		if i == 0 {
			refIconX = icX
			refLabelX = lblX
			continue
		}
		if math.Abs(float64(icX-refIconX)) > 1.0 {
			t.Fatalf("rail icon %q center X = %.2f differs from %q center X = %.2f", lbl, icX, railLabels[0], refIconX)
		}
		if math.Abs(float64(lblX-refLabelX)) > 1.5 {
			t.Fatalf("rail label %q start X = %.2f differs from %q start X = %.2f", lbl, lblX, railLabels[0], refLabelX)
		}
	}

	// Also verify right-hand list rows align default-model icon/label with provider model rows.
	openPickerScope(t, a, tt, blkID, agentproto.EngineCodex)
	img = tt.Image()
	all = tt.AccessAll()
	var defOpt, modelOpt ui.AccessInfo
	for _, info := range all {
		if info.Role != ui.RoleListItem {
			continue
		}
		if info.Name == "GPT-5.4" && defOpt.Role != ui.RoleListItem {
			defOpt = info
		}
		if info.Name == "GPT-5.4-Mini" && modelOpt.Role != ui.RoleListItem {
			modelOpt = info
		}
	}
	if defOpt.Role != ui.RoleListItem || modelOpt.Role != ui.RoleListItem {
		t.Fatalf("missing Codex options in list, texts=%v", tt.Texts())
	}
	defIcX, ok1 := measureIconCenterX(defOpt.Bounds)
	modIcX, ok2 := measureIconCenterX(modelOpt.Bounds)
	if !ok1 || !ok2 {
		t.Fatalf("missing option icon ink: def=%v mod=%v", ok1, ok2)
	}
	if math.Abs(float64(defIcX-modIcX)) > 1.0 {
		t.Fatalf("option icon center X mismatch: GPT-5.4=%.2f GPT-5.4-Mini=%.2f", defIcX, modIcX)
	}
	defLblX, ok1 := measureLabelStartX(defOpt.Bounds)
	modLblX, ok2 := measureLabelStartX(modelOpt.Bounds)
	if !ok1 || !ok2 {
		t.Fatalf("missing option label ink: def=%v mod=%v", ok1, ok2)
	}
	if math.Abs(float64(defLblX-modLblX)) > 1.5 {
		t.Fatalf("option label start X mismatch: GPT-5.4=%.2f GPT-5.4-Mini=%.2f", defLblX, modLblX)
	}
}
