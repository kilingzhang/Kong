//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	helperActivationFileName = "helper-activation.json"
	helperBundleTagFileName  = ".helper-bundle-tag"
	helperBackupDirPrefix    = ".kong-server-next-"
	helperTrialLabelSuffix   = ".trial"
	helperVersionKeepWindow  = 7 * 24 * time.Hour
)

// helperActivationState is the per-endpoint record of which immutable helper
// version is live, which one it replaced, and whether a candidate was being
// tried when the process last stopped.
type helperActivationState struct {
	Active   string `json:"active,omitempty"`
	Previous string `json:"previous,omitempty"`
	Pending  string `json:"pending,omitempty"`
	// Endpoint keeps the identity that owns this activation record. Runtime
	// records are removed after a crash or stop, but the stable helper path
	// and its TCC/Local Network grants must keep the same endpoint across restarts.
	Endpoint string `json:"endpoint,omitempty"`
}

// StableHelperAppPath is the per-endpoint real Kong Server.app directory that
// macOS Local Network Privacy and TCC anchor on. It must remain a real
// directory at the same resolved path across upgrades; symlinks resolve to
// version-hashed targets on execve and trigger a fresh Local Network prompt on
// every server update.
func (c Config) StableHelperAppPath() string {
	return filepath.Join(c.ServerDir(), serverHelperAppName)
}

func (c Config) HelperActivationPath() string {
	return filepath.Join(c.ServerDir(), helperActivationFileName)
}

func (c Config) helperBundleTagPath() string {
	return filepath.Join(c.ServerDir(), helperBundleTagFileName)
}

func (c Config) helperAppForTag(tag string) string {
	return filepath.Join(c.HelperVersionsDir(), tag, serverHelperAppName)
}

// activatedHelperExe is the executable of the version this endpoint last
// committed, or "" when nothing usable was ever activated. It is the fallback
// that keeps an endpoint serving when a new bundle fails staging.
func activatedHelperExe(cfg Config) string {
	state, err := readHelperActivation(cfg.HelperActivationPath())
	if err != nil || strings.TrimSpace(state.Active) == "" {
		return ""
	}
	exe := filepath.Join(cfg.StableHelperAppPath(), "Contents", "MacOS", "kong")
	if !isRegularFile(exe) {
		return ""
	}
	return exe
}

// helperTagFromExePath extracts the version tag from a staged helper
// executable: .../Versions/<tag>/Kong Server.app/Contents/MacOS/kong.
func helperTagFromExePath(exePath string) (string, bool) {
	clean := filepath.ToSlash(filepath.Clean(exePath))
	marker := "/Versions/"
	idx := strings.LastIndex(clean, marker)
	if idx < 0 {
		return "", false
	}
	rest := clean[idx+len(marker):]
	tag, tail, ok := strings.Cut(rest, "/")
	if !ok || tag == "" {
		return "", false
	}
	if !strings.HasPrefix(tail, serverHelperAppName+"/") {
		return "", false
	}
	return tag, true
}

func readHelperActivation(path string) (helperActivationState, error) {
	var st helperActivationState
	data, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return helperActivationState{}, err
	}
	return st, nil
}

func writeHelperActivation(path string, st helperActivationState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0600)
}

func writeHelperActivationFor(cfg Config, st helperActivationState) error {
	if strings.TrimSpace(st.Endpoint) == "" {
		st.Endpoint = cfg.Endpoint
	}
	return writeHelperActivation(cfg.HelperActivationPath(), st)
}

func writeHelperBundleTag(cfg Config, tag string) error {
	path := cfg.helperBundleTagPath()
	tag = strings.TrimSpace(tag)
	if tag == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeFileAtomic(path, []byte(tag+"\n"), 0600)
}

// helperStableIsRealBundle reports whether <ServerDir>/Kong Server.app is a
// real bundle directory (not a legacy symlink) containing its kong executable.
func helperStableIsRealBundle(cfg Config) bool {
	app := cfg.StableHelperAppPath()
	info, err := os.Lstat(app)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	return isRegularFile(filepath.Join(app, "Contents", "MacOS", "kong"))
}

