//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func activationTestConfig(t *testing.T, endpoint string) Config {
	t.Helper()
	cfg := Config{StateDir: t.TempDir(), Endpoint: endpoint}
	if err := os.MkdirAll(cfg.ServerDir(), 0700); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func stageFakeHelperVersion(t *testing.T, cfg Config, tag string) {
	t.Helper()
	exe := filepath.Join(cfg.helperAppForTag(tag), "Contents", "MacOS", "kong")
	if err := os.MkdirAll(filepath.Dir(exe), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n# "+tag+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
}

func materializeTestHelper(t *testing.T, cfg Config, tag string) {
	t.Helper()
	backup, err := materializeHelperBundle(context.Background(), cfg, tag, helperActivationEnv{})
	if err != nil {
		t.Fatalf("materialize %s: %v", tag, err)
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
}

func stableHelperTag(t *testing.T, cfg Config) string {
	t.Helper()
	info, err := os.Lstat(cfg.StableHelperAppPath())
	if err != nil {
		t.Fatalf("stable helper bundle: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("stable helper %q must be a real directory, not a symlink", cfg.StableHelperAppPath())
	}
	if !info.IsDir() {
		t.Fatalf("stable helper %q is not a directory", cfg.StableHelperAppPath())
	}
	tag := helperStableTag(cfg)
	if tag == "" {
		t.Fatalf("stable helper bundle has no recorded version tag")
	}
	exeBytes, err := os.ReadFile(filepath.Join(cfg.StableHelperAppPath(), "Contents", "MacOS", "kong"))
	if err != nil {
		t.Fatalf("read stable helper exe: %v", err)
	}
	if !strings.Contains(string(exeBytes), "# "+tag+"\n") {
		t.Fatalf("stable helper exe content %q does not match recorded tag %q", string(exeBytes), tag)
	}
	return tag
}

func healthyProbe(cfg Config) func(context.Context, string) (ServerStatus, error) {
	return func(context.Context, string) (ServerStatus, error) {
		return ServerStatus{Running: true, StateDir: cfg.StateDir}, nil
	}
}

func withActivationEnv(t *testing.T, env func(Config) helperActivationEnv) {
	t.Helper()
	helperActivationEnvOverride = env
	t.Cleanup(func() { helperActivationEnvOverride = nil })
}

func TestHelperActivationKeepsEndpointsIndependent(t *testing.T) {
	cfgA := activationTestConfig(t, "unix:///tmp/krh-a.sock")
	cfgB := activationTestConfig(t, "unix:///tmp/krh-b.sock")
	stageFakeHelperVersion(t, cfgA, "tag-a")
	stageFakeHelperVersion(t, cfgB, "tag-b")
	withActivationEnv(t, func(cfg Config) helperActivationEnv {
		return helperActivationEnv{TrialTimeout: 200 * time.Millisecond}
	})

	if _, err := ensureHelperActivated(context.Background(), cfgA, "tag-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHelperActivated(context.Background(), cfgB, "tag-b"); err != nil {
		t.Fatal(err)
	}
	if got := stableHelperTag(t, cfgA); got != "tag-a" {
		t.Fatalf("endpoint A materialized %s", got)
	}
	if got := stableHelperTag(t, cfgB); got != "tag-b" {
		t.Fatalf("endpoint B materialized %s", got)
	}
	stA, err := readHelperActivation(cfgA.HelperActivationPath())
	if err != nil || stA.Active != "tag-a" {
		t.Fatalf("endpoint A state = %+v, %v", stA, err)
	}
	stB, err := readHelperActivation(cfgB.HelperActivationPath())
	if err != nil || stB.Active != "tag-b" {
		t.Fatalf("endpoint B state = %+v, %v", stB, err)
	}
}

func TestHelperActivationCommitsHealthyCandidate(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-commit.sock")
	stageFakeHelperVersion(t, cfg, "v1")
	stageFakeHelperVersion(t, cfg, "v2")
	materializeTestHelper(t, cfg, "v1")
	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1"}); err != nil {
		t.Fatal(err)
	}
	var trialJob launchdJob
	var refreshed []string
	withActivationEnv(t, func(c Config) helperActivationEnv {
		return helperActivationEnv{
			Probe:         healthyProbe(c),
			NativeHealthy: func(context.Context, Config, string) error { return nil },
			StartTrial: func(_ context.Context, job launchdJob) (func(), error) {
				trialJob = job
				return func() {}, nil
			},
			RefreshBundle: func(_ context.Context, appPath string) {
				refreshed = append(refreshed, appPath)
			},
			TrialTimeout: time.Second,
		}
	})

	if _, err := ensureHelperActivated(context.Background(), cfg, "v2"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(trialJob.Label, helperTrialLabelSuffix) {
		t.Fatalf("trial job label = %q", trialJob.Label)
	}
	wantExe := filepath.Join(cfg.StableHelperAppPath(), "Contents", "MacOS", "kong")
	if trialJob.ProgramArguments[0] != wantExe {
		t.Fatalf("trial executed %q, want fixed stable path %q", trialJob.ProgramArguments[0], wantExe)
	}
	if strings.Contains(trialJob.ProgramArguments[0], "/Versions/") {
		t.Fatalf("trial must not execute from Versions/: %q", trialJob.ProgramArguments[0])
	}
	if len(refreshed) != 1 || refreshed[0] != cfg.StableHelperAppPath() {
		t.Fatalf("RefreshBundle calls = %v, want [%s]", refreshed, cfg.StableHelperAppPath())
	}
	if got := stableHelperTag(t, cfg); got != "v2" {
		t.Fatalf("stable helper has %s, want v2", got)
	}
	st, err := readHelperActivation(cfg.HelperActivationPath())
	if err != nil {
		t.Fatal(err)
	}
	if st.Active != "v2" || st.Previous != "v1" || st.Pending != "" {
		t.Fatalf("activation state = %+v", st)
	}
	entries, err := os.ReadDir(cfg.ServerDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), helperBackupDirPrefix) {
			t.Fatalf("stale backup dir left after commit: %s", ent.Name())
		}
	}
}

func TestHelperActivationRollsBackUnhealthyCandidate(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-rollback.sock")
	stageFakeHelperVersion(t, cfg, "v1")
	stageFakeHelperVersion(t, cfg, "v2")
	materializeTestHelper(t, cfg, "v1")
	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1"}); err != nil {
		t.Fatal(err)
	}
	stopped := false
	var refreshed []string
	withActivationEnv(t, func(Config) helperActivationEnv {
		return helperActivationEnv{
			Probe: func(context.Context, string) (ServerStatus, error) {
				return ServerStatus{}, errors.New("connection refused")
			},
			NativeHealthy: func(context.Context, Config, string) error { return nil },
			StartTrial: func(context.Context, launchdJob) (func(), error) {
				return func() { stopped = true }, nil
			},
			RefreshBundle: func(_ context.Context, appPath string) {
				refreshed = append(refreshed, appPath)
			},
			TrialTimeout: 120 * time.Millisecond,
		}
	})

	_, err := ensureHelperActivated(context.Background(), cfg, "v2")
	if err == nil || !strings.Contains(err.Error(), "rolled back to v1") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if !stopped {
		t.Fatal("trial process was not stopped")
	}
	if got := stableHelperTag(t, cfg); got != "v1" {
		t.Fatalf("stable helper has %s, want v1", got)
	}
	if len(refreshed) != 2 || refreshed[0] != cfg.StableHelperAppPath() || refreshed[1] != cfg.StableHelperAppPath() {
		t.Fatalf("expected LaunchServices refresh on swap and rollback, got %v", refreshed)
	}
	st, rErr := readHelperActivation(cfg.HelperActivationPath())
	if rErr != nil {
		t.Fatal(rErr)
	}
	if st.Active != "v1" || st.Pending != "" || st.Previous != "" {
		t.Fatalf("activation state after rollback = %+v", st)
	}
}

