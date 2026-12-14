//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/testpreview"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
	"kong/internal/ui/kit"
)

const fakeChatTestTimeout = 5 * time.Second

type fakeUISession struct {
	meta         agentproto.Session
	sdkSess      *fakeagent.Session
	activeTurnID string
}

// fakeChatHarness wires a programmable fakeagent.Client directly underneath
// FakeGateway and *app, keeping UI tests free of agentsvc.Service, SQLite,
// vendor SDK packages, and wall-clock sleeps.
type fakeChatHarness struct {
	t   *testing.T
	app *app
	gw  *FakeGateway
	sdk *fakeagent.Client

	mu          sync.Mutex
	seq         atomic.Uint64
	project     agentproto.Project
	sessions    map[string]*fakeUISession
	pendingReqs map[string]chan fakeagent.InteractionDecision

	evtCh     chan agentproto.SessionEvent
	attachCh  chan string
	turnRPCCh chan string
}

func newFakeChatHarness(t *testing.T, caps fakeagent.Capabilities, models []fakeagent.ModelInfo) *fakeChatHarness {
	t.Helper()
	sdk := fakeagent.NewClient(fakeagent.ClientConfig{
		Capabilities: caps,
		Models:       models,
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	gw := newFakeGateway(localServerID)
	a.setTestGateway(gw)

	h := &fakeChatHarness{
		t:           t,
		app:         a,
		gw:          gw,
		sdk:         sdk,
		sessions:    make(map[string]*fakeUISession),
		pendingReqs: make(map[string]chan fakeagent.InteractionDecision),
		evtCh:       make(chan agentproto.SessionEvent, 256),
		attachCh:    make(chan string, 32),
		turnRPCCh:   make(chan string, 32),
	}
	h.project = agentproto.Project{
		ID:        "proj-fake-ui",
		Name:      "Fake Workspace",
		RootPath:  t.TempDir(),
		CreatedAt: 1700000000,
		UpdatedAt: 1700000000,
	}
	h.registerGatewayHandlers()
	a.chatCtrl().ApplyAgentIndex(h.indexSnapshot())
	a.chatCtrl().ApplyProviderStatusSnapshot(localServerID, h.providerStatusSnapshot())
	return h
}

func (h *fakeChatHarness) Port() *agentchat.GatewayPort {
	return agentchat.NewGatewayPort(h.gw)
}

func (h *fakeChatHarness) UpdateProvider(caps fakeagent.Capabilities, models []fakeagent.ModelInfo) {
	h.sdk.SetCapabilities(caps)
	h.sdk.SetModels(models)
	snap := h.providerStatusSnapshot()
	h.app.chatCtrl().ApplyProviderStatusSnapshot(localServerID, snap)
	h.app.chatCtrl().ApplyAgentIndex(h.indexSnapshot())
}

func (h *fakeChatHarness) CreateSession(title string, cfg fakeagent.SessionConfig) agentproto.Session {
	h.t.Helper()
	if strings.TrimSpace(cfg.Cwd) == "" {
		cfg.Cwd = h.project.RootPath
	}
	if strings.TrimSpace(cfg.SessionID) == "" {
		cfg.SessionID = fmt.Sprintf("fake-sess-%d", h.seq.Add(1))
	}
	sessID := cfg.SessionID
	if strings.TrimSpace(title) == "" {
		title = "Fake Session"
	}

	var uiSess *fakeUISession
	cfg.OnEvent = func(raw fakeagent.Event) {
		h.handleSDKEvent(sessID, uiSess.sdkSess.ThreadID(), raw)
	}
	cfg.OnInteraction = func(ctx context.Context, req fakeagent.InteractionRequest) (fakeagent.InteractionDecision, error) {
		return h.handleSDKInteraction(ctx, sessID, uiSess.sdkSess.ThreadID(), req)
	}

	sdkSess := h.sdk.OpenSession(cfg)
	nowUnix := time.Now().Unix()
	meta := agentproto.Session{
		ID:            sessID,
		ProjectID:     h.project.ID,
		Title:         title,
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineFake, sdkSess.Model(), sdkSess.Effort(), ""),
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
		Status:        "idle",
		CreatedAt:     nowUnix,
		UpdatedAt:     nowUnix,
	}
	uiSess = &fakeUISession{
		meta:    meta,
		sdkSess: sdkSess,
	}

	h.mu.Lock()
	h.sessions[sessID] = uiSess
	h.mu.Unlock()

	h.t.Cleanup(func() {
		_ = sdkSess.Close()
	})

	h.app.chatCtrl().ApplyAgentIndex(h.indexSnapshot())
	return meta
}

func (h *fakeChatHarness) BindSession(tt *testpreview.Tester, sessionID string) {
	h.t.Helper()
	h.app.chatCtrl().BindActivePaneToSession(sessionID)
	tt.Frame()
	if sv := h.app.chatCtrl().State.Sessions[sessionID]; sv != nil && !sv.Hydration.Hydrated {
		select {
		case <-h.attachCh:
		case <-time.After(fakeChatTestTimeout):
			h.t.Fatalf("timed out waiting for agent.session.attach on %s", sessionID)
		}
		tt.Frame()
	}
}

func (h *fakeChatHarness) Pump(tt *testpreview.Tester) int {
	h.t.Helper()
	count := 0
	for {
		select {
		case ev := <-h.evtCh:
			h.app.chatCtrl().ApplyAgentSessionEvent(ev)
			count++
		default:
			if count > 0 {
				tt.Frame()
			}
			return count
		}
	}
}

func (h *fakeChatHarness) WaitForEvent(tt *testpreview.Tester, evType string) agentproto.SessionEvent {
	h.t.Helper()
	timer := time.NewTimer(fakeChatTestTimeout)
	defer timer.Stop()
	for {
		select {
		case ev := <-h.evtCh:
			h.app.chatCtrl().ApplyAgentSessionEvent(ev)
			tt.Frame()
			if ev.Type == evType {
				return ev
			}
		case <-timer.C:
			h.t.Fatalf("timed out waiting for session event %q", evType)
			return agentproto.SessionEvent{}
		}
	}
}

func (h *fakeChatHarness) WaitForTurnDone(tt *testpreview.Tester) agentproto.SessionEvent {
	h.t.Helper()
	ev := h.WaitForEvent(tt, "turn_completed")
	h.Pump(tt)
	tt.Frame()
	return ev
}

func (h *fakeChatHarness) WaitForPendingRequest(tt *testpreview.Tester) agentproto.SessionEvent {
	h.t.Helper()
	ev := h.WaitForEvent(tt, "request_opened")
	h.Pump(tt)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	return ev
}

func (h *fakeChatHarness) indexSnapshot() agentproto.IndexSnapshot {
	h.mu.Lock()
	sessions := make([]agentproto.Session, 0, len(h.sessions))
	for _, s := range h.sessions {
		sessions = append(sessions, s.meta)
	}
	h.mu.Unlock()
	return agentproto.IndexSnapshot{
		Projects: []agentproto.Project{h.project},
		Sessions: sessions,
	}
}

func (h *fakeChatHarness) providerStatusSnapshot() agentproto.ProviderStatusSnapshot {
	caps := fakeSDKToProtoCaps(h.sdk.Capabilities())
	sdkModels := h.sdk.Models()
	models := make([]agentproto.ModelOption, 0, len(sdkModels))
	for _, m := range sdkModels {
		modelID := strings.TrimSpace(m.Model)
		if modelID == "" {
			modelID = strings.TrimSpace(m.ID)
		}
		models = append(models, agentproto.ModelOption{
			ID:                     m.ID,
			Model:                  modelID,
			DisplayName:            m.DisplayName,
			IsDefault:              m.IsDefault,
			DefaultReasoningEffort: m.DefaultEffort,
			SupportedEfforts:       append([]string(nil), m.SupportedEfforts...),
			ContextWindows:         append([]string(nil), m.ContextWindows...),
			DefaultContextWindow:   m.DefaultContextWindow,
			ServiceTiers:           append([]string(nil), m.ServiceTiers...),
			InputModalities:        append([]string(nil), m.InputModalities...),
			SupportsThinkingToggle: m.SupportsThinkingToggle,
			SupportsUltracode:      m.SupportsUltracode,
		})
	}
	return agentproto.ProviderStatusSnapshot{
		Driver:          agentproto.EngineFake,
		Running:         true,
		Installed:       true,
		Authenticated:   true,
		Ready:           true,
		HasCapabilities: true,
		Capabilities:    caps,
		Models:          models,
	}
}

func fakeSDKToProtoCaps(c fakeagent.Capabilities) agentproto.ProviderCapabilities {
	return agentproto.ProviderCapabilities{
		SupportsNonDestructiveSteer:   c.SupportsNonDestructiveSteer,
		SupportsInSessionModelSwitch:  c.SupportsInSessionModelSwitch,
		SupportsDynamicMCP:            c.SupportsDynamicMCP,
		SupportsNativeFork:            c.SupportsNativeFork,
		SupportsManualCompact:         c.SupportsManualCompact,
		SupportsNativeReview:          c.SupportsNativeReview,
		SupportsTurnRollback:          c.SupportsTurnRollback,
		SupportsBackgroundTasks:       c.SupportsBackgroundTasks,
		SupportsStopTask:              c.SupportsStopTask,
		SupportsExternalHistoryImport: c.SupportsExternalHistoryImport,
		SupportsRuntimeModeLimits:     c.SupportsRuntimeModeLimits,
		SupportsMCPOAuth:              c.SupportsMCPOAuth,
		SupportsFastMode:              c.SupportsFastMode,
		SupportsPromptUltrathink:      c.SupportsPromptUltrathink,
		PreserveBackgroundOnIdle:      c.PreserveBackgroundOnIdle,
	}
}

func (h *fakeChatHarness) registerGatewayHandlers() {
	h.gw.Handle("agent.index.list", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return h.indexSnapshot(), nil
	})
	providerStatusHandler := func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &in)
		}
		if strings.TrimSpace(in.Driver) != "" && agentproto.NormalizeEngine(in.Driver) != agentproto.EngineFake {
			return agentproto.ProviderStatusSnapshot{Driver: in.Driver}, nil
		}
		return h.providerStatusSnapshot(), nil
	}
	h.gw.Handle("provider.status", providerStatusHandler)
	h.gw.Handle("provider.refresh", providerStatusHandler)
	h.gw.Handle("provider.runtime_mode_limits", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return map[string]any{"restricted": false}, nil
	})
	h.gw.Handle("provider.task.stop", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
			TaskID    string `json:"task_id"`
		}
		_ = json.Unmarshal(raw, &in)
		_ = h.sdk.RecordStopTask(in.SessionID, in.TaskID)
		return map[string]any{"ok": true}, nil
	})
	h.gw.Handle("agent.session.attach", h.handleAttachRPC)
	h.gw.Handle("agent.session.set_selection", h.handleSetSelectionRPC)
	h.gw.Handle("agent.turn.start", h.handleTurnStartRPC)
	h.gw.Handle("agent.turn.steer", h.handleTurnSteerRPC)
	h.gw.Handle("agent.turn.interrupt", h.handleTurnInterruptRPC)
	h.gw.Handle("agent.request.respond", h.handleRespondRPC)
	h.gw.Handle("agent.session.compact", h.handleCompactRPC)
}

