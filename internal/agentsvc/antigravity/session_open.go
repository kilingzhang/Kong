//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"slices"
	"strings"
	"time"
)

type agyOpenedSessionState struct {
	client         *agyACPClient
	threadID       string
	cfgOpts        []agyConfigOption
	modesCurrent   string
	modesAvail     []string
	loadedMeta     agyLoadedSessionMeta
	alreadyLoaded  bool
	reusedLoaded   bool
	startedFresh   bool
	resolvedModel  string
	resolvedEffort string
	curMode        string
	availModes     []string
}

func (d *Driver) ensureAntigravitySession(ctx context.Context, p antigravitySessionSetupParams) (threadID, resolvedModel, resolvedEffort string, resolvedClient *agyACPClient, err error) {
	if err := d.svc.CheckCreationPolicy(p.sess, p.proj); err != nil {
		return "", "", "", nil, err
	}
	threadID = p.sess.NativeThreadIDForEngine(agentproto.EngineAntigravity)
	if p.requireOriginal && threadID == "" {
		return "", "", "", nil, errors.New("original Antigravity session is unavailable")
	}

	var additionalDirs []string
	if mediaDir := d.antigravitySessionMediaDir(p.sess.ID); mediaDir != "" {
		if mkErr := os.MkdirAll(mediaDir, 0700); mkErr == nil {
			additionalDirs = []string{mediaDir}
		}
	}
	mcpServers := d.resolveAntigravitySessionMCPServers(ctx, p.client, p.sess, p.proj, p.mcpEndpoint, p.mcpToken)
	meta := buildAntigravitySessionMeta(p.client.initRes, p.client.runtimeVersion, d.svc.SessionBaseInstructions(p.sess, p.proj), mcpServers)

	opened, err := d.openOrResumeAntigravityThread(ctx, p, meta, additionalDirs, mcpServers)
	if err != nil {
		return "", "", "", nil, err
	}
	activeClient := opened.client
	if activeClient == nil {
		activeClient = p.client
	}
	p.client = activeClient
	if err := d.applyOpenedAntigravityModelEffortAndMode(ctx, activeClient, p, &opened); err != nil {
		return "", "", "", nil, err
	}
	d.commitLoadedAntigravitySessionMeta(p, mcpServers, opened)
	return opened.threadID, opened.resolvedModel, opened.resolvedEffort, activeClient, nil
}

