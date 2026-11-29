//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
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
		if strings.HasPrefix(cfgDir, "~/") && home != "" {
			cfgDir = filepath.Join(home, cfgDir[2:])
		}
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
func (s *Service) UpsertClaudeInstance(ctx context.Context, rawInst agentproto.ClaudeAccountInstance) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	inst := normalizeClaudeInstance(rawInst)
	s.claude.mu.Lock()
	cfg := normalizeClaudeConfig(s.claude.cfg)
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
	s.claude.mu.Unlock()
	return s.ConfigureClaude(ctx, cfg)
}

// SelectClaudeInstance switches the active Claude account instance and re-probes with its CLAUDE_CONFIG_DIR.
func (s *Service) SelectClaudeInstance(ctx context.Context, instanceID string) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(instanceID), "claude:"))
	if targetID == "" {
		targetID = agentproto.DefaultClaudeInstanceID
	}
	s.claude.mu.Lock()
	cfg := normalizeClaudeConfig(s.claude.cfg)
	var chosen *agentproto.ClaudeAccountInstance
	for i := range cfg.Instances {
		if cfg.Instances[i].ID == targetID {
			cp := cfg.Instances[i]
			chosen = &cp
			break
		}
	}
	s.claude.mu.Unlock()
	if chosen == nil {
		return s.ClaudeStatus(ctx), fmt.Errorf("Claude instance %q not found", targetID)
	}
	cfg.ActiveInstanceID = chosen.ID
	cfg.ConfigDir = chosen.ConfigDir
	cfg.AutoCompactWindow = chosen.AutoCompactWindow
	cfg.DefaultEffort = chosen.DefaultEffort
	cfg.CustomModels = chosen.CustomModels
	cfg.LaunchArgs = chosen.LaunchArgs
	cfg.Env = chosen.Env
	cfg.IdleCompactionMode = chosen.IdleCompactionMode
	return s.ConfigureClaude(ctx, cfg)
}

// RemoveClaudeInstance deletes a non-default named Claude instance and falls back to the default instance.
func (s *Service) RemoveClaudeInstance(ctx context.Context, instanceID string) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(instanceID), "claude:"))
	if targetID == "" || targetID == agentproto.DefaultClaudeInstanceID {
		return s.ClaudeStatus(ctx), errors.New("cannot remove the default Claude instance")
	}
	s.claude.mu.Lock()
	cfg := normalizeClaudeConfig(s.claude.cfg)
	kept := make([]agentproto.ClaudeAccountInstance, 0, len(cfg.Instances))
	for _, inst := range cfg.Instances {
		if inst.ID != targetID {
			kept = append(kept, inst)
		}
	}
	cfg.Instances = kept
	delete(s.claude.probesByInstance, targetID)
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
	s.claude.mu.Unlock()
	return s.ConfigureClaude(ctx, cfg)
}

// ClaudeModelCatalogAndRoutes returns the latest probed/merged Claude model catalog and
// canonical-slug -> wire-apiModel routing table for the active Claude instance.
func (s *Service) ClaudeModelCatalogAndRoutes() ([]agentproto.ModelOption, map[string]string) {
	s.claude.mu.Lock()
	activeID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	s.claude.mu.Unlock()
	return s.ClaudeModelCatalogAndRoutesForInstance(activeID)
}

// ClaudeModelCatalogAndRoutesForInstance returns the probed model catalog and routing table
// isolated to one named Claude account instance (so concurrent OAuth & Bedrock/Gateway sessions
// never collide on models or wire routes).
func (s *Service) ClaudeModelCatalogAndRoutesForInstance(providerInstanceID string) ([]agentproto.ModelOption, map[string]string) {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claude.mu.Lock()
	if entry := s.claude.probesByInstance[instID]; entry != nil && len(entry.status.Models) > 0 {
		models := append([]agentproto.ModelOption(nil), entry.status.Models...)
		routes := maps.Clone(entry.status.ModelRoutes)
		s.claude.mu.Unlock()
		return models, routes
	}
	if instID == normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID) && s.claude.cachedProbe != nil && len(s.claude.cachedProbe.Models) > 0 {
		models := append([]agentproto.ModelOption(nil), s.claude.cachedProbe.Models...)
		routes := maps.Clone(s.claude.cachedProbe.ModelRoutes)
		s.claude.mu.Unlock()
		return models, routes
	}
	s.claude.mu.Unlock()
	cfg := s.ClaudeConfigForInstance(instID)
	return mergeClaudeModels(nil, cfg.CustomModels, "", nil), nil
}

