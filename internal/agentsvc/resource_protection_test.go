//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/resourcediag"
)

func TestResourceProtectionPreservesQueueAndAdmissionAcrossRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	svc, err := New(Options{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("resource", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := svc.CreateSession(proj.ID, "A", "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := svc.CreateSession(proj.ID, "B", "", "")
	if err != nil {
		t.Fatal(err)
	}
	svc.setActiveTurn(a.ID, "turn-a")
	svc.setActiveTurn(b.ID, "turn-b")
	for _, opts := range []StartTurnOptions{
		{SessionID: a.ID, Prompt: "first"}, {SessionID: a.ID, Prompt: "second"}, {SessionID: b.ID, Prompt: "B keeps its queue"},
	} {
		if r, err := svc.EnqueueTurn(ctx, opts); err != nil || r.Dispatched {
			t.Fatalf("EnqueueTurn(%q) = %+v, %v", opts.Prompt, r, err)
		}
	}
	event := resourcediag.Exceedance{SessionID: a.ID, TurnID: "turn-a", At: time.Now(), MemoryExceeded: true}
	checks := 0
	actions := ResourceProtectionActions{Cleanup: func(context.Context, resourcediag.Exceedance) error {
		checks++
		return errors.New("cannot confirm stopped processes")
	}}
	_ = svc.ProtectSessionResources(ctx, event, actions)
	_ = svc.ProtectSessionResources(ctx, event, actions)
	if checks != 1 {
		t.Fatalf("ran scoped cleanup %d times", checks)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, a.ID, "blocked", TurnOptions{}); !errors.Is(err, ErrResourcePaused) {
		t.Fatalf("direct start should be gated: %v", err)
	}
	if _, _, _, err := svc.SteerTurnDetailed(ctx, StartTurnOptions{SessionID: a.ID, Prompt: "blocked"}); !errors.Is(err, ErrResourcePaused) {
		t.Fatalf("steer should be gated: %v", err)
	}
	if svc.activeTurn(b.ID) != "turn-b" || len(svc.QueuedTurns(b.ID)) != 1 {
		t.Fatal("resource protection affected B")
	}
	if _, err := svc.EnqueueTurn(ctx, StartTurnOptions{SessionID: a.ID, Prompt: "third"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err = New(Options{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	stored, _, _ := svc.store.FindSession(a.ID)
	if !stored.ResourcePaused() {
		t.Fatal("restart dropped resource pause")
	}
	var got []string
	for _, turn := range svc.QueuedTurns(a.ID) {
		got = append(got, turn.Prompt)
	}
	if !reflect.DeepEqual(got, []string{"first", "second", "third"}) {
		t.Fatalf("restart queue = %v", got)
	}
	svc.RestoreSessionResourceProtection(ctx, actions)
	if checks != 1 {
		t.Fatal("restore repeated the cleanup")
	}
	if err := svc.ResumeResourcePausedSession(ctx, a.ID); err == nil {
		t.Fatal("manual resume bypassed an unavailable recheck")
	}
}

func TestResourceDiagnosticRequiresCorrelatedFinalVerdict(t *testing.T) {
	const eventID = "resource-protection-1"
	const conclusion = "The tool was terminated before it could change files."
	for _, test := range []struct {
		name string
		body string
		want bool
	}{
		{"matching", conclusion + "\nKONG_RESOURCE_DIAGNOSIS " + eventID + " safe_to_continue", true},
		{"Chinese diagnosis", "命令已停止，尚未写入文件。\nKONG_RESOURCE_DIAGNOSIS " + eventID + " safe_to_continue", true},
		{"other incident", conclusion + "\nKONG_RESOURCE_DIAGNOSIS some-other-event safe_to_continue", false},
		{"normal reply", "Can continue now.", false},
		{"missing conclusion", "KONG_RESOURCE_DIAGNOSIS " + eventID + " safe_to_continue", false},
		{"operator required", conclusion + "\nKONG_RESOURCE_DIAGNOSIS " + eventID + " needs_review", false},
		{"quoted verdict", conclusion + "\n> KONG_RESOURCE_DIAGNOSIS " + eventID + " safe_to_continue", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := resourceDiagnosticApproved(eventID, test.body); got != test.want {
				t.Fatalf("resourceDiagnosticApproved = %t, want %t", got, test.want)
			}
		})
	}
}

func TestResourceDiagnosticPromptUsesConfiguredLocale(t *testing.T) {
	at := time.Date(2026, 11, 24, 15, 30, 0, 0, time.UTC)
	incident := &ResourceProtection{
		ID: "resource-0123456789abcdef",
		Event: resourcediag.Exceedance{
			At:             at,
			CPUExceeded:    true,
			CPUPercent:     180,
			MemoryExceeded: true,
			MemoryBytes:    42,
			Limits: resourcediag.Limits{
				CPUPercent:  75,
				MemoryBytes: 21,
			},
		},
	}

	enPrompt := resourceDiagnosticPromptForLocale(incident, "en")
	for _, want := range []string{
		"KONG_RESOURCE_DIAGNOSTIC_REQUEST resource-0123456789abcdef\n",
		"Kong paused this session at 2026-11-24T15:30:00Z",
		"CPU 180.0% (limit 75.0%; 100% = one logical core)",
		"physical memory 42 bytes (limit 21 bytes)",
		"\nKONG_RESOURCE_DIAGNOSIS resource-0123456789abcdef safe_to_continue\nKONG_RESOURCE_DIAGNOSIS resource-0123456789abcdef needs_review",
	} {
		if !strings.Contains(enPrompt, want) {
			t.Fatalf("en prompt missing %q:\n%s", want, enPrompt)
		}
	}

	zhPrompt := resourceDiagnosticPromptForLocale(incident, "zh-Hans")
	for _, want := range []string{
		"KONG_RESOURCE_DIAGNOSTIC_REQUEST resource-0123456789abcdef\n",
		"Kong 于 2026-11-24T15:30:00Z 暂停了此会话",
		"CPU 180.0%（上限 75.0%；100% = 1 个逻辑核心）",
		"物理内存 42 字节（上限 21 字节）",
		"\nKONG_RESOURCE_DIAGNOSIS resource-0123456789abcdef safe_to_continue\nKONG_RESOURCE_DIAGNOSIS resource-0123456789abcdef needs_review",
	} {
		if !strings.Contains(zhPrompt, want) {
			t.Fatalf("zh-Hans prompt missing %q:\n%s", want, zhPrompt)
		}
	}
	if strings.Contains(zhPrompt, "Kong paused this session") {
		t.Fatalf("zh-Hans prompt unexpectedly contained English body:\n%s", zhPrompt)
	}
}

func TestResourceProtectionDoesNotReplayDiagnosisAfterRestartOrSecondBreach(t *testing.T) {
	for _, restart := range []bool{true, false} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			ctx := context.Background()
			var launches int
			opts := Options{StateDir: t.TempDir(), ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
				launches++
				return nil, "", errors.New("no Codex launch expected")
			}}
			svc, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			proj, _, err := svc.AddProject("resource", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			a, _, err := svc.CreateSession(proj.ID, "A", "", "")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			_, _, err = svc.store.UpdateSession(a.ID, func(st *Session) {
				st.BindProviderThread(DriverCodex, "codex:default", "", "original-native", at.UnixMilli())
				st.ResourceProtection = &ResourceProtection{
					ID: "existing-incident", Phase: ResourceProtectionDiagnosing, Engine: EngineCodex,
					ThreadID: "original-native", DiagnosticTurnID: "diagnostic-turn",
					Event: resourcediag.Exceedance{SessionID: a.ID, TurnID: "original-turn", At: at, CPUExceeded: true},
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			var cleanups, checks int
			actions := ResourceProtectionActions{
				Cleanup: func(context.Context, resourcediag.Exceedance) error { cleanups++; return nil },
				Recheck: func(context.Context, resourcediag.Exceedance) (bool, error) { checks++; return true, nil },
			}
			wantReason := "diagnosis_exceeded"
			wantCleanups := 1
			if restart {
				if err := svc.Close(); err != nil {
					t.Fatal(err)
				}
				svc, err = New(opts)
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
			current, _, _ := svc.store.FindSession(a.ID)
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
			opts := Options{StateDir: t.TempDir(), ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
				launches++
				return nil, "", errors.New("no provider launch expected for native-only work")
			}}
			svc, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			proj, _, err := svc.AddProject("resource", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			a, _, err := svc.CreateSession(proj.ID, "A", "", "")
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = svc.store.UpdateSession(a.ID, func(st *Session) {
				st.ResourceProtection = &ResourceProtection{
					ID: "existing-incident", Phase: ResourceProtectionInterrupting, Engine: EngineCodex,
					Event: resourcediag.Exceedance{SessionID: a.ID, At: time.Now(), CPUExceeded: true, Processes: []resourcediag.Identity{identity}},
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.Close(); err != nil {
				t.Fatal(err)
			}
			svc, err = New(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()

			canReclaim, canRecheck := canReclaimAtRestart, true
			var cleanups, checks int
			actions := ResourceProtectionActions{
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
			current, _, _ := svc.store.FindSession(a.ID)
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
			current, _, _ = svc.store.FindSession(a.ID)
			if !current.ResourcePaused() {
				t.Fatal("unknown resource usage cleared the pause")
			}
			canRecheck = true
			if err := svc.ResumeResourcePausedSession(ctx, a.ID); err != nil {
				t.Fatal(err)
			}
			current, _, _ = svc.store.FindSession(a.ID)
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

func TestResourceProtectionAntigravityRetainsNativeSessionAndDrainsFIFO(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := svc.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{Method: AntigravityAuthGeminiAPIKey, APIKey: "resource-test-key"}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("resource", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newSession := func(title string) Session {
		t.Helper()
		sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
			ProjectID: proj.ID, Title: title, Engine: EngineAntigravity, RuntimeMode: RuntimeModeReadOnly,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	a, b := newSession("A"), newSession("B")
	var mu sync.Mutex
	var started []string
	var originalA, originalB *mockACPPeerConn
	firstA := make(chan struct{})
	firstB := make(chan struct{})
	finishB := make(chan struct{})
	defer close(finishB)
	peer.promptHandler = func(conn *mockACPPeerConn, sid string, blocks []map[string]any) (string, error) {
		var texts []string
		for _, block := range blocks {
			if txt, ok := block["text"].(string); ok {
				texts = append(texts, txt)
			}
		}
		text := strings.Join(texts, "\n")
		switch {
		case strings.Contains(text, "resource workload A"):
			mu.Lock()
			originalA = conn
			started = append(started, sid+": workload")
			mu.Unlock()
			close(firstA)
			for {
				peer.mu.Lock()
				cancelled := slices.Contains(peer.cancelledSessions, sid)
				peer.mu.Unlock()
				if cancelled {
					return "cancelled", nil
				}
				if !waitResourceCheck(ctx, 10*time.Millisecond) {
					return "", ctx.Err()
				}
			}
		case strings.Contains(text, "resource workload B"):
			mu.Lock()
			originalB = conn
			mu.Unlock()
			close(firstB)
			select {
			case <-finishB:
				return "end_turn", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		case strings.Contains(text, "KONG_RESOURCE_DIAGNOSIS "):
			mu.Lock()
			started = append(started, sid+": diagnosis")
			mu.Unlock()
			_, after, _ := strings.Cut(text, "\nKONG_RESOURCE_DIAGNOSIS ")
			id, _, _ := strings.Cut(after, " ")
			conn.sendUpdate(sid, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "The resource workload stopped before any changes were made.\nKONG_RESOURCE_DIAGNOSIS " + id + " safe_to_continue"},
			})
		case strings.Contains(text, "first queued message"):
			mu.Lock()
			started = append(started, sid+": first")
			mu.Unlock()
		case strings.Contains(text, "second queued message"):
			mu.Lock()
			started = append(started, sid+": second")
			mu.Unlock()
		}
		return "end_turn", nil
	}
	startedA, turnA, err := svc.StartTurn(ctx, a.ID, "resource workload A", "", "")
	if err != nil {
		t.Fatal(err)
	}
	startedB, turnB, err := svc.StartTurn(ctx, b.ID, "resource workload B", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, ready := range []chan struct{}{firstA, firstB} {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("shared ACP test turns did not start")
		}
	}
	for _, msg := range []string{"first queued message", "second queued message"} {
		if result, err := svc.EnqueueTurn(ctx, StartTurnOptions{SessionID: a.ID, Prompt: msg}); err != nil || result.Dispatched {
			t.Fatalf("enqueue: %+v %v", result, err)
		}
	}
	var checks int
	actions := ResourceProtectionActions{
		Cleanup: func(context.Context, resourcediag.Exceedance) error { return nil },
		Recheck: func(_ context.Context, e resourcediag.Exceedance) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			checks++
			return e.SessionID == a.ID && e.TurnID == turnA, nil
		},
	}
	event := resourcediag.Exceedance{
		SessionID: a.ID, TurnID: turnA, At: time.Now(), CPUExceeded: true,
		CPUPercent: 121, Limits: resourcediag.Limits{CPUPercent: 40},
	}
	if err := svc.ProtectSessionResources(ctx, event, actions); err != nil {
		t.Fatal(err)
	}
	for {
		mu.Lock()
		complete := len(started) >= 4
		mu.Unlock()
		if complete {
			break
		}
		if !waitResourceCheck(ctx, 10*time.Millisecond) {
			st, _, _ := svc.store.FindSession(a.ID)
			t.Fatalf("diagnosis and queue did not finish: %+v", st.ResourceProtection)
		}
	}
	idA, idB := startedA.ActiveNativeThreadID(), startedB.ActiveNativeThreadID()
	mu.Lock()
	got := slices.Clone(started)
	sameConnection := originalA == originalB
	gotChecks := checks
	mu.Unlock()
	if !sameConnection || gotChecks != 2 || !slices.Equal(got, []string{idA + ": workload", idA + ": diagnosis", idA + ": first", idA + ": second"}) {
		t.Fatalf("connection=%v rechecks=%d prompts=%v", sameConnection, gotChecks, got)
	}
	peer.mu.Lock()
	cancelled, closed, created := slices.Clone(peer.cancelledSessions), slices.Clone(peer.closedSessions), slices.Clone(peer.createdSessions)
	peer.mu.Unlock()
	if !slices.Equal(cancelled, []string{idA}) || !slices.Equal(closed, []string{idA}) || !slices.Equal(created, []string{idA, idB}) {
		t.Fatalf("scoped ACP operations canceled=%v closed=%v created=%v", cancelled, closed, created)
	}
	if current := svc.activeTurn(b.ID); current != turnB {
		t.Fatalf("B's original turn changed to %q", current)
	}
}

func TestResourceProtectionCodexUsesScopedRPCAndDiagnosesOriginalThread(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tr := &mockTransport{}
	proc := appserver.NewProcessFromClient(protocol.NewClient(tr))
	svc, err := New(Options{StateDir: t.TempDir(), ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
		return proc, "mock-codex", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	root := t.TempDir()
	proj, _, err := svc.AddProject("resources", root)
	if err != nil {
		t.Fatal(err)
	}
	newSession := func(name string) Session {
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
	tr.onSend = func(rpcCtx context.Context, req protocol.Request) (protocol.Response, error) {
		var params struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
			Input    []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil && len(req.Params) > 0 {
			return protocol.Response{}, err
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
					return protocol.Response{}, rpcCtx.Err()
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
					return protocol.Response{}, errors.New("provider did not acknowledge turn delivery")
				case <-rpcCtx.Done():
					return protocol.Response{}, rpcCtx.Err()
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
		return protocol.Response{ID: req.ID, Result: data}, err
	}
	startA, turnA, err := svc.StartTurn(ctx, a.ID, "run original A once", "", "")
	if err != nil {
		t.Fatal(err)
	}
	startB, turnB, err := svc.StartTurn(ctx, b.ID, "keep B active", "", "")
	if err != nil {
		t.Fatal(err)
	}
	threadA, threadB := startA.ActiveNativeThreadID(), startB.ActiveNativeThreadID()
	// A's connected thread has a different developer instruction set from the diagnosis.
	// This forces the regular scoped unsubscribe/resume path, without touching B.
	svc.recordCodexDevInstr(a.ID, threadA, "Original developer instructions")
	for _, msg := range []string{"queued one", "queued two"} {
		if result, err := svc.EnqueueTurn(ctx, StartTurnOptions{SessionID: a.ID, Prompt: msg}); err != nil || result.Dispatched {
			t.Fatalf("enqueue: %+v %v", result, err)
		}
	}
	event := resourcediag.Exceedance{SessionID: a.ID, TurnID: turnA, At: time.Now(), MemoryExceeded: true, MemoryBytes: 42, Limits: resourcediag.Limits{MemoryBytes: 21}}
	actions := ResourceProtectionActions{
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
		if !waitResourceCheck(ctx, 10*time.Millisecond) {
			st, _, _ := svc.store.FindSession(a.ID)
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
	if current := svc.activeTurn(b.ID); current != turnB || threadA == threadB {
		t.Fatalf("B's original turn changed to %q", current)
	}
	if err := svc.waitForResourceTurnStop(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"unstarted follow-up", "uncertain queued turn"} {
		if err := svc.enqueueSchedulerWakeTurn(a.ID, prompt, TurnOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		svc.drainNextQueuedTurn(a.ID)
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
	if err := svc.ProtectSessionResources(ctx, event, actions); !errors.Is(err, errResourceTurnStartUnconfirmed) {
		t.Fatalf("protection after uncertain delivery = %v", err)
	}
	select {
	case <-drainDone:
	case <-ctx.Done():
		t.Fatal("queued turn drain did not settle")
	}
	paused, _, _ := svc.store.FindSession(a.ID)
	queued := svc.QueuedTurns(a.ID)
	if !paused.ResourcePaused() || paused.ResourceProtection.Reason != "turn_start_unconfirmed" || len(queued) != 1 || queued[0].Prompt != "unstarted follow-up" {
		t.Fatalf("uncertain turn became replayable or displaced queued work: incident=%+v queue=%+v", paused.ResourceProtection, queued)
	}
}
