//go:build darwin && !ios

package resourcediag

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSessionMarkerDiscovery(t *testing.T) {
	markers := NewSessionMarkers(t.TempDir())
	t.Cleanup(markers.Close)
	a, err := markers.SessionPath("antigravity", "A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := markers.SessionPath("antigravity", "B")
	if err != nil {
		t.Fatal(err)
	}
	root := markerTestProcess(t, os.Getpid())
	procA := startMarkerTestTool(t, "{ exec {__fd}<"+quoteToolShell(a)+"; } 2>/dev/null || :")
	if err := markers.BindAntigravity("B-native", "B"); err != nil {
		t.Fatal(err)
	}
	aliasDir, err := markers.AntigravityAliasDir()
	if err != nil {
		t.Fatal(err)
	}
	var hookOut bytes.Buffer
	if err := RunAntigravityMarkerHook(aliasDir, strings.NewReader(`{"conversationId":"B-native","toolCall":{"name":"run_command","args":{"CommandLine":":"}}}`), &hookOut); err != nil {
		t.Fatal(err)
	}
	var rewrite struct {
		Overwrite map[string]string `json:"overwrite"`
	}
	if err := json.Unmarshal(hookOut.Bytes(), &rewrite); err != nil {
		t.Fatal(err)
	}
	procB := startMarkerTestTool(t, "exec 9</dev/null\n"+rewrite.Overwrite["CommandLine"])
	conflict := startMarkerTestTool(t, "exec {__a}<"+quoteToolShell(a)+"\nexec {__b}<"+quoteToolShell(b))
	unknown := startMarkerTestTool(t, ":")
	table := []Process{root, procA, procB, conflict, unknown}
	roots := map[int]Event{root.PID: {Kind: "root_start", PID: root.PID, Group: "antigravity"}}
	got := markers.Discover(table, roots)
	if len(got) != 3 || got[procA.PID].SessionID != "A" || got[procB.PID].SessionID != "B" || !got[conflict.PID].Conflict {
		t.Fatalf("ownership = %+v", got)
	}
	table[1].Started++
	if got := markers.Discover(table, roots); got[procA.PID].SessionID != "" {
		t.Fatalf("accepted stale PID identity: %+v", got)
	}
	table[1] = procA
	markers.ForgetSession("A")
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Fatalf("archived session marker still exists: %v", err)
	}
	if got := markers.Discover(table, roots); got[procA.PID].SessionID != "" || got[procB.PID].SessionID != "B" {
		t.Fatalf("archive left A attributed or removed B: %+v", got)
	}
}

func markerTestProcess(t *testing.T, pid int) Process {
	t.Helper()
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		t.Fatal(err)
	}
	return Process{PID: pid, PPID: int(info.Eproc.Ppid), Started: processStart(*info)}
}