// ProbeClaudeWorkspaceSnapshot probes a specific project cwd for a named Claude instance to inspect
// project-level `.claude/settings.json` model routes, effort caps, and settings fingerprint.
func (s *Service) ProbeClaudeWorkspaceSnapshot(ctx context.Context, instanceID, cwd string) (agentproto.ClaudeCapabilitiesProbe, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	binPath := s.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return agentproto.ClaudeCapabilitiesProbe{}, errors.New("Claude Code CLI (`claude`) is not installed")
	}
	instID := normalizeClaudeInstanceID(instanceID)
	cfg := s.ClaudeConfigForInstance(instID)
	cfgDir := s.ResolveClaudeConfigDirForInstance(instID)
	baseEnv, _ := s.buildBaseEnvironment(ctx)
	return probeClaudeCapabilitiesWithOptions(ctx, binPath, cfgDir, cwd, baseEnv, cfg.Env, s.ClaudeRuntimePluginDirs(cwd))
}

// ClaudeProbeFingerprintForInstance returns the probe settings fingerprint captured for an instance
// (used by ClaudeCodeModelRoutes equivalence check before applying global routes to a project cwd).
func (s *Service) ClaudeProbeFingerprintForInstance(providerInstanceID string) string {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	if entry := s.claude.probesByInstance[instID]; entry != nil {
		return entry.status.SettingsFingerprint
	}
	if instID == normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID) && s.claude.cachedProbe != nil {
		return s.claude.cachedProbe.SettingsFingerprint
	}
	return ""
}

// ClaudeScopedLimitName returns the probed model-scoped rate-limit bucket display name (if any).
func (s *Service) ClaudeScopedLimitName() string {
	s.claude.mu.Lock()
	activeID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	s.claude.mu.Unlock()
	return s.ClaudeScopedLimitNameForInstance(activeID)
}

// ClaudeScopedLimitNameForInstance returns the model-scoped rate-limit bucket display name for one instance.
func (s *Service) ClaudeScopedLimitNameForInstance(providerInstanceID string) string {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	if entry := s.claude.probesByInstance[instID]; entry != nil {
		return entry.status.ScopedLimitName
	}
	if instID == normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID) && s.claude.cachedProbe != nil {
		return s.claude.cachedProbe.ScopedLimitName
	}
	return ""
}

// HandleClaudeRateLimitEvent merges a streamed `rate_limit_event` frame into the active Claude instance.
func (s *Service) HandleClaudeRateLimitEvent(raw json.RawMessage) {
	s.claude.mu.Lock()
	activeID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	s.claude.mu.Unlock()
	s.HandleClaudeRateLimitEventForInstance(activeID, raw)
}

