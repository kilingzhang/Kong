//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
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

	parent := Session{
		ID:          "sess-parent",
		RuntimeMode: RuntimeModeWorkspaceWrite,
		UserSelection: ExecutionProfile{
			ID:                 ProfileSlotInherit,
			ProviderInstanceID: "codex:work",
			Driver:             DriverCodex,
			Model:              "gpt-5.4",
			Effort:             "high",
		},
	}

	// 1. inherit copies parent UserSelection without carrying RuntimeMode on ExecutionProfile.
	inh, err := reg.Resolve(ProfileSlotInherit, parent, nil)
	if err != nil {
		t.Fatalf("Resolve inherit: %v", err)
	}
	if inh.ProviderInstanceID != "codex:work" || inh.Model != "gpt-5.4" || inh.Effort != "high" {
		t.Fatalf("unexpected inherited profile: %+v", inh)
	}

	// 2. verifier with PreferHeteroAuthor switches vendor when author shares the same vendor family.
	claudeAuthor := ExecutionProfile{
		ID:                 ProfileSlotPlanner,
		ProviderInstanceID: "claude:default",
		Driver:             DriverClaude,
		Model:              "claude-opus-4-6",
	}
	verifAgainstClaude, err := reg.Resolve(ProfileSlotVerifier, parent, &claudeAuthor)
	if err != nil {
		t.Fatalf("Resolve verifier against Claude author: %v", err)
	}
	if VendorFamily(verifAgainstClaude) == VendorFamily(claudeAuthor) {
		t.Fatalf("expected hetero vendor != %q, got %+v", VendorFamily(claudeAuthor), verifAgainstClaude)
	}

	codexAuthor := ExecutionProfile{
		ID:                 ProfileSlotExecutor,
		ProviderInstanceID: "codex:default",
		Driver:             DriverCodex,
		Model:              "gpt-5.3-codex-spark",
	}
	verifAgainstCodex, err := reg.Resolve(ProfileSlotVerifier, parent, &codexAuthor)
	if err != nil {
		t.Fatalf("Resolve verifier against Codex author: %v", err)
	}
	if VendorFamily(verifAgainstCodex) != DriverClaude {
		t.Fatalf("expected Claude verifier against Codex author, got %+v", verifAgainstCodex)
	}

	// 3. NextFailover walks FailoverChain and skips already-attempted slots.
	planner, _ := reg.Get(ProfileSlotPlanner)
	next1, ok := reg.NextFailover(planner, nil, parent)
	if !ok || next1.ID != ProfileSlotExecutor {
		t.Fatalf("expected first failover to executor, got (%+v, %v)", next1, ok)
	}
	_, ok = reg.NextFailover(planner, map[string]bool{ProfileSlotExecutor: true}, parent)
	if ok {
		t.Fatal("expected failover exhaustion once executor already attempted")
	}
}

