package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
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
	lastSynced       agentsvc.ClaudeConfig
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
	if sid == "" || len(a.agent.claudeSettings.mcpAuthPrompts) == 0 {
		return nil
	}
	var out []*claudeMCPAuthPromptState
	for _, p := range a.agent.claudeSettings.mcpAuthPrompts {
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
	if a.agent.claudeSettings.mcpAuthPrompts == nil {
		a.agent.claudeSettings.mcpAuthPrompts = make(map[string]*claudeMCPAuthPromptState)
	}
	k := claudeMCPAuthPromptKey(sid, srv)
	if cur := a.agent.claudeSettings.mcpAuthPrompts[k]; cur != nil {
		return
	}
	a.agent.claudeSettings.mcpAuthPrompts[k] = &claudeMCPAuthPromptState{sessionID: sid, serverName: srv}
}

func (a *app) startClaudeMCPAuthForServer(serverID, sessionID, serverName string, services ui.Services) {
	entSID, rawSessionID := splitServerEntityID(sessionID)
	sid := normalizeServerID(serverID)
	if sid == localServerID && entSID != localServerID {
		sid = entSID
	}
	k := claudeMCPAuthPromptKey(sessionID, serverName)
	prompt := a.agent.claudeSettings.mcpAuthPrompts[k]
	if prompt == nil {
		return
	}
	prompt.busy = true
	prompt.errMsg = ""
	a.invalidateAllWindows()

	finish := func(authURL string, err error) {
		apply := func() {
			p := a.agent.claudeSettings.mcpAuthPrompts[k]
			if p == nil {
				return
			}
			p.busy = false
			if err != nil {
				p.errMsg = err.Error()
			} else {
				p.authURL = strings.TrimSpace(authURL)
				if p.authURL != "" && a.runtimeReady {
					services.OpenURL(p.authURL)
				}
			}
			a.invalidateAllWindows()
		}
		a.runOnCodexBinaryMain(apply)
	}

	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			finish("", nil)
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			url, err := svc.AuthenticateClaudeMCPServer(ctx, rawSessionID, serverName)
			finish(url, err)
		}()
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		finish("", nil)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		_, err := client.Call(ctx, "claude.mcp.authenticate", map[string]any{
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
	prompt := a.agent.claudeSettings.mcpAuthPrompts[k]
	if prompt != nil {
		prompt.busy = true
		prompt.errMsg = ""
		a.invalidateAllWindows()
	}

	finish := func(err error) {
		apply := func() {
			if err != nil {
				if p := a.agent.claudeSettings.mcpAuthPrompts[k]; p != nil {
					p.busy = false
					p.errMsg = err.Error()
				}
			} else {
				delete(a.agent.claudeSettings.mcpAuthPrompts, k)
			}
			a.invalidateAllWindows()
		}
		a.runOnCodexBinaryMain(apply)
	}

	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			finish(nil)
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			finish(svc.SubmitClaudeMCPOAuthCallback(ctx, rawSessionID, serverName, cbURL))
		}()
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		finish(nil)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := client.Call(ctx, "claude.mcp.oauth_callback", map[string]any{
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
	if prompt := a.agent.claudeSettings.mcpAuthPrompts[k]; prompt != nil {
		prompt.busy = true
		prompt.errMsg = ""
		a.invalidateAllWindows()
	}
	finish := func(err error) {
		apply := func() {
			if err != nil {
				if p := a.agent.claudeSettings.mcpAuthPrompts[k]; p != nil {
					p.busy = false
					p.errMsg = err.Error()
				}
			} else {
				delete(a.agent.claudeSettings.mcpAuthPrompts, k)
			}
			a.invalidateAllWindows()
		}
		a.runOnCodexBinaryMain(apply)
	}
	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			finish(nil)
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			finish(svc.ReconnectClaudeMCPServer(ctx, rawSessionID, serverName))
		}()
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		finish(nil)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := client.Call(ctx, "claude.mcp.reconnect", map[string]any{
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
	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = svc.StopClaudeTask(ctx, rawSessionID, taskID)
		}()
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "claude.task.stop", map[string]any{
			"session_id": rawSessionID,
			"task_id":    taskID,
		}, nil)
	}()
}

func (a *app) claudeSyncExternalThreads(projectID string, done func(imported int, err error)) {
	finish := func(imported int, err error) {
		if done != nil {
			done(imported, err)
		}
	}
	opKey := agentPendingOpKey(agentPendingSync, projectID)
	if opKey != "" && !a.beginAgentPendingOp(opKey, agentSyncOpTimeout, "") {
		finish(0, errors.New(a.msg().HistoryImportBusy()))
		return
	}
	complete := func(imported int, err error) {
		a.finishAgentPendingOp(opKey)
		finish(imported, err)
	}
	sid := localServerID
	rawProjID := projectID
	if projectID != "" {
		sid, rawProjID = splitServerEntityID(projectID)
	}
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
				defer cancel()
				imported, snap, err := svc.SyncExternalClaudeThreads(ctx, rawProjID, true)
				a.agentRunOnMain(func() {
					if err == nil {
						a.recordLocalAgentIndex(snap)
						a.invalidateAllWindows()
					}
					complete(imported, err)
				})
			}()
			return
		}
		complete(0, errors.New(a.msg().HistoryImportServiceUnavailable()))
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
		defer cancel()
		var out struct {
			Imported int                    `json:"imported"`
			Index    agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "claude.session.sync_external", map[string]any{
			"project_id":       rawProjID,
			"include_archived": true,
		}, &out)
		a.agentRunOnMain(func() {
			if err != nil {
				complete(0, err)
				return
			}
			if a.serverGenFor(sid) == gen {
				a.recordServerAgentIndex(sid, out.Index)
				a.invalidateAllWindows()
			}
			complete(out.Imported, nil)
		})
	}()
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

