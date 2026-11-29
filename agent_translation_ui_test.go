package main

import (
	chat "kong/internal/ui/chat"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/citation"
	"kong/internal/testpreview"
	translationui "kong/internal/ui/chat/translation"
	"kong/locales"
)

type translationTestRenderer interface {
	Frame()
	Image() interface {
		Bounds() interface{}
	}
}

func saveTranslationPreviewPNG(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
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
	tt.Frame()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func saveTranslationTestPNG(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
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
	tt.Frame()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestTranslationUIComposerStripAndFailClosedDraft(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	tx := a.msg()

	// Disabled by default: floating side orb must not render.
	a.prefs.Translation.Enabled = false
	tt.Frame()
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, tx.ChatTransLabel()+":") {
			t.Fatalf("expected floating translation side orb hidden when plugin disabled, texts=%v", tt.Texts())
		}
	}

	// Enable plugin: floating side orb renders cleanly (zero horizontal strip above composer),
	// and clicking/opening the orb popover reveals reading modes, scope controls, Learn, and Settings.
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual
	tt.Frame()
	foundOrb := false
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, tx.ChatTransLabel()+":") {
			foundOrb = true
			break
		}
	}
	if !foundOrb {
		t.Fatalf("expected floating translation side orb with prefix %q, texts=%v", tx.ChatTransLabel()+":", tt.Texts())
	}
	if _, ok := tt.Find(tx.ExtTransModeBilingual()); ok {
		t.Fatalf("expected no resting horizontal translation strip before orb is opened, texts=%v", tt.Texts())
	}
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.TransUI.ScopeMenuOpen = true
	a.prefs.Translation.LearningEnabled = true
	tt.Frame()
	if _, ok := tt.Find(tx.ExtTransModeBilingual()); !ok {
		t.Fatalf("expected Bilingual segment in side orb popover, texts=%v", tt.Texts())
	}
	// Verify all three boolean controls in the popover are rendered as switches and toggle properly.
	clickSwitchByLabel := func(lbl string) {
		t.Helper()
		node, ok := tt.AccessByRole(ui.RoleSwitch, lbl)
		if !ok {
			t.Fatalf("expected switch with label %q in side orb popover", lbl)
		}
		tt.ClickAt(node.Bounds.X+node.Bounds.W/2, node.Bounds.Y+node.Bounds.H/2)
		tt.Frame()
	}
	agentLabel := translationui.EngineDisplayLabel(agentproto.EngineCodex)
	agDefaultLbl := tx.ChatTransScopeAgentDefaultFmt(agentLabel)

	// 1. Current-session toggle switch (true -> false -> true auto-clears override)
	if !a.translation().EnabledFor(sessID, agentproto.EngineCodex) {
		t.Fatal("expected translation active initially")
	}
	clickSwitchByLabel(tx.ChatTransSessionToggleLabel())
	if a.translation().EnabledFor(sessID, agentproto.EngineCodex) {
		t.Fatal("expected session switch click to disable current-session translation")
	}
	if _, ok := tt.Find(tx.ChatTransStatusSessionOff()); !ok {
		t.Fatalf("expected explicit session-off status %q, texts=%v", tx.ChatTransStatusSessionOff(), tt.Texts())
	}
	if _, ok := tt.Find(tx.ChatTransScopeResetSessionFmt(agentLabel)); ok {
		t.Fatalf("expected confusing reset line removed from side orb popover, texts=%v", tt.Texts())
	}

	// Capture zh-Hans popover snapshot in OFF state (session off, agent default on).
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "01c-side-orb-popover-zh-off")
	a.prefs.Interface.Language = "en"
	tt.Frame()

	// Toggling session switch back ON to match agent default automatically clears session override.
	clickSwitchByLabel(tx.ChatTransSessionToggleLabel())
	if !a.translation().EnabledFor(sessID, agentproto.EngineCodex) {
		t.Fatal("expected second session switch click to re-enable translation")
	}
	if a.translation().ScopeSource(sessID, agentproto.EngineCodex) == "session" {
		t.Fatal("expected matching session toggle to automatically clear stale session override")
	}

	// 2. Agent default switch (true -> false -> true)
	wasAgentOn := a.translation().AgentEnabled(agentproto.EngineCodex)
	clickSwitchByLabel(agDefaultLbl)
	if a.translation().AgentEnabled(agentproto.EngineCodex) == wasAgentOn {
		t.Fatal("expected agent default switch click to toggle agent override")
	}
	clickSwitchByLabel(agDefaultLbl)
	if a.translation().AgentEnabled(agentproto.EngineCodex) != wasAgentOn {
		t.Fatal("expected second agent default switch click to restore agent override")
	}

	// 3. Expression learning switch (true -> false -> true)
	clickSwitchByLabel(tx.ExtTransLearningLabel())
	if a.prefs.Translation.LearningEnabled {
		t.Fatal("expected learning switch click to disable expression learning")
	}
	clickSwitchByLabel(tx.ExtTransLearningLabel())
	if !a.prefs.Translation.LearningEnabled {
		t.Fatal("expected second learning switch click to re-enable expression learning")
	}

	// Capture zh-Hans popover snapshot in ON state.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "01d-side-orb-popover-zh-on")
	a.prefs.Interface.Language = "en"
	tt.Frame()

	// Simulate fail-closed input error: draft remains intact and Retry + Send Original render.
	pv.Draft = "帮我检查一下超时逻辑"
	pv.TransUI.Err = "connection refused"
	pv.TransUI.FailedDraft = pv.Draft
	tt.Frame()
	if _, ok := tt.Find(tx.ChatTransRetry()); !ok {
		t.Fatalf("expected Retry Translation button on input failure, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find(tx.ChatTransSkipAndSend()); !ok {
		t.Fatalf("expected Send Original button on input failure, texts=%v", tt.Texts())
	}
	if pv.Draft != "帮我检查一下超时逻辑" {
		t.Fatalf("expected draft preserved on input failure, got %q", pv.Draft)
	}
	saveTranslationPreviewPNG(t, tt, "01-side-orb-popover-and-error")
	pv.TransUI.ScopeMenuOpen = false
	pv.TransUI.Err = ""
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "01b-side-orb-resting")

	// Toggle session override off via helper and confirm strip updates.
	a.translation().SetSessionOverride(sessID, false)
	tt.Frame()
	if a.translation().EnabledFor(sessID, agentproto.EngineCodex) {
		t.Fatal("expected session override false to take effect")
	}
}

