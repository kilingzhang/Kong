//go:build !ios && !android

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
	"kong/internal/redact"
	"kong/internal/resourcediag"
)

type devInstrAttachment struct {
	threadID string
	text     string
}

type driverProcState struct {
	proc                *appserver.Process
	binPath             string
	rootPID             int
	cliMarker           string
	startedAtUnix       int64
	needsRecycle        bool
	forceRecycle        bool
	childStderr         *agentsvc.StderrTail
	serverProfile       agentproto.CodexProtocolProfile
	unsubs              []func()
	loadedThreads       map[string]bool
	pendingLocalReverts map[string]time.Time
	devInstrBySession   map[string]devInstrAttachment
	extraSkillRoots     []string
	extraSkillRootsSet  bool
	threadClosedWaiters map[string][]chan struct{}
}

func (d *Driver) currentProc() (*appserver.Process, string, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || d.procState.proc == nil {
		return nil, "", false
	}
	return d.procState.proc, d.procState.binPath, true
}

// ProtocolProfile returns the negotiated Codex protocol profile.
func (d *Driver) ProtocolProfile() agentproto.CodexProtocolProfile {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.procState.serverProfile
}

// EnsureProcessReady starts or reuses the shared Codex app-server process.
func (d *Driver) EnsureProcessReady(ctx context.Context) error {
	_, _, _, err := d.ensureProcess(ctx)
	return err
}

