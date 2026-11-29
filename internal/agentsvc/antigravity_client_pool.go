//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func (s *Service) backgroundTaskStatesBySession() map[string]sessionBackgroundState {
	var states map[string]sessionBackgroundState
	if provStates := s.providerBackgroundStatesBySession(); len(provStates) > 0 {
		states = make(map[string]sessionBackgroundState, len(provStates))
		for sid, pst := range provStates {
			if pst.count > 0 || pst.wakeupPending {
				states[sid] = pst
			}
		}
	}
	s.agy.rt.mu.Lock()
	defer s.agy.rt.mu.Unlock()
	if !s.hasAnyAntigravityClientLocked() || (len(s.agy.rt.detachedTools) == 0 && len(s.agy.rt.loadedSessions) == 0) {
		return states
	}
	for _, byTool := range s.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID != "" {
				if states == nil {
					states = make(map[string]sessionBackgroundState, len(s.agy.rt.detachedTools))
				}
				st := states[ref.sessionID]
				st.count++
				if ref.stalledSinceMs > 0 && (st.stalledSinceMs == 0 || ref.stalledSinceMs < st.stalledSinceMs) {
					st.stalledSinceMs = ref.stalledSinceMs
				}
				st.stall = pickEarlierSessionStall(st.stall, ref.stallState)
				states[ref.sessionID] = st
			}
		}
	}
	now := time.Now()
	for _, meta := range s.agy.rt.loadedSessions {
		if meta.pendingWakeupSessionID != "" && now.Before(meta.pendingWakeupUntil) {
			if states == nil {
				states = make(map[string]sessionBackgroundState, 1)
			}
			st := states[meta.pendingWakeupSessionID]
			st.wakeupPending = true
			states[meta.pendingWakeupSessionID] = st
		}
	}
	return states
}

func (s *Service) backgroundTaskStateForSession(sessionID string) sessionBackgroundState {
	if strings.TrimSpace(sessionID) == "" {
		return sessionBackgroundState{}
	}
	var st sessionBackgroundState
	if pst := s.providerBackgroundState(sessionID); pst.count > 0 || pst.wakeupPending {
		st.count += pst.count
		st.wakeupPending = st.wakeupPending || pst.wakeupPending
	}
	s.agy.rt.mu.Lock()
	defer s.agy.rt.mu.Unlock()
	if !s.hasAnyAntigravityClientLocked() || (len(s.agy.rt.detachedTools) == 0 && len(s.agy.rt.loadedSessions) == 0) {
		return st
	}
	for _, byTool := range s.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				st.count++
				if ref.stalledSinceMs > 0 && (st.stalledSinceMs == 0 || ref.stalledSinceMs < st.stalledSinceMs) {
					st.stalledSinceMs = ref.stalledSinceMs
				}
				st.stall = pickEarlierSessionStall(st.stall, ref.stallState)
			}
		}
	}
	now := time.Now()
	for _, meta := range s.agy.rt.loadedSessions {
		if meta.pendingWakeupSessionID == sessionID && now.Before(meta.pendingWakeupUntil) {
			st.wakeupPending = true
			break
		}
	}
	return st
}