func TestTranslationUIMobileOrbClearOfComposer(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, svc, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Scheme = 1
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual
	a.motion = int(kit.MotionSnappy)
	tx := a.msg()

	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 16)
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = true

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	findOrb := func(tester *ui.Tester, prefix string) ui.AccessInfo {
		t.Helper()
		for _, info := range tester.AccessAll() {
			if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, prefix) {
				return info
			}
		}
		t.Fatalf("expected floating translation orb with prefix %q", prefix)
		return ui.AccessInfo{}
	}
	assertOrbAboveButton := func(tester *ui.Tester, btnLabel, phase string) (ui.AccessInfo, ui.AccessInfo) {
		t.Helper()
		orbInfo := findOrb(tester, tx.ChatTransLabel()+":")
		btnInfo, ok := tester.AccessByRole(ui.RoleButton, btnLabel)
		if !ok {
			t.Fatalf("[%s] expected composer action button %q", phase, btnLabel)
		}
		if mobileRectsOverlap(orbInfo.Bounds, btnInfo.Bounds) {
			t.Fatalf("[%s] translation orb %+v overlaps composer button %q %+v", phase, orbInfo.Bounds, btnLabel, btnInfo.Bounds)
		}
		if orbInfo.Bounds.Y+orbInfo.Bounds.H > btnInfo.Bounds.Y-8 {
			t.Fatalf("[%s] translation orb %+v is not clearly above composer button %q %+v", phase, orbInfo.Bounds, btnLabel, btnInfo.Bounds)
		}
		return orbInfo, btnInfo
	}
	setSessionStatus := func(status string) {
		sv.Status = status
		for i := range a.chatCtrl().State.Index.Sessions {
			if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
				a.chatCtrl().State.Index.Sessions[i].Status = status
			}
		}
	}

	// 1. iPhone compact resting capsule (Light & Dark)
	orbInfo, sendInfo := assertOrbAboveButton(tt, tx.AgentSend(), "light resting idle")
	saveMobileRenderPNG(t, dir, "mobile-trans-orb-resting-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()
	assertOrbAboveButton(tt, tx.AgentSend(), "dark resting idle")

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()

	// Click orb to open overlay popover, verify controls, and dismiss by clicking composer/outside.
	tt.ClickAt(orbInfo.Bounds.X+orbInfo.Bounds.W/2, orbInfo.Bounds.Y+orbInfo.Bounds.H/2)
	tt.Frame()
	if !pv.TransUI.ScopeMenuOpen {
		t.Fatal("expected clicking translation orb to open popover")
	}
	if _, ok := tt.Find(tx.ExtTransModeBilingual()); !ok {
		t.Fatalf("expected Bilingual control in orb popover, texts=%v", tt.Texts())
	}
	if popInfo, ok := tt.AccessByRole(ui.RolePopup, tx.ExtTransName()); ok {
		if mobileRectsOverlap(popInfo.Bounds, sendInfo.Bounds) {
			t.Fatalf("orb popover %+v overlaps composer Send button %+v", popInfo.Bounds, sendInfo.Bounds)
		}
		if popInfo.Bounds.Y < 0 || popInfo.Bounds.Y+popInfo.Bounds.H > 852 || popInfo.Bounds.X < 0 || popInfo.Bounds.X+popInfo.Bounds.W > 393 {
			t.Fatalf("orb popover %+v exceeds phone viewport", popInfo.Bounds)
		}
	}
	saveMobileRenderPNG(t, dir, "mobile-trans-orb-popover-open", tt)

	// Clicking outside the orb and popover (inside the composer card) dismisses the overlay.
	tt.ClickAt(140, sendInfo.Bounds.Y+sendInfo.Bounds.H/2)
	tt.Frame()
	if pv.TransUI.ScopeMenuOpen {
		t.Fatal("expected clicking composer outside orb popover to dismiss overlay")
	}

	// Streaming resting capsule (Stop button)
	tt.ClickAt(200, 140)
	tt.Frame()
	pv.Draft = ""
	setSessionStatus("running")
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	assertOrbAboveButton(tt, tx.AgentStop(), "light resting streaming")
	saveMobileRenderPNG(t, dir, "mobile-trans-orb-streaming-light", tt)

	// 2. iPhone expanded composer (focused + keyboard open + multiline draft) across morph frames.
	setSessionStatus("idle")
	advanceAndFrame(tt, 24*time.Millisecond, 4)
	if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
		t.Fatalf("focus compact composer: %v", err)
	}
	tt.SetInsets(59, 0, 336, 0)
	pv.Draft = "Line 1\nLine 2\nLine 3"
	for i := 0; i < 14; i++ {
		tt.Advance(24 * time.Millisecond)
		tt.Frame()
		assertOrbAboveButton(tt, tx.AgentSend(), fmt.Sprintf("expanded kb morph frame %d", i))
	}
	saveMobileRenderPNG(t, dir, "mobile-trans-orb-expanded-kb", tt)

	// 3. iPhone scrolled up while streaming (Jump-to-Latest live pill + Translation orb)
	pv.Draft = ""
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.ClickAt(200, 140)
	setSessionStatus("running")
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 0
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	jumpInfo, ok := tt.AccessByRole(ui.RoleButton, tx.AgentJumpToLatest())
	if !ok {
		t.Fatal("expected Jump-to-Latest pill when scrolled up while streaming")
	}
	orbScrollInfo, _ := assertOrbAboveButton(tt, tx.AgentStop(), "scrolled streaming stop")
	if mobileRectsOverlap(orbScrollInfo.Bounds, jumpInfo.Bounds) {
		t.Fatalf("translation orb %+v overlaps Jump-to-Latest pill %+v", orbScrollInfo.Bounds, jumpInfo.Bounds)
	}
	saveMobileRenderPNG(t, dir, "mobile-trans-orb-scrolled-jump", tt)

	// 4. iPhone New Session pane with keyboard open
	newSess, snap, err := svc.CreateSession(proj.ID, "Fresh New Session", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().SwitchBlockSession(blk, newSess.ID)
	pv.Draft = ""
	pv.CompFocus.ComposerFocused = true
	tt.SetInsets(59, 0, 336, 0)
	advanceAndFrame(tt, 24*time.Millisecond, 4)
	orbNew := findOrb(tt, tx.ChatTransLabel()+":")
	sendNew, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSend())
	if !ok {
		t.Fatalf("expected Send button in New Session pane")
	}
	if mobileRectsOverlap(orbNew.Bounds, sendNew.Bounds) {
		t.Fatalf("[new session kb] translation orb %+v overlaps composer Send button %+v", orbNew.Bounds, sendNew.Bounds)
	}
	saveMobileRenderPNG(t, dir, "mobile-trans-orb-new-session-kb", tt)

	// 5. Narrow desktop docked composer (680x720)
	aDesk, _, _, _, _, _ := newMobileAdaptiveTestApp(t, true)
	aDesk.prefs.Translation.Enabled = true
	aDesk.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual
	aDesk.motion = int(kit.MotionOff)
	txDesk := aDesk.msg()
	ttDesk := ui.NewTesterWith(aDesk.view, 680, 720, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true},
		Dark:        false,
	})
	ttDesk.Frame()
	ttDesk.Frame()
	if !aDesk.viewport.DockedComposer {
		t.Fatalf("expected DockedComposer=true on 680x720 desktop viewport, got %+v", aDesk.viewport)
	}
	orbDesk := findOrb(ttDesk, txDesk.ChatTransLabel()+":")
	sendDesk, ok := ttDesk.AccessByRole(ui.RoleButton, txDesk.AgentSend())
	if !ok {
		t.Fatalf("expected composer Send button in narrow desktop docked viewport")
	}
	if mobileRectsOverlap(orbDesk.Bounds, sendDesk.Bounds) || orbDesk.Bounds.Y+orbDesk.Bounds.H > sendDesk.Bounds.Y-8 {
		t.Fatalf("[narrow desktop] translation orb %+v overlaps or crowds composer Send button %+v", orbDesk.Bounds, sendDesk.Bounds)
	}
}

