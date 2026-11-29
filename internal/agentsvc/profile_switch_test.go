//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestProfileRegistryBuiltInSlotsHeteroAndFailover(t *testing.T) {
	reg := NewProfileRegistry()
	all := reg.List()
	if len(all) != 5 {
		t.Fatalf("expected 5 built-in profile slots, got %d", len(all))
	}

	parent := agentproto.Session{
		ID:          "sess-parent",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		UserSelection: agentproto.ExecutionProfile{
			ID:                 agentproto.ProfileSlotInherit,
			ProviderInstanceID: "codex:work",
			Driver:             agentproto.DriverCodex,
			Model:              "gpt-5.4",
			Effort:             "high",
		},
	}

	// 1. inherit copies parent UserSelection without carrying RuntimeMode on ExecutionProfile.
	inh, err := reg.Resolve(agentproto.ProfileSlotInherit, parent, nil)
	if err != nil {
		t.Fatalf("Resolve inherit: %v", err)
	}
	if inh.ProviderInstanceID != "codex:work" || inh.Model != "gpt-5.4" || inh.Effort != "high" {
		t.Fatalf("unexpected inherited profile: %+v", inh)
	}

	// 2. verifier with PreferHeteroAuthor switches vendor when author shares the same vendor family.
	claudeAuthor := agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotPlanner,
		ProviderInstanceID: "claude:default",
		Driver:             agentproto.DriverClaude,
		Model:              "claude-opus-4-6",
	}
	verifAgainstClaude, err := reg.Resolve(agentproto.ProfileSlotVerifier, parent, &claudeAuthor)
	if err != nil {
		t.Fatalf("Resolve verifier against Claude author: %v", err)
	}
	if agentproto.VendorFamily(verifAgainstClaude) == agentproto.VendorFamily(claudeAuthor) {
		t.Fatalf("expected hetero vendor != %q, got %+v", agentproto.VendorFamily(claudeAuthor), verifAgainstClaude)
	}

	codexAuthor := agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotExecutor,
		ProviderInstanceID: "codex:default",
		Driver:             agentproto.DriverCodex,
		Model:              "gpt-5.3-codex-spark",
	}
	verifAgainstCodex, err := reg.Resolve(agentproto.ProfileSlotVerifier, parent, &codexAuthor)
	if err != nil {
		t.Fatalf("Resolve verifier against Codex author: %v", err)
	}
	if agentproto.VendorFamily(verifAgainstCodex) != agentproto.DriverClaude {
		t.Fatalf("expected Claude verifier against Codex author, got %+v", verifAgainstCodex)
	}

	// 3. NextFailover walks FailoverChain and skips already-attempted slots.
	planner, _ := reg.Get(agentproto.ProfileSlotPlanner)
	next1, ok := reg.NextFailover(planner, nil, parent)
	if !ok || next1.ID != agentproto.ProfileSlotExecutor {
		t.Fatalf("expected first failover to executor, got (%+v, %v)", next1, ok)
	}
	_, ok = reg.NextFailover(planner, map[string]bool{agentproto.ProfileSlotExecutor: true}, parent)
	if ok {
		t.Fatal("expected failover exhaustion once executor already attempted")
	}
}