func (s *Service) overlayAntigravityDetachedToolOutputs(threadID string, turns []agentproto.HydrateTurn) {
	if strings.TrimSpace(threadID) == "" || len(turns) == 0 {
		return
	}
	s.agy.rt.mu.Lock()
	byTool := s.agy.rt.detachedTools[threadID]
	if len(byTool) == 0 {
		s.agy.rt.mu.Unlock()
		return
	}
	liveByTool := make(map[string]agentproto.TurnItem, len(byTool))
	for id, ref := range byTool {
		if ref != nil && (ref.item.Output != "" || ref.item.Kind == "subagent") {
			liveByTool[id] = cloneTurnItem(ref.item)
		}
	}
	s.agy.rt.mu.Unlock()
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

func validSessionHistoryKey(sessionID string) string {
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return cleanKey
}

func (s *Service) cleanupAntigravitySessionRuntime(ctx context.Context, sessionID, threadID string) {
	var cancels []context.CancelFunc
	s.agy.rt.mu.Lock()
	if sessionID != "" {
		delete(s.agy.rt.sessionApprovals, sessionID)
	}
	var curClient *agyACPClient
	if threadID != "" {
		curClient = s.antigravityClientForThreadLocked(threadID)
		if ts := s.agy.rt.activeTurns[threadID]; ts != nil {
			ts.cancelRequested.Store(true)
			if ts.cancelPrompt != nil {
				cancels = append(cancels, ts.cancelPrompt)
			}
			delete(s.agy.rt.activeTurns, threadID)
		}
		delete(s.agy.rt.loadedSessions, threadID)
		for _, ref := range s.agy.rt.detachedTools[threadID] {
			if ref != nil && ref.tailCancel != nil {
				cancels = append(cancels, ref.tailCancel)
			}
		}
		delete(s.agy.rt.detachedTools, threadID)
	}
	s.agy.rt.mu.Unlock()
	s.checkpointBackgroundWork(false)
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

func (s *Service) deleteAntigravitySessionHistory(sess agentproto.Session) {
	s.deleteLocalHistory(localHistoryNamespaceAntigravity, sess.ID)
	s.cleanupAntigravitySessionRuntime(context.Background(), sess.ID, sess.ActiveNativeThreadID())
}

func (s *Service) antigravitySessionMediaDir(sessionID string) string {
	if strings.TrimSpace(s.stateDir) == "" || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "pasted-images", cleanKey)
}

func (s *Service) ensureAntigravityClient(ctx context.Context, projectRoot string) (*agyACPClient, error) {
	return s.ensureAntigravityClientForMode(ctx, projectRoot, true)
}

func (s *Service) ensureAntigravityClientForMode(ctx context.Context, projectRoot string, wantSkipPermissions bool) (*agyACPClient, error) {
	wantDir := strings.TrimSpace(projectRoot)
	binVer := ""
	if s.agy.rt.connFactory == nil {
		binVer = s.AntigravityBinaryStatus(ctx).InstalledVersion
	}

	resolveSlotLocked := func() (useSkipPerms bool, slot **agyACPClient) {
		useSkipPerms = wantSkipPermissions && !s.agy.rt.skipPermsUnsupported && antigravitySupportsSkipPermissions(binVer)
		if useSkipPerms {
			return true, &s.agy.rt.client
		}
		return false, &s.agy.rt.restrictedClient
	}

	s.agy.rt.mu.Lock()
	if s.agy.rt.closing {
		s.agy.rt.mu.Unlock()
		return nil, errors.New("service closed")
	}
	_, slotPtr := resolveSlotLocked()
	if cur := *slotPtr; cur != nil {
		if wantDir == "" || filepath.Clean(cur.spec.Dir) == filepath.Clean(wantDir) || s.antigravityClientHasWorkLocked(cur, time.Now()) {
			s.agy.rt.mu.Unlock()
			return cur, nil
		}
	}
	s.agy.rt.mu.Unlock()

	// Serialize client startup under agySpawnMu so concurrent callers share one child process per permission class.
	s.agy.rt.spawnMu.Lock()
	defer s.agy.rt.spawnMu.Unlock()

	// Reconcile any expired pending-wakeup grace windows against the conversation DB before
	// deciding whether it is safe to recycle an existing client for a different workspace.
	bgBusy := s.hasAntigravityBackgroundWork(time.Now())

	var staleClient *agyACPClient
	s.agy.rt.mu.Lock()
	if s.agy.rt.closing {
		s.agy.rt.mu.Unlock()
		return nil, errors.New("service closed")
	}
	useSkipPerms, slotPtr := resolveSlotLocked()
	if cur := *slotPtr; cur != nil {
		if wantDir == "" || filepath.Clean(cur.spec.Dir) == filepath.Clean(wantDir) || bgBusy || s.antigravityClientHasWorkLocked(cur, time.Now()) {
			s.agy.rt.mu.Unlock()
			return cur, nil
		}
		staleClient = cur
		*slotPtr = nil
		for tid, meta := range s.agy.rt.loadedSessions {
			if meta.client == cur || meta.client == nil {
				delete(s.agy.rt.loadedSessions, tid)
			}
		}
	}
	authCfg := s.agy.auth.persisted
	acct := s.computeAntigravityAccountLocked()
	s.agy.rt.mu.Unlock()

	if staleClient != nil {
		_ = staleClient.Close()
	}
	if issue := antigravityAuthConfigIssue(authCfg); issue != "" {
		return nil, errors.New(issue)
	}
	if !acct.SignedIn {
		return nil, errors.New("Antigravity authentication required. Sign in to Google Antigravity first.")
	}

	client, err := s.spawnAntigravityClientForSlot(ctx, authCfg, wantDir, binVer, useSkipPerms)
	if err != nil && useSkipPerms && isAntigravityUnsupportedSkipPermissionsErr(err) {
		s.agy.rt.mu.Lock()
		s.agy.rt.skipPermsUnsupported = true
		existingRestricted := s.agy.rt.restrictedClient
		s.agy.rt.mu.Unlock()
		if existingRestricted != nil {
			return existingRestricted, nil
		}
		useSkipPerms = false
		client, err = s.spawnAntigravityClientForSlot(ctx, authCfg, wantDir, binVer, false)
	}
	if err != nil {
		s.agy.rt.mu.Lock()
		s.agy.auth.lastErr = err.Error()
		s.agy.rt.mu.Unlock()
		return nil, err
	}

	return s.authenticateAndCommitAntigravityClient(ctx, client, authCfg, useSkipPerms)
}

func (s *Service) spawnAntigravityClientForSlot(ctx context.Context, authCfg persistedAntigravityAuth, wantDir, binVer string, skipPerms bool) (*agyACPClient, error) {
	var (
		exePath string
		baseEnv []string
		release func()
		err     error
	)
	if s.agy.rt.connFactory != nil {
		exePath = "agy"
		baseEnv, _ = s.buildBaseEnvironment(ctx)
		release = func() {}
	} else {
		exePath, baseEnv, release, err = s.AcquireAntigravityBinary(ctx)
		if err != nil {
			return nil, err
		}
	}

	spec, cleanupTmp, err := s.prepareAntigravitySpawnSpec(exePath, baseEnv, authCfg, wantDir, skipPerms)
	if err != nil {
		release()
		return nil, err
	}
	s.configureAntigravityResourceHook(&spec)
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
		ResourceEvent:   s.resourceEvent,
		ClientVersion:   s.version,
		RuntimeVersion:  binVer,
		ClientFileReads: true,
		ReleaseLease:    releaseAll,
		ConnFactory:     s.agy.rt.connFactory,
		OnSessionUpdate: s.handleAntigravitySessionUpdate,
		OnPermission:    s.handleAntigravityPermissionRequest,
		OnElicitation:   s.handleAntigravityElicitationRequest,
		OnReadTextFile:  s.handleAntigravityReadTextFile,
		OnDisconnected: func(discErr error) {
			var abortOutOfTurn []*agyActiveTurnState
			var detachedThreads []string
			s.agy.rt.mu.Lock()
			isClosed := s.agy.rt.closing
			if s.agy.rt.client == spawned || s.agy.rt.restrictedClient == spawned {
				abortOutOfTurn, detachedThreads = s.detachAntigravityClientLocked(spawned)
				if discErr != nil && !isClosed {
					s.agy.auth.lastErr = discErr.Error()
				}
			}
			s.agy.rt.mu.Unlock()
			for _, ts := range abortOutOfTurn {
				ts.requestOutOfTurnFinish("disconnected")
			}
			for _, tid := range detachedThreads {
				s.settleAntigravityDetachedTools(tid, "failed")
			}
			if !isClosed {
				s.checkpointBackgroundWork(false)
				s.maybeBroadcastAntigravityStatus(context.Background())
			}
		},
	})
	if err != nil {
		return nil, err
	}
	spawned = client
	return client, nil
}