func TestHelperActivationMigratesLegacySymlinkToRealBundle(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-migrate.sock")
	stageFakeHelperVersion(t, cfg, "v1")
	stageFakeHelperVersion(t, cfg, "v2")
	if err := os.Symlink(cfg.helperAppForTag("v1"), cfg.StableHelperAppPath()); err != nil {
		t.Fatal(err)
	}
	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1"}); err != nil {
		t.Fatal(err)
	}
	withActivationEnv(t, func(c Config) helperActivationEnv {
		return helperActivationEnv{
			Probe:         healthyProbe(c),
			NativeHealthy: func(context.Context, Config, string) error { return nil },
			StartTrial:    func(context.Context, launchdJob) (func(), error) { return func() {}, nil },
			TrialTimeout:  200 * time.Millisecond,
		}
	})

	// Same-version restart must still migrate the legacy symlink into a real
	// directory so execve no longer resolves into Versions/v1.
	if _, err := ensureHelperActivated(context.Background(), cfg, "v1"); err != nil {
		t.Fatalf("migrate same version: %v", err)
	}
	if got := stableHelperTag(t, cfg); got != "v1" {
		t.Fatalf("stable helper after same-version migration = %s, want v1", got)
	}

	// Upgrading from a legacy symlink directly to a new version must also
	// materialize the real bundle and preserve rollback capability.
	if err := os.RemoveAll(cfg.StableHelperAppPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cfg.helperAppForTag("v1"), cfg.StableHelperAppPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHelperActivated(context.Background(), cfg, "v2"); err != nil {
		t.Fatalf("migrate during upgrade: %v", err)
	}
	if got := stableHelperTag(t, cfg); got != "v2" {
		t.Fatalf("stable helper after upgrade migration = %s, want v2", got)
	}
}