// IsThreadLoaded reports whether threadID is marked loaded in the shared process.
func (d *Driver) IsThreadLoaded(threadID string) bool {
	if threadID == "" {
		return false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.procState.loadedThreads[threadID]
}

func (d *Driver) markThreadLoaded(threadID string) {
	if threadID == "" {
		return
	}
	d.mu.Lock()
	if d.procState.loadedThreads == nil {
		d.procState.loadedThreads = make(map[string]bool)
		d.procState.pendingLocalReverts = make(map[string]time.Time)
	}
	d.procState.loadedThreads[threadID] = true
	d.mu.Unlock()
}

func (d *Driver) unmarkThreadLoaded(threadID string) {
	if threadID == "" {
		return
	}
	d.mu.Lock()
	delete(d.procState.loadedThreads, threadID)
	d.mu.Unlock()
}

const localRevertSuppressTTL = 5 * time.Second

func (d *Driver) noteLocalThreadRevert(threadID string) {
	if threadID == "" {
		return
	}
	now := time.Now()
	d.mu.Lock()
	if d.procState.pendingLocalReverts == nil {
		d.procState.pendingLocalReverts = make(map[string]time.Time)
	} else {
		for k, exp := range d.procState.pendingLocalReverts {
			if !now.Before(exp) {
				delete(d.procState.pendingLocalReverts, k)
			}
		}
	}
	d.procState.pendingLocalReverts[threadID] = now.Add(localRevertSuppressTTL)
	d.mu.Unlock()
}

func (d *Driver) clearLocalThreadRevert(threadID string) {
	if threadID == "" {
		return
	}
	d.mu.Lock()
	delete(d.procState.pendingLocalReverts, threadID)
	d.mu.Unlock()
}

func (d *Driver) consumeLocalThreadRevert(threadID string) bool {
	if threadID == "" {
		return false
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.procState.pendingLocalReverts) == 0 {
		return false
	}
	for k, exp := range d.procState.pendingLocalReverts {
		if !now.Before(exp) {
			delete(d.procState.pendingLocalReverts, k)
		}
	}
	_, ok := d.procState.pendingLocalReverts[threadID]
	if ok {
		delete(d.procState.pendingLocalReverts, threadID)
	}
	return ok
}

func (d *Driver) ensureProcess(ctx context.Context) (*appserver.Process, string, int, error) {
	if d.procFn != nil {
		return d.ensureCustomProviderProcess(ctx)
	}
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return nil, "", 0, errors.New("codex driver closed")
	}
	if d.procState.proc != nil {
		proc, binPath, rootPID := d.procState.proc, d.procState.binPath, d.procState.rootPID
		d.mu.RUnlock()
		return proc, binPath, rootPID, nil
	}
	d.mu.RUnlock()

	var (
		proc      *appserver.Process
		binPath   string
		rootPID   int
		cliMarker string
		startedAt int64
		profile   agentproto.CodexProtocolProfile
		stderr    *agentsvc.StderrTail
		watch     bool
		err       error
	)

	configuredVer := ""
	if d.svc != nil {
		configuredVer = d.svc.ConfiguredCodexServerVersion()
	}

	switch {
	case d.svc != nil && d.svc.CodexTransportFactory() != nil:
		proc, binPath, profile, err = d.startMockFactoryProcess(ctx, d.svc.CodexTransportFactory(), configuredVer)
	case d.svc != nil:
		startedAt = time.Now().Unix() - 1
		proc, binPath, rootPID, cliMarker, profile, stderr, err = d.spawnRealProcess(ctx)
		watch = true
	default:
		return nil, "", 0, errors.New("codex driver process provider is not configured")
	}
	if err != nil {
		return nil, binPath, 0, err
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = proc.Close()
		return nil, binPath, 0, errors.New("codex driver closed")
	}
	if d.procState.proc != nil {
		existing, existingBin, existingPID := d.procState.proc, d.procState.binPath, d.procState.rootPID
		d.mu.Unlock()
		_ = proc.Close()
		return existing, existingBin, existingPID, nil
	}
	if rootPID <= 0 && proc != nil && proc.PID() > 0 {
		rootPID = proc.PID()
	}
	d.procState.proc = proc
	d.procState.rootPID = rootPID
	d.procState.cliMarker = cliMarker
	d.procState.startedAtUnix = startedAt
	d.procState.needsRecycle = false
	d.procState.forceRecycle = false
	d.procState.childStderr = stderr
	d.procState.serverProfile = profile
	if binPath != "" {
		d.procState.binPath = binPath
	}
	d.procState.loadedThreads = make(map[string]bool)
	d.procState.pendingLocalReverts = make(map[string]time.Time)
	d.procState.devInstrBySession = make(map[string]devInstrAttachment)
	finalPath := d.procState.binPath
	d.mu.Unlock()

	if err := d.ensureClientReady(ctx, proc); err != nil {
		return nil, finalPath, rootPID, err
	}

	if d.svc != nil {
		resCB := d.resourceEvent
		if resCB != nil && proc.PID() > 0 {
			resCB(resourcediag.Event{Kind: "root_start", Group: agentproto.EngineCodex, PID: proc.PID()})
		}
		d.svc.ClearCachedCodexModels()
		d.svc.ResetThreadToolConfigs()
	}
	if watch {
		go d.watchProcess(proc)
	}
	return proc, finalPath, rootPID, nil
}