func TestTranslationUITimelineBilingualChineseEnglishAndExpressions(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual
	a.prefs.Translation.LearningEnabled = true
	a.prefs.Translation.LearningExpanded = false
	tx := a.msg()

	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	if cur, ok := a.chatCtrl().AgentFindSession(sessID); ok {
		cur.Status = "idle"
		a.chatCtrl().SetAgentSessionStatus(sessID, "idle", "")
	}
	uItem := &chat.AgentRenderItem{
		ID:        "u-tr-1",
		UIKey:     "u-tr-1",
		TurnID:    "t-1",
		Kind:      "user",
		Text:      "Fix the nil check in main.go",
		Completed: true,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:     translationui.PluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: "修复 main.go 里的空指针检查",
				Translated:   "Fix the nil check in main.go",
			},
		},
	}
	aItem := &chat.AgentRenderItem{
		ID:        "a-tr-1",
		UIKey:     "a-tr-1",
		TurnID:    "t-1",
		Kind:      "assistant",
		Text:      "We can short-circuit the check early to avoid the nil dereference.",
		Completed: true,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:    translationui.PluginID,
				Kind:        "assistant_translation",
				Status:      "ready",
				Translated:  "我们可以提前短路返回以避免空指针解引用。",
				ReadingText: "我们可以提前短路返回以避免空指针解引用。",
				Phrases: []agentproto.TranslationPhrase{
					{
						Expression: "short-circuit",
						Meaning:    "短路提前返回",
						Example:    "Let's short-circuit when the cache hits.",
					},
				},
			},
		},
	}
	untranslatedItem := &chat.AgentRenderItem{
		ID:        "a-old-1",
		UIKey:     "a-old-1",
		TurnID:    "t-2",
		Kind:      "assistant",
		Text:      "Historical English reply before enabling translation.",
		Completed: true,
	}
	sv.Items = []*chat.AgentRenderItem{uItem, aItem, untranslatedItem}
	sv.IndexRenderItem(uItem)
	sv.IndexRenderItem(aItem)
	sv.IndexRenderItem(untranslatedItem)
	sv.ContentSeq++
	tt.Frame()

	allText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(allText, "修复 main.go 里的空指针检查") {
		t.Fatalf("expected user bubble to show Chinese original in bilingual mode, texts=%v", tt.Texts())
	}
	if !strings.Contains(allText, "我们可以提前短路返回以避免空指针解引用。") {
		t.Fatalf("expected bilingual Chinese translation block, texts=%v", tt.Texts())
	}
	if !strings.Contains(allText, "short-circuit") {
		t.Fatalf("expected compact expression summary in bilingual mode, texts=%v", tt.Texts())
	}
	saveTranslationPreviewPNG(t, tt, "02-timeline-bilingual-collapsed")

	// Expand expressions for a-tr-1 independently and verify meaning/example appear.
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if pv.TransUI.ExprExpanded == nil {
		pv.TransUI.ExprExpanded = make(map[string]bool)
	}
	pv.TransUI.ExprExpanded["a-tr-1"] = true
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "短路提前返回") {
		t.Fatalf("expected expanded expression meaning, texts=%v", tt.Texts())
	}
	saveTranslationPreviewPNG(t, tt, "03-timeline-expressions-expanded")

	// Switch to English mode: Chinese translation block should hide.
	a.prefs.Translation.ReadingMode = prefs.TranslationModeEnglish
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "我们可以提前短路返回以避免空指针解引用。") {
		t.Fatalf("expected Chinese block hidden in English mode, texts=%v", tt.Texts())
	}

	// Switch to Chinese mode: untranslated historical item must fall back to English (never blank).
	a.prefs.Translation.ReadingMode = prefs.TranslationModeChinese
	tt.Frame()
	chText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(chText, "我们可以提前短路返回以避免空指针解引用。") {
		t.Fatalf("expected Chinese translation in Chinese mode, texts=%v", tt.Texts())
	}
	if !strings.Contains(chText, "Historical English reply before enabling translation.") {
		t.Fatalf("expected untranslated item to fall back to English in Chinese mode, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find(tx.ChatTransActionTranslate()); !ok {
		t.Fatalf("expected on-demand Translate action for untranslated historical item, texts=%v", tt.Texts())
	}
}

func TestTranslationUISettingsCard(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.gw.Mu.Lock()
	nc := a.gw.NodeConfigs[localServerID]
	nc.Translation.HasAPIKey = true
	a.gw.NodeConfigs[localServerID] = nc
	a.gw.Mu.Unlock()
	a.translation().HasAPIKey = true
	a.translation().DraftsInitialized = true
	a.translation().DraftsTargetID = localServerID
	a.translation().TestProbe.Models = []string{"auto/deepseek-v4.1-flash", "gpt-4o-mini"}
	a.translation().AutoResolvedModel = "auto/deepseek-v4.1-flash"
	a.subsystems.extUI.ApplySnapshot(nil, kongrpc.BuiltInExtensionCatalog())
	tx := a.msg()

	tt := ui.NewTester(func(c *ui.Context) {
		p := a.previewPalette(c.Theme().Dark)
		ui.Box(c).Fill().Padding(16).Background(p.Canvas).Children(func() {
			ui.Column(c).FillWidth().Gap(12).Children(func() {
				a.renderTranslationSettingsCard(c, p, c.Theme().Surface)
			})
		})
	}, 780, 720)
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		tx.ExtTransName(),
		tx.ExtTransBaseURLLabel(),
		tx.ExtTransModelLabel(),
		tx.ExtTransAPIKeySaved(),
		tx.ExtTransAgentsLabel(),
		tx.ExtTransAgentsAllFmt("8"),
		tx.ExtTransTestConnection(),
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected settings card to render %q, texts=%v", want, tt.Texts())
		}
	}
	// Redundant custom model text field must be gone (only the model dropdown remains),
	// and individual agent chips must not clutter the card when the multi-select is closed.
	if strings.Contains(joined, tx.ExtTransModelAutoOption()) {
		t.Fatalf("expected redundant custom model input removed, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find("Antigravity"); ok {
		t.Fatalf("expected agent list collapsed inside multi-select dropdown by default, texts=%v", tt.Texts())
	}
	saveTranslationTestPNG(t, tt, "04-settings-translation-card")

	// Open the Agents multi-select dropdown and toggle individual agents while keeping the menu open.
	if err := tt.Click(tx.ExtTransAgentsAllFmt("8")); err != nil {
		t.Fatalf("failed to click Agents multi-select trigger %q: %v", tx.ExtTransAgentsAllFmt("8"), err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !a.translation().AgentsMenuOpen {
		t.Fatal("expected clicking Agents multi-select trigger to open popover")
	}
	for _, eng := range []string{"Codex", "Claude", "Antigravity", "Cursor"} {
		if _, ok := tt.Find(eng); !ok {
			t.Fatalf("expected agent option %q in open multi-select dropdown, texts=%v", eng, tt.Texts())
		}
	}
	saveTranslationTestPNG(t, tt, "04b-settings-agents-multiselect-open")

	// Uncheck Claude -> stays open and summary updates to "7 selected".
	if err := tt.Click("Claude"); err != nil {
		t.Fatalf("failed to click Claude in Agents multi-select: %v", err)
	}
	tt.Frame()
	if !a.translation().AgentsMenuOpen {
		t.Fatal("expected multi-select dropdown to remain open after toggling an item")
	}
	if a.translation().AgentEnabled(agentproto.EngineClaude) {
		t.Fatal("expected Claude disabled after toggling off")
	}
	if _, ok := tt.Find(tx.ExtTransAgentsCountFmt("7")); !ok {
		t.Fatalf("expected trigger summary %q, texts=%v", tx.ExtTransAgentsCountFmt("7"), tt.Texts())
	}

	// Clear All -> None; then check Codex -> summary displays "Codex".
	if err := tt.Click(tx.ExtTransAgentsClearAll()); err != nil {
		t.Fatalf("failed to click %q: %v", tx.ExtTransAgentsClearAll(), err)
	}
	tt.Frame()
	if _, ok := tt.Find(tx.ExtTransAgentsNone()); !ok {
		t.Fatalf("expected %q after Clear All, texts=%v", tx.ExtTransAgentsNone(), tt.Texts())
	}
	if err := tt.Click("Codex"); err != nil {
		t.Fatalf("failed to click Codex in Agents multi-select: %v", err)
	}
	tt.Frame()
	if !a.translation().AgentEnabled(agentproto.EngineCodex) || a.translation().AgentEnabled(agentproto.EngineCursor) {
		t.Fatal("expected only Codex enabled after Clear + Codex")
	}
	// Escape closes the dropdown.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.translation().AgentsMenuOpen {
		t.Fatal("expected Escape to close Agents multi-select dropdown")
	}
}

func TestTranslationUIStopButtonCancelsTranslatingOverlay(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual
	tx := a.msg()
	a.translation().DispatchMain = func(fn func()) { fn() }

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	if cur, ok := a.chatCtrl().AgentFindSession(sess.ID); ok {
		cur.Status = "idle"
		a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")
	}
	userItem := &chat.AgentRenderItem{
		ID:        "u-tr-live",
		UIKey:     "u-tr-live",
		TurnID:    "t-1",
		Kind:      "user",
		Text:      "Can you make this check exit early?",
		Completed: true,
		Status:    "completed",
	}
	item := &chat.AgentRenderItem{
		ID:        "a-tr-live",
		UIKey:     "a-tr-live",
		TurnID:    "t-1",
		Kind:      "assistant",
		Text:      "We can short-circuit the check early to avoid the nil dereference.",
		Completed: true,
		Status:    "completed",
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:    translationui.PluginID,
				Kind:        "assistant_translation",
				Status:      "translating",
				UpdatedAtMs: time.Now().UnixMilli(),
			},
		},
	}
	sv.Items = []*chat.AgentRenderItem{userItem, item}
	sv.IndexRenderItem(userItem)
	sv.IndexRenderItem(item)
	sv.ContentSeq++
	tt.Frame()

	if !strings.Contains(strings.Join(tt.Texts(), "\n"), tx.ChatTransTranslating()) {
		t.Fatalf("expected translating indicator, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find(tx.AgentStop()); !ok {
		t.Fatalf("expected Stop button next to the translating indicator, texts=%v", tt.Texts())
	}

	click(t, tt, tx.AgentStop())
	tt.Frame()
	if ov := item.ExtensionOverlays[translationui.PluginID]; ov != nil {
		t.Fatalf("expected Stop to remove the translating overlay, got %+v", ov)
	}
	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, tx.ChatTransTranslating()) {
		t.Fatalf("expected translating indicator gone after Stop, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find(tx.AgentStop()); ok {
		t.Fatalf("expected Stop button gone after Stop, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find(tx.ChatTransActionTranslate()); !ok {
		t.Fatalf("expected Translate action to return after Stop, texts=%v", tt.Texts())
	}
}

func TestTranslationTrackScrollPinAndUnpinOnAsyncOverlay(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual

	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	var items []*chat.AgentRenderItem
	for i := 0; i < 12; i++ {
		u := &chat.AgentRenderItem{
			ID:        fmt.Sprintf("u-%d", i),
			UIKey:     fmt.Sprintf("u-%d", i),
			TurnID:    fmt.Sprintf("t-%d", i),
			Kind:      "user",
			Text:      fmt.Sprintf("Question number %d with some extra context.", i),
			Completed: true,
		}
		asst := &chat.AgentRenderItem{
			ID:        fmt.Sprintf("a-%d", i),
			UIKey:     fmt.Sprintf("a-%d", i),
			TurnID:    fmt.Sprintf("t-%d", i),
			Kind:      "assistant",
			Text:      fmt.Sprintf("Detailed English answer %d explaining architecture, edge cases, and verification details across multiple lines so the timeline overflows vertically.", i),
			Completed: true,
		}
		items = append(items, u, asst)
		sv.IndexRenderItem(u)
		sv.IndexRenderItem(asst)
	}
	sv.Items = items
	sv.ContentSeq++
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Creating.PinnedBottom = true
	pv.Scroll.Y = 1e9
	tt.Frame()
	tt.Frame()

	// 1. While pinned at bottom, arriving async overlay keeps scroll pinned at bottom.
	last := items[len(items)-1]
	a.translation().ApplyExtensionOverlayEvent(chat.NewSessionOverlayTarget(sv, sessID), agentproto.SessionEvent{
		SessionID: sessID,
		ItemID:    last.ID,
		Type:      agentproto.SessionEventExtensionOverlay,
		Overlay: &agentproto.TurnItemOverlay{
			PluginID:    translationui.PluginID,
			Kind:        "assistant_translation",
			Status:      "ready",
			Translated:  "详细中文译文，包含多行解释以确保消息高度显著增长。\n\n第二段中文内容继续增加高度，用于验证自动贴底行为。",
			ReadingText: "详细中文译文，包含多行解释以确保消息高度显著增长。\n\n第二段中文内容继续增加高度，用于验证自动贴底行为。",
		},
	})
	tt.Frame()
	tt.Frame()
	if pv.Scroll.MaxY > 0 && pv.Scroll.MaxY-pv.Scroll.Y > 4 {
		t.Fatalf("expected TrackScroll to stay pinned at bottom after overlay arrival: Y=%.1f MaxY=%.1f", pv.Scroll.Y, pv.Scroll.MaxY)
	}

	// 2. When user scrolls up away from bottom, arriving async overlay MUST NOT yank them back down.
	if pv.Scroll.MaxY < 100 {
		t.Fatalf("expected scrollable timeline (MaxY >= 100), got MaxY=%.1f", pv.Scroll.MaxY)
	}
	pv.Scroll.Y = 20
	pv.Creating.PinnedBottom = false
	tt.Frame()
	savedY := pv.Scroll.Y

	prev := items[len(items)-3]
	a.translation().ApplyExtensionOverlayEvent(chat.NewSessionOverlayTarget(sv, sessID), agentproto.SessionEvent{
		SessionID: sessID,
		ItemID:    prev.ID,
		Type:      agentproto.SessionEventExtensionOverlay,
		Overlay: &agentproto.TurnItemOverlay{
			PluginID:    translationui.PluginID,
			Kind:        "assistant_translation",
			Status:      "ready",
			Translated:  "另一条异步到达的长中文译文，绝不应该把用户强制拉回底部。",
			ReadingText: "另一条异步到达的长中文译文，绝不应该把用户强制拉回底部。",
		},
	})
	tt.Frame()
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatal("expected scroll to remain unpinned when user scrolled up")
	}
	if pv.Scroll.Y > savedY+50 {
		t.Fatalf("expected TrackScroll not to yank user back to bottom: before=%.1f after=%.1f maxY=%.1f", savedY, pv.Scroll.Y, pv.Scroll.MaxY)
	}
}

