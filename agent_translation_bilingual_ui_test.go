package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/speech"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeSpeechService struct {
	mu          sync.Mutex
	speakCalls  []fakeSpeakCall
	stopCalls   int
	closeCalls  int
	activeDone  func()
	returnError error
}

type fakeSpeakCall struct {
	text     string
	langHint string
}

func (f *fakeSpeechService) Speak(text, langHint string, onFinish func()) error {
	f.mu.Lock()
	f.speakCalls = append(f.speakCalls, fakeSpeakCall{text: text, langHint: langHint})
	f.activeDone = onFinish
	err := f.returnError
	f.mu.Unlock()
	return err
}

func (f *fakeSpeechService) Stop() error {
	f.mu.Lock()
	f.stopCalls++
	f.activeDone = nil
	f.mu.Unlock()
	return nil
}

func (f *fakeSpeechService) Close() error {
	f.mu.Lock()
	f.closeCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeSpeechService) fireFinish() {
	f.mu.Lock()
	fn := f.activeDone
	f.activeDone = nil
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func TestTranslationBilingualInterleavedTimeline(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual
	a.prefs.Translation.LearningEnabled = true
	a.prefs.Translation.LearningExpanded = false

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")

	enReply := strings.TrimSpace(`
**SampleApp has no team view. It has N individual task lists plus a few shared references.**

## Project group

- Roles are assigned by team once, on join. Editors and reviewers lead.
- Sync is the focus mechanism: every non-lead member copies ` + "`CurrentReviewTarget`" + `.

` + "```go\nfunc nextTask() bool {\n\treturn true\n}\n```" + `

Why it reads like teamwork: the lead picks a task and everyone copies it.
`)
	zhReply := strings.TrimSpace(`
**示例应用没有团队视图。它有的是 N 个独立的任务列表，外加一些共享引用。**

## 项目小组

- 角色在加入时按团队分配一次。编辑和审阅者带头。
- 同步是聚焦机制：每个非负责人成员都会复制 ` + "`CurrentReviewTarget`" + `。

` + "```go\nfunc nextTask() bool {\n\treturn true\n}\n```" + `

为什么它读起来像团队合作：负责人选择一个任务，每个人都复制它。
`)

	commItem := &chat.AgentRenderItem{
		ID:        "comm-bi-1",
		UIKey:     "comm-bi-1",
		TurnID:    "t-bi-1",
		Kind:      "commentary",
		Text:      "Checking the starter state machine first.",
		Completed: true,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:    translationui.PluginID,
				Kind:        "assistant_translation",
				Status:      "ready",
				Translated:  "先检查启动状态机。",
				ReadingText: "先检查启动状态机。",
			},
		},
	}
	asstItem := &chat.AgentRenderItem{
		ID:        "asst-bi-1",
		UIKey:     "asst-bi-1",
		TurnID:    "t-bi-1",
		Kind:      "assistant",
		Phase:     "final_answer",
		Text:      enReply,
		Completed: true,
		Status:    "completed",
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {
				PluginID:    translationui.PluginID,
				Kind:        "assistant_translation",
				Status:      "ready",
				Translated:  zhReply,
				ReadingText: zhReply,
				Phrases: []agentproto.TranslationPhrase{
					{
						Expression: "shared references",
						Meaning:    "共享引用",
						Example:    "They coordinate through shared references.",
					},
				},
			},
		},
	}
	sv.Items = []*chat.AgentRenderItem{commItem, asstItem}
	sv.IndexRenderItem(commItem)
	sv.IndexRenderItem(asstItem)
	sv.ContentSeq++

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	// Verify interleaved ordering: EN paragraph -> ZH paragraph -> EN heading -> ZH heading -> EN bullet 1 -> ZH bullet 1 -> EN bullet 2 -> ZH bullet 2 -> final EN -> final ZH.
	ordered := []string{
		"先检查启动状态机。",
		"SampleApp has no team view.",
		"示例应用没有团队视图。",
		"Player group",
		"项目小组",
		"Roles are assigned by team once, on join.",
		"角色在加入时按团队分配一次。",
		"Sync is the focus mechanism:",
		"同步是聚焦机制：",
		"Why it reads like teamwork:",
		"为什么它读起来像团队合作：",
	}
	pos := 0
	for _, needle := range ordered {
		idx := strings.Index(joined[pos:], needle)
		if idx < 0 {
			t.Fatalf("expected %q in interleaved order after offset %d; full texts:\n%s", needle, pos, joined)
		}
		pos += idx + len(needle)
	}
	if strings.Count(joined, "func nextTask()") != 1 {
		t.Fatalf("expected fenced code block rendered once, count=%d", strings.Count(joined, "func nextTask()"))
	}
	if strings.Contains(joined, "## 项目小组") {
		t.Fatalf("expected # prefix stripped from Chinese heading subtitle, texts:\n%s", joined)
	}

	saveTranslationPreviewPNG(t, tt, "07-bilingual-interleaved-light")
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveTranslationPreviewPNG(t, tt, "08-bilingual-interleaved-dark")
}

