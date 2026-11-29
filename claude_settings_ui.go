package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type claudeMCPAuthPromptState struct {
	sessionID   string
	serverName  string
	authURL     string
	callbackURL string
	busy        bool
	errMsg      string
}

// A failed initial query is retained so a redraw cannot retry it. An explicit
// refresh or a new connection can start another query.
type claudeStatusQuery struct {
	generation uint64
	fallback   bool
	err        error
}

type claudeSettingsFormState struct {
	statusQuery      *claudeStatusQuery
	inited           bool
	lastSynced       agentproto.ClaudeConfig
	activeInstanceID string
	addingInstance   bool
	newInstanceName  string
	newInstanceDir   string
	configDir        string
	autoCompactStr   string
	defaultEffort    string
	idleCompactMode  string
	launchArgs       string
	customModels     string
	envText          string
	showAdvanced     bool
	busy             bool
	feedbackErr      string
	feedbackMsg      string
	dismissedCompact map[string]int64                     // sessionID -> session.UpdatedAt dismissed
	mcpAuthPrompts   map[string]*claudeMCPAuthPromptState // sessionID+"\x00"+serverName -> pending external MCP OAuth prompt
}

func claudeMCPAuthPromptKey(sessionID, serverName string) string {
	return strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(serverName)
}

func (a *app) claudeMCPAuthPromptsForSession(sessionID string) []*claudeMCPAuthPromptState {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || len(a.agent.providerStat.claudeSettings.mcpAuthPrompts) == 0 {
		return nil
	}
	var out []*claudeMCPAuthPromptState
	for _, p := range a.agent.providerStat.claudeSettings.mcpAuthPrompts {
		if p != nil && p.sessionID == sid {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].serverName) < strings.ToLower(out[j].serverName)
	})
	return out
}

func (a *app) recordClaudeMCPAuthRequired(sessionID, serverName string) {
	sid := strings.TrimSpace(sessionID)
	srv := strings.TrimSpace(serverName)
	if sid == "" || srv == "" {
		return
	}
	if a.agent.providerStat.claudeSettings.mcpAuthPrompts == nil {
		a.agent.providerStat.claudeSettings.mcpAuthPrompts = make(map[string]*claudeMCPAuthPromptState)
	}
	k := claudeMCPAuthPromptKey(sid, srv)
	if cur := a.agent.providerStat.claudeSettings.mcpAuthPrompts[k]; cur != nil {
		return
	}
	a.agent.providerStat.claudeSettings.mcpAuthPrompts[k] = &claudeMCPAuthPromptState{sessionID: sid, serverName: srv}
}

func (a *app) mcpDriverForSession(sessionID string) string {
	if a != nil {
		if sess, ok := a.agentFindSession(sessionID); ok {
			if eff := strings.TrimSpace(sess.EffectiveEngine()); eff != "" {
				return eff
			}
		}
	}
	return agentproto.EngineClaude
}

func (a *app) startClaudeMCPAuthForServer(serverID, sessionID, serverName string, services ui.Services) {
	entSID, rawSessionID := splitServerEntityID(sessionID)
	sid := normalizeServerID(serverID)
	if sid == localServerID && entSID != localServerID {
		sid = entSID
	}
	k := claudeMCPAuthPromptKey(sessionID, serverName)
	prompt := a.agent.providerStat.claudeSettings.mcpAuthPrompts[k]
	if prompt == nil {
		return
	}
	prompt.busy = true
	prompt.errMsg = ""
	a.invalidateAllWindows()

	finish := func(authURL string, err error) {
		apply := func() {
			p := a.agent.providerStat.claudeSettings.mcpAuthPrompts[k]
			if p == nil {
				return
			}
			p.busy = false
			if err != nil {
				p.errMsg = err.Error()
			} else {
				p.authURL = strings.TrimSpace(authURL)
				if p.authURL != "" && a.winLifecycle.runtimeReady {
					services.OpenURL(p.authURL)
				}
			}
			a.invalidateAllWindows()
		}
		a.runOnCodexBinaryMain(apply)
	}

	if !a.gwMgr().HasControlBackendFor(sid) {
		finish("", nil)
		return
	}
	driver := a.mcpDriverForSession(sessionID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		_, err := a.gwMgr().CallServerNode(ctx, sid, "provider.mcp.authenticate", map[string]any{
			"driver":      driver,
			"session_id":  rawSessionID,
			"server_name": serverName,
		}, &out)
		finish(out.AuthURL, err)
	}()
}