// HandleClaudeRateLimitEventForInstance merges a streamed `rate_limit_event` frame into the exact
// Claude account instance that emitted it (preventing multi-account rate-limit crosstalk) and
// broadcasts `account_rate_limits_updated`.
func (s *Service) HandleClaudeRateLimitEventForInstance(providerInstanceID string, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claude.mu.Lock()
	activeID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	scopedName := ""
	var current *kongproto.ProviderAccountLimits
	var email, planLabel string
	var src *agentproto.ClaudeStatus
	if entry := s.claude.probesByInstance[instID]; entry != nil {
		src = &entry.status
	} else if instID == activeID && s.claude.cachedProbe != nil {
		src = s.claude.cachedProbe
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
	s.claude.mu.Unlock()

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
	current.CheckedAt = nowISO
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

	s.claude.mu.Lock()
	if entry := s.claude.probesByInstance[instID]; entry != nil {
		cp := *current
		cp.Windows = append([]kongproto.LimitWindow(nil), current.Windows...)
		entry.status.UsageLimits = &cp
		entry.hasUsage = true
	}
	if instID == activeID && s.claude.cachedProbe != nil {
		cp := *current
		cp.Windows = append([]kongproto.LimitWindow(nil), current.Windows...)
		s.claude.cachedProbe.UsageLimits = &cp
	}
	cb := s.callbacks.onRateLimitsUpdated
	s.claude.mu.Unlock()

	if cb != nil {
		cb(*current)
	}
}

// RequeueClaudeUnreadSteer re-queues a Claude steer prompt that Claude did not read before
// finishing/restarting so user instructions are never silently lost (matching T3 Code).
func (s *Service) RequeueClaudeUnreadSteer(sessionID string, req ProviderTurnRequest) {
	sid := strings.TrimSpace(sessionID)
	prompt := strings.TrimSpace(req.Prompt)
	if sid == "" || prompt == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = s.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID:       sid,
			Prompt:          prompt,
			Model:           req.Model,
			ReasoningEffort: req.Effort,
			ServiceTier:     req.ServiceTier,
			RuntimeMode:     req.RuntimeMode,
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
func (s *Service) GenerateClaudeSessionTitle(ctx context.Context, sess agentproto.Session, regenerate bool) (string, error) {
	drv, ok := s.DriverForEngine(agentproto.EngineClaude)
	if !ok {
		return "", ErrUnsupportedCapability
	}
	if _, ok := drv.(TextGeneratorProvider); !ok {
		return "", ErrUnsupportedCapability
	}
	binPath := s.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return "", errors.New("Claude Code CLI (`claude`) is not installed")
	}
	hist := s.loadLocalHistory(LocalHistoryNamespaceClaude, sess.ID)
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
				txt := TruncateUTF8Runes(strings.TrimSpace(it.Text), min(1200, remaining))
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
	prompt := s.sessionTitlePrompt(sess, regenerate) + "\n\nConversation:\n" + strings.Join(snippetParts, "\n")
	res, err := s.GenerateClaudeText(ctx, agentproto.ClaudeTextGenRequest{
		Kind:              agentproto.ClaudeTextGenKindTitle,
		Prompt:            prompt,
		Model:             "claude-haiku-4-5",
		InstanceID:        sess.UserSelection.ProviderInstanceID,
		IncludeJSONSchema: true,
	})
	if err != nil {
		return "", err
	}
	return SanitizeGeneratedSessionTitle(res.Title), nil
}

// IsClaudeTextOnlyModel reports whether model previously rejected image attachments.
func (s *Service) IsClaudeTextOnlyModel(model string) bool {
	if s == nil {
		return false
	}
	key := strings.ToLower(strings.TrimSpace(model))
	if key == "" {
		return false
	}
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	return s.claude.textOnlyModels != nil && s.claude.textOnlyModels[key]
}

// MarkClaudeTextOnlyModel caches that model rejects image attachments so future passes skip images.
func (s *Service) MarkClaudeTextOnlyModel(model string) {
	if s == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(model))
	if key == "" {
		return
	}
	s.claude.mu.Lock()
	if s.claude.textOnlyModels == nil {
		s.claude.textOnlyModels = make(map[string]bool)
	}
	s.claude.textOnlyModels[key] = true
	s.claude.mu.Unlock()
}

// GenerateClaudeText runs a one-shot non-persistent Claude text-generation pass via the registered Claude driver.
func (s *Service) GenerateClaudeText(ctx context.Context, req agentproto.ClaudeTextGenRequest) (agentproto.ClaudeTextGenResult, error) {
	if s == nil {
		return agentproto.ClaudeTextGenResult{}, errors.New("claude text generator unavailable")
	}
	if drv, ok := s.DriverForEngine(agentproto.EngineClaude); ok {
		if tg, ok := drv.(TextGeneratorProvider); ok {
			return tg.GenerateText(ctx, req)
		}
	}
	return agentproto.ClaudeTextGenResult{}, errors.New("claude driver with text generation capability is not registered")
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

type backgroundTaskGuardSession interface {
	HasRunningBackgroundTasks() bool
}

type backgroundTaskCountSession interface {
	RunningBackgroundTaskCount() int
}

type backgroundWakeupPendingSession interface {
	HasPendingBackgroundWakeup() bool
}

func providerSessionBackgroundState(ps ProviderSession) sessionBackgroundState {
	if ps == nil {
		return sessionBackgroundState{}
	}
	var st sessionBackgroundState
	if cs, ok := ps.(backgroundTaskCountSession); ok {
		st.count = cs.RunningBackgroundTaskCount()
	} else if guard, ok := ps.(backgroundTaskGuardSession); ok && guard.HasRunningBackgroundTasks() {
		st.count = 1
	}
	if wp, ok := ps.(backgroundWakeupPendingSession); ok && wp.HasPendingBackgroundWakeup() {
		st.wakeupPending = true
	}
	return st
}

func (s *Service) providerBackgroundStatesBySession() map[string]sessionBackgroundState {
	s.providers.providerMu.Lock()
	defer s.providers.providerMu.Unlock()
	if len(s.providers.providerSessions) == 0 {
		return nil
	}
	var states map[string]sessionBackgroundState
	for sid, managed := range s.providers.providerSessions {
		if managed == nil || managed.ps == nil || sid == "" {
			continue
		}
		st := providerSessionBackgroundState(managed.ps)
		if st.count > 0 || st.wakeupPending {
			if states == nil {
				states = make(map[string]sessionBackgroundState, 2)
			}
			states[sid] = st
		}
	}
	return states
}

func (s *Service) providerBackgroundState(sessionID string) sessionBackgroundState {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return sessionBackgroundState{}
	}
	return providerSessionBackgroundState(s.activeProviderSession(sid))
}

