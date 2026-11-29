//go:build !ios && !android

package kongrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	helperActivationFileName = "helper-activation.json"
	helperBundleTagFileName  = ".helper-bundle-tag"
	HelperBackupDirPrefix    = ".kong-server-next-"
	HelperTrialLabelSuffix   = ".trial"
	helperVersionKeepWindow  = 7 * 24 * time.Hour
)

// helperActivationState is the per-endpoint record of which immutable helper
// version is live, which one it replaced, and whether a candidate was being
// tried when the process last stopped.
type HelperActivationState struct {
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
	return filepath.Join(c.ServerDir(), ServerHelperAppName)
}

func (c Config) HelperActivationPath() string {
	return filepath.Join(c.ServerDir(), helperActivationFileName)
}

func (c Config) helperBundleTagPath() string {
	return filepath.Join(c.ServerDir(), helperBundleTagFileName)
}

func (c Config) helperAppForTag(tag string) string {
	return filepath.Join(c.HelperVersionsDir(), tag, ServerHelperAppName)
}

// activatedHelperExe is the executable of the version this endpoint last
// committed, or "" when nothing usable was ever activated. It is the fallback
// that keeps an endpoint serving when a new bundle fails staging.
func ActivatedHelperExe(cfg Config) string {
	state, err := ReadHelperActivation(cfg.HelperActivationPath())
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
	if !strings.HasPrefix(tail, ServerHelperAppName+"/") {
		return "", false
	}
	return tag, true
}

func ReadHelperActivation(path string) (HelperActivationState, error) {
	var st HelperActivationState
	data, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return HelperActivationState{}, err
	}
	return st, nil
}

func WriteHelperActivation(path string, st HelperActivationState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return WriteFileAtomic(path, append(data, '\n'), 0600)
}

func writeHelperActivationFor(cfg Config, st HelperActivationState) error {
	if strings.TrimSpace(st.Endpoint) == "" {
		st.Endpoint = cfg.Endpoint
	}
	return WriteHelperActivation(cfg.HelperActivationPath(), st)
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
	return WriteFileAtomic(path, []byte(tag+"\n"), 0600)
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
func HelperStableTag(cfg Config) string {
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
func MaterializeHelperBundle(ctx context.Context, cfg Config, tag string, env HelperActivationEnv) (string, error) {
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
	stageDir, err := os.MkdirTemp(cfg.ServerDir(), HelperBackupDirPrefix)
	if err != nil {
		return "", err
	}
	keepStageDir := false
	defer func() {
		if !keepStageDir {
			_ = os.RemoveAll(stageDir)
		}
	}()
	stageApp := filepath.Join(stageDir, ServerHelperAppName)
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
func RestoreHelperBundle(ctx context.Context, cfg Config, previousTag, prevBackup string, env HelperActivationEnv) error {
	previousTag = strings.TrimSpace(previousTag)
	if previousTag == "" {
		if prevBackup != "" {
			_ = os.RemoveAll(prevBackup)
		}
		_, err := MaterializeHelperBundle(ctx, cfg, "", env)
		return err
	}
	stableApp := cfg.StableHelperAppPath()
	if prevBackup != "" {
		backupApp := filepath.Join(prevBackup, ServerHelperAppName)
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
	extraBackup, err := MaterializeHelperBundle(ctx, cfg, previousTag, env)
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
		if strings.HasPrefix(ent.Name(), HelperBackupDirPrefix) {
			_ = os.RemoveAll(filepath.Join(cfg.ServerDir(), ent.Name()))
		}
	}
}

// helperActivationEnv isolates the operations a trial depends on so the
// state machine can be tested without launchd, LaunchServices, or a real
// server process.
type HelperActivationEnv struct {
	Probe         func(ctx context.Context, sockPath string) (ServerStatus, error)
	NativeHealthy func(ctx context.Context, cfg Config, tag string) error
	StartTrial    func(ctx context.Context, job LaunchdJob) (stop func(), err error)
	Restart       func(ctx context.Context, cfg Config, tag string) error
	RefreshBundle func(ctx context.Context, appPath string)
	TrialTimeout  time.Duration
}

// helperActivationEnvOverride lets tests replace launchd and probing.
var HelperActivationEnvOverride func(Config) HelperActivationEnv

func helperActivationEnvFor(cfg Config) HelperActivationEnv {
	if HelperActivationEnvOverride != nil {
		return HelperActivationEnvOverride(cfg)
	}
	return defaultHelperActivationEnv(cfg)
}

func defaultHelperActivationEnv(cfg Config) HelperActivationEnv {
	return HelperActivationEnv{
		Probe: ProbeStatus,
		NativeHealthy: func(ctx context.Context, cfg Config, tag string) error {
			return probeRemoteHostHealthy(ctx, cfg, tag)
		},
		StartTrial: func(ctx context.Context, job LaunchdJob) (func(), error) {
			if helperUsesSetsid(cfg) {
				if err := detachSpawn(job); err != nil {
					return nil, err
				}
				return func() {
					stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					StopDetachedHelperAndWait(stopCtx, cfg)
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
				StopDetachedHelperAndWait(stopCtx, cfg)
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

// stopDetachedHelperAndWait terminates any helper recorded in runtime.json and
// waits until its PID has fully exited so bundle directories are never swapped
// or unlinked underneath a still-running executable.
func StopDetachedHelperAndWait(ctx context.Context, cfg Config) {
	rec, err := ReadRuntimeRecord(cfg.RuntimePath())
	if err != nil || rec.PID <= 0 || rec.PID == os.Getpid() || !ProcessAlive(rec.PID) {
		return
	}
	terminateProcess(rec.PID)
	for ProcessAlive(rec.PID) {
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
	if RemoteHostNativeExpected(cfg, tag) && !cli.SupportsFeature(FeatureRemoteHostStreamV1) {
		return errors.New("trial helper did not load the native desktop backend")
	}
	return nil
}

// remoteHostNativeExpected reports whether this upgrade must keep the native
// desktop backend. It is true when either the candidate or the version the
// endpoint is already running ships libRemotehost.dylib.
func RemoteHostNativeExpected(cfg Config, tag string) bool {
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
func RecoverPendingHelper(ctx context.Context, cfg Config, st *HelperActivationState) {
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
			if !helperStableIsRealBundle(cfg) || HelperStableTag(cfg) != pending {
				if backup, err := MaterializeHelperBundle(ctx, cfg, pending, env); err == nil {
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
	if !helperUsesSetsid(cfg) && HelperActivationEnvOverride == nil {
		_ = launchctlBootoutAndWaitLabel(stopCtx, launchdJobLabel(cfg.Endpoint)+HelperTrialLabelSuffix)
	}
	StopDetachedHelperAndWait(stopCtx, cfg)
	cancel()
	if strings.TrimSpace(st.Active) != "" {
		if !helperStableIsRealBundle(cfg) || HelperStableTag(cfg) != st.Active {
			if err := RestoreHelperBundle(ctx, cfg, st.Active, "", env); err != nil {
				st.Active = ""
			}
		}
	} else {
		_ = RestoreHelperBundle(ctx, cfg, "", "", env)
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
