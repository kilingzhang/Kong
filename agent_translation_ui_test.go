package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/citation"
	"kong/internal/kongd"
	"kong/internal/testpreview"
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
	a.motion = int(motionOff)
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
	a.prefs.Translation.ReadingMode = translationModeBilingual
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
	pv := a.agent.ensurePaneView(blkID)
	pv.transScopeMenuOpen = true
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
	agentLabel := translationEngineDisplayLabel(agentsvc.EngineCodex)
	agDefaultLbl := tx.ChatTransScopeAgentDefaultFmt(agentLabel)

	// 1. Current-session toggle switch (true -> false -> true auto-clears override)
	if !a.translationEnabledFor(sessID, agentsvc.EngineCodex) {
		t.Fatal("expected translation active initially")
	}
	clickSwitchByLabel(tx.ChatTransSessionToggleLabel())
	if a.translationEnabledFor(sessID, agentsvc.EngineCodex) {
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
	if !a.translationEnabledFor(sessID, agentsvc.EngineCodex) {
		t.Fatal("expected second session switch click to re-enable translation")
	}
	if a.translationScopeSource(sessID, agentsvc.EngineCodex) == "session" {
		t.Fatal("expected matching session toggle to automatically clear stale session override")
	}

	// 2. Agent default switch (true -> false -> true)
	wasAgentOn := a.translationAgentEnabled(agentsvc.EngineCodex)
	clickSwitchByLabel(agDefaultLbl)
	if a.translationAgentEnabled(agentsvc.EngineCodex) == wasAgentOn {
		t.Fatal("expected agent default switch click to toggle agent override")
	}
	clickSwitchByLabel(agDefaultLbl)
	if a.translationAgentEnabled(agentsvc.EngineCodex) != wasAgentOn {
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
	pv.draft = "帮我检查一下超时逻辑"
	pv.transErr = "connection refused"
	pv.transFailedDraft = pv.draft
	tt.Frame()
	if _, ok := tt.Find(tx.ChatTransRetry()); !ok {
		t.Fatalf("expected Retry Translation button on input failure, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find(tx.ChatTransSkipAndSend()); !ok {
		t.Fatalf("expected Send Original button on input failure, texts=%v", tt.Texts())
	}
	if pv.draft != "帮我检查一下超时逻辑" {
		t.Fatalf("expected draft preserved on input failure, got %q", pv.draft)
	}
	saveTranslationPreviewPNG(t, tt, "01-side-orb-popover-and-error")
	pv.transScopeMenuOpen = false
	pv.transErr = ""
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "01b-side-orb-resting")

	// Toggle session override off via helper and confirm strip updates.
	a.setTranslationSessionOverride(sessID, false)
	tt.Frame()
	if a.translationEnabledFor(sessID, agentsvc.EngineCodex) {
		t.Fatal("expected session override false to take effect")
	}
}

func TestTranslationUITimelineBilingualChineseEnglishAndExpressions(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = translationModeBilingual
	a.prefs.Translation.LearningEnabled = true
	a.prefs.Translation.LearningExpanded = false
	tx := a.msg()

	sv := a.agent.ensureSessionView(sessID)
	sv.status = "idle"
	sv.activeTurnID = ""
	if cur, ok := a.agentFindSession(sessID); ok {
		cur.Status = "idle"
		a.setAgentSessionStatus(sessID, "idle", "")
	}
	uItem := &agentRenderItem{
		ID:        "u-tr-1",
		uiKey:     "u-tr-1",
		TurnID:    "t-1",
		Kind:      "user",
		Text:      "Fix the nil check in main.go",
		Completed: true,
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: {
				PluginID:     translationPluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: "修复 main.go 里的空指针检查",
				Translated:   "Fix the nil check in main.go",
			},
		},
	}
	aItem := &agentRenderItem{
		ID:        "a-tr-1",
		uiKey:     "a-tr-1",
		TurnID:    "t-1",
		Kind:      "assistant",
		Text:      "We can short-circuit the check early to avoid the nil dereference.",
		Completed: true,
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: {
				PluginID:    translationPluginID,
				Kind:        "assistant_translation",
				Status:      "ready",
				Translated:  "我们可以提前短路返回以避免空指针解引用。",
				ReadingText: "我们可以提前短路返回以避免空指针解引用。",
				Phrases: []agentsvc.TranslationPhrase{
					{
						Expression: "short-circuit",
						Meaning:    "短路提前返回",
						Example:    "Let's short-circuit when the cache hits.",
					},
				},
			},
		},
	}
	untranslatedItem := &agentRenderItem{
		ID:        "a-old-1",
		uiKey:     "a-old-1",
		TurnID:    "t-2",
		Kind:      "assistant",
		Text:      "Historical English reply before enabling translation.",
		Completed: true,
	}
	sv.items = []*agentRenderItem{uItem, aItem, untranslatedItem}
	sv.indexRenderItem(uItem)
	sv.indexRenderItem(aItem)
	sv.indexRenderItem(untranslatedItem)
	sv.contentSeq++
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
	pv := a.agent.ensurePaneView(blkID)
	if pv.transExprExpanded == nil {
		pv.transExprExpanded = make(map[string]bool)
	}
	pv.transExprExpanded["a-tr-1"] = true
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "短路提前返回") {
		t.Fatalf("expected expanded expression meaning, texts=%v", tt.Texts())
	}
	saveTranslationPreviewPNG(t, tt, "03-timeline-expressions-expanded")

	// Switch to English mode: Chinese translation block should hide.
	a.prefs.Translation.ReadingMode = translationModeEnglish
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "我们可以提前短路返回以避免空指针解引用。") {
		t.Fatalf("expected Chinese block hidden in English mode, texts=%v", tt.Texts())
	}

	// Switch to Chinese mode: untranslated historical item must fall back to English (never blank).
	a.prefs.Translation.ReadingMode = translationModeChinese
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
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.gw.mu.Lock()
	nc := a.gw.nodeConfigs[localServerID]
	nc.Translation.HasAPIKey = true
	a.gw.nodeConfigs[localServerID] = nc
	a.gw.mu.Unlock()
	a.translation.hasAPIKey = true
	a.translation.draftsInitialized = true
	a.translation.draftsTargetID = localServerID
	a.translation.models = []string{"auto/deepseek-v4.1-flash", "gpt-4o-mini"}
	a.translation.autoResolvedModel = "auto/deepseek-v4.1-flash"
	a.extUI.catalog = kongd.BuiltInExtensionCatalog()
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
	if !a.translation.agentsMenuOpen {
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
	if !a.translation.agentsMenuOpen {
		t.Fatal("expected multi-select dropdown to remain open after toggling an item")
	}
	if a.translationAgentEnabled(agentsvc.EngineClaude) {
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
	if !a.translationAgentEnabled(agentsvc.EngineCodex) || a.translationAgentEnabled(agentsvc.EngineCursor) {
		t.Fatal("expected only Codex enabled after Clear + Codex")
	}
	// Escape closes the dropdown.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.translation.agentsMenuOpen {
		t.Fatal("expected Escape to close Agents multi-select dropdown")
	}
}