func (a *app) submitClaudeMCPOAuthCallbackForServer(serverID, sessionID, serverName, callbackURL string) {
	entSID, rawSessionID := splitServerEntityID(sessionID)
	sid := normalizeServerID(serverID)
	if sid == localServerID && entSID != localServerID {
		sid = entSID
	}
	cbURL := strings.TrimSpace(callbackURL)
	if cbURL == "" {
		return
	}
	k := claudeMCPAuthPromptKey(sessionID, serverName)
	prompt := a.agent.providerStat.claudeSettings.mcpAuthPrompts[k]
	if prompt != nil {
		prompt.busy = true
		prompt.errMsg = ""
		a.invalidateAllWindows()
	}

	finish := func(err error) {
		apply := func() {
			if err != nil {
				if p := a.agent.providerStat.claudeSettings.mcpAuthPrompts[k]; p != nil {
					p.busy = false
					p.errMsg = err.Error()
				}
			} else {
				delete(a.agent.providerStat.claudeSettings.mcpAuthPrompts, k)
			}
			a.invalidateAllWindows()
		}
		a.runOnCodexBinaryMain(apply)
	}

	if !a.gwMgr().HasControlBackendFor(sid) {
		finish(nil)
		return
	}
	driver := a.mcpDriverForSession(sessionID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := a.gwMgr().CallServerNode(ctx, sid, "provider.mcp.oauth_callback", map[string]any{
			"driver":       driver,
			"session_id":   rawSessionID,
			"server_name":  serverName,
			"callback_url": cbURL,
		}, nil)
		finish(err)
	}()
}

func (a *app) reconnectClaudeMCPServerForServer(serverID, sessionID, serverName string) {
	entSID, rawSessionID := splitServerEntityID(sessionID)
	sid := normalizeServerID(serverID)
	if sid == localServerID && entSID != localServerID {
		sid = entSID
	}
	k := claudeMCPAuthPromptKey(sessionID, serverName)
	if prompt := a.agent.providerStat.claudeSettings.mcpAuthPrompts[k]; prompt != nil {
		prompt.busy = true
		prompt.errMsg = ""
		a.invalidateAllWindows()
	}
	finish := func(err error) {
		apply := func() {
			if err != nil {
				if p := a.agent.providerStat.claudeSettings.mcpAuthPrompts[k]; p != nil {
					p.busy = false
					p.errMsg = err.Error()
				}
			} else {
				delete(a.agent.providerStat.claudeSettings.mcpAuthPrompts, k)
			}
			a.invalidateAllWindows()
		}
		a.runOnCodexBinaryMain(apply)
	}
	if !a.gwMgr().HasControlBackendFor(sid) {
		finish(nil)
		return
	}
	driver := a.mcpDriverForSession(sessionID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := a.gwMgr().CallServerNode(ctx, sid, "provider.mcp.reconnect", map[string]any{
			"driver":      driver,
			"session_id":  rawSessionID,
			"server_name": serverName,
		}, nil)
		finish(err)
	}()
}

func (a *app) stopClaudeTaskForSession(blockID, taskID string) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || strings.TrimSpace(blk.SessionID) == "" || strings.TrimSpace(taskID) == "" {
		return
	}
	sid, rawSessionID := splitServerEntityID(blk.SessionID)
	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}
	driver := agentproto.EngineClaude
	if sess, ok := a.agentFindSession(blk.SessionID); ok {
		if eff := strings.TrimSpace(sess.EffectiveEngine()); eff != "" {
			driver = eff
		}
	}
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = a.chatPort().StopTask(ctx, sid, driver, rawSessionID, taskID)
	})
}