func TestHelperActivationRecoversInterruptedPending(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-recover.sock")
	stageFakeHelperVersion(t, cfg, "v1")
	stageFakeHelperVersion(t, cfg, "v2")
	// Simulate a process that died after swapping the candidate bundle in but
	// before committing the state.
	materializeTestHelper(t, cfg, "v2")
	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1", Pending: "v2"}); err != nil {
		t.Fatal(err)
	}
	withActivationEnv(t, func(Config) helperActivationEnv { return helperActivationEnv{} })

	if _, err := ensureHelperActivated(context.Background(), cfg, "v1"); err != nil {
		t.Fatal(err)
	}
	if got := stableHelperTag(t, cfg); got != "v1" {
		t.Fatalf("stable helper has %s, want v1", got)
	}
	st, err := readHelperActivation(cfg.HelperActivationPath())
	if err != nil {
		t.Fatal(err)
	}
	if st.Active != "v1" || st.Pending != "" {
		t.Fatalf("activation state = %+v", st)
	}
}

func TestHelperVersionGCKeepsReferencedVersions(t *testing.T) {
	stateDir := t.TempDir()
	cfgA := Config{StateDir: stateDir, Endpoint: "unix:///tmp/krh-gc-a.sock"}
	cfgB := Config{StateDir: stateDir, Endpoint: "unix:///tmp/krh-gc-b.sock"}
	for _, cfg := range []Config{cfgA, cfgB} {
		if err := os.MkdirAll(cfg.ServerDir(), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tag := range []string{"keep-active", "keep-previous", "collect-me"} {
		stageFakeHelperVersion(t, cfgA, tag)
		manifest := filepath.Join(cfgA.HelperVersionsDir(), tag, "runtime-manifest.json")
		if err := os.WriteFile(manifest, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-30 * 24 * time.Hour)
		if err := os.Chtimes(manifest, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeHelperActivation(cfgA.HelperActivationPath(), helperActivationState{Active: "keep-active"}); err != nil {
		t.Fatal(err)
	}
	if err := writeHelperActivation(cfgB.HelperActivationPath(), helperActivationState{Active: "other", Previous: "keep-previous"}); err != nil {
		t.Fatal(err)
	}

	removed := gcHelperVersions(context.Background(), stateDir, time.Now())
	if len(removed) != 1 || removed[0] != "collect-me" {
		t.Fatalf("removed = %v, want [collect-me]", removed)
	}
	for _, tag := range []string{"keep-active", "keep-previous"} {
		if _, err := os.Stat(filepath.Join(cfgA.HelperVersionsDir(), tag)); err != nil {
			t.Fatalf("referenced version %s was removed: %v", tag, err)
		}
	}
	if _, err := os.Stat(filepath.Join(cfgA.HelperVersionsDir(), "collect-me")); !os.IsNotExist(err) {
		t.Fatalf("unreferenced version survived: %v", err)
	}
}

func TestHelperVersionGCKeepsCurrentSymlinkTarget(t *testing.T) {
	stateDir := t.TempDir()
	cfg := Config{StateDir: stateDir, Endpoint: "unix:///tmp/krh-gc-current.sock"}
	if err := os.MkdirAll(cfg.ServerDir(), 0700); err != nil {
		t.Fatal(err)
	}
	const keep = "keep-current-9f3a"
	const stale = "stale-current-4c1d"
	for _, tag := range []string{keep, stale} {
		stageFakeHelperVersion(t, cfg, tag)
		manifest := filepath.Join(cfg.HelperVersionsDir(), tag, "runtime-manifest.json")
		if err := os.WriteFile(manifest, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-30 * 24 * time.Hour)
		if err := os.Chtimes(manifest, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := publishCurrentHelper(cfg.HelperVersionsDir(), keep); err != nil {
		t.Fatal(err)
	}
	removed := gcHelperVersions(context.Background(), stateDir, time.Now())
	if len(removed) != 1 || removed[0] != stale {
		t.Fatalf("removed = %v, want [%s]", removed, stale)
	}
	if _, err := os.Stat(filepath.Join(cfg.HelperVersionsDir(), keep)); err != nil {
		t.Fatalf("the Current symlink target was removed: %v", err)
	}
}

func TestServerStopRefusesWhileDesktopShared(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	srv, err := NewServer(Config{StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	srv.remoteHost = env.mgr

	subj := env.localUI(env.mgr)
	res := mustStart(t, env.mgr, subj, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, subj)); err != nil {
		t.Fatal(err)
	}
	if apiErr := srv.stopBlockedLocked(false); apiErr == nil || apiErr.Code != ErrCodeConflict {
		t.Fatalf("stop guard = %+v, want conflict", apiErr)
	}
	if apiErr := srv.stopBlockedLocked(true); apiErr != nil {
		t.Fatalf("forced stop guard = %+v", apiErr)
	}
}

// TestHelperActivationRollsBackWhenNativeBackendMissing covers the failure the
// status call cannot see: remotehost.status still answers after the backend falls
// back to unsupported, so the trial must be failed on the missing feature and
// the previous version has to come back up.
func TestHelperActivationRollsBackWhenNativeBackendMissing(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-native-rollback.sock")
	stageFakeHelperVersion(t, cfg, "v1")
	stageFakeHelperVersion(t, cfg, "v2")
	materializeTestHelper(t, cfg, "v1")
	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1"}); err != nil {
		t.Fatal(err)
	}
	var restarted string
	withActivationEnv(t, func(c Config) helperActivationEnv {
		return helperActivationEnv{
			Probe: healthyProbe(c),
			NativeHealthy: func(_ context.Context, _ Config, tag string) error {
				if tag == "v2" {
					return errors.New("trial helper did not load the native desktop backend")
				}
				return nil
			},
			StartTrial: func(context.Context, launchdJob) (func(), error) {
				return func() {}, nil
			},
			Restart: func(_ context.Context, _ Config, tag string) error {
				restarted = tag
				return nil
			},
			TrialTimeout: 200 * time.Millisecond,
		}
	})

	_, err := ensureHelperActivated(context.Background(), cfg, "v2")
	if err == nil || !strings.Contains(err.Error(), "rolled back to v1") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if restarted != "v1" {
		t.Fatalf("previous version was not restarted: %q", restarted)
	}
	if got := stableHelperTag(t, cfg); got != "v1" {
		t.Fatalf("stable helper has %s, want v1", got)
	}
	st, rErr := readHelperActivation(cfg.HelperActivationPath())
	if rErr != nil {
		t.Fatal(rErr)
	}
	if st.Active != "v1" || st.Pending != "" || st.Previous != "" {
		t.Fatalf("activation state after rollback = %+v", st)
	}
}

func TestRemoteHostNativeExpectedFollowsShippedLibrary(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-native-expected.sock")
	if remoteHostNativeExpected(cfg, "v1") {
		t.Fatal("a candidate without libRemotehost.dylib must not require the native backend")
	}
	dylib := filepath.Join(cfg.helperAppForTag("v2"), "Contents", "Frameworks", "libRemotehost.dylib")
	if err := os.MkdirAll(filepath.Dir(dylib), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dylib, []byte("not a real library"), 0600); err != nil {
		t.Fatal(err)
	}
	if !remoteHostNativeExpected(cfg, "v2") {
		t.Fatal("a candidate shipping libRemotehost.dylib must require the native backend")
	}
}

func TestTrialHelperJobPinsStableBundleLibraries(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-trial-env.sock")
	cfg.OwnerBundleID = "app.kong.beta"
	stageFakeHelperVersion(t, cfg, "v2")
	frameworks := filepath.Join(cfg.helperAppForTag("v2"), "Contents", "Frameworks")
	if err := os.MkdirAll(frameworks, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(frameworks, "libRemotehost.dylib"), []byte("remotehost stub"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(frameworks, "libApplecloud.dylib"), []byte("applecloud stub"), 0600); err != nil {
		t.Fatal(err)
	}
	materializeTestHelper(t, cfg, "v2")

	job := trialHelperJob(cfg)
	if !strings.HasSuffix(job.Label, helperTrialLabelSuffix) {
		t.Fatalf("trial label = %q", job.Label)
	}
	stableFrameworks := filepath.Join(cfg.StableHelperAppPath(), "Contents", "Frameworks")
	wantRemotehost := filepath.Join(stableFrameworks, "libRemotehost.dylib")
	if resolved, err := filepath.EvalSymlinks(wantRemotehost); err == nil {
		wantRemotehost = resolved
	}
	if got := job.EnvironmentVariables["MYGO_NATIVE_REMOTEHOST"]; got != wantRemotehost {
		t.Fatalf("MYGO_NATIVE_REMOTEHOST = %q, want %q", got, wantRemotehost)
	}
	wantApplecloud := filepath.Join(stableFrameworks, "libApplecloud.dylib")
	if resolved, err := filepath.EvalSymlinks(wantApplecloud); err == nil {
		wantApplecloud = resolved
	}
	if got := job.EnvironmentVariables["MYGO_NATIVE_APPLECLOUD"]; got != wantApplecloud {
		t.Fatalf("MYGO_NATIVE_APPLECLOUD = %q, want %q", got, wantApplecloud)
	}
	if got := job.EnvironmentVariables[EnvServerAppPath]; got != cfg.StableHelperAppPath() {
		t.Fatalf("%s = %q, want %q", EnvServerAppPath, got, cfg.StableHelperAppPath())
	}
	if job.EnvironmentVariables[EnvStateDir] != cfg.StateDir {
		t.Fatalf("%s = %q", EnvStateDir, job.EnvironmentVariables[EnvStateDir])
	}
	wantExe := filepath.Join(cfg.StableHelperAppPath(), "Contents", "MacOS", "kong")
	if job.ProgramArguments[0] != wantExe {
		t.Fatalf("trial runs %q, want %q", job.ProgramArguments[0], wantExe)
	}
	if len(job.AssociatedBundleIdentifiers) != 1 || job.AssociatedBundleIdentifiers[0] != "app.kong.beta" {
		t.Fatalf("trial agent bundle association = %v, want [app.kong.beta]", job.AssociatedBundleIdentifiers)
	}
}

func TestMaterializeHelperBundlePreservesCodeSignatureAcrossSwap(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS codesign verification")
	}
	cfg := activationTestConfig(t, "unix:///tmp/krh-sig.sock")
	running, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binData, err := os.ReadFile(running)
	if err != nil {
		t.Fatal(err)
	}
	buildSignedVersion := func(tag string) string {
		app := cfg.helperAppForTag(tag)
		contents := filepath.Join(app, "Contents")
		if err := writeFileAtomic(filepath.Join(contents, "MacOS", "kong"), binData, 0755); err != nil {
			t.Fatal(err)
		}
		if err := writeFileAtomic(filepath.Join(contents, "Info.plist"), []byte(helperAppInfoPlist), 0644); err != nil {
			t.Fatal(err)
		}
		if err := writeFileAtomic(filepath.Join(contents, "Resources", "tag.txt"), []byte(tag), 0644); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{filepath.Join(contents, "MacOS", "kong"), app} {
			if out, err := exec.Command("/usr/bin/codesign", "--force", "--identifier", ServerBundleID, "--sign", "-", target).CombinedOutput(); err != nil {
				t.Fatalf("sign %s: %v: %s", tag, err, out)
			}
		}
		return helperCDHash(t, app)
	}
	hashV1 := buildSignedVersion("v1")
	hashV2 := buildSignedVersion("v2")

	b1, err := materializeHelperBundle(context.Background(), cfg, "v1", helperActivationEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if b1 != "" {
		t.Fatalf("first materialization should have no backup, got %q", b1)
	}
	if got := helperCDHash(t, cfg.StableHelperAppPath()); got != hashV1 {
		t.Fatalf("v1 CDHash = %s, want %s", got, hashV1)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", cfg.StableHelperAppPath()).CombinedOutput(); err != nil {
		t.Fatalf("verify v1: %v: %s", err, out)
	}

	b2, err := materializeHelperBundle(context.Background(), cfg, "v2", helperActivationEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if b2 == "" {
		t.Fatal("swap materialization must return backup of previous real bundle")
	}
	if got := helperCDHash(t, cfg.StableHelperAppPath()); got != hashV2 {
		t.Fatalf("v2 CDHash = %s, want %s", got, hashV2)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", cfg.StableHelperAppPath()).CombinedOutput(); err != nil {
		t.Fatalf("verify v2: %v: %s", err, out)
	}

	// Atomic rollback swap back to v1 must restore v1's exact signature.
	if err := restoreHelperBundle(context.Background(), cfg, "v1", b2, helperActivationEnv{}); err != nil {
		t.Fatal(err)
	}
	if got := helperCDHash(t, cfg.StableHelperAppPath()); got != hashV1 {
		t.Fatalf("restored v1 CDHash = %s, want %s", got, hashV1)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", cfg.StableHelperAppPath()).CombinedOutput(); err != nil {
		t.Fatalf("verify restored v1: %v: %s", err, out)
	}
}

func TestActivatedHelperExeOnlyReturnsACommittedVersion(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-fallback.sock")
	if got := activatedHelperExe(cfg); got != "" {
		t.Fatalf("activation record absent, got %q", got)
	}

	stageFakeHelperVersion(t, cfg, "v1")
	materializeTestHelper(t, cfg, "v1")
	if got := activatedHelperExe(cfg); got != "" {
		t.Fatalf("staged but not activated, got %q", got)
	}

	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1"}); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cfg.StableHelperAppPath(), "Contents", "MacOS", "kong")
	if got := activatedHelperExe(cfg); got != want {
		t.Fatalf("activated helper = %q, want %q", got, want)
	}

	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "gone"}); err != nil {
		t.Fatal(err)
	}
	if got := activatedHelperExe(cfg); got != want {
		t.Fatalf("the stable bundle still serves, got %q", got)
	}
	if _, err := materializeHelperBundle(context.Background(), cfg, "", helperActivationEnv{}); err != nil {
		t.Fatal(err)
	}
	if got := activatedHelperExe(cfg); got != "" {
		t.Fatalf("no stable bundle, got %q", got)
	}
}

// TestPrepareHelperActivationLeavesPendingUntilPermanentHealthy covers §18.7:
// the trial can pass while the permanent KeepAlive instance fails, and in that
// case Active must never move to the candidate.
func TestPrepareHelperActivationLeavesPendingUntilPermanentHealthy(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-pending.sock")
	stageFakeHelperVersion(t, cfg, "v1")
	stageFakeHelperVersion(t, cfg, "v2")
	materializeTestHelper(t, cfg, "v1")
	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1"}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	withActivationEnv(t, func(c Config) helperActivationEnv {
		return helperActivationEnv{
			Probe: healthyProbe(c),
			NativeHealthy: func(_ context.Context, _ Config, tag string) error {
				if tag != "v2" {
					return nil
				}
				calls++
				if calls > 1 {
					return errors.New("permanent helper did not load the native desktop backend")
				}
				return nil
			},
			StartTrial: func(context.Context, launchdJob) (func(), error) {
				return func() {}, nil
			},
			Restart:      func(context.Context, Config, string) error { return nil },
			TrialTimeout: 200 * time.Millisecond,
		}
	})

	plan, err := prepareHelperActivation(context.Background(), cfg, "v2")
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	state, _ := readHelperActivation(cfg.HelperActivationPath())
	if state.Active != "v1" || state.Pending != "v2" {
		t.Fatalf("prepare must keep Active and set Pending: %+v", state)
	}
	healthErr := plan.Verify(context.Background())
	if healthErr == nil {
		t.Fatal("expected the permanent instance to fail its health check")
	}
	if err := plan.Rollback(healthErr); err == nil {
		t.Fatal("rollback must report the failure")
	}
	state, _ = readHelperActivation(cfg.HelperActivationPath())
	if state.Active != "v1" || state.Pending != "" {
		t.Fatalf("rollback must restore the previous version: %+v", state)
	}
	if got := stableHelperTag(t, cfg); got != "v1" {
		t.Fatalf("stable bundle = %s, want v1", got)
	}
}

func TestPrepareHelperActivationCommitsAfterPermanentHealth(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-commit2.sock")
	stageFakeHelperVersion(t, cfg, "v1")
	stageFakeHelperVersion(t, cfg, "v2")
	materializeTestHelper(t, cfg, "v1")
	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1"}); err != nil {
		t.Fatal(err)
	}
	withActivationEnv(t, func(c Config) helperActivationEnv {
		return helperActivationEnv{
			Probe:         healthyProbe(c),
			NativeHealthy: func(context.Context, Config, string) error { return nil },
			StartTrial:    func(context.Context, launchdJob) (func(), error) { return func() {}, nil },
			Restart:       func(context.Context, Config, string) error { return nil },
			TrialTimeout:  200 * time.Millisecond,
		}
	})
	plan, err := prepareHelperActivation(context.Background(), cfg, "v2")
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := plan.Commit(); err != nil {
		t.Fatal(err)
	}
	state, _ := readHelperActivation(cfg.HelperActivationPath())
	if state.Active != "v2" || state.Previous != "v1" || state.Pending != "" {
		t.Fatalf("commit state = %+v", state)
	}
	if got := stableHelperTag(t, cfg); got != "v2" {
		t.Fatalf("stable bundle = %s, want v2", got)
	}
}

func TestRecoverPendingHelperCommitsHealthyPending(t *testing.T) {
	cfg := activationTestConfig(t, "unix:///tmp/krh-recover.sock")
	stageFakeHelperVersion(t, cfg, "v1")
	stageFakeHelperVersion(t, cfg, "v2")
	materializeTestHelper(t, cfg, "v2")
	if err := writeHelperActivation(cfg.HelperActivationPath(), helperActivationState{Active: "v1", Pending: "v2"}); err != nil {
		t.Fatal(err)
	}
	withActivationEnv(t, func(c Config) helperActivationEnv {
		return helperActivationEnv{
			Probe:         healthyProbe(c),
			NativeHealthy: func(context.Context, Config, string) error { return nil },
		}
	})
	state, err := readHelperActivation(cfg.HelperActivationPath())
	if err != nil {
		t.Fatal(err)
	}
	recoverPendingHelper(context.Background(), cfg, &state)
	if state.Active != "v2" || state.Previous != "v1" || state.Pending != "" {
		t.Fatalf("a healthy pending version should be committed: %+v", state)
	}
	if got := stableHelperTag(t, cfg); got != "v2" {
		t.Fatalf("stable bundle = %s, want v2", got)
	}
}

func TestStopDetachedHelperAndWaitWaitsForExitBeforeReturning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix signal test")
	}
	cfg := activationTestConfig(t, "unix:///tmp/krh-wait-exit.sock")
	// Spawn a short-lived child process that sleeps until SIGTERM.
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep child: %v", err)
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})

	recBytes, err := json.Marshal(RuntimeRecord{PID: pid, Endpoint: cfg.Endpoint})
	if err != nil {
		t.Fatalf("marshal runtime record: %v", err)
	}
	if err := writeFileAtomic(cfg.RuntimePath(), recBytes, 0600); err != nil {
		t.Fatalf("write runtime record: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stopDetachedHelperAndWait(ctx, cfg)
	if processAlive(pid) {
		t.Fatalf("expected pid %d to have exited before stopDetachedHelperAndWait returned", pid)
	}
}

func TestParseLaunchdPrintPID(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin launchctl output parser")
	}
	sample := `gui/501/app.kong.server.abc.trial = {
	active count = 1
	path = /tmp/job.plist
	state = running
	pid = 61339
	last exit code = (never exited)
}`
	if got := parseLaunchdPrintPID(sample); got != 61339 {
		t.Fatalf("parseLaunchdPrintPID = %d, want 61339", got)
	}
	if got := parseLaunchdPrintPID("state = not running\n"); got != 0 {
		t.Fatalf("parseLaunchdPrintPID(no pid) = %d, want 0", got)
	}
}