func TestTranslationTrackScrollPinAndUnpinOnAsyncOverlay(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = translationModeBilingual

	sv := a.agent.ensureSessionView(sessID)
	var items []*agentRenderItem
	for i := 0; i < 12; i++ {
		u := &agentRenderItem{
			ID:        fmt.Sprintf("u-%d", i),
			uiKey:     fmt.Sprintf("u-%d", i),
			TurnID:    fmt.Sprintf("t-%d", i),
			Kind:      "user",
			Text:      fmt.Sprintf("Question number %d with some extra context.", i),
			Completed: true,
		}
		asst := &agentRenderItem{
			ID:        fmt.Sprintf("a-%d", i),
			uiKey:     fmt.Sprintf("a-%d", i),
			TurnID:    fmt.Sprintf("t-%d", i),
			Kind:      "assistant",
			Text:      fmt.Sprintf("Detailed English answer %d explaining architecture, edge cases, and verification details across multiple lines so the timeline overflows vertically.", i),
			Completed: true,
		}
		items = append(items, u, asst)
		sv.indexRenderItem(u)
		sv.indexRenderItem(asst)
	}
	sv.items = items
	sv.contentSeq++
	pv := a.agent.ensurePaneView(blkID)
	pv.pinnedBottom = true
	pv.scroll.Y = 1e9
	tt.Frame()
	tt.Frame()

	// 1. While pinned at bottom, arriving async overlay keeps scroll pinned at bottom.
	last := items[len(items)-1]
	a.applyAgentExtensionOverlayEvent(sv, agentsvc.SessionEvent{
		SessionID: sessID,
		ItemID:    last.ID,
		Type:      agentsvc.SessionEventExtensionOverlay,
		Overlay: &agentsvc.TurnItemOverlay{
			PluginID:    translationPluginID,
			Kind:        "assistant_translation",
			Status:      "ready",
			Translated:  "详细中文译文，包含多行解释以确保消息高度显著增长。\n\n第二段中文内容继续增加高度，用于验证自动贴底行为。",
			ReadingText: "详细中文译文，包含多行解释以确保消息高度显著增长。\n\n第二段中文内容继续增加高度，用于验证自动贴底行为。",
		},
	})
	tt.Frame()
	tt.Frame()
	if pv.scroll.MaxY > 0 && pv.scroll.MaxY-pv.scroll.Y > 4 {
		t.Fatalf("expected TrackScroll to stay pinned at bottom after overlay arrival: Y=%.1f MaxY=%.1f", pv.scroll.Y, pv.scroll.MaxY)
	}

	// 2. When user scrolls up away from bottom, arriving async overlay MUST NOT yank them back down.
	if pv.scroll.MaxY < 100 {
		t.Fatalf("expected scrollable timeline (MaxY >= 100), got MaxY=%.1f", pv.scroll.MaxY)
	}
	pv.scroll.Y = 20
	pv.pinnedBottom = false
	tt.Frame()
	savedY := pv.scroll.Y

	prev := items[len(items)-3]
	a.applyAgentExtensionOverlayEvent(sv, agentsvc.SessionEvent{
		SessionID: sessID,
		ItemID:    prev.ID,
		Type:      agentsvc.SessionEventExtensionOverlay,
		Overlay: &agentsvc.TurnItemOverlay{
			PluginID:    translationPluginID,
			Kind:        "assistant_translation",
			Status:      "ready",
			Translated:  "另一条异步到达的长中文译文，绝不应该把用户强制拉回底部。",
			ReadingText: "另一条异步到达的长中文译文，绝不应该把用户强制拉回底部。",
		},
	})
	tt.Frame()
	tt.Frame()
	if pv.pinnedBottom {
		t.Fatal("expected scroll to remain unpinned when user scrolled up")
	}
	if pv.scroll.Y > savedY+50 {
		t.Fatalf("expected TrackScroll not to yank user back to bottom: before=%.1f after=%.1f maxY=%.1f", savedY, pv.scroll.Y, pv.scroll.MaxY)
	}
}