func TestProviderSwitchServiceFourStatesAndHandoffCaps(t *testing.T) {
	sw := NewProviderSwitchService()
	codexProf := ExecutionProfile{
		ID:                 ProfileSlotExecutor,
		ProviderInstanceID: "codex:default",
		Driver:             DriverCodex,
		Model:              "gpt-5.4",
		Effort:             "medium",
	}
	sess := Session{
		ID:            "sess-sw",
		RuntimeMode:   RuntimeModeFullAccess,
		UserSelection: codexProf,
	}
	sess.BindProviderThread(DriverCodex, "codex:default", "", "thr-codex-1", 1000)

	live := LiveSessionSnapshot{
		Active:             true,
		Driver:             DriverCodex,
		ProviderInstanceID: "codex:default",
		NativeThreadID:     "thr-codex-1",
		Cwd:                "/repo",
		RuntimeMode:        RuntimeModeFullAccess,
		Model:              "gpt-5.4",
		Effort:             "medium",
	}

	// 1. reuse
	d1 := sw.Evaluate(sess, live, TargetTurnConfig{
		Profile:     codexProf,
		Cwd:         "/repo",
		RuntimeMode: RuntimeModeFullAccess,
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
		RuntimeMode: RuntimeModeFullAccess,
	})
	if d2.Kind != TransitionSwitchModelInSession {
		t.Fatalf("expected switch_model_in_session, got %+v", d2)
	}

	// 3. restart_and_resume (cwd or RuntimeMode changed within same driver)
	d3 := sw.Evaluate(sess, live, TargetTurnConfig{
		Profile:     codexProf,
		Cwd:         "/repo-wt-1",
		RuntimeMode: RuntimeModeWorkspaceWrite,
	})
	if d3.Kind != TransitionRestartAndResume || d3.ResumeNativeThreadID != "thr-codex-1" {
		t.Fatalf("expected restart_and_resume on thr-codex-1, got %+v", d3)
	}

	// 4. create_with_handoff (cross-vendor switch Codex -> Claude)
	claudeProf := ExecutionProfile{
		ID:                 ProfileSlotPlanner,
		ProviderInstanceID: "claude:default",
		Driver:             DriverClaude,
		Model:              "claude-opus-4-6",
		Effort:             "high",
	}
	d4 := sw.Evaluate(sess, live, TargetTurnConfig{
		Profile:     claudeProf,
		Cwd:         "/repo",
		RuntimeMode: RuntimeModeFullAccess,
	})
	if d4.Kind != TransitionCreateWithHandoff {
		t.Fatalf("expected create_with_handoff, got %+v", d4)
	}

	// Verify UTF-8 safe byte caps: UnifiedDiff <= 64 KiB and RecentCommands[].StderrTail <= 8 KiB.
	multiByteDiff := strings.Repeat("修改行-αβγ\n", 10000)  // > 100 KiB multi-byte UTF-8
	multiByteTail := strings.Repeat("错误输出-δεζ\n", 2000) // > 24 KiB multi-byte UTF-8
	bundle := BuildHandoffBundle(
		"plan_to_exec",
		"Execute approved plan Group 1",
		multiByteDiff,
		[]CommandSummary{{Command: "go test ./...", ExitCode: 1, StderrTail: multiByteTail}},
		[]string{"internal/agentsvc/types.go"},
		[]string{"also check mobile build"},
	)
	if len(bundle.UnifiedDiff) > MaxHandoffUnifiedDiffBytes || !utf8.ValidString(bundle.UnifiedDiff) {
		t.Fatalf("UnifiedDiff cap violated: len=%d validUTF8=%v", len(bundle.UnifiedDiff), utf8.ValidString(bundle.UnifiedDiff))
	}
	if len(bundle.RecentCommands[0].StderrTail) > MaxHandoffCommandTailBytes || !utf8.ValidString(bundle.RecentCommands[0].StderrTail) {
		t.Fatalf("StderrTail cap violated: len=%d validUTF8=%v", len(bundle.RecentCommands[0].StderrTail), utf8.ValidString(bundle.RecentCommands[0].StderrTail))
	}

	formatted := FormatHandoffContext(bundle) + conversationContextSeparator + "Run Wave 0 tests"
	if stripped := StripConversationContext(formatted, sess); stripped != "Run Wave 0 tests" {
		t.Fatalf("expected StripConversationContext to strip handoff block, got %q", stripped)
	}
}

func TestStoreSchemaV2EnforcementAndSchedulerHost(t *testing.T) {
	tmp := t.TempDir()
	v1Path := filepath.Join(tmp, "v1_store.json")
	if err := os.WriteFile(v1Path, []byte(`{"version":1,"projects":[],"sessions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(v1Path); !errors.Is(err, ErrUnsupportedStoreSchema) {
		t.Fatalf("expected ErrUnsupportedStoreSchema on v1 store file, got %v", err)
	}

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
	if got := NormalizeRuntimeMode(""); got != RuntimeModeFullAccess {
		t.Fatalf("NormalizeRuntimeMode(\"\") = %q, want %q", got, RuntimeModeFullAccess)
	}

	proj, _, err := svc.AddProject("HostRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Coordinator",
		RuntimeMode: RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	if parent.RuntimeMode != RuntimeModeWorkspaceWrite {
		t.Fatalf("expected explicit workspace-write preserved, got %q", parent.RuntimeMode)
	}

	// Custom profile persistence round-trip.
	if _, _, err := svc.UpsertProfile(ExecutionProfile{
		ID:                 "fast-kimi",
		ProviderInstanceID: "acp:kimi",
		Driver:             DriverACP,
		Model:              "kimi-k2.5",
	}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}

	// SpawnChildSession inherits parent RuntimeMode cleanly.
	child, err := svc.SpawnChildSession(context.Background(), SpawnChildSessionOptions{
		ParentSessionID: parent.ID,
		SwarmID:         "sw-1",
		MemberName:      "worker-a",
		Role:            SessionRoleWorker,
		Archetype:       "scoped_edit",
		Mode:            "adaptive",
	})
	if err != nil {
		t.Fatalf("SpawnChildSession: %v", err)
	}
	if !child.IsSwarmChild() || child.RuntimeMode != RuntimeModeWorkspaceWrite || child.Schedulers.Swarm == nil || child.Schedulers.Swarm.MemberName != "worker-a" {
		t.Fatalf("unexpected child session: %+v", child)
	}
	if children := svc.ChildSessions(parent.ID); len(children) != 1 || children[0].ID != child.ID {
		t.Fatalf("expected 1 child session, got %+v", children)
	}

	svc.RecordSessionCommand(child.ID, CommandSummary{
		Command:    "go test ./internal/agentsvc/...",
		ExitCode:   0,
		StderrTail: "ok",
	}, "internal/agentsvc/hooks.go")
	_, cmds, touched := svc.SessionDiffAndCommands(child.ID)
	if len(cmds) != 1 || len(touched) != 1 || touched[0] != "internal/agentsvc/hooks.go" {
		t.Fatalf("unexpected SessionDiffAndCommands: cmds=%+v touched=%+v", cmds, touched)
	}
}
