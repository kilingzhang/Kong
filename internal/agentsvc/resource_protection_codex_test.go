//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"kong/internal/resourcediag"
)

func TestResourceProtectionDoesNotReplayDiagnosisAfterRestartOrSecondBreach(t *testing.T) {
	for _, restart := range []bool{true, false} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			ctx := context.Background()
			var launches int
			opts := agentsvc.Options{StateDir: t.TempDir(), CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
				launches++
				return nil, "", errors.New("no Codex launch expected")
			}}
			svc, err := agentsvc.New(opts)
			if err != nil {
				t.Fatal(err)
			}
			svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
			proj, _, err := svc.AddProject("resource", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			a, _, err := svc.CreateSession(proj.ID, "A", "", "")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			_, _, err = svc.TestStore().UpdateSession(a.ID, func(st *agentproto.Session) {
				st.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "original-native", at.UnixMilli())
				st.ResourceProtection = &agentproto.ResourceProtection{
					ID: "existing-incident", Phase: agentproto.ResourceProtectionDiagnosing, Engine: agentproto.EngineCodex,
					ThreadID: "original-native", DiagnosticTurnID: "diagnostic-turn",
					Event: resourcediag.Exceedance{SessionID: a.ID, TurnID: "original-turn", At: at, CPUExceeded: true},
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			var cleanups, checks int
			actions := agentsvc.ResourceProtectionActions{
				Cleanup: func(context.Context, resourcediag.Exceedance) error { cleanups++; return nil },
				Recheck: func(context.Context, resourcediag.Exceedance) (bool, error) { checks++; return true, nil },
			}
			wantReason := "diagnosis_exceeded"
			wantCleanups := 1
			if restart {
				if err := svc.Close(); err != nil {
					t.Fatal(err)
				}
				svc, err = agentsvc.New(opts)
				if err != nil {
					t.Fatal(err)
				}
				svc.RestoreSessionResourceProtection(ctx, actions)
				wantReason, wantCleanups = "restart_during_protection", 0
			} else {
				e := resourcediag.Exceedance{SessionID: a.ID, TurnID: "diagnostic-turn", At: at.Add(time.Second), CPUExceeded: true}
				if err := svc.ProtectSessionResources(ctx, e, actions); err != nil {
					t.Fatal(err)
				}
			}
			defer svc.Close()
			current, _, _ := svc.TestStore().FindSession(a.ID)
			if !current.ResourcePaused() || current.ResourceProtection.Reason != wantReason || current.ActiveNativeThreadID() != "original-native" || launches != 0 || checks != 1 || cleanups != wantCleanups {
				t.Fatalf("unexpected restart or second breach: %+v launches=%d checks=%d cleanups=%d", current.ResourceProtection, launches, checks, cleanups)
			}
		})
	}
}