func startMarkerTestTool(t *testing.T, script string) Process {
	t.Helper()
	cmd := exec.Command("/bin/zsh", "-fc", script+"\nprintf ready; exec /bin/sleep 20")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var ready [5]byte
	read := make(chan error, 1)
	go func() { _, err := io.ReadFull(out, ready[:]); read <- err }()
	select {
	case err := <-read:
		if err != nil || string(ready[:]) != "ready" {
			t.Fatalf("tool did not open its marker: %q %v", ready, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for tool")
	}
	return markerTestProcess(t, cmd.Process.Pid)
}

func TestSessionMarkerRecoveryAcrossRegistries(t *testing.T) {
	stateDir := t.TempDir()
	before := NewSessionMarkers(stateDir)
	t.Cleanup(before.Close)
	markerA, err := before.SessionPath("codex", "A")
	if err != nil {
		t.Fatal(err)
	}
	markerB, err := before.SessionPath("codex", "B")
	if err != nil {
		t.Fatal(err)
	}
	procA := startMarkerTestTool(t, "exec 9<"+quoteToolShell(markerA))
	procB := startMarkerTestTool(t, "exec 9<"+quoteToolShell(markerB))
	root := markerTestProcess(t, os.Getpid())
	roots := map[int]Event{root.PID: {PID: root.PID, Started: root.Started, Group: "codex"}}
	before.Discover([]Process{root, procA, procB}, roots)
	originalA := Identity{PID: procA.PID, Started: procA.Started}
	originalB := Identity{PID: procB.PID, Started: procB.Started}
	event := Exceedance{SessionID: "A", Processes: []Identity{originalA, originalB}}
	event.MarkerProofs = before.Proofs(event.SessionID, event.Processes)
	if len(event.MarkerProofs) != 1 || event.MarkerProofs[0].Process != originalA {
		t.Fatalf("persisted ownership evidence = %+v", event.MarkerProofs)
	}
	// The daemon persists the event before restart. Both tools and their open
	// files remain alive when the old registry and its directory are removed.
	saved, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	event = Exceedance{}
	if err := json.Unmarshal(saved, &event); err != nil {
		t.Fatal(err)
	}
	before.Close()
	if _, err := os.Stat(markerA); !os.IsNotExist(err) {
		t.Fatalf("old marker directory still exists: %v", err)
	}
	after := NewSessionMarkers(stateDir)
	t.Cleanup(after.Close)
	if _, err := after.SessionPath("codex", "A"); err != nil {
		t.Fatal(err)
	}
	// No registered shared provider survives. Its children can be reparented.
	discover := newRecoveryDiscovery(after.Discover, []recheckRequest{{event: event}})
	got := attributeOwnedProcesses([]Process{procA, procB}, nil, nil, discover)
	if len(got) != 1 || got[0].PID != procA.PID || got[0].SessionID != "A" || got[0].Group != "codex" || !got[0].recoveredMarker {
		t.Fatalf("recovered ownership = %+v", got)
	}
	registered := map[int]Event{procA.PID: {PID: procA.PID, Started: procA.Started, Group: "codex"}}
	gotRegistered := attributeOwnedProcesses([]Process{procA}, registered, nil, discover)
	if len(gotRegistered) != 1 || gotRegistered[0].SessionID != "" {
		t.Fatalf("shared root attributed to the recovered session: %+v", gotRegistered)
	}
	if retained := retainProcesses(SampleData{Processes: got}, true); len(retained) != 0 {
		t.Fatalf("recovery evidence retained without another native lookup: %+v", retained)
	}
	prefs := filepath.Join(stateDir, "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefs)
	if err := os.WriteFile(prefs, []byte(`{"developer":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	recorder := New(stateDir, nil, func(err error) { t.Error(err) })
	limits := Limits{Mode: ModeObserve, MemoryBytes: 1 << 30}
	event.Limits = limits
	recorder.ConfigureProtection(ProtectionOptions{Limits: func(string) Limits { return limits }})
	recorder.SetDiscovery(after.Discover)
	t.Cleanup(recorder.Start())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	owned, err := recorder.OwnedProcesses(ctx, event)
	if err != nil || len(owned) != 1 || owned[0] != originalA {
		t.Fatalf("processes available for restart cleanup = %+v, %v", owned, err)
	}
	signalled := 0
	checkSignal := func() error { signalled++; return nil }
	if err := recorder.WithOwnedIdentity("A", originalA, checkSignal); err != nil {
		t.Fatal(err)
	}
	if err := recorder.WithOwnedIdentity("A", originalB, checkSignal); err != nil || signalled != 1 {
		t.Fatalf("per-session work handle ran %d times, err %v", signalled, err)
	}
	if below, err := recorder.Recheck(ctx, event); err != nil || below {
		t.Fatalf("unproven live identity allowed session recovery: below %v, err %v", below, err)
	}

	// The same PID with another start time and another tool with the same
	// working directory both require their own matching native evidence.
	reused := procA
	reused.Started++
	falseProof := event.MarkerProofs[0]
	falseProof.Process = originalB
	event.MarkerProofs = append(event.MarkerProofs, falseProof)
	discover = newRecoveryDiscovery(after.Discover, []recheckRequest{{event: event}})
	if got := discover([]Process{reused, procB}, nil); len(got) != 0 {
		t.Fatalf("accepted unproven ownership: %+v", got)
	}
}
