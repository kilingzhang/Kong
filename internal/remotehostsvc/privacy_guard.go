//go:build !ios && !android

package remotehostsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	privacyRecoveryFilename = "privacy-recovery.json"
	privacyGuardReadyLine   = "READY"
	privacyGuardDisarmByte  = byte('D')

	envPrivacyGuardParentPID = "KONG_PRIVACY_GUARD_PARENT_PID"
	envPrivacyGuardRecord    = "KONG_PRIVACY_GUARD_RECORD"
	envPrivacyGuardPipeFD    = "KONG_PRIVACY_GUARD_PIPE_FD"
	envPrivacyGuardStdinPipe = "KONG_PRIVACY_GUARD_STDIN_PIPE"
)

func init() {
	kongd.RegisterPrivacyGuardProvider(kongd.PrivacyGuardProvider{
		NewManager: func(stateDir string, backend kongproto.RemoteHostPrivacyBackend) kongd.PrivacyGuardHandle {
			return NewPrivacyGuardManager(PrivacyGuardOptions{
				StateDir: stateDir,
				Backend:  backend,
			})
		},
		RecoverStale: RecoverStalePrivacyState,
	})
}

// PrivacyGuardOptions configures a PrivacyGuardManager instance.
type PrivacyGuardOptions struct {
	StateDir     string
	ParentPID    int
	Backend      kongproto.RemoteHostPrivacyBackend
	BuildCommand func(parentPID int, recordPath string) *exec.Cmd
	ReadyTimeout time.Duration
	CheckEvery   time.Duration
	Restore      func(context.Context, kongd.PrivacyRecoveryRecord) error
}

// PrivacyGuardManager coordinates recovery-first disk persistence and the
// out-of-process crash-recovery guard connected by an anonymous OS pipe.
type PrivacyGuardManager struct {
	mu         sync.Mutex
	opts       PrivacyGuardOptions
	recordPath string
	cmd        *exec.Cmd
	pipeW      *os.File
	pid        int
	doneCh     chan struct{}
}

// NewPrivacyGuardManager constructs a guard manager for one state directory.
func NewPrivacyGuardManager(opts PrivacyGuardOptions) *PrivacyGuardManager {
	if opts.ParentPID <= 0 {
		opts.ParentPID = os.Getpid()
	}
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = 5 * time.Second
	}
	if opts.CheckEvery <= 0 {
		opts.CheckEvery = 2 * time.Second
	}
	recordPath := ""
	if strings.TrimSpace(opts.StateDir) != "" {
		recordPath = filepath.Join(opts.StateDir, privacyRecoveryFilename)
	}
	return &PrivacyGuardManager{
		opts:       opts,
		recordPath: recordPath,
	}
}

// GuardPID returns the live privacy-guard child PID, or 0 when disarmed.
func (g *PrivacyGuardManager) GuardPID() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cmd == nil || g.doneCh == nil {
		return 0
	}
	select {
	case <-g.doneCh:
		return 0
	default:
		return g.pid
	}
}

