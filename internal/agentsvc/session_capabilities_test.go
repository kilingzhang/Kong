//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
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
