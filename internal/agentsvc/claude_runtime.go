//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"maps"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type persistedClaudeConfigDoc struct {
	Config           agentproto.ClaudeConfig  `json:"config"`
	CachedStatus     *agentproto.ClaudeStatus `json:"cached_status,omitempty"`
	CachedProbedAtMs int64                    `json:"cached_probed_at_ms,omitempty"`
	CachedBinaryPath string                   `json:"cached_binary_path,omitempty"`
	CachedConfigDir  string                   `json:"cached_config_dir,omitempty"`
}

type claudeInstanceProbeEntry struct {
	status       agentproto.ClaudeStatus
	probedAt     time.Time
	key          string
	hasUsage     bool
	fallbackUsed bool
}

type claudeStatusRefresh struct {
	done      chan struct{}
	cancel    context.CancelFunc
	config    agentproto.ClaudeConfig
	configDir string
	force     bool
	waiters   int
	status    agentproto.ClaudeStatus
	err       error
}

type activeClaudeLoginFlow struct {
	flowID string
	cancel context.CancelFunc
}

var claudeAuthURLRE = regexp.MustCompile(`https://[^\s"'<>]+`)

const claudeConfigKey = "claude_config"

func (s *Service) initClaudeRuntime() {
	LoadClaudeModelManifestFromDisk(s.stateDir)
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	s.claude.authState = agentproto.ClaudeAuthState{Phase: agentproto.ClaudeAuthPhaseIdle}
	s.claude.idleCompactTimers = make(map[string]*time.Timer)
	s.claude.probesByInstance = make(map[string]*claudeInstanceProbeEntry)
	s.claude.textOnlyModels = make(map[string]bool)
	s.claude.firstProbeDone = make(chan struct{})
	var doc persistedClaudeConfigDoc
	if !s.readConfigJSON(claudeConfigKey, &doc) {
		return
	}
	s.claude.cfg = normalizeClaudeConfig(doc.Config)
	if doc.CachedStatus != nil {
		cp := cloneClaudeStatus(*doc.CachedStatus)
		s.claude.cachedProbe = &cp
		s.claude.probedAt = time.UnixMilli(doc.CachedProbedAtMs)
		s.claude.probedKey = doc.CachedBinaryPath + "\x00" + doc.CachedConfigDir
		instID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
		s.claude.probesByInstance[instID] = &claudeInstanceProbeEntry{
			status:   cloneClaudeStatus(cp),
			probedAt: s.claude.probedAt,
			key:      s.claude.probedKey,
			hasUsage: cp.UsageLimits != nil,
		}
		if !s.claude.firstProbeClosed {
			s.claude.firstProbeClosed = true
			close(s.claude.firstProbeDone)
		}
	}
}

func normalizeClaudeInstanceID(raw string) string {
	id := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "claude:"))
	if id == "" {
		return agentproto.DefaultClaudeInstanceID
	}
	return id
}

func (s *Service) markClaudeFirstProbeSettledLocked() {
	if s.claude.firstProbeDone != nil && !s.claude.firstProbeClosed {
		s.claude.firstProbeClosed = true
		close(s.claude.firstProbeDone)
	}
}

// WaitForClaudeFirstProbe waits briefly (up to ctx deadline, or 2m max) for the initial Claude
// capability probe to settle so Bedrock/Vertex model routes are ready before the first turn starts.
// Once it times out or completes, it marks settled so subsequent turns never stall repeatedly.
func (s *Service) WaitForClaudeFirstProbe(ctx context.Context) {
	s.claude.mu.Lock()
	ch := s.claude.firstProbeDone
	closed := s.claude.firstProbeClosed
	s.claude.mu.Unlock()
	if ch == nil || closed {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	select {
	case <-ch:
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			s.claude.mu.Lock()
			s.markClaudeFirstProbeSettledLocked()
			s.claude.mu.Unlock()
		}
	}
}

func (s *Service) closeClaudeRuntime() {
	s.claude.mu.Lock()
	flow := s.claude.loginFlow
	s.claude.loginFlow = nil
	timers := s.claude.idleCompactTimers
	s.claude.idleCompactTimers = nil
	s.claude.runtimeClosed = true
	s.cancelClaudeStatusRefreshesLocked()
	s.claude.mu.Unlock()
	if flow != nil && flow.cancel != nil {
		flow.cancel()
	}
	for _, t := range timers {
		if t != nil {
			t.Stop()
		}
	}
}