func TestSelectionToolbarSpeakActionAndTranslationPopup(t *testing.T) {
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	fake := &fakeSpeechService{}
	a.voice().Speech.Factory = func() (speech.Service, error) {
		return fake, nil
	}
	gw := newFakeGateway("host:tr-speak")
	gw.Handle("plugin.translation.translate", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongrpc.MeshTranslateInvokeOutput{
			Translated:  "它是一份固定的优先级列表。",
			ReadingText: "它是一份固定的优先级列表。",
		}, nil
	})
	a.setTestGateway(gw)
	tt.SetDark(false)
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.LearningEnabled = false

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
		ID:        "a-speak-1",
		UIKey:     "a-speak-1",
		TurnID:    "t-speak-1",
		Kind:      "assistant",
		Phase:     "final_answer",
		Completed: true,
		Status:    "completed",
		Text:      "Short answer: yes, it is a fixed priority list, not a general problem solver.",
	}
	sv.Items = []*chat.AgentRenderItem{item}
	sv.IndexRenderItem(item)
	sv.ContentSeq++
	tt.Frame()

	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, "Short answer: yes, it is a fixed priority list") {
			bounds, found = info.Bounds, true
			break
		}
	}
	if !found {
		t.Fatal("assistant text not found in access tree")
	}

	// Register a trailing plugin action (Order 30) to verify deterministic order: Cite < Translate < Speak < Custom.
	a.chatCtrl().RegisterChatSelectionAction(func(_ *chat.Controller, _ locales.Messages, _ *UIBlock, _ *chat.PaneView, sel chat.ChatSelectionContext) *chat.ChatSelectionAction {
		if strings.TrimSpace(sel.Text) == "" {
			return nil
		}
		return &chat.ChatSelectionAction{ID: "custom-tail", Label: "More", Order: 30}
	})

	tt.Press(bounds.X+12, bounds.Y+bounds.H/2)
	tt.Move(bounds.X+bounds.W*0.65, bounds.Y+bounds.H/2)
	tt.Release(bounds.X+bounds.W*0.65, bounds.Y+bounds.H/2)
	tt.Frame()

	tx := a.msg()
	citeBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCiteSelection())
	if !ok {
		t.Fatal("expected Cite button in selection toolbar")
	}
	trBtn, ok := tt.AccessByRole(ui.RoleButton, tx.ChatTransActionTranslate())
	if !ok {
		t.Fatal("expected Translate button in selection toolbar")
	}
	speakBtn, ok := tt.AccessByRole(ui.RoleButton, tx.ChatSelectionSpeak())
	if !ok {
		t.Fatalf("expected Speak button in selection toolbar, texts=%v", tt.Texts())
	}
	tailBtn, ok := tt.AccessByRole(ui.RoleButton, "More")
	if !ok {
		t.Fatal("expected trailing custom action")
	}
	if !(citeBtn.Bounds.X < trBtn.Bounds.X && trBtn.Bounds.X < speakBtn.Bounds.X && speakBtn.Bounds.X < tailBtn.Bounds.X) {
		t.Fatalf("unexpected toolbar action order: cite=%+v translate=%+v speak=%+v tail=%+v", citeBtn.Bounds, trBtn.Bounds, speakBtn.Bounds, tailBtn.Bounds)
	}
	saveTranslationPreviewPNG(t, tt, "09-selection-toolbar-with-speak-zh")

	// Click Speak -> must preserve selection, invoke native Speak, and flip button to Stop.
	click(t, tt, tx.ChatSelectionSpeak())
	tt.Frame()
	if len(fake.speakCalls) != 1 {
		t.Fatalf("expected 1 Speak call, got %d", len(fake.speakCalls))
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.ChatSelectionStopSpeaking()); !ok {
		t.Fatalf("expected Speak button to toggle to Stop while speaking, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.ChatTransActionTranslate()); !ok {
		t.Fatal("expected selection toolbar to remain open after clicking Speak")
	}

	// Click Stop -> invokes Stop() and restores Speak label.
	click(t, tt, tx.ChatSelectionStopSpeaking())
	tt.Frame()
	if fake.stopCalls != 1 {
		t.Fatalf("expected 1 Stop call, got %d", fake.stopCalls)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.ChatSelectionSpeak()); !ok {
		t.Fatalf("expected Speak button restored after Stop, texts=%v", tt.Texts())
	}

	// Natural completion via onFinish callback also restores Speak button.
	click(t, tt, tx.ChatSelectionSpeak())
	tt.Frame()
	fake.fireFinish()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.ChatSelectionSpeak()); !ok {
		t.Fatalf("expected Speak button restored after natural playback finish, texts=%v", tt.Texts())
	}

	// Open selection translation popup and verify its speaker button pronounces English source.
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	click(t, tt, tx.ChatTransActionTranslate())
	tt.Frame()
	deadline := time.After(3 * time.Second)
	for pv.TransUI.SelectionPopup != nil && pv.TransUI.SelectionPopup.Loading {
		select {
		case <-doneCh:
		case <-deadline:
			t.Fatal("timed out waiting for selection translation")
		}
	}
	tt.Frame()
	click(t, tt, tx.ChatSelectionSpeak())
	tt.Frame()
	if len(fake.speakCalls) != 3 || fake.speakCalls[2].langHint != "en-US" {
		t.Fatalf("expected popup speaker button to speak English source with en-US hint, got %+v", fake.speakCalls)
	}
}