func TestTranslationUIComposerSubmitPreservesDraftOnFailClosed(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = "http://127.0.0.1:1/v1"
	a.prefs.Translation.Model = "m1"

	// Server-hosted translation fails closed with ErrCodeTranslationFailed when translation
	// gateway hits quota/offline: agent.turn.* rejects without starting a turn, preserves
	// the user's unsent draft, lights up the composer error bar with Retry + Send Original,
	// and clicking Send Original forwards skip_translation: true.
	var startSkipFlags []bool
	if fg, ok := a.gateway().(*FakeGateway); ok {
		failTrans := func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeTranslationFailed, 502, "HTTP 429: usage limit reached")
		}
		fg.Handle("agent.turn.enqueue", failTrans)
		fg.Handle("agent.turn.start", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
			var in struct {
				SkipTranslation bool `json:"skip_translation"`
			}
			_ = json.Unmarshal(raw, &in)
			startSkipFlags = append(startSkipFlags, in.SkipTranslation)
			if !in.SkipTranslation {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeTranslationFailed, 502, "HTTP 429: usage limit reached")
			}
			return map[string]any{
				"session": sess,
				"turn_id": "t-skip-ok",
			}, nil
		})
	}

	// 1. Running session -> Queue button click preserves draft on fail-closed error and shows error bar.
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Draft = "这段运行中草稿在翻译失败时绝不能被清空"
	tt.Frame()
	if err := tt.Click(a.msg().AgentQueueButton()); err != nil {
		t.Fatalf("click Queue button: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if pv.Draft != "这段运行中草稿在翻译失败时绝不能被清空" {
		t.Fatalf("expected pv.draft preserved after Queue fail-closed submit, got %q", pv.Draft)
	}
	if !strings.Contains(pv.TransUI.Err, "HTTP 429: usage limit reached") {
		t.Fatalf("expected pv.transUI.Err populated after Queue fail-closed submit, got %q", pv.TransUI.Err)
	}

	// 2. Idle session -> Send button click preserves draft, keeps status idle (not session turnError),
	// renders Retry + Send Original, and Send Original sends skip_translation=true.
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "idle"
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")
	pv.TransUI.Err = ""
	pv.Draft = "这段空闲草稿在翻译失败时绝不能被清空"
	tt.Frame()
	if err := tt.Click(a.msg().AgentSend()); err != nil {
		t.Fatalf("click Send button: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if pv.Draft != "这段空闲草稿在翻译失败时绝不能被清空" {
		t.Fatalf("expected pv.draft preserved after Send fail-closed submit, got %q", pv.Draft)
	}
	if sv.TurnError != "" || sv.Status != "idle" {
		t.Fatalf("expected translation failure not to populate generic session turnError or leave error status, got status=%q err=%q", sv.Status, sv.TurnError)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "HTTP 429: usage limit reached") {
		t.Fatalf("expected composer translation error bar to render error reason, texts=%v", tt.Texts())
	}
	if err := tt.Click(a.msg().ChatTransSkipAndSend()); err != nil {
		t.Fatalf("click Send Original button: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if len(startSkipFlags) != 2 || startSkipFlags[0] || !startSkipFlags[1] {
		t.Fatalf("expected skip_translation sequence [false, true], got %v", startSkipFlags)
	}
	if pv.TransUI.Err != "" || pv.Draft != "" {
		t.Fatalf("expected composer error and draft cleared after Send Original, Err=%q draft=%q", pv.TransUI.Err, pv.Draft)
	}
}

func TestTranslationUICommentaryAndUserCitationsRenderOverlays(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	aBilingual := &chat.AgentRenderItem{
		ID:        "msg_18eb5df707f99cb800000063",
		UIKey:     "msg_18eb5df707f99cb800000063",
		TurnID:    "t-cit-0",
		Kind:      "assistant",
		Text:      "Sample Tool: The user guide says it never deletes or changes any local file, if true.",
		Completed: true,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:    translationui.PluginID,
				Kind:        "assistant_translation",
				Status:      "ready",
				Translated:  "示例工具：使用说明写着不删除、不改动任何本地文件，如果属实。",
				ReadingText: "示例工具：使用说明写着不删除、不改动任何本地文件，如果属实。",
			},
		},
	}
	uCited := &chat.AgentRenderItem{
		ID:        "u-cit-1",
		UIKey:     "u-cit-1",
		TurnID:    "t-cit-1",
		Kind:      "user",
		Text:      "Check @main.go for the bug",
		Completed: true,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:     translationui.PluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: "检查 @main.go 里的缺陷",
				Translated:   "Check @main.go for the bug",
			},
		},
	}
	comm := &chat.AgentRenderItem{
		ID:        "c-tr-1",
		UIKey:     "c-tr-1",
		TurnID:    "t-cit-1",
		Kind:      "commentary",
		Text:      "Let me inspect the entry point first before changing the handler.",
		Completed: true,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:    translationui.PluginID,
				Kind:        "assistant_translation",
				Status:      "ready",
				Translated:  "在修改处理函数之前，我先检查入口文件。",
				ReadingText: "在修改处理函数之前，我先检查入口文件。",
			},
		},
	}
	zhComment := "如果界面写着手动导入 实际是自动同步呢"
	enComment := "What if the screen says manual import while it actually syncs automatically?"
	origQuoteHref := citation.FormatHref(citation.Citation{
		Version:       1,
		EnvironmentID: "local",
		ThreadID:      sess.ID,
		MessageID:     "msg_18eb5df707f99cb800000063",
		Text:          "使用说明写着不删除、不改动任何本地文件",
		Comment:       &zhComment,
		Start:         5,
		End:           25,
		Prefix:        "示例工具：",
		Suffix:        "，如果属实。",
	})
	sentQuoteHref := citation.FormatHref(citation.Citation{
		Version:       1,
		EnvironmentID: "local",
		ThreadID:      sess.ID,
		MessageID:     "msg_18eb5df707f99cb800000063",
		Text:          "The user guide says it never deletes or changes any local file",
		Comment:       &enComment,
		Start:         5,
		End:           25,
		Prefix:        "",
		Suffix:        "",
	})
	sessRefTag := `<session_reference>{"session_id":"sess-ref-1","agent_type":"claude","server_id":"local","title":"历史讨论会话"}</session_reference>`
	origQuotePrompt := citation.ExpandForProvider("[Assistant quote](" + origQuoteHref + ") " + sessRefTag + "\n本质都是读取本地文件")
	sentQuotePrompt := citation.ExpandForProvider("[Assistant quote](" + sentQuoteHref + ") " + sessRefTag + "\nThe point is all about reading local files.")
	uQuote := &chat.AgentRenderItem{
		ID:        "u-cit-quote-1",
		UIKey:     "u-cit-quote-1",
		TurnID:    "t-cit-2",
		Kind:      "user",
		Text:      sentQuotePrompt,
		Completed: true,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:     translationui.PluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: origQuotePrompt,
				Translated:   sentQuotePrompt,
			},
		},
	}
	sv.Items = []*chat.AgentRenderItem{aBilingual, uCited, comm, uQuote}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "citation-quote-bilingual")

	// Cross-gateway SessionOverrides: toggling on one gateway ("sess-x") must match when viewed
	// via another gateway ("@hostid:node-a/sess-x"), and vice versa.
	a.prefs.Translation.DefaultEnabled = false
	a.prefs.Translation.AgentOverrides = map[string]bool{"codex": false}
	a.translation().SetSessionOverride("@hostid:node-a/sess-cross-gw", true)
	if !a.translation().EnabledFor("sess-cross-gw", "codex") || !a.translation().EnabledFor("@hostid:node-b/sess-cross-gw", "codex") {
		t.Fatalf("expected session override to match across gateways: %+v", a.prefs.Translation.SessionOverrides)
	}
	if !a.prefs.Translation.SessionOverrides["sess-cross-gw"] {
		t.Fatalf("expected canonical raw session key in SessionOverrides, got %+v", a.prefs.Translation.SessionOverrides)
	}
	a.prefs.Translation.DefaultEnabled = true

	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if gotRoots := len(pv.Citations.CitationMessageElementIDs["msg_18eb5df707f99cb800000063"]); gotRoots != 2 {
		t.Fatalf("expected bilingual assistant message to register both English and Chinese citation roots (2), got %d", gotRoots)
	}

	allText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(allText, "检查") {
		t.Fatalf("expected user bubble with @main.go citation to display Chinese original, texts=%v", tt.Texts())
	}
	if !strings.Contains(allText, "在修改处理函数之前，我先检查入口文件。") {
		t.Fatalf("expected commentary item to render Chinese translation overlay, texts=%v", tt.Texts())
	}
	if !strings.Contains(allText, "EN · The user guide says it never deletes or changes any local file") {
		t.Fatalf("expected citation quote card to render translated English quote in bilingual mode, texts=%v", tt.Texts())
	}
	if !strings.Contains(allText, zhComment) || !strings.Contains(allText, "EN · "+enComment) {
		t.Fatalf("expected citation card to render Chinese comment and clean English comment subtext, texts=%v", tt.Texts())
	}
	if !strings.Contains(allText, "本质都是读取本地文件") || !strings.Contains(allText, "EN · The point is all about reading local files.") {
		t.Fatalf("expected user bubble to render Chinese prose and clean English subtext without raw citation URL, texts=%v", tt.Texts())
	}
	if !strings.Contains(allText, "历史讨论会话") {
		t.Fatalf("expected <session_reference> chip to render title, texts=%v", tt.Texts())
	}
	for _, forbidden := range []string{"kong-citation://", "[Assistant quote]", "<assistant_citations>", "<session_reference>"} {
		if strings.Contains(allText, forbidden) {
			t.Fatalf("expected no raw %q leaked into rendered bubble texts, got:\n%s", forbidden, allText)
		}
	}

	// Click the Chinese citation card in Bilingual mode -> must locate and highlight inside the Chinese translation subtree.
	if err := tt.Click(a.msg().AgentCitationCardLabel()); err != nil {
		t.Fatalf("click citation card in Bilingual mode: %v", err)
	}
	tt.Frame()
	if pv.Citations.CitationHighlight.MessageID != "msg_18eb5df707f99cb800000063" || pv.Citations.CitationHighlight.Text != "使用说明写着不删除、不改动任何本地文件" {
		t.Fatalf("expected Bilingual citation click to highlight Chinese quote in translation subtree, got %+v", pv.Citations.CitationHighlight)
	}

	// Switch to English-only reading mode: card must display clean English quote + English comment (no leftover Chinese prefix/suffix)
	// and clicking it must locate and highlight the English original subtree.
	pv.Citations.CitationHighlight = citation.Citation{}
	pv.Citations.CitationHighlightAlt = nil
	a.prefs.Translation.ReadingMode = prefs.TranslationModeEnglish
	sv.ContentSeq++
	tt.Frame()
	enOnlyText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(enOnlyText, "The user guide says it never deletes or changes any local file") || !strings.Contains(enOnlyText, enComment) || !strings.Contains(enOnlyText, "The point is all about reading local files.") {
		t.Fatalf("expected English-only mode to display English citation quote, English comment, and English prose, texts=%v", tt.Texts())
	}
	if strings.Contains(enOnlyText, "示例工具") {
		t.Fatalf("expected no Chinese prefix/suffix or quote leaked in English-only mode, got:\n%s", enOnlyText)
	}
	for _, forbidden := range []string{"kong-citation://", "[Assistant quote]", "<assistant_citations>", "<session_reference>"} {
		if strings.Contains(enOnlyText, forbidden) {
			t.Fatalf("expected no raw %q leaked in English-only mode, got:\n%s", forbidden, enOnlyText)
		}
	}
	if err := tt.Click(a.msg().AgentCitationCardLabel()); err != nil {
		t.Fatalf("click citation card in English-only mode: %v", err)
	}
	tt.Frame()
	if pv.Citations.CitationHighlight.MessageID != "msg_18eb5df707f99cb800000063" {
		t.Fatalf("expected English-only citation click to reveal source message, got %+v", pv.Citations.CitationHighlight)
	}

	// Even when the translation plugin is turned off globally, previously translated user
	// bubbles must still display what the user originally wrote (Chinese), never English-only.
	a.prefs.Translation.Enabled = false
	sv.ContentSeq++
	tt.Frame()
	disabledText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(disabledText, "检查") || !strings.Contains(disabledText, "本质都是读取本地文件") {
		t.Fatalf("expected historical translated user bubbles to retain original Chinese when plugin is disabled, texts=%v", tt.Texts())
	}
}

