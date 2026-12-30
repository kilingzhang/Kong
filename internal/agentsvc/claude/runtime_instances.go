//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/citation"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func resolveClaudeConfigDir(configDir string) string {
	home, _ := os.UserHomeDir()
	if cfgDir := strings.TrimSpace(configDir); cfgDir != "" {
		cfgDir = agentsvc.ExpandUserPath(cfgDir)
		return pathfmt.CanonicalHomePath(cfgDir)
	}
	if envDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); envDir != "" {
		return pathfmt.CanonicalHomePath(envDir)
	}
	if home != "" {
		return pathfmt.CanonicalHomePath(filepath.Join(home, ".claude"))
	}
	return ""
}

// UpsertClaudeInstance adds or updates a named Claude account instance and activates it.
func (d *Driver) UpsertClaudeInstance(ctx context.Context, rawInst agentproto.ClaudeAccountInstance) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	inst := normalizeClaudeInstance(rawInst)
	d.rt.mu.Lock()
	cfg := normalizeClaudeConfig(d.rt.cfg)
	replaced := false
	for i := range cfg.Instances {
		if cfg.Instances[i].ID == inst.ID {
			cfg.Instances[i] = inst
			replaced = true
			break
		}
	}
	if !replaced {
		cfg.Instances = append(cfg.Instances, inst)
	}
	cfg.ActiveInstanceID = inst.ID
	cfg.ConfigDir = inst.ConfigDir
	cfg.AutoCompactWindow = inst.AutoCompactWindow
	cfg.DefaultEffort = inst.DefaultEffort
	cfg.CustomModels = inst.CustomModels
	cfg.LaunchArgs = inst.LaunchArgs
	cfg.Env = inst.Env
	cfg.IdleCompactionMode = inst.IdleCompactionMode
	d.rt.mu.Unlock()
	return d.ConfigureClaude(ctx, cfg)
}

// SelectClaudeInstance switches the active Claude account instance and re-probes with its CLAUDE_CONFIG_DIR.
func (d *Driver) SelectClaudeInstance(ctx context.Context, instanceID string) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(instanceID), "claude:"))
	if targetID == "" {
		targetID = agentproto.DefaultClaudeInstanceID
	}
	d.rt.mu.Lock()
	cfg := normalizeClaudeConfig(d.rt.cfg)
	var chosen *agentproto.ClaudeAccountInstance
	for i := range cfg.Instances {
		if cfg.Instances[i].ID == targetID {
			cp := cfg.Instances[i]
			chosen = &cp
			break
		}
	}
	d.rt.mu.Unlock()
	if chosen == nil {
		return d.ClaudeStatus(ctx), fmt.Errorf("Claude instance %q not found", targetID)
	}
	cfg.ActiveInstanceID = chosen.ID
	cfg.ConfigDir = chosen.ConfigDir
	cfg.AutoCompactWindow = chosen.AutoCompactWindow
	cfg.DefaultEffort = chosen.DefaultEffort
	cfg.CustomModels = chosen.CustomModels
	cfg.LaunchArgs = chosen.LaunchArgs
	cfg.Env = chosen.Env
	cfg.IdleCompactionMode = chosen.IdleCompactionMode
	return d.ConfigureClaude(ctx, cfg)
}

// RemoveClaudeInstance deletes a non-default named Claude instance and falls back to the default instance.
func (d *Driver) RemoveClaudeInstance(ctx context.Context, instanceID string) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(instanceID), "claude:"))
	if targetID == "" || targetID == agentproto.DefaultClaudeInstanceID {
		return d.ClaudeStatus(ctx), errors.New("cannot remove the default Claude instance")
	}
	d.rt.mu.Lock()
	cfg := normalizeClaudeConfig(d.rt.cfg)
	kept := make([]agentproto.ClaudeAccountInstance, 0, len(cfg.Instances))
	for _, inst := range cfg.Instances {
		if inst.ID != targetID {
			kept = append(kept, inst)
		}
	}
	cfg.Instances = kept
	delete(d.rt.probesByInstance, targetID)
	if cfg.ActiveInstanceID == targetID {
		next := agentproto.ClaudeAccountInstance{ID: agentproto.DefaultClaudeInstanceID, Name: "Default"}
		if len(kept) > 0 {
			next = kept[0]
		}
		cfg.ActiveInstanceID = next.ID
		cfg.ConfigDir = next.ConfigDir
		cfg.AutoCompactWindow = next.AutoCompactWindow
		cfg.DefaultEffort = next.DefaultEffort
		cfg.CustomModels = next.CustomModels
		cfg.LaunchArgs = next.LaunchArgs
		cfg.Env = next.Env
		cfg.IdleCompactionMode = next.IdleCompactionMode
	}
	d.rt.mu.Unlock()
	return d.ConfigureClaude(ctx, cfg)
}