// EnsureArmed atomically writes privacy-recovery.json (mode 0600) and confirms
// the crash-recovery guard child is alive and reading its anonymous pipe before
// any display, input, or audio mutation occurs.
func (g *PrivacyGuardManager) EnsureArmed(rec kongd.PrivacyRecoveryRecord) (int, error) {
	if g == nil || strings.TrimSpace(g.recordPath) == "" {
		return 0, errors.New("privacy-guard: state_dir is required")
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if rec.PID <= 0 {
		rec.PID = g.opts.ParentPID
	}
	if rec.StateDir == "" {
		rec.StateDir = g.opts.StateDir
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now().UTC()
	}
	if err := WritePrivacyRecoveryAtomic(g.recordPath, rec); err != nil {
		return 0, err
	}
	if g.cmd != nil && g.doneCh != nil {
		select {
		case <-g.doneCh:
			g.resetChildLocked()
		default:
			return g.pid, nil
		}
	}

	pid, err := g.spawnGuardLocked(rec.PID)
	if err != nil {
		_ = os.Remove(g.recordPath)
		return 0, err
	}
	return pid, nil
}

func (g *PrivacyGuardManager) spawnGuardLocked(parentPID int) (int, error) {
	pipeR, pipeW, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("privacy-guard: pipe: %w", err)
	}

	cmd, err := g.prepareGuardCommand(parentPID, pipeR)
	if err != nil {
		_ = pipeR.Close()
		_ = pipeW.Close()
		return 0, err
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = pipeR.Close()
		_ = pipeW.Close()
		return 0, fmt.Errorf("privacy-guard: stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		_ = pipeR.Close()
		_ = pipeW.Close()
		return 0, fmt.Errorf("privacy-guard: start failed: %w", err)
	}
	// Parent closes read end immediately so only the child holds pipeR open;
	// parent crash/SIGKILL closes pipeW and triggers instant EOF in the child.
	_ = pipeR.Close()

	doneCh := make(chan struct{})
	go func(c *exec.Cmd, ch chan struct{}) {
		_ = c.Wait()
		close(ch)
	}(cmd, doneCh)

	if err := waitGuardReady(stdout, doneCh, g.opts.ReadyTimeout); err != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = pipeW.Close()
		<-doneCh
		detail := strings.TrimSpace(stderrBuf.String())
		if detail != "" {
			return 0, fmt.Errorf("%w (%s)", err, detail)
		}
		return 0, err
	}

	g.cmd = cmd
	g.pipeW = pipeW
	g.pid = cmd.Process.Pid
	g.doneCh = doneCh
	return g.pid, nil
}

func (g *PrivacyGuardManager) prepareGuardCommand(parentPID int, pipeR *os.File) (*exec.Cmd, error) {
	var cmd *exec.Cmd
	if g.opts.BuildCommand != nil {
		cmd = g.opts.BuildCommand(parentPID, g.recordPath)
		if cmd == nil {
			return nil, errors.New("privacy-guard: BuildCommand returned nil")
		}
	} else {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("privacy-guard: resolve executable: %w", err)
		}
		args := []string{
			"__internal", "privacy-guard",
			"--parent-pid", strconv.Itoa(parentPID),
			"--record", g.recordPath,
			"--check-every", g.opts.CheckEvery.String(),
		}
		if runtime.GOOS == "windows" {
			args = append(args, "--stdin-pipe")
		} else {
			args = append(args, "--pipe-fd", "3")
		}
		cmd = exec.Command(exe, args...)
	}

	env := cmd.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	env = append(env,
		envPrivacyGuardParentPID+"="+strconv.Itoa(parentPID),
		envPrivacyGuardRecord+"="+g.recordPath,
	)
	if runtime.GOOS == "windows" {
		cmd.Stdin = pipeR
		env = append(env, envPrivacyGuardStdinPipe+"=1")
	} else {
		fd := 3 + len(cmd.ExtraFiles)
		cmd.ExtraFiles = append(cmd.ExtraFiles, pipeR)
		env = append(env, envPrivacyGuardPipeFD+"="+strconv.Itoa(fd))
	}
	cmd.Env = env
	outliveServer(cmd)
	return cmd, nil
}

func waitGuardReady(stdout io.Reader, doneCh <-chan struct{}, timeout time.Duration) error {
	readyCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == privacyGuardReadyLine {
				readyCh <- nil
				return
			}
		}
		if err := scanner.Err(); err != nil {
			readyCh <- fmt.Errorf("privacy-guard: handshake read: %w", err)
			return
		}
		readyCh <- errors.New("privacy-guard: exited before signaling readiness")
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-readyCh:
		return err
	case <-doneCh:
		select {
		case err := <-readyCh:
			return err
		default:
			return errors.New("privacy-guard: child terminated during handshake")
		}
	case <-timer.C:
		return errors.New("privacy-guard: readiness handshake timed out")
	}
}

// Disarm removes privacy-recovery.json first and sends the clean-disarm byte on
// the anonymous pipe so the guard exits without restoring hardware state.
func (g *PrivacyGuardManager) Disarm() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	var rmErr error
	if strings.TrimSpace(g.recordPath) != "" {
		if err := os.Remove(g.recordPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			rmErr = err
		}
	}
	pipeW := g.pipeW
	cmd := g.cmd
	doneCh := g.doneCh
	g.resetChildLocked()

	if pipeW != nil {
		_, _ = pipeW.Write([]byte{privacyGuardDisarmByte})
		_ = pipeW.Close()
	}
	if doneCh != nil {
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-doneCh:
		case <-timer.C:
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Kill()
				<-doneCh
			}
		}
		timer.Stop()
	}
	return rmErr
}