// helperStableTag returns the version tag currently installed at
// <ServerDir>/Kong Server.app, supporting both materialized real bundles and
// legacy symlinks awaiting migration.
func helperStableTag(cfg Config) string {
	app := cfg.StableHelperAppPath()
	info, err := os.Lstat(app)
	if err != nil {
		return ""
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(app)
		if err != nil {
			return ""
		}
		if tag, ok := helperTagFromExePath(filepath.Join(target, "Contents", "MacOS", "kong")); ok {
			return tag
		}
		return ""
	}
	if !info.IsDir() || !isRegularFile(filepath.Join(app, "Contents", "MacOS", "kong")) {
		return ""
	}
	raw, err := os.ReadFile(cfg.helperBundleTagPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// materializeHelperBundle publishes version tag into the fixed real directory
// <ServerDir>/Kong Server.app without altering its code signature.
//
// When <ServerDir>/Kong Server.app is already a real directory, the new clone
// and existing directory are exchanged atomically via RENAME_SWAP and the
// temporary directory containing the previous bundle is returned so rollback
// can swap it back instantaneously. Legacy symlinks are replaced in place.
func materializeHelperBundle(ctx context.Context, cfg Config, tag string, env helperActivationEnv) (string, error) {
	stableApp := cfg.StableHelperAppPath()
	tag = strings.TrimSpace(tag)
	if tag == "" {
		if err := os.RemoveAll(stableApp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if err := writeHelperBundleTag(cfg, ""); err != nil {
			return "", err
		}
		return "", nil
	}
	src := cfg.helperAppForTag(tag)
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		return "", fmt.Errorf("helper version %q is not staged", tag)
	}
	if err := os.MkdirAll(cfg.ServerDir(), 0700); err != nil {
		return "", err
	}
	stageDir, err := os.MkdirTemp(cfg.ServerDir(), helperBackupDirPrefix)
	if err != nil {
		return "", err
	}
	keepStageDir := false
	defer func() {
		if !keepStageDir {
			_ = os.RemoveAll(stageDir)
		}
	}()
	stageApp := filepath.Join(stageDir, serverHelperAppName)
	if err := copyHelperBundleDir(src, stageApp); err != nil {
		return "", err
	}

	info, lstatErr := os.Lstat(stableApp)
	var prevBackup string
	switch {
	case errors.Is(lstatErr, os.ErrNotExist):
		if err := os.Rename(stageApp, stableApp); err != nil {
			return "", fmt.Errorf("publish helper bundle: %w", err)
		}
	case lstatErr != nil:
		return "", lstatErr
	case info.Mode()&os.ModeSymlink != 0:
		// One-time migration from the legacy symlink layout to a real bundle
		// directory. POSIX rename(dir, symlink) fails with ENOTDIR, so remove
		// the symlink first while holding start.lock with the old server down.
		if err := os.Remove(stableApp); err != nil {
			return "", fmt.Errorf("remove legacy helper symlink: %w", err)
		}
		if err := os.Rename(stageApp, stableApp); err != nil {
			return "", fmt.Errorf("publish helper bundle: %w", err)
		}
	case info.IsDir():
		if err := swapHelperBundleDirs(stageApp, stableApp); err != nil {
			return "", fmt.Errorf("swap helper bundle: %w", err)
		}
		// stageApp now holds the previous real bundle inside stageDir.
		keepStageDir = true
		prevBackup = stageDir
	default:
		if err := os.Remove(stableApp); err != nil {
			return "", fmt.Errorf("remove invalid helper entry: %w", err)
		}
		if err := os.Rename(stageApp, stableApp); err != nil {
			return "", fmt.Errorf("publish helper bundle: %w", err)
		}
	}
	if err := writeHelperBundleTag(cfg, tag); err != nil {
		return prevBackup, err
	}
	if env.RefreshBundle != nil {
		env.RefreshBundle(ctx, stableApp)
	}
	return prevBackup, nil
}

// restoreHelperBundle restores <ServerDir>/Kong Server.app to previousTag,
// preferring an atomic swap from prevBackup when available and falling back to
// re-cloning from Versions/<previousTag>.
func restoreHelperBundle(ctx context.Context, cfg Config, previousTag, prevBackup string, env helperActivationEnv) error {
	previousTag = strings.TrimSpace(previousTag)
	if previousTag == "" {
		if prevBackup != "" {
			_ = os.RemoveAll(prevBackup)
		}
		_, err := materializeHelperBundle(ctx, cfg, "", env)
		return err
	}
	stableApp := cfg.StableHelperAppPath()
	if prevBackup != "" {
		backupApp := filepath.Join(prevBackup, serverHelperAppName)
		if bInfo, err := os.Lstat(backupApp); err == nil && bInfo.IsDir() && bInfo.Mode()&os.ModeSymlink == 0 {
			var swapErr error
			if sInfo, sErr := os.Lstat(stableApp); sErr == nil && sInfo.IsDir() && sInfo.Mode()&os.ModeSymlink == 0 {
				swapErr = swapHelperBundleDirs(backupApp, stableApp)
			} else {
				_ = os.RemoveAll(stableApp)
				swapErr = os.Rename(backupApp, stableApp)
			}
			_ = os.RemoveAll(prevBackup)
			if swapErr == nil {
				if err := writeHelperBundleTag(cfg, previousTag); err != nil {
					return err
				}
				if env.RefreshBundle != nil {
					env.RefreshBundle(ctx, stableApp)
				}
				return nil
			}
		} else {
			_ = os.RemoveAll(prevBackup)
		}
	}
	extraBackup, err := materializeHelperBundle(ctx, cfg, previousTag, env)
	if extraBackup != "" {
		_ = os.RemoveAll(extraBackup)
	}
	return err
}

func cleanupStaleHelperBackups(cfg Config) {
	entries, err := os.ReadDir(cfg.ServerDir())
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), helperBackupDirPrefix) {
			_ = os.RemoveAll(filepath.Join(cfg.ServerDir(), ent.Name()))
		}
	}
}