// ClaudeModelCatalogAndRoutes returns the latest probed/merged Claude model catalog and
// canonical-slug -> wire-apiModel routing table for the active Claude instance.
func (d *Driver) ClaudeModelCatalogAndRoutes() ([]agentproto.ModelOption, map[string]string) {
	d.rt.mu.Lock()
	activeID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	d.rt.mu.Unlock()
	return d.ClaudeModelCatalogAndRoutesForInstance(activeID)
}

// ClaudeModelCatalogAndRoutesForInstance returns the probed model catalog and routing table
// isolated to one named Claude account instance (so concurrent OAuth & Bedrock/Gateway sessions
// never collide on models or wire routes).
func (d *Driver) ClaudeModelCatalogAndRoutesForInstance(providerInstanceID string) ([]agentproto.ModelOption, map[string]string) {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	d.rt.mu.Lock()
	if entry := d.rt.probesByInstance[instID]; entry != nil && len(entry.status.Models) > 0 {
		models := append([]agentproto.ModelOption(nil), entry.status.Models...)
		routes := maps.Clone(entry.status.ModelRoutes)
		d.rt.mu.Unlock()
		return models, routes
	}
	if instID == normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID) && d.rt.cachedProbe != nil && len(d.rt.cachedProbe.Models) > 0 {
		models := append([]agentproto.ModelOption(nil), d.rt.cachedProbe.Models...)
		routes := maps.Clone(d.rt.cachedProbe.ModelRoutes)
		d.rt.mu.Unlock()
		return models, routes
	}
	d.rt.mu.Unlock()
	cfg := d.ClaudeConfigForInstance(instID)
	return mergeClaudeModels(nil, cfg.CustomModels, "", nil), nil
}

// ProbeClaudeWorkspaceSnapshot probes a specific project cwd for a named Claude instance to inspect
// project-level `.claude/settings.json` model routes, effort caps, and settings fingerprint.
func (d *Driver) ProbeClaudeWorkspaceSnapshot(ctx context.Context, instanceID, cwd string) (agentproto.ClaudeCapabilitiesProbe, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	binPath := d.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return agentproto.ClaudeCapabilitiesProbe{}, errors.New("Claude Code CLI (`claude`) is not installed")
	}
	instID := normalizeClaudeInstanceID(instanceID)
	cfg := d.ClaudeConfigForInstance(instID)
	cfgDir := d.ResolveClaudeConfigDirForInstance(instID)
	baseEnv, _ := d.svc.BuildBaseEnvironment(ctx)
	return probeClaudeCapabilitiesWithOptions(ctx, binPath, cfgDir, cwd, baseEnv, cfg.Env, d.runtimePluginDirs(cwd))
}

// ClaudeProbeFingerprintForInstance returns the probe settings fingerprint captured for an instance
// (used by ClaudeCodeModelRoutes equivalence check before applying global routes to a project cwd).
func (d *Driver) ClaudeProbeFingerprintForInstance(providerInstanceID string) string {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	if entry := d.rt.probesByInstance[instID]; entry != nil {
		return entry.status.SettingsFingerprint
	}
	if instID == normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID) && d.rt.cachedProbe != nil {
		return d.rt.cachedProbe.SettingsFingerprint
	}
	return ""
}

// ClaudeScopedLimitName returns the probed model-scoped rate-limit bucket display name (if any).
func (d *Driver) ClaudeScopedLimitName() string {
	d.rt.mu.Lock()
	activeID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	d.rt.mu.Unlock()
	return d.ClaudeScopedLimitNameForInstance(activeID)
}