func (s *Service) cancelClaudeStatusRefreshesLocked() {
	for id := range s.claude.statusRefreshes {
		s.cancelClaudeStatusRefreshLocked(id)
	}
}

func (s *Service) cancelClaudeStatusRefreshLocked(id string) {
	if refresh := s.claude.statusRefreshes[id]; refresh != nil {
		delete(s.claude.statusRefreshes, id)
		refresh.cancel()
	}
}

func (s *Service) saveClaudeConfigLocked() {
	doc := persistedClaudeConfigDoc{
		Config: s.claude.cfg,
	}
	if s.claude.cachedProbe != nil {
		cp := cloneClaudeStatus(*s.claude.cachedProbe)
		cp.AuthState = agentproto.ClaudeAuthState{Phase: agentproto.ClaudeAuthPhaseIdle}
		doc.CachedStatus = &cp
		doc.CachedProbedAtMs = s.claude.probedAt.UnixMilli()
		doc.CachedBinaryPath = cp.BinaryPath
		doc.CachedConfigDir = s.resolveClaudeConfigDirLocked()
	}
	_ = s.writeConfigJSON(claudeConfigKey, doc)
}

func slugifyClaudeInstanceID(raw string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func normalizeClaudeInstance(in agentproto.ClaudeAccountInstance) agentproto.ClaudeAccountInstance {
	id := strings.ToLower(strings.TrimSpace(in.ID))
	id = strings.TrimPrefix(id, "claude:")
	if id == "" {
		if slug := slugifyClaudeInstanceID(in.Name); slug != "" {
			id = slug
		} else if base := slugifyClaudeInstanceID(filepath.Base(strings.TrimSpace(in.ConfigDir))); base != "" && base != "." {
			id = base
		} else if seed := strings.TrimSpace(in.Name + "|" + in.ConfigDir); seed != "|" {
			var h uint32 = 2166136261
			for i := 0; i < len(seed); i++ {
				h ^= uint32(seed[i])
				h *= 16777619
			}
			id = fmt.Sprintf("profile-%08x", h)
		} else {
			id = agentproto.DefaultClaudeInstanceID
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		if id == agentproto.DefaultClaudeInstanceID {
			name = "Default"
		} else {
			name = id
		}
	}
	out := agentproto.ClaudeAccountInstance{
		ID:                 id,
		Name:               name,
		ConfigDir:          strings.TrimSpace(in.ConfigDir),
		AutoCompactWindow:  in.AutoCompactWindow,
		DefaultEffort:      strings.ToLower(strings.TrimSpace(in.DefaultEffort)),
		LaunchArgs:         strings.TrimSpace(in.LaunchArgs),
		IdleCompactionMode: strings.ToLower(strings.TrimSpace(in.IdleCompactionMode)),
	}
	if out.AutoCompactWindow < 0 {
		out.AutoCompactWindow = 0
	} else if out.AutoCompactWindow > 0 {
		if out.AutoCompactWindow < agentproto.ClaudeAutoCompactWindowMin {
			out.AutoCompactWindow = agentproto.ClaudeAutoCompactWindowMin
		} else if out.AutoCompactWindow > agentproto.ClaudeAutoCompactWindowMax {
			out.AutoCompactWindow = agentproto.ClaudeAutoCompactWindowMax
		}
	}
	switch out.IdleCompactionMode {
	case "", agentproto.ClaudeIdleCompactionReturn, agentproto.ClaudeIdleCompactionBeforeExpiry, agentproto.ClaudeIdleCompactionAfterIdle, agentproto.ClaudeIdleCompactionNever:
	default:
		out.IdleCompactionMode = agentproto.ClaudeIdleCompactionReturn
	}
	seen := make(map[string]bool)
	for _, m := range in.CustomModels {
		clean := strings.TrimSpace(m)
		if clean == "" || seen[strings.ToLower(clean)] {
			continue
		}
		seen[strings.ToLower(clean)] = true
		out.CustomModels = append(out.CustomModels, clean)
	}
	if len(in.Env) > 0 {
		envMap := make(map[string]string, len(in.Env))
		for k, v := range in.Env {
			ck := strings.TrimSpace(k)
			if ck == "" {
				continue
			}
			envMap[ck] = v
		}
		if len(envMap) > 0 {
			out.Env = envMap
		}
	}
	return out
}

func normalizeClaudeConfig(in agentproto.ClaudeConfig) agentproto.ClaudeConfig {
	activeID := strings.ToLower(strings.TrimSpace(in.ActiveInstanceID))
	activeID = strings.TrimPrefix(activeID, "claude:")
	if activeID == "" {
		activeID = agentproto.DefaultClaudeInstanceID
	}
	topInst := normalizeClaudeInstance(agentproto.ClaudeAccountInstance{
		ID:                 activeID,
		ConfigDir:          in.ConfigDir,
		AutoCompactWindow:  in.AutoCompactWindow,
		DefaultEffort:      in.DefaultEffort,
		CustomModels:       in.CustomModels,
		LaunchArgs:         in.LaunchArgs,
		Env:                in.Env,
		IdleCompactionMode: in.IdleCompactionMode,
	})
	var instances []agentproto.ClaudeAccountInstance
	seenInst := make(map[string]bool)
	foundActive := false
	for _, rawInst := range in.Instances {
		inst := normalizeClaudeInstance(rawInst)
		if seenInst[inst.ID] {
			continue
		}
		seenInst[inst.ID] = true
		if inst.ID == activeID {
			foundActive = true
			// Preserve name while taking latest edited top-level fields for active instance.
			topInst.Name = inst.Name
			inst = topInst
		}
		instances = append(instances, inst)
	}
	if !foundActive {
		instances = append([]agentproto.ClaudeAccountInstance{topInst}, instances...)
	}
	return agentproto.ClaudeConfig{
		ActiveInstanceID:   activeID,
		Instances:          instances,
		ConfigDir:          topInst.ConfigDir,
		AutoCompactWindow:  topInst.AutoCompactWindow,
		DefaultEffort:      topInst.DefaultEffort,
		CustomModels:       topInst.CustomModels,
		LaunchArgs:         topInst.LaunchArgs,
		Env:                topInst.Env,
		IdleCompactionMode: topInst.IdleCompactionMode,
	}
}

func cloneClaudeConfig(cfg agentproto.ClaudeConfig) agentproto.ClaudeConfig {
	out := cfg
	if len(cfg.CustomModels) > 0 {
		out.CustomModels = append([]string(nil), cfg.CustomModels...)
	}
	if len(cfg.Env) > 0 {
		out.Env = maps.Clone(cfg.Env)
	}
	if len(cfg.Instances) > 0 {
		out.Instances = make([]agentproto.ClaudeAccountInstance, len(cfg.Instances))
		for i, inst := range cfg.Instances {
			cp := inst
			if len(inst.CustomModels) > 0 {
				cp.CustomModels = append([]string(nil), inst.CustomModels...)
			}
			if len(inst.Env) > 0 {
				cp.Env = maps.Clone(inst.Env)
			}
			out.Instances[i] = cp
		}
	}
	return out
}

func cloneClaudeStatus(st agentproto.ClaudeStatus) agentproto.ClaudeStatus {
	out := st
	out.Config = cloneClaudeConfig(st.Config)
	if len(st.Models) > 0 {
		out.Models = agentproto.CloneModelOptions(st.Models)
	}
	if len(st.ModelRoutes) > 0 {
		out.ModelRoutes = maps.Clone(st.ModelRoutes)
	}
	if len(st.UpdateRequiredModels) > 0 {
		out.UpdateRequiredModels = append([]agentproto.ClaudeUpdateRequiredModel(nil), st.UpdateRequiredModels...)
	}
	if len(st.SlashCommands) > 0 {
		out.SlashCommands = append([]string(nil), st.SlashCommands...)
	}
	if len(st.SlashCommandDetails) > 0 {
		out.SlashCommandDetails = append([]agentproto.ClaudeSlashCommand(nil), st.SlashCommandDetails...)
	}
	if len(st.EffortCaps) > 0 {
		out.EffortCaps = maps.Clone(st.EffortCaps)
	}
	if len(st.EffortCapSources) > 0 {
		out.EffortCapSources = append([]agentproto.ClaudeSettingsEffortSource(nil), st.EffortCapSources...)
	}
	if len(st.ProbedBaseModels) > 0 {
		out.ProbedBaseModels = agentproto.CloneModelOptions(st.ProbedBaseModels)
	}
	if st.UsageLimits != nil {
		cpLim := *st.UsageLimits
		if len(st.UsageLimits.Windows) > 0 {
			cpLim.Windows = append([]kongproto.LimitWindow(nil), st.UsageLimits.Windows...)
		}
		out.UsageLimits = &cpLim
	}
	return out
}

// ResolveClaudeConfigDir returns the effective CLAUDE_CONFIG_DIR for Kong's default Claude instance.
func (s *Service) ResolveClaudeConfigDir() string {
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	return s.resolveClaudeConfigDirLocked()
}

func (s *Service) resolveClaudeConfigDirLocked() string {
	return resolveClaudeConfigDir(s.claude.cfg.ConfigDir)
}

// ResolveClaudeBinaryPath returns the currently resolved Claude Code CLI executable path
// (respecting Settings custom binary path and auto-discovered installations).
func (s *Service) ResolveClaudeBinaryPath(ctx context.Context) string {
	if st, err := s.ExternalCLIBinaryStatus(ctx, agentproto.EngineClaude); err == nil && st.Installed && strings.TrimSpace(st.ExecutablePath) != "" {
		return strings.TrimSpace(st.ExecutablePath)
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	return ""
}

// ClaudeStatus returns a zero-idle-subprocess snapshot of Claude Code CLI health,
// authentication state, discovered models, slash commands, and active config.
func (s *Service) ClaudeStatus(ctx context.Context) agentproto.ClaudeStatus {
	s.claude.mu.Lock()
	activeID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	s.claude.mu.Unlock()
	return s.ClaudeStatusForInstance(ctx, activeID)
}

// ClaudeStatusForInstance returns a zero-idle-subprocess status snapshot for a specific Claude instance.
func (s *Service) ClaudeStatusForInstance(ctx context.Context, instanceID string) agentproto.ClaudeStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := normalizeClaudeInstanceID(instanceID)
	binSt, _ := s.ExternalCLIBinaryStatus(ctx, agentproto.EngineClaude)
	pluginDirs := s.ClaudeRuntimePluginDirs(s.stateDir)
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	return s.claudeStatusForInstanceLocked(instID, binSt, pluginDirs)
}

func (s *Service) claudeStatusForInstanceLocked(instID string, binSt agentproto.ProviderBinaryState, pluginDirs []string) agentproto.ClaudeStatus {
	binPath := strings.TrimSpace(binSt.ExecutablePath)
	version := strings.TrimSpace(binSt.InstalledVersion)

	cfg := cloneClaudeConfig(claudeConfigForInstance(s.claude.cfg, instID))
	cfgDir := resolveClaudeConfigDir(cfg.ConfigDir)
	cacheKey := binPath + "\x00" + cfgDir + "\x00" + strings.Join(pluginDirs, "\x1f")

	activeID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	authState := s.claude.authState
	var cached *agentproto.ClaudeStatus
	probedKey := ""
	if entry := s.claude.probesByInstance[instID]; entry != nil {
		cached = &entry.status
		probedKey = entry.key
	} else if instID == activeID && s.claude.cachedProbe != nil {
		cached = s.claude.cachedProbe
		probedKey = s.claude.probedKey
	}
	lastErr := ""
	if instID == activeID {
		lastErr = s.claude.lastErr
	}

	if !binSt.Installed || binPath == "" {
		return agentproto.ClaudeStatus{
			Installed:     false,
			AuthStatus:    agentproto.ClaudeAuthStatusUnknown,
			Account:       agentproto.AccountStatus{SignedIn: false},
			Config:        cfg,
			AuthState:     authState,
			Models:        nil,
			SlashCommands: []string{"compact"},
			Error:         "Claude Code CLI (`claude`) was not found.",
		}
	}

	if cached != nil && probedKey == cacheKey && maps.Equal(cached.Config.Env, cfg.Env) {
		out := cloneClaudeStatus(*cached)
		out.Installed = true
		out.BinaryPath = binPath
		if out.Version == "" {
			out.Version = version
		}
		out.Config = cfg
		out.AuthState = authState
		if lastErr != "" && out.Error == "" {
			out.Error = lastErr
		}
		return out
	}

	return agentproto.ClaudeStatus{
		Installed:     true,
		BinaryPath:    binPath,
		Version:       version,
		AuthStatus:    agentproto.ClaudeAuthStatusUnknown,
		Account:       agentproto.AccountStatus{SignedIn: false},
		Config:        cfg,
		AuthState:     authState,
		Models:        mergeClaudeModelsForVersion(nil, cfg.CustomModels, version, "", nil),
		SlashCommands: []string{"compact"},
		Error:         lastErr,
	}
}

func (s *Service) maybeBroadcastClaudeStatus(ctx context.Context) agentproto.ClaudeStatus {
	st := s.ClaudeStatus(ctx)
	s.broadcastClaudeStatus(st, nil)
	return st
}

func (s *Service) broadcastClaudeStatus(st agentproto.ClaudeStatus, refresh *claudeStatusRefresh) {
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	sig := string(raw)
	s.claude.mu.Lock()
	if refresh != nil && s.claude.statusRefreshes[normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)] != refresh {
		s.claude.mu.Unlock()
		return
	}
	changed := sig != s.claude.lastBroadcast
	if changed {
		s.claude.lastBroadcast = sig
	}
	cb := s.claude.onStatusChanged
	s.claude.mu.Unlock()
	if changed && cb != nil {
		cb(cloneClaudeStatus(st))
	}
}

// RefreshClaudeStatus performs a zero-token local Claude CLI capability probe (cached for 5m unless force=true),
// updates the cached status snapshot, and broadcasts `claude_status_changed` if anything changed.
func (s *Service) RefreshClaudeStatus(ctx context.Context, force bool) (agentproto.ClaudeStatus, error) {
	s.claude.mu.Lock()
	activeID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	s.claude.mu.Unlock()
	return s.RefreshClaudeStatusForInstance(ctx, activeID, force)
}

// RefreshClaudeStatusForInstance probes one named Claude account instance independently and caches
// its models, routes, effort caps, slash commands, and usage limits without colliding with other instances.
func (s *Service) RefreshClaudeStatusForInstance(ctx context.Context, instanceID string, force bool) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return agentproto.ClaudeStatus{}, err
	}
	instID := normalizeClaudeInstanceID(instanceID)

	s.claude.mu.Lock()
	if s.claude.runtimeClosed {
		s.claude.mu.Unlock()
		return agentproto.ClaudeStatus{}, context.Canceled
	}
	cfg := claudeConfigForInstance(s.claude.cfg, instID)
	cfgDir := resolveClaudeConfigDir(cfg.ConfigDir)
	refresh := s.claude.statusRefreshes[instID]
	if refresh != nil && !refresh.matchesConfig(cfg, cfgDir) {
		s.cancelClaudeStatusRefreshLocked(instID)
		refresh = nil
	}
	if refresh == nil {
		// Each waiter has its own deadline. Bound the shared work independently.
		probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*claudeProbeTimeout)
		refresh = &claudeStatusRefresh{
			done:      make(chan struct{}),
			cancel:    cancel,
			config:    cfg,
			configDir: cfgDir,
			force:     force,
		}
		if s.claude.statusRefreshes == nil {
			s.claude.statusRefreshes = make(map[string]*claudeStatusRefresh)
		}
		s.claude.statusRefreshes[instID] = refresh
		go s.runClaudeStatusRefresh(probeCtx, instID, refresh)
	} else if force {
		refresh.force = true
	}
	refresh.waiters++
	s.claude.mu.Unlock()

	select {
	case <-refresh.done:
		return cloneClaudeStatus(refresh.status), refresh.err
	case <-ctx.Done():
		s.claude.mu.Lock()
		refresh.waiters--
		if refresh.waiters == 0 && s.claude.statusRefreshes[instID] == refresh {
			s.cancelClaudeStatusRefreshLocked(instID)
		}
		s.claude.mu.Unlock()
		return agentproto.ClaudeStatus{}, ctx.Err()
	}
}