// helperActivationEnv isolates the operations a trial depends on so the
// state machine can be tested without launchd, LaunchServices, or a real
// server process.
type helperActivationEnv struct {
	Probe         func(ctx context.Context, sockPath string) (ServerStatus, error)
	NativeHealthy func(ctx context.Context, cfg Config, tag string) error
	StartTrial    func(ctx context.Context, job launchdJob) (stop func(), err error)
	Restart       func(ctx context.Context, cfg Config, tag string) error
	RefreshBundle func(ctx context.Context, appPath string)
	TrialTimeout  time.Duration
}

// helperActivationEnvOverride lets tests replace launchd and probing.
var helperActivationEnvOverride func(Config) helperActivationEnv

func helperActivationEnvFor(cfg Config) helperActivationEnv {
	if helperActivationEnvOverride != nil {
		return helperActivationEnvOverride(cfg)
	}
	return defaultHelperActivationEnv(cfg)
}

func defaultHelperActivationEnv(cfg Config) helperActivationEnv {
	return helperActivationEnv{
		Probe: ProbeStatus,
		NativeHealthy: func(ctx context.Context, cfg Config, tag string) error {
			return probeRemoteHostHealthy(ctx, cfg, tag)
		},
		StartTrial: func(ctx context.Context, job launchdJob) (func(), error) {
			if helperUsesSetsid(cfg) {
				if err := detachSpawn(job); err != nil {
					return nil, err
				}
				return func() {
					stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					stopDetachedHelperAndWait(stopCtx, cfg)
				}, nil
			}
			if err := launchctlBootstrap(ctx, job, cfg.ServerDir()); err != nil {
				return nil, err
			}
			label := job.Label
			return func() {
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = launchctlBootoutAndWaitLabel(stopCtx, label)
				stopDetachedHelperAndWait(stopCtx, cfg)
			}, nil
		},
		Restart: func(ctx context.Context, cfg Config, tag string) error {
			return restartHelperVersion(ctx, cfg, tag)
		},
		RefreshBundle: refreshHelperBundleRegistration,
		TrialTimeout:  15 * time.Second,
	}
}

func helperUsesSetsid(cfg Config) bool {
	return strings.EqualFold(cfg.DetachMode, "setsid") || runtime.GOOS != "darwin"
}

// stopDetachedHelper terminates the detached trial process by its runtime
// record. A launchd trial is stopped by label instead.
func stopDetachedHelper(cfg Config) {
	rec, err := ReadRuntimeRecord(cfg.RuntimePath())
	if err != nil || !processAlive(rec.PID) {
		return
	}
	terminateProcess(rec.PID)
}