// ClaudeScopedLimitNameForInstance returns the model-scoped rate-limit bucket display name for one instance.
func (d *Driver) ClaudeScopedLimitNameForInstance(providerInstanceID string) string {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	if entry := d.rt.probesByInstance[instID]; entry != nil {
		return entry.status.ScopedLimitName
	}
	if instID == normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID) && d.rt.cachedProbe != nil {
		return d.rt.cachedProbe.ScopedLimitName
	}
	return ""
}

// HandleClaudeRateLimitEvent merges a streamed `rate_limit_event` frame into the active Claude instance.
func (d *Driver) HandleClaudeRateLimitEvent(raw json.RawMessage) {
	d.rt.mu.Lock()
	activeID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	d.rt.mu.Unlock()
	d.HandleClaudeRateLimitEventForInstance(activeID, raw)
}

// HandleClaudeRateLimitEventForInstance merges a streamed `rate_limit_event` frame into the exact
// Claude account instance that emitted it (preventing multi-account rate-limit crosstalk) and
// broadcasts `account_rate_limits_updated`.
func (d *Driver) HandleClaudeRateLimitEventForInstance(providerInstanceID string, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	instID := normalizeClaudeInstanceID(providerInstanceID)
	d.rt.mu.Lock()
	activeID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	scopedName := ""
	var current *kongproto.ProviderAccountLimits
	var email, planLabel string
	var src *agentproto.ClaudeStatus
	if entry := d.rt.probesByInstance[instID]; entry != nil {
		src = &entry.status
	} else if instID == activeID && d.rt.cachedProbe != nil {
		src = d.rt.cachedProbe
	}
	if src != nil {
		scopedName = src.ScopedLimitName
		email = src.Email
		planLabel = src.PlanLabel
		if src.UsageLimits != nil {
			cp := *src.UsageLimits
			cp.Windows = append([]kongproto.LimitWindow(nil), src.UsageLimits.Windows...)
			current = &cp
		}
	}
	d.rt.mu.Unlock()

	win, ok := ParseClaudeRateLimitEventWindow(raw, scopedName)
	if !ok {
		return
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)
	if current == nil {
		acctKey := "claude:" + instID
		if email != "" {
			acctKey = "claude:" + strings.ToLower(email)
		}
		current = &kongproto.ProviderAccountLimits{
			Driver:     kongproto.ProviderClaude,
			AccountKey: acctKey,
			Email:      email,
			PlanType:   planLabel,
			CheckedAt:  nowISO,
		}
	}
	// Only this window is new. The others keep the time they were read.
	win.CheckedAt = nowISO
	replaced := false
	for i := range current.Windows {
		if current.Windows[i].ID == win.ID {
			current.Windows[i] = win
			replaced = true
			break
		}
	}
	if !replaced {
		current.Windows = append(current.Windows, win)
	}

	d.rt.mu.Lock()
	if entry := d.rt.probesByInstance[instID]; entry != nil {
		cp := *current
		cp.Windows = append([]kongproto.LimitWindow(nil), current.Windows...)
		entry.status.UsageLimits = &cp
		entry.hasUsage = true
	}
	if instID == activeID && d.rt.cachedProbe != nil {
		cp := *current
		cp.Windows = append([]kongproto.LimitWindow(nil), current.Windows...)
		d.rt.cachedProbe.UsageLimits = &cp
	}
	svc := d.svc
	d.rt.mu.Unlock()

	if svc != nil {
		lim := *current
		lim.InstanceIDs = []string{instID}
		svc.NotifyRateLimitsUpdated(lim)
	}
}

// RequeueClaudeUnreadSteer re-queues a Claude steer prompt that Claude did not read before
// finishing/restarting so user instructions are never silently lost (matching T3 Code).
func (d *Driver) RequeueClaudeUnreadSteer(sessionID string, req agentsvc.ProviderTurnRequest) {
	sid := strings.TrimSpace(sessionID)
	prompt := strings.TrimSpace(req.Prompt)
	if sid == "" || prompt == "" || d.svc.TakeBackNotice(sid, req.ClientMessageID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = d.svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID:       sid,
			Prompt:          prompt,
			Attachments:     req.Attachments,
			Media:           req.Media,
			Skills:          req.Skills,
			Mentions:        req.Mentions,
			SkipTranslation: true,
		})
	}()
}