func (d *Driver) ensureCustomProviderProcess(ctx context.Context) (*appserver.Process, string, int, error) {
	d.mu.RLock()
	closed := d.closed
	curProc := d.procState.proc
	curBin := d.procState.binPath
	curPID := d.procState.rootPID
	d.mu.RUnlock()
	if closed {
		return nil, "", 0, errors.New("codex driver closed")
	}

	nextProc, nextPID, err := d.procFn(ctx)
	if err != nil {
		return nil, "", 0, err
	}
	if nextProc == nil {
		return nil, "", 0, errors.New("codex driver process provider returned nil")
	}
	if nextProc == curProc {
		return curProc, curBin, curPID, nil
	}

	configuredVer := ""
	if d.svc != nil {
		configuredVer = d.svc.ConfiguredCodexServerVersion()
	}
	profile := agentsvc.BuildProtocolProfile(agentproto.ParseCodexServerVersion("", configuredVer))
	if nextProc.OwnsTransport() {
		if _, initErr := nextProc.Initialize(ctx); initErr != nil {
			_ = nextProc.Close()
			return nil, "", 0, initErr
		}
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = nextProc.Close()
		return nil, "", 0, errors.New("codex driver closed")
	}
	var oldUnsubs []func()
	if d.procState.proc != nil && d.procState.proc.Client != nil {
		if st := d.attachedClients[d.procState.proc.Client]; st != nil {
			oldUnsubs = append(oldUnsubs, st.unsubs...)
			delete(d.attachedClients, d.procState.proc.Client)
		}
	}
	if nextPID <= 0 && nextProc.PID() > 0 {
		nextPID = nextProc.PID()
	}
	d.procState.proc = nextProc
	d.procState.rootPID = nextPID
	d.procState.serverProfile = profile
	d.procState.loadedThreads = make(map[string]bool)
	d.procState.pendingLocalReverts = make(map[string]time.Time)
	d.procState.devInstrBySession = make(map[string]devInstrAttachment)
	finalPath := d.procState.binPath
	d.mu.Unlock()

	for _, u := range oldUnsubs {
		if u != nil {
			u()
		}
	}
	if err := d.ensureClientReady(ctx, nextProc); err != nil {
		return nil, finalPath, nextPID, err
	}
	return nextProc, finalPath, nextPID, nil
}

func (d *Driver) startMockFactoryProcess(
	ctx context.Context,
	factory agentsvc.CodexMockTransportFactory,
	configuredVer string,
) (*appserver.Process, string, agentproto.CodexProtocolProfile, error) {
	tr, mockBinOrVer, err := factory(ctx)
	if err != nil {
		return nil, "", agentproto.CodexProtocolProfile{}, err
	}
	if tr == nil {
		return nil, "", agentproto.CodexProtocolProfile{}, errors.New("codex mock transport factory returned nil")
	}
	proc := wrapMockJSONRPCTransport(tr, func(method string, handlerErr error) {
		if d.svc != nil {
			d.svc.DiagEvent("agent", "sdk.handler_error", map[string]any{
				"method": method,
				"error":  redact.Line(handlerErr.Error()),
			})
		}
	})
	fallbackVer := agentsvc.FirstNonEmptyTrimmed(configuredVer, mockBinOrVer)
	profile := agentsvc.BuildProtocolProfile(agentproto.ParseCodexServerVersion("", fallbackVer))
	return proc, mockBinOrVer, profile, nil
}

func (d *Driver) spawnRealProcess(ctx context.Context) (*appserver.Process, string, int, string, agentproto.CodexProtocolProfile, *agentsvc.StderrTail, error) {
	binPath, env, err := d.svc.ResolveRuntimeEnvironment(ctx)
	if err != nil {
		return nil, "", 0, "", agentproto.CodexProtocolProfile{}, nil, err
	}
	cliMarker := agentsvc.NewEntityID("cli")
	procEnv := agentsvc.ReplaceOrSetEnv(env, "KONG_CODEX_CLI", cliMarker)
	probed := d.svc.ProbeProviderBinaryVersion(ctx, binPath, procEnv)
	probedVer := agentproto.ParseCodexServerVersion("", probed.Raw)
	var extraArgs []string
	if probedVer.Known && probedVer.AtLeast(0, 154, 0) {
		extraArgs = []string{"-c", "thread_unload_delay_secs=0"}
	}
	stderr := agentsvc.NewStderrTail(8192)
	proc, err := appserver.StartProcess(ctx, &appserver.ProcessOptions{
		BinaryPath:       binPath,
		Env:              procEnv,
		ExtraArgs:        extraArgs,
		InitializeParams: BuildInitializeParams(d.svc.ServiceVersion(), probed),
		Stderr:           stderr,
		ClientOptions: []appserver.ClientOption{
			appserver.WithHandlerErrorCallback(func(method string, handlerErr error) {
				d.svc.DiagEvent("agent", "sdk.handler_error", map[string]any{
					"method": method,
					"error":  redact.Line(handlerErr.Error()),
				})
			}),
		},
	})
	if err != nil {
		return nil, binPath, 0, "", agentproto.CodexProtocolProfile{}, stderr, fmt.Errorf("start codex app-server: %w", err)
	}
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	initResp, err := proc.Initialize(initCtx)
	cancel()
	if err != nil {
		_ = proc.Close()
		return nil, binPath, 0, "", agentproto.CodexProtocolProfile{}, stderr, fmt.Errorf("initialize codex app-server: %w", err)
	}
	ver := agentproto.ParseCodexServerVersion(initResp.UserAgent, probed.Raw)
	profile := agentsvc.BuildProtocolProfile(ver)
	d.svc.DiagEvent("agent", "appserver.start", map[string]any{
		"binary":      redact.Line(binPath),
		"cli_version": strings.TrimSpace(probed.Raw),
		"user_agent":  redact.Line(initResp.UserAgent),
		"mode":        profile.Mode,
		"server_ver":  ver.Raw,
		"paginated":   profile.UsePaginatedHydration,
	})
	return proc, binPath, proc.PID(), "KONG_CODEX_CLI=" + cliMarker, profile, stderr, nil
}