func (h *fakeChatHarness) handleAttachRPC(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(raw, &in)
	h.mu.Lock()
	uiSess := h.sessions[in.SessionID]
	var (
		meta         agentproto.Session
		activeTurnID string
	)
	if uiSess != nil {
		meta = uiSess.meta
		activeTurnID = uiSess.activeTurnID
	}
	h.mu.Unlock()
	select {
	case h.attachCh <- in.SessionID:
	default:
	}
	return agentproto.HydrateResult{
		Session:      meta,
		ActiveTurnID: activeTurnID,
		LastSeq:      h.seq.Load(),
	}, nil
}

func (h *fakeChatHarness) handleSetSelectionRPC(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var in struct {
		SessionID       string `json:"session_id"`
		Engine          string `json:"engine"`
		Model           string `json:"model"`
		ReasoningEffort string `json:"reasoning_effort"`
		ServiceTier     string `json:"service_tier"`
		ContextWindow   string `json:"context_window"`
		AlwaysThinking  *bool  `json:"always_thinking"`
		Ultracode       *bool  `json:"ultracode"`
	}
	_ = json.Unmarshal(raw, &in)
	h.mu.Lock()
	uiSess := h.sessions[in.SessionID]
	if uiSess != nil {
		sel := agentproto.NewUserSelectionProfile(
			firstNonEmptyString(in.Engine, agentproto.EngineFake),
			firstNonEmptyString(in.Model, uiSess.meta.UserSelection.Model),
			firstNonEmptyString(in.ReasoningEffort, uiSess.meta.UserSelection.Effort),
			firstNonEmptyString(in.ServiceTier, uiSess.meta.UserSelection.ServiceTier),
		)
		sel.ContextWindow = in.ContextWindow
		sel.AlwaysThinking = in.AlwaysThinking
		if in.Ultracode != nil {
			sel.Ultracode = *in.Ultracode
		}
		uiSess.meta.UserSelection = sel
		uiSess.meta.UpdatedAt = time.Now().Unix()
	}
	var meta agentproto.Session
	var sdkSess *fakeagent.Session
	if uiSess != nil {
		meta = uiSess.meta
		sdkSess = uiSess.sdkSess
	}
	h.mu.Unlock()
	if sdkSess != nil && in.Model != "" {
		_ = sdkSess.SwitchModel(in.Model, in.ReasoningEffort)
	}
	return map[string]any{"session": meta}, nil
}