func TestTranslationUIComposerSubmitPreservesDraftOnFailClosed(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = "http://127.0.0.1:1/v1"
	a.prefs.Translation.Model = "m1"

	// Server-hosted translation fails closed on unreachable local translation gateway:
	// the gateway rejects agent.turn.enqueue / agent.turn.start with an error, and
	// the stateless client must preserve the user's unsent draft.
	if fg, ok := a.gateway().(*FakeGateway); ok {
		failTrans := func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
			return nil, fmt.Errorf("translation gateway unreachable: dial tcp 127.0.0.1:1: connection refused")
		}
		fg.Handle("agent.turn.enqueue", failTrans)
		fg.Handle("agent.turn.start", failTrans)
	}

	// 1. Running session -> Queue button click preserves draft on fail-closed error.
	pv := a.agent.ensurePaneView(blkID)
	pv.draft = "这段运行中草稿在翻译失败时绝不能被清空"
	tt.Frame()
	if err := tt.Click(a.msg().AgentQueueButton()); err != nil {
		t.Fatalf("click Queue button: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if pv.draft != "这段运行中草稿在翻译失败时绝不能被清空" {
		t.Fatalf("expected pv.draft preserved after Queue fail-closed submit, got %q", pv.draft)
	}

	// 2. Idle session -> Send button click preserves draft on fail-closed error.
	sv := a.agent.ensureSessionView(sess.ID)
	sv.status = "idle"
	a.setAgentSessionStatus(sess.ID, "idle", "")
	pv.transErr = ""
	pv.draft = "这段空闲草稿在翻译失败时绝不能被清空"
	tt.Frame()
	if err := tt.Click(a.msg().AgentSend()); err != nil {
		t.Fatalf("click Send button: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if pv.draft != "这段空闲草稿在翻译失败时绝不能被清空" {
		t.Fatalf("expected pv.draft preserved after Send fail-closed submit, got %q", pv.draft)
	}
}

func TestTranslationUICommentaryAndUserCitationsRenderOverlays(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = translationModeBilingual

	sv := a.agent.ensureSessionView(sess.ID)
	aBilingual := &agentRenderItem{
		ID:        "msg_18eb5df707f99cb800000063",
		uiKey:     "msg_18eb5df707f99cb800000063",
		TurnID:    "t-cit-0",
		Kind:      "assistant",
		Text:      "Sample Tool: The user guide says it never deletes or changes any local file, if true.",
		Completed: true,
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: {
				PluginID:    translationPluginID,
				Kind:        "assistant_translation",
				Status:      "ready",
				Translated:  "示例工具：使用说明写着不删除、不改动任何本地文件，如果属实。",
				ReadingText: "示例工具：使用说明写着不删除、不改动任何本地文件，如果属实。",
			},
		},
	}
	uCited := &agentRenderItem{
		ID:        "u-cit-1",
		uiKey:     "u-cit-1",
		TurnID:    "t-cit-1",
		Kind:      "user",
		Text:      "Check @main.go for the bug",
		Completed: true,
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: {
				PluginID:     translationPluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: "检查 @main.go 里的缺陷",
				Translated:   "Check @main.go for the bug",
			},
		},
	}
	comm := &agentRenderItem{
		ID:        "c-tr-1",
		uiKey:     "c-tr-1",
		TurnID:    "t-cit-1",
		Kind:      "commentary",
		Text:      "Let me inspect the entry point first before changing the handler.",
		Completed: true,
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: {
				PluginID:    translationPluginID,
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
	uQuote := &agentRenderItem{
		ID:        "u-cit-quote-1",
		uiKey:     "u-cit-quote-1",
		TurnID:    "t-cit-2",
		Kind:      "user",
		Text:      sentQuotePrompt,
		Completed: true,
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: {
				PluginID:     translationPluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: origQuotePrompt,
				Translated:   sentQuotePrompt,
			},
		},
	}
	sv.items = []*agentRenderItem{aBilingual, uCited, comm, uQuote}
	for _, it := range sv.items {
		sv.indexRenderItem(it)
	}
	sv.contentSeq++
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "citation-quote-bilingual")

	// Cross-gateway SessionOverrides: toggling on one gateway ("sess-x") must match when viewed
	// via another gateway ("@hostid:node-a/sess-x"), and vice versa.
	a.prefs.Translation.DefaultEnabled = false
	a.prefs.Translation.AgentOverrides = map[string]bool{"codex": false}
	a.setTranslationSessionOverride("@hostid:node-a/sess-cross-gw", true)
	if !a.translationEnabledFor("sess-cross-gw", "codex") || !a.translationEnabledFor("@hostid:node-b/sess-cross-gw", "codex") {
		t.Fatalf("expected session override to match across gateways: %+v", a.prefs.Translation.SessionOverrides)
	}
	if !a.prefs.Translation.SessionOverrides["sess-cross-gw"] {
		t.Fatalf("expected canonical raw session key in SessionOverrides, got %+v", a.prefs.Translation.SessionOverrides)
	}
	a.prefs.Translation.DefaultEnabled = true

	pv := a.agent.ensurePaneView(blkID)
	if gotRoots := len(pv.citationMessageElementIDs["msg_18eb5df707f99cb800000063"]); gotRoots != 2 {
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
	if pv.citationHighlight.MessageID != "msg_18eb5df707f99cb800000063" || pv.citationHighlight.Text != "使用说明写着不删除、不改动任何本地文件" {
		t.Fatalf("expected Bilingual citation click to highlight Chinese quote in translation subtree, got %+v", pv.citationHighlight)
	}

	// Switch to English-only reading mode: card must display clean English quote + English comment (no leftover Chinese prefix/suffix)
	// and clicking it must locate and highlight the English original subtree.
	pv.citationHighlight = assistantCitation{}
	pv.citationHighlightAlt = nil
	a.prefs.Translation.ReadingMode = translationModeEnglish
	sv.contentSeq++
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
	if pv.citationHighlight.MessageID != "msg_18eb5df707f99cb800000063" {
		t.Fatalf("expected English-only citation click to reveal source message, got %+v", pv.citationHighlight)
	}

	// Even when the translation plugin is turned off globally, previously translated user
	// bubbles must still display what the user originally wrote (Chinese), never English-only.
	a.prefs.Translation.Enabled = false
	sv.contentSeq++
	tt.Frame()
	disabledText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(disabledText, "检查") || !strings.Contains(disabledText, "本质都是读取本地文件") {
		t.Fatalf("expected historical translated user bubbles to retain original Chinese when plugin is disabled, texts=%v", tt.Texts())
	}
}

