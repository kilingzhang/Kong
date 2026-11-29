package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	translationui "kong/internal/ui/chat/translation"
)

func TestStatelessClientTranslationDelegatesAllExecutionToServerGateway(t *testing.T) {
	a := newApp()
	a.translation().DispatchMain = func(fn func()) { fn() }
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.DefaultEnabled = true

	gw := newFakeGateway("host:mac-a")
	gw.Handle("plugin.translation.models", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongrpc.TranslationModelsOutput{
			Models:            []string{"magpie-translate", "qwen-mt"},
			AutoResolvedModel: "magpie-translate",
		}, nil
	})
	gw.Handle("plugin.translation.test", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongrpc.TranslationTestOutput{
			OK:    true,
			Model: "magpie-translate",
		}, nil
	})
	gw.Handle("plugin.translation.retranslate_item", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongrpc.TranslationRetranslateInput
		_ = json.Unmarshal(params, &in)
		return agentproto.TurnItemOverlay{
			PluginID:     translationui.PluginID,
			Kind:         "assistant_translation",
			OriginalText: in.Text,
			Translated:   "来自服务端的重新翻译",
			Status:       "done",
			UpdatedAtMs:  time.Now().UnixMilli(),
		}, nil
	})
	var savedAPIKey string
	gw.Handle("config.node.set", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req struct {
			Config kongproto.NodeConfig `json:"config"`
			APIKey string               `json:"translation_api_key"`
		}
		_ = json.Unmarshal(params, &req)
		savedAPIKey = req.APIKey
		req.Config.Translation.HasAPIKey = savedAPIKey != ""
		return req.Config, nil
	})
	a.setTestGateway(gw)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.DefaultEnabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual

	// 1. Before-send is a pure pass-through on the client (server owns turn transform).
	before, err := a.translation().RunBeforeSend(context.Background(), translationui.BeforeSendInput{
		SessionID: "sess-1",
		Engine:    agentproto.EngineCodex,
		Prompt:    "帮我修一下构建错误",
	})
	if err != nil || before.SentPrompt != "帮我修一下构建错误" || before.UserOverlay != nil {
		t.Fatalf("unexpected client before-send result: %+v err=%v", before, err)
	}

	// 2. Models & test RPCs run strictly through GatewayClient.
	a.translation().RefreshModelsAsync()
	a.translation().TestConnectionAsync()
	a.translation().SaveAPIKeyAsync("sk-node-only-key")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.translation().Mu.Lock()
		done := len(a.translation().TestProbe.Models) == 2 && a.translation().TestProbe.TestOK && a.translation().HasAPIKey
		a.translation().Mu.Unlock()
		if done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	a.translation().Mu.Lock()
	if len(a.translation().TestProbe.Models) != 2 || !a.translation().TestProbe.TestOK || !a.translation().HasAPIKey {
		t.Fatalf("expected server-delegated models/test/key state, got models=%v testOK=%v hasKey=%v",
			a.translation().TestProbe.Models, a.translation().TestProbe.TestOK, a.translation().HasAPIKey)
	}
	a.translation().Mu.Unlock()
	if savedAPIKey != "sk-node-only-key" {
		t.Fatalf("expected API key sent to server config.node.set, got %q", savedAPIKey)
	}

	// 3. Server-broadcast session_overlay_updated updates rendered session items cleanly.
	sv := a.chatCtrl().State.EnsureSessionView("sess-1")
	sv.Items = []*chat.AgentRenderItem{{ID: "item-1", Kind: "assistant", Text: "Build succeeded."}}
	rawEv, _ := json.Marshal(kongrpc.SessionOverlayUpdatedEvent{
		SessionID: "sess-1",
		ItemID:    "item-1",
		Overlay: agentproto.TurnItemOverlay{
			PluginID:     translationui.PluginID,
			Kind:         "assistant_translation",
			OriginalText: "Build succeeded.",
			Translated:   "构建成功。",
			Status:       "done",
		},
	})
	a.gwMgr().HandleServerOverlayUpdatedEvent("", rawEv)
	if ov := sv.Items[0].ExtensionOverlays[translationui.PluginID]; ov == nil || ov.Translated != "构建成功。" {
		t.Fatalf("expected server overlay applied, got %+v", ov)
	}

	// 4. Manual retranslate triggers plugin.translation.retranslate_item RPC.
	a.translation().RequestItemTranslation("sess-1", agentproto.EngineCodex, sv.Items[0].ID, sv.Items[0].Text, true)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ov := sv.Items[0].ExtensionOverlays[translationui.PluginID]; ov != nil && ov.Translated == "来自服务端的重新翻译" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if ov := sv.Items[0].ExtensionOverlays[translationui.PluginID]; ov == nil || ov.Translated != "来自服务端的重新翻译" {
		t.Fatalf("expected retranslate RPC overlay, got %+v", ov)
	}
}