func (s *Service) authenticateAndCommitAntigravityClient(ctx context.Context, client *agyACPClient, authCfg persistedAntigravityAuth, useSkipPerms bool) (*agyACPClient, error) {
	authCtx, authCancel := context.WithTimeout(ctx, 20*time.Second)
	authRes, authErr := client.AuthenticateWithInfo(authCtx, authCfg.Method)
	authCancel()
	if authErr != nil {
		_ = client.Close()
		var cacheToRemove string
		s.agy.rt.mu.Lock()
		s.agy.auth.lastErr = authErr.Error()
		if isAntigravityAuthRequiredError(authErr) {
			cacheToRemove = s.clearAntigravityAccountMetadataLocked()
		}
		s.agy.rt.mu.Unlock()
		if cacheToRemove != "" {
			_ = os.Remove(cacheToRemove)
		}
		s.maybeBroadcastAntigravityStatus(context.Background())
		return nil, authErr
	}

	s.agy.rt.mu.Lock()
	if s.agy.rt.closing {
		s.agy.rt.mu.Unlock()
		_ = client.Close()
		return nil, errors.New("service closed")
	}
	if useSkipPerms {
		s.agy.rt.client = client
	} else {
		s.agy.rt.restrictedClient = client
	}
	s.agy.auth.lastErr = ""
	s.agy.auth.signedInMem = true
	authChanged := false
	if !s.agy.auth.persisted.SignedIn || s.agy.auth.persisted.ExplicitLoggedOut {
		s.agy.auth.persisted.SignedIn = true
		s.agy.auth.persisted.ExplicitLoggedOut = false
		authChanged = true
	}
	if tierName := authRes.TierName(); tierName != "" && strings.TrimSpace(s.agy.auth.persisted.AccountLabel) == "" {
		s.agy.auth.persisted.AccountLabel = tierName
		authChanged = true
	}
	if authChanged {
		_ = s.saveAntigravityAuthLocked()
	}
	s.agy.rt.mu.Unlock()

	s.maybeBroadcastAntigravityStatus(ctx)
	return client, nil
}