func (d *Driver) openOrResumeAntigravityThread(ctx context.Context, p antigravitySessionSetupParams, meta map[string]any, additionalDirs []string, mcpServers []map[string]any) (agyOpenedSessionState, error) {
	threadID := p.sess.NativeThreadIDForEngine(agentproto.EngineAntigravity)
	d.agy.rt.mu.Lock()
	loadedMeta, alreadyLoaded := d.agy.rt.loadedSessions[threadID]
	d.agy.rt.mu.Unlock()

	loadedOnTarget := alreadyLoaded && loadedMeta.client != nil && loadedMeta.client == p.client
	if threadID != "" && alreadyLoaded && loadedMeta.client != nil && loadedMeta.client != p.client {
		// Runtime mode switched between skip-permissions and restricted ACP processes:
		// release the thread on the previous process before resuming on the new one.
		closeCtx, closeCancel := context.WithTimeout(ctx, 2*time.Second)
		_ = loadedMeta.client.SessionClose(closeCtx, threadID)
		closeCancel()
	}

	st := agyOpenedSessionState{
		client:        p.client,
		threadID:      threadID,
		loadedMeta:    loadedMeta,
		alreadyLoaded: alreadyLoaded,
		startedFresh:  threadID == "",
	}
	extractModes := func(res agySessionResult) {
		if res.Modes != nil {
			st.modesCurrent = strings.TrimSpace(res.Modes.CurrentModeID)
			st.modesAvail = st.modesAvail[:0]
			for _, m := range res.Modes.AvailableModes {
				if id := strings.TrimSpace(m.ID); id != "" {
					st.modesAvail = append(st.modesAvail, id)
				}
			}
		}
	}

	switch {
	case st.threadID == "":
		res, nErr := p.client.SessionNew(ctx, p.proj.RootPath, additionalDirs, mcpServers, meta)
		if nErr != nil {
			return agyOpenedSessionState{}, nErr
		}
		st.threadID = strings.TrimSpace(res.SessionID)
		if st.threadID == "" {
			return agyOpenedSessionState{}, errors.New("antigravity session/new returned empty sessionId")
		}
		st.cfgOpts = res.ConfigOptions
		extractModes(res)

	case !loadedOnTarget || !d.svc.IsSharedMCPAttached(p.sess.ID, st.threadID, p.mcpEndpoint, p.mcpToken, p.toolsSig):
		d.maybeStageImportedAntigravityDB(p.client.spec.ACPDir, p.sess)
		d.svc.BindAntigravityResourceMarker(p.sess.ID, st.threadID)
		d.beginAntigravitySessionLoad(st.threadID)
		res, rErr := p.client.SessionResume(ctx, st.threadID, p.proj.RootPath, additionalDirs, mcpServers, meta)
		d.endAntigravitySessionLoad(st.threadID, p.client)
		if rErr != nil {
			if p.requireOriginal {
				return agyOpenedSessionState{}, rErr
			}
			// If session/resume or session/load crashed the ACP process (e.g. oversized history line),
			// detach the dead process and respawn a fresh client before creating a new native thread (#46058).
			targetClient := p.client
			freshMCP := mcpServers
			freshMeta := meta
			if isAntigravityTransportDisconnectError(rErr) || p.client.isClosed() {
				d.agy.rt.mu.Lock()
				d.detachAntigravityClientLocked(p.client)
				d.agy.rt.mu.Unlock()
				_ = p.client.Close()
				reborn, spawnErr := d.ensureAntigravityClientForMode(ctx, p.proj.RootPath, p.wantSkipPermissions)
				if spawnErr != nil {
					return agyOpenedSessionState{}, rErr
				}
				targetClient = reborn
				freshMCP = d.resolveAntigravitySessionMCPServers(ctx, targetClient, p.sess, p.proj, p.mcpEndpoint, p.mcpToken)
				freshMeta = buildAntigravitySessionMeta(targetClient.initRes, targetClient.runtimeVersion, d.svc.SessionBaseInstructions(p.sess, p.proj), freshMCP)
			}
			// If external/stale thread cannot be resumed, start a fresh native thread and carry local history digest.
			freshRes, fErr := targetClient.SessionNew(ctx, p.proj.RootPath, additionalDirs, freshMCP, freshMeta)
			if fErr != nil {
				return agyOpenedSessionState{}, rErr
			}
			st.client = targetClient
			st.threadID = strings.TrimSpace(freshRes.SessionID)
			st.cfgOpts = freshRes.ConfigOptions
			extractModes(freshRes)
		} else {
			if p.requireOriginal && strings.TrimSpace(res.SessionID) != st.threadID {
				return agyOpenedSessionState{}, errors.New("Antigravity resumed a different native session")
			}
			if strings.TrimSpace(res.SessionID) != "" {
				st.threadID = strings.TrimSpace(res.SessionID)
			}
			st.cfgOpts = res.ConfigOptions
			extractModes(res)
		}

	default:
		st.reusedLoaded = true
		st.cfgOpts = loadedMeta.configOptions
		st.modesCurrent = loadedMeta.currentMode
		st.modesAvail = append([]string(nil), loadedMeta.availableModes...)
	}

	d.svc.BindAntigravityResourceMarker(p.sess.ID, st.threadID)
	return st, nil
}