// GenerateClaudeSessionTitle runs a lightweight non-persistent Claude CLI text-generation call
// to generate a concise title for a Claude Code session (matching T3 Code ClaudeTextGeneration).
func (d *Driver) GenerateClaudeSessionTitle(ctx context.Context, sess agentproto.Session, regenerate bool) (string, error) {
	if d == nil || d.rt == nil || d.svc == nil {
		return "", agentsvc.ErrUnsupportedCapability
	}
	binPath := d.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return "", errors.New("Claude Code CLI (`claude`) is not installed")
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
	turns := hist.Turns
	var snippetParts []string
	totalChars := 0
	const maxTitleContextChars = 8000
	for _, tr := range turns {
		for _, it := range tr.Items {
			if (it.Kind == "user" || it.Kind == "assistant") && strings.TrimSpace(it.Text) != "" {
				remaining := maxTitleContextChars - totalChars
				if remaining <= 0 {
					break
				}
				// The title model needs what the user said, not the inline
				// session references and citation links stored in the prompt.
				txt := agentsvc.TruncateUTF8Runes(strings.TrimSpace(citation.PromptDisplayText(it.Text)), min(1200, remaining))
				part := strings.ToUpper(it.Kind) + ": " + txt
				snippetParts = append(snippetParts, part)
				totalChars += len(part)
			}
		}
		if totalChars >= maxTitleContextChars {
			break
		}
	}
	if len(snippetParts) == 0 {
		return "", errors.New("session has no completed turns to title yet")
	}
	prompt := d.svc.SessionTitlePrompt(sess, regenerate) + "\n\nConversation:\n" + strings.Join(snippetParts, "\n")
	res, err := d.GenerateText(ctx, agentproto.ProviderTextGenRequest{
		Kind:              agentproto.ClaudeTextGenKindTitle,
		Prompt:            prompt,
		Model:             "claude-haiku-4-5",
		InstanceID:        sess.UserSelection.ProviderInstanceID,
		IncludeJSONSchema: true,
	})
	if err != nil {
		return "", err
	}
	return agentsvc.SanitizeGeneratedSessionTitle(res.Title), nil
}

// IsClaudeTextOnlyModel reports whether model previously rejected image attachments.
func (d *Driver) IsClaudeTextOnlyModel(model string) bool {
	if d == nil {
		return false
	}
	key := strings.ToLower(strings.TrimSpace(model))
	if key == "" {
		return false
	}
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	return d.rt.textOnlyModels != nil && d.rt.textOnlyModels[key]
}

// MarkClaudeTextOnlyModel caches that model rejects image attachments so future passes skip images.
func (d *Driver) MarkClaudeTextOnlyModel(model string) {
	if d == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(model))
	if key == "" {
		return
	}
	d.rt.mu.Lock()
	if d.rt.textOnlyModels == nil {
		d.rt.textOnlyModels = make(map[string]bool)
	}
	d.rt.textOnlyModels[key] = true
	d.rt.mu.Unlock()
}

type claudeMCPOAuthSession interface {
	ReconnectMCPServer(ctx context.Context, serverName string) error
	AuthenticateMCPServer(ctx context.Context, serverName string) (string, error)
	SubmitMCPOAuthCallback(ctx context.Context, serverName, callbackURL string) error
}

type claudePromptCacheTTLSession interface {
	PromptCacheTTLMs() int64
}

type claudeTaskStopSession interface {
	StopTask(ctx context.Context, taskID string) error
}

// AuthenticateClaudeMCPServer starts OAuth sign-in for an external MCP server on an active Claude session.
func (d *Driver) AuthenticateClaudeMCPServer(ctx context.Context, sessionID, serverName string) (string, error) {
	ps := d.svc.ActiveProviderSession(sessionID)
	if ps == nil {
		return "", errors.New("Claude session has no active process")
	}
	mcpSess, ok := ps.(claudeMCPOAuthSession)
	if !ok {
		return "", agentsvc.ErrUnsupportedCapability
	}
	return mcpSess.AuthenticateMCPServer(ctx, serverName)
}

// SubmitClaudeMCPOAuthCallback submits the pasted OAuth callback URL to complete external MCP login.
func (d *Driver) SubmitClaudeMCPOAuthCallback(ctx context.Context, sessionID, serverName, callbackURL string) error {
	ps := d.svc.ActiveProviderSession(sessionID)
	if ps == nil {
		return errors.New("Claude session has no active process")
	}
	mcpSess, ok := ps.(claudeMCPOAuthSession)
	if !ok {
		return agentsvc.ErrUnsupportedCapability
	}
	return mcpSess.SubmitMCPOAuthCallback(ctx, serverName, callbackURL)
}

