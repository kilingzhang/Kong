//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"sync"
	"testing"
	"time"
)

func TestApprovalRulesPersistAutoApproveAndSafetyGuard(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, err := New(Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("RulesProj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Title:     "Rules Session",
	})
	if err != nil {
		t.Fatal(err)
	}

	resolveEcho := func(dec agentproto.RequestDecision) (any, string, error) {
		return dec, dec.Action, nil
	}

	// 1. User accepts a low-risk `go test` request with RememberForProject=true.
	req1 := agentproto.PendingRequest{
		ID:        "req-go-1",
		Kind:      agentproto.PendingRequestCommandExecution,
		SessionID: sess.ID,
		ItemID:    "item-go-1",
		Command:   "go test ./internal/agentproto",
	}
	respCh := make(chan any, 1)
	go func() {
		r, _ := svc.WaitPendingRequest(ctx, req1, nil, resolveEcho)
		respCh <- r
	}()

	waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.PendingCount == 1 && s.TopPending != nil && s.TopPending.RulePattern == "cmd:go test"
	})

	if err := svc.RespondRequest(ctx, sess.ID, req1.ID, agentproto.RequestDecision{
		Action:             "accept",
		RememberForProject: true,
		RulePattern:        "cmd:go test",
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatalf("RespondRequest req1: %v", err)
	}
	<-respCh

	gotProj, ok := svc.store.FindProject(proj.ID)
	if !ok || len(gotProj.ApprovalRules) != 1 || gotProj.ApprovalRules[0].Pattern != "cmd:go test" {
		t.Fatalf("expected remembered project rule, got %+v", gotProj.ApprovalRules)
	}

	// 2. Subsequent matching `go test` request is auto-approved without blocking!
	req2 := agentproto.PendingRequest{
		ID:        "req-go-2",
		Kind:      agentproto.PendingRequestCommandExecution,
		SessionID: sess.ID,
		ItemID:    "item-go-2",
		Command:   "go test ./internal/agentsvc",
	}
	raw2, err := svc.WaitPendingRequest(ctx, req2, nil, resolveEcho)
	if err != nil {
		t.Fatalf("WaitPendingRequest req2: %v", err)
	}
	dec2, ok := raw2.(agentproto.RequestDecision)
	if !ok || dec2.Action != "accept" || dec2.HandlerAttribution != "rule" {
		t.Fatalf("expected auto-approve decision with rule attribution, got %+v", raw2)
	}

	mu.Lock()
	sawAutoResolved := false
	for _, ev := range events {
		if ev.Type == "request_resolved" && ev.RequestID == "req-go-2" && ev.Outcome == "accepted_by_rule" && ev.HandlerAttribution == "rule" {
			sawAutoResolved = true
			break
		}
	}
	mu.Unlock()
	if !sawAutoResolved {
		t.Fatal("expected request_resolved audit event with outcome=accepted_by_rule")
	}

	// 3. High-risk command is NEVER remembered even if client passes RememberForProject=true.
	reqHigh := agentproto.PendingRequest{
		ID:        "req-high",
		Kind:      agentproto.PendingRequestCommandExecution,
		SessionID: sess.ID,
		Command:   "rm -rf /tmp/something",
	}
	highCh := make(chan any, 1)
	go func() {
		r, _ := svc.WaitPendingRequest(ctx, reqHigh, nil, resolveEcho)
		highCh <- r
	}()
	waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.PendingCount == 1 && s.TopPending != nil && s.TopPending.RiskLevel == agentproto.ApprovalRiskHigh && !s.TopPending.CanRememberRule
	})
	if err := svc.RespondRequest(ctx, sess.ID, reqHigh.ID, agentproto.RequestDecision{
		Action:             "accept",
		RememberForProject: true,
		RulePattern:        "cmd:rm",
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatalf("RespondRequest high: %v", err)
	}
	<-highCh

	gotProj, _ = svc.store.FindProject(proj.ID)
	if len(gotProj.ApprovalRules) != 1 {
		t.Fatalf("high-risk rule must not be persisted, got %+v", gotProj.ApprovalRules)
	}

	// 4. Removing the rule stops auto-approval.
	if _, _, err := svc.RemoveProjectApprovalRule(proj.ID, gotProj.ApprovalRules[0].ID); err != nil {
		t.Fatalf("RemoveProjectApprovalRule: %v", err)
	}
	gotProj, _ = svc.store.FindProject(proj.ID)
	if len(gotProj.ApprovalRules) != 0 {
		t.Fatalf("expected rules empty after revoke, got %+v", gotProj.ApprovalRules)
	}
}