func (r *claudeStatusRefresh) matchesConfig(cfg agentproto.ClaudeConfig, dir string) bool {
	return r.configDir == dir && r.config.ActiveInstanceID == cfg.ActiveInstanceID &&
		maps.Equal(r.config.Env, cfg.Env) && slices.Equal(r.config.CustomModels, cfg.CustomModels)
}

func (s *Service) runClaudeStatusRefresh(ctx context.Context, instID string, refresh *claudeStatusRefresh) {
	defer refresh.cancel()
	refresh.status, refresh.err = s.refreshClaudeStatusOnce(ctx, instID, refresh)
	s.claude.mu.Lock()
	if s.claude.statusRefreshes[instID] == refresh {
		delete(s.claude.statusRefreshes, instID)
	}
	close(refresh.done)
	s.claude.mu.Unlock()
}

type claudeProbeFailureContext struct {
	instID     string
	cacheKey   string
	cfgDir     string
	binPath    string
	version    string
	cfg        agentproto.ClaudeConfig
	binSt      agentproto.ProviderBinaryState
	pluginDirs []string
	refresh    *claudeStatusRefresh
}

func (s *Service) refreshClaudeStatusOnce(ctx context.Context, instID string, refresh *claudeStatusRefresh) (agentproto.ClaudeStatus, error) {
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	s.extCLI.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.extCLI.mu.Unlock()
		return agentproto.ClaudeStatus{}, err
	}
	binSt := s.buildExternalCLIStateLocked(ctx, agentproto.EngineClaude, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()
	binPath := strings.TrimSpace(binSt.ExecutablePath)
	version := strings.TrimSpace(binSt.InstalledVersion)
	cfg := refresh.config
	cfgDir := refresh.configDir
	pluginDirs := s.ClaudeRuntimePluginDirs(s.stateDir)
	cacheKey := binPath + "\x00" + cfgDir + "\x00" + strings.Join(pluginDirs, "\x1f")

	s.claude.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.claude.mu.Unlock()
		return agentproto.ClaudeStatus{}, err
	}
	active := instID == normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	if !binSt.Installed || binPath == "" {
		s.markClaudeFirstProbeSettledLocked()
		st := s.claudeStatusForInstanceLocked(instID, binSt, pluginDirs)
		s.claude.mu.Unlock()
		if active {
			s.broadcastClaudeStatus(st, refresh)
		}
		return st, nil
	}

	entry := s.claude.probesByInstance[instID]
	sameAccount := entry != nil && entry.key == cacheKey && maps.Equal(entry.status.Config.Env, cfg.Env)
	// Match T3 Code ClaudeDriver: only honor 5m TTL when fresh AND usage limits were present
	// (usage-less probes get TTL 0 so the next refresh retries usage).
	if !refresh.force && sameAccount && slices.Equal(entry.status.Config.CustomModels, cfg.CustomModels) &&
		entry.hasUsage && time.Since(entry.probedAt) < claudeProbeTTL {
		// A forced call arriving after this decision must start a fresh probe.
		delete(s.claude.statusRefreshes, instID)
		st := s.claudeStatusForInstanceLocked(instID, binSt, pluginDirs)
		s.claude.mu.Unlock()
		return st, nil
	}
	probeFn := s.claude.probeFunc
	s.claude.mu.Unlock()

	var (
		probe agentproto.ClaudeCapabilitiesProbe
		err   error
	)
	if probeFn != nil {
		probeEnv := BuildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, s.stateDir)
		probe, err = probeFn(ctx, binPath, cfgDir, probeEnv)
	} else {
		probe, err = probeClaudeCapabilitiesWithOptions(ctx, binPath, cfgDir, s.stateDir, baseEnv, cfg.Env, pluginDirs)
	}
	now := time.Now()
	if err != nil {
		return s.handleClaudeProbeFailure(ctx, claudeProbeFailureContext{
			instID: instID, cacheKey: cacheKey, cfgDir: cfgDir, binPath: binPath,
			version: version, cfg: cfg, binSt: binSt, pluginDirs: pluginDirs, refresh: refresh,
		}, err)
	}

	status := buildClaudeStatusFromProbe(probe, binSt, cfg, binPath, version, now)
	return s.commitAndBroadcastClaudeStatus(ctx, instID, cacheKey, status, now, refresh)
}