func (d *Driver) applyOpenedAntigravityModelEffortAndMode(ctx context.Context, client *agyACPClient, p antigravitySessionSetupParams, st *agyOpenedSessionState) error {
	_, _, cfgAvail := modeConfigFromOptions(st.cfgOpts)
	observedModes := cfgAvail
	if len(observedModes) == 0 {
		observedModes = st.modesAvail
	}
	d.updateAntigravityCatalogFromSession(st.cfgOpts, observedModes, client.runtimeVersion, st.startedFresh && !st.reusedLoaded)

	curModel := currentModelFromConfigOptions(st.cfgOpts)
	if curModel == "" {
		curModel = st.loadedMeta.currentModel
	}
	targetModel := strings.TrimSpace(p.wantModel)
	if targetModel != "" && targetModel != curModel {
		// Match T3 Code AcpSessionRuntime.setModel & legacyAntigravityFamily:
		// prefer `session/set_config_option` (`configId: "model"`). For 1.3-style suffixed IDs
		// (e.g. `gemini-3.8-flash-high` when 1.4 lists `gemini-3.8-flash`), send the legacy ID
		// via `session/set_config_option` and normalize the resolved model back to the listed family.
		modelOptID := agentsvc.FirstNonEmptyString(modelOptionIDFromConfigOptions(st.cfgOpts), "model")
		legacyFamily := ""
		if !modelListedInConfigOptions(st.cfgOpts, targetModel) {
			legacyFamily = legacyAntigravityFamily(st.cfgOpts, targetModel)
		}
		if setRes, cErr := client.SessionSetConfigOption(ctx, st.threadID, modelOptID, targetModel); cErr == nil {
			if len(setRes.ConfigOptions) > 0 {
				st.cfgOpts = setRes.ConfigOptions
			}
			if legacyFamily != "" {
				curModel = agentsvc.FirstNonEmptyString(currentModelFromConfigOptions(st.cfgOpts), legacyFamily)
			} else {
				curModel = targetModel
			}
		} else if legacyFamily == "" {
			if setRes2, mErr := client.SessionSetModel(ctx, st.threadID, targetModel); mErr == nil {
				curModel = targetModel
				if len(setRes2.ConfigOptions) > 0 {
					st.cfgOpts = setRes2.ConfigOptions
				}
			}
		}
	}
	st.resolvedModel = agentsvc.FirstNonEmptyString(curModel, targetModel)

	curDefEffort, supportedEfforts := parseThoughtEffortsFromConfigOptions(st.cfgOpts)
	thoughtOptID := thoughtOptionIDFromConfigOptions(st.cfgOpts)
	targetEffort := strings.TrimSpace(p.wantEffort)
	if targetEffort != "" && thoughtOptID != "" && (len(supportedEfforts) == 0 || slices.Contains(supportedEfforts, targetEffort)) {
		if targetEffort != curDefEffort && targetEffort != st.loadedMeta.currentEffort {
			if setEffRes, eErr := client.SessionSetConfigOption(ctx, st.threadID, thoughtOptID, targetEffort); eErr == nil {
				curDefEffort = targetEffort
				if len(setEffRes.ConfigOptions) > 0 {
					st.cfgOpts = setEffRes.ConfigOptions
				}
			}
		} else {
			curDefEffort = targetEffort
		}
	}
	st.resolvedEffort = agentsvc.FirstNonEmptyString(curDefEffort, targetEffort)

	// Sync native Antigravity session permission mode (yolo / auto_edit / auto / default) to match Kong's RuntimeMode.
	modeOptID, cfgCurMode, cfgAvailModes := modeConfigFromOptions(st.cfgOpts)
	st.availModes = cfgAvailModes
	if len(st.availModes) == 0 {
		st.availModes = st.modesAvail
	}
	st.curMode = agentsvc.FirstNonEmptyString(cfgCurMode, st.modesCurrent)
	wantAuto := agentproto.NormalizeRuntimeMode(p.wantRuntimeMode) == agentproto.RuntimeModeAuto
	targetMode := resolveAntigravityTargetMode(p.wantRuntimeMode, st.availModes)
	if wantAuto {
		targetMode = "auto"
		if len(st.availModes) > 0 && !containsFold(st.availModes, "auto") {
			return errors.New(`The agent does not offer its "auto" mode in this session. Choose another permission mode, then retry.`)
		}
	}
	if targetMode != "" && !strings.EqualFold(targetMode, st.curMode) {
		var modeErr error
		if modeOptID != "" {
			if setModeRes, mErr := client.SessionSetConfigOption(ctx, st.threadID, modeOptID, targetMode); mErr == nil {
				st.curMode = targetMode
				if len(setModeRes.ConfigOptions) > 0 {
					st.cfgOpts = setModeRes.ConfigOptions
				}
			} else if len(st.modesAvail) > 0 {
				if mErr2 := client.SessionSetMode(ctx, st.threadID, targetMode); mErr2 == nil {
					st.curMode = targetMode
				} else {
					modeErr = mErr2
				}
			} else {
				modeErr = mErr
			}
		} else if len(st.modesAvail) > 0 || wantAuto {
			if mErr := client.SessionSetMode(ctx, st.threadID, targetMode); mErr == nil {
				st.curMode = targetMode
			} else {
				modeErr = mErr
			}
		}
		if wantAuto && modeErr != nil {
			return errors.New(`The agent does not offer its "auto" mode in this session. Choose another permission mode, then retry.`)
		}
	}
	return nil
}

