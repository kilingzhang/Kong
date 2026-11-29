//go:build darwin && !ios

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
)

func TestSessionResourcePolicyOverridesPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policies.json")
	p, err := openResourcePolicies(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := p.limits("B").Mode; mode != "observe" {
		t.Fatalf("default mode %q", mode)
	}
	var set resourcePolicyEdit
	if err := json.Unmarshal([]byte(`{"session_id":"A","limits":{"mode":"enforce","memory_bytes":1024}}`), &set); err != nil {
		t.Fatal(err)
	}
	if _, err := p.apply(set); err != nil {
		t.Fatal(err)
	}
	p, err = openResourcePolicies(path)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := p.limits("A"), p.limits("B"); a.Mode != "enforce" || a.MemoryBytes != 1024 || b.Mode != "observe" {
		t.Fatalf("A=%+v B=%+v", a, b)
	}
	set.Limits.Mode = "typo"
	if _, err := p.apply(set); err == nil {
		t.Fatal("invalid policy was accepted")
	}
	if _, err := p.apply(resourcePolicyEdit{SessionID: "A", Inherit: true}); err != nil {
		t.Fatal(err)
	}
	if p.limits("A") != p.limits("B") {
		t.Fatal("override persisted after reset")
	}
}

func TestSessionResourceRPCRegistrationAndAdmission(t *testing.T) {
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{}, WithServerDeps(isolatedResourceDeps(t)))
	for _, name := range []string{"resource.protection.set", "resource.protection.get", "resource.protection.resume"} {
		m, ok := srv.goMethods[name]
		if !ok {
			t.Fatalf("method %s missing", name)
		}
		if _, e := m.handler(context.Background(), kongproto.Principal{Admission: kongproto.AdmissionAnonymous}, nil); e == nil || e.Status != 403 {
			t.Fatalf("%s accepted anonymous: %v", name, e)
		}
	}
}

func isolatedResourceDeps(t *testing.T) ServerDeps {
	t.Helper()
	t.Setenv("PATH", "/bin:/usr/bin")
	return ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return nil, "", fmt.Errorf("no test provider")
		},
		ClaudeProbe: func(context.Context, string, string, []string) (agentproto.ClaudeCapabilitiesProbe, error) {
			return agentproto.ClaudeCapabilitiesProbe{}, fmt.Errorf("no test provider")
		},
	}
}

func TestSessionResourceProtectionStopsOnlyOwnedTerminal(t *testing.T) {
	t.Run("footprint", func(t *testing.T) {
		testSessionIsolation(t, resourceBudget{Mode: "enforce", MemoryBytes: 1}, []string{"/bin/sleep", "30"})
	})
	t.Run("cpu", func(t *testing.T) {
		testSessionIsolation(t, resourceBudget{Mode: "enforce", CPUPercent: 15, CPUWindowSeconds: 2}, []string{"/bin/sh", "-c", "ulimit -t 10 || exit; while :; do :; done"})
	})
}

