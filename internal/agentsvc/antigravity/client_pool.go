//go:build !ios && !android

package antigravity

import (
	"bytes"
	"context"
	"errors"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func (d *Driver) overlayAntigravityDetachedToolOutputs(threadID string, turns []agentproto.HydrateTurn) {
	if strings.TrimSpace(threadID) == "" || len(turns) == 0 {
		return
	}
	d.agy.rt.mu.Lock()
	byTool := d.agy.rt.detachedTools[threadID]
	if len(byTool) == 0 {
		d.agy.rt.mu.Unlock()
		return
	}
	liveByTool := make(map[string]agentproto.TurnItem, len(byTool))
	for id, ref := range byTool {
		if ref != nil && (ref.item.Output != "" || ref.item.Kind == "subagent") {
			liveByTool[id] = agentsvc.CloneTurnItem(ref.item)
		}
	}
	d.agy.rt.mu.Unlock()
	if len(liveByTool) == 0 {
		return
	}
	for i := range turns {
		for j := range turns[i].Items {
			it := &turns[i].Items[j]
			live, ok := liveByTool[it.ID]
			if !ok {
				continue
			}
			if live.Kind == "subagent" {
				it.Status = live.Status
				it.CompletedAtMs = live.CompletedAtMs
				it.DurationMs = live.DurationMs
				if len(live.Subagents) > 0 {
					it.Subagents = append([]agentproto.SubagentStateMeta(nil), live.Subagents...)
				}
			}
			if len(live.Output) > len(it.Output) {
				it.Output = live.Output
			}
		}
	}
}

func (ts *agyActiveTurnState) hasOpenForegroundTools() bool {
	if ts == nil {
		return false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.hasOpenForegroundToolsLocked()
}

type agySessionApprovalMemory struct {
	allowCommands bool
	allowEdits    bool
}

func (d *Driver) cleanupAntigravitySessionRuntime(ctx context.Context, sessionID, threadID string) {
	var cancels []context.CancelFunc
	d.agy.rt.mu.Lock()
	if sessionID != "" {
		delete(d.agy.rt.sessionApprovals, sessionID)
	}
	var curClient *agyACPClient
	if threadID != "" {
		curClient = d.antigravityClientForThreadLocked(threadID)
		if ts := d.agy.rt.activeTurns[threadID]; ts != nil {
			ts.cancelRequested.Store(true)
			if ts.cancelPrompt != nil {
				cancels = append(cancels, ts.cancelPrompt)
			}
			delete(d.agy.rt.activeTurns, threadID)
		}
		delete(d.agy.rt.loadedSessions, threadID)
		for _, ref := range d.agy.rt.detachedTools[threadID] {
			if ref != nil && ref.tailCancel != nil {
				cancels = append(cancels, ref.tailCancel)
			}
		}
		delete(d.agy.rt.detachedTools, threadID)
	}
	d.agy.rt.mu.Unlock()
	d.svc.CheckpointBackgroundWork(false)
	for _, cancel := range cancels {
		cancel()
	}

	if curClient != nil && threadID != "" {
		if ctx == nil {
			ctx = context.Background()
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = curClient.SessionClose(rpcCtx, threadID)
		cancel()
	}
}

func (d *Driver) antigravitySessionMediaDir(sessionID string) string {
	if strings.TrimSpace(d.svc.StateDir()) == "" || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	cleanKey := agentsvc.CleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return filepath.Join(filepath.Clean(d.svc.StateDir()), "pasted-images", cleanKey)
}

func (d *Driver) ensureAntigravityClient(ctx context.Context, projectRoot string) (*agyACPClient, error) {
	return d.ensureAntigravityClientForMode(ctx, projectRoot, true)
}

func (d *Driver) ensureAntigravityClientForMode(ctx context.Context, projectRoot string, wantSkipPermissions bool) (*agyACPClient, error) {
	wantDir := strings.TrimSpace(projectRoot)
	binVer := ""
	if d.agy.rt.connFactory == nil {
		binVer = d.binaryStatus(ctx).InstalledVersion
	}

	resolveSlotLocked := func() (useSkipPerms bool, slot **agyACPClient) {
		useSkipPerms = wantSkipPermissions && !d.agy.rt.skipPermsUnsupported && antigravitySupportsSkipPermissions(binVer)
		if useSkipPerms {
			return true, &d.agy.rt.client
		}
		return false, &d.agy.rt.restrictedClient
	}

	d.agy.rt.mu.Lock()
	if d.agy.rt.closing {
		d.agy.rt.mu.Unlock()
		return nil, errors.New("service closed")
	}
	_, slotPtr := resolveSlotLocked()
	if cur := *slotPtr; cur != nil {
		if !d.antigravityClientNeedsRespawnLocked(cur, wantDir) || d.antigravityClientHasWorkLocked(cur, time.Now()) {
			d.agy.rt.mu.Unlock()
			return cur, nil
		}
	}
	d.agy.rt.mu.Unlock()

	// Serialize client startup under agySpawnMu so concurrent callers share one child process per permission class.
	d.agy.rt.spawnMu.Lock()
	defer d.agy.rt.spawnMu.Unlock()

	// Reconcile any expired pending-wakeup grace windows against the conversation DB before
	// deciding whether it is safe to recycle an existing client for a different workspace.
	bgBusy := d.hasAntigravityBackgroundWork(time.Now())

	var (
		staleClient    *agyACPClient
		staleCandidate *agyACPClient
		staleThreadIDs []string
		pinnedClient   *agyACPClient
	)
	d.agy.rt.mu.Lock()
	if d.agy.rt.closing {
		d.agy.rt.mu.Unlock()
		return nil, errors.New("service closed")
	}
	useSkipPerms, slotPtr := resolveSlotLocked()
	if cur := *slotPtr; cur != nil {
		if !d.antigravityClientNeedsRespawnLocked(cur, wantDir) || bgBusy || d.antigravityClientHasWorkLocked(cur, time.Now()) {
			d.agy.rt.mu.Unlock()
			return cur, nil
		}
		staleCandidate = cur
	}
	authCfg := d.agy.auth.persisted
	acct := d.computeAntigravityAccountLocked()
	d.agy.rt.mu.Unlock()

	if staleCandidate != nil {
		switch d.antigravityClientServiceState(staleCandidate) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			// Keep the process unless a completed probe proves no listener exists.
			pinnedClient = staleCandidate
		default:
			d.agy.rt.mu.Lock()
			if d.agy.rt.closing {
				d.agy.rt.mu.Unlock()
				return nil, errors.New("service closed")
			}
			if *slotPtr == staleCandidate && !bgBusy &&
				!d.antigravityClientHasWorkLocked(staleCandidate, time.Now()) {
				staleClient = staleCandidate
				*slotPtr = nil
				for tid, meta := range d.agy.rt.loadedSessions {
					if meta.client == staleClient || meta.client == nil {
						staleThreadIDs = append(staleThreadIDs, tid)
						delete(d.agy.rt.loadedSessions, tid)
					}
				}
			} else if *slotPtr == staleCandidate {
				cur := staleCandidate
				d.agy.rt.mu.Unlock()
				return cur, nil
			} else if cur := *slotPtr; cur != nil {
				d.agy.rt.mu.Unlock()
				return cur, nil
			}
			d.agy.rt.mu.Unlock()
		}
	}

	if pinnedClient != nil {
		d.setAntigravityClientPinned(pinnedClient, true)
		d.agy.rt.mu.Lock()
		d.agy.rt.restartPending = true
		d.agy.rt.mu.Unlock()
		d.scheduleAntigravityServicePinRecheck()
		return pinnedClient, nil
	}
	if staleClient != nil {
		d.setAntigravityThreadIDsPinned(staleThreadIDs, false)
		_ = staleClient.Close()
	}
	if issue := antigravityAuthConfigIssue(authCfg); issue != "" {
		return nil, errors.New(issue)
	}
	if !acct.SignedIn {
		return nil, errors.New("Antigravity authentication required. Sign in to Google Antigravity first.")
	}

	client, err := d.spawnAntigravityClientForSlot(ctx, authCfg, wantDir, binVer, useSkipPerms)
	if err != nil && useSkipPerms && isAntigravityUnsupportedSkipPermissionsErr(err) {
		d.agy.rt.mu.Lock()
		d.agy.rt.skipPermsUnsupported = true
		existingRestricted := d.agy.rt.restrictedClient
		d.agy.rt.mu.Unlock()
		if existingRestricted != nil {
			return existingRestricted, nil
		}
		useSkipPerms = false
		client, err = d.spawnAntigravityClientForSlot(ctx, authCfg, wantDir, binVer, false)
	}
	if err != nil {
		d.agy.rt.mu.Lock()
		d.agy.auth.lastErr = err.Error()
		d.agy.rt.mu.Unlock()
		return nil, err
	}

	return d.authenticateAndCommitAntigravityClient(ctx, client, authCfg, useSkipPerms)
}

func (d *Driver) spawnAntigravityClientForSlot(ctx context.Context, authCfg persistedAntigravityAuth, wantDir, binVer string, skipPerms bool) (*agyACPClient, error) {
	var (
		exePath string
		baseEnv []string
		release func()
		err     error
	)
	if d.agy.rt.connFactory != nil {
		exePath = "agy"
		baseEnv, _ = d.svc.BuildBaseEnvironment(ctx)
		release = func() {}
	} else {
		exePath, baseEnv, release, err = d.AcquireAntigravityBinary(ctx)
		if err != nil {
			return nil, err
		}
	}

	slotName := "antigravity-acp"
	if !skipPerms {
		slotName = "antigravity-acp-restricted"
	}
	spec, cleanupTmp, err := d.prepareAntigravitySpawnSpecWithSlot(exePath, baseEnv, authCfg, wantDir, skipPerms, slotName)
	if err != nil {
		release()
		return nil, err
	}
	d.svc.ConfigureAntigravityResourceHook(&spec)
	var releaseOnce sync.Once
	releaseAll := func() {
		releaseOnce.Do(func() {
			if cleanupTmp != nil {
				cleanupTmp()
			}
			if release != nil {
				release()
			}
		})
	}

	var spawned *agyACPClient
	client, err := startAntigravityACPClient(ctx, agyACPClientOptions{
		Spec:            spec,
		ResourceEvent:   d.svc.RecordResourceEvent,
		ClientVersion:   d.svc.ServiceVersion(),
		RuntimeVersion:  binVer,
		ClientFileReads: true,
		ReleaseLease:    releaseAll,
		ConnFactory:     d.agy.rt.connFactory,
		OnSessionUpdate: d.handleAntigravitySessionUpdate,
		OnPermission:    d.handleAntigravityPermissionRequest,
		OnElicitation:   d.handleAntigravityElicitationRequest,
		OnReadTextFile:  d.handleAntigravityReadTextFile,
		OnDisconnected: func(discErr error) {
			d.setAntigravityClientPinned(spawned, false)
			var abortOutOfTurn []*agyActiveTurnState
			var detachedThreads []string
			d.agy.rt.mu.Lock()
			isClosed := d.agy.rt.closing
			if d.agy.rt.client == spawned || d.agy.rt.restrictedClient == spawned {
				abortOutOfTurn, detachedThreads = d.detachAntigravityClientLocked(spawned)
				if discErr != nil && !isClosed {
					d.agy.auth.lastErr = discErr.Error()
				}
			}
			d.agy.rt.mu.Unlock()
			for _, ts := range abortOutOfTurn {
				ts.requestOutOfTurnFinish("disconnected")
			}
			for _, tid := range detachedThreads {
				d.settleAntigravityDetachedTools(tid, "failed")
			}
			if !isClosed {
				d.svc.CheckpointBackgroundWork(false)
				d.maybeBroadcastAntigravityStatus(context.Background())
			}
		},
	})
	if err != nil {
		return nil, err
	}
	spawned = client
	return client, nil
}

func (d *Driver) authenticateAndCommitAntigravityClient(ctx context.Context, client *agyACPClient, authCfg persistedAntigravityAuth, useSkipPerms bool) (*agyACPClient, error) {
	authCtx, authCancel := context.WithTimeout(ctx, 20*time.Second)
	authRes, authErr := client.AuthenticateWithInfo(authCtx, authCfg.Method)
	authCancel()
	if authErr != nil {
		_ = client.Close()
		var cacheToRemove string
		d.agy.rt.mu.Lock()
		d.agy.auth.lastErr = authErr.Error()
		if isAntigravityAuthRequiredError(authErr) {
			cacheToRemove = d.clearAntigravityAccountMetadataLocked(authErr)
		}
		d.agy.rt.mu.Unlock()
		if cacheToRemove != "" {
			_ = os.Remove(cacheToRemove)
		}
		d.maybeBroadcastAntigravityStatus(context.Background())
		return nil, authErr
	}

	d.agy.rt.mu.Lock()
	if d.agy.rt.closing {
		d.agy.rt.mu.Unlock()
		_ = client.Close()
		return nil, errors.New("service closed")
	}
	if useSkipPerms {
		d.agy.rt.client = client
	} else {
		d.agy.rt.restrictedClient = client
	}
	d.agy.auth.lastErr = ""
	d.agy.auth.signedInMem = true
	authChanged := false
	if !d.agy.auth.persisted.SignedIn || d.agy.auth.persisted.ExplicitLoggedOut {
		d.agy.auth.persisted.SignedIn = true
		d.agy.auth.persisted.ExplicitLoggedOut = false
		authChanged = true
	}
	if tierName := authRes.TierName(); tierName != "" && strings.TrimSpace(d.agy.auth.persisted.AccountLabel) == "" {
		d.agy.auth.persisted.AccountLabel = tierName
		authChanged = true
	}
	if authChanged {
		_ = d.saveAntigravityAuthLocked()
	}
	d.agy.rt.mu.Unlock()

	d.maybeBroadcastAntigravityStatus(ctx)
	return client, nil
}

func isSafeAntigravityThreadID(threadID string) bool {
	tid := strings.TrimSpace(threadID)
	return tid != "" && !strings.ContainsAny(tid, `/\`) && !strings.Contains(tid, "..")
}

func (d *Driver) recycleAntigravityClientIf(target *agyACPClient, excludeThreadID string) (restarted, deferred bool) {
	if target == nil {
		return false, false
	}
	servicePinned := d.antigravityClientHasDetachedService(target)
	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var detachedThreadIDs []string
	var matched, busyWithOthers, closeExcluded bool
	d.agy.rt.mu.Lock()
	if d.agy.rt.client == target || d.agy.rt.restrictedClient == target {
		matched = true
		if servicePinned {
			// Keep the shared agy process alive; it owns a user service.
		} else if d.antigravityClientHasOtherWorkLocked(target, excludeThreadID, time.Now()) {
			busyWithOthers = true
			if excludeThreadID != "" {
				if meta, ok := d.agy.rt.loadedSessions[excludeThreadID]; ok && (meta.client == target || meta.client == nil) {
					closeExcluded = meta.client == target
					delete(d.agy.rt.loadedSessions, excludeThreadID)
				}
			}
		} else {
			for tid, meta := range d.agy.rt.loadedSessions {
				if meta.client == target || meta.client == nil {
					detachedThreadIDs = append(detachedThreadIDs, tid)
				}
			}
			abortOutOfTurn, detachedThreads = d.detachAntigravityClientLocked(target)
		}
	}
	d.agy.rt.mu.Unlock()
	if !matched {
		return false, false
	}
	if servicePinned {
		d.setAntigravityClientPinned(target, true)
		d.agy.rt.mu.Lock()
		d.agy.rt.restartPending = true
		d.agy.rt.mu.Unlock()
		d.scheduleAntigravityServicePinRecheck()
		d.svc.DiagEvent("antigravity", "client.recycle_skipped_service", map[string]any{
			"thread_id": excludeThreadID,
		})
		return false, true
	}
	if busyWithOthers {
		d.svc.DiagEvent("antigravity", "client.recycle_skipped_busy", map[string]any{
			"thread_id": excludeThreadID,
		})
		if closeExcluded {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = target.SessionClose(closeCtx, excludeThreadID)
			cancel()
		}
		return false, true
	}
	d.setAntigravityThreadIDsPinned(detachedThreadIDs, false)
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		d.settleAntigravityDetachedTools(tid, "failed")
	}
	d.svc.CheckpointBackgroundWork(false)
	go func() { _ = target.Close() }()
	return true, false
}

// recycleAntigravityClient tears down both client slots. Clients that own a
// user listener are kept alive and pinned; their replacement is deferred until
// the service stops.
func (d *Driver) recycleAntigravityClient() (restarted, deferred bool) {
	var candidates []*agyACPClient
	d.agy.rt.mu.Lock()
	if d.agy.rt.client != nil {
		candidates = append(candidates, d.agy.rt.client)
	}
	if d.agy.rt.restrictedClient != nil {
		candidates = append(candidates, d.agy.rt.restrictedClient)
	}
	d.agy.rt.mu.Unlock()

	var clients []*agyACPClient
	for _, client := range candidates {
		switch d.antigravityClientServiceState(client) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			d.setAntigravityClientPinned(client, true)
			d.scheduleAntigravityServicePinRecheck()
			if d.svc != nil {
				d.svc.DiagEvent("antigravity", "client.recycle_deferred_service", map[string]any{
					"pid": client.pipes.PID,
				})
			}
			deferred = true
		default:
			clients = append(clients, client)
		}
	}
	d.agy.rt.mu.Lock()
	d.agy.rt.restartPending = deferred
	d.agy.rt.mu.Unlock()
	if len(clients) == 0 {
		return false, deferred
	}

	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var threadIDs []string
	d.agy.rt.mu.Lock()
	for _, client := range clients {
		if d.agy.rt.client != client && d.agy.rt.restrictedClient != client {
			continue
		}
		for tid, meta := range d.agy.rt.loadedSessions {
			if meta.client == client {
				threadIDs = append(threadIDs, tid)
			}
		}
		abort, detached := d.detachAntigravityClientLocked(client)
		abortOutOfTurn = append(abortOutOfTurn, abort...)
		detachedThreads = append(detachedThreads, detached...)
	}
	d.agy.rt.mu.Unlock()
	d.setAntigravityThreadIDsPinned(threadIDs, false)
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		d.settleAntigravityDetachedTools(tid, "failed")
	}
	d.svc.CheckpointBackgroundWork(false)
	for _, cur := range clients {
		go func(c *agyACPClient) { _ = c.Close() }(cur)
	}
	return true, deferred
}

func (d *Driver) closeAntigravityRuntime() {
	d.cancelActiveAntigravityLoginFlow(false)
	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var clients []*agyACPClient
	var threadIDs []string
	var turnDone []<-chan struct{}
	d.agy.rt.mu.Lock()
	d.agy.rt.closing = true
	if d.agy.rt.servicePinRecheck != nil {
		d.agy.rt.servicePinRecheck.Stop()
		d.agy.rt.servicePinRecheck = nil
	}
	if d.agy.rt.client != nil {
		clients = append(clients, d.agy.rt.client)
		d.agy.rt.client = nil
	}
	if d.agy.rt.restrictedClient != nil {
		clients = append(clients, d.agy.rt.restrictedClient)
		d.agy.rt.restrictedClient = nil
	}
	for tid, meta := range d.agy.rt.loadedSessions {
		if meta.client != nil && slices.Contains(clients, meta.client) {
			threadIDs = append(threadIDs, tid)
		}
	}
	d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	for _, ts := range d.agy.rt.activeTurns {
		if ts == nil {
			continue
		}
		turnDone = append(turnDone, ts.doneCh)
		if ts.isOutOfTurn {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for _, done := range d.agy.rt.finishing {
		turnDone = append(turnDone, done)
	}
	for tid := range d.agy.rt.detachedTools {
		detachedThreads = append(detachedThreads, tid)
	}
	d.agy.rt.mu.Unlock()
	d.setAntigravityThreadIDsPinned(threadIDs, false)
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		d.settleAntigravityDetachedTools(tid, "failed")
	}
	for _, cur := range clients {
		_ = cur.Close()
	}
	// Give interrupted turns one shared window to write their partial history before Store.Close.
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for _, done := range turnDone {
		select {
		case <-done:
		case <-timer.C:
			return
		}
	}
}

func initResultAgentVersion(initRes agyInitResult, runtimeVer string) string {
	infoVer := ""
	if initRes.Info != nil {
		infoVer = initRes.Info.Version
	}
	return normalizeAntigravityVersionString(agentsvc.FirstNonEmptyString(initRes.AgentInfo.Version, infoVer, runtimeVer))
}

// antigravityAppendsSystemPrompt matches T3 Code AntigravityAcpSupport.antigravityAppendsSystemPrompt:
// emit `_meta.antigravity.systemPrompt.append` only when `initialize` advertises it.
func antigravityAppendsSystemPrompt(initRes agyInitResult) bool {
	if initRes.AgentCapabilities.Meta == nil {
		return false
	}
	agyMeta, ok := initRes.AgentCapabilities.Meta["antigravity"].(map[string]any)
	if !ok {
		return false
	}
	sysPrompt, ok := agyMeta["systemPrompt"].(map[string]any)
	if !ok {
		return false
	}
	flag, _ := sysPrompt["append"].(bool)
	return flag
}

// agyKongMCPServerName names Kong's own tool server in session/new and session/resume.
const agyKongMCPServerName = "kong-ctrlmcp"

// agyEagerMCPServersRelease is the first agy that lazy-loads client MCP servers behind
// `call_mcp_tool` unless `_meta.antigravity.eagerMcpServers` names them (T3 Code #56001).
const agyEagerMCPServersRelease = "1.5.26"

// buildAntigravitySessionMeta matches T3 Code antigravitySessionMeta. Kong's own tool server is
// loaded eagerly so the model sees its tools directly; the user's servers stay lazy.
func buildAntigravitySessionMeta(initRes agyInitResult, runtimeVer, creationInstructions string, mcpServers []map[string]any) map[string]any {
	agyMeta := map[string]any{}
	if antigravityAppendsSystemPrompt(initRes) {
		if instr := strings.TrimSpace(creationInstructions); instr != "" {
			agyMeta["systemPrompt"] = map[string]any{"append": instr}
		}
	}
	normVer := initResultAgentVersion(initRes, runtimeVer)
	if normVer != "" && agentsvc.CompareSemverStrings(normVer, agyEagerMCPServersRelease) >= 0 {
		for _, srv := range mcpServers {
			if name, _ := srv["name"].(string); name == agyKongMCPServerName {
				agyMeta["eagerMcpServers"] = []string{agyKongMCPServerName}
				break
			}
		}
	}
	if len(agyMeta) == 0 {
		return nil
	}
	return map[string]any{"antigravity": agyMeta}
}

func canonicalizeAntigravityClientReadPath(targetPath string) (string, error) {
	cleaned := filepath.Clean(targetPath)
	cur := cleaned
	var suffix []string
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", &agyRPCError{Code: -32602, Message: "Dangling symlink cannot be resolved"}
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", &agyRPCError{Code: -32602, Message: "Cannot resolve target path"}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", &agyRPCError{Code: -32602, Message: "Cannot resolve target path"}
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

func isWithinCanonicalRoot(canonTarget, canonRoot string) bool {
	if canonTarget == "" || canonRoot == "" {
		return false
	}
	rel, err := filepath.Rel(canonRoot, canonTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func sliceAntigravityReadLines(text string, line *int, limit *int) string {
	if line == nil && limit == nil {
		return text
	}
	lines := strings.Split(text, "\n")
	start := 0
	if line != nil && *line > 1 {
		start = *line - 1
	}
	if start >= len(lines) {
		return ""
	}
	end := len(lines)
	if limit != nil {
		if *limit <= 0 {
			return ""
		}
		if start+*limit < end {
			end = start + *limit
		}
	}
	return strings.Join(lines[start:end], "\n")
}

func (d *Driver) handleAntigravityReadTextFile(_ context.Context, req agyReadTextFileRequest) (agyReadTextFileResponse, error) {
	rawPath := strings.TrimSpace(req.Path)
	if rawPath == "" || !filepath.IsAbs(rawPath) {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path must be absolute"}
	}
	if req.Line != nil && *req.Line < 1 {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "line must be >= 1"}
	}
	if req.Limit != nil && *req.Limit < 0 {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "limit must be >= 0"}
	}

	activeTurn, canonTarget, err := d.resolveAntigravityReadTarget(req.SessionID, rawPath)
	if err != nil {
		return agyReadTextFileResponse{}, err
	}

	raw, err := d.readVerifiedAntigravityUTF8File(activeTurn, rawPath, canonTarget)
	if err != nil {
		return agyReadTextFileResponse{}, err
	}

	if activeTurn != nil {
		d.completeMatchedAntigravityClientRead(activeTurn, rawPath, canonTarget)
	}

	return agyReadTextFileResponse{
		Content: sliceAntigravityReadLines(string(raw), req.Line, req.Limit),
	}, nil
}

func (d *Driver) resolveAntigravityReadTarget(sessionID, rawPath string) (*agyActiveTurnState, string, error) {
	threadID := strings.TrimSpace(sessionID)
	d.agy.rt.mu.Lock()
	activeTurn := d.agy.rt.activeTurns[threadID]
	var fallbackDir string
	if c := d.antigravityClientForThreadLocked(threadID); c != nil && c.spec.Dir != "" && c.spec.Dir != c.spec.ProfileDir {
		fallbackDir = c.spec.Dir
	}
	d.agy.rt.mu.Unlock()

	var roots []string
	var kongSessionID string
	if activeTurn != nil {
		kongSessionID = activeTurn.sessionID
		if strings.TrimSpace(activeTurn.projectRoot) != "" {
			roots = append(roots, activeTurn.projectRoot)
		}
	}
	if len(roots) == 0 && threadID != "" {
		snap := d.svc.Store().Snapshot()
		for _, sess := range snap.Sessions {
			if sess.ActiveNativeThreadID() == threadID {
				kongSessionID = sess.ID
				for _, proj := range snap.Projects {
					if proj.ID == sess.ProjectID && strings.TrimSpace(proj.RootPath) != "" {
						roots = append(roots, proj.RootPath)
						break
					}
				}
				break
			}
		}
	}
	if len(roots) == 0 && fallbackDir != "" {
		roots = append(roots, fallbackDir)
	}
	if mediaDir := d.antigravitySessionMediaDir(kongSessionID); mediaDir != "" {
		roots = append(roots, mediaDir)
	}
	if len(roots) == 0 {
		return nil, "", &agyRPCError{Code: -32602, Message: "Path is outside the session workspace"}
	}

	canonTarget, err := canonicalizeAntigravityClientReadPath(rawPath)
	if err != nil {
		return nil, "", err
	}
	allowed := false
	for _, r := range roots {
		canonRoot, rErr := canonicalizeAntigravityClientReadPath(r)
		if rErr == nil && isWithinCanonicalRoot(canonTarget, canonRoot) {
			allowed = true
			break
		}
	}
	if !allowed {
		d.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, "", &agyRPCError{Code: -32602, Message: "Path is outside the session workspace"}
	}
	return activeTurn, canonTarget, nil
}

func (d *Driver) readVerifiedAntigravityUTF8File(activeTurn *agyActiveTurnState, rawPath, canonTarget string) ([]byte, error) {
	info, statErr := os.Stat(canonTarget)
	if statErr != nil {
		d.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, &agyRPCError{Code: -32002, Message: "File not found"}
		}
		return nil, &agyRPCError{Code: -32602, Message: statErr.Error()}
	}
	if !info.Mode().IsRegular() {
		d.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: "Path is not a regular file"}
	}
	if info.Size() > agyMaxClientReadBytes {
		d.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: "File exceeds maximum readable size (8 MiB)"}
	}

	f, openErr := os.Open(canonTarget)
	if openErr != nil {
		d.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		if errors.Is(openErr, os.ErrNotExist) {
			return nil, &agyRPCError{Code: -32002, Message: "File not found"}
		}
		return nil, &agyRPCError{Code: -32602, Message: openErr.Error()}
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, agyMaxClientReadBytes+1))
	_ = f.Close()
	if readErr != nil {
		d.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: readErr.Error()}
	}
	if int64(len(raw)) > agyMaxClientReadBytes {
		d.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: "File exceeds maximum readable size (8 MiB)"}
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		d.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: "Binary or non-UTF-8 file cannot be read as text"}
	}
	return raw, nil
}

func (d *Driver) completeMatchedAntigravityClientRead(activeTurn *agyActiveTurnState, rawPath, canonTarget string) {
	activeTurn.touchActivity()
	cleanRaw := filepath.Clean(rawPath)
	cleanCanon := filepath.Clean(canonTarget)

	var completedItem *agentproto.TurnItem
	activeTurn.mu.Lock()
	matchedIdx := -1
	for i, open := range activeTurn.openClientReads {
		if open.cleanPath == cleanRaw || open.cleanPath == cleanCanon {
			matchedIdx = i
			break
		}
	}
	if matchedIdx >= 0 {
		matched := activeTurn.openClientReads[matchedIdx]
		activeTurn.openClientReads = append(activeTurn.openClientReads[:matchedIdx], activeTurn.openClientReads[matchedIdx+1:]...)
		if activeTurn.repairedClientReadIDs == nil {
			activeTurn.repairedClientReadIDs = make(map[string]bool)
		}
		activeTurn.repairedClientReadIDs[matched.toolCallID] = true
		if idx, ok := activeTurn.toolIdxByID[matched.toolCallID]; ok && idx >= 0 && idx < len(activeTurn.items) {
			it := &activeTurn.items[idx]
			if it.Status != "completed" {
				it.Status = "completed"
				if it.DurationMs <= 0 {
					it.DurationMs = d.svc.TakeThoughtDurationMs(activeTurn.sessionID, activeTurn.turnID, it.ID)
				}
				cp := agentsvc.CloneTurnItem(*it)
				completedItem = &cp
			}
		}
	} else {
		if activeTurn.servedReadPaths == nil {
			activeTurn.servedReadPaths = make(map[string]int)
		}
		activeTurn.servedReadPaths[cleanRaw]++
		if cleanCanon != cleanRaw {
			activeTurn.servedReadPaths[cleanCanon]++
		}
	}
	activeTurn.mu.Unlock()

	if completedItem != nil {
		cp := agentsvc.CloneTurnItem(*completedItem)
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:       "item_completed",
			SessionID:  activeTurn.sessionID,
			ThreadID:   activeTurn.threadID,
			TurnID:     activeTurn.turnID,
			ItemID:     cp.ID,
			Status:     cp.Kind,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
		d.svc.ObserveStep(context.Background(), activeTurn.sessionID, agentsvc.StepEvent{
			TurnID:   activeTurn.turnID,
			ItemID:   cp.ID,
			Kind:     agentsvc.StepKindToolCall,
			ToolName: agentsvc.FirstNonEmptyString(cp.ToolName, cp.Kind),
			Output:   cp.Output,
		})
	}
}