func claudeAccountInstanceEqual(a, b agentsvc.ClaudeAccountInstance) bool {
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

func claudeConfigEqual(a, b agentsvc.ClaudeConfig) bool {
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

func claudePromptCacheTTL(st agentsvc.ClaudeStatus) time.Duration {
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

func (a *app) applyClaudeStatus(serverID string, st agentsvc.ClaudeStatus) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agent.claude = st
		a.agent.claudeLoaded = true
		return
	}
	a.hub.mu.Lock()
	if cur := a.hub.conns[sid]; cur != nil {
		cur.claudeStatus = st
		cur.claudeLoaded = true
	}
	a.hub.mu.Unlock()
}

func (a *app) claudeStatusForServer(serverID string) (agentsvc.ClaudeStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.claude, a.agent.claudeLoaded
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	if cur := a.hub.conns[sid]; cur != nil {
		return cur.claudeStatus, cur.claudeLoaded
	}
	return agentsvc.ClaudeStatus{}, false
}

func (a *app) refreshClaudeStatusAsync() {
	a.refreshClaudeStatusForServerAsync(localServerID, false)
}

func (a *app) claudeFormForServer(sid string) *claudeSettingsFormState {
	if sid == localServerID {
		return &a.agent.claudeSettings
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
	return q != nil && q.err == nil && q.generation == a.serverGenFor(sid)
}

func (a *app) refreshClaudeStatusForServerAsync(serverID string, force bool) {
	sid := normalizeServerID(serverID)
	client := a.serverClientFor(sid)
	var svc localAgentService
	if client == nil {
		if !a.agentUseLocalFallback(sid) {
			return
		}
		svc = a.ensureLocalAgentSvc()
		if svc == nil {
			return
		}
	}

	form := a.claudeFormForServer(sid)
	gen := a.serverGenFor(sid)
	if !force {
		if q := form.statusQuery; q.matches(gen, client == nil) && q.err == nil {
			return
		}
	}
	query := &claudeStatusQuery{generation: gen, fallback: client == nil}
	form.statusQuery = query
	go func() {
		var st agentsvc.ClaudeStatus
		var err error
		if svc != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
			defer cancel()
			st, err = svc.RefreshClaudeStatus(ctx, force)
			if st.Installed {
				// A failed capability probe can still supply a usable status.
				err = nil
			}
		} else {
			// Two-stage SWR: fetch zero-subprocess cached snapshot immediately (~1ms)
			// so the model picker populates right away, then run live claude.refresh
			// only when forced or when the cached snapshot is not yet probed / missing models.
			var cached agentsvc.ClaudeStatus
			haveCached := false
			if !force {
				fastCtx, fastCancel := context.WithTimeout(context.Background(), 4*time.Second)
				_, cacheErr := client.Call(fastCtx, "claude.status", nil, &cached)
				fastCancel()
				if cacheErr == nil {
					haveCached = true
					snap := cached
					a.runOnCodexBinaryMain(func() {
						if a.serverGenFor(sid) != gen || a.serverClientFor(sid) != client {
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
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			_, err = client.Call(ctx, "claude.refresh", map[string]any{"force": force}, &st)
			if err != nil {
				if haveCached {
					st, err = cached, nil
				} else {
					var fallbackCached agentsvc.ClaudeStatus
					if _, cacheErr := client.Call(ctx, "claude.status", nil, &fallbackCached); cacheErr == nil {
						st, err = fallbackCached, nil
					}
				}
			}
		}
		a.runOnCodexBinaryMain(func() {
			if form.statusQuery != query {
				return
			}
			if a.serverGenFor(sid) != gen || a.serverClientFor(sid) != client {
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
	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			form.busy = false
			a.invalidateAllWindows()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var (
				st  agentsvc.ClaudeStatus
				err error
			)
			switch method {
			case "claude.configure":
				cfg, _ := payload.(agentsvc.ClaudeConfig)
				st, err = svc.ConfigureClaude(ctx, cfg)
			case "claude.instances.upsert":
				inst, _ := payload.(agentsvc.ClaudeAccountInstance)
				st, err = svc.UpsertClaudeInstance(ctx, inst)
			case "claude.instances.select":
				id := ""
				if m, ok := payload.(map[string]any); ok {
					id, _ = m["id"].(string)
				}
				st, err = svc.SelectClaudeInstance(ctx, id)
			case "claude.instances.remove":
				id := ""
				if m, ok := payload.(map[string]any); ok {
					id, _ = m["id"].(string)
				}
				st, err = svc.RemoveClaudeInstance(ctx, id)
			case "claude.auth.login":
				st, err = svc.StartClaudeLogin(ctx)
			case "claude.auth.cancel":
				st, err = svc.CancelClaudeLogin(ctx)
			case "claude.auth.logout":
				st, err = svc.LogoutClaude(ctx)
			case "claude.models.refresh":
				st, err = svc.RefreshClaudeModels(ctx)
			case "claude.session.sync_external":
				_, snap, sErr := svc.SyncExternalClaudeThreads(ctx, "", true)
				err = sErr
				st = svc.ClaudeStatus(ctx)
				if err == nil {
					a.runOnCodexBinaryMain(func() { a.applyAgentIndex(snap) })
				}
			default:
				st = svc.ClaudeStatus(ctx)
			}
			apply := func() {
				form.busy = false
				if err != nil {
					form.feedbackErr = err.Error()
				}
				if err == nil || st.Installed {
					a.applyClaudeStatus(sid, st)
				}
				a.invalidateAllWindows()
			}
			a.runOnCodexBinaryMain(apply)
		}()
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		form.busy = false
		a.invalidateAllWindows()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var (
			st  agentsvc.ClaudeStatus
			err error
		)
		if method == "claude.session.sync_external" {
			var syncResp struct {
				Imported int                    `json:"imported"`
				Index    agentsvc.IndexSnapshot `json:"index"`
			}
			_, err = client.Call(ctx, method, payload, &syncResp)
			if err == nil {
				a.runOnCodexBinaryMain(func() {
					a.recordServerAgentIndex(sid, syncResp.Index)
				})
			}
			_, _ = client.Call(ctx, "claude.status", nil, &st)
		} else {
			_, err = client.Call(ctx, method, payload, &st)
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

func (a *app) claudeModelsForServer(serverID string) []agentsvc.ModelOption {
	if st, ok := a.claudeStatusForServer(serverID); ok && st.Installed {
		if st.AuthStatus == agentsvc.ClaudeAuthStatusUnauthenticated {
			return nil
		}
		if len(st.Models) > 0 {
			return st.Models
		}
		return agentsvc.BuiltInClaudeModels()
	}
	if normalizeServerID(serverID) == localServerID {
		binSt := a.currentExternalCLIBinaryState(agentsvc.EngineClaude)
		if binSt.Installed {
			return agentsvc.BuiltInClaudeModels()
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
	if agentsvc.NormalizeEngine(engine) != agentsvc.EngineClaude {
		return ""
	}
	sid := normalizeServerID(serverID)
	st, loaded := a.claudeStatusForServer(sid)
	if !loaded {
		if sid == localServerID {
			binSt := a.currentExternalCLIBinaryState(agentsvc.EngineClaude)
			if !binSt.Installed && a.agent.extBinaryLoaded[agentsvc.EngineClaude] {
				return tx.ClaudeStatusMissingBinary()
			}
		}
		return ""
	}
	if !st.Installed {
		return tx.ClaudeStatusMissingBinary()
	}
	switch st.AuthState.Phase {
	case agentsvc.ClaudeAuthPhaseStarting:
		return tx.ClaudeStatusStartingAuth()
	case agentsvc.ClaudeAuthPhaseWaiting:
		return tx.ClaudeStatusWaitingAuth()
	}
	if st.AuthStatus == agentsvc.ClaudeAuthStatusUnauthenticated {
		return tx.ClaudeStatusAuthRequired()
	}
	trimmedModel := strings.TrimSpace(modelID)
	if trimmedModel != "" && st.Probed && len(st.Models) > 0 {
		if _, found := agentsvc.FindModelOption(st.Models, trimmedModel); !found {
			return tx.ClaudeSendBlockModelUnavailable()
		}
	}
	return ""
}

func (a *app) renderClaudeComposerBanner(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, serverID string,
) {
	sid := normalizeServerID(serverID)
	st, loaded := a.claudeStatusForServer(sid)
	binSt := a.currentExternalCLIBinaryState(agentsvc.EngineClaude)
	installed := st.Installed
	if !loaded && sid == localServerID {
		installed = binSt.Installed
		if !a.agent.extBinaryLoaded[agentsvc.EngineClaude] {
			return
		}
	}

	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}

	if !installed && sid == localServerID {
		tone := resolvePillTone("warning", p)
		active := codexBinaryPhaseActive(binSt.Phase)
		msg := tx.ClaudeStatusMissingBinary()
		if active && strings.TrimSpace(binSt.ProgressLine) != "" {
			msg = msg + " · " + strings.TrimSpace(binSt.ProgressLine)
		}
		banner := ui.Row(c.Key("claude-missing-bin-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
		a.applyPillSurface(banner, c, p, 18, false)
		banner.Children(func() {
			renderPillStatusGlyph(c, "claude-missing-bin-glyph-"+blkKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
			ui.Text(c, displayHomeText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
			if !active {
				instBtn := ui.ButtonBase(c.Key("claude-banner-install-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
					Background(p.Accent).Label(tx.ClaudeBannerInstallAction())
				instBtn.Children(func() {
					ui.Text(c, tx.ClaudeBannerInstallAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				instBtn.OnClick(func() {
					a.installExternalCLIBinaryAsync(agentsvc.EngineClaude)
				})
			}
		})
		return
	}

	if !loaded {
		return
	}

	phase := st.AuthState.Phase
	if phase == agentsvc.ClaudeAuthPhaseStarting || phase == agentsvc.ClaudeAuthPhaseWaiting {
		tone := resolvePillTone("info", p)
		services := c.Services()
		msg := tx.ClaudeStatusStartingAuth()
		if phase == agentsvc.ClaudeAuthPhaseWaiting {
			msg = tx.ClaudeStatusWaitingAuth()
		}
		banner := ui.Row(c.Key("claude-wait-auth-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
		a.applyPillSurface(banner, c, p, 18, false)
		banner.Children(func() {
			renderPillStatusGlyph(c, "claude-wait-auth-glyph-"+blkKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
			ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
			if authURL := strings.TrimSpace(st.AuthState.AuthorizationURL); authURL != "" {
				openBtn := ui.ButtonBase(c.Key("claude-wait-open-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
					Background(p.Accent).Label(tx.AgyBannerOpenLinkAction())
				openBtn.Children(func() {
					ui.Text(c, tx.AgyBannerOpenLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				openBtn.OnClick(func() { services.OpenURL(authURL) })
			}
			cancelBtn := ui.ButtonBase(c.Key("claude-wait-cancel-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.CodexBinCancelAction())
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(func() {
				a.runClaudeRPCForServer(sid, "claude.auth.cancel", nil, 10*time.Second)
			})
		})
		return
	}

	if st.AuthStatus == agentsvc.ClaudeAuthStatusUnauthenticated {
		tone := resolvePillTone("warning", p)
		banner := ui.Row(c.Key("claude-signin-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
		a.applyPillSurface(banner, c, p, 18, false)
		banner.Children(func() {
			renderPillStatusGlyph(c, "claude-signin-glyph-"+blkKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
			ui.Text(c, tx.ClaudeStatusAuthRequired()).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
			signBtn := ui.ButtonBase(c.Key("claude-banner-signin-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(tx.ClaudeBannerSignInAction())
			signBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			signBtn.OnClick(func() {
				a.runClaudeRPCForServer(sid, "claude.auth.login", nil, 20*time.Second)
			})
			refBtn := ui.ButtonBase(c.Key("claude-banner-refresh-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerRefreshAction())
			refBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerRefreshAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			refBtn.OnClick(func() {
				a.refreshClaudeStatusForServerAsync(sid, true)
			})
		})
		return
	}

	if blk != nil {
		pv := a.agent.ensurePaneView(blk.ID)
		effModel, _, _, _ := a.agentResolvePaneTurnOptions(blk, pv)
		if reason := a.agentClaudeSendBlockReason(tx, sid, agentsvc.EngineClaude, effModel); reason != "" {
			a.renderAgentNoticeBanner(c, p, "warning", reason)
			return
		}
		// External MCP server OAuth banners (keyed per session+server so concurrent servers never collide).
		if blk.SessionID != "" {
			prompts := a.claudeMCPAuthPromptsForSession(blk.SessionID)
			if len(prompts) > 0 {
				for _, mcpPrompt := range prompts {
					prompt := mcpPrompt
					pKey := blkKey + "-" + prompt.serverName
					tone := resolvePillTone("info", p)
					services := c.Services()
					banner := ui.Row(c.Key("claude-mcp-auth-banner-"+pKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
					a.applyPillSurface(banner, c, p, 18, false)
					banner.Children(func() {
						renderPillStatusGlyph(c, "claude-mcp-auth-glyph-"+pKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
						msg := tx.ClaudeBannerMCPAuthFmt(prompt.serverName)
						if prompt.errMsg != "" {
							msg = msg + " · " + prompt.errMsg
						}
						ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
						if prompt.authURL == "" {
							signBtn := ui.ButtonBase(c.Key("claude-mcp-signin-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Accent).Disabled(prompt.busy).Label(tx.ClaudeBannerMCPAuthSignIn())
							signBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerMCPAuthSignIn()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
							})
							signBtn.OnClick(func() {
								a.startClaudeMCPAuthForServer(sid, blk.SessionID, prompt.serverName, services)
							})

							recBtn := ui.ButtonBase(c.Key("claude-mcp-reconnect-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Hover).Border(0.5, p.Border).Disabled(prompt.busy).Label(tx.ClaudeBannerMCPReconnectAction())
							recBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerMCPReconnectAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
							})
							recBtn.OnClick(func() {
								a.reconnectClaudeMCPServerForServer(sid, blk.SessionID, prompt.serverName)
							})
						} else {
							openBtn := ui.ButtonBase(c.Key("claude-mcp-open-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerOpenLinkAction())
							openBtn.Children(func() {
								ui.Text(c, tx.AgyBannerOpenLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
							})
							openBtn.OnClick(func() { services.OpenURL(prompt.authURL) })

							cbIn := ui.TextInputBase(c.Key("claude-mcp-cb-"+pKey), &prompt.callbackURL).
								Width(180).Height(24).Padding(0, 8).Radius(12).
								FontSize(11.5).TextColor(p.Text).PlaceholderColor(p.Muted).
								Background(p.SurfaceSubtle).Border(0.5, p.Border).
								Placeholder(tx.ClaudeBannerMCPAuthCallbackPlaceholder()).
								Label(tx.ClaudeBannerMCPAuthFinish())
							submitCB := func() {
								a.submitClaudeMCPOAuthCallbackForServer(sid, blk.SessionID, prompt.serverName, prompt.callbackURL)
							}
							cbIn.OnSubmit(submitCB)

							finBtn := ui.ButtonBase(c.Key("claude-mcp-finish-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Accent).Disabled(prompt.busy || strings.TrimSpace(prompt.callbackURL) == "").Label(tx.ClaudeBannerMCPAuthFinish())
							finBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerMCPAuthFinish()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
							})
							finBtn.OnClick(submitCB)
						}
						disBtn := ui.ButtonBase(c.Key("claude-mcp-dismiss-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
							Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerDismissAction())
						disBtn.Children(func() {
							ui.Text(c, tx.ClaudeBannerDismissAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
						})
						disBtn.OnClick(func() {
							delete(a.agent.claudeSettings.mcpAuthPrompts, claudeMCPAuthPromptKey(blk.SessionID, prompt.serverName))
							a.invalidateAllWindows()
						})
					})
				}
				return
			}
		}
		// Stale >200K prompt-cache compaction banner (aligns with T3 Code claudeCompaction.ts).
		if blk.SessionID != "" && st.Config.IdleCompactionMode != agentsvc.ClaudeIdleCompactionNever {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == agentsvc.EngineClaude && !sess.HasActiveWork() {
				sv := a.agent.sessions[blk.SessionID]
				var ctxTok int64
				if sv != nil && sv.tokenUsage != nil {
					ctxTok = sv.tokenUsage.LastInputTokens
					if ctxTok <= 0 {
						ctxTok = sv.tokenUsage.InputTokens
					}
				}
				if ctxTok >= agentsvc.ClaudeCompactionSuggestionMinTokens && sess.UpdatedAt > 0 {
					dismissedAt := a.agent.claudeSettings.dismissedCompact[blk.SessionID]
					age := time.Since(time.UnixMilli(sess.UpdatedAt))
					if dismissedAt != sess.UpdatedAt && age >= claudePromptCacheTTL(st) {
						tone := resolvePillTone("info", p)
						msg := tx.ClaudeBannerStaleCompactFmt(formatClaudeCompactTokenCount(ctxTok))
						banner := ui.Row(c.Key("claude-stale-compact-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
						a.applyPillSurface(banner, c, p, 18, false)
						banner.Children(func() {
							renderPillStatusGlyph(c, "claude-stale-compact-glyph-"+blkKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
							ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
							cmpBtn := ui.ButtonBase(c.Key("claude-banner-compact-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Accent).Label(tx.ClaudeBannerCompactAction())
							cmpBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerCompactAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
							})
							cmpBtn.OnClick(func() {
								if a.agent.claudeSettings.dismissedCompact == nil {
									a.agent.claudeSettings.dismissedCompact = make(map[string]int64)
								}
								a.agent.claudeSettings.dismissedCompact[blk.SessionID] = sess.UpdatedAt
								a.agentCompactSession(blk.SessionID)
							})
							keepBtn := ui.ButtonBase(c.Key("claude-banner-keep-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerKeepAction())
							keepBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerKeepAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
							})
							keepBtn.OnClick(func() {
								if a.agent.claudeSettings.dismissedCompact == nil {
									a.agent.claudeSettings.dismissedCompact = make(map[string]int64)
								}
								a.agent.claudeSettings.dismissedCompact[blk.SessionID] = sess.UpdatedAt
								a.invalidateAllWindows()
							})
						})
					}
				}
			}
		}
	}
	_ = tones
}

func (a *app) claudeAccountSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	previewSID := a.settingsPreviewServerID()
	st, loaded := a.claudeStatusForServer(previewSID)
	form := a.claudeFormForServer(previewSID)
	runTargetClaude := func(method string, payload any, timeout time.Duration, _ bool) {
		a.runClaudeRPCForServer(previewSID, method, payload, timeout)
	}

	if !form.inited || !claudeConfigEqual(form.lastSynced, st.Config) {
		form.inited = true
		form.lastSynced = st.Config
		form.activeInstanceID = strings.TrimSpace(st.Config.ActiveInstanceID)
		if form.activeInstanceID == "" {
			form.activeInstanceID = agentsvc.DefaultClaudeInstanceID
		}
		form.configDir = st.Config.ConfigDir
		if st.Config.AutoCompactWindow > 0 {
			form.autoCompactStr = strconv.FormatInt(st.Config.AutoCompactWindow, 10)
		} else {
			form.autoCompactStr = ""
		}
		form.defaultEffort = strings.TrimSpace(st.Config.DefaultEffort)
		form.idleCompactMode = st.Config.IdleCompactionMode
		if form.idleCompactMode == "" {
			form.idleCompactMode = agentsvc.ClaudeIdleCompactionReturn
		}
		form.launchArgs = st.Config.LaunchArgs
		form.customModels = strings.Join(st.Config.CustomModels, ", ")
		form.envText = formatClaudeEnvText(st.Config.Env)
	}

	client := a.serverClientFor(previewSID)
	hasControlBackend := client != nil || (previewSID == localServerID && a.agent.localSvc != nil)
	query := form.statusQuery
	if !query.matches(a.serverGenFor(previewSID), client == nil) {
		query = nil
	}
	if hasControlBackend && !loaded && query == nil {
		a.refreshClaudeStatusForServerAsync(previewSID, false)
		query = form.statusQuery
	}
	busy := form.busy || (query != nil && query.err == nil)

	instanceOpts := make([]selectOption, 0, max(1, len(st.Config.Instances)))
	if len(st.Config.Instances) == 0 {
		instanceOpts = append(instanceOpts, selectOption{
			Value: agentsvc.DefaultClaudeInstanceID,
			Label: tx.ClaudeAccountProfileDefaultName(),
		})
	} else {
		for _, inst := range st.Config.Instances {
			label := strings.TrimSpace(inst.Name)
			if label == "" || (inst.ID == agentsvc.DefaultClaudeInstanceID && strings.EqualFold(label, "Default")) {
				label = tx.ClaudeAccountProfileDefaultName()
			}
			instanceOpts = append(instanceOpts, selectOption{
				Value: inst.ID,
				Label: label,
			})
		}
	}
	activeInstID := strings.TrimSpace(form.activeInstanceID)
	if activeInstID == "" {
		activeInstID = agentsvc.DefaultClaudeInstanceID
	}

	statusSummary := tx.ClaudeAccountStatusUnknown()
	if st.Installed {
		switch st.AuthStatus {
		case agentsvc.ClaudeAuthStatusAuthenticated:
			parts := []string{tx.ClaudeAccountStatusSignedIn()}
			if st.Account.AccountLabel != "" {
				parts = append(parts, st.Account.AccountLabel)
			}
			if st.PlanLabel != "" {
				parts = append(parts, st.PlanLabel)
			}
			if st.APIProvider != "" && st.APIProvider != "firstParty" {
				parts = append(parts, tx.ClaudeAccountProviderMetaFmt(st.APIProvider))
			}
			if st.CustomEndpoint != "" {
				parts = append(parts, tx.ClaudeAccountEndpointMetaFmt(st.CustomEndpoint))
			}
			if st.TokenSource != "" && st.TokenSource != "none" {
				parts = append(parts, tx.ClaudeAccountTokenSourceMetaFmt(st.TokenSource))
			}
			if len(st.Models) > 0 {
				parts = append(parts, tx.ClaudeAccountModelsFmt(strconv.Itoa(len(st.Models))))
			}
			statusSummary = strings.Join(parts, " · ")
		case agentsvc.ClaudeAuthStatusUnauthenticated:
			statusSummary = tx.ClaudeAccountStatusSignedOut()
		}
	} else if loaded {
		statusSummary = tx.ClaudeStatusMissingBinary()
	}

	settingsHeading(c, p, tx.ClaudeAccountHeading())
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.ClaudeAccountProfileTitle(), tx.ClaudeAccountProfileDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				settingsSelect(c.Key("claude-settings-instance"), &form.activeInstanceID, instanceOpts).
					MinWidth(160).Label(tx.ClaudeAccountProfileTitle()).
					Disabled(busy || !hasControlBackend).
					OnChange(func() {
						runTargetClaude("claude.instances.select", map[string]any{
							"id": form.activeInstanceID,
						}, 25*time.Second, true)
					})
				addBtn := ui.ButtonBase(c.Key("claude-settings-instance-add")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
					Disabled(busy || !hasControlBackend).
					Label(tx.ClaudeAccountProfileAddAction())
				addBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountProfileAddAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				addBtn.OnClick(func() {
					form.addingInstance = !form.addingInstance
					a.invalidateAllWindows()
				})
				if activeInstID != agentsvc.DefaultClaudeInstanceID {
					remBtn := ui.ButtonBase(c.Key("claude-settings-instance-remove")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountProfileRemoveAction())
					remBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountProfileRemoveAction()).FontSize(12).FontWeight(500).TextColor(p.Danger).SingleLine()
					})
					remBtn.OnClick(func() {
						runTargetClaude("claude.instances.remove", map[string]any{
							"id": activeInstID,
						}, 25*time.Second, false)
					})
				}
			})
		})

		if form.addingInstance {
			settingsRule(c, p)
			createInstance := func() {
				name := strings.TrimSpace(form.newInstanceName)
				dir := strings.TrimSpace(form.newInstanceDir)
				if name == "" && dir == "" {
					return
				}
				form.addingInstance = false
				form.newInstanceName = ""
				form.newInstanceDir = ""
				runTargetClaude("claude.instances.upsert", agentsvc.ClaudeAccountInstance{
					Name:      name,
					ConfigDir: dir,
				}, 25*time.Second, true)
			}
			ui.Row(c).Padding(8, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				nameIn := ui.TextInputBase(c.Key("claude-settings-instance-new-name"), &form.newInstanceName).
					Width(180).Height(28).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.ClaudeAccountProfileNamePlaceholder()).
					Label(tx.ClaudeAccountProfileNamePlaceholder())
				nameIn.OnSubmit(createInstance)

				dirIn := ui.TextInputBase(c.Key("claude-settings-instance-new-dir"), &form.newInstanceDir).
					Grow(1).MinWidth(160).Height(28).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.ClaudeAccountProfileDirPlaceholder()).
					Label(tx.ClaudeAccountProfileDirPlaceholder())
				dirIn.OnSubmit(createInstance)

				createBtn := ui.ButtonBase(c.Key("claude-settings-instance-create")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(p.Accent).
					Disabled(busy || !hasControlBackend || (strings.TrimSpace(form.newInstanceName) == "" && strings.TrimSpace(form.newInstanceDir) == "")).
					Label(tx.ClaudeAccountProfileCreateAction())
				createBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountProfileCreateAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				createBtn.OnClick(createInstance)

				cancelBtn := ui.ButtonBase(c.Key("claude-settings-instance-cancel")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
					Label(tx.ClaudeAccountProfileCancelAction())
				cancelBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountProfileCancelAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				cancelBtn.OnClick(func() {
					form.addingInstance = false
					a.invalidateAllWindows()
				})
			})
		}

		settingsRule(c, p)
		settingsRow(c, p, tx.ClaudeAccountStatusTitle(), statusSummary, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if st.Installed && st.AuthStatus != agentsvc.ClaudeAuthStatusAuthenticated {
					signBtn := ui.ButtonBase(c.Key("claude-settings-signin")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(p.Accent).Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeBannerSignInAction())
					signBtn.Children(func() {
						ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
					})
					signBtn.OnClick(func() {
						runTargetClaude("claude.auth.login", nil, 20*time.Second, false)
					})
				}
				retryInitial := !loaded && query != nil && query.err != nil
				if st.Installed || retryInitial {
					refBtn := ui.ButtonBase(c.Key("claude-settings-refresh")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountRefreshAction())
					refBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountRefreshAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					refBtn.OnClick(func() {
						if retryInitial {
							a.refreshClaudeStatusForServerAsync(previewSID, true)
							return
						}
						runTargetClaude("claude.models.refresh", nil, 25*time.Second, true)
					})
				}
				if st.Installed {
					impBtn := ui.ButtonBase(c.Key("claude-settings-import")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountImportAction())
					impBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountImportAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					impBtn.OnClick(func() {
						runTargetClaude("claude.session.sync_external", map[string]any{"include_archived": true}, 20*time.Second, false)
					})
				}
				if st.Installed && st.AuthStatus == agentsvc.ClaudeAuthStatusAuthenticated && st.CustomEndpoint == "" && (st.APIProvider == "" || st.APIProvider == "firstParty") {
					outBtn := ui.ButtonBase(c.Key("claude-settings-signout")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountSignOutAction())
					outBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountSignOutAction()).FontSize(12).FontWeight(500).TextColor(p.Danger).SingleLine()
					})
					outBtn.OnClick(func() {
						runTargetClaude("claude.auth.logout", nil, 20*time.Second, false)
					})
				}
			})
		})

		if msg := strings.TrimSpace(st.VersionUpgradeMessage); msg != "" {
			settingsRule(c, p)
			ui.Row(c.Key("claude-settings-upgrade-advisory")).FillWidth().Padding(8, 10).Margin(8, 0, 8, 0).Radius(8).
				Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.35)).Children(func() {
				ui.Text(c, msg).FontSize(12).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
			})
		} else if len(st.UpdateRequiredModels) > 0 {
			names := make([]string, 0, len(st.UpdateRequiredModels))
			for _, um := range st.UpdateRequiredModels {
				if lbl := strings.TrimSpace(um.Name); lbl != "" {
					names = append(names, lbl)
				} else if um.Slug != "" {
					names = append(names, um.Slug)
				}
			}
			if len(names) > 0 {
				settingsRule(c, p)
				ui.Row(c.Key("claude-settings-update-models-advisory")).FillWidth().Padding(8, 10).Margin(8, 0, 8, 0).Radius(8).
					Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.35)).Children(func() {
					ui.Text(c, tx.ClaudeAccountUpdateRequiredFmt(strings.Join(names, ", "))).FontSize(12).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
				})
			}
		}

		saveCfg := func() {
			next := st.Config
			next.ConfigDir = strings.TrimSpace(form.configDir)
			next.DefaultEffort = strings.TrimSpace(form.defaultEffort)
			next.IdleCompactionMode = strings.TrimSpace(form.idleCompactMode)
			next.LaunchArgs = strings.TrimSpace(form.launchArgs)
			next.CustomModels = parseClaudeCustomModelsText(form.customModels)
			next.Env = parseClaudeEnvText(form.envText)
			if rawWin := strings.TrimSpace(form.autoCompactStr); rawWin != "" {
				if n, err := strconv.ParseInt(rawWin, 10, 64); err == nil && n > 0 {
					next.AutoCompactWindow = n
				}
			} else {
				next.AutoCompactWindow = 0
			}
			runTargetClaude("claude.configure", next, 25*time.Second, true)
		}

		settingsRule(c, p)
		settingsRow(c, p, tx.ClaudeAccountConfigDirTitle(), tx.ClaudeAccountConfigDirDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				in := ui.TextInputBase(c.Key("claude-settings-config-dir"), &form.configDir).
					Width(220).Height(28).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.ClaudeAccountConfigDirPlaceholder()).
					Label(tx.ClaudeAccountConfigDirTitle())
				in.OnSubmit(saveCfg)

				saveBtn := ui.ButtonBase(c.Key("claude-settings-config-save")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(p.Accent).Disabled(busy || !hasControlBackend).
					Label(tx.ClaudeAccountSaveAction())
				saveBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountSaveAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				saveBtn.OnClick(saveCfg)
			})
		})

		settingsRule(c, p)
		toggleLabel := tx.ClaudeAccountAdvancedShow()
		if form.showAdvanced {
			toggleLabel = tx.ClaudeAccountAdvancedHide()
		}
		ui.Row(c).Padding(8, 0).AlignItems(ui.Center).Children(func() {
			advBtn := ui.ButtonBase(c.Key("claude-settings-advanced-toggle")).
				Height(24).Padding(0, 8).Radius(6).Center().
				Background(ui.Transparent).Label(toggleLabel)
			advBtn.Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, toggleLabel).FontSize(12).FontWeight(500).TextColor(p.Muted).SingleLine()
				})
			})
			advBtn.OnClick(func() {
				form.showAdvanced = !form.showAdvanced
				a.invalidateAllWindows()
			})
		})

		if form.showAdvanced {
			settingsRule(c, p)
			effortOpts := []selectOption{
				{Value: "", Label: tx.ClaudeAccountDefaultEffortAuto()},
				{Value: "low", Label: tx.AgentEffortLow()},
				{Value: "medium", Label: tx.AgentEffortMedium()},
				{Value: "high", Label: tx.AgentEffortHigh()},
				{Value: "xhigh", Label: tx.AgentEffortXHigh()},
				{Value: "max", Label: tx.AgentEffortMax()},
			}
			settingsRow(c, p, tx.ClaudeAccountDefaultEffortTitle(), tx.ClaudeAccountDefaultEffortDesc(), func() {
				settingsSelect(c.Key("claude-settings-default-effort"), &form.defaultEffort, effortOpts).
					MinWidth(210).Label(tx.ClaudeAccountDefaultEffortTitle()).
					Disabled(busy || !hasControlBackend).
					OnChange(saveCfg)
			})

			settingsRule(c, p)
			idleOpts := []selectOption{
				{Value: agentsvc.ClaudeIdleCompactionReturn, Label: tx.ClaudeAccountIdleCompactReturn()},
				{Value: agentsvc.ClaudeIdleCompactionBeforeExpiry, Label: tx.ClaudeAccountIdleCompactBeforeExpiry()},
				{Value: agentsvc.ClaudeIdleCompactionAfterIdle, Label: tx.ClaudeAccountIdleCompactAfterIdle()},
				{Value: agentsvc.ClaudeIdleCompactionNever, Label: tx.ClaudeAccountIdleCompactNever()},
			}
			settingsRow(c, p, tx.ClaudeAccountIdleCompactTitle(), tx.ClaudeAccountIdleCompactDesc(), func() {
				settingsSelect(c.Key("claude-settings-idle-compact"), &form.idleCompactMode, idleOpts).
					MinWidth(210).Label(tx.ClaudeAccountIdleCompactTitle()).
					Disabled(busy || !hasControlBackend).
					OnChange(saveCfg)
			})

			settingsRule(c, p)
			settingsRow(c, p, tx.ClaudeAccountAutoCompactTitle(), tx.ClaudeAccountAutoCompactDesc(), func() {
				in := ui.TextInputBase(c.Key("claude-settings-auto-compact"), &form.autoCompactStr).
					Width(180).Height(28).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.ClaudeAccountAutoCompactPlaceholder()).
					Label(tx.ClaudeAccountAutoCompactTitle())
				in.OnSubmit(saveCfg)
			})

			settingsRule(c, p)
			settingsRow(c, p, tx.ClaudeAccountLaunchArgsTitle(), tx.ClaudeAccountLaunchArgsDesc(), func() {
				in := ui.TextInputBase(c.Key("claude-settings-launch-args"), &form.launchArgs).
					Width(220).Height(28).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.ClaudeAccountLaunchArgsPlaceholder()).
					Label(tx.ClaudeAccountLaunchArgsTitle())
				in.OnSubmit(saveCfg)
			})

			settingsRule(c, p)
			settingsRow(c, p, tx.ClaudeAccountCustomModelsTitle(), tx.ClaudeAccountCustomModelsDesc(), func() {
				in := ui.TextInputBase(c.Key("claude-settings-custom-models"), &form.customModels).
					Width(220).Height(28).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.ClaudeAccountCustomModelsPlaceholder()).
					Label(tx.ClaudeAccountCustomModelsTitle())
				in.OnSubmit(saveCfg)
			})

			settingsRule(c, p)
			settingsRow(c, p, tx.ClaudeAccountEnvTitle(), tx.ClaudeAccountEnvDesc(), func() {
				in := ui.TextInputBase(c.Key("claude-settings-env"), &form.envText).
					Width(220).Height(28).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.ClaudeAccountEnvPlaceholder()).
					Label(tx.ClaudeAccountEnvTitle())
				in.OnSubmit(saveCfg)
			})

			settingsRule(c, p)
			ui.Row(c).FillWidth().Padding(8, 0, 4, 0).Justify(ui.End).Children(func() {
				advSaveBtn := ui.ButtonBase(c.Key("claude-settings-advanced-save")).
					Height(28).Padding(0, 12).Radius(7).Center().
					Background(p.Accent).Disabled(busy || !hasControlBackend).
					Label(tx.ClaudeAccountSaveAction())
				advSaveBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountSaveAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				advSaveBtn.OnClick(saveCfg)
			})
		}

		feedback := form.feedbackErr
		if feedback == "" && query != nil && query.err != nil && !loaded {
			feedback = query.err.Error()
		}
		if feedback != "" {
			settingsRule(c, p)
			ui.Row(c).Padding(8, 0).Children(func() {
				ui.Text(c, displayHomeText(feedback)).FontSize(12).TextColor(p.Danger).Selectable()
			})
		}
	})
}