func formatClaudeEnvText(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+env[k])
	}
	return strings.Join(parts, " ")
}

func parseClaudeEnvText(raw string) map[string]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	out := make(map[string]string)
	fields := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == ' ' || r == '\t'
	})
	for _, f := range fields {
		k, v, ok := strings.Cut(strings.TrimSpace(f), "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		out[k] = strings.TrimSpace(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseClaudeCustomModelsText(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		m := strings.TrimSpace(part)
		if m == "" || seen[strings.ToLower(m)] {
			continue
		}
		seen[strings.ToLower(m)] = true
		out = append(out, m)
	}
	return out
}

func claudeAccountInstanceEqual(a, b agentproto.ClaudeAccountInstance) bool {
	return a.ID == b.ID &&
		a.Name == b.Name &&
		a.ConfigDir == b.ConfigDir &&
		a.AutoCompactWindow == b.AutoCompactWindow &&
		a.DefaultEffort == b.DefaultEffort &&
		a.LaunchArgs == b.LaunchArgs &&
		a.IdleCompactionMode == b.IdleCompactionMode &&
		slices.Equal(a.CustomModels, b.CustomModels) &&
		maps.Equal(a.Env, b.Env)
}

func claudeConfigEqual(a, b agentproto.ClaudeConfig) bool {
	if a.ActiveInstanceID != b.ActiveInstanceID ||
		a.ConfigDir != b.ConfigDir ||
		a.AutoCompactWindow != b.AutoCompactWindow ||
		a.DefaultEffort != b.DefaultEffort ||
		a.LaunchArgs != b.LaunchArgs ||
		a.IdleCompactionMode != b.IdleCompactionMode ||
		!slices.Equal(a.CustomModels, b.CustomModels) ||
		!maps.Equal(a.Env, b.Env) ||
		len(a.Instances) != len(b.Instances) {
		return false
	}
	for i := range a.Instances {
		if !claudeAccountInstanceEqual(a.Instances[i], b.Instances[i]) {
			return false
		}
	}
	return true
}

func claudePromptCacheTTL(st agentproto.ClaudeStatus) time.Duration {
	// Aligns with T3 Code: ~1h on first-party Claude OAuth subscriptions, ~5m on API keys / Bedrock / Vertex / gateways.
	if st.CustomEndpoint != "" || (st.APIProvider != "" && st.APIProvider != "firstParty") || st.Account.AuthMode == "apiKey" {
		return 5 * time.Minute
	}
	return time.Hour
}

func formatClaudeCompactTokenCount(tokens int64) string {
	if tokens >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(tokens)/1_000_000)
	}
	if tokens >= 1_000 {
		return fmt.Sprintf("%dK", tokens/1_000)
	}
	return strconv.FormatInt(tokens, 10)
}

func (a *app) applyClaudeStatus(serverID string, st agentproto.ClaudeStatus) {
	sid := normalizeServerID(serverID)
	if a != nil {
		a.agent.providerStat.catalog.ApplyStatusSnapshot(sid, agentproto.BuildClaudeProviderStatusSnapshot("", st))
	}
	if sid == localServerID {
		a.agent.claude = st
		a.agent.providerStat.claudeLoaded = true
		return
	}
	a.gw.Mu.Lock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		cur.Providers.ClaudeStatus = st
		cur.Providers.ClaudeLoaded = true
	}
	a.gw.Mu.Unlock()
}

func (a *app) claudeStatusForServer(serverID string) (agentproto.ClaudeStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.claude, a.agent.providerStat.claudeLoaded
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.ClaudeStatus, cur.Providers.ClaudeLoaded
	}
	return agentproto.ClaudeStatus{}, false
}

func (a *app) refreshClaudeStatusAsync() {
	a.refreshClaudeStatusForServerAsync(localServerID, false)
}

func (a *app) claudeFormForServer(sid string) *claudeSettingsFormState {
	if sid == localServerID {
		return &a.agent.providerStat.claudeSettings
	}
	return &a.remoteDeviceSettings(sid).claudeForm
}