func TestTranslationQueuedRetranslateAndOptimisticUserBubbleAlignment(t *testing.T) {
	a := newApp()
	a.translation().DispatchMain = func(fn func()) { fn() }
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.DefaultEnabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual

	var gotForce bool
	gw := newFakeGateway("host:mac-a")
	gw.Handle("plugin.translation.retranslate_item", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongrpc.TranslationRetranslateInput
		_ = json.Unmarshal(params, &in)
		gotForce = in.Force
		return map[string]any{"queued": true}, nil
	})
	a.setTestGateway(gw)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.DefaultEnabled = true
	a.prefs.Translation.ReadingMode = prefs.TranslationModeBilingual

	sv := a.chatCtrl().State.EnsureSessionView("sess-align-1")
	sv.Items = []*chat.AgentRenderItem{
		{
			ID:         "optimistic-user-1",
			UIKey:      "optimistic-user-1",
			Kind:       "user",
			Text:       "帮我修一下这里的空指针问题",
			Status:     "completed",
			Completed:  true,
			Optimistic: true,
		},
		{
			ID:        "asst-1",
			Kind:      "assistant",
			Text:      "I fixed the nil pointer dereference.",
			Status:    "completed",
			Completed: true,
			ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
				translationui.PluginID: {
					PluginID:   translationui.PluginID,
					Kind:       "assistant_translation",
					Status:     "ready",
					Translated: "旧翻译",
				},
			},
		},
	}
	sv.IndexRenderItem(sv.Items[0])
	sv.IndexRenderItem(sv.Items[1])

	// 1. Retranslate returning {"queued": true} must pass Force=true and MUST NOT clear existing overlay.
	a.translation().RequestItemTranslation("sess-align-1", agentproto.EngineClaude, sv.Items[1].ID, sv.Items[1].Text, true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !gotForce {
		time.Sleep(10 * time.Millisecond)
	}
	if !gotForce {
		t.Fatalf("expected Force=true forwarded to plugin.translation.retranslate_item")
	}
	time.Sleep(30 * time.Millisecond)
	if ov := sv.Items[1].ExtensionOverlays[translationui.PluginID]; ov == nil || ov.Translated != "旧翻译" {
		t.Fatalf("expected existing overlay preserved while async retranslate is queued, got %+v", ov)
	}

	// 2. Server-echoed English user item (shorter byte length than Chinese!) with hydrated user_translation
	// overlay merges into the single optimistic user bubble without duplicating, keeping Chinese primary
	// display text and English sent text.
	applied := a.chatCtrl().ApplyAgentUserEventItem(sv, agentproto.SessionEvent{
		SessionID: "sess-align-1",
		TurnID:    "turn-1",
		ItemID:    "user-real-1",
		Type:      "item_started",
		Text:      "Fix nil ptr",
		Item: &agentproto.TurnItem{
			ID:     "user-real-1",
			Kind:   "user",
			Status: "completed",
			Text:   "Fix nil ptr",
			ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
				translationui.PluginID: {
					PluginID:     translationui.PluginID,
					Kind:         "user_translation",
					Status:       "ready",
					OriginalText: "帮我修一下这里的空指针问题",
					Translated:   "Fix nil ptr",
				},
			},
		},
	})
	if !applied {
		t.Fatalf("expected server translated user item to match optimistic Chinese bubble")
	}
	if len(sv.Items) != 2 {
		t.Fatalf("expected no duplicate user bubble, got %d items", len(sv.Items))
	}
	userItem := sv.Items[0]
	if userItem.Optimistic || userItem.ID != "user-real-1" {
		t.Fatalf("expected optimistic item promoted to user-real-1, got optimistic=%v id=%q", userItem.Optimistic, userItem.ID)
	}
	if userItem.Text != "Fix nil ptr" {
		t.Fatalf("expected item.Text updated to shorter English sent text, got %q", userItem.Text)
	}
	if gotDisp := a.translation().UserBubbleDisplayText(chat.TranslationItemSnapshot(userItem)); gotDisp != "帮我修一下这里的空指针问题" {
		t.Fatalf("expected bilingual primary bubble text to show original Chinese, got %q", gotDisp)
	}
	if gotOrig := a.translation().UserOriginalPromptForSent("sess-align-1", "", "Fix nil ptr"); gotOrig != "帮我修一下这里的空指针问题" {
		t.Fatalf("expected original Chinese prompt recoverable for rollback/edit, got %q", gotOrig)
	}

	// 3. Also verify itemless session_overlay_updated (ItemID == "") updates an optimistic Chinese user bubble directly.
	sv2 := a.chatCtrl().State.EnsureSessionView("sess-align-2")
	sv2.Items = []*chat.AgentRenderItem{{
		ID:         "optimistic-user-2",
		Kind:       "user",
		Text:       "在吗",
		Status:     "completed",
		Completed:  true,
		Optimistic: true,
	}}
	rawUserOv, _ := json.Marshal(kongrpc.SessionOverlayUpdatedEvent{
		SessionID: "sess-align-2",
		ItemID:    "",
		Overlay: agentproto.TurnItemOverlay{
			PluginID:     translationui.PluginID,
			Kind:         "user_translation",
			Status:       "ready",
			OriginalText: "在吗",
			Translated:   "Are you there?",
		},
	})
	a.gwMgr().HandleServerOverlayUpdatedEvent("", rawUserOv)
	if sv2.Items[0].Text != "Are you there?" || a.translation().UserBubbleDisplayText(chat.TranslationItemSnapshot(sv2.Items[0])) != "在吗" {
		t.Fatalf("expected itemless user_translation overlay to align optimistic bubble, got text=%q disp=%q",
			sv2.Items[0].Text, a.translation().UserBubbleDisplayText(chat.TranslationItemSnapshot(sv2.Items[0])))
	}

	// 4. Even if an early user event arrives for the same TurnID BEFORE ExtensionOverlays is attached,
	// applyAgentUserEventItem must still merge into the single optimistic user bubble (never duplicating).
	sv3 := a.chatCtrl().State.EnsureSessionView("sess-align-3")
	sv3.Items = []*chat.AgentRenderItem{{
		ID:         "optimistic-user-3",
		UIKey:      "optimistic-user-3",
		TurnID:     "turn-3",
		Kind:       "user",
		Text:       "有现成的官方接口吗 文档啥的 ",
		Status:     "completed",
		Completed:  true,
		Optimistic: true,
	}}
	if !a.chatCtrl().ApplyAgentUserEventItem(sv3, agentproto.SessionEvent{
		SessionID: "sess-align-3",
		TurnID:    "turn-3",
		ItemID:    "user-real-3",
		Type:      "item_started",
		Text:      "Is there an official channel for this kind of thing, like an API or something?",
	}) {
		t.Fatal("expected same-TurnID translated user event to merge even before overlay arrives")
	}
	if len(sv3.Items) != 1 || sv3.Items[0].ID != "user-real-3" {
		t.Fatalf("expected exactly 1 merged user bubble, got %d items (%+v)", len(sv3.Items), sv3.Items)
	}
	if got := a.translation().UserBubbleDisplayText(chat.TranslationItemSnapshot(sv3.Items[0])); got != "有现成的官方接口吗 文档啥的 " {
		t.Fatalf("expected original Chinese text preserved without flash, got %q", got)
	}
}