func (h *fakeChatHarness) handleTurnStartRPC(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
	var in struct {
		SessionID       string `json:"session_id"`
		Prompt          string `json:"prompt"`
		Model           string `json:"model"`
		ReasoningEffort string `json:"reasoning_effort"`
		RuntimeMode     string `json:"runtime_mode"`
		ServiceTier     string `json:"service_tier"`
		ContextWindow   string `json:"context_window"`
		AlwaysThinking  *bool  `json:"always_thinking"`
		Ultracode       bool   `json:"ultracode"`
		Skills          []struct {
			Name string `json:"name"`
		} `json:"skills"`
		Mentions []struct {
			Path string `json:"path"`
		} `json:"mentions"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	h.mu.Lock()
	uiSess := h.sessions[in.SessionID]
	h.mu.Unlock()
	if uiSess == nil {
		return nil, fmt.Errorf("session %q not found", in.SessionID)
	}
	turnIn := fakeagent.TurnInput{
		SessionID:      in.SessionID,
		Prompt:         in.Prompt,
		Model:          in.Model,
		Effort:         in.ReasoningEffort,
		ServiceTier:    in.ServiceTier,
		ContextWindow:  in.ContextWindow,
		AlwaysThinking: in.AlwaysThinking,
		Ultracode:      in.Ultracode,
		RuntimeMode:    in.RuntimeMode,
	}
	for _, sk := range in.Skills {
		turnIn.Skills = append(turnIn.Skills, sk.Name)
	}
	for _, mt := range in.Mentions {
		turnIn.Mentions = append(turnIn.Mentions, mt.Path)
	}
	turnID, err := uiSess.sdkSess.StartTurn(ctx, turnIn)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	uiSess.activeTurnID = turnID
	uiSess.meta.Status = "running"
	meta := uiSess.meta
	h.mu.Unlock()

	h.enqueueEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: in.SessionID,
		ThreadID:  uiSess.sdkSess.ThreadID(),
		TurnID:    turnID,
		ItemID:    "user-" + turnID,
		Text:      in.Prompt,
		Status:    "completed",
		Item: &agentproto.TurnItem{
			ID:     "user-" + turnID,
			Kind:   "user",
			Text:   in.Prompt,
			Status: "completed",
		},
	})
	select {
	case h.turnRPCCh <- turnID:
	default:
	}
	return map[string]any{"session": meta, "turn_id": turnID}, nil
}

func (h *fakeChatHarness) handleTurnSteerRPC(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
	var in agentproto.StartTurnOptions
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	h.mu.Lock()
	uiSess := h.sessions[in.SessionID]
	h.mu.Unlock()
	if uiSess == nil {
		return nil, fmt.Errorf("session %q not found", in.SessionID)
	}
	turnID, steered, err := uiSess.sdkSess.SteerTurn(ctx, fakeagent.TurnInput{
		SessionID:     in.SessionID,
		Prompt:        in.Prompt,
		Model:         in.Model,
		Effort:        in.ReasoningEffort,
		ServiceTier:   in.ServiceTier,
		ContextWindow: in.ContextWindow,
		RuntimeMode:   in.RuntimeMode,
	})
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	meta := uiSess.meta
	h.mu.Unlock()
	return map[string]any{"session": meta, "turn_id": turnID, "steered": steered}, nil
}

func (h *fakeChatHarness) handleTurnInterruptRPC(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(raw, &in)
	h.mu.Lock()
	uiSess := h.sessions[in.SessionID]
	h.mu.Unlock()
	if uiSess == nil {
		return nil, fmt.Errorf("session %q not found", in.SessionID)
	}
	if err := uiSess.sdkSess.InterruptTurn(""); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (h *fakeChatHarness) handleRespondRPC(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var in struct {
		SessionID      string                      `json:"session_id"`
		SessionIDCamel string                      `json:"sessionId"`
		RequestID      string                      `json:"request_id"`
		RequestIDCamel string                      `json:"requestId"`
		Decision       *agentproto.RequestDecision `json:"decision"`
		Action         string                      `json:"action"`
		GrantScope     string                      `json:"grantScope"`
		Answers        map[string][]string         `json:"answers"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	sessID := firstNonEmptyString(in.SessionID, in.SessionIDCamel)
	reqID := firstNonEmptyString(in.RequestID, in.RequestIDCamel)
	dec := fakeagent.InteractionDecision{
		Action:     in.Action,
		GrantScope: in.GrantScope,
		Answers:    in.Answers,
	}
	if in.Decision != nil {
		dec.Action = in.Decision.Action
		dec.GrantScope = in.Decision.GrantScope
		dec.Answers = in.Decision.Answers
	}

	h.mu.Lock()
	ch := h.pendingReqs[reqID]
	delete(h.pendingReqs, reqID)
	h.mu.Unlock()
	if ch == nil {
		return nil, fmt.Errorf("pending request %q not found", reqID)
	}
	h.enqueueEvent(agentproto.SessionEvent{
		Type:      "request_resolved",
		SessionID: sessID,
		RequestID: reqID,
		Outcome:   dec.Action,
	})
	ch <- dec
	return map[string]any{"ok": true}, nil
}

func (h *fakeChatHarness) handleCompactRPC(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	var in struct {
		SessionID      string `json:"session_id"`
		SessionIDCamel string `json:"sessionId"`
	}
	_ = json.Unmarshal(raw, &in)
	sessID := firstNonEmptyString(in.SessionID, in.SessionIDCamel)
	h.mu.Lock()
	uiSess := h.sessions[sessID]
	h.mu.Unlock()
	if uiSess == nil {
		return nil, fmt.Errorf("session %q not found", sessID)
	}
	if err := uiSess.sdkSess.Compact(8000, 2000); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (h *fakeChatHarness) enqueueEvent(ev agentproto.SessionEvent) {
	ev.Seq = h.seq.Add(1)
	h.evtCh <- ev
}

func (h *fakeChatHarness) handleSDKInteraction(ctx context.Context, sessID, threadID string, req fakeagent.InteractionRequest) (fakeagent.InteractionDecision, error) {
	pending := agentproto.PendingRequest{
		ID:        req.ID,
		SessionID: sessID,
		ThreadID:  threadID,
		TurnID:    req.TurnID,
		ItemID:    req.ItemID,
		Kind:      agentproto.PendingRequestKind(req.Kind),
		CreatedAt: time.Now().Unix(),
		ToolName:  req.ToolName,
		Command:   req.Command,
		Cwd:       req.Cwd,
		Reason:    req.Reason,
	}
	for _, ch := range req.Changes {
		pending.Changes = append(pending.Changes, agentproto.FileChangeMeta{
			Path:      ch.Path,
			Kind:      ch.Kind,
			MovePath:  ch.MovePath,
			Additions: ch.Additions,
			Deletions: ch.Deletions,
			Diff:      ch.Diff,
		})
	}
	for _, q := range req.Questions {
		pq := agentproto.PendingQuestion{
			ID:            q.ID,
			Header:        q.Header,
			Question:      q.Question,
			IsOther:       true,
			IsMultiSelect: q.IsMultiSelect,
		}
		for _, opt := range q.Options {
			pq.Options = append(pq.Options, agentproto.PendingQuestionOption{
				Label:       opt.Label,
				Description: opt.Description,
				Preview:     opt.Preview,
			})
		}
		pending.Questions = append(pending.Questions, pq)
	}
	ch := make(chan fakeagent.InteractionDecision, 1)
	h.mu.Lock()
	h.pendingReqs[req.ID] = ch
	h.mu.Unlock()

	h.enqueueEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: sessID,
		ThreadID:  threadID,
		TurnID:    req.TurnID,
		ItemID:    req.ItemID,
		RequestID: req.ID,
		Request:   &pending,
	})

	select {
	case dec := <-ch:
		return dec, nil
	case <-ctx.Done():
		h.mu.Lock()
		delete(h.pendingReqs, req.ID)
		h.mu.Unlock()
		return fakeagent.InteractionDecision{}, ctx.Err()
	}
}