func (q *claudeStatusQuery) matches(generation uint64, fallback bool) bool {
	return q != nil && q.generation == generation && q.fallback == fallback
}

func (a *app) claudeLoadingForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	form := a.claudeFormForServer(sid)
	if form == nil {
		return false
	}
	if form.busy {
		return true
	}
	q := form.statusQuery
	return q != nil && q.err == nil && q.generation == a.gwMgr().ServerGenFor(sid)
}

func (a *app) refreshClaudeStatusForServerAsync(serverID string, force bool) {
	sid := normalizeServerID(serverID)
	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}

	form := a.claudeFormForServer(sid)
	gen := a.gwMgr().ServerGenFor(sid)
	if q := form.statusQuery; q.matches(gen, false) && q.err == nil {
		return
	}
	query := &claudeStatusQuery{generation: gen, fallback: false}
	form.statusQuery = query
	fastTimeout := 4 * time.Second
	liveTimeout := 25 * time.Second
	if sid != localServerID {
		fastTimeout = 10 * time.Second
		liveTimeout = 35 * time.Second
	}
	go func() {
		var st agentproto.ClaudeStatus
		var err error
		// Two-stage SWR: fetch zero-subprocess cached snapshot immediately (~1ms)
		// so the model picker populates right away, then run live claude.refresh
		// only when forced or when the cached snapshot is not yet probed / missing models.
		var cached agentproto.ClaudeStatus
		haveCached := false
		if !force {
			fastCtx, fastCancel := context.WithTimeout(context.Background(), fastTimeout)
			var cachedSnap agentproto.ProviderStatusSnapshot
			_, cacheErr := a.gwMgr().CallServerNode(fastCtx, sid, "provider.status", map[string]any{"driver": agentproto.EngineClaude}, &cachedSnap)
			fastCancel()
			if cacheErr == nil {
				cached, _ = agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](cachedSnap)
				haveCached = true
				snap := cached
				a.runOnCodexBinaryMain(func() {
					if a.gwMgr().ServerGenFor(sid) != gen || !a.gwMgr().HasControlBackendFor(sid) {
						return
					}
					a.applyClaudeStatus(sid, snap)
					a.invalidateAllWindows()
				})
				if !cached.Installed || (cached.Probed && len(cached.Models) > 0) {
					st = cached
					a.runOnCodexBinaryMain(func() {
						if form.statusQuery == query {
							form.statusQuery = nil
							a.invalidateAllWindows()
						}
					})
					return
				}
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
		defer cancel()
		var liveSnap agentproto.ProviderStatusSnapshot
		_, err = a.gwMgr().CallServerNode(ctx, sid, "provider.refresh", map[string]any{"driver": agentproto.EngineClaude, "force": force}, &liveSnap)
		if err == nil {
			st, _ = agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](liveSnap)
		} else if haveCached {
			st, err = cached, nil
		} else {
			var fbSnap agentproto.ProviderStatusSnapshot
			if _, cacheErr := a.gwMgr().CallServerNode(ctx, sid, "provider.status", map[string]any{"driver": agentproto.EngineClaude}, &fbSnap); cacheErr == nil {
				if fallbackCached, ok := agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](fbSnap); ok {
					st, err = fallbackCached, nil
				}
			}
		}
		a.runOnCodexBinaryMain(func() {
			if form.statusQuery != query {
				return
			}
			if a.gwMgr().ServerGenFor(sid) != gen || !a.gwMgr().HasControlBackendFor(sid) {
				form.statusQuery = nil
				return
			}
			if err != nil {
				query.err = err
			} else {
				form.statusQuery = nil
				a.applyClaudeStatus(sid, st)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) runClaudeRPCForServer(serverID, method string, payload any, timeout time.Duration) {
	sid := normalizeServerID(serverID)
	form := a.claudeFormForServer(sid)
	form.busy = true
	form.feedbackErr = ""
	form.feedbackMsg = ""
	a.invalidateAllWindows()
	if !a.gwMgr().HasControlBackendFor(sid) {
		form.busy = false
		a.invalidateAllWindows()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var (
			st  agentproto.ClaudeStatus
			err error
		)
		if method == "provider.external_sessions.sync" {
			var syncResp struct {
				Imported int                       `json:"imported"`
				Index    *agentproto.IndexSnapshot `json:"index,omitempty"`
			}
			_, err = a.gwMgr().CallServerNode(ctx, sid, method, payload, &syncResp)
			if err == nil {
				a.runOnCodexBinaryMain(func() {
					a.gwMgr().RecordMutationAgentIndex(sid, syncResp.Index)
				})
			}
			var snap agentproto.ProviderStatusSnapshot
			if _, sErr := a.gwMgr().CallServerNode(ctx, sid, "provider.status", map[string]any{"driver": agentproto.EngineClaude}, &snap); sErr == nil {
				st, _ = agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](snap)
			}
		} else {
			var snap agentproto.ProviderStatusSnapshot
			_, err = a.gwMgr().CallServerNode(ctx, sid, method, payload, &snap)
			if err == nil {
				st, _ = agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](snap)
			}
		}
		apply := func() {
			form.busy = false
			if err != nil {
				form.feedbackErr = err.Error()
			}
			if err == nil {
				a.applyClaudeStatus(sid, st)
			}
			a.invalidateAllWindows()
		}
		a.runOnCodexBinaryMain(apply)
	}()
}

