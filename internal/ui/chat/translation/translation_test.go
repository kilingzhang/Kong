package translation

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestTranslationOverridesAndPendingPromptRecovery(t *testing.T) {
	host := newFakeTranslationHost()
	ctrl := NewController(host)

	if !ctrl.EnabledFor("sess-1", agentproto.EngineCodex) {
		t.Fatal("expected enabled by default")
	}
	ctrl.SetAgentOverride("local", agentproto.EngineClaude, false)
	if ctrl.EnabledFor("sess-1", agentproto.EngineClaude) {
		t.Fatal("expected agent override to disable Claude")
	}
	ctrl.SetSessionOverride("sess-1", true)
	if !ctrl.EnabledFor("sess-1", agentproto.EngineClaude) || ctrl.ScopeSource("sess-1", agentproto.EngineClaude) != "session" {
		t.Fatal("expected session override to take precedence over the agent override")
	}
	ctrl.SetSessionOverride("@hostid:node-a/sess-2", false)
	if !ctrl.EnabledFor("sess-1", agentproto.EngineClaude) {
		t.Fatal("expected another device's session override to leave the local device unchanged")
	}
	if ctrl.EnabledFor("@hostid:node-a/sess-2", agentproto.EngineClaude) {
		t.Fatal("expected the remote device's own session override to disable translation there")
	}
	ctrl.ClearSessionOverride("sess-1")
	if ctrl.ScopeSource("sess-1", agentproto.EngineClaude) != "agent" {
		t.Fatalf("expected agent scope after clear, got %q", ctrl.ScopeSource("sess-1", agentproto.EngineClaude))
	}
	if v, ok := lookupSessionOverride(map[string]bool{"@hostid:node-a/sess-9": true}, "sess-9"); !ok || !v {
		t.Fatal("expected legacy qualified session override keys to match their raw ID")
	}

	ctrl.RecordPendingUser("sess-1", "blk-1", "Translate this", &agentproto.TurnItemOverlay{
		Kind:         "user_translation",
		OriginalText: "翻译这段",
	}, "")
	if got := ctrl.UserOriginalPromptForSent("sess-1", "blk-1", "Translate this"); got != "翻译这段" {
		t.Fatalf("unexpected recovered prompt: %q", got)
	}
}

func TestSendErrorsAndSelectionDirection(t *testing.T) {
	if msg, ok := SendErrorMessage(&kongproto.APIError{Code: kongproto.ErrCodeTranslationFailed, Message: "quota"}); !ok || msg != "quota" {
		t.Fatalf("unexpected APIError translation parse: ok=%v msg=%q", ok, msg)
	}
	if !IsSendError(SendError{Err: errors.New("boom")}) {
		t.Fatal("expected SendError recognized")
	}
	if SelectionDirection("请解释这个架构") != "zh_to_en" {
		t.Fatal("expected zh_to_en")
	}
	if SelectionDirection("Explain this architecture") != "en_to_zh" {
		t.Fatal("expected en_to_zh")
	}
}

type fakeRequestOverlayTarget struct {
	reqOverlays  map[string]map[string]*agentproto.TurnItemOverlay
	itemOverlays map[string]*map[string]*agentproto.TurnItemOverlay
	bumps        int
}

func (f *fakeRequestOverlayTarget) SessionID() string { return "sess-req-1" }
func (f *fakeRequestOverlayTarget) FindByID(itemID string) (*map[string]*agentproto.TurnItemOverlay, bool) {
	p, ok := f.itemOverlays[itemID]
	return p, ok
}
func (f *fakeRequestOverlayTarget) FindAndNormalizeUser(string, string, string, string) (*map[string]*agentproto.TurnItemOverlay, bool) {
	return nil, false
}
func (f *fakeRequestOverlayTarget) BumpContentSeq() { f.bumps++ }
func (f *fakeRequestOverlayTarget) ApplyRequestOverlay(requestID, pid string, ov *agentproto.TurnItemOverlay) bool {
	if ov == nil {
		return false
	}
	if strings.EqualFold(ov.Status, "canceled") {
		if m := f.reqOverlays[requestID]; m != nil {
			delete(m, pid)
			return true
		}
		return false
	}
	if f.reqOverlays[requestID] == nil {
		f.reqOverlays[requestID] = make(map[string]*agentproto.TurnItemOverlay)
	}
	f.reqOverlays[requestID][pid] = ov.Clone()
	return true
}