func isSafeAntigravityThreadID(threadID string) bool {
	tid := strings.TrimSpace(threadID)
	return tid != "" && !strings.ContainsAny(tid, `/\`) && !strings.Contains(tid, "..")
}

func (s *Service) recycleAntigravityClientIf(target *agyACPClient, excludeThreadID string) {
	if target == nil {
		return
	}
	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var matched, busyWithOthers, closeExcluded bool
	s.agy.rt.mu.Lock()
	if s.agy.rt.client == target || s.agy.rt.restrictedClient == target {
		matched = true
		if s.antigravityClientHasOtherWorkLocked(target, excludeThreadID, time.Now()) {
			busyWithOthers = true
			if excludeThreadID != "" {
				if meta, ok := s.agy.rt.loadedSessions[excludeThreadID]; ok && (meta.client == target || meta.client == nil) {
					closeExcluded = meta.client == target
					delete(s.agy.rt.loadedSessions, excludeThreadID)
				}
			}
		} else {
			abortOutOfTurn, detachedThreads = s.detachAntigravityClientLocked(target)
		}
	}
	s.agy.rt.mu.Unlock()
	if !matched {
		return
	}
	if busyWithOthers {
		s.diagEvent("antigravity", "client.recycle_skipped_busy", map[string]any{
			"thread_id": excludeThreadID,
		})
		if closeExcluded {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = target.SessionClose(closeCtx, excludeThreadID)
			cancel()
		}
		return
	}
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		s.settleAntigravityDetachedTools(tid, "failed")
	}
	s.checkpointBackgroundWork(false)
	go func() { _ = target.Close() }()
}

func (s *Service) recycleAntigravityClient() {
	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var clients []*agyACPClient
	s.agy.rt.mu.Lock()
	if s.agy.rt.client != nil {
		clients = append(clients, s.agy.rt.client)
		s.agy.rt.client = nil
	}
	if s.agy.rt.restrictedClient != nil {
		clients = append(clients, s.agy.rt.restrictedClient)
		s.agy.rt.restrictedClient = nil
	}
	s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	for _, ts := range s.agy.rt.activeTurns {
		if ts != nil && ts.isOutOfTurn {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for tid := range s.agy.rt.detachedTools {
		detachedThreads = append(detachedThreads, tid)
	}
	s.agy.rt.mu.Unlock()
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		s.settleAntigravityDetachedTools(tid, "failed")
	}
	s.checkpointBackgroundWork(false)
	for _, cur := range clients {
		go func(c *agyACPClient) { _ = c.Close() }(cur)
	}
}

func (s *Service) closeAntigravityRuntime() {
	s.cancelActiveAntigravityLoginFlow(false)
	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var clients []*agyACPClient
	var turnDone []<-chan struct{}
	s.agy.rt.mu.Lock()
	s.agy.rt.closing = true
	if s.agy.rt.client != nil {
		clients = append(clients, s.agy.rt.client)
		s.agy.rt.client = nil
	}
	if s.agy.rt.restrictedClient != nil {
		clients = append(clients, s.agy.rt.restrictedClient)
		s.agy.rt.restrictedClient = nil
	}
	s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	for _, ts := range s.agy.rt.activeTurns {
		if ts == nil {
			continue
		}
		turnDone = append(turnDone, ts.doneCh)
		if ts.isOutOfTurn {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for _, done := range s.agy.rt.finishing {
		turnDone = append(turnDone, done)
	}
	for tid := range s.agy.rt.detachedTools {
		detachedThreads = append(detachedThreads, tid)
	}
	s.agy.rt.mu.Unlock()
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		s.settleAntigravityDetachedTools(tid, "failed")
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
	return normalizeAntigravityVersionString(firstNonEmptyString(initRes.AgentInfo.Version, infoVer, runtimeVer))
}

// antigravityAppendsSystemPrompt matches T3 Code AntigravityAcpSupport.appendsSystemPrompt:
// only emit `_meta.antigravity.systemPrompt.append` on 1.4.5 or when `initialize` explicitly advertises it.
func antigravityAppendsSystemPrompt(initRes agyInitResult, runtimeVer string) bool {
	if initResultAgentVersion(initRes, runtimeVer) == "1.4.5" {
		return true
	}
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

func buildAntigravitySessionMeta(initRes agyInitResult, runtimeVer string, sess agentproto.Session, stateDir, rootPath string) map[string]any {
	agyMeta := map[string]any{}
	normVer := initResultAgentVersion(initRes, runtimeVer)
	if normVer != "" && compareSemverStrings(normVer, "1.4.2") >= 0 && compareSemverStrings(normVer, "1.4.5") <= 0 {
		agyMeta["disabledTools"] = []string{"run_workflow"}
	}
	if sess.IsCreation() && antigravityAppendsSystemPrompt(initRes, runtimeVer) {
		instr := strings.TrimSpace(BuildCreationDeveloperInstructions(stateDir, rootPath, os.Getenv("KONG_CREATION_HELPERS_DIR")))
		if instr != "" {
			agyMeta["systemPrompt"] = map[string]any{"append": instr}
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

func (s *Service) handleAntigravityReadTextFile(_ context.Context, req agyReadTextFileRequest) (agyReadTextFileResponse, error) {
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

	activeTurn, canonTarget, err := s.resolveAntigravityReadTarget(req.SessionID, rawPath)
	if err != nil {
		return agyReadTextFileResponse{}, err
	}

	raw, err := s.readVerifiedAntigravityUTF8File(activeTurn, rawPath, canonTarget)
	if err != nil {
		return agyReadTextFileResponse{}, err
	}

	if activeTurn != nil {
		s.completeMatchedAntigravityClientRead(activeTurn, rawPath, canonTarget)
	}

	return agyReadTextFileResponse{
		Content: sliceAntigravityReadLines(string(raw), req.Line, req.Limit),
	}, nil
}

func (s *Service) resolveAntigravityReadTarget(sessionID, rawPath string) (*agyActiveTurnState, string, error) {
	threadID := strings.TrimSpace(sessionID)
	s.agy.rt.mu.Lock()
	activeTurn := s.agy.rt.activeTurns[threadID]
	var fallbackDir string
	if c := s.antigravityClientForThreadLocked(threadID); c != nil && c.spec.Dir != "" && c.spec.Dir != c.spec.ProfileDir {
		fallbackDir = c.spec.Dir
	}
	s.agy.rt.mu.Unlock()

	var roots []string
	var kongSessionID string
	if activeTurn != nil {
		kongSessionID = activeTurn.sessionID
		if strings.TrimSpace(activeTurn.projectRoot) != "" {
			roots = append(roots, activeTurn.projectRoot)
		}
	}
	if len(roots) == 0 && threadID != "" {
		snap := s.store.Snapshot()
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
	if mediaDir := s.antigravitySessionMediaDir(kongSessionID); mediaDir != "" {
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
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, "", &agyRPCError{Code: -32602, Message: "Path is outside the session workspace"}
	}
	return activeTurn, canonTarget, nil
}

func (s *Service) readVerifiedAntigravityUTF8File(activeTurn *agyActiveTurnState, rawPath, canonTarget string) ([]byte, error) {
	info, statErr := os.Stat(canonTarget)
	if statErr != nil {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, &agyRPCError{Code: -32002, Message: "File not found"}
		}
		return nil, &agyRPCError{Code: -32602, Message: statErr.Error()}
	}
	if !info.Mode().IsRegular() {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: "Path is not a regular file"}
	}
	if info.Size() > agyMaxClientReadBytes {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: "File exceeds maximum readable size (8 MiB)"}
	}

	f, openErr := os.Open(canonTarget)
	if openErr != nil {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		if errors.Is(openErr, os.ErrNotExist) {
			return nil, &agyRPCError{Code: -32002, Message: "File not found"}
		}
		return nil, &agyRPCError{Code: -32602, Message: openErr.Error()}
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, agyMaxClientReadBytes+1))
	_ = f.Close()
	if readErr != nil {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: readErr.Error()}
	}
	if int64(len(raw)) > agyMaxClientReadBytes {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: "File exceeds maximum readable size (8 MiB)"}
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return nil, &agyRPCError{Code: -32602, Message: "Binary or non-UTF-8 file cannot be read as text"}
	}
	return raw, nil
}

func (s *Service) completeMatchedAntigravityClientRead(activeTurn *agyActiveTurnState, rawPath, canonTarget string) {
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
					it.DurationMs = s.takeThoughtDurationMs(activeTurn.sessionID, activeTurn.turnID, it.ID)
				}
				cp := cloneTurnItem(*it)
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
		cp := cloneTurnItem(*completedItem)
		s.emitEvent(agentproto.SessionEvent{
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
		s.observeStep(context.Background(), activeTurn.sessionID, StepEvent{
			TurnID:   activeTurn.turnID,
			ItemID:   cp.ID,
			Kind:     StepKindToolCall,
			ToolName: firstNonEmptyString(cp.ToolName, cp.Kind),
			Output:   cp.Output,
		})
	}
}
