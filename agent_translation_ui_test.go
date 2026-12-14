package main

import (
	chat "kong/internal/ui/chat"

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

	"path/filepath"
	"strings"
	"sync"

	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	translationui "kong/internal/ui/chat/translation"
	"kong/locales"
)

// setTestTranslationPrefs mutates the local device's NodeConfig, which now
// owns every Phrase Translate setting.
func setTestTranslationPrefs(a *app, mutate func(*kongproto.NodeTranslationServiceConfig)) {
	if a == nil || a.gwMgr() == nil {
		return
	}
	nc, _ := a.gwMgr().NodeConfigFor("local")
	mutate(&nc.Translation)
	nc.Translation.Plugin.Configured = true
	a.gwMgr().StoreNodeConfig("local", nc)
}

func setTestTranslationEnabled(a *app, enabled bool) {
	setTestTranslationPrefs(a, func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.Enabled = enabled })
}

func setTestTranslationDefaultEnabled(a *app, enabled bool) {
	setTestTranslationPrefs(a, func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.DefaultEnabled = enabled })
}

func setTestTranslationReadingMode(a *app, mode string) {
	setTestTranslationPrefs(a, func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.ReadingMode = mode })
}

func setTestTranslationLearning(a *app, enabled bool) {
	setTestTranslationPrefs(a, func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.LearningEnabled = enabled })
}

func setTestTranslationLearningExpanded(a *app, expanded bool) {
	setTestTranslationPrefs(a, func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.LearningExpanded = expanded })
}

func testTranslationPrefs(a *app) prefs.TranslationPluginPreferences {
	if a == nil || a.gwMgr() == nil {
		return prefs.DefaultTranslationPluginPreferences()
	}
	return a.gwMgr().TranslationPluginPrefsFor("local")
}

type translationTestRenderer interface {
	Frame()
	Image() interface {
		Bounds() interface{}
	}
}

func TestTranslationUIComposerStripAndFailClosedDraft(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	tx := a.msg()

	setTestTranslationEnabled(a, false)
	tt.Frame()
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, tx.ChatTransLabel()+":") {
			t.Fatalf("expected floating translation side orb hidden when plugin disabled, texts=%v", tt.Texts())
		}
	}

	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)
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
	setTestTranslationLearning(a, true)
	tt.Frame()
	if _, ok := tt.Find(tx.ExtTransModeBilingual()); !ok {
		t.Fatalf("expected Bilingual segment in side orb popover, texts=%v", tt.Texts())
	}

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
	if _, ok := tt.Find("Reset to " + agentLabel + " default"); ok {
		t.Fatalf("expected confusing reset line removed from side orb popover, texts=%v", tt.Texts())
	}

	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "01c-side-orb-popover-zh-off")
	a.prefs.Interface.Language = "en"
	tt.Frame()

	clickSwitchByLabel(tx.ChatTransSessionToggleLabel())
	if !a.translation().EnabledFor(sessID, agentproto.EngineCodex) {
		t.Fatal("expected second session switch click to re-enable translation")
	}
	if a.translation().ScopeSource(sessID, agentproto.EngineCodex) == "session" {
		t.Fatal("expected matching session toggle to automatically clear stale session override")
	}

	wasAgentOn := a.translation().AgentEnabled("local", agentproto.EngineCodex)
	clickSwitchByLabel(agDefaultLbl)
	if a.translation().AgentEnabled("local", agentproto.EngineCodex) == wasAgentOn {
		t.Fatal("expected agent default switch click to toggle agent override")
	}
	clickSwitchByLabel(agDefaultLbl)
	if a.translation().AgentEnabled("local", agentproto.EngineCodex) != wasAgentOn {
		t.Fatal("expected second agent default switch click to restore agent override")
	}

	clickSwitchByLabel(tx.ExtTransLearningLabel())
	if testTranslationPrefs(a).LearningEnabled {
		t.Fatal("expected learning switch click to disable expression learning")
	}
	clickSwitchByLabel(tx.ExtTransLearningLabel())
	if !testTranslationPrefs(a).LearningEnabled {
		t.Fatal("expected second learning switch click to re-enable expression learning")
	}

	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "01d-side-orb-popover-zh-on")
	a.prefs.Interface.Language = "en"
	tt.Frame()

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
	tt.Frame()
	click(t, tt, tx.AgentDismissNotice())
	tt.Frame()
	if tt.HasText(tx.ChatTransRetry()) || pv.Draft != "帮我检查一下超时逻辑" {
		t.Fatal("dismissing the translation error should hide the notice and preserve the draft")
	}
	saveTranslationPreviewPNG(t, tt, "01b-side-orb-resting")

	a.translation().SetSessionOverride(sessID, false)
	tt.Frame()
	if a.translation().EnabledFor(sessID, agentproto.EngineCodex) {
		t.Fatal("expected session override false to take effect")
	}
}