func TestSelectionTranslationRoutesToSessionOwnerAndFallsBackToIngress(t *testing.T) {
	a := newApp()
	doneCh := make(chan struct{}, 4)
	a.translation().DispatchMain = func(fn func()) {
		fn()
		select {
		case doneCh <- struct{}{}:
		default:
		}
	}
	a.prefs.Translation.Enabled = true

	var (
		mu       sync.Mutex
		calledOn []string
		failDev  bool
	)
	gw := newFakeGateway("host:laptop")
	gw.Handle("plugin.translation.translate", func(_ context.Context, nodeID string, params json.RawMessage) (any, error) {
		mu.Lock()
		calledOn = append(calledOn, nodeID)
		shouldFail := failDev && nodeID == "host:dev"
		mu.Unlock()
		if shouldFail {
			return nil, errors.New("no translation backend available on this node or mesh")
		}
		if nodeID == "host:dev" {
			return kongrpc.MeshTranslateInvokeOutput{
				Translated:     "架构（来自 dev）",
				ReadingText:    "架构（来自 dev）",
				ProviderNodeID: "host:dev",
			}, nil
		}
		return kongrpc.MeshTranslateInvokeOutput{
			Translated:     "架构（来自入口回退）",
			ReadingText:    "架构（来自入口回退）",
			ProviderNodeID: "host:laptop",
		}, nil
	})
	a.setTestGateway(gw)
	a.prefs.Translation.Enabled = true

	// Bind a chat block to a remote session owned by host:dev.
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.CreateBlock(blockKindAgentChat)
	blk.SessionID = qualifyServerEntityID("host:dev", "sess-remote-1")
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	// 1. Primary path: routes directly to session owner "host:dev".
	a.translation().StartPaneSelection(a.selectionTranslationTargetNode(nil, pv, ""), &pv.TransUI, "architecture", ui.Rect{X: 10, Y: 10, W: 80, H: 20})
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for remote-owned selection translation")
	}
	if pv.TransUI.SelectionPopup == nil || pv.TransUI.SelectionPopup.ErrText != "" || pv.TransUI.SelectionPopup.Translation != "架构（来自 dev）" {
		t.Fatalf("expected translation from host:dev, got %+v", pv.TransUI.SelectionPopup)
	}
	mu.Lock()
	if len(calledOn) != 1 || calledOn[0] != "host:dev" {
		t.Fatalf("expected single call to host:dev, got %v", calledOn)
	}
	calledOn = nil
	failDev = true
	mu.Unlock()

	// 2. Fallback path: if remote owner has no translation backend, automatically falls back to ingress node "".
	a.translation().StartPaneSelection(a.selectionTranslationTargetNode(nil, pv, ""), &pv.TransUI, "architecture", ui.Rect{X: 10, Y: 10, W: 80, H: 20})
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ingress fallback selection translation")
	}
	if pv.TransUI.SelectionPopup == nil || pv.TransUI.SelectionPopup.ErrText != "" || pv.TransUI.SelectionPopup.Translation != "架构（来自入口回退）" {
		t.Fatalf("expected fallback translation from ingress node, got %+v", pv.TransUI.SelectionPopup)
	}
	mu.Lock()
	if len(calledOn) != 2 || calledOn[0] != "host:dev" || calledOn[1] != "" {
		t.Fatalf("expected call order [host:dev, \"\"], got %v", calledOn)
	}
	mu.Unlock()
}