func (d *Driver) watchProcess(proc *appserver.Process) {
	waitErr := proc.Wait()
	if d.resourceEvent != nil && proc.PID() > 0 {
		d.resourceEvent(resourcediag.Event{Kind: "root_exit", Group: agentproto.EngineCodex, PID: proc.PID()})
	}

	d.mu.Lock()
	wasCurrent := d.procState.proc == proc && !d.closed
	var (
		unsubs        []func()
		closedWaiters []chan struct{}
		stderrTail    *agentsvc.StderrTail
		rootPID       int
		cliMarker     string
		killFn        = d.killFn
		psFn          = d.psFn
	)
	if wasCurrent {
		rootPID, cliMarker, stderrTail, unsubs, closedWaiters = d.resetProcStateLocked(proc)
	}
	d.mu.Unlock()

	for _, ch := range closedWaiters {
		close(ch)
	}

	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	if rootPID <= 0 && proc != nil {
		rootPID = proc.PID()
	}
	agentsvc.ReapDaemonTree(context.Background(), rootPID, cliMarker, psFn, killFn)
	if proc != nil {
		_ = proc.Close()
	}
	if !wasCurrent {
		return
	}
	tail := ""
	if stderrTail != nil {
		tail = stderrTail.Tail()
	}
	d.onDaemonProcessExited(agentsvc.FormatDaemonExitError(waitErr), tail, waitErr == nil)
}

// RunningProcessInfo reports live daemon state for binary upgrade coordination.
func (d *Driver) RunningProcessInfo() (running bool, binPath string, forceRecycle bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	running = d.procState.proc != nil && !d.closed
	return running, d.procState.binPath, d.procState.forceRecycle
}

// NotifyBinaryPathChanged marks the active process for deferred recycle when the binary path changed.
func (d *Driver) NotifyBinaryPathChanged(binPath string, resolveFailed, forceRecycle bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.procState.proc == nil || d.closed {
		return false
	}
	if forceRecycle {
		d.procState.forceRecycle = true
		d.procState.needsRecycle = true
		return true
	}
	if resolveFailed {
		return false
	}
	if d.procState.binPath == "" || !sameFilePath(d.procState.binPath, binPath) {
		d.procState.needsRecycle = true
		return true
	}
	return false
}

// RecycleIdleProcess tears down the idle app-server process (unless inside is non-empty and does not match).
func (d *Driver) RecycleIdleProcess(onlyIfInside string) (recycled bool, deferred bool) {
	return d.recycleProcess(onlyIfInside, false)
}