func (g *PrivacyGuardManager) resetChildLocked() {
	g.cmd = nil
	g.pipeW = nil
	g.pid = 0
	g.doneCh = nil
}

// WritePrivacyRecoveryAtomic atomically persists a recovery file with mode 0600.
func WritePrivacyRecoveryAtomic(path string, rec kongd.PrivacyRecoveryRecord) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("privacy-guard: mkdir %s: %w", dir, err)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("privacy-guard: marshal record: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".privacy-recovery-*.tmp")
	if err != nil {
		return fmt.Errorf("privacy-guard: temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanupTmp := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanupTmp()
		return fmt.Errorf("privacy-guard: chmod: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanupTmp()
		return fmt.Errorf("privacy-guard: write: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanupTmp()
		return fmt.Errorf("privacy-guard: sync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("privacy-guard: close: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("privacy-guard: rename: %w", err)
	}
	return nil
}

// RecoverStalePrivacyState restores and removes any leftover privacy-recovery.json
// left behind by a prior unexpected shutdown or power loss.
func RecoverStalePrivacyState(ctx context.Context, stateDir string, backend kongproto.RemoteHostPrivacyBackend) error {
	return recoverStalePrivacyStateWithHook(ctx, stateDir, backend, nil)
}

func recoverStalePrivacyStateWithHook(
	ctx context.Context,
	stateDir string,
	backend kongproto.RemoteHostPrivacyBackend,
	hook func(context.Context, kongd.PrivacyRecoveryRecord) error,
) error {
	if strings.TrimSpace(stateDir) == "" {
		return nil
	}
	path := filepath.Join(stateDir, privacyRecoveryFilename)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var rec kongd.PrivacyRecoveryRecord
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &rec); err != nil {
			_ = os.Remove(path)
			return fmt.Errorf("privacy-guard: parse stale record: %w", err)
		}
	}
	restoreErr := RestoreFromRecord(ctx, rec, backend, hook)
	if rmErr := os.Remove(path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) && restoreErr == nil {
		restoreErr = rmErr
	}
	return restoreErr
}

// RestoreFromRecord idempotently restores host display and speaker state.
func RestoreFromRecord(
	ctx context.Context,
	rec kongd.PrivacyRecoveryRecord,
	backend kongproto.RemoteHostPrivacyBackend,
	hook func(context.Context, kongd.PrivacyRecoveryRecord) error,
) error {
	if hook != nil {
		return hook(ctx, rec)
	}
	needModeRestore := rec.Mode != "" && rec.Mode != kongproto.RemoteHostPrivacyOff
	needMuteRestore := rec.HostMuted
	if !needModeRestore && !needMuteRestore {
		return nil
	}

	var ownedBackend kongproto.RemoteHostBackend
	if backend == nil {
		if nb, err := New(); err == nil && nb != nil {
			ownedBackend = nb
			defer func() { _ = ownedBackend.Close() }()
			if pb, ok := ownedBackend.(kongproto.RemoteHostPrivacyBackend); ok {
				backend = pb
			}
		}
	}
	if backend == nil {
		return nil
	}

	var firstErr error
	if needModeRestore {
		if _, err := backend.SetPrivacyMode(ctx, kongproto.RemoteHostPrivacyOff); err != nil {
			firstErr = err
		}
	}
	if needMuteRestore {
		if err := backend.SetHostAudioMute(ctx, rec.PrevHostMuted); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// PrivacyGuardRunConfig configures the `kong __internal privacy-guard` child loop.
type PrivacyGuardRunConfig struct {
	ParentPID  int
	RecordPath string
	PipeFD     int
	StdinPipe  bool
	CheckEvery time.Duration
	Backend    kongproto.RemoteHostPrivacyBackend
	Restore    func(context.Context, kongd.PrivacyRecoveryRecord) error
	Out        io.Writer
}

type guardPipeEvent struct {
	disarm bool
}

// RunPrivacyGuard blocks on the inherited anonymous pipe from parent kongd and
// performs immediate recovery on unexpected pipe EOF or parent process disappearance.
func RunPrivacyGuard(cfg PrivacyGuardRunConfig) int {
	applyGuardConfigEnv(&cfg)
	if cfg.ParentPID <= 0 || strings.TrimSpace(cfg.RecordPath) == "" {
		fmt.Fprintln(os.Stderr, "privacy-guard: --parent-pid and --record are required")
		return 2
	}
	if cfg.CheckEvery <= 0 {
		cfg.CheckEvery = 2 * time.Second
	}
	pipeR := openGuardPipeReader(cfg)
	if pipeR == nil {
		fmt.Fprintln(os.Stderr, "privacy-guard: pipe handle is unavailable")
		return 2
	}
	defer func() { _ = pipeR.Close() }()

	out := cfg.Out
	if out == nil {
		out = os.Stdout
	}
	if _, err := io.WriteString(out, privacyGuardReadyLine+"\n"); err != nil {
		return 1
	}

	pipeCh := make(chan guardPipeEvent, 1)
	go func() {
		buf := make([]byte, 1)
		n, _ := pipeR.Read(buf)
		pipeCh <- guardPipeEvent{disarm: n > 0 && buf[0] == privacyGuardDisarmByte}
	}()

	ticker := time.NewTicker(cfg.CheckEvery)
	defer ticker.Stop()

	for {
		select {
		case ev := <-pipeCh:
			if ev.disarm {
				return 0
			}
			return executeGuardRecovery(cfg)
		case <-ticker.C:
			if !isParentProcessAlive(cfg.ParentPID) {
				return executeGuardRecovery(cfg)
			}
		}
	}
}

func applyGuardConfigEnv(cfg *PrivacyGuardRunConfig) {
	if cfg.ParentPID <= 0 {
		if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(envPrivacyGuardParentPID))); err == nil {
			cfg.ParentPID = v
		}
	}
	if strings.TrimSpace(cfg.RecordPath) == "" {
		cfg.RecordPath = strings.TrimSpace(os.Getenv(envPrivacyGuardRecord))
	}
	if cfg.PipeFD <= 0 && !cfg.StdinPipe {
		if strings.TrimSpace(os.Getenv(envPrivacyGuardStdinPipe)) == "1" {
			cfg.StdinPipe = true
		} else if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(envPrivacyGuardPipeFD))); err == nil && v >= 3 {
			cfg.PipeFD = v
		}
	}
}