func TestSelectionToolbarPluginRegistryAndTranslateAction(t *testing.T) {
	if got := translationui.SelectionDirection("You want the team feel while working alone."); got != "en_to_zh" {
		t.Fatalf("expected en_to_zh for English selection, got %q", got)
	}
	if got := translationui.SelectionDirection("修复 main.go 里的空指针检查"); got != "zh_to_en" {
		t.Fatalf("expected zh_to_en for Chinese selection, got %q", got)
	}

	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	gw := newFakeGateway("host:tr-sel")
	gw.Handle("plugin.translation.translate", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongrpc.MeshTranslateInvokeInput
		_ = json.Unmarshal(params, &in)
		if in.Op == "to_english" {
			return kongrpc.MeshTranslateInvokeOutput{Translated: "Fix the nil pointer check in main.go"}, nil
		}
		return kongrpc.MeshTranslateInvokeOutput{
			Translated:  "我明白了，你想要一个人也能有团队协作的感觉。",
			ReadingText: "我明白了，你想要一个人也能有团队协作的感觉。",
			Phrases: []agentproto.TranslationPhrase{
				{Expression: "team feel", Meaning: "团队协作的现场感", Example: "It captures the team feel offline."},
			},
		}, nil
	})
	a.setTestGateway(gw)
	tt.SetDark(false)
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.LearningEnabled = true
	doneCh := make(chan struct{}, 4)
	a.translation().DispatchMain = func(fn func()) {
		fn()
		select {
		case doneCh <- struct{}{}:
		default:
		}
	}

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "idle"
	item := &chat.AgentRenderItem{
		ID:        "a-sel-1",
		UIKey:     "a-sel-1",
		TurnID:    "t-sel-1",
		Kind:      "assistant",
		Phase:     "final_answer",
		Completed: true,
		Status:    "completed",
		Text:      "I understand. You want the team feel while working alone: a space that seems full of other people.",
	}
	sv.Items = []*chat.AgentRenderItem{item}
	sv.IndexRenderItem(item)
	sv.ContentSeq++

	// 1. Translation disabled: only Cite appears on selection.
	a.prefs.Translation.Enabled = false
	tt.Frame()
	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, "I understand. You want the team feel") {
			bounds, found = info.Bounds, true
			break
		}
	}
	if !found {
		t.Fatalf("assistant text not found in access tree")
	}
	selectRange := func() {
		tt.Press(bounds.X+12, bounds.Y+bounds.H/2)
		tt.Move(bounds.X+bounds.W*0.62, bounds.Y+bounds.H/2)
		tt.Release(bounds.X+bounds.W*0.62, bounds.Y+bounds.H/2)
		tt.Frame()
	}
	selectRange()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCiteSelection()); !ok {
		t.Fatal("expected Cite action in selection toolbar")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().ChatTransActionTranslate()); ok {
		t.Fatal("expected Translate action hidden when translation plugin is disabled")
	}

	// 2. Enable Phrase Translate + register an extra custom plugin action:
	// all registered actions appear together in the floating selection card.
	a.prefs.Translation.Enabled = true
	customInvoked := ""
	a.chatCtrl().RegisterChatSelectionAction(func(_ *chat.Controller, _ locales.Messages, _ *UIBlock, _ *chat.PaneView, sel chat.ChatSelectionContext) *chat.ChatSelectionAction {
		if sel.Text == "" {
			return nil
		}
		return &chat.ChatSelectionAction{
			ID:       "custom-explain",
			PluginID: "demo-plugin",
			Label:    "Explain",
			Order:    30,
			OnInvoke: func(_ *ui.Context, _ *UIBlock, _ *chat.PaneView, sel chat.ChatSelectionContext) {
				customInvoked = sel.Text
			},
		}
	})
	tt.Frame()
	citeBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCiteSelection())
	if !ok {
		t.Fatal("expected Cite button when plugin enabled")
	}
	trBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().ChatTransActionTranslate())
	if !ok {
		t.Fatalf("expected Translate action registered into selection toolbar, texts=%v", tt.Texts())
	}
	expBtn, ok := tt.AccessByRole(ui.RoleButton, "Explain")
	if !ok {
		t.Fatalf("expected custom plugin action Explain in selection toolbar, texts=%v", tt.Texts())
	}
	if !(citeBtn.Bounds.X < trBtn.Bounds.X && trBtn.Bounds.X < expBtn.Bounds.X) {
		t.Fatalf("expected deterministic horizontal action order Cite < Translate < Explain, got cite=%+v tr=%+v exp=%+v", citeBtn.Bounds, trBtn.Bounds, expBtn.Bounds)
	}
	saveTranslationPreviewPNG(t, tt, "05-selection-multi-action-card")

	// Clicking custom plugin action invokes its handler with selected text.
	click(t, tt, "Explain")
	tt.Frame()
	if !strings.Contains(customInvoked, "understand") && !strings.Contains(customInvoked, "team") {
		t.Fatalf("expected custom plugin selection action to receive selected text, got %q", customInvoked)
	}

	// 3. Clicking Translate opens anchored popover, runs async translation, shows
	// Chinese result + expressions, supports Copy, and closes on Escape.
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	click(t, tt, a.msg().ChatTransActionTranslate())
	tt.Frame()
	waitDone := func(label string) {
		deadline := time.After(3 * time.Second)
		for pv.TransUI.SelectionPopup != nil && pv.TransUI.SelectionPopup.Loading {
			select {
			case <-doneCh:
			case <-deadline:
				t.Fatalf("timed out waiting for %s", label)
			}
		}
	}
	waitDone("selection translation completion")
	tt.Frame()

	if pv.TransUI.SelectionPopup == nil || pv.TransUI.SelectionPopup.Loading {
		t.Fatalf("expected completed selection translation popup, got %+v", pv.TransUI.SelectionPopup)
	}
	if _, ok := tt.AccessByRole(ui.RolePopup, a.msg().ExtTransName()); !ok {
		t.Fatalf("expected selection translation popup role, texts=%v", tt.Texts())
	}
	allPopupText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(allPopupText, "一个人也能有团队协作的感觉") {
		t.Fatalf("expected translated Chinese text in selection popup, texts=%v", tt.Texts())
	}
	if !strings.Contains(allPopupText, "team feel") {
		t.Fatalf("expected expression breakdown in selection popup, texts=%v", tt.Texts())
	}
	saveTranslationPreviewPNG(t, tt, "06-selection-translate-popover")

	// Copy button copies translated text to clipboard.
	click(t, tt, a.msg().ServerCopy())
	tt.Frame()
	if got := tt.Clipboard(); !strings.Contains(got, "一个人也能有团队协作的感觉") {
		t.Fatalf("expected Copy button to copy translation to clipboard, got %q", got)
	}

	// Escape dismisses the floating translation popup cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pv.TransUI.SelectionPopup != nil {
		t.Fatal("expected Escape to dismiss selection translation popup")
	}

	// 4. Reverse direction (Chinese -> English) works on demand.
	a.translation().StartPaneSelection(a.selectionTranslationTargetNode(nil, pv, ""), &pv.TransUI, "修复 main.go 里的空指针检查", bounds)
	waitDone("reverse selection translation")
	if pv.TransUI.SelectionPopup == nil || pv.TransUI.SelectionPopup.Direction != "zh_to_en" ||
		!strings.Contains(pv.TransUI.SelectionPopup.Translation, "Fix the nil pointer check") {
		t.Fatalf("expected zh_to_en translation result, got %+v", pv.TransUI.SelectionPopup)
	}
}