// RestartRuntime implements agentsvc.RuntimeRestarter. Without force it only recycles
// when no turn is active; with force it tears the app-server down regardless so newly
// saved settings apply on the next turn.
func (d *Driver) RestartRuntime(force bool) (restarted bool, deferred bool) {
	return d.recycleProcess("", force)
}

func (d *Driver) recycleProcess(onlyIfInside string, force bool) (recycled bool, deferred bool) {
	if !force && d.svc != nil && d.svc.ActiveTurnCount() > 0 {
		return false, true
	}
	d.mu.Lock()
	proc := d.procState.proc
	binPath := d.procState.binPath
	if proc == nil || d.closed {
		d.mu.Unlock()
		return false, false
	}
	if onlyIfInside != "" && !isPathInsideDirectory(binPath, onlyIfInside) {
		d.mu.Unlock()
		return false, false
	}
	d.mu.Unlock()

	switch d.codexServiceState() {
	case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
		d.mu.Lock()
		if !d.closed && d.procState.proc == proc {
			d.procState.needsRecycle = true
		}
		d.mu.Unlock()
		d.setCodexServicePinned(true)
		if d.svc != nil {
			d.svc.DiagEvent("codex", "process.recycle_deferred_service", map[string]any{
				"force": force,
			})
		}
		return false, true
	}

	d.mu.Lock()
	if d.procState.proc != proc || d.closed {
		d.mu.Unlock()
		return false, false
	}
	rootPID, cliMarker, _, unsubs, closedWaiters := d.resetProcStateLocked(proc)
	killFn := d.killFn
	psFn := d.psFn
	d.procState.binPath = ""
	d.mu.Unlock()
	d.setCodexServicePinned(false)

	for _, ch := range closedWaiters {
		close(ch)
	}
	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	if d.svc != nil {
		d.svc.InvalidateSkillsCache()
	}
	_ = proc.Close()
	agentsvc.ReapDaemonTree(context.Background(), rootPID, cliMarker, psFn, killFn)
	return true, false
}

const appServerRPCTimeout = 2 * time.Minute

func (d *Driver) effectiveRPCTimeout() time.Duration {
	if d != nil && d.rpcTimeout > 0 {
		return d.rpcTimeout
	}
	return appServerRPCTimeout
}

func (d *Driver) resetProcStateLocked(proc *appserver.Process) (rootPID int, cliMarker string, stderrTail *agentsvc.StderrTail, unsubs []func(), closedWaiters []chan struct{}) {
	rootPID = d.procState.rootPID
	cliMarker = d.procState.cliMarker
	stderrTail = d.procState.childStderr
	unsubs = d.procState.unsubs
	if proc != nil && proc.Client != nil {
		if st := d.attachedClients[proc.Client]; st != nil {
			unsubs = append(unsubs, st.unsubs...)
			delete(d.attachedClients, proc.Client)
		}
	}
	d.procState.proc = nil
	d.procState.rootPID = 0
	d.procState.cliMarker = ""
	d.procState.startedAtUnix = 0
	d.procState.needsRecycle = false
	d.procState.forceRecycle = false
	d.procState.childStderr = nil
	d.procState.unsubs = nil
	d.procState.loadedThreads = make(map[string]bool)
	d.procState.pendingLocalReverts = make(map[string]time.Time)
	d.procState.devInstrBySession = make(map[string]devInstrAttachment)
	d.procState.extraSkillRoots = nil
	d.procState.extraSkillRootsSet = false
	d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseIdle}
	closedWaiters = d.clearThreadClosedWaitersLocked()
	return rootPID, cliMarker, stderrTail, unsubs, closedWaiters
}

func (d *Driver) clearThreadClosedWaitersLocked() []chan struct{} {
	if len(d.procState.threadClosedWaiters) == 0 {
		return nil
	}
	var out []chan struct{}
	for _, list := range d.procState.threadClosedWaiters {
		out = append(out, list...)
	}
	d.procState.threadClosedWaiters = nil
	return out
}

