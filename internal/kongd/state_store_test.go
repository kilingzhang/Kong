package kongd

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestGenericStateSurvivesDetachedServerStopAndRestart(t *testing.T) {
	cfg := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	c1, boot1, err := Connect(ctx, ClientOptions{Config: cfg, AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	var saved StateSnapshot
	if _, err := c1.Call(ctx, "state.patch", map[string]any{"patch": map[string]any{"count": 2, "nested": map[string]any{"label": "retained"}}}, &saved); err != nil {
		t.Fatal(err)
	}
	c1.Close(ctx)
	if err := Stop(ctx, cfg, StopOptions{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(cfg.StatePath())
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private state snapshot missing", err)
	}
	c2, boot2, err := Connect(ctx, ClientOptions{Config: cfg, AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close(ctx)
	if boot1.ServerStatus.InstanceID == boot2.ServerStatus.InstanceID {
		t.Fatal("server did not restart")
	}
	if boot2.State.Revision != saved.Revision || boot2.State.Data["count"] != float64(2) || !boot2.State.UpdatedAt.Equal(saved.UpdatedAt) {
		t.Fatal("snapshot was not restored", saved, boot2.State)
	}
	nested, ok := boot2.State.Data["nested"].(map[string]any)
	if !ok || nested["label"] != "retained" {
		t.Fatal("nested state lost", boot2.State)
	}
	var changed StateSnapshot
	if _, err := c2.Call(ctx, "state.patch", map[string]any{"patch": map[string]any{"count": 3, "nested": nil}}, &changed); err != nil {
		t.Fatal(err)
	}
	if changed.Revision != saved.Revision+1 || changed.Data["count"] != float64(3) {
		t.Fatal("restored revision not advanced", changed)
	}
	if _, ok := changed.Data["nested"]; ok {
		t.Fatal("patch deletion failed")
	}
}
func TestStateWriteFailureDoesNotCommitOrBroadcast(t *testing.T) {
	s := runningManagementServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events := make(chan SequencedEvent, 8)
	c, err := ConnectControl(ctx, ClientOptions{Config: s.cfg, OnEvent: func(ev SequencedEvent) {
		if ev.Type == "state_changed" {
			events <- ev
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	var saved StateSnapshot
	if _, err := c.Call(ctx, "state.set", map[string]any{"data": map[string]any{"count": 1}}, &saved); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	case <-ctx.Done():
		t.Fatal("initial state event missing")
	}
	original, err := os.ReadFile(s.cfg.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.cfg.StatePath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.cfg.StatePath(), 0700); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(s.cfg.StatePath()); _ = os.WriteFile(s.cfg.StatePath(), original, 0600) }()
	for _, method := range []string{"state.set", "state.patch"} {
		payload := map[string]any{"data": map[string]any{"count": 9}}
		if method == "state.patch" {
			payload = map[string]any{"patch": map[string]any{"count": 9}}
		}
		if _, err := c.CallRaw(ctx, method, payload); err == nil || !strings.Contains(err.Error(), "persist shared state") {
			t.Fatal("write failure returned success", method, err)
		}
		raw, err := c.CallRaw(ctx, "state.get", nil)
		if err != nil {
			t.Fatal(err)
		}
		var current StateSnapshot
		if err := json.Unmarshal(raw, &current); err != nil {
			t.Fatal(err)
		}
		if current.Revision != saved.Revision || current.Data["count"] != float64(1) || !current.UpdatedAt.Equal(saved.UpdatedAt) {
			t.Fatal("failed write changed memory", method, current)
		}
		select {
		case ev := <-events:
			t.Fatal("failed write emitted event", ev)
		default:
		}
	}
}
