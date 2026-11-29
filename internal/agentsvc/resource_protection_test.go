//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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
	for _, opts := range []agentproto.StartTurnOptions{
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
	if _, _, err := svc.StartTurnWithOptions(ctx, a.ID, "blocked", agentproto.TurnOptions{}); !errors.Is(err, agentproto.ErrResourcePaused) {
		t.Fatalf("direct start should be gated: %v", err)
	}
	if _, _, _, err := svc.SteerTurnDetailed(ctx, agentproto.StartTurnOptions{SessionID: a.ID, Prompt: "blocked"}); !errors.Is(err, agentproto.ErrResourcePaused) {
		t.Fatalf("steer should be gated: %v", err)
	}
	if svc.activeTurn(b.ID) != "turn-b" || len(svc.QueuedTurns(b.ID)) != 1 {
		t.Fatal("resource protection affected B")
	}
	if _, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: a.ID, Prompt: "third"}); err != nil {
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
	incident := &agentproto.ResourceProtection{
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

func TestResourceProtectionAntigravityRetainsNativeSessionAndDrainsFIFO(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{Method: agentproto.AntigravityAuthGeminiAPIKey, APIKey: "resource-test-key"}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("resource", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newSession := func(title string) agentproto.Session {
		t.Helper()
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID, Title: title, Engine: agentproto.EngineAntigravity, RuntimeMode: agentproto.RuntimeModeReadOnly,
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
		if result, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: a.ID, Prompt: msg}); err != nil || result.Dispatched {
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