func TestResourceProtectionReconcilesLiveOriginalProcessAfterRestartAndManualResume(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires native process identities")
	}
	for _, canReclaimAtRestart := range []bool{false, true} {
		t.Run(fmt.Sprintf("reclaim_at_restart=%t", canReclaimAtRestart), func(t *testing.T) {
			ctx := context.Background()
			cmd := exec.CommandContext(ctx, "/bin/sleep", "30")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
			identity, err := resourcediag.ProcessIdentity(cmd.Process.Pid)
			if err != nil || identity.PID != cmd.Process.Pid || identity.Started == 0 {
				t.Fatalf("test process identity = %+v, %v", identity, err)
			}
			var launches int
			opts := agentsvc.Options{StateDir: t.TempDir(), CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
				launches++
				return nil, "", errors.New("no provider launch expected for native-only work")
			}}
			svc, err := agentsvc.New(opts)
			if err != nil {
				t.Fatal(err)
			}
			svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
			proj, _, err := svc.AddProject("resource", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			a, _, err := svc.CreateSession(proj.ID, "A", "", "")
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = svc.TestStore().UpdateSession(a.ID, func(st *agentproto.Session) {
				st.ResourceProtection = &agentproto.ResourceProtection{
					ID: "existing-incident", Phase: agentproto.ResourceProtectionInterrupting, Engine: agentproto.EngineCodex,
					Event: resourcediag.Exceedance{SessionID: a.ID, At: time.Now(), CPUExceeded: true, Processes: []resourcediag.Identity{identity}},
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.Close(); err != nil {
				t.Fatal(err)
			}
			svc, err = agentsvc.New(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()

			canReclaim, canRecheck := canReclaimAtRestart, true
			var cleanups, checks int
			actions := agentsvc.ResourceProtectionActions{
				Cleanup: func(_ context.Context, event resourcediag.Exceedance) error {
					cleanups++
					if event.SessionID != a.ID || !slices.Equal(event.Processes, []resourcediag.Identity{identity}) {
						return fmt.Errorf("unexpected cleanup event: %+v", event)
					}
					if canReclaim {
						if err := cmd.Process.Kill(); err != nil {
							return err
						}
						_ = cmd.Wait()
					}
					return nil // An owner without attribution has no process it may signal.
				},
				Recheck: func(context.Context, resourcediag.Exceedance) (bool, error) {
					checks++
					if !canRecheck {
						return false, errors.New("usage unavailable")
					}
					return true, nil
				},
			}
			svc.RestoreSessionResourceProtection(ctx, actions)
			current, _, _ := svc.TestStore().FindSession(a.ID)
			if !current.ResourcePaused() || cleanups != 1 {
				t.Fatalf("startup did not reconcile while retaining pause: state=%+v cleanups=%d", current.ResourceProtection, cleanups)
			}
			if !canReclaimAtRestart {
				if err := svc.ResumeResourcePausedSession(ctx, a.ID); err == nil || !strings.Contains(err.Error(), "scoped cleanup has not been confirmed") {
					t.Fatalf("manual release without attribution = %v", err)
				}
				canReclaim = true
			}
			canRecheck = false
			if err := svc.ResumeResourcePausedSession(ctx, a.ID); err == nil || !strings.Contains(err.Error(), "usage unavailable") {
				t.Fatalf("manual release without usage confirmation = %v", err)
			}
			current, _, _ = svc.TestStore().FindSession(a.ID)
			if !current.ResourcePaused() {
				t.Fatal("unknown resource usage cleared the pause")
			}
			canRecheck = true
			if err := svc.ResumeResourcePausedSession(ctx, a.ID); err != nil {
				t.Fatal(err)
			}
			current, _, _ = svc.TestStore().FindSession(a.ID)
			wantCleanups, wantChecks := 1, 3
			if !canReclaimAtRestart {
				wantCleanups, wantChecks = 3, 2
			}
			if current.ResourcePaused() || launches != 0 || cleanups != wantCleanups || checks != wantChecks {
				t.Fatalf("final incident = %+v, launches=%d cleanups=%d checks=%d", current.ResourceProtection, launches, cleanups, checks)
			}
		})
	}
}

func TestResourceProtectionCodexUsesScopedRPCAndDiagnosesOriginalThread(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tr := &codexMockTransport{}
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
		return tr, "mock-codex", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()
	root := t.TempDir()
	proj, _, err := svc.AddProject("resources", root)
	if err != nil {
		t.Fatal(err)
	}
	newSession := func(name string) agentproto.Session {
		t.Helper()
		sess, _, err := svc.CreateSession(proj.ID, name, "gpt-5.4", "medium")
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	a, b := newSession("A"), newSession("B")
	var mu sync.Mutex
	var calls, prompts []string
	var created, started int
	var cleanupStarted = make(chan struct{})
	uncertainStarted, failUncertainStart := make(chan struct{}), make(chan struct{})
	turnWire := func(id, status string, items ...map[string]any) map[string]any {
		if items == nil {
			items = []map[string]any{}
		}
		return map[string]any{"id": id, "status": status, "items": items}
	}
	threadWire := func(id string) map[string]any {
		return map[string]any{
			"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": root,
			"model": "gpt-5.4", "modelProvider": "openai", "sandbox": map[string]string{"type": "readOnly"},
			"thread": map[string]any{
				"id": id, "projectId": nil, "sessionId": "mock-session", "cliVersion": "1.0.0", "createdAt": 1700000000,
				"cwd": root, "modelProvider": "openai", "preview": "", "source": "exec", "status": map[string]string{"type": "idle"},
				"turns": []any{}, "updatedAt": 1700000000, "ephemeral": false,
			},
		}
	}
	tr.onSend = func(rpcCtx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var params struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
			Input    []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil && len(req.Params) > 0 {
			return agentsvc.MockJSONRPCResponse{}, err
		}
		var response = map[string]any{}
		switch req.Method {
		case "thread/start":
			mu.Lock()
			created++
			id := fmt.Sprintf("thread-%d", created)
			mu.Unlock()
			response = threadWire(id)
		case "thread/resume", "thread/unsubscribe", "thread/backgroundTerminals/clean", "turn/interrupt":
			entry := req.Method + " " + params.ThreadID
			if params.TurnID != "" {
				entry += " " + params.TurnID
			}
			mu.Lock()
			calls = append(calls, entry)
			mu.Unlock()
			switch req.Method {
			case "thread/resume":
				response = threadWire(params.ThreadID)
			case "thread/unsubscribe":
				response["status"] = "unsubscribed"
			case "turn/interrupt":
				// The provider withholds acknowledgement until native cleanup has begun.
				select {
				case <-cleanupStarted:
				case <-rpcCtx.Done():
					return agentsvc.MockJSONRPCResponse{}, rpcCtx.Err()
				}
				go tr.emitNotify(ctx, "turn/completed", map[string]any{"threadId": params.ThreadID, "turn": turnWire(params.TurnID, "interrupted")})
			}
		case "turn/start":
			var text string
			for _, input := range params.Input {
				text += input.Text
			}
			mu.Lock()
			started++
			id := fmt.Sprintf("turn-%d", started)
			promptIndex := len(prompts)
			prompts = append(prompts, text)
			mu.Unlock()
			if text == "uncertain queued turn" {
				close(uncertainStarted)
				select {
				case <-failUncertainStart:
					return agentsvc.MockJSONRPCResponse{}, errors.New("provider did not acknowledge turn delivery")
				case <-rpcCtx.Done():
					return agentsvc.MockJSONRPCResponse{}, rpcCtx.Err()
				}
			}
			response["turn"] = turnWire(id, "inProgress")
			if promptIndex >= 2 {
				go func() {
					tr.emitNotify(ctx, "turn/started", map[string]any{"threadId": params.ThreadID, "turn": turnWire(id, "inProgress")})
					answer := "Done"
					if _, verdict, ok := strings.Cut(text, "\nKONG_RESOURCE_DIAGNOSIS "); ok {
						eventID, _, _ := strings.Cut(verdict, " ")
						answer = "The command was stopped before making changes.\nKONG_RESOURCE_DIAGNOSIS " + eventID + " safe_to_continue"
					}
					item := map[string]any{"id": "message-" + id, "type": "agentMessage", "phase": "final_answer", "text": answer}
					tr.emitNotify(ctx, "turn/completed", map[string]any{"threadId": params.ThreadID, "turn": turnWire(id, "completed", item)})
				}()
			}
		}
		data, err := json.Marshal(response)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: data}, err
	}
	if _, _, err := svc.TestStore().UpdateSession(a.ID, func(st *agentproto.Session) {
		st.UserSelection.AppendPrompt = "Original developer instructions"
	}); err != nil {
		t.Fatal(err)
	}
	startA, turnA, err := svc.StartTurn(ctx, a.ID, "run original A once", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(a.ID, func(st *agentproto.Session) {
		st.UserSelection.AppendPrompt = ""
	}); err != nil {
		t.Fatal(err)
	}
	startB, turnB, err := svc.StartTurn(ctx, b.ID, "keep B active", "", "")
	if err != nil {
		t.Fatal(err)
	}
	threadA, threadB := startA.ActiveNativeThreadID(), startB.ActiveNativeThreadID()
	for _, msg := range []string{"queued one", "queued two"} {
		if result, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: a.ID, Prompt: msg}); err != nil || result.Dispatched {
			t.Fatalf("enqueue: %+v %v", result, err)
		}
	}
	event := resourcediag.Exceedance{SessionID: a.ID, TurnID: turnA, At: time.Now(), MemoryExceeded: true, MemoryBytes: 42, Limits: resourcediag.Limits{MemoryBytes: 21}}
	actions := agentsvc.ResourceProtectionActions{
		Cleanup: func(_ context.Context, e resourcediag.Exceedance) error {
			close(cleanupStarted)
			if e.SessionID != a.ID {
				return errors.New("cleanup targeted the wrong session")
			}
			return nil
		},
		Recheck: func(context.Context, resourcediag.Exceedance) (bool, error) { return true, nil },
	}
	if err := svc.ProtectSessionResources(ctx, event, actions); err != nil {
		t.Fatal(err)
	}
	for {
		mu.Lock()
		done := len(prompts) >= 5
		mu.Unlock()
		if done {
			break
		}
		if !agentsvc.TestWaitResourceCheck(ctx, 10*time.Millisecond) {
			st, _, _ := svc.TestStore().FindSession(a.ID)
			t.Fatalf("diagnosis and queue did not finish: %+v", st.ResourceProtection)
		}
	}
	mu.Lock()
	gotCalls, gotPrompts, gotCreated := slices.Clone(calls), slices.Clone(prompts), created
	mu.Unlock()
	wantCalls := []string{"turn/interrupt " + threadA + " " + turnA, "thread/backgroundTerminals/clean " + threadA, "thread/unsubscribe " + threadA, "thread/resume " + threadA}
	if !slices.Equal(gotCalls, wantCalls) || gotCreated != 2 {
		t.Fatalf("targeted RPCs = %v, created threads = %d", gotCalls, gotCreated)
	}
	if len(gotPrompts) != 5 || gotPrompts[0] != "run original A once" || gotPrompts[1] != "keep B active" || !strings.Contains(gotPrompts[2], "physical memory 42 bytes (limit 21 bytes)") || gotPrompts[3] != "queued one" || gotPrompts[4] != "queued two" {
		t.Fatalf("unexpected prompt order: %v", gotPrompts)
	}
	if !strings.HasPrefix(gotPrompts[2], "KONG_RESOURCE_DIAGNOSTIC_REQUEST ") || !strings.Contains(gotPrompts[2], "Kong paused this session at ") {
		t.Fatalf("missing diagnostic envelope or localized body: %q", gotPrompts[2])
	}
	if current := svc.TestActiveTurn(b.ID); current != turnB || threadA == threadB {
		t.Fatalf("B's original turn changed to %q", current)
	}
	if err := svc.WaitForResourceTurnStop(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"unstarted follow-up", "uncertain queued turn"} {
		if err := svc.TestEnqueueSchedulerWakeTurn(a.ID, prompt, agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		svc.TestDrainNextQueuedTurn(a.ID)
	}()
	select {
	case <-uncertainStarted:
	case <-ctx.Done():
		t.Fatal("queued turn did not reach provider")
	}
	event.At = time.Now()
	event.TurnID = ""
	actions.Cleanup = func(context.Context, resourcediag.Exceedance) error {
		close(failUncertainStart)
		return nil
	}
	if err := svc.ProtectSessionResources(ctx, event, actions); !errors.Is(err, agentsvc.TestErrResourceTurnStartUnconfirmed) {
		t.Fatalf("protection after uncertain delivery = %v", err)
	}
	select {
	case <-drainDone:
	case <-ctx.Done():
		t.Fatal("queued turn drain did not settle")
	}
	paused, _, _ := svc.TestStore().FindSession(a.ID)
	queued := svc.QueuedTurns(a.ID)
	if !paused.ResourcePaused() || paused.ResourceProtection.Reason != "turn_start_unconfirmed" || len(queued) != 1 || queued[0].Prompt != "unstarted follow-up" {
		t.Fatalf("uncertain turn became replayable or displaced queued work: incident=%+v queue=%+v", paused.ResourceProtection, queued)
	}
}