func (a *app) claudeModelsForServer(serverID string) []agentproto.ModelOption {
	sid := normalizeServerID(serverID)
	if st, ok := a.claudeStatusForServer(sid); ok && st.Installed {
		if st.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
			return nil
		}
		if len(st.Models) > 0 {
			return st.Models
		}
		if sid == localServerID {
			return agentproto.BuiltInClaudeModels()
		}
		return nil
	}
	if sid == localServerID {
		binSt := a.gwMgr().CurrentExternalCLIBinaryState(agentproto.EngineClaude)
		if binSt.Installed {
			return agentproto.BuiltInClaudeModels()
		}
	}
	return nil
}

func (a *app) claudeSlashCommandsForServer(serverID string) []string {
	if st, ok := a.claudeStatusForServer(serverID); ok && st.Installed && len(st.SlashCommands) > 0 {
		return st.SlashCommands
	}
	return []string{"compact"}
}

// agentClaudeSendBlockReason mirrors T3 Code's Claude send readiness check:
// blocks sending with a clear reason when Claude CLI is missing, signed out,
// or references a saved model unavailable in the probed catalog.
func (a *app) agentClaudeSendBlockReason(tx locales.Messages, serverID, engine, modelID string) string {
	if agentproto.NormalizeEngine(engine) != agentproto.EngineClaude {
		return ""
	}
	sid := normalizeServerID(serverID)
	st, loaded := a.claudeStatusForServer(sid)
	if !loaded {
		if sid == localServerID {
			binSt := a.gwMgr().CurrentExternalCLIBinaryState(agentproto.EngineClaude)
			if !binSt.Installed && a.agent.binExtB.ExtBinaryLoaded[agentproto.EngineClaude] {
				return tx.ClaudeStatusMissingBinary()
			}
		}
		return ""
	}
	if !st.Installed {
		return tx.ClaudeStatusMissingBinary()
	}
	switch st.AuthState.Phase {
	case agentproto.ClaudeAuthPhaseStarting:
		return tx.ClaudeStatusStartingAuth()
	case agentproto.ClaudeAuthPhaseWaiting:
		return tx.ClaudeStatusWaitingAuth()
	}
	if st.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
		return tx.ClaudeStatusAuthRequired()
	}
	trimmedModel := strings.TrimSpace(modelID)
	if trimmedModel != "" && st.Probed && len(st.Models) > 0 {
		if _, found := agentproto.FindModelOption(st.Models, trimmedModel); !found {
			return tx.ClaudeSendBlockModelUnavailable()
		}
	}
	return ""
}