func (s *Service) handleClaudeProbeFailure(ctx context.Context, fail claudeProbeFailureContext, err error) (agentproto.ClaudeStatus, error) {
	s.claude.mu.Lock()
	if ctxErr := ctx.Err(); ctxErr != nil {
		s.claude.mu.Unlock()
		return agentproto.ClaudeStatus{}, ctxErr
	}
	active := fail.instID == normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	entry := s.claude.probesByInstance[fail.instID]
	s.markClaudeFirstProbeSettledLocked()
	if active {
		s.claude.lastErr = err.Error()
	}
	// Match T3 Code ClaudeDriver: on transient failure, reuse lastGood once (stripped of usage)
	// ONLY when organizationUuid matches exactly (prevents serving stale auth after sign-out).
	if entry != nil && entry.key == fail.cacheKey && maps.Equal(entry.status.Config.Env, fail.cfg.Env) && !entry.fallbackUsed && entry.status.AuthStatus == agentproto.ClaudeAuthStatusAuthenticated {
		curOrg := readClaudeOrgIDFromConfig(fail.cfgDir)
		if curOrg == entry.status.WorkspaceID {
			entry.fallbackUsed = true
			fallback := cloneClaudeStatus(entry.status)
			fallback.UsageLimits = nil
			fallback.Error = err.Error()
			entry.status = fallback
			if active {
				cp := cloneClaudeStatus(fallback)
				s.claude.cachedProbe = &cp
			}
		} else if active {
			s.claude.cachedProbe = nil
		}
	} else if entry != nil && entry.fallbackUsed && active {
		// On 2nd consecutive failure, drop the stale authenticated fallback.
		s.claude.cachedProbe = nil
	}
	if active {
		st := s.claudeStatusForInstanceLocked(fail.instID, fail.binSt, fail.pluginDirs)
		s.claude.mu.Unlock()
		s.broadcastClaudeStatus(st, fail.refresh)
		return st, err
	}
	s.claude.mu.Unlock()
	return agentproto.ClaudeStatus{Installed: true, BinaryPath: fail.binPath, Version: fail.version, Error: err.Error()}, err
}

