package main

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"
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
	tt.Frame()
	if _, ok := tt.Find(tx.ExtTransModeBilingual()); !ok {
		t.Fatalf("expected Bilingual segment in side orb popover, texts=%v", tt.Texts())
	}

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
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	fakeKC := &fakeTranslationSecretStore{}
	origStore := translationPluginSecrets
	translationPluginSecrets = fakeKC
	defer func() { translationPluginSecrets = origStore }()

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.translation.apiKeyLoaded = true
	a.translation.hasAPIKey = true
	a.translation.models = []string{"magpie-flash-1", "gpt-4o-mini"}
	a.translation.autoResolvedModel = "magpie-flash-1"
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
		tx.ExtTransTestConnection(),
		"Claude",
		"Codex",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected settings card to render %q, texts=%v", want, tt.Texts())
		}
	}
	saveTranslationTestPNG(t, tt, "04-settings-translation-card")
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
	a.prefs.Translation.BaseURL = "http://127.0.0.1:1/v1" // immediate connection refused
	a.prefs.Translation.Model = "m1"

	// 1. Running session -> Queue button click preserves draft on fail-closed error.
	pv := a.agent.ensurePaneView(blkID)
	pv.draft = "这段运行中草稿在翻译失败时绝不能被清空"
	tt.Frame()
	if err := tt.Click(a.msg().AgentQueueButton()); err != nil {
		t.Fatalf("click Queue button: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if pv.transErr == "" {
		t.Fatal("expected translation error after Queue submit to unreachable gateway")
	}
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
	if pv.transErr == "" {
		t.Fatal("expected translation error after Send submit to unreachable gateway")
	}
	if pv.draft != "这段空闲草稿在翻译失败时绝不能被清空" {
		t.Fatalf("expected pv.draft preserved after Send fail-closed submit, got %q", pv.draft)
	}
}

func TestTranslationUICommentaryAndUserCitationsRenderOverlays(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = translationModeBilingual

	sv := a.agent.ensureSessionView(sess.ID)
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
	sv.items = []*agentRenderItem{uCited, comm}
	sv.indexRenderItem(uCited)
	sv.indexRenderItem(comm)
	sv.contentSeq++
	tt.Frame()

	allText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(allText, "检查") {
		t.Fatalf("expected user bubble with @main.go citation to display Chinese original, texts=%v", tt.Texts())
	}
	if !strings.Contains(allText, "在修改处理函数之前，我先检查入口文件。") {
		t.Fatalf("expected commentary item to render Chinese translation overlay, texts=%v", tt.Texts())
	}
}