func (s *Service) activeProviderSession(sessionID string) ProviderSession {
	s.providers.providerMu.Lock()
	defer s.providers.providerMu.Unlock()
	if m := s.providers.providerSessions[strings.TrimSpace(sessionID)]; m != nil {
		return m.ps
	}
	return nil
}

// AuthenticateClaudeMCPServer starts OAuth sign-in for an external MCP server on an active Claude session.
func (s *Service) AuthenticateClaudeMCPServer(ctx context.Context, sessionID, serverName string) (string, error) {
	ps := s.activeProviderSession(sessionID)
	if ps == nil {
		return "", errors.New("Claude session has no active process")
	}
	mcpSess, ok := ps.(claudeMCPOAuthSession)
	if !ok {
		return "", ErrUnsupportedCapability
	}
	return mcpSess.AuthenticateMCPServer(ctx, serverName)
}

// SubmitClaudeMCPOAuthCallback submits the pasted OAuth callback URL to complete external MCP login.
func (s *Service) SubmitClaudeMCPOAuthCallback(ctx context.Context, sessionID, serverName, callbackURL string) error {
	ps := s.activeProviderSession(sessionID)
	if ps == nil {
		return errors.New("Claude session has no active process")
	}
	mcpSess, ok := ps.(claudeMCPOAuthSession)
	if !ok {
		return ErrUnsupportedCapability
	}
	return mcpSess.SubmitMCPOAuthCallback(ctx, serverName, callbackURL)
}

// ReconnectClaudeMCPServer reconnects an external MCP server on an active Claude session.
func (s *Service) ReconnectClaudeMCPServer(ctx context.Context, sessionID, serverName string) error {
	ps := s.activeProviderSession(sessionID)
	if ps == nil {
		return errors.New("Claude session has no active process")
	}
	mcpSess, ok := ps.(claudeMCPOAuthSession)
	if !ok {
		return ErrUnsupportedCapability
	}
	return mcpSess.ReconnectMCPServer(ctx, serverName)
}

// HandleClaudeResumeCompactionNever persists IdleCompactionMode="never" on the target instance
// when the user picks "Never ask again" in Claude CLI's resume-compaction dialog.
func (s *Service) HandleClaudeResumeCompactionNever(providerInstanceID string) {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claude.mu.Lock()
	cfg := cloneClaudeConfig(s.claude.cfg)
	if normalizeClaudeInstanceID(cfg.ActiveInstanceID) == instID {
		cfg.IdleCompactionMode = agentproto.ClaudeIdleCompactionNever
	}
	for i := range cfg.Instances {
		if normalizeClaudeInstanceID(cfg.Instances[i].ID) == instID {
			cfg.Instances[i].IdleCompactionMode = agentproto.ClaudeIdleCompactionNever
		}
	}
	s.claude.cfg = normalizeClaudeConfig(cfg)
	s.saveClaudeConfigLocked()
	s.claude.mu.Unlock()
	s.maybeBroadcastClaudeStatus(context.Background())
}

// HandleClaudeSessionTitleChanged updates a Kong session's title when Claude CLI emits
// `session_title_changed` or a `/rename` local command finishes.
func (s *Service) HandleClaudeSessionTitleChanged(sessionID, title string) {
	sid := strings.TrimSpace(sessionID)
	clean := strings.TrimSpace(title)
	if sid == "" || clean == "" {
		return
	}
	if _, snap, err := s.store.UpdateSession(sid, func(st *agentproto.Session) {
		st.Title = clean
		st.TitleAuto = false
	}); err == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
}

// StopClaudeTask stops a single background command or subagent task inside an active Claude session.
func (s *Service) StopClaudeTask(ctx context.Context, sessionID, taskID string) error {
	ps := s.activeProviderSession(sessionID)
	if ps == nil {
		return errors.New("Claude session has no active process")
	}
	taskSess, ok := ps.(claudeTaskStopSession)
	if !ok {
		return ErrUnsupportedCapability
	}
	return taskSess.StopTask(ctx, taskID)
}

