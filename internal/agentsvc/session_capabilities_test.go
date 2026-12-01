//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"strings"
	"testing"
	"time"
)

func TestSessionCapabilitiesLifecycleAndGuards(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("Demo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	rootSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           "Alpha Investigation",
		Model:           "gpt-5.3-codex",
		ReasoningEffort: "high",
		RuntimeMode:     agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	roSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Read Only Session",
		RuntimeMode: agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatalf("CreateSession read-only: %v", err)
	}

	// 1. session_list
	raw, err := svc.HandleSessionListMCP(context.Background(), rootSess.ID, json.RawMessage(`{"limit":10}`))
	if err != nil {
		t.Fatalf("session_list: %v", err)
	}
	var listRes struct {
		Sessions []sessionListEntry `json:"sessions"`
		Total    int                `json:"total"`
	}
	if err := json.Unmarshal(raw, &listRes); err != nil || listRes.Total < 2 {
		t.Fatalf("unexpected session_list result: %s (err=%v)", string(raw), err)
	}

	// 2. session_read summary with "self"
	raw, err = svc.HandleSessionReadMCP(context.Background(), rootSess.ID, json.RawMessage(`{"session_id":"self","view":"summary"}`))
	if err != nil {
		t.Fatalf("session_read summary: %v", err)
	}
	var sum map[string]any
	if err := json.Unmarshal(raw, &sum); err != nil || sum["session_id"] != rootSess.ID || sum["model"] != "gpt-5.3-codex" {
		t.Fatalf("unexpected session_read summary: %s", string(raw))
	}

	// 3. session_search matches title
	raw, err = svc.HandleSessionSearchMCP(context.Background(), rootSess.ID, json.RawMessage(`{"query":"investigation"}`))
	if err != nil {
		t.Fatalf("session_search: %v", err)
	}
	var searchRes struct {
		Hits []sessionSearchHit `json:"hits"`
	}
	if err := json.Unmarshal(raw, &searchRes); err != nil || len(searchRes.Hits) != 1 || searchRes.Hits[0].SessionID != rootSess.ID {
		t.Fatalf("unexpected session_search result: %s", string(raw))
	}

	// 4. session_update patch semantics: updating title must NOT clear model or effort!
	raw, err = svc.HandleSessionUpdateMCP(context.Background(), rootSess.ID, json.RawMessage(`{"session_id":"self","title":"Alpha Renamed"}`))
	if err != nil {
		t.Fatalf("session_update title: %v", err)
	}
	updated, _, _ := svc.FindSession(rootSess.ID)
	if updated.Title != "Alpha Renamed" || updated.UserSelection.Model != "gpt-5.3-codex" || updated.UserSelection.Effort != "high" {
		t.Fatalf("patch semantics violated: title=%q model=%q effort=%q", updated.Title, updated.UserSelection.Model, updated.UserSelection.Effort)
	}

	// 5. read-only caller refused on session_start and session_update
	if _, err := svc.HandleSessionStartMCP(context.Background(), roSess.ID, json.RawMessage(`{"prompt":"hi"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied for read-only session_start, got %v", err)
	}
	if _, err := svc.HandleSessionUpdateMCP(context.Background(), roSess.ID, json.RawMessage(`{"title":"blocked"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied for read-only session_update, got %v", err)
	}
	// No privilege escalation in session_start
	if _, err := svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"prompt":"hi","runtime_mode":"full-access"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied for privilege escalation in session_start, got %v", err)
	}

	// 6. Proposal flow: create -> dismiss & create -> start
	raw, err = svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"proposal":true,"title":"Fix flaky test","tldr":"Noticed a race in unit tests; start a focused session to fix it.","prompt":"Fix the flaky test"}`))
	if err != nil {
		t.Fatalf("session_start proposal: %v", err)
	}
	var propRes struct {
		ProposalID string `json:"proposal_id"`
		Status     string `json:"status"`
	}
	if err := json.Unmarshal(raw, &propRes); err != nil || propRes.ProposalID == "" || propRes.Status != agentproto.SessionProposalPending {
		t.Fatalf("unexpected proposal result: %s", string(raw))
	}
	dismissed, err := svc.DismissSessionProposal(propRes.ProposalID)
	if err != nil || dismissed.Status != agentproto.SessionProposalDismissed {
		t.Fatalf("DismissSessionProposal failed: %+v, %v", dismissed, err)
	}

	raw, err = svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"proposal":true,"title":"Run audit","tldr":"Audit dead symbols.","prompt":"Run archlint audit"}`))
	if err != nil {
		t.Fatalf("session_start proposal 2: %v", err)
	}
	if err := json.Unmarshal(raw, &propRes); err != nil || propRes.ProposalID == "" {
		t.Fatalf("unexpected proposal 2 result: %s", string(raw))
	}
	startedMeta, createdSess, err := svc.StartSessionProposal(context.Background(), propRes.ProposalID)
	if err != nil || startedMeta.Status != agentproto.SessionProposalStarted || createdSess.ID == "" || startedMeta.CreatedSessionID != createdSess.ID {
		t.Fatalf("StartSessionProposal failed: meta=%+v sess=%+v err=%v", startedMeta, createdSess, err)
	}

	// 7. session_delete requires PendingRequest confirmation for MCP callers:
	// First test decline -> refused and session still exists.
	doneCh := make(chan error, 1)
	go func() {
		_, delErr := svc.HandleSessionDeleteMCP(context.Background(), rootSess.ID, json.RawMessage(`{"session_ids":["`+createdSess.ID+`"],"reason":"cleanup"}`))
		doneCh <- delErr
	}()
	deadline := time.Now().Add(2 * time.Second)
	var reqID string
	for time.Now().Before(deadline) {
		if reqs := svc.PendingRequests(rootSess.ID); len(reqs) > 0 {
			reqID = reqs[0].ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("expected PendingRequest for session_delete confirmation")
	}
	if err := svc.RespondRequest(context.Background(), rootSess.ID, reqID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatalf("RespondRequest decline: %v", err)
	}
	if delErr := <-doneCh; !errors.Is(delErr, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied on declined session_delete, got %v", delErr)
	}
	if _, _, stillExists := svc.FindSession(createdSess.ID); !stillExists {
		t.Fatal("declined session_delete must not delete target session")
	}

	// Now approve -> deletes cleanly!
	go func() {
		_, delErr := svc.HandleSessionDeleteMCP(context.Background(), rootSess.ID, json.RawMessage(`{"session_ids":["`+createdSess.ID+`"],"reason":"confirmed cleanup"}`))
		doneCh <- delErr
	}()
	reqID = ""
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if reqs := svc.PendingRequests(rootSess.ID); len(reqs) > 0 {
			reqID = reqs[0].ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("expected second PendingRequest for session_delete")
	}
	if err := svc.RespondRequest(context.Background(), rootSess.ID, reqID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatalf("RespondRequest accept: %v", err)
	}
	if delErr := <-doneCh; delErr != nil {
		t.Fatalf("approved session_delete failed: %v", delErr)
	}
	if _, _, stillExists := svc.FindSession(createdSess.ID); stillExists {
		t.Fatal("approved session_delete should have removed target session")
	}
}

