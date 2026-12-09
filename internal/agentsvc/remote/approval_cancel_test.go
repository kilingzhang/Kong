//go:build !ios && !android

package remote

import (
	"context"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestRemoteSessionCloseCancelsPendingApproval(t *testing.T) {
	fakeClient := newFakeControlClient()
	drv := NewDriver(Options{
		Dial: func(context.Context, string) (ControlClient, error) {
			return fakeClient, nil
		},
	})
	defer drv.Close()

	approvalStarted := make(chan struct{})
	approvalCanceled := make(chan struct{})
	var once sync.Once

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "local-sess-approval",
		ProviderInstanceID: "remote:host:test",
		ServerID:           "host:test",
		Cwd:                "/srv/repo",
		OnApproval: func(ctx context.Context, _ agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			once.Do(func() { close(approvalStarted) })
			<-ctx.Done()
			close(approvalCanceled)
			return agentproto.RequestDecision{Action: "deny"}, ctx.Err()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	fakeClient.emit("rsess-101", agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: "rsess-101",
		Request: &agentproto.PendingRequest{
			ID:       "req-pending-1",
			Kind:     agentproto.PendingRequestCommandExecution,
			ToolName: "exec_command",
		},
	})

	select {
	case <-approvalStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval forwarding to start")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- sess.Close() }()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Session.Close blocked on a pending approval")
	}

	select {
	case <-approvalCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("pending approval context was not canceled by Close")
	}
}