func TestRequestTranslationDeduplicatesAndAppliesOverlayEvents(t *testing.T) {
	host := newFakeTranslationHost()
	nc := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
	nc.Translation.Enabled = true
	nc.Translation.Plugin.Enabled = true
	nc.Translation.Plugin.Configured = true
	nc.Translation.Plugin.DefaultEnabled = true
	host.nodeCfg[localServerID] = nc

	var calls int
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	host.callNodeFn = func(_ context.Context, _ string, method string, params, out any) error {
		if method == "plugin.translation.retranslate_request" {
			calls++
			in := params.(kongrpc.TranslationRetranslateRequestInput)
			if in.RequestID != "req-1" {
				t.Fatalf("unexpected request id: %q", in.RequestID)
			}
			raw, _ := json.Marshal(map[string]any{"queued": true})
			_ = json.Unmarshal(raw, out)
			started <- struct{}{}
			<-release
		}
		return nil
	}
	ctrl := NewController(host)
	req := agentproto.PendingRequest{
		ID:        "req-1",
		SessionID: "sess-req-1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{ID: "q1", Question: "Proceed?"}},
	}
	// Repeat calls while queued must deduplicate to a single RPC.
	ctrl.RequestPendingRequestTranslation("sess-req-1", req, false)
	ctrl.RequestPendingRequestTranslation("sess-req-1", req, false)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for first retranslate_request call")
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	if calls != 1 {
		t.Fatalf("expected deduplicated 1 RPC call while in-flight, got %d", calls)
	}

	itemMap := map[string]*agentproto.TurnItemOverlay{}
	target := &fakeRequestOverlayTarget{
		reqOverlays:  map[string]map[string]*agentproto.TurnItemOverlay{},
		itemOverlays: map[string]*map[string]*agentproto.TurnItemOverlay{"answered-input:req-1": &itemMap},
	}
	ctrl.ApplyExtensionOverlayEvent(target, agentproto.SessionEvent{
		SessionID: "sess-req-1",
		RequestID: "req-1",
		ItemID:    "answered-input:req-1",
		Type:      agentproto.SessionEventExtensionOverlay,
		SessionEventExtensions: agentproto.SessionEventExtensions{
			Overlay: &agentproto.TurnItemOverlay{
				PluginID: PluginID,
				Kind:     "request_translation",
				Status:   "ready",
				Questions: []agentproto.QuestionTranslation{
					{ID: "q1", Question: "是否继续？"},
				},
			},
		},
	})
	if target.bumps != 1 {
		t.Fatalf("expected BumpContentSeq once, got %d", target.bumps)
	}
	if target.reqOverlays["req-1"][PluginID] == nil || target.reqOverlays["req-1"][PluginID].Questions[0].Question != "是否继续？" {
		t.Fatalf("expected request overlay stored, got %+v", target.reqOverlays)
	}
	if itemMap[PluginID] == nil || itemMap[PluginID].Questions[0].Question != "是否继续？" {
		t.Fatalf("expected answered-input item overlay stored, got %+v", itemMap)
	}
	ctrl.Mu.Lock()
	inFlightLeft := len(ctrl.InFlightRequests)
	ctrl.Mu.Unlock()
	if inFlightLeft != 0 {
		t.Fatalf("expected terminal overlay event to clear InFlightRequests, got %d", inFlightLeft)
	}
}

func TestTranslateDocumentFallsBackToThisDevice(t *testing.T) {
	type result struct {
		translated []string
		errText    string
	}
	h := newFakeTranslationHost()
	c := NewController(h)
	ask := func(ctx context.Context, answer func(nodeID string, in kongrpc.MeshTranslateInvokeInput) ([]string, error)) chan result {
		h.callNodeFn = func(_ context.Context, nodeID, method string, params, out any) error {
			in := params.(kongrpc.MeshTranslateInvokeInput)
			if method != "plugin.translation.translate" || !in.Document || in.ContextHint != "# Guide" {
				t.Errorf("asked %s with %+v", method, in)
			}
			translated, err := answer(nodeID, in)
			out.(*kongrpc.MeshTranslateInvokeOutput).BatchTranslated = translated
			return err
		}
		done := make(chan result, 1)
		c.TranslateDocument(ctx, DocumentRequest{TargetNodeID: "mac-2", Pieces: []string{"One", "Two"}, Outline: "# Guide"},
			func(translated []string, errText string) { done <- result{translated, errText} })
		return done
	}

	got := <-ask(context.Background(), func(nodeID string, in kongrpc.MeshTranslateInvokeInput) ([]string, error) {
		if nodeID == "mac-2" {
			return nil, errors.New("offline")
		}
		return []string{"一", ""}, nil
	})
	if got.errText != "" || !slices.Equal(got.translated, []string{"一", ""}) {
		t.Errorf("with the file's computer offline: %+v", got)
	}

	got = <-ask(context.Background(), func(string, kongrpc.MeshTranslateInvokeInput) ([]string, error) { return []string{"一"}, nil })
	if got.errText == "" || got.translated != nil {
		t.Errorf("a miscounted answer was taken: %+v", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := ask(ctx, func(string, kongrpc.MeshTranslateInvokeInput) ([]string, error) {
		cancel()
		return []string{"一", "二"}, nil
	})
	select {
	case got := <-done:
		t.Errorf("a closed document got %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
}