func (d *Driver) registerThreadClosedWaiter(threadID string) (chan struct{}, func()) {
	ch := make(chan struct{})
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		close(ch)
		return ch, func() {}
	}
	d.mu.Lock()
	if d.procState.threadClosedWaiters == nil {
		d.procState.threadClosedWaiters = make(map[string][]chan struct{})
	}
	d.procState.threadClosedWaiters[tid] = append(d.procState.threadClosedWaiters[tid], ch)
	d.mu.Unlock()
	cancel := func() {
		d.mu.Lock()
		list := d.procState.threadClosedWaiters[tid]
		for i, c := range list {
			if c == ch {
				list = slices.Delete(list, i, i+1)
				break
			}
		}
		if len(list) == 0 {
			delete(d.procState.threadClosedWaiters, tid)
		} else {
			d.procState.threadClosedWaiters[tid] = list
		}
		d.mu.Unlock()
	}
	return ch, cancel
}

func (d *Driver) signalThreadClosed(threadID string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	d.mu.Lock()
	list := d.procState.threadClosedWaiters[tid]
	delete(d.procState.threadClosedWaiters, tid)
	d.mu.Unlock()
	for _, ch := range list {
		close(ch)
	}
}

func (d *Driver) unsubscribeAndAwaitClosed(ctx context.Context, proc *appserver.Process, threadID string) (protocol.ThreadUnsubscribeResponse, error) {
	if proc == nil || proc.Client == nil || strings.TrimSpace(threadID) == "" {
		return protocol.ThreadUnsubscribeResponse{}, nil
	}
	ch, cancel := d.registerThreadClosedWaiter(threadID)
	defer cancel()
	resp, err := withAppServerDeadline(d, ctx, proc, "thread/unsubscribe", func(rpcCtx context.Context) (protocol.ThreadUnsubscribeResponse, error) {
		return proc.Client.Thread.Unsubscribe(rpcCtx, protocol.ThreadUnsubscribeParams{
			ThreadID: threadID,
		})
	})
	if err != nil || resp.Status != protocol.ThreadUnsubscribeStatusUnsubscribed {
		return resp, err
	}
	waitDur := 25 * time.Millisecond
	if proc.PID() > 0 {
		waitDur = 5 * time.Second
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	case <-ctx.Done():
	}
	return resp, nil
}

func withAppServerDeadline[T any](d *Driver, ctx context.Context, proc *appserver.Process, opName string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := appServerRPCTimeout
	if d != nil {
		timeout = d.effectiveRPCTimeout()
	}
	callerBoundDeadline := false
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem < timeout {
			timeout = rem
			callerBoundDeadline = true
		}
	}
	if timeout <= 0 {
		timeout = time.Millisecond
	}
	rpcCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type rpcResult struct {
		val T
		err error
	}
	done := make(chan rpcResult, 1)
	go func() {
		v, err := fn(rpcCtx)
		done <- rpcResult{val: v, err: err}
	}()

	select {
	case r := <-done:
		if r.err != nil && !callerBoundDeadline && ctx.Err() == nil && errors.Is(r.err, context.DeadlineExceeded) && errors.Is(rpcCtx.Err(), context.DeadlineExceeded) {
			if d != nil {
				d.retireWedgedProcess(proc, opName)
			}
		}
		return r.val, r.err
	case <-rpcCtx.Done():
		if !callerBoundDeadline && ctx.Err() == nil && errors.Is(rpcCtx.Err(), context.DeadlineExceeded) {
			if d != nil {
				d.retireWedgedProcess(proc, opName)
			}
			return zero, fmt.Errorf("%s timed out after %s; retired unresponsive codex app-server: %w", opName, timeout, rpcCtx.Err())
		}
		return zero, rpcCtx.Err()
	}
}