// ReconnectClaudeMCPServer reconnects an external MCP server on an active Claude session.
func (d *Driver) ReconnectClaudeMCPServer(ctx context.Context, sessionID, serverName string) error {
	ps := d.svc.ActiveProviderSession(sessionID)
	if ps == nil {
		return errors.New("Claude session has no active process")
	}
	mcpSess, ok := ps.(claudeMCPOAuthSession)
	if !ok {
		return agentsvc.ErrUnsupportedCapability
	}
	return mcpSess.ReconnectMCPServer(ctx, serverName)
}

// HandleClaudeResumeCompactionNever persists IdleCompactionMode="never" on the target instance
// when the user picks "Never ask again" in Claude CLI's resume-compaction dialog.
func (d *Driver) HandleClaudeResumeCompactionNever(providerInstanceID string) {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	d.rt.mu.Lock()
	cfg := cloneClaudeConfig(d.rt.cfg)
	if normalizeClaudeInstanceID(cfg.ActiveInstanceID) == instID {
		cfg.IdleCompactionMode = agentproto.ClaudeIdleCompactionNever
	}
	for i := range cfg.Instances {
		if normalizeClaudeInstanceID(cfg.Instances[i].ID) == instID {
			cfg.Instances[i].IdleCompactionMode = agentproto.ClaudeIdleCompactionNever
		}
	}
	d.rt.cfg = normalizeClaudeConfig(cfg)
	d.saveClaudeConfigLocked()
	d.rt.mu.Unlock()
	d.maybeBroadcastClaudeStatus(context.Background())
}

// HandleClaudeSessionTitleChanged updates a Kong session's title when Claude CLI emits
// `session_title_changed` or a `/rename` local command finishes.
func (d *Driver) HandleClaudeSessionTitleChanged(sessionID, title string) {
	sid := strings.TrimSpace(sessionID)
	clean := agentsvc.UpstreamSessionTitle(title)
	if sid == "" || clean == "" {
		return
	}
	if _, snap, err := d.svc.UpdateSessionWithIndex(sid, func(st *agentproto.Session) {
		st.Title = clean
		st.TitleAuto = false
	}); err == nil {
		d.svc.NotifyIndexChanged(d.svc.WithPendingCounts(snap))
	}
}

// StopClaudeTask stops a single background command or subagent task inside an active Claude session.
func (d *Driver) StopClaudeTask(ctx context.Context, sessionID, taskID string) error {
	ps := d.svc.ActiveProviderSession(sessionID)
	if ps == nil {
		return errors.New("Claude session has no active process")
	}
	taskSess, ok := ps.(claudeTaskStopSession)
	if !ok {
		return agentsvc.ErrUnsupportedCapability
	}
	return taskSess.StopTask(ctx, taskID)
}

func (d *Driver) claudeIdleCompactionDelay(providerInstanceID string, mode string, promptCacheTTLMs int64) time.Duration {
	if mode == agentproto.ClaudeIdleCompactionAfterIdle {
		return 5 * time.Minute
	}
	const lead = 2 * time.Minute
	if promptCacheTTLMs > int64(lead/time.Millisecond) {
		return time.Duration(promptCacheTTLMs)*time.Millisecond - lead
	}
	instID := normalizeClaudeInstanceID(providerInstanceID)
	d.rt.mu.Lock()
	var cached *agentproto.ClaudeStatus
	if entry := d.rt.probesByInstance[instID]; entry != nil {
		cp := entry.status
		cached = &cp
	} else if instID == normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID) && d.rt.cachedProbe != nil {
		cp := *d.rt.cachedProbe
		cached = &cp
	}
	d.rt.mu.Unlock()
	// Fire 2m before prompt cache expires: 58m for 1h OAuth subscription cache, 3m for 5m API key/Bedrock/Vertex cache.
	if cached != nil && (cached.CustomEndpoint != "" || (cached.APIProvider != "" && cached.APIProvider != "firstParty") || cached.Account.AuthMode == "apiKey") {
		return 3 * time.Minute
	}
	return 58 * time.Minute
}