func (d *Driver) commitLoadedAntigravitySessionMeta(p antigravitySessionSetupParams, mcpServers []map[string]any, st agyOpenedSessionState) {
	d.agy.rt.mu.Lock()
	if d.agy.rt.loadedSessions == nil {
		d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	nextMeta := agyLoadedSessionMeta{
		client:           p.client,
		configOptions:    st.cfgOpts,
		currentModel:     st.resolvedModel,
		currentEffort:    st.resolvedEffort,
		currentMode:      st.curMode,
		availableModes:   st.availModes,
		hasMcp:           len(mcpServers) > 0,
		lastKnownStepIdx: -1,
	}
	if st.reusedLoaded || st.alreadyLoaded {
		if existing, ok := d.agy.rt.loadedSessions[st.threadID]; ok {
			if st.reusedLoaded {
				nextMeta.hasMcp = existing.hasMcp
			}
			nextMeta.deliveredInstState = existing.deliveredInstState
			nextMeta.deliveredRuntimeInfo = existing.deliveredRuntimeInfo
			nextMeta.compactionSeq = existing.compactionSeq
			nextMeta.deliveredCompactionSeq = existing.deliveredCompactionSeq
			nextMeta.completedCompactions = existing.completedCompactions
			nextMeta.recentSettledToolIDs = existing.recentSettledToolIDs
			nextMeta.suppressOutOfTurnUntil = existing.suppressOutOfTurnUntil
			nextMeta.pendingWakeupSessionID = existing.pendingWakeupSessionID
			nextMeta.pendingWakeupUntil = existing.pendingWakeupUntil
			nextMeta.pendingWakeupMaxUntil = existing.pendingWakeupMaxUntil
			nextMeta.pendingWakeupDBPath = existing.pendingWakeupDBPath
			nextMeta.pendingWakeupStepIdx = existing.pendingWakeupStepIdx
			nextMeta.pendingWakeupWatching = existing.pendingWakeupWatching
			nextMeta.pendingWakeupWatchSeq = existing.pendingWakeupWatchSeq
			nextMeta.lastKnownStepIdx = existing.lastKnownStepIdx
		}
	}
	d.agy.rt.loadedSessions[st.threadID] = nextMeta
	d.agy.rt.mu.Unlock()
}

func (d *Driver) antigravityClientHasWorkLocked(target *agyACPClient, now time.Time) bool {
	return d.antigravityClientHasOtherWorkLocked(target, "", now)
}

func (d *Driver) antigravityClientHasOtherWorkLocked(target *agyACPClient, excludeThreadID string, now time.Time) bool {
	if target == nil {
		return false
	}
	for tid, ts := range d.agy.rt.activeTurns {
		if ts != nil && tid != excludeThreadID && (ts.client == target || ts.client == nil) {
			return true
		}
	}
	for tid, byTool := range d.agy.rt.detachedTools {
		if tid == excludeThreadID {
			continue
		}
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && (ref.client == target || ref.client == nil) {
				return true
			}
		}
	}
	for tid, meta := range d.agy.rt.loadedSessions {
		if tid != excludeThreadID && meta.client == target && meta.pendingWakeupSessionID != "" && now.Before(meta.pendingWakeupUntil) {
			return true
		}
	}
	if d.agy.rt.client == target || d.agy.rt.restrictedClient == target {
		for tid, n := range d.agy.rt.loadingSessions {
			if n > 0 && tid != excludeThreadID {
				return true
			}
		}
	}
	return false
}

func isAntigravitySessionNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "session not found")
}

func isAntigravityHeldPromptRefusalError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "waiting for a permission or question answer")
}

func isAntigravityTransportDisconnectError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var rpcErr *agyRPCError
	return !errors.As(err, &rpcErr)
}

func containsFold(items []string, target string) bool {
	for _, it := range items {
		if strings.EqualFold(strings.TrimSpace(it), target) {
			return true
		}
	}
	return false
}