func (d *Driver) retireWedgedProcess(proc *appserver.Process, opName string) {
	if d == nil || proc == nil {
		return
	}
	// A wedged app-server may still be keeping a user-started dev server or MCP
	// listener alive. Never tear the tree down until a completed probe proves
	// that no listener remains; an unavailable probe is not proof.
	switch d.codexServiceState() {
	case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
		d.mu.Lock()
		if !d.closed && d.procState.proc == proc {
			d.procState.needsRecycle = true
		}
		d.mu.Unlock()
		d.setCodexServicePinned(true)
		if d.svc != nil {
			d.svc.DiagEvent("codex", "process.retire_deferred_service", map[string]any{
				"operation": opName,
			})
		}
		return
	}
	d.mu.Lock()
	if d.closed || d.procState.proc != proc {
		d.mu.Unlock()
		return
	}
	rootPID, cliMarker, stderrTail, unsubs, closedWaiters := d.resetProcStateLocked(proc)
	killFn := d.killFn
	psFn := d.psFn
	d.procState.binPath = ""
	d.mu.Unlock()

	for _, ch := range closedWaiters {
		close(ch)
	}
	for _, u := range unsubs {
		if u != nil {
			u()
		}
	}
	if rootPID <= 0 {
		rootPID = proc.PID()
	}
	_ = proc.Close()
	agentsvc.ReapDaemonTree(context.Background(), rootPID, cliMarker, psFn, killFn)
	tail := ""
	if stderrTail != nil {
		tail = stderrTail.Tail()
	}
	d.onDaemonProcessExited(fmt.Sprintf("codex app-server timed out during %s", opName), tail, false)
}