func lastClaudeTurnWasCompact(turns []agentproto.HydrateTurn) bool {
	if len(turns) == 0 {
		return false
	}
	last := turns[len(turns)-1]
	for _, it := range last.Items {
		if it.Kind == "user" {
			t := strings.TrimSpace(it.Text)
			return t == "/compact" || strings.HasPrefix(t, "/compact ")
		}
	}
	return false
}

func (d *Driver) cancelClaudeIdleCompactionTimer(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	d.rt.mu.Lock()
	t := d.rt.idleCompactTimers[sid]
	delete(d.rt.idleCompactTimers, sid)
	d.rt.mu.Unlock()
	if t != nil {
		t.Stop()
	}
}

// scheduleClaudeIdleCompactionTimer arms a one-shot timer (zero polling) when IdleCompactionMode is
// "before_expiry" or "after_idle" and a Claude session finishes a turn at >= 200K context tokens so
// compaction runs while the prompt cache is still warm without looping or disturbing hidden children.
func (d *Driver) scheduleClaudeIdleCompactionTimer(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	d.cancelClaudeIdleCompactionTimer(sid)
	sess, _, ok := d.svc.FindSession(sid)
	if !ok || sess.EffectiveEngine() != agentproto.EngineClaude || sess.ArchivedAt != nil || sess.SettledAt != nil {
		return
	}
	// Never auto-compact hidden subagent/sidechat children or sessions with pending approvals/merge-backs.
	if sess.IsProviderNativeSubagent() || sess.IsSideChat() || sess.Lineage.Kind == agentproto.LineageKindSubagent {
		return
	}
	if d.svc.WaitsOnUser(sid) || (sess.SideChat != nil && sess.SideChat.MergeBackPending) {
		return
	}
	instID := sess.UserSelection.ProviderInstanceID
	cfg := d.ClaudeConfigForInstance(instID)
	mode := cfg.IdleCompactionMode
	if mode != agentproto.ClaudeIdleCompactionBeforeExpiry && mode != agentproto.ClaudeIdleCompactionAfterIdle {
		return
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sid)
	if lastClaudeTurnWasCompact(hist.Turns) {
		return
	}
	var ctxTok int64
	var ttlMs int64
	if hist.TokenUsage != nil {
		ctxTok = hist.TokenUsage.LastTurnTotalTokens
		if ctxTok <= 0 {
			ctxTok = hist.TokenUsage.LastInputTokens + hist.TokenUsage.LastOutputTokens
		}
		ttlMs = hist.TokenUsage.PromptCacheTTLMs
	}
	if ttlMs <= 0 {
		if ps := d.svc.ActiveProviderSession(sid); ps != nil {
			if ttlSess, ok := ps.(claudePromptCacheTTLSession); ok {
				ttlMs = ttlSess.PromptCacheTTLMs()
			}
		}
	}
	if ctxTok < agentproto.ClaudeCompactionSuggestionMinTokens {
		return
	}
	delay := d.claudeIdleCompactionDelay(instID, mode, ttlMs)
	expectedUpdatedAt := sess.UpdatedAt

	d.rt.mu.Lock()
	if d.rt.idleCompactTimers == nil {
		d.rt.idleCompactTimers = make(map[string]*time.Timer)
	}
	d.rt.idleCompactTimers[sid] = time.AfterFunc(delay, func() {
		d.rt.mu.Lock()
		delete(d.rt.idleCompactTimers, sid)
		d.rt.mu.Unlock()
		cur, _, found := d.svc.FindSession(sid)
		if !found || cur.EffectiveEngine() != agentproto.EngineClaude || cur.ArchivedAt != nil || cur.SettledAt != nil || cur.Status == "running" ||
			d.svc.IsTurnActive(sid) || d.svc.WaitsOnUser(sid) ||
			(cur.SideChat != nil && cur.SideChat.MergeBackPending) ||
			d.svc.HasBackgroundWorkForSession(sid, time.Now()) || cur.UpdatedAt != expectedUpdatedAt {
			return
		}
		curMode := d.ClaudeConfigForInstance(cur.UserSelection.ProviderInstanceID).IdleCompactionMode
		if curMode != agentproto.ClaudeIdleCompactionBeforeExpiry && curMode != agentproto.ClaudeIdleCompactionAfterIdle {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = d.svc.CompactSession(ctx, sid)
	})
	d.rt.mu.Unlock()
}
