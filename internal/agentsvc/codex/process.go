//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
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
		proc    *appserver.Process
		binPath string
		rootPID int
		profile agentproto.CodexProtocolProfile
		stderr  *agentsvc.StderrTail
		watch   bool
		err     error
	)

	configuredVer := ""
	if d.svc != nil {
		configuredVer = d.svc.ConfiguredCodexServerVersion()
	}

	switch {
	case d.svc != nil && d.svc.CodexTransportFactory() != nil:
		proc, binPath, profile, err = d.startMockFactoryProcess(ctx, d.svc.CodexTransportFactory(), configuredVer)
	case d.svc != nil:
		proc, binPath, rootPID, profile, stderr, err = d.spawnRealProcess(ctx)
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
	d.procState.extraSkillRoots = nil
	d.procState.extraSkillRootsSet = false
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
		d.svc.SyncCodexExtensionSkillRoots(ctx, "")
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
	d.procState.extraSkillRoots = nil
	d.procState.extraSkillRootsSet = false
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
	fallbackVer := firstNonEmpty(configuredVer, mockBinOrVer)
	profile := agentsvc.BuildProtocolProfile(agentproto.ParseCodexServerVersion("", fallbackVer))
	return proc, mockBinOrVer, profile, nil
}

func (d *Driver) spawnRealProcess(ctx context.Context) (*appserver.Process, string, int, agentproto.CodexProtocolProfile, *agentsvc.StderrTail, error) {
	binPath, env, err := d.svc.ResolveRuntimeEnvironment(ctx)
	if err != nil {
		return nil, "", 0, agentproto.CodexProtocolProfile{}, nil, err
	}
	probed := d.svc.ProbeProviderBinaryVersion(ctx, binPath, env)
	stderr := agentsvc.NewStderrTail(8192)
	proc, err := appserver.StartProcess(ctx, &appserver.ProcessOptions{
		BinaryPath:       binPath,
		Env:              env,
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
		return nil, binPath, 0, agentproto.CodexProtocolProfile{}, stderr, fmt.Errorf("start codex app-server: %w", err)
	}
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	initResp, err := proc.Initialize(initCtx)
	cancel()
	if err != nil {
		_ = proc.Close()
		return nil, binPath, 0, agentproto.CodexProtocolProfile{}, stderr, fmt.Errorf("initialize codex app-server: %w", err)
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
	return proc, binPath, proc.PID(), profile, stderr, nil
}

func (d *Driver) watchProcess(proc *appserver.Process) {
	waitErr := proc.Wait()
	if d.resourceEvent != nil && proc.PID() > 0 {
		d.resourceEvent(resourcediag.Event{Kind: "root_exit", Group: agentproto.EngineCodex, PID: proc.PID()})
	}

	d.mu.Lock()
	wasCurrent := d.procState.proc == proc && !d.closed
	var unsubs []func()
	var stderrTail *agentsvc.StderrTail
	if wasCurrent {
		d.procState.proc = nil
		d.procState.rootPID = 0
		d.procState.needsRecycle = false
		d.procState.forceRecycle = false
		d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseIdle}
		stderrTail = d.procState.childStderr
		d.procState.childStderr = nil
		unsubs = d.procState.unsubs
		d.procState.unsubs = nil
		d.procState.loadedThreads = make(map[string]bool)
		d.procState.pendingLocalReverts = make(map[string]time.Time)
		d.procState.devInstrBySession = make(map[string]devInstrAttachment)
		d.procState.extraSkillRoots = nil
		d.procState.extraSkillRootsSet = false
		if st := d.attachedClients[proc.Client]; st != nil {
			unsubs = append(unsubs, st.unsubs...)
			delete(d.attachedClients, proc.Client)
		}
	}
	d.mu.Unlock()

	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	if !wasCurrent || d.svc == nil {
		return
	}
	tail := ""
	if stderrTail != nil {
		tail = stderrTail.Tail()
	}
	d.svc.OnCodexDaemonExited(agentsvc.FormatDaemonExitError(waitErr), tail, waitErr == nil)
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
	if d.svc != nil && d.svc.ActiveTurnCount() > 0 {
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
	unsubs := d.procState.unsubs
	if proc.Client != nil {
		if st := d.attachedClients[proc.Client]; st != nil {
			unsubs = append(unsubs, st.unsubs...)
			delete(d.attachedClients, proc.Client)
		}
	}
	d.procState.proc = nil
	d.procState.rootPID = 0
	d.procState.needsRecycle = false
	d.procState.forceRecycle = false
	d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseIdle}
	d.procState.binPath = ""
	d.procState.unsubs = nil
	d.procState.loadedThreads = make(map[string]bool)
	d.procState.pendingLocalReverts = make(map[string]time.Time)
	d.procState.devInstrBySession = make(map[string]devInstrAttachment)
	d.procState.extraSkillRoots = nil
	d.procState.extraSkillRootsSet = false
	d.mu.Unlock()

	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	if d.svc != nil {
		d.svc.InvalidateSkillsCache()
	}
	_ = proc.Close()
	return true, false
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

// OnSessionDeleted deletes all Codex native threads associated with sess upstream.
func (d *Driver) OnSessionDeleted(ctx context.Context, sess agentproto.Session) {
	proc, _, ok := d.currentProc()
	for _, pt := range sess.ProviderThreads {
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