func buildClaudeStatusFromProbe(probe agentproto.ClaudeCapabilitiesProbe, binSt agentproto.ProviderBinaryState, cfg agentproto.ClaudeConfig, binPath, version string, now time.Time) agentproto.ClaudeStatus {
	authStatus, acct, planLabel := classifyClaudeAuth(probe)
	effVersion := firstNonEmptyString(probe.Version, version)
	models := mergeClaudeModelsForVersion(probe.Models, cfg.CustomModels, effVersion, probe.GlobalMaxEffort, probe.EffortCaps, probe.EffortCapSources...)
	slashCmds := probe.SlashCommands
	if len(slashCmds) == 0 {
		slashCmds = []string{"compact"}
	}

	status := agentproto.ClaudeStatus{
		Installed:             true,
		BinaryPath:            binPath,
		Version:               effVersion,
		AuthStatus:            authStatus,
		Account:               acct,
		Email:                 probe.Email,
		WorkspaceID:           probe.WorkspaceID,
		SubscriptionType:      probe.SubscriptionType,
		PlanLabel:             planLabel,
		TokenSource:           probe.TokenSource,
		APIKeySource:          probe.APIKeySource,
		APIProvider:           probe.APIProvider,
		CustomEndpoint:        probe.CustomEndpoint,
		FastModeState:         probe.FastModeState,
		UnavailableReason:     probe.UnavailableReason,
		Probed:                true,
		CheckedAt:             now.UnixMilli(),
		Config:                cfg,
		Models:                models,
		ModelRoutes:           maps.Clone(probe.ModelRoutes),
		UpdateRequiredModels:  ResolveClaudeUpdateRequiredModels(effVersion),
		VersionUpgradeMessage: FormatClaudeVersionUpgradeMessageForChannel(effVersion, binSt.Source, binSt.LatestVersion),
		SlashCommands:         slashCmds,
		SlashCommandDetails:   append([]agentproto.ClaudeSlashCommand(nil), probe.SlashCommandDetails...),
		EffortCaps:            probe.EffortCaps,
		GlobalMaxEffort:       probe.GlobalMaxEffort,
		EffortCapSources:      append([]agentproto.ClaudeSettingsEffortSource(nil), probe.EffortCapSources...),
		ProbedBaseModels:      append([]agentproto.ModelOption(nil), probe.Models...),
		ScopedLimitName:       probe.ScopedLimitName,
		UsageLimits:           probe.UsageLimits,
		ProbeCwd:              probe.ProbeCwd,
		SettingsFingerprint:   probe.SettingsFingerprint,
	}
	if authStatus == agentproto.ClaudeAuthStatusUnauthenticated {
		status.Error = "Claude Code is not authenticated. Run `claude auth login` and refresh."
	}
	return status
}