func TestProviderSwitchServiceFourStatesAndHandoffCaps(t *testing.T) {
	sw := NewProviderSwitchService()
	codexProf := agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotExecutor,
		ProviderInstanceID: "codex:default",
		Driver:             agentproto.DriverCodex,
		Model:              "gpt-5.4",
		Effort:             "medium",
	}
	sess := agentproto.Session{
		ID:            "sess-sw",
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
		UserSelection: codexProf,
	}
	sess.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "thr-codex-1", 1000)

	live := LiveSessionSnapshot{
		Active:             true,
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: "codex:default",
		NativeThreadID:     "thr-codex-1",
		Cwd:                "/repo",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		Model:              "gpt-5.4",
		Effort:             "medium",
	}

	// 1. reuse
	d1 := sw.Evaluate(sess, live, TargetTurnConfig{
		Profile:     codexProf,
		Cwd:         "/repo",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if d1.Kind != TransitionReuse {
		t.Fatalf("expected reuse, got %+v", d1)
	}

	// 2. switch_model_in_session (only model/effort changed)
	hotProf := codexProf
	hotProf.Model = "gpt-5.3-codex-spark"
	hotProf.Effort = "low"
	d2 := sw.Evaluate(sess, live, TargetTurnConfig{
		Profile:     hotProf,
		Cwd:         "/repo",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if d2.Kind != TransitionSwitchModelInSession {
		t.Fatalf("expected switch_model_in_session, got %+v", d2)
	}

	// 3. restart_and_resume (RuntimeMode changed within same driver and cwd)
	d3 := sw.Evaluate(sess, live, TargetTurnConfig{
		Profile:     codexProf,
		Cwd:         "/repo",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if d3.Kind != TransitionRestartAndResume || d3.ResumeNativeThreadID != "thr-codex-1" {
		t.Fatalf("expected restart_and_resume on thr-codex-1, got %+v", d3)
	}

	// 4. create_with_handoff (cross-vendor switch Codex -> Claude)
	claudeProf := agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotPlanner,
		ProviderInstanceID: "claude:default",
		Driver:             agentproto.DriverClaude,
		Model:              "claude-opus-4-6",
		Effort:             "high",
	}
	d4 := sw.Evaluate(sess, live, TargetTurnConfig{
		Profile:     claudeProf,
		Cwd:         "/repo",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if d4.Kind != TransitionCreateWithHandoff {
		t.Fatalf("expected create_with_handoff, got %+v", d4)
	}

	// Verify UTF-8 safe byte caps: UnifiedDiff <= 64 KiB and RecentCommands[].StderrTail <= 8 KiB.
	multiByteDiff := strings.Repeat("修改行-αβγ\n", 10000) // > 100 KiB multi-byte UTF-8
	multiByteTail := strings.Repeat("错误输出-δεζ\n", 2000) // > 24 KiB multi-byte UTF-8
	bundle := BuildHandoffBundle(
		"plan_to_exec",
		"Execute approved plan Group 1",
		multiByteDiff,
		[]agentproto.CommandSummary{{Command: "go test ./...", ExitCode: 1, StderrTail: multiByteTail}},
		[]string{"internal/agentsvc/types.go"},
		[]string{"also check mobile build"},
	)
	if len(bundle.UnifiedDiff) > MaxHandoffUnifiedDiffBytes || !utf8.ValidString(bundle.UnifiedDiff) {
		t.Fatalf("UnifiedDiff cap violated: len=%d validUTF8=%v", len(bundle.UnifiedDiff), utf8.ValidString(bundle.UnifiedDiff))
	}
	if len(bundle.RecentCommands[0].StderrTail) > MaxHandoffCommandTailBytes || !utf8.ValidString(bundle.RecentCommands[0].StderrTail) {
		t.Fatalf("StderrTail cap violated: len=%d validUTF8=%v", len(bundle.RecentCommands[0].StderrTail), utf8.ValidString(bundle.RecentCommands[0].StderrTail))
	}

	formatted := FormatHandoffContext(bundle) + agentproto.ConversationContextSeparator + "Run Wave 0 tests"
	if stripped := agentproto.StripConversationContext(formatted, sess); stripped != "Run Wave 0 tests" {
		t.Fatalf("expected StripConversationContext to strip handoff block, got %q", stripped)
	}
}

func TestStoreSchemaV2EnforcementAndSchedulerHost(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Options{StateDir: filepath.Join(tmp, "state")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Default RuntimeMode normalization is full-access.
	if got := agentproto.NormalizeRuntimeMode(""); got != agentproto.RuntimeModeFullAccess {
		t.Fatalf("NormalizeRuntimeMode(\"\") = %q, want %q", got, agentproto.RuntimeModeFullAccess)
	}

	proj, _, err := svc.AddProject("HostRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Coordinator",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	if parent.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("expected explicit workspace-write preserved, got %q", parent.RuntimeMode)
	}

	// Custom profile persistence round-trip.
	if _, _, err := svc.UpsertProfile(agentproto.ExecutionProfile{
		ID:                 "fast-kimi",
		ProviderInstanceID: "acp:kimi",
		Driver:             agentproto.DriverACP,
		Model:              "kimi-k2.5",
	}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}

	// SpawnChildSession inherits parent RuntimeMode cleanly.
	child, err := svc.SpawnChildSession(context.Background(), SpawnChildSessionOptions{
		ParentSessionID: parent.ID,
		SwarmID:         "sw-1",
		MemberName:      "worker-a",
		Role:            agentproto.SessionRoleWorker,
		Archetype:       "scoped_edit",
		Mode:            "adaptive",
	})
	if err != nil {
		t.Fatalf("SpawnChildSession: %v", err)
	}
	if !child.IsSwarmChild() || child.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite || child.Schedulers.Swarm == nil || child.Schedulers.Swarm.MemberName != "worker-a" {
		t.Fatalf("unexpected child session: %+v", child)
	}
	if children := svc.ChildSessions(parent.ID); len(children) != 1 || children[0].ID != child.ID {
		t.Fatalf("expected 1 child session, got %+v", children)
	}

	svc.RecordSessionCommand(child.ID, agentproto.CommandSummary{
		Command:    "go test ./internal/agentsvc/...",
		ExitCode:   0,
		StderrTail: "ok",
	}, "internal/agentsvc/hooks.go")
	_, cmds, touched := svc.SessionDiffAndCommands(child.ID)
	if len(cmds) != 1 || len(touched) != 1 || touched[0] != "internal/agentsvc/hooks.go" {
		t.Fatalf("unexpected SessionDiffAndCommands: cmds=%+v touched=%+v", cmds, touched)
	}
}
