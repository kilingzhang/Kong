package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/internal/resourcediag"
	"kong/internal/testpreview"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
)

func TestSessionResourceComposerAndTimeline(t *testing.T) {
	a := &app{}
	s := agentproto.Session{ID: "A", Status: "interrupted", InterruptedByRestart: true, ResourceProtection: &agentproto.ResourceProtection{Phase: agentproto.ResourceProtectionDiagnosing}}
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{s}
	blk := &UIBlock{SessionID: s.ID}
	if can, _, _ := a.chatCtrl().AgentSessionResumeState(blk, nil); can {
		t.Fatal("continue enabled during diagnosis")
	}
	if chat.AgentSessionCanAutoContinueAfterRestart(s, time.Time{}) {
		t.Fatal("restart would dispatch a normal continuation")
	}
	a.chatCtrl().State.Index.Sessions[0].ResourceProtection.Phase = agentproto.ResourceProtectionPaused
	if can, repeat, queue := a.chatCtrl().AgentSessionResumeState(blk, nil); !can || repeat || queue {
		t.Fatalf("manual release path = %t/%t/%t", can, repeat, queue)
	}
	meta := agentproto.SchedulerEventMeta{Module: "resource_protection", EventKind: "resource_paused", ResourceUsage: &resourcediag.Exceedance{CPUExceeded: true, CPUPercent: 110.5, MemoryExceeded: true, MemoryBytes: 8 << 20, Limits: resourcediag.Limits{CPUPercent: 75, MemoryBytes: 5 << 20}}}
	title, detail := orchestratorui.ResolveSchedulerEventCopy(a.msg(), &meta, "", "")
	if title != a.msg().ResourceLimitManual() || !strings.Contains(detail, "110.5") || !strings.Contains(detail, "75.0") || !strings.Contains(detail, "8.0 MiB") || !strings.Contains(detail, "5.0 MiB") {
		t.Fatalf("missing measured values: %q %q", title, detail)
	}
}

func TestResourceProtectionContinueTargetsSessionOwnerWithoutReplay(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	local, localClient, localBoot, _ := startIsolatedTestKongdWithShell(t, nil, nil)
	owner, ownerClient, _, _ := startIsolatedTestKongdWithShell(t, []string{"tcp://127.0.0.1:0"}, nil)

	type callRecord struct {
		host, method, sessionID string
	}
	calls := make(chan callRecord, 12)
	observe := func(srv *kongd.Server, host string) {
		for _, method := range []string{"resource.protection.resume", "agent.turn.start", "agent.turn.enqueue", "agent.turn.steer", "agent.turn.queue.steer"} {
			srv.RegisterMethod(method, "Record composer RPC in tests", true, func(_ context.Context, _ kongproto.Principal, raw json.RawMessage) (any, *kongproto.APIError) {
				var params struct {
					SessionID string `json:"session_id"`
				}
				if err := json.Unmarshal(raw, &params); err != nil {
					return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
				}
				calls <- callRecord{host, method, params.SessionID}
				return map[string]bool{"resumed": true}, nil
			})
		}
	}
	const host, rawID = "host:execution-mac", "raw-paused"
	observe(local, localServerID)
	observe(owner, host)
	record, ownerStatus := peerTestKongdNodes(t, localClient, ownerClient, host, "Execution Mac")
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.server.Client, a.server.Connected, a.server.Status = localClient, true, localBoot.ServerStatus
	a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(localClient), localServerID, "Local", "local", 0)
	a.gw.Hosts = []kongproto.HostRecord{record}
	a.gw.Nodes[host] = &meshNodeState{ServerConnState: serverConnState{Record: record, Connected: true, Status: ownerStatus, Gen: 1}}
	a.gw.Mu.Lock()
	a.gw.Nodes[host] = &meshNodeState{
		Summary: kongrpc.MeshNodeSummary{ID: record.ID, HostID: ownerStatus.HostID, Label: "Execution Mac", Online: true},
	}
	a.gw.Mu.Unlock()

	sess := agentproto.Session{
		ID: qualifyServerEntityID(host, rawID), Status: "interrupted", InterruptedByRestart: true,
		ResourceProtection: &agentproto.ResourceProtection{Phase: agentproto.ResourceProtectionPaused},
	}
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{sess}
	layout := a.wsCtrl().EnsureLayout()
	blk := layout.Blocks[layout.ActiveWindow().FocusedBlockID]
	blk.SessionID = sess.ID
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Draft = "unsent draft"
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Interrupted = true
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{{ID: "held", Prompt: "held follow-up"}}

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		theme, palette, _ := a.applyTheme(c)
		width, _ := c.Size()
		a.chatCtrl().RenderAgentComposer(c, chat.AgentComposerPaneArgs{T: theme, P: palette, Tones: a.agentChatTones(theme, palette), Tx: a.tx(c), Blk: blk, Pv: pv, Sess: sess, PaneW: width})
	}, 960, 430)
	label := a.msg().AgentContinue()
	if button, ok := tt.AccessByRole(ui.RoleButton, label); !ok || button.Disabled {
		t.Fatalf("expected an enabled Continue button for a paused session with a draft; visible text: %v", tt.Texts())
	}
	click(t, tt, label)
	want := callRecord{host, "resource.protection.resume", rawID}
	select {
	case call := <-calls:
		if call != want {
			t.Fatalf("first composer RPC was %+v, want %+v", call, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Continue did not reach the session owner's resume RPC")
	}
	select {
	case extra := <-calls:
		t.Fatalf("Continue emitted an extra RPC: %+v", extra)
	case <-time.After(150 * time.Millisecond):
	}
	if pv.Draft != "unsent draft" || len(sv.Sched.QueuedTurns) != 1 || sv.Sched.QueuedTurns[0].ID != "held" || a.chatCtrl().State.LocalOptimistic != 0 {
		t.Fatalf("Continue changed the draft, held queue, or optimistic turn state: draft=%q queue=%+v optimistic=%d", pv.Draft, sv.Sched.QueuedTurns, a.chatCtrl().State.LocalOptimistic)
	}
	t.Logf("clicked Continue: %s received %s for raw session %q; local host received no resume and neither host received a turn RPC; draft and held queue unchanged", want.host, want.method, want.sessionID)
}