func (s *Service) commitAndBroadcastClaudeStatus(ctx context.Context, instID, cacheKey string, status agentproto.ClaudeStatus, now time.Time, refresh *claudeStatusRefresh) (agentproto.ClaudeStatus, error) {
	s.claude.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.claude.mu.Unlock()
		return agentproto.ClaudeStatus{}, err
	}
	active := instID == normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	status.Config = cloneClaudeConfig(claudeConfigForInstance(s.claude.cfg, instID))
	status.AuthState = s.claude.authState
	cp := cloneClaudeStatus(status)
	if s.claude.probesByInstance == nil {
		s.claude.probesByInstance = make(map[string]*claudeInstanceProbeEntry)
	}
	if status.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
		delete(s.claude.probesByInstance, instID)
	} else {
		s.claude.probesByInstance[instID] = &claudeInstanceProbeEntry{
			status:       cloneClaudeStatus(cp),
			probedAt:     now,
			key:          cacheKey,
			hasUsage:     cp.UsageLimits != nil,
			fallbackUsed: false,
		}
	}
	if active {
		s.claude.cachedProbe = &cp
		s.claude.probedAt = now
		s.claude.probedKey = cacheKey
		s.claude.lastErr = ""
		s.saveClaudeConfigLocked()
	}
	s.markClaudeFirstProbeSettledLocked()
	rateLimitCb := s.callbacks.onRateLimitsUpdated
	s.claude.mu.Unlock()

	if status.UsageLimits != nil && rateLimitCb != nil {
		rateLimitCb(*status.UsageLimits)
	}
	if active {
		s.broadcastClaudeStatus(status, refresh)
	}
	return status, nil
}