func TestTranslationUITimelineBilingualChineseEnglishAndExpressions(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	sessID := sess.ID
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)
	setTestTranslationLearning(a, true)
	setTestTranslationLearningExpanded(a, false)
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

	setTestTranslationReadingMode(a, prefs.TranslationModeEnglish)
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "我们可以提前短路返回以避免空指针解引用。") {
		t.Fatalf("expected Chinese block hidden in English mode, texts=%v", tt.Texts())
	}

	setTestTranslationReadingMode(a, prefs.TranslationModeChinese)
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

func TestTranslationUIStopButtonCancelsTranslatingOverlay(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)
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
	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)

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
	setTestTranslationLearning(a, true)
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

	setTestTranslationEnabled(a, false)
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

	setTestTranslationEnabled(a, true)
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

	click(t, tt, "Explain")
	tt.Frame()
	if !strings.Contains(customInvoked, "understand") && !strings.Contains(customInvoked, "team") {
		t.Fatalf("expected custom plugin selection action to receive selected text, got %q", customInvoked)
	}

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

	click(t, tt, a.msg().ServerCopy())
	tt.Frame()
	if got := tt.Clipboard(); !strings.Contains(got, "一个人也能有团队协作的感觉") {
		t.Fatalf("expected Copy button to copy translation to clipboard, got %q", got)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pv.TransUI.SelectionPopup != nil {
		t.Fatal("expected Escape to dismiss selection translation popup")
	}

	a.translation().StartPaneSelection(a.selectionTranslationTargetNode(nil, pv, ""), &pv.TransUI, "修复 main.go 里的空指针检查", bounds)
	waitDone("reverse selection translation")
	if pv.TransUI.SelectionPopup == nil || pv.TransUI.SelectionPopup.Direction != "zh_to_en" ||
		!strings.Contains(pv.TransUI.SelectionPopup.Translation, "Fix the nil pointer check") {
		t.Fatalf("expected zh_to_en translation result, got %+v", pv.TransUI.SelectionPopup)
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
	setTestTranslationEnabled(a, true)
	setTestTranslationLearning(a, false)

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

func TestTranslationSideOrbHiddenWhenNoMessages(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, _, _, sess, _ := newM2AppHarness(t, nil)
	setTestTranslationEnabled(a, true)
	tr := a.translation()
	if tr.SideOrbVisible(sess.ID, true, false) {
		t.Fatal("expected SideOrbVisible false when session has 0 messages")
	}
	if !tr.SideOrbVisible(sess.ID, true, true) {
		t.Fatal("expected SideOrbVisible true when session has messages and translation is enabled")
	}
}

func TestTranslationUserInputBilingualAndFailClosedRollback(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	gw := newFakeGateway("host:tr-userinput")
	a.setTestGateway(gw)
	tt.SetDark(false)
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)

	var (
		mu             sync.Mutex
		respondCalls   int
		failFirst      = true
		gotDecisions   []agentproto.RequestDecision
	)
	gw.Handle("agent.request.respond", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Decision agentproto.RequestDecision `json:"decision"`
		}
		_ = json.Unmarshal(params, &in)
		mu.Lock()
		defer mu.Unlock()
		respondCalls++
		gotDecisions = append(gotDecisions, in.Decision)
		if failFirst {
			failFirst = false
			return nil, kongproto.NewAPIError(kongproto.ErrCodeTranslationFailed, 502, "gateway timeout")
		}
		return map[string]any{"ok": true}, nil
	})
	gw.Handle("plugin.translation.retranslate_request", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return map[string]any{"queued": true}, nil
	})

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	req := agentproto.PendingRequest{
		ID:        "req-e2e-1",
		SessionID: sess.ID,
		TurnID:    "turn-e2e-1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{
			ID:       "q1",
			Question: "Allow background edits without asking?",
			IsOther:  true,
			Options: []agentproto.PendingQuestionOption{
				{Label: "Only when I ask", Description: "Confirms in chat first"},
			},
		}},
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		Type:      "request_opened",
		Request:   &req,
	})
	// Deliver server-pushed request_translation overlay and verify bilingual display renders immediately.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		RequestID: req.ID,
		ItemID:    agentproto.AnsweredInputTurnItemID(req.ID),
		Type:      agentproto.SessionEventExtensionOverlay,
		SessionEventExtensions: agentproto.SessionEventExtensions{
			Overlay: &agentproto.TurnItemOverlay{
				PluginID: kongrpc.TranslationPluginID,
				Kind:     "request_translation",
				Status:   "ready",
				Questions: []agentproto.QuestionTranslation{{
					ID:       "q1",
					Question: "是否允许后台直接修改？",
					Options: []agentproto.QuestionOptionTranslation{
						{Label: "仅在询问时", Description: "先在对话中确认"},
					},
				}},
			},
		},
	})
	tt.Frame()
	if !tt.HasText("Allow background edits without asking?") || !tt.HasText("是否允许后台直接修改？") || !tt.HasText("仅在询问时") {
		t.Fatalf("expected bilingual UserInputCard text on main harness, texts=%v", tt.Texts())
	}

	// Simulate answering with custom Chinese text where respond fails with ErrCodeTranslationFailed.
	tx := a.msg()
	dec := agentproto.RequestDecision{
		Action:             "accept",
		Answers:            map[string][]string{"q1": {"仅夜间执行"}},
		HandlerAttribution: "user",
	}
	chat.AgentRecordAnsweredUserInput(sv, req, dec.Answers, time.Now())
	a.chatCtrl().AgentRespondRequest(sess.ID, req.ID, dec)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		mu.Lock()
		n := respondCalls
		mu.Unlock()
		pv := a.chatCtrl().State.Panes[blkID]
		if n >= 1 && pv != nil && pv.ReqDeck.ReqTranslationErrors[req.ID] != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, stillHasOpt := sv.Disclosures.AnsweredUserInputs[req.ID]; stillHasOpt {
		t.Fatal("expected failed AgentRespondRequest to roll back optimistic AnsweredUserInputs entry")
	}
	if !tt.HasText(tx.ChatTransSkipAndSend()) || !tt.HasText(tx.ChatTransRetry()) {
		t.Fatalf("expected inline translation send error actions in UserInputCard, texts=%v", tt.Texts())
	}

	// Clicking Send Original submits with SkipTranslation=true and restores AnsweredInput card cleanly.
	if err := tt.Click(tx.ChatTransSkipAndSend()); err != nil {
		t.Fatalf("failed to click Send Original in docked UserInputCard: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		mu.Lock()
		n := respondCalls
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	if len(gotDecisions) < 2 || !gotDecisions[1].SkipTranslation || gotDecisions[1].Answers["q1"][0] != "仅夜间执行" {
		t.Fatalf("expected second decision with SkipTranslation=true and raw Chinese answer, got %+v", gotDecisions)
	}
	mu.Unlock()
	if _, recorded := sv.Disclosures.AnsweredUserInputs[req.ID]; !recorded {
		t.Fatal("expected answered input recorded after Send Original succeeded")
	}
}

