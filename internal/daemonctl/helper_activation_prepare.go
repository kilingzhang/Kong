//go:build !ios && !android

package daemonctl

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/resourcediag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// prepareHelperActivation materializes a candidate version into the fixed real
// <ServerDir>/Kong Server.app directory, trial-starts it from that fixed path,
// and leaves the activation record Pending until the caller commits.
func PrepareHelperActivation(ctx context.Context, cfg Config, candidateTag string) (*helperActivationPlan, error) {
	state, err := ReadHelperActivation(cfg.HelperActivationPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read helper activation: %w", err)
	}
	RecoverPendingHelper(ctx, cfg, &state)
	// A missing or truncated activation record must not turn an existing
	// stable helper into a first install. Recover the version TCC already
	// knows from the stable bundle/link so a failed candidate still has
	// something to roll back to.
	if strings.TrimSpace(state.Active) == "" {
		if stableTag := HelperStableTag(cfg); stableTag != "" {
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
	if state.Active == candidateTag && helperStableIsRealBundle(cfg) && HelperStableTag(cfg) == candidateTag {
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
		backup, matErr := MaterializeHelperBundle(ctx, cfg, candidateTag, env)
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
	if previous != "" && !helperUsesSetsid(cfg) && HelperActivationEnvOverride == nil {
		cleanCtx, cancelClean := context.WithTimeout(ctx, 5*time.Second)
		_ = launchctlBootoutAndWaitLabel(cleanCtx, launchdJobLabel(cfg.Endpoint)+HelperTrialLabelSuffix)
		cancelClean()
	}

	// Materialize the candidate into the fixed real path BEFORE trial-starting
	// so neither the trial nor LaunchServices/nehelper ever observes an
	// executable path under Versions/<tag>.
	prevBackup, matErr := MaterializeHelperBundle(ctx, cfg, candidateTag, env)
	if matErr != nil {
		return nil, rollbackHelperActivation(ctx, cfg, &state, previous, prevBackup, matErr)
	}

	if previous != "" {
		job := TrialHelperJob(cfg)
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
		if err := WaitSocketGone(ctx, cfg.SocketPath); err != nil {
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
			if !helperUsesSetsid(cfg) && HelperActivationEnvOverride == nil {
				_ = launchctlBootoutAndWaitLabel(stopCtx, launchdJobLabel(cfg.Endpoint))
			}
			StopDetachedHelperAndWait(stopCtx, cfg)
			cancelStop()
			goneCtx, cancelGone := context.WithTimeout(context.Background(), 6*time.Second)
			_ = WaitSocketGone(goneCtx, cfg.SocketPath)
			cancelGone()
			return rollbackHelperActivation(context.Background(), cfg, &state, previous, prevBackup, cause)
		},
	}, nil
}

// ensureHelperActivated prepares a staged version and commits it after the
// permanent instance passes its health check. Lifecycle uses the split
// prepare/commit pair so the commit only happens once that instance is live.
//
//archlint:keep platform-specific helper invoked by package tests
func EnsureHelperActivated(ctx context.Context, cfg Config, candidateTag string) (string, error) {
	plan, err := PrepareHelperActivation(ctx, cfg, candidateTag)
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
func helperServerJob(cfg Config, label, logPath string, keepAlive bool) LaunchdJob {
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
		kongproto.EnvStateDir:      cfg.StateDir,
		kongproto.EnvSocketPath:    cfg.SocketPath,
		kongproto.EnvServer:        cfg.Endpoint,
		kongproto.EnvServerAppPath: appPath,
	}
	for name, value := range nativeServerEnv(exe) {
		env[name] = value
	}
	return LaunchdJob{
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

func TrialHelperJob(cfg Config) LaunchdJob {
	return helperServerJob(cfg, launchdJobLabel(cfg.Endpoint)+HelperTrialLabelSuffix, cfg.LogPath()+".trial", false)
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

func awaitTrialHealthy(ctx context.Context, cfg Config, env HelperActivationEnv, tag string) error {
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
func helperStatusMismatch(cfg Config, st kongproto.ServerStatus) string {
	if !st.Running {
		return "trial helper is not running"
	}
	if !pathfmt.SameStateDir(st.StateDir, cfg.StateDir) {
		return fmt.Sprintf("trial helper serves %q", st.StateDir)
	}
	if want := existingHostID(cfg.StateDir); want != "" && st.HostID != "" && st.HostID != want {
		return fmt.Sprintf("trial helper host id %q, want %q", st.HostID, want)
	}
	if ServerDomainIDFunc != nil {
		if want := ServerDomainIDFunc(); want != "" && st.ServerDomain != "" && st.ServerDomain != want {
			return fmt.Sprintf("trial helper domain %q, want %q", st.ServerDomain, want)
		}
	}
	return ""
}

func rollbackHelperActivation(ctx context.Context, cfg Config, st *HelperActivationState, previous, prevBackup string, cause error) error {
	// The candidate must have completely exited before restoreHelperBundle swaps
	// or removes its bundle directory, otherwise Apple Silicon AMFI kills the
	// still-mapped process with SIGKILL (Code Signature Invalid).
	stopCtx, cancelStop := context.WithTimeout(context.Background(), 5*time.Second)
	if !helperUsesSetsid(cfg) && HelperActivationEnvOverride == nil {
		_ = launchctlBootoutAndWaitLabel(stopCtx, launchdJobLabel(cfg.Endpoint)+HelperTrialLabelSuffix)
	}
	StopDetachedHelperAndWait(stopCtx, cfg)
	cancelStop()
	goneCtx, cancelGone := context.WithTimeout(context.Background(), 6*time.Second)
	_ = WaitSocketGone(goneCtx, cfg.SocketPath)
	cancelGone()

	env := helperActivationEnvFor(cfg)
	var restartErr error
	if previous != "" {
		if err := RestoreHelperBundle(ctx, cfg, previous, prevBackup, env); err == nil {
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
		_ = RestoreHelperBundle(ctx, cfg, "", prevBackup, env)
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

func WaitSocketGone(ctx context.Context, sockPath string) error {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		info, err := os.Lstat(sockPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err == nil && info.Mode()&os.ModeSocket != 0 && isDeadUnixSocket(sockPath) {
			if rmErr := os.Remove(sockPath); rmErr == nil || errors.Is(rmErr, os.ErrNotExist) {
				return nil
			}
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
func GcHelperVersions(ctx context.Context, stateDir string, now time.Time) []string {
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
			state, aErr := ReadHelperActivation(filepath.Join(serversDir, ent.Name(), helperActivationFileName))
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
			//archlint:allow ARCH-SUBPROC bounded LaunchServices unregister for expired helper bundle versions
			_ = exec.CommandContext(unregisterCtx, "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister", "-u", filepath.Join(versionDir, ServerHelperAppName)).Run()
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
	_ = GcHelperVersions(ctx, stateDir, time.Now())
}

// liveHelperVersionTags finds versions a currently running process still has
// mapped, in one native kernel process-table pass (0 /bin/ps spawns).
func liveHelperVersionTags() []string {
	rows, err := resourcediag.SnapshotProcessTable(true)
	if err != nil || len(rows) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var tags []string
	scanLine := func(line string) {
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
	for _, r := range rows {
		if r.Command != "" {
			scanLine(r.Command)
		} else if r.Comm != "" {
			scanLine(r.Comm)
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