func TestTranslationOverlayOrderingAndStop(t *testing.T) {
	a := newApp()
	a.translation().DispatchMain = func(fn func()) { fn() }
	a.prefs.Translation.Enabled = true

	var mu sync.Mutex
	var cancelInputs []kongrpc.TranslationCancelInput
	gw := newFakeGateway("host:mac-a")
	gw.Handle("plugin.translation.cancel_item", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongrpc.TranslationCancelInput
		_ = json.Unmarshal(params, &in)
		mu.Lock()
		cancelInputs = append(cancelInputs, in)
		mu.Unlock()
		return kongrpc.TranslationCancelOutput{Canceled: true}, nil
	})
	a.setTestGateway(gw)

	sv := a.chatCtrl().State.EnsureSessionView("sess-1")
	sv.Items = []*chat.AgentRenderItem{{ID: "item-1", Kind: "assistant", Text: "Build succeeded.", Completed: true, Status: "completed"}}
	item := sv.Items[0]

	ev := func(status, translated string, ts int64) agentproto.SessionEvent {
		return agentproto.SessionEvent{
			SessionID: "sess-1",
			ItemID:    "item-1",
			Type:      agentproto.SessionEventExtensionOverlay,
			Overlay: &agentproto.TurnItemOverlay{
				PluginID:    translationui.PluginID,
				Kind:        "assistant_translation",
				Status:      status,
				Translated:  translated,
				UpdatedAtMs: ts,
			},
		}
	}

	// 1. A translating marker appears, then an OLDER ready frame must not apply.
	ovTarget := chat.NewSessionOverlayTarget(sv, "sess-1")
	a.translation().ApplyExtensionOverlayEvent(ovTarget, ev("translating", "", 1000))
	if ov := item.ExtensionOverlays[translationui.PluginID]; ov == nil || ov.Status != "translating" {
		t.Fatalf("expected translating overlay, got %+v", ov)
	}
	a.translation().ApplyExtensionOverlayEvent(ovTarget, ev("ready", "构建成功。", 990))
	if ov := item.ExtensionOverlays[translationui.PluginID]; ov == nil || ov.Status != "translating" {
		t.Fatalf("older ready frame must not overwrite translating, got %+v", ov)
	}

	// 2. A newer ready frame wins, and older translating/canceled frames are ignored.
	a.translation().ApplyExtensionOverlayEvent(ovTarget, ev("ready", "构建成功。", 1010))
	a.translation().ApplyExtensionOverlayEvent(ovTarget, ev("translating", "", 1005))
	a.translation().ApplyExtensionOverlayEvent(ovTarget, ev("canceled", "", 1001))
	if ov := item.ExtensionOverlays[translationui.PluginID]; ov == nil || ov.Status != "ready" || ov.Translated != "构建成功。" {
		t.Fatalf("expected ready overlay preserved against stale frames, got %+v", ov)
	}

	// 3. A newer canceled frame drops the overlay entirely.
	a.translation().ApplyExtensionOverlayEvent(ovTarget, ev("canceled", "", 1020))
	if ov := item.ExtensionOverlays[translationui.PluginID]; ov != nil {
		t.Fatalf("expected canceled overlay removed, got %+v", ov)
	}
	if item.ExtensionOverlays != nil {
		t.Fatalf("expected empty overlay map collapsed, got %+v", item.ExtensionOverlays)
	}

	// 4. Stop removes the local spinner immediately and asks the owning node to cancel.
	a.translation().ApplyExtensionOverlayEvent(ovTarget, ev("translating", "", 1030))
	a.translation().StopItemTranslation("sess-1", item.ID)
	if ov := item.ExtensionOverlays[translationui.PluginID]; ov != nil {
		t.Fatalf("expected local overlay removed on stop, got %+v", ov)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(cancelInputs)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	got := append([]kongrpc.TranslationCancelInput(nil), cancelInputs...)
	mu.Unlock()
	if len(got) != 1 || got[0].ItemID != "item-1" || got[0].SessionID != "sess-1" {
		t.Fatalf("expected one cancel RPC for item-1, got %+v", got)
	}
}

