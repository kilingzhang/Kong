//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"reflect"
	"strings"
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