func TestSessionCapabilitiesAlignedFeatures(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("AlignedDemo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	rootSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Root Session",
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.4",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	// 1. Token usage in session_read(view="summary")
	svc.SeedTokenUsageIfAbsent(rootSess.ID, &agentproto.TokenUsageSnapshot{
		TotalTokens:  1234,
		InputTokens:  800,
		OutputTokens: 434,
	})
	raw, err := svc.HandleSessionReadMCP(context.Background(), rootSess.ID, json.RawMessage(`{"view":"summary"}`))
	if err != nil {
		t.Fatalf("session_read summary: %v", err)
	}
	var sum struct {
		TokenUsage *agentproto.TokenUsageSnapshot `json:"token_usage"`
	}
	if err := json.Unmarshal(raw, &sum); err != nil || sum.TokenUsage == nil || sum.TokenUsage.TotalTokens != 1234 {
		t.Fatalf("expected token_usage=1234 in summary, got %s", string(raw))
	}

	// 2. session_read(view="export") in markdown and json
	raw, err = svc.HandleSessionReadMCP(context.Background(), rootSess.ID, json.RawMessage(`{"view":"export","format":"markdown"}`))
	if err != nil {
		t.Fatalf("session_read export markdown: %v", err)
	}
	var expMD struct {
		Format     string `json:"format"`
		Transcript string `json:"transcript"`
	}
	if err := json.Unmarshal(raw, &expMD); err != nil || expMD.Format != "markdown" || !strings.Contains(expMD.Transcript, "# Root Session") {
		t.Fatalf("unexpected markdown export: %s", string(raw))
	}
	raw, err = svc.HandleSessionReadMCP(context.Background(), rootSess.ID, json.RawMessage(`{"view":"export","format":"json"}`))
	if err != nil {
		t.Fatalf("session_read export json: %v", err)
	}
	if !strings.Contains(string(raw), `"format":"json"`) || !strings.Contains(string(raw), `"totalTokens":1234`) {
		t.Fatalf("unexpected json export: %s", string(raw))
	}

	// 3. Two-step offer flow + agent-side dismiss_proposal
	raw, err = svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"offer":true,"title":"Investigate memory spike","tldr":"Open a fresh session to profile RSS?"}`))
	if err != nil {
		t.Fatalf("session_start offer: %v", err)
	}
	var offerRes struct {
		ProposalID string `json:"proposal_id"`
		Offer      bool   `json:"offer"`
		Status     string `json:"status"`
	}
	if err := json.Unmarshal(raw, &offerRes); err != nil || !offerRes.Offer || offerRes.ProposalID == "" {
		t.Fatalf("unexpected offer result: %s", string(raw))
	}
	// Agent dismisses offer with reason
	raw, err = svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"proposal_id":"`+offerRes.ProposalID+`","dismiss":true,"dismiss_reason":"No longer needed"}`))
	if err != nil {
		t.Fatalf("session_start dismiss: %v", err)
	}
	if !strings.Contains(string(raw), `"dismissed"`) || !strings.Contains(string(raw), `"No longer needed"`) {
		t.Fatalf("unexpected dismiss result: %s", string(raw))
	}

	// Second offer started via proposal_id + supplied prompt
	raw, err = svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"offer":true,"title":"Profile GC pauses"}`))
	if err != nil {
		t.Fatalf("session_start offer 2: %v", err)
	}
	if err := json.Unmarshal(raw, &offerRes); err != nil || offerRes.ProposalID == "" {
		t.Fatalf("unexpected offer 2 result: %s", string(raw))
	}
	raw, err = svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"proposal_id":"`+offerRes.ProposalID+`","prompt":"Capture pprof heap profile"}`))
	if err != nil {
		t.Fatalf("session_start accept offer: %v", err)
	}
	var accepted struct {
		SessionID string `json:"session_id"`
		Status    string `json:"status"`
	}
	if err := json.Unmarshal(raw, &accepted); err != nil || accepted.SessionID == "" || accepted.Status != agentproto.SessionProposalStarted {
		t.Fatalf("unexpected accepted offer result: %s", string(raw))
	}

	// 4. session_start with device_requirements routes via selectTaskDevice
	var pickedReqs kongproto.DeviceRequirements
	svc.selectTaskDevice = func(_ context.Context, reqs kongproto.DeviceRequirements, _ string) (string, error) {
		pickedReqs = reqs
		return "peer-gpu-1", nil
	}
	raw, err = svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"title":"GPU Eval","prompt":"Run eval","device_requirements":{"labels":["gpu"]},"wake_when_done":true}`))
	if err != nil {
		t.Fatalf("session_start device_requirements: %v", err)
	}
	var gpuStarted struct {
		SessionID    string `json:"session_id"`
		ServerID     string `json:"server_id"`
		WakeWhenDone bool   `json:"wake_when_done"`
	}
	if err := json.Unmarshal(raw, &gpuStarted); err != nil || gpuStarted.ServerID != "peer-gpu-1" || !gpuStarted.WakeWhenDone {
		t.Fatalf("unexpected device_requirements start result: %s", string(raw))
	}
	if len(pickedReqs.Labels) != 1 || pickedReqs.Labels[0] != "gpu" {
		t.Fatalf("expected device_requirements labels=[gpu], got %+v", pickedReqs)
	}

	// 5. wake_when_done triggers one-shot parent wakeup when child settles
	svc.triggerSessionWakeOnDone(gpuStarted.SessionID, "completed", "GPU eval finished with 99.2% accuracy.")
	// Wait briefly for async goroutine to enqueue/start wakeup on rootSess (or fail gracefully with no live driver)
	ps := svc.proposalStore()
	ps.mu.RLock()
	_, stillWatched := ps.wakeByChild[gpuStarted.SessionID]
	ps.mu.RUnlock()
	if stillWatched {
		t.Fatal("expected one-shot wake_when_done watcher to be consumed after trigger")
	}

	// 6. session_list(linked_to=...) filters to connected lineage/fork family
	forked, _, err := svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{
		SessionID: rootSess.ID,
		Title:     "Forked Branch",
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	raw, err = svc.HandleSessionListMCP(context.Background(), rootSess.ID, json.RawMessage(`{"linked_to":"self"}`))
	if err != nil {
		t.Fatalf("session_list linked_to: %v", err)
	}
	if !strings.Contains(string(raw), rootSess.ID) || !strings.Contains(string(raw), forked.ID) || strings.Contains(string(raw), gpuStarted.SessionID) {
		t.Fatalf("linked_to should include root+fork and exclude unrelated session: %s", string(raw))
	}

	// 7. session_update(clear_context=true) resets active provider thread bindings while keeping session shell
	_, _, err = svc.store.UpdateSession(rootSess.ID, func(st *agentproto.Session) {
		st.ActiveThreadRef = "codex:thr-old"
		st.ProviderThreads = []agentproto.ProviderThreadBinding{{Ref: "codex:thr-old", Driver: agentproto.EngineCodex, NativeThreadID: "thr-old"}}
	})
	if err != nil {
		t.Fatalf("seed ProviderThreads: %v", err)
	}
	raw, err = svc.HandleSessionUpdateMCP(context.Background(), rootSess.ID, json.RawMessage(`{"clear_context":true}`))
	if err != nil {
		t.Fatalf("session_update clear_context: %v", err)
	}
	if !strings.Contains(string(raw), `"context_cleared":true`) {
		t.Fatalf("expected context_cleared=true, got %s", string(raw))
	}
	reloaded, _, ok := svc.FindSession(rootSess.ID)
	if !ok || reloaded.ActiveThreadRef != "" || len(reloaded.ProviderThreads) != 0 {
		t.Fatalf("expected cleared provider thread bindings, got %+v", reloaded)
	}
}