func TestTranslationHoverButtonSendsForceFalseAndAdvancedCacheRowClears(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.DefaultEnabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual

	var (
		mu         sync.Mutex
		gotForce   = true
		hoverCalls int
	)
	a.gw.Client.(*FakeGateway).Handle("plugin.translation.retranslate_item", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongrpc.TranslationRetranslateInput
		_ = json.Unmarshal(params, &in)
		mu.Lock()
		gotForce = in.Force
		hoverCalls++
		mu.Unlock()
		return agentproto.TurnItemOverlay{
			PluginID:    translationui.PluginID,
			Kind:        "assistant_translation",
			Status:      "ready",
			Translated:  "命中服务端缓存的译文。",
			ReadingText: "命中服务端缓存的译文。",
			UpdatedAtMs: time.Now().UnixMilli(),
		}, nil
	})
	a.translation().DispatchMain = func(fn func()) { fn() }

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")
	item := &chat.AgentRenderItem{
		ID:        "a-hover-cache-1",
		UIKey:     "a-hover-cache-1",
		TurnID:    "t-hover-1",
		Kind:      "assistant",
		Text:      "Previously translated response.",
		Completed: true,
		Status:    "completed",
	}
	sv.Items = []*chat.AgentRenderItem{item}
	sv.IndexRenderItem(item)
	sv.ContentSeq++
	tt.Frame()

	tx := a.msg()
	click(t, tt, tx.ChatTransActionTranslate())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := hoverCalls > 0
		mu.Unlock()
		if done && item.ExtensionOverlays[translationui.PluginID] != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	mu.Lock()
	wasForce := gotForce
	calls := hoverCalls
	mu.Unlock()
	if calls != 1 || wasForce {
		t.Fatalf("expected hover button to send Force=false once, calls=%d force=%v", calls, wasForce)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "命中服务端缓存的译文。") {
		t.Fatalf("expected cached hover translation rendered, texts=%v", tt.Texts())
	}

	// Advanced settings card shows cache count and Clear Cache resets it via RPC.
	a2 := newApp()
	a2.motion = int(kit.MotionOff)
	a2.winLifecycle.runtimeReady = true
	a2.translation().DispatchMain = func(fn func()) { fn() }

	var (
		cacheMu      sync.Mutex
		cachedCount  int64 = 12
		clearedCount int
	)
	gw2 := newFakeGateway("host:mac-adv-cache")
	gw2.Handle("plugin.translation.cache.stats", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		cacheMu.Lock()
		n := cachedCount
		cacheMu.Unlock()
		return kongrpc.TranslationCacheStatsOutput{Entries: n}, nil
	})
	gw2.Handle("plugin.translation.cache.clear", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		cacheMu.Lock()
		n := cachedCount
		cachedCount = 0
		clearedCount++
		cacheMu.Unlock()
		return kongrpc.TranslationCacheClearOutput{Cleared: n}, nil
	})
	a2.setTestGateway(gw2)
	a2.prefs.Interface.Language = "zh-Hans"
	a2.prefs.Translation.Enabled = true
	tx2 := a2.msg()

	tt2 := ui.NewTester(func(c *ui.Context) {
		p := a2.previewPalette(c.Theme().Dark)
		ui.Box(c).Fill().Padding(16).Background(p.Canvas).Children(func() {
			ui.Column(c).FillWidth().Gap(12).Children(func() {
				a2.translation().RenderSettingsAdvancedCard(c, p, c.Theme().Surface)
			})
		})
	}, 780, 420)
	tt2.Frame()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a2.translation().Mu.Lock()
		loaded := a2.translation().CacheState.Loaded
		a2.translation().Mu.Unlock()
		if loaded {
			break
		}
		time.Sleep(15 * time.Millisecond)
		tt2.Frame()
	}
	tt2.Frame()
	joined := strings.Join(tt2.Texts(), "\n")
	if !strings.Contains(joined, tx2.ExtTransCacheLabel()) || !strings.Contains(joined, tx2.ExtTransCacheCountFmt("12")) {
		t.Fatalf("expected cache label and count 12, texts=%v", tt2.Texts())
	}
	saveTranslationTestPNG(t, tt2, "04c-settings-advanced-cache-zh")

	if err := tt2.Click(tx2.ExtTransCacheClear()); err != nil {
		t.Fatalf("failed to click Clear Cache: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cacheMu.Lock()
		done := clearedCount > 0
		cacheMu.Unlock()
		a2.translation().Mu.Lock()
		entries := a2.translation().CacheState.Entries
		clearing := a2.translation().CacheState.Clearing
		a2.translation().Mu.Unlock()
		if done && !clearing && entries == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
		tt2.Frame()
	}
	tt2.Frame()
	if !strings.Contains(strings.Join(tt2.Texts(), "\n"), tx2.ExtTransCacheEmpty()) {
		t.Fatalf("expected empty cache label after clearing, texts=%v", tt2.Texts())
	}
	saveTranslationTestPNG(t, tt2, "04d-settings-advanced-cache-cleared-zh")
}