func TestSelectionToolbarPluginRegistryAndTranslateAction(t *testing.T) {
	if got := translationSelectionDirection("You want the team feel while working alone."); got != "en_to_zh" {
		t.Fatalf("expected en_to_zh for English selection, got %q", got)
	}
	if got := translationSelectionDirection("修复 main.go 里的空指针检查"); got != "zh_to_en" {
		t.Fatalf("expected zh_to_en for Chinese selection, got %q", got)
	}

	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	gw := newFakeGateway("host:tr-sel")
	gw.Handle("plugin.translation.translate", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongd.MeshTranslateInvokeInput
		_ = json.Unmarshal(params, &in)
		if in.Op == "to_english" {
			return kongd.MeshTranslateInvokeOutput{Translated: "Fix the nil pointer check in main.go"}, nil
		}
		return kongd.MeshTranslateInvokeOutput{
			Translated:  "我明白了，你想要一个人也能有团队协作的感觉。",
			ReadingText: "我明白了，你想要一个人也能有团队协作的感觉。",
			Phrases: []agentsvc.TranslationPhrase{
				{Expression: "team feel", Meaning: "团队协作的现场感", Example: "It captures the team feel offline."},
			},
		}, nil
	})
	a.setTestGateway(gw)
	tt.SetDark(false)
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.prefs.Translation.LearningEnabled = true
	doneCh := make(chan struct{}, 4)
	a.translation.dispatchMain = func(fn func()) {
		fn()
		select {
		case doneCh <- struct{}{}:
		default:
		}
	}

	sv := a.agent.ensureSessionView(sess.ID)
	sv.status = "idle"
	item := &agentRenderItem{
		ID:        "a-sel-1",
		uiKey:     "a-sel-1",
		TurnID:    "t-sel-1",
		Kind:      "assistant",
		Phase:     "final_answer",
		Completed: true,
		Status:    "completed",
		Text:      "I understand. You want the team feel while working alone: a space that seems full of other people.",
	}
	sv.items = []*agentRenderItem{item}
	sv.indexRenderItem(item)
	sv.contentSeq++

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
	a.registerChatSelectionAction(func(_ *app, _ locales.Messages, _ *UIBlock, _ *agentPaneView, sel chatSelectionContext) *chatSelectionAction {
		if sel.Text == "" {
			return nil
		}
		return &chatSelectionAction{
			ID:       "custom-explain",
			PluginID: "demo-plugin",
			Label:    "Explain",
			Order:    30,
			OnInvoke: func(_ *ui.Context, _ *UIBlock, _ *agentPaneView, sel chatSelectionContext) {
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
	pv := a.agent.ensurePaneView(blkID)
	click(t, tt, a.msg().ChatTransActionTranslate())
	tt.Frame()
	waitDone := func(label string) {
		deadline := time.After(3 * time.Second)
		for pv.transSelectionPopup != nil && pv.transSelectionPopup.loading {
			select {
			case <-doneCh:
			case <-deadline:
				t.Fatalf("timed out waiting for %s", label)
			}
		}
	}
	waitDone("selection translation completion")
	tt.Frame()

	if pv.transSelectionPopup == nil || pv.transSelectionPopup.loading {
		t.Fatalf("expected completed selection translation popup, got %+v", pv.transSelectionPopup)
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
	if pv.transSelectionPopup != nil {
		t.Fatal("expected Escape to dismiss selection translation popup")
	}

	// 4. Reverse direction (Chinese -> English) works on demand.
	a.startSelectionTranslation(pv, "修复 main.go 里的空指针检查", bounds)
	waitDone("reverse selection translation")
	if pv.transSelectionPopup == nil || pv.transSelectionPopup.direction != "zh_to_en" ||
		!strings.Contains(pv.transSelectionPopup.translation, "Fix the nil pointer check") {
		t.Fatalf("expected zh_to_en translation result, got %+v", pv.transSelectionPopup)
	}
}

func TestTranslationOriginalPromptSavedAndRestoredOnReedit(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = translationModeBilingual

	// 1. Rollback / Re-edit a sent translated message restores OriginalText
	// even when ReadingMode is English OR Translation is later turned off.
	sv := a.agent.ensureSessionView(sessID)
	sv.status = "idle"
	a.setAgentSessionStatus(sessID, "idle", "")
	origPrompt := "帮我排查一下 main.go 的超时重试逻辑"
	sentPrompt := "Help me debug the timeout retry logic in main.go"
	userItem := &agentRenderItem{
		ID:        "u-reedit-1",
		uiKey:     "u-reedit-1",
		TurnID:    "turn-reedit-1",
		Kind:      "user",
		Text:      sentPrompt,
		Completed: true,
		Status:    "completed",
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: {
				PluginID:     translationPluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: origPrompt,
				Translated:   sentPrompt,
			},
		},
	}
	sv.items = []*agentRenderItem{userItem}
	sv.indexRenderItem(userItem)
	sv.contentSeq++
	tt.Frame()

	// Switch to English-only reading mode AND disable translation plugin:
	// rollback/re-edit must STILL restore the user's original Chinese prompt.
	a.prefs.Translation.ReadingMode = translationModeEnglish
	a.prefs.Translation.Enabled = false
	a.agentOpenRollbackConfirm(blkID, sv, userItem)
	st := &a.agent.rollbackConfirm
	if !st.open {
		t.Fatal("expected rollback confirm dialog to open")
	}
	if st.restore.text != origPrompt {
		t.Fatalf("expected rollback restore text to be original prompt %q, got %q", origPrompt, st.restore.text)
	}
	a.agentRestoreDraft(sessID, &st.restore)
	pv := a.agent.ensurePaneView(blkID)
	if pv.draft != origPrompt {
		t.Fatalf("expected composer draft populated with original prompt %q on re-edit, got %q", origPrompt, pv.draft)
	}
	st.open = false
	pv.draft = ""

	// 2. Edit a queued follow-up message restores OriginalText instead of translated English.
	a.prefs.Translation.Enabled = true
	queuedOrig := "顺便给这部分补一下单元测试"
	queuedSent := "Also add unit tests for this part"
	a.recordPendingUserTranslation(sessID, blkID, queuedSent, &agentsvc.TurnItemOverlay{
		PluginID:     translationPluginID,
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: queuedOrig,
		Translated:   queuedSent,
	}, "")
	sv.queuedTurns = []agentsvc.QueuedTurn{{
		ID:     "opt-queue-reedit-1",
		Prompt: queuedSent,
	}}
	a.agentEditQueuedTurn(nil, blkID, sessID, "opt-queue-reedit-1")
	if pv.pendingTextReplace == nil || pv.pendingTextReplace.Text != queuedOrig {
		t.Fatalf("expected queued turn re-edit to populate original prompt %q, got %+v", queuedOrig, pv.pendingTextReplace)
	}
	pv.draft = ""
	pv.pendingTextReplace = nil

	// 3. Send/RPC failure after translation restores OriginalText to composer.
	failOrig := "检查连接池是否有泄漏"
	failSent := "Check if the connection pool has a leak"
	a.recordPendingUserTranslation(sessID, blkID, failSent, &agentsvc.TurnItemOverlay{
		PluginID:     translationPluginID,
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: failOrig,
		Translated:   failSent,
	}, "")
	a.restoreAgentTurnDraftOnError(sessID, blkID, failSent, nil, nil, nil, nil)
	if pv.draft != failOrig {
		t.Fatalf("expected RPC failure restore to populate original prompt %q, got %q", failOrig, pv.draft)
	}

	// 4. Server-attached user overlay renders original prompt text via userOriginalPromptForItem.
	serverUser := &agentRenderItem{
		ID:        "msg-server-42",
		TurnID:    "turn-42",
		Kind:      "user",
		Text:      failSent,
		Completed: true,
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: {
				PluginID:     translationPluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: failOrig,
				Translated:   failSent,
			},
		},
	}
	if got := a.userOriginalPromptForItem(sessID, serverUser); got != failOrig {
		t.Fatalf("userOriginalPromptForItem = %q, want %q", got, failOrig)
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
				return kongd.MeshTranslateInvokeOutput{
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
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.LearningEnabled = false

	uiUpdateCh := make(chan struct{}, 16)
	a.translation.dispatchMain = func(fn func()) {
		fn()
		select {
		case uiUpdateCh <- struct{}{}:
		default:
		}
	}

	sv := a.agent.ensureSessionView(sess.ID)
	sv.status = "idle"
	sv.items = []*agentRenderItem{
		{ID: "a-stream-1", uiKey: "a-stream-1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Resource Breach Diagnosis\n1. Cause of the Memory Spike (3.09 GB / ~2.88 GiB vs 2.00 GiB limit)"},
	}
	sv.contentSeq++
	tt.Frame()

	pv := a.agent.ensurePaneView(blkID)
	a.startSelectionTranslation(pv, sv.items[0].Text, ui.Rect{X: 320, Y: 70, W: 360, H: 24})

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for selection translate RPC start")
	}
	tt.Frame()
	if pv.transSelectionPopup == nil || !pv.transSelectionPopup.loading {
		t.Fatalf("expected popup loading while server RPC is in flight, got %+v", pv.transSelectionPopup)
	}
	joinedMid := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joinedMid, a.msg().ChatTransTranslating()) || !strings.Contains(joinedMid, "EN → 中文") {
		t.Fatalf("expected translating indicator and EN → 中文 badge, texts=%v", tt.Texts())
	}

	// Complete first RPC cleanly.
	close(releaseFirst)
	deadline := time.After(3 * time.Second)
	for pv.transSelectionPopup != nil && pv.transSelectionPopup.loading {
		select {
		case <-uiUpdateCh:
		case <-deadline:
			t.Fatal("timed out waiting for RPC completion")
		}
	}
	tt.Frame()
	if !strings.Contains(pv.transSelectionPopup.translation, "缓存未及时释放") {
		t.Fatalf("expected completed translation text, got %q", pv.transSelectionPopup.translation)
	}

	// Second request dismissed via Escape -> cancels in-flight RPC context immediately.
	a.startSelectionTranslation(pv, "Long technical diagnosis report to cancel mid-stream.", ui.Rect{X: 320, Y: 70, W: 360, H: 24})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second RPC start")
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pv.transSelectionPopup != nil {
		t.Fatal("expected Escape to dismiss selection popup")
	}
	select {
	case <-canceledOnServer:
	case <-time.After(3 * time.Second):
		t.Fatal("expected dismissing selection popup to cancel in-flight RPC context")
	}
}