func (h *fakeChatHarness) handleSDKEvent(sessID, threadID string, raw fakeagent.Event) {
	emit := func(ev agentproto.SessionEvent) {
		ev.SessionID = sessID
		ev.ThreadID = threadID
		h.enqueueEvent(ev)
	}
	emitItemStatus := func(turnID, itemID, status string, item *agentproto.TurnItem) {
		evType := "item_started"
		if status != "" && status != "running" {
			evType = "item_completed"
		}
		emit(agentproto.SessionEvent{Type: evType, TurnID: turnID, ItemID: itemID, Status: status, Item: item})
	}

	switch ev := raw.(type) {
	case fakeagent.TurnStartedEvent:
		emit(agentproto.SessionEvent{Type: "turn_started", TurnID: ev.TurnID})
	case fakeagent.ThoughtDeltaEvent:
		if ev.Summary != "" {
			emit(agentproto.SessionEvent{Type: "reasoning_summary_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Delta: ev.Summary})
		}
		if ev.Delta != "" {
			emit(agentproto.SessionEvent{Type: "reasoning_text_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Delta: ev.Delta})
		}
	case fakeagent.ThoughtCompletedEvent:
		emit(agentproto.SessionEvent{
			Type:           "item_completed",
			TurnID:         ev.TurnID,
			ItemID:         ev.ItemID,
			DurationMs:     ev.DurationMs,
			ThoughtSummary: ev.Summary,
			ThoughtText:    ev.Text,
			Status:         "completed",
			Item: &agentproto.TurnItem{
				ID:             ev.ItemID,
				Kind:           "thought",
				Status:         "completed",
				ThoughtSummary: ev.Summary,
				ThoughtText:    ev.Text,
				DurationMs:     ev.DurationMs,
			},
		})
	case fakeagent.TextDeltaEvent:
		status := ""
		if ev.Phase == "commentary" {
			status = "commentary"
		}
		emit(agentproto.SessionEvent{Type: "agent_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Phase: ev.Phase, Status: status, Delta: ev.Delta})
	case fakeagent.TextCompletedEvent:
		kind := "assistant"
		if ev.Phase == "commentary" {
			kind = "commentary"
		}
		emit(agentproto.SessionEvent{
			Type:   "item_completed",
			TurnID: ev.TurnID,
			ItemID: ev.ItemID,
			Phase:  ev.Phase,
			Text:   ev.Text,
			Status: "completed",
			Item:   &agentproto.TurnItem{ID: ev.ItemID, Kind: kind, Phase: ev.Phase, Text: ev.Text, Status: "completed"},
		})
	case fakeagent.CommandEvent:
		actions := make([]agentproto.CommandActionMeta, 0, len(ev.Actions))
		for _, act := range ev.Actions {
			actions = append(actions, agentproto.CommandActionMeta{
				Kind: act.Kind, Path: act.Path, Name: act.Name, Query: act.Query, Command: act.Command,
			})
		}
		emitItemStatus(ev.TurnID, ev.ItemID, ev.Status, &agentproto.TurnItem{
			ID: ev.ItemID, Kind: "command", Command: ev.Command, Cwd: ev.Cwd, Output: ev.Output,
			Status: ev.Status, ExitCode: ev.ExitCode, DurationMs: ev.DurationMs, Actions: actions,
		})
	case fakeagent.FileChangeEvent:
		changes := make([]agentproto.FileChangeMeta, 0, len(ev.Changes))
		for _, ch := range ev.Changes {
			changes = append(changes, agentproto.FileChangeMeta{
				Path: ch.Path, Kind: ch.Kind, MovePath: ch.MovePath, Additions: ch.Additions, Deletions: ch.Deletions, Diff: ch.Diff,
			})
		}
		emitItemStatus(ev.TurnID, ev.ItemID, ev.Status, &agentproto.TurnItem{
			ID: ev.ItemID, Kind: "file_change", Status: ev.Status, Changes: changes,
		})
	case fakeagent.CompactionEvent:
		emit(agentproto.SessionEvent{
			Type:   "item_completed",
			TurnID: ev.TurnID,
			ItemID: ev.ItemID,
			Status: "completed",
			Item: &agentproto.TurnItem{
				ID:                  ev.ItemID,
				Kind:                "compaction",
				Status:              "completed",
				CompactedFromTokens: ev.CompactedFromTokens,
				CompactedToTokens:   ev.CompactedToTokens,
			},
		})
	case fakeagent.TurnCompletedEvent:
		h.mu.Lock()
		if uiSess := h.sessions[sessID]; uiSess != nil {
			uiSess.activeTurnID = ""
			uiSess.meta.Status = "idle"
		}
		h.mu.Unlock()
		emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: ev.TurnID, Status: ev.Status, Error: ev.ErrorMessage})
	}
}