func TestTranslationOriginalPromptSavedAndRestoredOnReedit(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual

	// 1. Rollback / Re-edit a sent translated message restores OriginalText
	// even when ReadingMode is English OR Translation is later turned off.
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Status = "idle"
	a.chatCtrl().SetAgentSessionStatus(sessID, "idle", "")
	origPrompt := "帮我排查一下 main.go 的超时重试逻辑"
	sentPrompt := "Help me debug the timeout retry logic in main.go"
	userItem := &chat.AgentRenderItem{
		ID:        "u-reedit-1",
		UIKey:     "u-reedit-1",
		TurnID:    "turn-reedit-1",
		Kind:      "user",
		Text:      sentPrompt,
		Completed: true,
		Status:    "completed",
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:     translationui.PluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: origPrompt,
				Translated:   sentPrompt,
			},
		},
	}
	sv.Items = []*chat.AgentRenderItem{userItem}
	sv.IndexRenderItem(userItem)
	sv.ContentSeq++
	tt.Frame()

	// Switch to English-only reading mode AND disable translation plugin:
	// rollback/re-edit must STILL restore the user's original Chinese prompt.
	a.prefs.Translation.ReadingMode = prefs.TranslationModeEnglish
	a.prefs.Translation.Enabled = false
	a.chatCtrl().AgentOpenRollbackConfirm(blkID, sv, userItem)
	st := &a.chatCtrl().State.MediaModals.RollbackConfirm
	if !st.Open {
		t.Fatal("expected rollback confirm dialog to open")
	}
	if st.Restore.Text != origPrompt {
		t.Fatalf("expected rollback restore text to be original prompt %q, got %q", origPrompt, st.Restore.Text)
	}
	a.chatCtrl().AgentRestoreDraft(sessID, &st.Restore)
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if pv.Draft != origPrompt {
		t.Fatalf("expected composer draft populated with original prompt %q on re-edit, got %q", origPrompt, pv.Draft)
	}
	st.Open = false
	pv.Draft = ""

	// 2. Edit a queued follow-up message restores OriginalText instead of translated English.
	a.prefs.Translation.Enabled = true
	queuedOrig := "顺便给这部分补一下单元测试"
	queuedSent := "Also add unit tests for this part"
	a.translation().RecordPendingUser(sessID, blkID, queuedSent, &agentproto.TurnItemOverlay{
		PluginID:     translationui.PluginID,
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: queuedOrig,
		Translated:   queuedSent,
	}, "")
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{{
		ID:     "opt-queue-reedit-1",
		Prompt: queuedSent,
	}}
	a.chatCtrl().AgentEditQueuedTurn(nil, blkID, sessID, "opt-queue-reedit-1")
	if pv.TriggerUI.PendingTextReplace == nil || pv.TriggerUI.PendingTextReplace.Text != queuedOrig {
		t.Fatalf("expected queued turn re-edit to populate original prompt %q, got %+v", queuedOrig, pv.TriggerUI.PendingTextReplace)
	}
	pv.Draft = ""
	pv.TriggerUI.PendingTextReplace = nil

	// 3. Send/RPC failure after translation restores OriginalText to composer.
	failOrig := "检查连接池是否有泄漏"
	failSent := "Check if the connection pool has a leak"
	a.translation().RecordPendingUser(sessID, blkID, failSent, &agentproto.TurnItemOverlay{
		PluginID:     translationui.PluginID,
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: failOrig,
		Translated:   failSent,
	}, "")
	a.chatCtrl().RestoreAgentTurnDraftOnError(sessID, blkID, failSent, nil, nil, nil, nil)
	if pv.Draft != failOrig {
		t.Fatalf("expected RPC failure restore to populate original prompt %q, got %q", failOrig, pv.Draft)
	}

	// 4. Server-attached user overlay renders original prompt text via UserOriginalPromptForItem.
	serverUser := &chat.AgentRenderItem{
		ID:        "msg-server-42",
		TurnID:    "turn-42",
		Kind:      "user",
		Text:      failSent,
		Completed: true,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:     translationui.PluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: failOrig,
				Translated:   failSent,
			},
		},
	}
	if got := translationui.UserOriginalPromptForItem(chat.TranslationItemSnapshot(serverUser)); got != failOrig {
		t.Fatalf("UserOriginalPromptForItem = %q, want %q", got, failOrig)
	}
}