func TestWaitSocketGoneCleansDeadUnixSocketAndRejectsLiveListener(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}
	dir, err := os.MkdirTemp("/tmp", "kong-sock-*")
	if err != nil {
		t.Fatalf("mkdir sock temp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	// 1. Dead Unix socket left behind by an ungraceful exit (no live listener)
	// must be detected as dead, unlinked, and treated as gone without a 5s timeout.
	deadSock := filepath.Join(dir, "dead.sock")
	deadLn, err := net.Listen("unix", deadSock)
	if err != nil {
		t.Fatalf("listen dead sock: %v", err)
	}
	deadLn.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = deadLn.Close()

	start := time.Now()
	if err := waitSocketGone(context.Background(), deadSock); err != nil {
		t.Fatalf("waitSocketGone(dead sock) = %v, want nil", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("waitSocketGone(dead sock) took %v, expected immediate cleanup", time.Since(start))
	}
	if _, err := os.Lstat(deadSock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected dead socket to be unlinked, lstat err = %v", err)
	}

	// 2. Live Unix listener must NOT be unlinked and must cause waitSocketGone to fail.
	liveSock := filepath.Join(dir, "live.sock")
	liveLn, err := net.Listen("unix", liveSock)
	if err != nil {
		t.Fatalf("listen live sock: %v", err)
	}
	defer liveLn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := waitSocketGone(ctx, liveSock); err == nil {
		t.Fatal("waitSocketGone(live sock) = nil, want error while listener is active")
	}
	if _, err := os.Lstat(liveSock); err != nil {
		t.Fatalf("live socket was unexpectedly removed: %v", err)
	}
}

func TestServerRunCleansSocketOnImmediateSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix signal test")
	}
	dir, err := os.MkdirTemp("/tmp", "kong-sig-*")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "s.sock")
	srv, err := NewServer(Config{
		StateDir:   dir,
		SocketPath: sockPath,
		Endpoint:   "unix://" + sockPath,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- srv.Run(context.Background())
	}()

	// Poll until /api/status first answers, mirroring awaitTrialHealthy, then
	// immediately deliver SIGTERM.
	deadline := time.Now().Add(5 * time.Second)
	for {
		pCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		st, pErr := ProbeStatus(pCtx, sockPath)
		cancel()
		if pErr == nil && st.Running {
			break
		}
		if time.Now().After(deadline) {
			srv.Shutdown()
			t.Fatalf("server did not answer /api/status in time (last err=%v)", pErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}

	select {
	case err := <-runErrCh:
		if err != nil {
			t.Fatalf("srv.Run returned %v after SIGTERM, want nil", err)
		}
	case <-time.After(5 * time.Second):
		srv.Shutdown()
		t.Fatal("timed out waiting for srv.Run to exit on SIGTERM")
	}

	if _, err := os.Lstat(sockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be removed on SIGTERM shutdown, lstat err = %v", sockPath, err)
	}
}