func openGuardPipeReader(cfg PrivacyGuardRunConfig) *os.File {
	if cfg.StdinPipe {
		return os.Stdin
	}
	if cfg.PipeFD >= 3 {
		return os.NewFile(uintptr(cfg.PipeFD), "privacy-guard-pipe")
	}
	return nil
}

func executeGuardRecovery(cfg PrivacyGuardRunConfig) int {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	restore := cfg.Restore
	if restore == nil {
		restore = func(ctx context.Context, rec kongd.PrivacyRecoveryRecord) error {
			// The curtain went with the server. What it hid must not stay open,
			// and neither must a computer that Kong opened.
			if rec.FoundLocked || rec.Mode != "" && rec.Mode != kongproto.RemoteHostPrivacyOff {
				lockScreen(ctx, cfg.Backend)
			}
			return RestoreFromRecord(ctx, rec, cfg.Backend, nil)
		}
	}
	err := recoverStalePrivacyStateWithHook(ctx, filepath.Dir(cfg.RecordPath), cfg.Backend, restore)
	if err != nil {
		fmt.Fprintf(os.Stderr, "privacy-guard: recovery failed: %v\n", err)
		return 1
	}
	return 0
}

// lockScreen locks the computer through backend, or through one of its own.
func lockScreen(ctx context.Context, backend kongproto.RemoteHostPrivacyBackend) {
	host, ok := backend.(interface{ LockScreen(context.Context) error })
	if !ok {
		own, err := New()
		if err != nil || own == nil {
			return
		}
		defer func() { _ = own.Close() }()
		if host, ok = own.(interface{ LockScreen(context.Context) error }); !ok {
			return
		}
	}
	if err := host.LockScreen(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "privacy-guard: lock failed: %v\n", err)
	}
}

func isParentProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		_, ok := resourcediag.ProcessCommandLine(pid)
		return ok
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
