//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func TestScheduledTaskRPCAndWebhookHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	repoDir := t.TempDir()
	cfg := daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     filepath.Join(stateDir, "kong.sock"),
		DisableMCPHTTP: true,
	}
	resolved, err := daemonctl.ResolveConfig(cfg)
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runErr := make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()
	defer func() {
		srv.Shutdown()
		<-runErr
	}()

	for i := 0; i < 80; i++ {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		evMu   sync.Mutex
		events []agentproto.ScheduledTaskListResult
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "sched-test-client",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "agent_scheduled_tasks_changed" {
				var res agentproto.ScheduledTaskListResult
				if json.Unmarshal(ev.Data, &res) == nil {
					evMu.Lock()
					events = append(events, res)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	// 1. List initially empty.
	var initial agentproto.ScheduledTaskListResult
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.list", nil, &initial); err != nil {
		t.Fatalf("agent.scheduled_tasks.list: %v", err)
	}
	if len(initial.Tasks) != 0 || initial.TimeZone == "" {
		t.Fatalf("unexpected initial list: %+v", initial)
	}

	// 2. Upsert a webhook task via RPC.
	var upsertOut struct {
		Task agentproto.ScheduledTask `json:"task"`
	}
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.upsert", agentproto.ScheduledTaskUpsertInput{
		Title:      "Deploy Hook",
		Prompt:     "Inspect {{body.ref}}",
		Enabled:    true,
		ProjectID:  projOut.Project.ID,
		ThreadMode: agentproto.ScheduledThreadModeNewThread,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{
			Type: agentproto.ScheduleTypeWebhook,
		},
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot},
	}, &upsertOut); err != nil {
		t.Fatalf("agent.scheduled_tasks.upsert: %v", err)
	}
	task := upsertOut.Task
	if task.ID == "" || task.Webhook == nil || !strings.HasPrefix(task.Webhook.Path, "/api/hooks/") {
		t.Fatalf("unexpected upserted webhook task: %+v", task)
	}

	// 3. Verify WS broadcast event received.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		evMu.Lock()
		n := len(events)
		evMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	evMu.Lock()
	if len(events) == 0 || len(events[len(events)-1].Tasks) != 1 {
		evMu.Unlock()
		t.Fatalf("expected agent_scheduled_tasks_changed broadcast, got %d events", len(events))
	}
	evMu.Unlock()

	// 4. Test HTTP webhook endpoint directly (HEAD -> 405, wrong token -> 404, valid POST -> 202).
	recHead := httptest.NewRecorder()
	srv.handleScheduledTaskWebhook(recHead, httptest.NewRequest(http.MethodHead, task.Webhook.Path, nil))
	if recHead.Code != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD expected 405, got %d", recHead.Code)
	}

	rec404 := httptest.NewRecorder()
	srv.handleScheduledTaskWebhook(rec404, httptest.NewRequest(http.MethodPost, "/api/hooks/"+task.ID+"/bad-token", bytes.NewBufferString(`{"ref":"main"}`)))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("wrong token expected 404, got %d", rec404.Code)
	}

	// Pause via RPC -> HTTP returns 409 disabled.
	var pauseOut struct {
		Task agentproto.ScheduledTask `json:"task"`
	}
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.set_enabled", agentproto.ScheduledTaskSetEnabledInput{
		ID:      task.ID,
		Enabled: false,
	}, &pauseOut); err != nil {
		t.Fatalf("set_enabled(false): %v", err)
	}
	rec409 := httptest.NewRecorder()
	srv.handleScheduledTaskWebhook(rec409, httptest.NewRequest(http.MethodPost, task.Webhook.Path, bytes.NewBufferString(`{"ref":"main"}`)))
	if rec409.Code != http.StatusConflict {
		t.Fatalf("disabled webhook expected 409, got %d", rec409.Code)
	}

	// List deliveries via RPC should include the disabled attempt.
	var delivs agentproto.ScheduledTaskListWebhookDeliveriesResult
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.webhook_deliveries.list", agentproto.ScheduledTaskListWebhookDeliveriesInput{
		ID: task.ID,
	}, &delivs); err != nil {
		t.Fatalf("webhook_deliveries.list: %v", err)
	}
	if len(delivs.Deliveries) != 1 || delivs.Deliveries[0].Outcome != agentproto.WebhookOutcomeDisabled {
		t.Fatalf("unexpected deliveries: %+v", delivs.Deliveries)
	}

	var detail agentproto.ScheduledTaskGetWebhookDeliveryResult
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.webhook_deliveries.get", agentproto.ScheduledTaskGetWebhookDeliveryInput{
		ID:         task.ID,
		DeliveryID: delivs.Deliveries[0].ID,
	}, &detail); err != nil {
		t.Fatalf("webhook_deliveries.get: %v", err)
	}
	if detail.Delivery.Body != `{"ref":"main"}` {
		t.Fatalf("unexpected delivery body: %q", detail.Delivery.Body)
	}

	// Delete delivery via RPC (single and all).
	var delDelivOut agentproto.ScheduledTaskDeleteWebhookDeliveriesResult
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.webhook_deliveries.delete", agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
		ID:         task.ID,
		DeliveryID: delivs.Deliveries[0].ID,
	}, &delDelivOut); err != nil {
		t.Fatalf("webhook_deliveries.delete: %v", err)
	}
	if delDelivOut.DeletedCount != 1 || delDelivOut.Remaining != 0 {
		t.Fatalf("unexpected webhook_deliveries.delete result: %+v", delDelivOut)
	}
	var afterDelDelivs agentproto.ScheduledTaskListWebhookDeliveriesResult
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.webhook_deliveries.list", agentproto.ScheduledTaskListWebhookDeliveriesInput{
		ID: task.ID,
	}, &afterDelDelivs); err != nil {
		t.Fatalf("webhook_deliveries.list after delete: %v", err)
	}
	if len(afterDelDelivs.Deliveries) != 0 {
		t.Fatalf("expected 0 deliveries after delete, got %+v", afterDelDelivs.Deliveries)
	}
	// Missing target should return 400.
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.webhook_deliveries.delete", agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
		ID: task.ID,
	}, &delDelivOut); err == nil {
		t.Fatal("expected error when webhook_deliveries.delete has no target")
	}

	// Rotate webhook token via RPC.
	var rotOut struct {
		Task agentproto.ScheduledTask `json:"task"`
	}
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.rotate_webhook_token", agentproto.ScheduledTaskRotateWebhookTokenInput{
		ID: task.ID,
	}, &rotOut); err != nil {
		t.Fatalf("rotate_webhook_token: %v", err)
	}
	if rotOut.Task.Webhook == nil || rotOut.Task.Webhook.Path == task.Webhook.Path {
		t.Fatalf("expected new rotated path, got %+v", rotOut.Task.Webhook)
	}

	// Delete task via RPC.
	var delOut struct {
		ID string `json:"id"`
	}
	if _, err := cl.Call(ctx, "agent.scheduled_tasks.delete", agentproto.ScheduledTaskDeleteInput{
		ID: task.ID,
	}, &delOut); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if delOut.ID != task.ID {
		t.Fatalf("delete returned %q, want %q", delOut.ID, task.ID)
	}
}