func testSessionIsolation(t *testing.T, budget resourceBudget, command []string) {
	t.Helper()
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{}, WithServerDeps(isolatedResourceDeps(t)))
	ctx := t.Context()
	dir := t.TempDir()
	proj, _, err := srv.agent.AddProject("terminal resources", dir)
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := srv.agent.CreateSession(proj.ID, "A", "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := srv.agent.CreateSession(proj.ID, "B", "", "")
	if err != nil {
		t.Fatal(err)
	}
	owner := kongproto.Principal{Transport: "internal"}
	var edit resourcePolicyEdit
	edit.SessionID = a.ID
	edit.Limits = &budget
	payload, _ := json.Marshal(edit)
	if _, e := srv.goMethods["resource.protection.set"].handler(ctx, owner, payload); e != nil {
		t.Fatal(e)
	}
	// An arbitrarily small quota exercises the actual memory sampler without stressing the host.
	termB, err := srv.terms.Create(kongproto.CreateParams{AgentSessionID: b.ID, ProjectID: proj.ID, Cwd: dir, Command: []string{"/bin/sh", "-c", "while :; do echo tick >> heartbeat; /bin/sleep 0.1; done"}})
	if err != nil {
		t.Fatal(err)
	}
	termA, err := srv.terms.Create(kongproto.CreateParams{AgentSessionID: a.ID, ProjectID: proj.ID, Cwd: dir, Command: command})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	var incident *agentproto.ResourceProtection
	for time.Now().Before(deadline) {
		s, _, _ := srv.agent.FindSession(a.ID)
		info, _ := srv.terms.Get(termA.ID)
		if s.ResourceProtection != nil && s.ResourceProtection.Phase == agentproto.ResourceProtectionPaused && info.Exited {
			incident = s.ResourceProtection
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if incident == nil {
		s, _, _ := srv.agent.FindSession(a.ID)
		info, _ := srv.terms.Get(termA.ID)
		t.Fatalf("expected terminated A and a retained incident, got %+v terminal=%+v", s.ResourceProtection, info)
	}
	if _, e := srv.goMethods["terminal.restart"].handler(ctx, owner, json.RawMessage(fmt.Sprintf(`{"terminal_id":%q}`, termA.ID))); e == nil || e.Status != 409 {
		t.Fatalf("paused terminal restarted: %v", e)
	}
	ev := incident.Event
	if ev.SessionID != a.ID || len(ev.Processes) == 0 ||
		budget.MemoryBytes > 0 && (!ev.MemoryExceeded || ev.MemoryBytes <= budget.MemoryBytes) ||
		budget.CPUPercent > 0 && (!ev.CPUExceeded || ev.CPUPercent <= budget.CPUPercent) {
		t.Fatalf("incorrect reading %+v", ev)
	}
	for _, id := range ev.Processes {
		actual, err := resourcediag.ProcessIdentity(id.PID)
		if err != nil || actual == id {
			t.Fatalf("A still owns a live process: %+v (%v)", id, err)
		}
	}
	readBeat := func() int {
		data, err := os.ReadFile(filepath.Join(dir, "heartbeat"))
		if err != nil {
			t.Fatal(err)
		}
		return len(data)
	}
	before := readBeat()
	for time.Now().Before(deadline) && readBeat() == before {
		time.Sleep(30 * time.Millisecond)
	}
	after := readBeat()
	bs, _, _ := srv.agent.FindSession(b.ID)
	info, _ := srv.terms.Get(termB.ID)
	if bs.ResourcePaused() || info.Exited || after <= before {
		t.Fatalf("B stopped: paused=%v exited=%v heartbeat=%d -> %d", bs.ResourcePaused(), info.Exited, before, after)
	}
	t.Logf("A CPU %.1f%% / %.1f%%, memory %d / %d bytes, phase %s; B heartbeat bytes %d -> %d", ev.CPUPercent, ev.Limits.CPUPercent, ev.MemoryBytes, ev.Limits.MemoryBytes, incident.Phase, before, after)
}

// The package test binary exercises the same helper implementation as the installed CLI.
// A run with KONG_RESOURCE_TEST_BINARY set exercises the real CLI dispatch as well.
func TestSessionResourceKernelHelper(t *testing.T) {
	if at := slices.Index(os.Args, "--"); at > 0 && len(os.Args) > at+2 && os.Args[at+1] == "__internal" && os.Args[at+2] == "resource-exec" {
		os.Exit(resourcediag.RunLimitedTool(os.Args[at+3:], os.Stderr))
	}
}

func TestSessionResourceToolLimitsAtTerminalLaunch(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir()}, nil, WithServerDeps(isolatedResourceDeps(t)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.terms.Close(); _ = srv.agent.Close(); srv.protection.markers.Close() })
	dir := t.TempDir()
	prefs := filepath.Join(dir, "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefs)
	if err := os.WriteFile(prefs, []byte(`{"developer":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := os.Getenv("KONG_RESOURCE_TEST_BINARY")
	if helper == "" {
		helper = filepath.Join(dir, "resource-helper")
		if err := os.WriteFile(helper, []byte("#!/bin/sh\nexec \"$KONG_RESOURCE_HELPER_TEST_EXE\" -test.run=^TestSessionResourceKernelHelper$ -- \"$@\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("KONG_RESOURCE_HELPER_TEST_EXE", testBinary)
	}
	srv.responsiblePath = helper
	p := srv.protection.policies
	if _, err := p.apply(resourcePolicyEdit{SessionID: "A", Limits: &resourceBudget{Mode: "enforce", MemoryBytes: 1 << 30}}); err != nil {
		t.Fatal(err)
	}
	addressSpace := uint64(512 << 30)
	if _, err := p.apply(resourcePolicyEdit{Executable: "/bin/sh", ToolLimits: &resourceToolBudget{CPUSeconds: 2, AddressSpaceBytes: addressSpace}}); err != nil {
		t.Fatal(err)
	}
	stop := srv.startResourceProtection(t.Context())
	t.Cleanup(stop)
	expectedExits := make(map[string]int)
	launch := func(id string, argv []string, wantExit int) kongproto.SessionInfo {
		t.Helper()
		info, err := srv.terms.Create(kongproto.CreateParams{AgentSessionID: id, Cwd: dir, Command: argv})
		if err != nil {
			t.Fatal(err)
		}
		expectedExits[info.ID] = wantExit
		return info
	}
	for _, id := range []string{"A", "B"} {
		info := launch(id, []string{"sh", "-c", `[ ! -e /dev/fd/3 ] || exit 71; printf '%s/%s\n' "$(ulimit -Ht)" "$(ulimit -Hv)" > "$1"; printf 'ENOMEM\n' >&2; exit 37`, "private-argv-fixture", filepath.Join(dir, id)}, 37)
		if info.Shell != "/bin/sh" {
			t.Errorf("terminal displays %s, want /bin/sh", info.Shell)
		}
	}
	read := func(id string) string {
		path := filepath.Join(dir, id)
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
			b, err := os.ReadFile(path)
			if err == nil && len(b) > 0 {
				return strings.TrimSpace(string(b))
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("command %s never reported its kernel limit", id)
		return ""
	}
	if a, b := read("A"), read("B"); a != fmt.Sprintf("2/%d", addressSpace/1024) || b == a {
		t.Fatalf("kernel CPU limits A=%q B=%q", a, b)
	} else {
		t.Logf("kernel CPU seconds/address space KiB A=%s B=%s", a, b)
	}
	signalCode := 128 + int(unix.SIGXCPU)
	launch("A", []string{"/bin/sh", "-c", fmt.Sprintf("exit %d", signalCode)}, signalCode)
	launch("A", []string{"/bin/sh", "-c", "while :; do :; done"}, signalCode)

	invalidExecutable := filepath.Join(dir, "invalid-exec")
	if err := os.WriteFile(invalidExecutable, []byte("unrecognized executable format\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []resourcePolicyEdit{
		{Executable: invalidExecutable, ToolLimits: &resourceToolBudget{CPUSeconds: 2}},
		{Executable: "/bin/cat", ToolLimits: &resourceToolBudget{AddressSpaceBytes: 1}},
	} {
		if _, err := p.apply(edit); err != nil {
			t.Fatal(err)
		}
	}
	launch("A", []string{invalidExecutable}, 125)
	launch("A", []string{"/bin/cat"}, 125)
	for id, want := range expectedExits {
		var info kongproto.SessionInfo
		for end := time.Now().Add(7 * time.Second); time.Now().Before(end); {
			info, _ = srv.terms.Get(id)
			if info.Exited {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !info.Exited || info.ExitCode != want {
			t.Fatalf("terminal %s exited=%v code=%d, want %d", id, info.Exited, info.ExitCode, want)
		}
	}
	stop()

	log, err := os.ReadFile(filepath.Join(srv.cfg.StateDir, "resource-diagnostics", "protection.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, privateValue := range []string{dir, "/bin/sh", "private-argv-fixture", "while :", "invalid-exec", "ENOMEM"} {
		if strings.Contains(string(log), privateValue) {
			t.Fatalf("protection log contains %q", privateValue)
		}
	}
	var exits []resourcediag.ToolLimitExit
	for _, line := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		var record struct {
			Kind string `json:"kind"`
			resourcediag.ToolLimitExit
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Kind == "tool_limit_exit" {
			exits = append(exits, record.ToolLimitExit)
			t.Log(line)
		}
	}
	if len(exits) != 3 {
		t.Fatalf("limited tool exits=%d, log=%s", len(exits), log)
	}
	exitCodes := make(map[int]int)
	signals := make(map[int]int)
	seen := make(map[int]bool)
	for _, exit := range exits {
		if exit.SessionID != "A" || exit.PID <= 0 || seen[exit.PID] {
			t.Fatalf("misattributed exit %+v", exit)
		}
		seen[exit.PID] = true
		if cpu, as := exit.Limits.CPUSeconds, exit.Limits.AddressSpaceBytes; cpu == nil || as == nil ||
			*cpu != (resourcediag.ToolLimitPair{Soft: 2, Hard: 2}) ||
			*as != (resourcediag.ToolLimitPair{Soft: addressSpace, Hard: addressSpace}) {
			t.Fatalf("unverified limits %+v", exit)
		}
		switch {
		case exit.Signal == 0 && exit.ExitCode != nil:
			exitCodes[*exit.ExitCode]++
		case exit.Signal != 0 && exit.ExitCode == nil:
			signals[exit.Signal]++
		default:
			t.Fatalf("ambiguous exit %+v", exit)
		}
	}
	if exitCodes[37] != 1 || exitCodes[signalCode] != 1 || signals[int(unix.SIGXCPU)] != 1 {
		t.Fatalf("exit codes %v, signals %v", exitCodes, signals)
	}
}

func TestSessionResourceSettingsDisableLiveHook(t *testing.T) {
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{}, WithServerDeps(isolatedResourceDeps(t)))
	m := srv.protection.markers
	dir, err := m.AntigravityAliasDir()
	if err != nil {
		t.Fatal(err)
	}
	guard := filepath.Join(dir, "enabled")
	invoke := func(body string) {
		t.Helper()
		_, e := srv.goMethods["resource.protection.set"].handler(t.Context(), kongproto.Principal{Transport: "internal"}, json.RawMessage(body))
		if e != nil {
			t.Fatal(e)
		}
	}
	invoke(`{"limits":{"mode":"off"}}`)
	if _, err := os.Stat(guard); !os.IsNotExist(err) || m.Enabled("A") {
		t.Fatalf("live helper still enabled: %v", err)
	}
	invoke(`{"session_id":"A","limits":{"mode":"observe","memory_bytes":1024}}`)
	if _, err := os.Stat(guard); err != nil || !m.Enabled("A") || m.Enabled("B") {
		t.Fatalf("per-session override failed to re-enable only A: %v", err)
	}
}