func (d *Driver) readStdioMcpServerNames(ctx context.Context, proc *appserver.Process, cwd string) ([]string, bool) {
	if d == nil || proc == nil || proc.Client == nil || proc.Client.Config == nil {
		return nil, false
	}
	params := protocol.ConfigReadParams{}
	if trimmed := strings.TrimSpace(cwd); trimmed != "" {
		params.Cwd = protocol.Ptr(trimmed)
	}
	resp, err := withAppServerDeadline(d, ctx, proc, "config/read", func(rpcCtx context.Context) (protocol.ConfigReadResponse, error) {
		return proc.Client.Config.Read(rpcCtx, params)
	})
	if err != nil || resp.Config == nil {
		return nil, false
	}
	var names []string
	for name, raw := range resp.Config.McpServers {
		if isEnabledStdioMcpServer(raw) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, true
}

func isEnabledStdioMcpServer(raw json.RawMessage) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	var entry struct {
		Command string `json:"command"`
		URL     string `json:"url"`
		Enabled *bool  `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return false
	}
	if entry.Enabled != nil && !*entry.Enabled {
		return false
	}
	return strings.TrimSpace(entry.Command) != "" && strings.TrimSpace(entry.URL) == ""
}

// HasPendingRecycle reports whether a binary update flagged the process for recycle.
func (d *Driver) HasPendingRecycle() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.procState.proc != nil && !d.closed && (d.procState.needsRecycle || d.procState.forceRecycle)
}

// AbortSessionResources interrupts the active turn on threadID and cleans background terminals.
func (d *Driver) AbortSessionResources(ctx context.Context, sessionID, threadID, turnID string) error {
	if d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	proc, _, live := d.currentProc()
	if !live {
		if turnID != "" || d.svc.HasActiveOrStartingTurn(sessionID) {
			return errors.New("active Codex turn has no live connection")
		}
		return nil
	}
	if turnID != "" {
		d.svc.MarkAncestorTurnInterrupted(threadID, turnID)
		if _, err := proc.Client.Turn.Interrupt(ctx, protocol.TurnInterruptParams{
			ThreadID: threadID,
			TurnID:   turnID,
		}); err != nil {
			return err
		}
	}
	if err := d.svc.WaitForResourceTurnStop(ctx, sessionID); err != nil {
		return err
	}
	if !d.IsThreadLoaded(threadID) {
		return nil
	}
	return proc.Client.Thread.CleanBackgroundTerminals(ctx, protocol.ThreadBackgroundTerminalsCleanParams{
		ThreadID: threadID,
	})
}

// VerifyThreadResumable ensures the original thread can still be resumed cleanly on the server.
func (d *Driver) VerifyThreadResumable(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error {
	if d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	p := proj
	p.RootPath = d.svc.ResolveSessionCwd(sess, proj)
	_, _, _, err = d.ensureThreadForSessionWithMCP(ctx, codexThreadEnsureParams{
		proc:                 proc,
		sess:                 sess,
		proj:                 p,
		model:                sess.UserSelection.Model,
		effort:               sess.UserSelection.Effort,
		runtimeMode:          sess.RuntimeMode,
		keepExistingDevInstr: true,
	})
	return err
}

// OnSessionRenamed mirrors session title updates upstream on Codex.
func (d *Driver) OnSessionRenamed(ctx context.Context, sess agentproto.Session, title string) {
	tid := sess.ActiveNativeThreadID()
	if tid == "" {
		return
	}
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	_, _ = proc.Client.Thread.SetName(rpcCtx, protocol.ThreadSetNameParams{
		ThreadID: tid,
		Name:     title,
	})
	cancel()
}

// OnSessionArchived archives the upstream Codex thread when a Kong session archives.
func (d *Driver) OnSessionArchived(ctx context.Context, sess agentproto.Session) {
	tid := sess.ActiveNativeThreadID()
	if tid == "" {
		return
	}
	d.unmarkThreadLoaded(tid)
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	_, _ = proc.Client.Thread.Archive(rpcCtx, protocol.ThreadArchiveParams{ThreadID: tid})
	cancel()
}

// OnSessionUnarchived unarchives the upstream Codex thread when a Kong session unarchives.
func (d *Driver) OnSessionUnarchived(ctx context.Context, sess agentproto.Session) {
	tid := sess.ActiveNativeThreadID()
	if tid == "" {
		return
	}
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if _, err := proc.Client.Thread.Unarchive(rpcCtx, protocol.ThreadUnarchiveParams{ThreadID: tid}); err == nil {
		d.markThreadLoaded(tid)
	}
	cancel()
}

// OnSessionDeleted deletes all Codex native threads associated with sess upstream,
// including the earlier threads a bot chat set aside.
func (d *Driver) OnSessionDeleted(ctx context.Context, sess agentproto.Session) {
	proc, _, ok := d.currentProc()
	for _, pt := range slices.Concat(sess.EarlierThreads, sess.ProviderThreads) {
		if !strings.EqualFold(strings.TrimSpace(pt.Driver), agentproto.DriverCodex) {
			continue
		}
		tid := strings.TrimSpace(pt.NativeThreadID)
		if tid == "" {
			continue
		}
		d.unmarkThreadLoaded(tid)
		if ok && proc != nil && proc.Client != nil {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.Delete(rpcCtx, protocol.ThreadDeleteParams{ThreadID: tid})
			cancel()
		}
	}
}

func sameFilePath(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil && absA == absB {
		return true
	}
	realA, rErrA := filepath.EvalSymlinks(a)
	realB, rErrB := filepath.EvalSymlinks(b)
	return rErrA == nil && rErrB == nil && realA == realB
}

func isPathInsideDirectory(targetPath, dirPath string) bool {
	if targetPath == "" || dirPath == "" {
		return false
	}
	resolve := func(p string) string {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = filepath.Clean(p)
		}
		if realP, err := filepath.EvalSymlinks(abs); err == nil {
			return realP
		}
		return abs
	}
	t := resolve(targetPath)
	d := resolve(dirPath)
	rel, err := filepath.Rel(d, t)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