func TestHoverTranslateActionUsesCacheAndAppliesImmediateResult(t *testing.T) {
	a := newApp()
	a.translation().DispatchMain = func(fn func()) { fn() }
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.DefaultEnabled = true

	var (
		mu       sync.Mutex
		gotForce = true
		called   bool
	)
	gw := newFakeGateway("host:mac-cache")
	gw.Handle("plugin.translation.retranslate_item", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongrpc.TranslationRetranslateInput
		_ = json.Unmarshal(params, &in)
		mu.Lock()
		gotForce = in.Force
		called = true
		mu.Unlock()
		return agentproto.TurnItemOverlay{
			PluginID:    translationui.PluginID,
			Kind:        "assistant_translation",
			Status:      "ready",
			Translated:  "直接命中的缓存译文",
			ReadingText: "直接命中的缓存译文",
			UpdatedAtMs: time.Now().UnixMilli(),
		}, nil
	})
	a.setTestGateway(gw)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.DefaultEnabled = true

	sv := a.chatCtrl().State.EnsureSessionView("sess-hover-cache")
	item := &chat.AgentRenderItem{
		ID:        "asst-hover-1",
		Kind:      "assistant",
		Text:      "Cached English message.",
		Status:    "completed",
		Completed: true,
	}
	sv.Items = []*chat.AgentRenderItem{item}
	sv.IndexRenderItem(item)

	// Simulate the hover Translate action (force=false) and verify it applies the cached overlay immediately.
	a.translation().RequestItemTranslation("sess-hover-cache", agentproto.EngineCodex, item.ID, item.Text, false)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := called
		mu.Unlock()
		if done && item.ExtensionOverlays[translationui.PluginID] != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	wasCalled := called
	forceFlag := gotForce
	mu.Unlock()
	if !wasCalled || forceFlag {
		t.Fatalf("expected hover translation to call retranslate_item with Force=false, called=%v force=%v", wasCalled, forceFlag)
	}
	if ov := item.ExtensionOverlays[translationui.PluginID]; ov == nil || ov.Translated != "直接命中的缓存译文" {
		t.Fatalf("expected immediate cached overlay applied, got %+v", ov)
	}
}