func (s *Service) claudeIdleCompactionDelay(providerInstanceID string, mode string, promptCacheTTLMs int64) time.Duration {
	if mode == agentproto.ClaudeIdleCompactionAfterIdle {
		return 5 * time.Minute
	}
	const lead = 2 * time.Minute
	if promptCacheTTLMs > int64(lead/time.Millisecond) {
		return time.Duration(promptCacheTTLMs)*time.Millisecond - lead
	}
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claude.mu.Lock()
	var cached *agentproto.ClaudeStatus
	if entry := s.claude.probesByInstance[instID]; entry != nil {
		cp := entry.status
		cached = &cp
	} else if instID == normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID) && s.claude.cachedProbe != nil {
		cp := *s.claude.cachedProbe
		cached = &cp
	}
	s.claude.mu.Unlock()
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

func (s *Service) cancelClaudeIdleCompactionTimer(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.claude.mu.Lock()
	t := s.claude.idleCompactTimers[sid]
	delete(s.claude.idleCompactTimers, sid)
	s.claude.mu.Unlock()
	if t != nil {
		t.Stop()
	}
}

// scheduleClaudeIdleCompactionTimer arms a one-shot timer (zero polling) when IdleCompactionMode is
// "before_expiry" or "after_idle" and a Claude session finishes a turn at >= 200K context tokens so
// compaction runs while the prompt cache is still warm without looping or disturbing hidden children.
func (s *Service) scheduleClaudeIdleCompactionTimer(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.cancelClaudeIdleCompactionTimer(sid)
	sess, _, ok := s.store.FindSession(sid)
	if !ok || sess.EffectiveEngine() != agentproto.EngineClaude || sess.ArchivedAt != nil {
		return
	}
	// Never auto-compact hidden subagent/sidechat children or sessions with pending approvals/merge-backs.
	if sess.IsProviderNativeSubagent() || sess.IsSideChat() || sess.IsSwarmChild() || sess.Lineage.Kind == agentproto.LineageKindSubagent {
		return
	}
	if s.pendingCountForSession(sid) > 0 || (sess.SideChat != nil && sess.SideChat.MergeBackPending) {
		return
	}
	instID := sess.UserSelection.ProviderInstanceID
	cfg := s.ClaudeConfigForInstance(instID)
	mode := cfg.IdleCompactionMode
	if mode != agentproto.ClaudeIdleCompactionBeforeExpiry && mode != agentproto.ClaudeIdleCompactionAfterIdle {
		return
	}
	hist := s.loadLocalHistory(LocalHistoryNamespaceClaude, sid)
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
		if ps := s.activeProviderSession(sid); ps != nil {
			if ttlSess, ok := ps.(claudePromptCacheTTLSession); ok {
				ttlMs = ttlSess.PromptCacheTTLMs()
			}
		}
	}
	if ctxTok < agentproto.ClaudeCompactionSuggestionMinTokens {
		return
	}
	delay := s.claudeIdleCompactionDelay(instID, mode, ttlMs)
	expectedUpdatedAt := sess.UpdatedAt

	s.claude.mu.Lock()
	if s.claude.idleCompactTimers == nil {
		s.claude.idleCompactTimers = make(map[string]*time.Timer)
	}
	s.claude.idleCompactTimers[sid] = time.AfterFunc(delay, func() {
		s.claude.mu.Lock()
		delete(s.claude.idleCompactTimers, sid)
		s.claude.mu.Unlock()
		cur, _, found := s.store.FindSession(sid)
		if !found || cur.EffectiveEngine() != agentproto.EngineClaude || cur.ArchivedAt != nil || cur.Status == "running" ||
			s.isTurnActive(sid) || s.pendingCountForSession(sid) > 0 ||
			(cur.SideChat != nil && cur.SideChat.MergeBackPending) ||
			s.hasBackgroundWorkForSession(sid, time.Now()) || cur.UpdatedAt != expectedUpdatedAt {
			return
		}
		curMode := s.ClaudeConfigForInstance(cur.UserSelection.ProviderInstanceID).IdleCompactionMode
		if curMode != agentproto.ClaudeIdleCompactionBeforeExpiry && curMode != agentproto.ClaudeIdleCompactionAfterIdle {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = s.CompactSession(ctx, sid)
	})
	s.claude.mu.Unlock()
}
