//go:build !ios && !android

package agentsvc

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// fakeBrew answers `brew info` from a list that only `brew update` brings up to
// date, as the real one does, and logs every call.
func fakeBrew(t *testing.T, config string) (bin, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir := t.TempDir()
	bin, log = filepath.Join(dir, "brew"), filepath.Join(dir, "log")
	list := filepath.Join(dir, "list")
	if err := os.WriteFile(list, []byte("0.177.4"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$1\" >> '" + log + "'\ncase \"$1\" in\n" +
		"config) echo '" + config + "' ;;\n" +
		"update) printf 0.179.0 > '" + list + "' ;;\n" +
		"info) printf '{\"casks\":[{\"version\":\"%s\"}]}' \"$(cat '" + list + "')\" ;;\nesac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func TestHomebrewVersionComesFromAFreshList(t *testing.T) {
	bin, log := fakeBrew(t, "HOMEBREW_PREFIX: /opt/homebrew")
	s := &Service{}
	for range 2 {
		ver, err := s.queryHomebrewLatestVersion(t.Context(), bin, "codex", true, os.Environ())
		if err != nil || ver != "0.179.0" {
			t.Fatalf("version = %q, %v; want 0.179.0", ver, err)
		}
	}
	calls, _ := os.ReadFile(log)
	if n := strings.Count(string(calls), "update"); n != 1 {
		t.Fatalf("brew update ran %d times, want once for both lookups", n)
	}
}

func TestHomebrewOptOutIsRespected(t *testing.T) {
	bin, log := fakeBrew(t, "HOMEBREW_NO_AUTO_UPDATE: set")
	ver, err := (&Service{}).queryHomebrewLatestVersion(t.Context(), bin, "codex", true, os.Environ())
	if err != nil || ver != "0.177.4" {
		t.Fatalf("version = %q, %v; want the list as it is", ver, err)
	}
	if calls, _ := os.ReadFile(log); strings.Contains(string(calls), "update") {
		t.Fatal("brew update ran although the user turned it off")
	}
}

func TestAutomaticUpdateGivesUpOnABrokenVersion(t *testing.T) {
	st := agentproto.ProviderBinaryState{
		Installed: true, UpdateAvailable: true, CanUpdate: true, LatestVersion: "2.0.0",
		Config: agentproto.ProviderBinaryConfig{UpdatePolicy: agentproto.BinaryUpdatePolicyAuto},
	}
	var op BinaryOpTracker
	for run := range maxAutoUpdateRuns {
		if !AutoUpdateWanted(st, &op) {
			t.Fatalf("gave up before run %d", run+1)
		}
		id := op.Begin(agentproto.BinaryPhaseUpdating, "2.0.0", "", 0, nil)
		op.FinishErr(id, BinaryOpErrSpec{Err: os.ErrPermission, ErrKind: "update_command_failed"})
		op.BeginSync(agentproto.BinaryPhaseChecking, "")
		op.CompleteCheck()
	}
	if AutoUpdateWanted(st, &op) {
		t.Fatal("a version that failed twice is tried again")
	}
	st.LatestVersion = "2.0.1"
	if !AutoUpdateWanted(st, &op) {
		t.Fatal("the next version is not tried")
	}

	op = BinaryOpTracker{}
	st.LatestVersion = "2.0.0"
	id := op.Begin(agentproto.BinaryPhaseUpdating, "2.0.0", "", 0, nil)
	if _, err := op.Cancel(id, ""); err != nil {
		t.Fatal(err)
	}
	if AutoUpdateWanted(st, &op) {
		t.Fatal("an update the user cancelled starts again by itself")
	}

	// A failed lookup says nothing about the version.
	op = BinaryOpTracker{}
	for range maxAutoUpdateRuns {
		op.BeginSync(agentproto.BinaryPhaseChecking, "")
		op.Fail("check_failed", "offline")
	}
	if !AutoUpdateWanted(st, &op) {
		t.Fatal("failed checks count as failed updates")
	}
}

// binaryWatcher is an agent that counts how often it hears of its binary.
type binaryWatcher struct {
	ProviderDriver
	heard int
}

func (*binaryWatcher) Name() string                { return agentproto.EngineClaude }
func (*binaryWatcher) Close() error                { return nil }
func (*binaryWatcher) OnExternalCLIBinaryChanged() {}
func (w *binaryWatcher) OnExternalCLIBinaryStateChanged(agentproto.ProviderBinaryState) {
	w.heard++
}

// An agent that hears of its binary starts it to read the account, which a
// setting is no reason for.
func TestUpdateSettingDoesNotWakeTheAgents(t *testing.T) {
	t.Setenv("KONG_DISABLE_AUTO_UPDATE_CHECK", "1")
	shown := 0
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true, OnExternalCLIBinaryStateChanged: func(agentproto.ProviderBinaryState) { shown++ }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	watcher := &binaryWatcher{}
	svc.RegisterDriver(watcher)
	svc.ConfigureCLIUpdatePolicy(t.Context(), agentproto.BinaryUpdatePolicyManual, 2)
	if shown == 0 || watcher.heard != 0 {
		t.Fatalf("clients saw %d states and the agent heard %d, want some and none", shown, watcher.heard)
	}
}

func TestOneUpdateSettingForEveryAgent(t *testing.T) {
	t.Setenv("KONG_DISABLE_AUTO_UPDATE_CHECK", "1")
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	svc.ConfigureCLIUpdatePolicy(ctx, agentproto.BinaryUpdatePolicyManual, 2)
	// Picking a binary for one agent, with an old setting in the request, must
	// not change the setting for it or for the others.
	if _, err := svc.ProviderBinaryConfigure(ctx, agentproto.EngineClaude, agentproto.ProviderBinaryConfig{UpdatePolicy: agentproto.BinaryUpdatePolicyAuto}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProviderBinaryConfigure(ctx, agentproto.EngineCodex, agentproto.ProviderBinaryConfig{UpdatePolicy: agentproto.BinaryUpdatePolicyAuto}); err != nil {
		t.Fatal(err)
	}
	states := svc.ExternalCLIRuntimesStatus(ctx)
	states[agentproto.EngineCodex] = svc.ManagedProviderBinaryStatus(ctx)
	for drv, st := range states {
		if st.Config.UpdatePolicy != agentproto.BinaryUpdatePolicyManual || st.Config.CheckIntervalHours != 2 {
			t.Errorf("%s follows %q every %v h, want manual every 2 h", drv, st.Config.UpdatePolicy, st.Config.CheckIntervalHours)
		}
	}
}

func TestACheckForgetsTheOperationBeforeIt(t *testing.T) {
	var op BinaryOpTracker
	op.FinishSuccess(op.Begin(agentproto.BinaryPhaseUpdating, "2.0.0", "", 0, nil), 0)
	op.BeginSync(agentproto.BinaryPhaseChecking, "")
	op.Fail("check_failed", "offline")
	if op.OperationID != "" || op.TargetVersion != "" || !op.MayAutoUpdate("2.0.0") {
		t.Fatalf("a failed check looks like a failed update: %+v", op)
	}
}
