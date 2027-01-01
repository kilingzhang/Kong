//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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
	startedMeta, createdSess, err := svc.StartSessionProposal(context.Background(), propRes.ProposalID, nil)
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

	// 4. session_start with device_requirements starts the session on the computer that fits
	var pickedReqs kongproto.DeviceRequirements
	picked := "peer-gpu-1"
	svc.elsewhere.selectTaskDevice = func(_ context.Context, reqs kongproto.DeviceRequirements, _ string) (string, error) {
		pickedReqs = reqs
		return picked, nil
	}
	var sent agentproto.SessionToolInput
	svc.SetSessionDirectory(SessionDirectory{
		Self: "here",
		Computers: func() []SessionComputer {
			return []SessionComputer{{HostID: "peer-gpu-1", Name: "GPU box", Online: true}}
		},
		Call: func(_ context.Context, _ string, in agentproto.SessionToolInput) (json.RawMessage, error) {
			sent = in
			return json.RawMessage(`{"session_id":"sess-gpu","title":"GPU Eval","status":"running"}`), nil
		},
	})
	var gpuStarted struct {
		SessionID    string `json:"session_id"`
		ServerID     string `json:"server_id"`
		WakeWhenDone bool   `json:"wake_when_done"`
	}
	startGPU := func() {
		t.Helper()
		raw, err = svc.HandleSessionStartMCP(context.Background(), rootSess.ID, json.RawMessage(`{"title":"GPU Eval","prompt":"Run eval","device_requirements":{"labels":["gpu"]},"wake_when_done":true}`))
		if err != nil {
			t.Fatalf("session_start device_requirements: %v", err)
		}
		gpuStarted.ServerID = ""
		if err := json.Unmarshal(raw, &gpuStarted); err != nil || !gpuStarted.WakeWhenDone {
			t.Fatalf("unexpected device_requirements start result: %s", string(raw))
		}
	}
	startGPU()
	if gpuStarted.SessionID != "sess-gpu" || gpuStarted.ServerID != "peer-gpu-1" {
		t.Fatalf("unexpected device_requirements start result: %s", string(raw))
	}
	if len(pickedReqs.Labels) != 1 || pickedReqs.Labels[0] != "gpu" {
		t.Fatalf("expected device_requirements labels=[gpu], got %+v", pickedReqs)
	}
	if sent.Tool != agentproto.CtrlMCPToolSessionStart || !strings.Contains(string(sent.Args), `"project_host":"here"`) || sent.Caller.Session.ID != rootSess.ID || sent.Caller.Ask == nil {
		t.Fatalf("the other computer was asked %s %s for %+v, want a chat in this computer's project with the ask", sent.Tool, sent.Args, sent.Caller)
	}
	svc.withdrawAsks(rootSess.ID, "sess-gpu")
	svc.SetSessionDirectory(SessionDirectory{})
	picked = "local"
	startGPU()

	// 5. session_list(linked_to=...) filters to connected lineage/fork/spawned family
	forked, _, err := svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{
		SessionID: rootSess.ID,
		Title:     "Forked Branch",
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	unrelated, _, err := svc.CreateSession(proj.ID, "Unrelated Standalone", "", "")
	if err != nil {
		t.Fatalf("CreateSession unrelated: %v", err)
	}
	raw, err = svc.HandleSessionListMCP(context.Background(), rootSess.ID, json.RawMessage(`{"linked_to":"self"}`))
	if err != nil {
		t.Fatalf("session_list linked_to: %v", err)
	}
	if !strings.Contains(string(raw), rootSess.ID) || !strings.Contains(string(raw), forked.ID) || !strings.Contains(string(raw), gpuStarted.SessionID) || strings.Contains(string(raw), unrelated.ID) {
		t.Fatalf("linked_to should include root+fork+spawned and exclude unrelated session: %s", string(raw))
	}

	// The chat that works for this one is an agent's, and the fork the user's.
	list := func(args string) map[string]sessionListEntry {
		t.Helper()
		raw, err := svc.HandleSessionListMCP(context.Background(), rootSess.ID, json.RawMessage(args))
		if err != nil {
			t.Fatalf("session_list %s: %v", args, err)
		}
		var out struct {
			Sessions []sessionListEntry `json:"sessions"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("session_list %s: %v", args, err)
		}
		byID := make(map[string]sessionListEntry, len(out.Sessions))
		for _, entry := range out.Sessions {
			byID[entry.SessionID] = entry
		}
		return byID
	}
	has := func(got map[string]sessionListEntry, want ...string) bool {
		return !slices.ContainsFunc(want, func(id string) bool { return got[id].SessionID == "" })
	}
	mine := list(`{"opened_by":"user","limit":50}`)
	if !has(mine, rootSess.ID, forked.ID, unrelated.ID) || has(mine, gpuStarted.SessionID) || mine[forked.ID].ForkedFromID != rootSess.ID || mine[forked.ID].Owner != nil || !mine[forked.ID].InUserList {
		t.Fatalf("the user's own chats: %+v", mine)
	}
	for _, args := range []string{`{"opened_by":"agents","limit":50}`, `{"owner":"self","limit":50}`} {
		theirs := list(args)
		if gpu := theirs[gpuStarted.SessionID]; len(theirs) != 1 || gpu.Owner == nil || *gpu.Owner != (sessionOwnerEntry{Kind: agentproto.OwnerSession, ID: rootSess.ID}) || gpu.InUserList {
			t.Fatalf("session_list %s: %+v", args, theirs)
		}
	}
	// An agent can give it a row of its own, and take it back.
	for _, show := range []bool{true, false} {
		raw, err := svc.HandleSessionUpdateMCP(context.Background(), rootSess.ID, json.RawMessage(fmt.Sprintf(`{"session_id":%q,"in_user_list":%t}`, gpuStarted.SessionID, show)))
		if err != nil || !strings.Contains(string(raw), fmt.Sprintf(`"in_user_list":%t`, show)) {
			t.Fatalf("session_update in_user_list=%t: %s, %v", show, raw, err)
		}
		if got := list(`{"opened_by":"user","limit":50}`)[gpuStarted.SessionID]; (got.SessionID != "") != show || show && got.Owner == nil {
			t.Fatalf("after in_user_list=%t: %+v", show, got)
		}
	}
	if _, err := svc.HandleSessionUpdateMCP(context.Background(), rootSess.ID, json.RawMessage(fmt.Sprintf(`{"session_id":%q,"in_user_list":false}`, unrelated.ID))); err == nil {
		t.Fatal("a chat of the user's own was taken out of their list")
	}

	// 6. session_update(clear_context=true) resets active provider thread bindings while keeping session shell
	_, _, err = svc.store.UpdateSession(rootSess.ID, func(st *agentproto.Session) {
		st.ActiveThreadRef = "codex:thr-old"
		st.ProviderThreads = []agentproto.ProviderThreadBinding{{Ref: "codex:thr-old", Driver: agentproto.EngineCodex, NativeThreadID: "thr-old"}}
	})
	if err != nil {
		t.Fatalf("seed ProviderThreads: %v", err)
	}
	// The answer of a child from above may just be waking the root.
	botWait(t, "the context to be cleared", func() bool {
		raw, err = svc.HandleSessionUpdateMCP(context.Background(), rootSess.ID, json.RawMessage(`{"clear_context":true}`))
		return err == nil
	})
	if !strings.Contains(string(raw), `"context_cleared":true`) {
		t.Fatalf("expected context_cleared=true, got %s", string(raw))
	}
	reloaded, _, ok := svc.FindSession(rootSess.ID)
	if !ok || reloaded.ActiveThreadRef != "" || len(reloaded.ProviderThreads) != 0 {
		t.Fatalf("expected cleared provider thread bindings, got %+v", reloaded)
	}

	// 7. wake_when_done asks: an ask whose message cannot go out still ends
	// with one wake that says why.
	wakeDrv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
	svc.RegisterDriver(wakeDrv)
	waitUntilWake(t, 2*time.Second, func() bool {
		wakeDrv.mu.Lock()
		defer wakeDrv.mu.Unlock()
		return len(wakeDrv.startedPrompts) == 1 && askFor(svc, gpuStarted.SessionID) == nil
	}, "expected one wake for the GPU ask")
	wakeDrv.mu.Lock()
	wakePrompts := slices.Clone(wakeDrv.startedPrompts)
	wakeDrv.mu.Unlock()
	if !strings.Contains(wakePrompts[0], "status: failed") || !strings.Contains(wakePrompts[0], "GPU Eval did not answer: its first message did not go out") {
		t.Fatalf("expected a failed answer from GPU Eval, got %v", wakePrompts)
	}
	if childNow, _, ok := svc.FindSession(gpuStarted.SessionID); !ok || childNow.Lineage.WakeParentSessionID != "" || childNow.Lineage.SpawnedBySessionID != rootSess.ID {
		t.Fatalf("expected an ask, not a wake watcher, got %+v", childNow.Lineage)
	}
}

func TestSessionCapabilitiesForkWorktreeAndForcedDelete(t *testing.T) {
	root, linked := checkoutTestRepo(t)
	service := newCheckoutTestService(t)
	src, proj := checkoutTestSession(t, service, root)
	manager := &checkoutTestManager{leases: map[string]WorktreeLease{
		"lease": {ID: "lease", ProjectID: proj.ID, Path: linked, Branch: "feat/handoff-wt"},
	}}
	service.SetWorktrees(manager)

	raw, err := service.HandleSessionHandoffMCP(context.Background(), src.ID, json.RawMessage(`{"title":"Handoff WT","remaining_plan":"Fix parser","use_worktree":true}`))
	if err != nil {
		t.Fatalf("session_handoff(use_worktree=true): %v", err)
	}
	var handed struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &handed); err != nil || handed.SessionID == "" {
		t.Fatalf("unexpected handoff result: %s (%v)", string(raw), err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var wtPath string
	for time.Now().Before(deadline) {
		if s, _, ok := service.FindSession(handed.SessionID); ok && s.WorktreePath == linked {
			wtPath = s.WorktreePath
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if wtPath != linked {
		t.Fatalf("expected forked handoff session attached to worktree %q, got %q", linked, wtPath)
	}

	// Dirty worktree is still forcibly removed when force_worktree_cleanup=true.
	if err := os.WriteFile(linked+"/dirty.txt", []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	delCtx := WithPreconfirmedCapability(context.Background())
	raw, err = service.HandleSessionDeleteMCP(delCtx, src.ID, json.RawMessage(`{"session_ids":["`+handed.SessionID+`"],"force_worktree_cleanup":true,"reason":"cleanup"}`))
	if err != nil || !strings.Contains(string(raw), `"count":1`) {
		t.Fatalf("forced session_delete failed: raw=%s err=%v", string(raw), err)
	}
	if !slices.Contains(manager.releases, "lease") {
		t.Fatalf("expected forced worktree lease release, got releases=%v", manager.releases)
	}
}

func TestSessionCapabilitiesSystemEventsAndSearchUTF8(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	handoffPrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:            agentproto.TurnItemSourceSessionHandoff,
		Status:          "completed",
		Title:           "中文工作树任务",
		SourceSessionID: "sess-parent",
		Detail:          "父会话",
		Body:            strings.Repeat("排查中文编码边界和任务上下文摘要。", 12),
	})
	relayPrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:  agentproto.TurnItemSourceSchedulerRelay,
		Title: "Goal continuation",
		Body:  "Internal relay step",
	})

	turns := []agentproto.HydrateTurn{
		{
			TurnID: "turn-1",
			Status: "completed",
			Items: []agentproto.TurnItem{
				{
					ID: "n-handoff", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceSessionHandoff,
					Text: "中文工作树任务", Output: strings.Repeat("详细中文通知内容用于历史回放与展开详情验证。", 20),
				},
				{
					ID: "n-relay", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceSchedulerRelay,
					Text: "Goal continuation", Output: "Internal relay",
				},
				{ID: "u-raw-handoff", Kind: "user", Text: handoffPrompt},
				{ID: "u-raw-relay", Kind: "user", Text: relayPrompt},
			},
		},
	}

	msgs := HistoricalMessagesFromTurns("sess-1", turns)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 non-relay historical messages, got %d: %+v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0].Text, "详细中文通知内容") || !strings.Contains(msgs[1].Text, "排查中文编码边界") {
		t.Fatalf("unexpected historical texts: %+v", msgs)
	}

	if FoldTurns(turns)[0].Items[0].Output != turns[0].Items[0].Output {
		t.Fatal("a notice lost its body on a page")
	}

	snip := extractSearchSnippet(strings.Repeat("中文检索测试片段", 20), 65, 6)
	if !utf8.ValidString(snip) {
		t.Fatalf("extractSearchSnippet split multi-byte UTF-8 rune: %q", snip)
	}
}

func TestSessionCapabilitiesReadOnlyAndPersistence(t *testing.T) {
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	proj, _, err := svc.AddProject("PersistProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	roSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "RO Caller",
		RuntimeMode: agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Read-only session can propose an offer card (defaults runtime_mode to workspace-write),
	// cannot self-accept it via proposal_id, and can request workspace-write elevation with confirmation.
	raw, err := svc.HandleSessionStartMCP(context.Background(), roSess.ID, json.RawMessage(`{"offer":true,"title":"Split benchmark","tldr":"Run benchmark on isolated branch?"}`))
	if err != nil {
		t.Fatalf("read-only offer failed: %v", err)
	}
	var offerRes struct {
		ProposalID string `json:"proposal_id"`
	}
	_ = json.Unmarshal(raw, &offerRes)
	if _, err := svc.HandleSessionStartMCP(context.Background(), roSess.ID, json.RawMessage(`{"proposal_id":"`+offerRes.ProposalID+`"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied when read-only caller starts own proposal, got %v", err)
	}

	// Approve read-only -> workspace-write elevation via PendingRequestPermissions card.
	doneCh := make(chan error, 1)
	go func() {
		_, upErr := svc.HandleSessionUpdateMCP(context.Background(), roSess.ID, json.RawMessage(`{"runtime_mode":"workspace-write"}`))
		doneCh <- upErr
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if reqs := svc.PendingRequests(roSess.ID); len(reqs) == 1 {
			if err := svc.RespondRequest(context.Background(), roSess.ID, reqs[0].ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
				t.Fatalf("RespondRequest: %v", err)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := <-doneCh; err != nil {
		t.Fatalf("read-only elevation failed: %v", err)
	}

	// An ask still open when Kong stops is still open after it starts again.
	childDrv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
	svc.RegisterDriver(childDrv)
	childRes, err := svc.HandleSessionStartMCP(context.Background(), roSess.ID, json.RawMessage(`{"title":"Persisted Child","prompt":"Do work","wake_when_done":true}`))
	if err != nil {
		t.Fatalf("start child: %v", err)
	}
	var startedChild struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(childRes, &startedChild)
	waitUntilWake(t, 2*time.Second, func() bool {
		a := askFor(svc, startedChild.SessionID)
		return a != nil && a.Started
	}, "the child never read its ask")
	_ = svc.Close()

	svc2, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("reopen agentsvc: %v", err)
	}
	defer func() { _ = svc2.Close() }()

	// Proposal rehydrates across restart and offer uses Title + TLDR fallback prompt.
	meta, created, err := svc2.StartSessionProposal(context.Background(), offerRes.ProposalID, nil)
	if err != nil || meta.Status != agentproto.SessionProposalStarted || created.ID == "" {
		t.Fatalf("StartSessionProposal after restart failed: meta=%+v err=%v", meta, err)
	}
	if !strings.Contains(meta.Prompt, "Run benchmark on isolated branch?") {
		t.Fatalf("expected TLDR fallback prompt preserved on offer launch, got %q", meta.Prompt)
	}

	// The ask outlives the restart: the answer the child gives afterwards
	// wakes the asker once, and the child keeps its root lineage.
	wakeDrv2 := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
	svc2.RegisterDriver(wakeDrv2)
	childAsk := askFor(svc2, startedChild.SessionID)
	if childAsk == nil || childAsk.Asker != roSess.ID {
		t.Fatalf("expected the ask to %q to survive the restart, got %+v", startedChild.SessionID, childAsk)
	}
	svc2.noteAskTurnStarted(startedChild.SessionID, TurnOriginSystem, []string{childAsk.ID})
	svc2.triggerSessionWakeOnDone(startedChild.SessionID, "completed", "Done after restart")
	waitUntilWake(t, 2*time.Second, func() bool {
		wakeDrv2.mu.Lock()
		defer wakeDrv2.mu.Unlock()
		return len(wakeDrv2.startedPrompts) > 0 && askFor(svc2, startedChild.SessionID) == nil
	}, "expected the asker to be woken with the answer")
	wakeDrv2.mu.Lock()
	wakePrompts2 := slices.Clone(wakeDrv2.startedPrompts)
	wakeDrv2.mu.Unlock()
	if len(wakePrompts2) != 1 || !strings.Contains(wakePrompts2[0], "Persisted Child answered:\nDone after restart") {
		t.Fatalf("expected one wake with the answer, got %v", wakePrompts2)
	}
	childAfter, _, ok := svc2.FindSession(startedChild.SessionID)
	if !ok || childAfter.Lineage.WakeParentSessionID != "" || childAfter.Lineage.SpawnedBySessionID != roSess.ID || childAfter.Lineage.ParentSessionID != "" || childAfter.Lineage.Kind != agentproto.LineageKindRoot {
		t.Fatalf("expected SpawnedBySessionID=%q and root lineage, got %+v", roSess.ID, childAfter.Lineage)
	}

	// session_read summary reports spawned_by_session_id and session_list(linked_to="self") includes fresh-spawned children.
	rawRead, err := svc2.HandleSessionReadMCP(context.Background(), startedChild.SessionID, json.RawMessage(`{"view":"summary"}`))
	if err != nil || !strings.Contains(string(rawRead), `"spawned_by_session_id":"`+roSess.ID+`"`) {
		t.Fatalf("expected spawned_by_session_id in summary read: err=%v raw=%s", err, string(rawRead))
	}
	rawLinked, err := svc2.HandleSessionListMCP(context.Background(), roSess.ID, json.RawMessage(`{"linked_to":"self","limit":20}`))
	if err != nil || !strings.Contains(string(rawLinked), startedChild.SessionID) {
		t.Fatalf("expected linked_to=self to include fresh-spawned child %q: err=%v raw=%s", startedChild.SessionID, err, string(rawLinked))
	}
}

func TestSessionCapabilitiesRelaxedAccess(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	repoRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(repoRoot, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	proj, _, err := svc.AddProject("RelaxedProj", repoRoot)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	unrelatedRoot, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Unrelated Audit Thread",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession unrelated: %v", err)
	}
	sidechat, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Quick Sidechat",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		Lineage: &agentproto.SessionLineage{
			ParentSessionID: "different-parent",
			Kind:            agentproto.LineageKindSideChatFleeting,
		},
	})
	if err != nil {
		t.Fatalf("CreateSession sidechat: %v", err)
	}
	roOther, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "ReadOnly Peer",
		RuntimeMode: agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatalf("CreateSession roOther: %v", err)
	}
	inWT, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:    proj.ID,
		Title:        "InWorktree",
		RuntimeMode:  agentproto.RuntimeModeWorkspaceWrite,
		WorktreePath: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("CreateSession inWT: %v", err)
	}

	ctx := context.Background()
	// 1. Sidechat can list, search, and read an unrelated session without lineage denial.
	if rawList, err := svc.HandleSessionListMCP(ctx, sidechat.ID, json.RawMessage(`{"limit":10}`)); err != nil || !strings.Contains(string(rawList), unrelatedRoot.ID) {
		t.Fatalf("sidechat session_list failed: err=%v raw=%s", err, string(rawList))
	}
	if rawSearch, err := svc.HandleSessionSearchMCP(ctx, sidechat.ID, json.RawMessage(`{"query":"Unrelated Audit"}`)); err != nil || !strings.Contains(string(rawSearch), unrelatedRoot.ID) {
		t.Fatalf("sidechat session_search failed: err=%v raw=%s", err, string(rawSearch))
	}
	if rawRead, err := svc.HandleSessionReadMCP(ctx, sidechat.ID, json.RawMessage(`{"session_id":"`+unrelatedRoot.ID+`","view":"messages"}`)); err != nil || !strings.Contains(string(rawRead), unrelatedRoot.ID) {
		t.Fatalf("sidechat cross-session session_read failed: err=%v raw=%s", err, string(rawRead))
	}

	// 2. Peer workspace-write session can accept another session's proposal_id,
	// while read-only peer still gets capability_denied on direct launch (but can dismiss).
	makeOffer := func(title string) string {
		raw, err := svc.HandleSessionStartMCP(ctx, inWT.ID, json.RawMessage(`{"offer":true,"title":"`+title+`"}`))
		if err != nil {
			t.Fatalf("makeOffer(%s): %v", title, err)
		}
		var res struct {
			ProposalID string `json:"proposal_id"`
		}
		_ = json.Unmarshal(raw, &res)
		return res.ProposalID
	}
	propA := makeOffer("Cross-session Accept")
	propB := makeOffer("Cross-session Dismiss")
	if _, err := svc.HandleSessionStartMCP(ctx, roOther.ID, json.RawMessage(`{"proposal_id":"`+propA+`"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied when read-only peer launches proposal, got %v", err)
	}
	if rawStarted, err := svc.HandleSessionStartMCP(ctx, unrelatedRoot.ID, json.RawMessage(`{"proposal_id":"`+propA+`","prompt":"Run from peer"}`)); err != nil || !strings.Contains(string(rawStarted), `"started"`) {
		t.Fatalf("expected peer root session to launch proposal_id: err=%v raw=%s", err, string(rawStarted))
	}
	if rawDismissed, err := svc.HandleSessionStartMCP(ctx, roOther.ID, json.RawMessage(`{"proposal_id":"`+propB+`","dismiss":true,"dismiss_reason":"done"}`)); err != nil || !strings.Contains(string(rawDismissed), `"dismissed"`) {
		t.Fatalf("expected peer session to dismiss proposal_id: err=%v raw=%s", err, string(rawDismissed))
	}

	// 3. In-worktree Git session stays eligible for worktree_status and supports target session_id.
	if !svc.IsSessionEligibleForWorktreeMCP(&inWT) {
		t.Fatal("expected IsSessionEligibleForWorktreeMCP=true for active local Git session in worktree")
	}
	rawWT, err := svc.HandleWorktreeStatusMCP(ctx, "", json.RawMessage(`{"session_id":"`+inWT.ID+`"}`))
	if err != nil {
		t.Fatalf("HandleWorktreeStatusMCP CLI mode failed: %v", err)
	}
	var wtRes WorktreeMCPStatusResult
	if err := json.Unmarshal(rawWT, &wtRes); err != nil || !wtRes.InWorktree || !wtRes.IsGitRepo || wtRes.CanHandoff || wtRes.Reason != "already_in_worktree" {
		t.Fatalf("unexpected worktree_status result for inWT: %+v (err=%v)", wtRes, err)
	}
}
