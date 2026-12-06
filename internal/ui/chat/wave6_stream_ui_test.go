package chat

import (
	"sync"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
)

type wave6TestHost struct {
	*historyTestHost
}

func (h *wave6TestHost) RunOnCodexBinaryMain(fn func()) { h.updates <- fn }

func TestWave6CommandOutputResyncAndLateGitRefresh(t *testing.T) {
	a, histHost, backend := newHistoryTestController(t)
	host := &wave6TestHost{historyTestHost: histHost}
	a.Host = host
	histHost.runtimeReady = true
	repoDir := t.TempDir()
	const sid = "sess-w6"

	a.State.Index.Projects = []agentproto.Project{{ID: "proj-1", RootPath: repoDir}}
	a.State.Index.Sessions = []agentproto.Session{{ID: sid, ProjectID: "proj-1", Status: "idle"}}
	sv := a.State.EnsureSessionView(sid)
	sv.Hydration.Hydrated = true
	a.State.Attached[sid] = true

	var (
		mu      sync.Mutex
		methods []string
	)
	backend.call = func(method string, _ any, out any) error {
		mu.Lock()
		methods = append(methods, method)
		mu.Unlock()
		if res, ok := out.(*agentproto.HydrateResult); ok {
			*res = agentproto.HydrateResult{
				Session: agentproto.Session{ID: sid, ProjectID: "proj-1", Status: "idle"},
			}
		}
		if g, ok := out.(*kongrpc.FSGitSummaryOutput); ok {
			*g = kongrpc.FSGitSummaryOutput{}
		}
		return nil
	}

	// 1. S6: command_output_delta applies CR & ANSI erase-line reduction on UI render item.
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sid,
		TurnID:    "t1",
		ItemID:    "cmd-1",
		Item:      &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Command: "progress"},
	})
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "command_output_delta",
		SessionID: sid,
		TurnID:    "t1",
		ItemID:    "cmd-1",
		Delta:     "10%\r50%\x1b[K\r100%\n",
	})
	ri := sv.LookupRenderItem("t1", "cmd-1")
	if ri == nil || ri.Output != "100%\n" {
		t.Fatalf("UI command_output_delta reduction = %q, want '100%%\\n'", ri.Output)
	}

	// 2. S7: stream_resync_required triggers re-hydrate and is throttled within 500ms.
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "stream_resync_required", SessionID: sid})
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "stream_resync_required", SessionID: sid})

	awaitHistoryUIUpdate(t, histHost)
	mu.Lock()
	attachCount := 0
	for _, m := range methods {
		if m == "agent.session.attach" {
			attachCount++
		}
	}
	mu.Unlock()
	if attachCount != 1 {
		t.Fatalf("expected 1 throttled rehydrate call from duplicate stream_resync_required events, got %d (%v)", attachCount, methods)
	}

	// 3. S10: late post-settlement file_change item_completed refreshes git state once per 500ms.
	sv.ActiveTurnID = ""
	sv.Status = "idle"
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sid,
		TurnID:    "t1",
		ItemID:    "fc-late",
		Item: &agentproto.TurnItem{
			ID:      "fc-late",
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: "main.go"}},
		},
	})
	if ts := a.lastLateGitRefreshAt[sid]; ts.IsZero() {
		t.Fatal("expected late post-settlement item_completed to record git refresh timestamp")
	}
	firstTS := a.lastLateGitRefreshAt[sid]
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sid,
		TurnID:    "t1",
		ItemID:    "fc-late-2",
		Item: &agentproto.TurnItem{
			ID:      "fc-late-2",
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: "util.go"}},
		},
	})
	if !a.lastLateGitRefreshAt[sid].Equal(firstTS) {
		t.Fatalf("expected second late item_completed within 500ms to be debounced (%v != %v)", a.lastLateGitRefreshAt[sid], firstTS)
	}
}