// RefreshClaudeModels forces a fresh zero-token Claude CLI capability/model probe.
func (s *Service) RefreshClaudeModels(ctx context.Context) (agentproto.ClaudeStatus, error) {
	return s.RefreshClaudeStatus(ctx, true)
}

// ConfigureClaude persists Claude Code config (custom CLAUDE_CONFIG_DIR, custom models, autoCompactWindow,
// launch args, env vars, idle compaction policy) and invalidates the capability probe cache when needed.
func (s *Service) ConfigureClaude(ctx context.Context, cfg agentproto.ClaudeConfig) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	norm := normalizeClaudeConfig(cfg)
	s.claude.mu.Lock()
	activeID := normalizeClaudeInstanceID(norm.ActiveInstanceID)
	changed := s.claude.cfg.ConfigDir != norm.ConfigDir || !maps.Equal(s.claude.cfg.Env, norm.Env) || s.claude.cfg.ActiveInstanceID != norm.ActiveInstanceID
	s.claude.cfg = norm
	for id, refresh := range s.claude.statusRefreshes {
		cfg := claudeConfigForInstance(norm, id)
		if !refresh.matchesConfig(cfg, resolveClaudeConfigDir(cfg.ConfigDir)) {
			s.cancelClaudeStatusRefreshLocked(id)
		}
	}
	for id, entry := range s.claude.probesByInstance {
		cfg := claudeConfigForInstance(norm, id)
		if entry.status.Config.ActiveInstanceID != cfg.ActiveInstanceID ||
			!maps.Equal(entry.status.Config.Env, cfg.Env) ||
			entry.status.Config.ConfigDir != cfg.ConfigDir {
			delete(s.claude.probesByInstance, id)
		}
	}
	if changed {
		s.claude.cachedProbe = nil
		s.claude.probedKey = ""
		s.claude.probedAt = time.Time{}
		s.claude.lastErr = ""
		delete(s.claude.probesByInstance, activeID)
	} else if s.claude.cachedProbe != nil {
		s.claude.cachedProbe.Config = norm
		// Re-merge from clean ProbedBaseModels (not already-merged Models) and retain GlobalMaxEffort/EffortCapSources!
		baseProbed := s.claude.cachedProbe.ProbedBaseModels
		s.claude.cachedProbe.Models = mergeClaudeModelsForVersion(
			baseProbed,
			norm.CustomModels,
			s.claude.cachedProbe.Version,
			s.claude.cachedProbe.GlobalMaxEffort,
			s.claude.cachedProbe.EffortCaps,
			s.claude.cachedProbe.EffortCapSources...,
		)
		if entry := s.claude.probesByInstance[activeID]; entry != nil {
			entry.status.Config = norm
			entry.status.Models = append([]agentproto.ModelOption(nil), s.claude.cachedProbe.Models...)
		}
	}
	s.saveClaudeConfigLocked()
	s.claude.mu.Unlock()

	if changed {
		_, _ = s.RefreshClaudeStatus(ctx, true)
	}
	return s.maybeBroadcastClaudeStatus(ctx), nil
}

// StartClaudeLogin launches `claude auth login` in the background, captures any browser authorization
// URL printed by the CLI, and automatically refreshes ClaudeStatus when sign-in finishes.
func (s *Service) StartClaudeLogin(ctx context.Context) (agentproto.ClaudeStatus, error) {
	return s.StartClaudeLoginForInstance(ctx, "")
}