// stopDetachedHelperAndWait terminates any helper recorded in runtime.json and
// waits until its PID has fully exited so bundle directories are never swapped
// or unlinked underneath a still-running executable.
func stopDetachedHelperAndWait(ctx context.Context, cfg Config) {
	rec, err := ReadRuntimeRecord(cfg.RuntimePath())
	if err != nil || rec.PID <= 0 || rec.PID == os.Getpid() || !processAlive(rec.PID) {
		return
	}
	terminateProcess(rec.PID)
	for processAlive(rec.PID) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// probeRemoteHostHealthy asks the trial instance for its capability status. A
// desktop build that cannot answer, or that loaded without its native
// backend, is not a valid upgrade target.
func probeRemoteHostHealthy(ctx context.Context, cfg Config, tag string) error {
	cli, err := ConnectControl(ctx, ClientOptions{
		Config:      cfg,
		ClientLabel: "kong-activation",
		ClientKind:  "cli",
		AutoStart:   false,
	})
	if err != nil {
		return err
	}
	defer cli.Close(context.Background())
	var st RemoteHostStatus
	if _, err := cli.Call(ctx, "remotehost.status", map[string]any{}, &st); err != nil {
		return err
	}
	// remotehost.status still answers after remoteHostBackendFor falls back to the
	// unsupported backend, so a missing or broken libRemotehost.dylib is only
	// visible in the advertised features.
	if remoteHostNativeExpected(cfg, tag) && !cli.SupportsFeature(FeatureRemoteHostStreamV1) {
		return errors.New("trial helper did not load the native desktop backend")
	}
	return nil
}

// remoteHostNativeExpected reports whether this upgrade must keep the native
// desktop backend. It is true when either the candidate or the version the
// endpoint is already running ships libRemotehost.dylib.
func remoteHostNativeExpected(cfg Config, tag string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	for _, app := range []string{cfg.helperAppForTag(tag), cfg.StableHelperAppPath()} {
		if isRegularFile(filepath.Join(app, "Contents", "Frameworks", "libRemotehost.dylib")) {
			return true
		}
	}
	return false
}

// recoverPendingHelper finishes or undoes an interrupted activation. A pending
// tag means the process died between the trial write and the commit. If the
// permanent instance is already healthy on that version the commit is simply
// completed; otherwise the endpoint returns to the previously active version.
func recoverPendingHelper(ctx context.Context, cfg Config, st *helperActivationState) {
	if strings.TrimSpace(st.Pending) == "" {
		return
	}
	pending := st.Pending
	env := helperActivationEnvFor(cfg)
	probeCtx, cancelProbe := context.WithTimeout(ctx, time.Second)
	probed, probeErr := ServerStatus{}, errors.New("no probe")
	if env.Probe != nil {
		probed, probeErr = env.Probe(probeCtx, cfg.SocketPath)
	}
	cancelProbe()
	if probeErr == nil && probed.Running && helperStatusMismatch(cfg, probed) == "" {
		healthCtx, cancelHealth := context.WithTimeout(ctx, 5*time.Second)
		healthErr := error(nil)
		if env.NativeHealthy != nil {
			healthErr = env.NativeHealthy(healthCtx, cfg, pending)
		}
		cancelHealth()
		if healthErr == nil {
			if !helperStableIsRealBundle(cfg) || helperStableTag(cfg) != pending {
				if backup, err := materializeHelperBundle(ctx, cfg, pending, env); err == nil {
					if backup != "" {
						_ = os.RemoveAll(backup)
					}
				} else {
					goto rollback
				}
			}
			st.Previous = st.Active
			st.Active = pending
			st.Pending = ""
			_ = writeHelperActivationFor(cfg, *st)
			cleanupStaleHelperBackups(cfg)
			return
		}
	}
rollback:
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if !helperUsesSetsid(cfg) && helperActivationEnvOverride == nil {
		_ = launchctlBootoutAndWaitLabel(stopCtx, launchdJobLabel(cfg.Endpoint)+helperTrialLabelSuffix)
	}
	stopDetachedHelperAndWait(stopCtx, cfg)
	cancel()
	if strings.TrimSpace(st.Active) != "" {
		if !helperStableIsRealBundle(cfg) || helperStableTag(cfg) != st.Active {
			if err := restoreHelperBundle(ctx, cfg, st.Active, "", env); err != nil {
				st.Active = ""
			}
		}
	} else {
		_ = restoreHelperBundle(ctx, cfg, "", "", env)
	}
	st.Pending = ""
	if st.Active == "" {
		st.Previous = ""
	}
	_ = writeHelperActivationFor(cfg, *st)
	cleanupStaleHelperBackups(cfg)
}

// helperActivationPlan is the outcome of preparing a candidate version. The
// candidate is already materialized into <ServerDir>/Kong Server.app, but the
// activation record still says Pending: only a healthy permanent KeepAlive
// instance may be committed (spec §18.7).
type helperActivationPlan struct {
	StableExe string
	// Verify re-checks the permanent instance after it reports ready.
	Verify func(ctx context.Context) error
	Commit func() error
	// Rollback restores the previous version into <ServerDir>/Kong Server.app
	// and restarts it.
	Rollback func(cause error) error
}

// prepareHelperActivation materializes a candidate version into the fixed real
// <ServerDir>/Kong Server.app directory, trial-starts it from that fixed path,
// and leaves the activation record Pending until the caller commits.
func prepareHelperActivation(ctx context.Context, cfg Config, candidateTag string) (*helperActivationPlan, error) {
	state, err := readHelperActivation(cfg.HelperActivationPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read helper activation: %w", err)
	}
	recoverPendingHelper(ctx, cfg, &state)
	// A missing or truncated activation record must not turn an existing
	// stable helper into a first install. Recover the version TCC already
	// knows from the stable bundle/link so a failed candidate still has
	// something to roll back to.
	if strings.TrimSpace(state.Active) == "" {
		if stableTag := helperStableTag(cfg); stableTag != "" {
			state.Active = stableTag
			if state.Previous == stableTag {
				state.Previous = ""
			}
			if err := writeHelperActivationFor(cfg, state); err != nil {
				return nil, err
			}
		}
	}

	stableExe := filepath.Join(cfg.StableHelperAppPath(), "Contents", "MacOS", "kong")
	env := helperActivationEnvFor(cfg)
	verify := func(ctx context.Context) error {
		if env.NativeHealthy == nil {
			return nil
		}
		return env.NativeHealthy(ctx, cfg, candidateTag)
	}

	// Steady state: this version is already committed and materialized as a
	// real directory at <ServerDir>/Kong Server.app.
	if state.Active == candidateTag && helperStableIsRealBundle(cfg) && helperStableTag(cfg) == candidateTag {
		cleanupStaleHelperBackups(cfg)
		return &helperActivationPlan{
			StableExe: stableExe,
			Verify:    verify,
			Commit: func() error {
				return writeHelperActivationFor(cfg, state)
			},
			Rollback: func(cause error) error {
				return fmt.Errorf("helper activation failed: %w", cause)
			},
		}, nil
	}

	previous := state.Active
	// If Active already equals candidateTag but <ServerDir>/Kong Server.app is
	// missing or still a legacy symlink, materialize the real directory in place
	// without re-running a cross-version trial.
	if previous == candidateTag {
		backup, matErr := materializeHelperBundle(ctx, cfg, candidateTag, env)
		if matErr != nil {
			return nil, matErr
		}
		if backup != "" {
			_ = os.RemoveAll(backup)
		}
		cleanupStaleHelperBackups(cfg)
		return &helperActivationPlan{
			StableExe: stableExe,
			Verify:    verify,
			Commit: func() error {
				return writeHelperActivationFor(cfg, state)
			},
			Rollback: func(cause error) error {
				return fmt.Errorf("helper activation failed: %w", cause)
			},
		}, nil
	}

	state.Pending = candidateTag
	if err := writeHelperActivationFor(cfg, state); err != nil {
		return nil, err
	}

	// Ensure any leftover trial process has fully exited before swapping the
	// fixed Kong Server.app bundle directory on disk.
	if previous != "" && !helperUsesSetsid(cfg) && helperActivationEnvOverride == nil {
		cleanCtx, cancelClean := context.WithTimeout(ctx, 5*time.Second)
		_ = launchctlBootoutAndWaitLabel(cleanCtx, launchdJobLabel(cfg.Endpoint)+helperTrialLabelSuffix)
		cancelClean()
	}

	// Materialize the candidate into the fixed real path BEFORE trial-starting
	// so neither the trial nor LaunchServices/nehelper ever observes an
	// executable path under Versions/<tag>.
	prevBackup, matErr := materializeHelperBundle(ctx, cfg, candidateTag, env)
	if matErr != nil {
		return nil, rollbackHelperActivation(ctx, cfg, &state, previous, prevBackup, matErr)
	}

	if previous != "" {
		job := trialHelperJob(cfg)
		stopTrial, startErr := env.StartTrial(ctx, job)
		if startErr != nil {
			return nil, rollbackHelperActivation(ctx, cfg, &state, previous, prevBackup, startErr)
		}
		healthErr := awaitTrialHealthy(ctx, cfg, env, candidateTag)
		if healthErr != nil {
			stopTrial()
			return nil, rollbackHelperActivation(ctx, cfg, &state, previous, prevBackup, healthErr)
		}
		stopTrial()
		if err := waitSocketGone(ctx, cfg.SocketPath); err != nil {
			return nil, rollbackHelperActivation(ctx, cfg, &state, previous, prevBackup, err)
		}
	}

	return &helperActivationPlan{
		StableExe: stableExe,
		Verify:    verify,
		Commit: func() error {
			state.Active = candidateTag
			state.Previous = previous
			state.Pending = ""
			if err := writeHelperActivationFor(cfg, state); err != nil {
				return err
			}
			if prevBackup != "" {
				_ = os.RemoveAll(prevBackup)
			}
			cleanupStaleHelperBackups(cfg)
			return nil
		},
		Rollback: func(cause error) error {
			stopCtx, cancelStop := context.WithTimeout(context.Background(), 5*time.Second)
			if !helperUsesSetsid(cfg) && helperActivationEnvOverride == nil {
				_ = launchctlBootoutAndWaitLabel(stopCtx, launchdJobLabel(cfg.Endpoint))
			}
			stopDetachedHelperAndWait(stopCtx, cfg)
			cancelStop()
			goneCtx, cancelGone := context.WithTimeout(context.Background(), 6*time.Second)
			_ = waitSocketGone(goneCtx, cfg.SocketPath)
			cancelGone()
			return rollbackHelperActivation(context.Background(), cfg, &state, previous, prevBackup, cause)
		},
	}, nil
}

// ensureHelperActivated prepares a staged version and commits it after the
// permanent instance passes its health check. Lifecycle uses the split
// prepare/commit pair so the commit only happens once that instance is live.
func ensureHelperActivated(ctx context.Context, cfg Config, candidateTag string) (string, error) {
	plan, err := prepareHelperActivation(ctx, cfg, candidateTag)
	if err != nil {
		return "", err
	}
	if err := plan.Verify(ctx); err != nil {
		return "", plan.Rollback(err)
	}
	if err := plan.Commit(); err != nil {
		return "", plan.Rollback(err)
	}
	go sweepHelperVersions(cfg.StateDir)
	return plan.StableExe, nil
}

// helperServerJob builds the job for the fixed per-endpoint real bundle
// <ServerDir>/Kong Server.app. Both trial launches and rollback restarts run
// from this same resolved path so macOS Local Network Privacy never records
// per-version paths under Versions/<tag>.
func helperServerJob(cfg Config, label, logPath string, keepAlive bool) launchdJob {
	appPath := cfg.StableHelperAppPath()
	exe := filepath.Join(appPath, "Contents", "MacOS", "kong")
	args := []string{exe, "server", "run", "--listen", cfg.Endpoint, "--state-dir", cfg.StateDir}
	if cfg.ExitEmpty {
		args = append(args, "--exit-empty")
	}
	if cfg.AllowAnonymous {
		args = append(args, "--allow-anonymous")
	}
	for _, extra := range cfg.ExtraListeners {
		args = append(args, "--extra-listen", extra)
	}
	if runtime.GOOS == "darwin" && hasGraphicalConsole() {
		args = append(args, "--ui")
	}
	env := map[string]string{
		EnvStateDir:      cfg.StateDir,
		EnvSocketPath:    cfg.SocketPath,
		EnvServer:        cfg.Endpoint,
		EnvServerAppPath: appPath,
	}
	for name, value := range nativeServerEnv(exe) {
		env[name] = value
	}
	return launchdJob{
		Label:                       label,
		ProgramArguments:            args,
		AssociatedBundleIdentifiers: cfg.associatedBundleIdentifiers(),
		WorkingDirectory:            cfg.StateDir,
		StandardOutPath:             logPath,
		StandardErrorPath:           logPath,
		EnvironmentVariables:        env,
		KeepAlive:                   keepAlive,
	}
}

func trialHelperJob(cfg Config) launchdJob {
	return helperServerJob(cfg, launchdJobLabel(cfg.Endpoint)+helperTrialLabelSuffix, cfg.LogPath()+".trial", false)
}

// restartHelperVersion brings the rolled-back version back up from the
// restored <ServerDir>/Kong Server.app bundle.
func restartHelperVersion(ctx context.Context, cfg Config, _ string) error {
	job := helperServerJob(cfg, launchdJobLabel(cfg.Endpoint), cfg.LogPath(), cfg.KeepAlive)
	if helperUsesSetsid(cfg) {
		if err := detachSpawn(job); err != nil {
			return err
		}
	} else if err := launchctlBootstrap(ctx, job, cfg.ServerDir()); err != nil {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error = errors.New("previous helper did not answer")
	for time.Now().Before(deadline) {
		probeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		st, err := ProbeStatus(probeCtx, cfg.SocketPath)
		cancel()
		if err == nil && st.Running {
			if msg := helperStatusMismatch(cfg, st); msg == "" {
				return nil
			} else {
				lastErr = errors.New(msg)
			}
		} else if err != nil {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return lastErr
}

func awaitTrialHealthy(ctx context.Context, cfg Config, env helperActivationEnv, tag string) error {
	timeout := env.TrialTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	deadline := time.Now().Add(timeout)
	var lastErr error = errors.New("trial helper did not answer")
	for time.Now().Before(deadline) {
		probeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		st, err := env.Probe(probeCtx, cfg.SocketPath)
		cancel()
		if err == nil && st.Running {
			if msg := helperStatusMismatch(cfg, st); msg != "" {
				lastErr = errors.New(msg)
			} else if err := env.NativeHealthy(ctx, cfg, tag); err != nil {
				return fmt.Errorf("trial helper failed its native health check: %w", err)
			} else {
				return nil
			}
		} else if err != nil {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return lastErr
}

// helperStatusMismatch reports why a probed instance is not the endpoint we
// asked for, or "" when it matches.
func helperStatusMismatch(cfg Config, st ServerStatus) string {
	if !st.Running {
		return "trial helper is not running"
	}
	if !sameStateDir(st.StateDir, cfg.StateDir) {
		return fmt.Sprintf("trial helper serves %q", st.StateDir)
	}
	if want := existingHostID(cfg.StateDir); want != "" && st.HostID != "" && st.HostID != want {
		return fmt.Sprintf("trial helper host id %q, want %q", st.HostID, want)
	}
	if want := ServerDomainID(); want != "" && st.ServerDomain != "" && st.ServerDomain != want {
		return fmt.Sprintf("trial helper domain %q, want %q", st.ServerDomain, want)
	}
	return ""
}

func rollbackHelperActivation(ctx context.Context, cfg Config, st *helperActivationState, previous, prevBackup string, cause error) error {
	// The candidate must have completely exited before restoreHelperBundle swaps
	// or removes its bundle directory, otherwise Apple Silicon AMFI kills the
	// still-mapped process with SIGKILL (Code Signature Invalid).
	stopCtx, cancelStop := context.WithTimeout(context.Background(), 5*time.Second)
	if !helperUsesSetsid(cfg) && helperActivationEnvOverride == nil {
		_ = launchctlBootoutAndWaitLabel(stopCtx, launchdJobLabel(cfg.Endpoint)+helperTrialLabelSuffix)
	}
	stopDetachedHelperAndWait(stopCtx, cfg)
	cancelStop()
	goneCtx, cancelGone := context.WithTimeout(context.Background(), 6*time.Second)
	_ = waitSocketGone(goneCtx, cfg.SocketPath)
	cancelGone()

	env := helperActivationEnvFor(cfg)
	var restartErr error
	if previous != "" {
		if err := restoreHelperBundle(ctx, cfg, previous, prevBackup, env); err == nil {
			st.Active = previous
			if env.Restart != nil {
				restartCtx, cancelRestart := context.WithTimeout(context.Background(), 15*time.Second)
				restartErr = env.Restart(restartCtx, cfg, previous)
				cancelRestart()
			}
		} else {
			restartErr = err
		}
	} else {
		_ = restoreHelperBundle(ctx, cfg, "", prevBackup, env)
		st.Active = ""
	}
	st.Previous = ""
	st.Pending = ""
	_ = writeHelperActivationFor(cfg, *st)
	cleanupStaleHelperBackups(cfg)
	if previous != "" {
		if restartErr != nil {
			return fmt.Errorf("helper activation failed, rolled back to %s but it did not start again: %w", previous, errors.Join(cause, restartErr))
		}
		return fmt.Errorf("helper activation failed, rolled back to %s: %w", previous, cause)
	}
	return fmt.Errorf("helper activation failed, no previous version to roll back to: %w", cause)
}

func waitSocketGone(ctx context.Context, sockPath string) error {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Lstat(sockPath); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return fmt.Errorf("trial helper kept %s open", sockPath)
}

// gcHelperVersions reclaims versions no endpoint references any more. Any
// unreadable activation record aborts the pass: a wrong deletion costs a
// reinstall, a skipped pass costs only disk.
func gcHelperVersions(ctx context.Context, stateDir string, now time.Time) []string {
	versionsDir := filepath.Join(stateDir, "KongServer", "Versions")
	entries, err := os.ReadDir(versionsDir)
	if err != nil {
		return nil
	}
	referenced := map[string]bool{}
	serversDir := filepath.Join(stateDir, "servers")
	if serverEntries, sErr := os.ReadDir(serversDir); sErr == nil {
		for _, ent := range serverEntries {
			if !ent.IsDir() {
				continue
			}
			state, aErr := readHelperActivation(filepath.Join(serversDir, ent.Name(), helperActivationFileName))
			if aErr != nil {
				if errors.Is(aErr, os.ErrNotExist) {
					continue
				}
				return nil
			}
			for _, tag := range []string{state.Active, state.Previous, state.Pending} {
				if tag = strings.TrimSpace(tag); tag != "" {
					referenced[tag] = true
				}
			}
		}
	} else if !errors.Is(sErr, os.ErrNotExist) {
		return nil
	}
	if target, lErr := os.Readlink(filepath.Join(versionsDir, "Current")); lErr == nil {
		// Current points at "<tag>/Kong Server.app".
		if tag := filepath.Base(filepath.Dir(target)); tag != "" && tag != "." && tag != string(filepath.Separator) {
			referenced[tag] = true
		}
	}
	for _, tag := range liveHelperVersionTags() {
		referenced[tag] = true
	}
	for _, tag := range launchdHelperVersionTags() {
		referenced[tag] = true
	}

	var removed []string
	for _, ent := range entries {
		name := ent.Name()
		if !ent.IsDir() || strings.HasPrefix(name, ".") || referenced[name] {
			continue
		}
		versionDir := filepath.Join(versionsDir, name)
		manifest := filepath.Join(versionDir, "runtime-manifest.json")
		info, statErr := os.Stat(manifest)
		if statErr != nil || now.Sub(info.ModTime()) < helperVersionKeepWindow {
			continue
		}
		if runtime.GOOS == "darwin" {
			unregisterCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = exec.CommandContext(unregisterCtx, "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister", "-u", filepath.Join(versionDir, serverHelperAppName)).Run()
			cancel()
		}
		if err := os.RemoveAll(versionDir); err == nil {
			removed = append(removed, name)
		}
	}
	return removed
}

// sweepHelperVersions reclaims old helper versions in the background after a
// successful start. It never blocks startup and never deletes a referenced
// version.
func sweepHelperVersions(stateDir string) {
	if runtime.GOOS != "darwin" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = gcHelperVersions(ctx, stateDir, time.Now())
}

// liveHelperVersionTags finds versions a currently running process still has
// mapped, in one batched ps call.
func liveHelperVersionTags() []string {
	out, err := exec.Command("/bin/ps", "-axo", "command=").Output()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var tags []string
	for _, line := range strings.Split(string(out), "\n") {
		idx := strings.Index(line, "/Versions/")
		for idx >= 0 {
			rest := line[idx+len("/Versions/"):]
			if tag, _, ok := strings.Cut(rest, "/"); ok && tag != "" && !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
			next := strings.Index(line[idx+len("/Versions/"):], "/Versions/")
			if next < 0 {
				break
			}
			idx = idx + len("/Versions/") + next
		}
	}
	return tags
}

// launchdHelperVersionTags finds immutable versions still named by a launchd
// job. A job can reference a version while no process is alive (KeepAlive
// false, or between restarts), so running processes alone are not enough
// evidence before deleting a bundle.
func launchdHelperVersionTags() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	out, err := exec.Command("/bin/launchctl", "print", fmt.Sprintf("gui/%d", os.Getuid())).Output()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var tags []string
	for _, line := range strings.Split(string(out), "\n") {
		idx := strings.Index(line, "/Versions/")
		for idx >= 0 {
			rest := line[idx+len("/Versions/"):]
			if tag, _, ok := strings.Cut(rest, "/"); ok && tag != "" && !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
			next := strings.Index(line[idx+len("/Versions/"):], "/Versions/")
			if next < 0 {
				break
			}
			idx = idx + len("/Versions/") + next
		}
	}
	return tags
}