func TestSelectionTranslationCancelsRPCOnDismiss(t *testing.T) {
	started := make(chan struct{}, 2)
	releaseFirst := make(chan struct{})
	canceledOnServer := make(chan struct{}, 2)
	reqNum := 0

	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	gw := newFakeGateway("host:tr-cancel")
	gw.Handle("plugin.translation.translate", func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		reqNum++
		cur := reqNum
		started <- struct{}{}
		if cur == 1 {
			select {
			case <-releaseFirst:
				return kongrpc.MeshTranslateInvokeOutput{
					Translated:  "资源超限诊断：缓存未及时释放。",
					ReadingText: "资源超限诊断：缓存未及时释放。",
				}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		<-ctx.Done()
		canceledOnServer <- struct{}{}
		return nil, ctx.Err()
	})
	a.setTestGateway(gw)

	tt.SetDark(false)
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.LearningEnabled = false

	uiUpdateCh := make(chan struct{}, 16)
	a.translation().DispatchMain = func(fn func()) {
		fn()
		select {
		case uiUpdateCh <- struct{}{}:
		default:
		}
	}

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "a-stream-1", UIKey: "a-stream-1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Resource Breach Diagnosis\n1. Cause of the Memory Spike (3.09 GB / ~2.88 GiB vs 2.00 GiB limit)"},
	}
	sv.ContentSeq++
	tt.Frame()

	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	a.translation().StartPaneSelection(a.selectionTranslationTargetNode(nil, pv, ""), &pv.TransUI, sv.Items[0].Text, ui.Rect{X: 320, Y: 70, W: 360, H: 24})

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for selection translate RPC start")
	}
	tt.Frame()
	if pv.TransUI.SelectionPopup == nil || !pv.TransUI.SelectionPopup.Loading {
		t.Fatalf("expected popup loading while server RPC is in flight, got %+v", pv.TransUI.SelectionPopup)
	}
	joinedMid := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joinedMid, a.msg().ChatTransTranslating()) || !strings.Contains(joinedMid, "EN → 中文") {
		t.Fatalf("expected translating indicator and EN → 中文 badge, texts=%v", tt.Texts())
	}

	// Complete first RPC cleanly.
	close(releaseFirst)
	deadline := time.After(3 * time.Second)
	for pv.TransUI.SelectionPopup != nil && pv.TransUI.SelectionPopup.Loading {
		select {
		case <-uiUpdateCh:
		case <-deadline:
			t.Fatal("timed out waiting for RPC completion")
		}
	}
	tt.Frame()
	if !strings.Contains(pv.TransUI.SelectionPopup.Translation, "缓存未及时释放") {
		t.Fatalf("expected completed translation text, got %q", pv.TransUI.SelectionPopup.Translation)
	}

	// Second request dismissed via Escape -> cancels in-flight RPC context immediately.
	a.translation().StartPaneSelection(a.selectionTranslationTargetNode(nil, pv, ""), &pv.TransUI, "Long technical diagnosis report to cancel mid-stream.", ui.Rect{X: 320, Y: 70, W: 360, H: 24})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second RPC start")
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pv.TransUI.SelectionPopup != nil {
		t.Fatal("expected Escape to dismiss selection popup")
	}
	select {
	case <-canceledOnServer:
	case <-time.After(3 * time.Second):
		t.Fatal("expected dismissing selection popup to cancel in-flight RPC context")
	}
}

// renderTranslationSettingsCard renders Kong's built-in Phrase Translate plugin card
// inside Settings -> Plugins & Tools -> Phrase Translate subpage.
func (a *app) renderTranslationSettingsCard(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	prefDoc := &a.prefs
	tp := &prefDoc.Translation
	commitTrans := func() {
		a.preferencesChanged()
	}
	a.translation().RenderSettingsMainCard(c, p, card)
	if !tp.Enabled {
		return
	}
	ui.Column(c.Key("ext-bundle-card-translation-prefs")).FillWidth().Padding(0, 16, 12, 16).Gap(10).Children(func() {
		ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))

		// Per-Agent (engine) default enablement multi-select dropdown
		ui.Row(c.Key("ext-trans-agents-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransAgentsLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransAgentsDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			a.translation().RenderAgentsMultiSelect(c, t, p, tx, tp)
		})

		// Reading Mode & Expression Learning toggles
		ui.Row(c.Key("ext-trans-mode-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransReadingModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransReadingModeDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			modeSel := tp.ReadingMode
			sel := kit.SettingsSelect(c.Key("ext-trans-mode-sel"), &modeSel, []kit.SelectOption{
				{Value: prefs.TranslationModeBilingual, Label: tx.ExtTransModeBilingual()},
				{Value: prefs.TranslationModeChinese, Label: tx.ExtTransModeChinese()},
				{Value: prefs.TranslationModeEnglish, Label: tx.ExtTransModeEnglish()},
			})
			sel.OnChange(func() {
				tp.ReadingMode = modeSel
				tp.Normalize()
				commitTrans()
				a.invalidateAllWindows()
			})
		})

		ui.Row(c.Key("ext-trans-learn-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransLearningLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransLearningDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			learnVal := tp.LearningEnabled
			sw := kit.SettingsSwitchKeyed(c.Key("ext-trans-learn-sw"), &learnVal).Label(tx.ExtTransLearningLabel())
			sw.OnChange(func() {
				tp.LearningEnabled = learnVal
				commitTrans()
				a.invalidateAllWindows()
			})
		})

		if tp.LearningEnabled {
			ui.Row(c.Key("ext-trans-learn-exp-row")).FillWidth().MinHeight(32).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, tx.ExtTransLearningExpandedLabel()).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0)
				expVal := tp.LearningExpanded
				sw := kit.SettingsSwitchKeyed(c.Key("ext-trans-learn-exp-sw"), &expVal).Label(tx.ExtTransLearningExpandedLabel())
				sw.OnChange(func() {
					tp.LearningExpanded = expVal
					commitTrans()
					a.invalidateAllWindows()
				})
			})
		}

		// Upstream reference
		ui.Row(c.Key("ext-trans-ref-row")).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			srcBtn := kit.SettingsButton(c, "ext-trans-src-btn", p, tx.ExtTransReferenceRepo())
			srcBtn.OnClick(func() {
				if a.winLifecycle.runtimeReady {
					go func() { _ = mygo.Shell.OpenExternal("https://github.com/kilingzhang/phrase") }()
				}
			})
		})
	})
}
