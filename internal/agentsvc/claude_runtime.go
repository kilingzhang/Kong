//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/usagesvc"
)

type persistedClaudeConfigDoc struct {
	Config           ClaudeConfig  `json:"config"`
	CachedStatus     *ClaudeStatus `json:"cached_status,omitempty"`
	CachedProbedAtMs int64         `json:"cached_probed_at_ms,omitempty"`
	CachedBinaryPath string        `json:"cached_binary_path,omitempty"`
	CachedConfigDir  string        `json:"cached_config_dir,omitempty"`
}

type claudeInstanceProbeEntry struct {
	status       ClaudeStatus
	probedAt     time.Time
	key          string
	hasUsage     bool
	fallbackUsed bool
}

type claudeStatusRefresh struct {
	done      chan struct{}
	cancel    context.CancelFunc
	config    ClaudeConfig
	configDir string
	force     bool
	waiters   int
	status    ClaudeStatus
	err       error
}

type persistedClaudeSessionData struct {
	SessionID       string              `json:"session_id"`
	ThreadID        string              `json:"thread_id,omitempty"`
	ResumeSessionAt string              `json:"resume_session_at,omitempty"`
	ForkHeadUUID    string              `json:"fork_head_uuid,omitempty"`
	Turns           []HydrateTurn       `json:"turns,omitempty"`
	TokenUsage      *TokenUsageSnapshot `json:"token_usage,omitempty"`
	TurnDiff        string              `json:"turn_diff,omitempty"`
}

type activeClaudeLoginFlow struct {
	flowID string
	cancel context.CancelFunc
}

var claudeAuthURLRE = regexp.MustCompile(`https://[^\s"'<>]+`)

func (s *Service) claudeConfigFilePath() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "claude-config.json")
}

func (s *Service) claudeSessionDataPath(sessionID string) string {
	if strings.TrimSpace(s.stateDir) == "" || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "claude_sessions", cleanKey+".json")
}

func (s *Service) initClaudeRuntime() {
	LoadClaudeModelManifestFromDisk(s.stateDir)
	s.claudeMu.Lock()
	defer s.claudeMu.Unlock()
	s.claudeAuthState = ClaudeAuthState{Phase: ClaudeAuthPhaseIdle}
	s.claudeMemHistory = make(map[string]persistedClaudeSessionData)
	s.claudeIdleCompactTimers = make(map[string]*time.Timer)
	s.claudeProbesByInstance = make(map[string]*claudeInstanceProbeEntry)
	s.claudeTextOnlyModels = make(map[string]bool)
	s.claudeFirstProbeDone = make(chan struct{})
	p := s.claudeConfigFilePath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var doc persistedClaudeConfigDoc
	if json.Unmarshal(raw, &doc) != nil {
		return
	}
	s.claudeCfg = normalizeClaudeConfig(doc.Config)
	if doc.CachedStatus != nil {
		cp := cloneClaudeStatus(*doc.CachedStatus)
		s.claudeCachedProbe = &cp
		s.claudeProbedAt = time.UnixMilli(doc.CachedProbedAtMs)
		s.claudeProbedKey = doc.CachedBinaryPath + "\x00" + doc.CachedConfigDir
		instID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
		s.claudeProbesByInstance[instID] = &claudeInstanceProbeEntry{
			status:   cloneClaudeStatus(cp),
			probedAt: s.claudeProbedAt,
			key:      s.claudeProbedKey,
			hasUsage: cp.UsageLimits != nil,
		}
		if !s.claudeFirstProbeClosed {
			s.claudeFirstProbeClosed = true
			close(s.claudeFirstProbeDone)
		}
	}
}

func normalizeClaudeInstanceID(raw string) string {
	id := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "claude:"))
	if id == "" {
		return DefaultClaudeInstanceID
	}
	return id
}

func (s *Service) markClaudeFirstProbeSettledLocked() {
	if s.claudeFirstProbeDone != nil && !s.claudeFirstProbeClosed {
		s.claudeFirstProbeClosed = true
		close(s.claudeFirstProbeDone)
	}
}

// WaitForClaudeFirstProbe waits briefly (up to ctx deadline, or 2m max) for the initial Claude
// capability probe to settle so Bedrock/Vertex model routes are ready before the first turn starts.
// Once it times out or completes, it marks settled so subsequent turns never stall repeatedly.
func (s *Service) WaitForClaudeFirstProbe(ctx context.Context) {
	s.claudeMu.Lock()
	ch := s.claudeFirstProbeDone
	closed := s.claudeFirstProbeClosed
	s.claudeMu.Unlock()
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
			s.claudeMu.Lock()
			s.markClaudeFirstProbeSettledLocked()
			s.claudeMu.Unlock()
		}
	}
}

func (s *Service) closeClaudeRuntime() {
	s.claudeMu.Lock()
	flow := s.claudeLoginFlow
	s.claudeLoginFlow = nil
	timers := s.claudeIdleCompactTimers
	s.claudeIdleCompactTimers = nil
	s.claudeRuntimeClosed = true
	s.cancelClaudeStatusRefreshesLocked()
	s.claudeMu.Unlock()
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
	for id := range s.claudeStatusRefreshes {
		s.cancelClaudeStatusRefreshLocked(id)
	}
}

func (s *Service) cancelClaudeStatusRefreshLocked(id string) {
	if refresh := s.claudeStatusRefreshes[id]; refresh != nil {
		delete(s.claudeStatusRefreshes, id)
		refresh.cancel()
	}
}

func (s *Service) saveClaudeConfigLocked() {
	p := s.claudeConfigFilePath()
	if p == "" {
		return
	}
	doc := persistedClaudeConfigDoc{
		Config: s.claudeCfg,
	}
	if s.claudeCachedProbe != nil {
		cp := cloneClaudeStatus(*s.claudeCachedProbe)
		cp.AuthState = ClaudeAuthState{Phase: ClaudeAuthPhaseIdle}
		doc.CachedStatus = &cp
		doc.CachedProbedAtMs = s.claudeProbedAt.UnixMilli()
		doc.CachedBinaryPath = cp.BinaryPath
		doc.CachedConfigDir = s.resolveClaudeConfigDirLocked()
	}
	if raw, err := json.MarshalIndent(doc, "", "  "); err == nil {
		_ = writeAtomicSecretFile(p, append(raw, '\n'))
	}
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

func normalizeClaudeInstance(in ClaudeAccountInstance) ClaudeAccountInstance {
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
			id = DefaultClaudeInstanceID
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		if id == DefaultClaudeInstanceID {
			name = "Default"
		} else {
			name = id
		}
	}
	out := ClaudeAccountInstance{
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
		if out.AutoCompactWindow < ClaudeAutoCompactWindowMin {
			out.AutoCompactWindow = ClaudeAutoCompactWindowMin
		} else if out.AutoCompactWindow > ClaudeAutoCompactWindowMax {
			out.AutoCompactWindow = ClaudeAutoCompactWindowMax
		}
	}
	switch out.IdleCompactionMode {
	case "", ClaudeIdleCompactionReturn, ClaudeIdleCompactionBeforeExpiry, ClaudeIdleCompactionAfterIdle, ClaudeIdleCompactionNever:
	default:
		out.IdleCompactionMode = ClaudeIdleCompactionReturn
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

func normalizeClaudeConfig(in ClaudeConfig) ClaudeConfig {
	activeID := strings.ToLower(strings.TrimSpace(in.ActiveInstanceID))
	activeID = strings.TrimPrefix(activeID, "claude:")
	if activeID == "" {
		activeID = DefaultClaudeInstanceID
	}
	topInst := normalizeClaudeInstance(ClaudeAccountInstance{
		ID:                 activeID,
		ConfigDir:          in.ConfigDir,
		AutoCompactWindow:  in.AutoCompactWindow,
		DefaultEffort:      in.DefaultEffort,
		CustomModels:       in.CustomModels,
		LaunchArgs:         in.LaunchArgs,
		Env:                in.Env,
		IdleCompactionMode: in.IdleCompactionMode,
	})
	var instances []ClaudeAccountInstance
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
		instances = append([]ClaudeAccountInstance{topInst}, instances...)
	}
	return ClaudeConfig{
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

func cloneClaudeConfig(cfg ClaudeConfig) ClaudeConfig {
	out := cfg
	if len(cfg.CustomModels) > 0 {
		out.CustomModels = append([]string(nil), cfg.CustomModels...)
	}
	if len(cfg.Env) > 0 {
		out.Env = maps.Clone(cfg.Env)
	}
	if len(cfg.Instances) > 0 {
		out.Instances = make([]ClaudeAccountInstance, len(cfg.Instances))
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

func cloneClaudeStatus(st ClaudeStatus) ClaudeStatus {
	out := st
	out.Config = cloneClaudeConfig(st.Config)
	if len(st.Models) > 0 {
		out.Models = cloneModelOptions(st.Models)
	}
	if len(st.ModelRoutes) > 0 {
		out.ModelRoutes = maps.Clone(st.ModelRoutes)
	}
	if len(st.UpdateRequiredModels) > 0 {
		out.UpdateRequiredModels = append([]ClaudeUpdateRequiredModel(nil), st.UpdateRequiredModels...)
	}
	if len(st.SlashCommands) > 0 {
		out.SlashCommands = append([]string(nil), st.SlashCommands...)
	}
	if len(st.SlashCommandDetails) > 0 {
		out.SlashCommandDetails = append([]ClaudeSlashCommand(nil), st.SlashCommandDetails...)
	}
	if len(st.EffortCaps) > 0 {
		out.EffortCaps = maps.Clone(st.EffortCaps)
	}
	if len(st.EffortCapSources) > 0 {
		out.EffortCapSources = append([]ClaudeSettingsEffortSource(nil), st.EffortCapSources...)
	}
	if len(st.ProbedBaseModels) > 0 {
		out.ProbedBaseModels = cloneModelOptions(st.ProbedBaseModels)
	}
	if st.UsageLimits != nil {
		cpLim := *st.UsageLimits
		if len(st.UsageLimits.Windows) > 0 {
			cpLim.Windows = append([]usagesvc.LimitWindow(nil), st.UsageLimits.Windows...)
		}
		out.UsageLimits = &cpLim
	}
	return out
}

// ResolveClaudeConfigDir returns the effective CLAUDE_CONFIG_DIR for Kong's default Claude instance.
func (s *Service) ResolveClaudeConfigDir() string {
	s.claudeMu.Lock()
	defer s.claudeMu.Unlock()
	return s.resolveClaudeConfigDirLocked()
}

func (s *Service) resolveClaudeConfigDirLocked() string {
	return resolveClaudeConfigDir(s.claudeCfg.ConfigDir)
}

// ResolveClaudeBinaryPath returns the currently resolved Claude Code CLI executable path
// (respecting Settings custom binary path and auto-discovered installations).
func (s *Service) ResolveClaudeBinaryPath(ctx context.Context) string {
	if st, err := s.ExternalCLIBinaryStatus(ctx, EngineClaude); err == nil && st.Installed && strings.TrimSpace(st.ExecutablePath) != "" {
		return strings.TrimSpace(st.ExecutablePath)
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	return ""
}

// ClaudeStatus returns a zero-idle-subprocess snapshot of Claude Code CLI health,
// authentication state, discovered models, slash commands, and active config.
func (s *Service) ClaudeStatus(ctx context.Context) ClaudeStatus {
	s.claudeMu.Lock()
	activeID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	s.claudeMu.Unlock()
	return s.ClaudeStatusForInstance(ctx, activeID)
}

// ClaudeStatusForInstance returns a zero-idle-subprocess status snapshot for a specific Claude instance.
func (s *Service) ClaudeStatusForInstance(ctx context.Context, instanceID string) ClaudeStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := normalizeClaudeInstanceID(instanceID)
	binSt, _ := s.ExternalCLIBinaryStatus(ctx, EngineClaude)
	s.claudeMu.Lock()
	defer s.claudeMu.Unlock()
	return s.claudeStatusForInstanceLocked(instID, binSt)
}

func (s *Service) claudeStatusForInstanceLocked(instID string, binSt CodexBinaryState) ClaudeStatus {
	binPath := strings.TrimSpace(binSt.ExecutablePath)
	version := strings.TrimSpace(binSt.InstalledVersion)

	cfg := cloneClaudeConfig(claudeConfigForInstance(s.claudeCfg, instID))
	cfgDir := resolveClaudeConfigDir(cfg.ConfigDir)
	cacheKey := binPath + "\x00" + cfgDir

	activeID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	authState := s.claudeAuthState
	var cached *ClaudeStatus
	probedKey := ""
	if entry := s.claudeProbesByInstance[instID]; entry != nil {
		cached = &entry.status
		probedKey = entry.key
	} else if instID == activeID && s.claudeCachedProbe != nil {
		cached = s.claudeCachedProbe
		probedKey = s.claudeProbedKey
	}
	lastErr := ""
	if instID == activeID {
		lastErr = s.claudeLastErr
	}

	if !binSt.Installed || binPath == "" {
		return ClaudeStatus{
			Installed:     false,
			AuthStatus:    ClaudeAuthStatusUnknown,
			Account:       AccountStatus{SignedIn: false},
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

	return ClaudeStatus{
		Installed:     true,
		BinaryPath:    binPath,
		Version:       version,
		AuthStatus:    ClaudeAuthStatusUnknown,
		Account:       AccountStatus{SignedIn: false},
		Config:        cfg,
		AuthState:     authState,
		Models:        mergeClaudeModelsForVersion(nil, cfg.CustomModels, version, "", nil),
		SlashCommands: []string{"compact"},
		Error:         lastErr,
	}
}

func (s *Service) maybeBroadcastClaudeStatus(ctx context.Context) ClaudeStatus {
	st := s.ClaudeStatus(ctx)
	s.broadcastClaudeStatus(st, nil)
	return st
}

func (s *Service) broadcastClaudeStatus(st ClaudeStatus, refresh *claudeStatusRefresh) {
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	sig := string(raw)
	s.claudeMu.Lock()
	if refresh != nil && s.claudeStatusRefreshes[normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)] != refresh {
		s.claudeMu.Unlock()
		return
	}
	changed := sig != s.claudeLastBroadcast
	if changed {
		s.claudeLastBroadcast = sig
	}
	cb := s.onClaudeStatusChanged
	s.claudeMu.Unlock()
	if changed && cb != nil {
		cb(cloneClaudeStatus(st))
	}
}

// RefreshClaudeStatus performs a zero-token local Claude CLI capability probe (cached for 5m unless force=true),
// updates the cached status snapshot, and broadcasts `claude_status_changed` if anything changed.
func (s *Service) RefreshClaudeStatus(ctx context.Context, force bool) (ClaudeStatus, error) {
	s.claudeMu.Lock()
	activeID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	s.claudeMu.Unlock()
	return s.RefreshClaudeStatusForInstance(ctx, activeID, force)
}

// RefreshClaudeStatusForInstance probes one named Claude account instance independently and caches
// its models, routes, effort caps, slash commands, and usage limits without colliding with other instances.
func (s *Service) RefreshClaudeStatusForInstance(ctx context.Context, instanceID string, force bool) (ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ClaudeStatus{}, err
	}
	instID := normalizeClaudeInstanceID(instanceID)

	s.claudeMu.Lock()
	if s.claudeRuntimeClosed {
		s.claudeMu.Unlock()
		return ClaudeStatus{}, context.Canceled
	}
	cfg := claudeConfigForInstance(s.claudeCfg, instID)
	cfgDir := resolveClaudeConfigDir(cfg.ConfigDir)
	refresh := s.claudeStatusRefreshes[instID]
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
		if s.claudeStatusRefreshes == nil {
			s.claudeStatusRefreshes = make(map[string]*claudeStatusRefresh)
		}
		s.claudeStatusRefreshes[instID] = refresh
		go s.runClaudeStatusRefresh(probeCtx, instID, refresh)
	} else if force {
		refresh.force = true
	}
	refresh.waiters++
	s.claudeMu.Unlock()

	select {
	case <-refresh.done:
		return cloneClaudeStatus(refresh.status), refresh.err
	case <-ctx.Done():
		s.claudeMu.Lock()
		refresh.waiters--
		if refresh.waiters == 0 && s.claudeStatusRefreshes[instID] == refresh {
			s.cancelClaudeStatusRefreshLocked(instID)
		}
		s.claudeMu.Unlock()
		return ClaudeStatus{}, ctx.Err()
	}
}

func (r *claudeStatusRefresh) matchesConfig(cfg ClaudeConfig, dir string) bool {
	return r.configDir == dir && r.config.ActiveInstanceID == cfg.ActiveInstanceID &&
		maps.Equal(r.config.Env, cfg.Env) && slices.Equal(r.config.CustomModels, cfg.CustomModels)
}

func (s *Service) runClaudeStatusRefresh(ctx context.Context, instID string, refresh *claudeStatusRefresh) {
	defer refresh.cancel()
	refresh.status, refresh.err = s.refreshClaudeStatusOnce(ctx, instID, refresh)
	s.claudeMu.Lock()
	if s.claudeStatusRefreshes[instID] == refresh {
		delete(s.claudeStatusRefreshes, instID)
	}
	close(refresh.done)
	s.claudeMu.Unlock()
}

func (s *Service) refreshClaudeStatusOnce(ctx context.Context, instID string, refresh *claudeStatusRefresh) (ClaudeStatus, error) {
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	s.extCLIMu.Lock()
	if err := ctx.Err(); err != nil {
		s.extCLIMu.Unlock()
		return ClaudeStatus{}, err
	}
	binSt := s.buildExternalCLIStateLocked(ctx, EngineClaude, baseEnv, mergedPath)
	s.extCLIMu.Unlock()
	binPath := strings.TrimSpace(binSt.ExecutablePath)
	version := strings.TrimSpace(binSt.InstalledVersion)
	cfg := refresh.config
	cfgDir := refresh.configDir
	cacheKey := binPath + "\x00" + cfgDir

	s.claudeMu.Lock()
	if err := ctx.Err(); err != nil {
		s.claudeMu.Unlock()
		return ClaudeStatus{}, err
	}
	active := instID == normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	if !binSt.Installed || binPath == "" {
		s.markClaudeFirstProbeSettledLocked()
		st := s.claudeStatusForInstanceLocked(instID, binSt)
		s.claudeMu.Unlock()
		if active {
			s.broadcastClaudeStatus(st, refresh)
		}
		return st, nil
	}

	entry := s.claudeProbesByInstance[instID]
	sameAccount := entry != nil && entry.key == cacheKey && maps.Equal(entry.status.Config.Env, cfg.Env)
	// Match T3 Code ClaudeDriver: only honor 5m TTL when fresh AND usage limits were present
	// (usage-less probes get TTL 0 so the next refresh retries usage).
	if !refresh.force && sameAccount && slices.Equal(entry.status.Config.CustomModels, cfg.CustomModels) &&
		entry.hasUsage && time.Since(entry.probedAt) < claudeProbeTTL {
		// A forced call arriving after this decision must start a fresh probe.
		delete(s.claudeStatusRefreshes, instID)
		st := s.claudeStatusForInstanceLocked(instID, binSt)
		s.claudeMu.Unlock()
		return st, nil
	}
	probeFn := s.claudeProbeFunc
	s.claudeMu.Unlock()

	var (
		probe ClaudeCapabilitiesProbe
		err   error
	)
	if probeFn != nil {
		probeEnv := buildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, s.stateDir)
		probe, err = probeFn(ctx, binPath, cfgDir, probeEnv)
	} else {
		probe, err = probeClaudeCapabilitiesWithOptions(ctx, binPath, cfgDir, s.stateDir, baseEnv, cfg.Env)
	}
	now := time.Now()
	if err != nil {
		s.claudeMu.Lock()
		if ctxErr := ctx.Err(); ctxErr != nil {
			s.claudeMu.Unlock()
			return ClaudeStatus{}, ctxErr
		}
		active := instID == normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
		entry := s.claudeProbesByInstance[instID]
		s.markClaudeFirstProbeSettledLocked()
		if active {
			s.claudeLastErr = err.Error()
		}
		// Match T3 Code ClaudeDriver: on transient failure, reuse lastGood once (stripped of usage)
		// ONLY when organizationUuid matches exactly (prevents serving stale auth after sign-out).
		if entry != nil && entry.key == cacheKey && maps.Equal(entry.status.Config.Env, cfg.Env) && !entry.fallbackUsed && entry.status.AuthStatus == ClaudeAuthStatusAuthenticated {
			curOrg := readClaudeOrgIDFromConfig(cfgDir)
			if curOrg == entry.status.WorkspaceID {
				entry.fallbackUsed = true
				fallback := cloneClaudeStatus(entry.status)
				fallback.UsageLimits = nil
				fallback.Error = err.Error()
				entry.status = fallback
				if active {
					cp := cloneClaudeStatus(fallback)
					s.claudeCachedProbe = &cp
				}
			} else if active {
				s.claudeCachedProbe = nil
			}
		} else if entry != nil && entry.fallbackUsed && active {
			// On 2nd consecutive failure, drop the stale authenticated fallback.
			s.claudeCachedProbe = nil
		}
		if active {
			st := s.claudeStatusForInstanceLocked(instID, binSt)
			s.claudeMu.Unlock()
			s.broadcastClaudeStatus(st, refresh)
			return st, err
		}
		s.claudeMu.Unlock()
		return ClaudeStatus{Installed: true, BinaryPath: binPath, Version: version, Error: err.Error()}, err
	}

	authStatus, acct, planLabel := classifyClaudeAuth(probe)
	effVersion := firstNonEmptyString(probe.Version, version)
	models := mergeClaudeModelsForVersion(probe.Models, cfg.CustomModels, effVersion, probe.GlobalMaxEffort, probe.EffortCaps, probe.EffortCapSources...)
	slashCmds := probe.SlashCommands
	if len(slashCmds) == 0 {
		slashCmds = []string{"compact"}
	}

	status := ClaudeStatus{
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
		SlashCommandDetails:   append([]ClaudeSlashCommand(nil), probe.SlashCommandDetails...),
		EffortCaps:            probe.EffortCaps,
		GlobalMaxEffort:       probe.GlobalMaxEffort,
		EffortCapSources:      append([]ClaudeSettingsEffortSource(nil), probe.EffortCapSources...),
		ProbedBaseModels:      append([]ModelOption(nil), probe.Models...),
		ScopedLimitName:       probe.ScopedLimitName,
		UsageLimits:           probe.UsageLimits,
		ProbeCwd:              probe.ProbeCwd,
		SettingsFingerprint:   probe.SettingsFingerprint,
	}
	if authStatus == ClaudeAuthStatusUnauthenticated {
		status.Error = "Claude Code is not authenticated. Run `claude auth login` and refresh."
	}

	s.claudeMu.Lock()
	if err := ctx.Err(); err != nil {
		s.claudeMu.Unlock()
		return ClaudeStatus{}, err
	}
	active = instID == normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	status.Config = cloneClaudeConfig(claudeConfigForInstance(s.claudeCfg, instID))
	status.AuthState = s.claudeAuthState
	cp := cloneClaudeStatus(status)
	if s.claudeProbesByInstance == nil {
		s.claudeProbesByInstance = make(map[string]*claudeInstanceProbeEntry)
	}
	if authStatus == ClaudeAuthStatusUnauthenticated {
		delete(s.claudeProbesByInstance, instID)
	} else {
		s.claudeProbesByInstance[instID] = &claudeInstanceProbeEntry{
			status:       cloneClaudeStatus(cp),
			probedAt:     now,
			key:          cacheKey,
			hasUsage:     cp.UsageLimits != nil,
			fallbackUsed: false,
		}
	}
	if active {
		s.claudeCachedProbe = &cp
		s.claudeProbedAt = now
		s.claudeProbedKey = cacheKey
		s.claudeLastErr = ""
		s.saveClaudeConfigLocked()
	}
	s.markClaudeFirstProbeSettledLocked()
	rateLimitCb := s.onRateLimitsUpdated
	s.claudeMu.Unlock()

	if status.UsageLimits != nil && rateLimitCb != nil {
		rateLimitCb(*status.UsageLimits)
	}

	if active {
		s.broadcastClaudeStatus(status, refresh)
	}
	return status, nil
}

// RefreshClaudeModels forces a fresh zero-token Claude CLI capability/model probe.
func (s *Service) RefreshClaudeModels(ctx context.Context) (ClaudeStatus, error) {
	return s.RefreshClaudeStatus(ctx, true)
}

// ConfigureClaude persists Claude Code config (custom CLAUDE_CONFIG_DIR, custom models, autoCompactWindow,
// launch args, env vars, idle compaction policy) and invalidates the capability probe cache when needed.
func (s *Service) ConfigureClaude(ctx context.Context, cfg ClaudeConfig) (ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	norm := normalizeClaudeConfig(cfg)
	s.claudeMu.Lock()
	activeID := normalizeClaudeInstanceID(norm.ActiveInstanceID)
	changed := s.claudeCfg.ConfigDir != norm.ConfigDir || !maps.Equal(s.claudeCfg.Env, norm.Env) || s.claudeCfg.ActiveInstanceID != norm.ActiveInstanceID
	s.claudeCfg = norm
	for id, refresh := range s.claudeStatusRefreshes {
		cfg := claudeConfigForInstance(norm, id)
		if !refresh.matchesConfig(cfg, resolveClaudeConfigDir(cfg.ConfigDir)) {
			s.cancelClaudeStatusRefreshLocked(id)
		}
	}
	for id, entry := range s.claudeProbesByInstance {
		cfg := claudeConfigForInstance(norm, id)
		if entry.status.Config.ActiveInstanceID != cfg.ActiveInstanceID ||
			!maps.Equal(entry.status.Config.Env, cfg.Env) ||
			entry.status.Config.ConfigDir != cfg.ConfigDir {
			delete(s.claudeProbesByInstance, id)
		}
	}
	if changed {
		s.claudeCachedProbe = nil
		s.claudeProbedKey = ""
		s.claudeProbedAt = time.Time{}
		s.claudeLastErr = ""
		delete(s.claudeProbesByInstance, activeID)
	} else if s.claudeCachedProbe != nil {
		s.claudeCachedProbe.Config = norm
		// Re-merge from clean ProbedBaseModels (not already-merged Models) and retain GlobalMaxEffort/EffortCapSources!
		baseProbed := s.claudeCachedProbe.ProbedBaseModels
		s.claudeCachedProbe.Models = mergeClaudeModelsForVersion(
			baseProbed,
			norm.CustomModels,
			s.claudeCachedProbe.Version,
			s.claudeCachedProbe.GlobalMaxEffort,
			s.claudeCachedProbe.EffortCaps,
			s.claudeCachedProbe.EffortCapSources...,
		)
		if entry := s.claudeProbesByInstance[activeID]; entry != nil {
			entry.status.Config = norm
			entry.status.Models = append([]ModelOption(nil), s.claudeCachedProbe.Models...)
		}
	}
	s.saveClaudeConfigLocked()
	s.claudeMu.Unlock()

	if changed {
		_, _ = s.RefreshClaudeStatus(ctx, true)
	}
	return s.maybeBroadcastClaudeStatus(ctx), nil
}

// StartClaudeLogin launches `claude auth login` in the background, captures any browser authorization
// URL printed by the CLI, and automatically refreshes ClaudeStatus when sign-in finishes.
func (s *Service) StartClaudeLogin(ctx context.Context) (ClaudeStatus, error) {
	return s.StartClaudeLoginForInstance(ctx, "")
}

// StartClaudeLoginForInstance launches `claude auth login` scoped to a specific Claude instance.
func (s *Service) StartClaudeLoginForInstance(ctx context.Context, instanceID string) (ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := strings.TrimSpace(instanceID)
	if instID == "" {
		s.claudeMu.Lock()
		instID = normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
		s.claudeMu.Unlock()
	} else {
		instID = normalizeClaudeInstanceID(instID)
	}
	binPath := s.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return s.ClaudeStatusForInstance(ctx, instID), errors.New("Claude Code CLI (`claude`) is not installed.")
	}

	cfg := s.ClaudeConfigForInstance(instID)
	cfgDir := s.ResolveClaudeConfigDirForInstance(instID)

	s.claudeMu.Lock()
	if s.claudeLoginFlow != nil && s.claudeLoginFlow.cancel != nil {
		s.claudeLoginFlow.cancel()
		s.claudeLoginFlow = nil
	}
	flowID := fmt.Sprintf("claude-auth-%d", time.Now().UnixNano())
	flowCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	s.claudeLoginFlow = &activeClaudeLoginFlow{flowID: flowID, cancel: cancel}
	s.claudeAuthState = ClaudeAuthState{
		Phase:   ClaudeAuthPhaseStarting,
		FlowID:  flowID,
		Message: "Starting Claude Code sign-in...",
	}
	s.claudeMu.Unlock()

	s.maybeBroadcastClaudeStatus(ctx)

	baseEnv, _ := s.buildBaseEnvironment(ctx)
	cmd := exec.CommandContext(flowCtx, binPath, "auth", "login")
	hideCmdWindow(cmd)
	cmd.Env = buildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, "")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		s.finishClaudeLoginFlow(flowID, ClaudeAuthPhaseFailed, "", err.Error())
		return s.maybeBroadcastClaudeStatus(ctx), err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		s.finishClaudeLoginFlow(flowID, ClaudeAuthPhaseFailed, "", err.Error())
		return s.maybeBroadcastClaudeStatus(ctx), err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		s.finishClaudeLoginFlow(flowID, ClaudeAuthPhaseFailed, "", err.Error())
		return s.maybeBroadcastClaudeStatus(ctx), err
	}

	scanPipe := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if u := claudeAuthURLRE.FindString(line); u != "" {
				s.claudeMu.Lock()
				if s.claudeLoginFlow != nil && s.claudeLoginFlow.flowID == flowID {
					s.claudeAuthState = ClaudeAuthState{
						Phase:            ClaudeAuthPhaseWaiting,
						FlowID:           flowID,
						AuthorizationURL: u,
						Message:          "Complete sign-in in your browser.",
					}
				}
				s.claudeMu.Unlock()
				s.maybeBroadcastClaudeStatus(context.Background())
			}
		}
	}

	go func() {
		donePipes := make(chan struct{}, 2)
		go func() { scanPipe(stdout); donePipes <- struct{}{} }()
		go func() { scanPipe(stderr); donePipes <- struct{}{} }()
		<-donePipes
		<-donePipes
		waitErr := cmd.Wait()
		if flowCtx.Err() == context.Canceled {
			s.finishClaudeLoginFlow(flowID, ClaudeAuthPhaseCancelled, "", "Sign-in cancelled.")
			return
		}
		if waitErr != nil {
			s.finishClaudeLoginFlow(flowID, ClaudeAuthPhaseFailed, "", waitErr.Error())
			return
		}
		s.finishClaudeLoginFlow(flowID, ClaudeAuthPhaseSucceeded, "", "Signed in to Claude Code.")
		s.claudeMu.Lock()
		s.cancelClaudeStatusRefreshLocked(instID)
		s.claudeMu.Unlock()
		_, _ = s.RefreshClaudeStatusForInstance(context.Background(), instID, true)
	}()

	return s.ClaudeStatusForInstance(ctx, instID), nil
}

func (s *Service) finishClaudeLoginFlow(flowID, phase, authURL, msg string) {
	s.claudeMu.Lock()
	if s.claudeLoginFlow != nil && s.claudeLoginFlow.flowID == flowID {
		s.claudeLoginFlow = nil
	}
	s.claudeAuthState = ClaudeAuthState{
		Phase:            phase,
		FlowID:           flowID,
		AuthorizationURL: authURL,
		Message:          msg,
	}
	s.claudeMu.Unlock()
	s.maybeBroadcastClaudeStatus(context.Background())
}

// CancelClaudeLogin cancels an in-flight `claude auth login` process.
func (s *Service) CancelClaudeLogin(ctx context.Context) (ClaudeStatus, error) {
	s.claudeMu.Lock()
	flow := s.claudeLoginFlow
	s.claudeLoginFlow = nil
	s.claudeAuthState = ClaudeAuthState{
		Phase:   ClaudeAuthPhaseCancelled,
		Message: "Sign-in cancelled.",
	}
	s.claudeMu.Unlock()
	if flow != nil && flow.cancel != nil {
		flow.cancel()
	}
	return s.maybeBroadcastClaudeStatus(ctx), nil
}

// LogoutClaude runs `claude auth logout`, closes active Claude sessions, and refreshes status.
func (s *Service) LogoutClaude(ctx context.Context) (ClaudeStatus, error) {
	return s.LogoutClaudeForInstance(ctx, "")
}

// LogoutClaudeForInstance runs `claude auth logout` scoped to a specific Claude instance.
func (s *Service) LogoutClaudeForInstance(ctx context.Context, instanceID string) (ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := strings.TrimSpace(instanceID)
	if instID == "" {
		s.claudeMu.Lock()
		instID = normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
		s.claudeMu.Unlock()
	} else {
		instID = normalizeClaudeInstanceID(instID)
	}
	binPath := s.ResolveClaudeBinaryPath(ctx)
	cfg := s.ClaudeConfigForInstance(instID)
	cfgDir := s.ResolveClaudeConfigDirForInstance(instID)
	if binPath != "" {
		baseEnv, _ := s.buildBaseEnvironment(ctx)
		cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(cmdCtx, binPath, "auth", "logout")
		hideCmdWindow(cmd)
		cmd.Env = buildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, "")
		_ = cmd.Run()
		cancel()
	}
	s.claudeMu.Lock()
	activeID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	s.cancelClaudeStatusRefreshLocked(instID)
	delete(s.claudeProbesByInstance, instID)
	if instID == activeID {
		s.claudeCachedProbe = nil
		s.claudeProbedKey = ""
		s.claudeProbedAt = time.Time{}
		s.claudeAuthState = ClaudeAuthState{Phase: ClaudeAuthPhaseIdle}
		s.saveClaudeConfigLocked()
	}
	s.claudeMu.Unlock()

	st, _ := s.RefreshClaudeStatusForInstance(ctx, instID, true)
	if instID == activeID {
		return s.maybeBroadcastClaudeStatus(ctx), nil
	}
	return st, nil
}

// ListClaudeSkills returns managed, user, project, plugin, and active extension Claude Code skills discovered for cwd.
func (s *Service) ListClaudeSkills(ctx context.Context, cwd string) ([]SkillMeta, error) {
	return s.ListClaudeSkillsForInstance(ctx, "", cwd)
}

// ListClaudeSkillsForInstance discovers Claude Code skills scoped to one named Claude instance and cwd.
func (s *Service) ListClaudeSkillsForInstance(_ context.Context, providerInstanceID, cwd string) ([]SkillMeta, error) {
	cfg := s.ClaudeConfigForInstance(providerInstanceID)
	cfgDir := s.ResolveClaudeConfigDirForInstance(providerInstanceID)
	base := DiscoverClaudeSkillsWithOptions(ClaudeSkillDiscoveryOptions{
		ConfigDir:  cfgDir,
		Cwd:        cwd,
		LaunchArgs: cfg.LaunchArgs,
		Env:        cfg.Env,
	})
	extSkills := s.ExtensionSkillsForCwd(cwd)
	if len(extSkills) == 0 {
		return base, nil
	}
	seen := make(map[string]bool, len(base))
	for _, sk := range base {
		seen[strings.ToLower(sk.Name)] = true
	}
	for _, esk := range extSkills {
		if !seen[strings.ToLower(esk.Name)] {
			seen[strings.ToLower(esk.Name)] = true
			base = append(base, esk)
		}
	}
	return base, nil
}

// --- Claude Session Persistence, Hydration, Compact, Fork, Rollback, and External Import ---

func (s *Service) loadClaudeSessionData(sessionID string) persistedClaudeSessionData {
	p := s.claudeSessionDataPath(sessionID)
	if p == "" {
		s.claudeHistMu.Lock()
		mem, ok := s.claudeMemHistory[sessionID]
		s.claudeHistMu.Unlock()
		if ok {
			return cloneClaudeSessionData(mem)
		}
		return persistedClaudeSessionData{SessionID: sessionID}
	}
	info, statErr := os.Stat(p)
	s.claudeHistMu.Lock()
	genBefore := s.claudeHistSaveGen
	if statErr == nil {
		stamp := sessionDiskFileStamp{modTimeUnixNano: info.ModTime().UnixNano(), size: info.Size()}
		if cur, ok := s.claudeMemHistoryStamp[sessionID]; ok && cur == stamp {
			if mem, hasMem := s.claudeMemHistory[sessionID]; hasMem {
				s.claudeHistMu.Unlock()
				return cloneClaudeSessionData(mem)
			}
		}
	} else if mem, hasMem := s.claudeMemHistory[sessionID]; hasMem {
		s.claudeHistMu.Unlock()
		return cloneClaudeSessionData(mem)
	}
	s.claudeHistMu.Unlock()
	if statErr != nil {
		return persistedClaudeSessionData{SessionID: sessionID}
	}
	if raw, err := os.ReadFile(p); err == nil {
		var doc persistedClaudeSessionData
		if json.Unmarshal(raw, &doc) == nil {
			stamp := sessionDiskFileStamp{modTimeUnixNano: info.ModTime().UnixNano(), size: info.Size()}
			s.claudeHistMu.Lock()
			if s.claudeHistSaveGen == genBefore {
				if s.claudeMemHistory == nil {
					s.claudeMemHistory = make(map[string]persistedClaudeSessionData)
				}
				if s.claudeMemHistoryStamp == nil {
					s.claudeMemHistoryStamp = make(map[string]sessionDiskFileStamp)
				}
				if len(s.claudeMemHistory) >= maxCachedSessionDiskHistories {
					if _, exists := s.claudeMemHistory[sessionID]; !exists {
						for k := range s.claudeMemHistory {
							delete(s.claudeMemHistory, k)
							delete(s.claudeMemHistoryStamp, k)
							break
						}
					}
				}
				s.claudeMemHistory[sessionID] = cloneClaudeSessionData(doc)
				s.claudeMemHistoryStamp[sessionID] = stamp
			}
			s.claudeHistMu.Unlock()
			return doc
		}
	}
	s.claudeHistMu.Lock()
	mem, ok := s.claudeMemHistory[sessionID]
	s.claudeHistMu.Unlock()
	if ok {
		return cloneClaudeSessionData(mem)
	}
	return persistedClaudeSessionData{SessionID: sessionID}
}

func (s *Service) saveClaudeSessionData(sessionID string, doc persistedClaudeSessionData) {
	doc.SessionID = sessionID
	s.claudeHistMu.Lock()
	defer s.claudeHistMu.Unlock()
	s.claudeHistSaveGen++
	if s.claudeMemHistory == nil {
		s.claudeMemHistory = make(map[string]persistedClaudeSessionData)
	}
	p := s.claudeSessionDataPath(sessionID)
	if p != "" && len(s.claudeMemHistory) >= maxCachedSessionDiskHistories {
		if _, exists := s.claudeMemHistory[sessionID]; !exists {
			for k := range s.claudeMemHistory {
				delete(s.claudeMemHistory, k)
				delete(s.claudeMemHistoryStamp, k)
				break
			}
		}
	}
	s.claudeMemHistory[sessionID] = cloneClaudeSessionData(doc)
	if p != "" {
		if raw, err := json.Marshal(doc); err == nil {
			if writeAtomicSecretFile(p, raw) == nil {
				if info, statErr := os.Stat(p); statErr == nil {
					if s.claudeMemHistoryStamp == nil {
						s.claudeMemHistoryStamp = make(map[string]sessionDiskFileStamp)
					}
					s.claudeMemHistoryStamp[sessionID] = sessionDiskFileStamp{
						modTimeUnixNano: info.ModTime().UnixNano(),
						size:            info.Size(),
					}
					return
				}
			}
		}
		delete(s.claudeMemHistoryStamp, sessionID)
	}
}

func (s *Service) deleteClaudeSessionHistory(sess Session) {
	s.claudeHistMu.Lock()
	s.claudeHistSaveGen++
	delete(s.claudeMemHistory, sess.ID)
	delete(s.claudeMemHistoryStamp, sess.ID)
	if p := s.claudeSessionDataPath(sess.ID); p != "" {
		_ = os.Remove(p)
	}
	s.claudeHistMu.Unlock()
}

func cloneClaudeSessionData(in persistedClaudeSessionData) persistedClaudeSessionData {
	out := persistedClaudeSessionData{
		SessionID:       in.SessionID,
		ThreadID:        in.ThreadID,
		ResumeSessionAt: in.ResumeSessionAt,
		ForkHeadUUID:    in.ForkHeadUUID,
		TokenUsage:      cloneTokenUsage(in.TokenUsage),
		TurnDiff:        in.TurnDiff,
	}
	if len(in.Turns) > 0 {
		out.Turns = make([]HydrateTurn, len(in.Turns))
		for i, t := range in.Turns {
			out.Turns[i] = cloneTurnForBudget(t)
		}
	}
	return out
}

func (s *Service) persistClaudeTurnSnapshot(sessionID string, sess Session) {
	if sess.EffectiveEngine() != EngineClaude {
		return
	}
	liveTurns, _ := s.overlayLiveStreamOnHydrate(sessionID, "", nil)
	if len(liveTurns) == 0 {
		return
	}
	doc := s.loadClaudeSessionData(sessionID)
	if tid := sess.NativeThreadIDForEngine(EngineClaude); tid != "" {
		doc.ThreadID = tid
	}
	byID := make(map[string]int, len(doc.Turns))
	for i, t := range doc.Turns {
		byID[t.TurnID] = i
	}
	for _, lt := range liveTurns {
		if idx, ok := byID[lt.TurnID]; ok {
			doc.Turns[idx] = cloneTurnForBudget(lt)
		} else {
			byID[lt.TurnID] = len(doc.Turns)
			doc.Turns = append(doc.Turns, cloneTurnForBudget(lt))
		}
	}
	if usage := s.tokenUsageForSession(sessionID); usage != nil {
		doc.TokenUsage = cloneTokenUsage(usage)
	}
	doc.ResumeSessionAt = "" // cleared once a new turn advances the conversation
	s.saveClaudeSessionData(sessionID, doc)
}

func (s *Service) hydrateClaudeSession(ctx context.Context, sess Session) (HydrateResult, error) {
	_ = ctx
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	hist := s.loadClaudeSessionData(sess.ID)
	effThreadID := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineClaude), hist.ThreadID)

	turns := make([]HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	// If local persisted history is empty (e.g. imported session from terminal), read native JSONL transcript.
	if len(turns) == 0 && effThreadID != "" {
		cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
		if nativeTurns, _ := ReadClaudeTranscriptTurns(cfgDir, effThreadID); len(nativeTurns) > 0 {
			turns = nativeTurns
		}
	}
	turns, _ = s.overlayLiveStreamOnHydrate(sess.ID, s.activeTurn(sess.ID), turns)
	turns = s.overlayPersistedSchedulerEvents(sess.ID, turns)
	stripConversationContextFromTurns(turns, sess)

	usage := s.tokenUsageForSession(sess.ID)
	if usage == nil && hist.TokenUsage != nil {
		usage = cloneTokenUsage(hist.TokenUsage)
		s.seedTokenUsageIfAbsent(sess.ID, usage)
	}

	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))
	res := HydrateResult{
		Session:         sess,
		Turns:           turns,
		ActiveTurnID:    s.activeTurn(sess.ID),
		PendingRequests: s.PendingRequests(sess.ID),
		AnsweredInputs:  s.answeredInputsForSession(sess.ID),
		QueuedTurns:     s.QueuedTurns(sess.ID),
		TokenUsage:      usage,
		TurnDiff:        firstNonEmptyString(s.sessionTurnDiff(sess.ID), hist.TurnDiff),
		Goal:            cloneGoal(sess.Schedulers.Goal),
		LastSeq:         s.SessionLastSeq(sess.ID),
	}
	res.PromptSuggestion = s.PromptSuggestionForHydrate(sess.ID, res)
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
}

func (s *Service) loadOlderClaudeTurns(sess Session, beforeTurnID string, budget int) (OlderTurnsResult, error) {
	if strings.TrimSpace(beforeTurnID) == "" {
		return OlderTurnsResult{}, nil
	}
	if budget <= 0 {
		budget = olderTurnsBudgetBytes
	}
	hist := s.loadClaudeSessionData(sess.ID)
	allTurns := hist.Turns
	if len(allTurns) == 0 && sess.NativeThreadIDForEngine(EngineClaude) != "" {
		cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
		allTurns, _ = ReadClaudeTranscriptTurns(cfgDir, sess.NativeThreadIDForEngine(EngineClaude))
	}
	idx := -1
	for i, t := range allTurns {
		if t.TurnID == beforeTurnID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return OlderTurnsResult{}, nil
	}
	olderAll := allTurns[:idx]
	start := max(0, len(olderAll)-olderTurnsTargetTurns)
	slice := make([]HydrateTurn, len(olderAll[start:]))
	for i, t := range olderAll[start:] {
		slice[i] = cloneTurnForBudget(t)
	}
	stripConversationContextFromTurns(slice, sess)
	res := HydrateResult{Turns: slice}
	trimHydrateResultToBudget(&res, budget)
	return OlderTurnsResult{
		Turns:   res.Turns,
		HasMore: len(res.Turns) < len(olderAll),
	}, nil
}

// compactClaudeSession triggers native `/compact` on Claude Code (matching T3 Code ClaudeAdapterV2.compactThread).
func (s *Service) compactClaudeSession(ctx context.Context, sess Session) error {
	s.noteCompactionRequested(sess.ID)
	_, _, err := s.StartTurnWithOptions(ctx, sess.ID, "/compact", TurnOptions{
		Engine:          EngineClaude,
		Model:           sess.UserSelection.Model,
		ReasoningEffort: sess.UserSelection.Effort,
		RuntimeMode:     sess.RuntimeMode,
		ServiceTier:     sess.UserSelection.ServiceTier,
	})
	if err != nil {
		s.clearPreCompactionTokens(sess.ID)
		return fmt.Errorf("compact claude session: %w", err)
	}
	return nil
}

func (s *Service) forkClaudeSession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	effModel := firstNonEmptyString(opts.Model, sess.UserSelection.Model)
	effEffort := firstNonEmptyString(opts.ReasoningEffort, sess.UserSelection.Effort)
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = forkPlaceholderTitle(sess.Title)
	}

	var forkedTurns []HydrateTurn
	srcHist := s.loadClaudeSessionData(sess.ID)
	allTurns := srcHist.Turns
	if len(allTurns) == 0 && sess.ActiveNativeThreadID() != "" {
		cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
		allTurns, _ = ReadClaudeTranscriptTurns(cfgDir, sess.ActiveNativeThreadID())
	}
	keepCount := len(allTurns)
	if !opts.ExcludeTurns {
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			for i, t := range allTurns {
				if t.TurnID == lastTurn {
					keepCount = i + 1
					break
				}
			}
		}
		forkedTurns = make([]HydrateTurn, keepCount)
		for i := 0; i < keepCount; i++ {
			forkedTurns[i] = cloneTurnForBudget(allTurns[i])
		}
	} else {
		keepCount = 0
	}

	newNativeThreadID := ""
	forkHeadUUID := ""
	var fallbackHandoff *PendingHandoffState
	srcNativeID := sess.ActiveNativeThreadID()
	instCfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
	if srcNativeID != "" && !opts.ExcludeTurns {
		sourceBusy := sess.Status == "running" || s.isTurnActive(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now())
		if sourceBusy {
			return Session{}, IndexSnapshot{}, errors.New("cannot fork Claude session while a turn or background task is active")
		}
		s.closeLiveProviderSession(sess.ID)
		resumeAt := ""
		if strings.TrimSpace(opts.LastTurnID) != "" && keepCount > 0 {
			resumeAt = ResolveClaudeResumeSessionAt(instCfgDir, srcNativeID, keepCount)
		}
		if drv, ok := s.Driver(DriverClaude); ok {
			ps, openErr := drv.OpenSession(ctx, ProviderSessionConfig{
				SessionID:              sess.ID + "-fork-tmp",
				ProviderInstanceID:     firstNonEmptyString(sess.UserSelection.ProviderInstanceID, "claude:default"),
				ServerID:               sess.UserSelection.ServerID,
				Cwd:                    proj.RootPath,
				RuntimeMode:            effRuntime,
				Profile:                sess.UserSelection.Clone(),
				ForkFromNativeThreadID: srcNativeID,
				ResumeAtTurnID:         resumeAt,
			})
			if openErr == nil {
				cand := strings.TrimSpace(ps.NativeThreadID())
				_ = ps.Close()
				if cand != "" && cand != srcNativeID {
					newNativeThreadID = cand
				}
			}
		}
		if newNativeThreadID != "" {
			if _, heads := ReadClaudeTranscriptTurns(instCfgDir, newNativeThreadID); len(heads) > 0 {
				for i := len(heads) - 1; i >= 0; i-- {
					if strings.TrimSpace(heads[i]) != "" {
						forkHeadUUID = strings.TrimSpace(heads[i])
						break
					}
				}
			}
		} else if len(forkedTurns) > 0 {
			// Native fork failed or returned the same session ID: preserve portable conversation context
			// via PendingHandoffState (`full_thread_summary`) instead of silently starting empty.
			fallbackHandoff = &PendingHandoffState{
				FromEngine:  EngineClaude,
				ToEngine:    EngineClaude,
				Strategy:    "full_thread_summary",
				CreatedAtMs: time.Now().UnixMilli(),
			}
		}
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if fallbackHandoff != nil {
		if u, uSnap, uErr := s.store.UpdateSession(forked.ID, func(st *Session) {
			st.PendingHandoff = fallbackHandoff
		}); uErr == nil {
			forked = u
			snap = uSnap
		}
	}
	if len(forkedTurns) > 0 || forkHeadUUID != "" {
		s.saveClaudeSessionData(forked.ID, persistedClaudeSessionData{
			SessionID:    forked.ID,
			ThreadID:     newNativeThreadID,
			ForkHeadUUID: forkHeadUUID,
			Turns:        forkedTurns,
		})
	}
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func (s *Service) rollbackClaudeSession(ctx context.Context, sess Session, numTurns uint32) (HydrateResult, error) {
	if s.isTurnActive(sess.ID) {
		return HydrateResult{}, errors.New("cannot rollback Claude session while a turn is active")
	}
	if numTurns == 0 {
		numTurns = 1
	}
	hist := s.loadClaudeSessionData(sess.ID)
	if len(hist.Turns) == 0 && sess.ActiveNativeThreadID() != "" {
		cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
		hist.Turns, _ = ReadClaudeTranscriptTurns(cfgDir, sess.ActiveNativeThreadID())
	}
	if len(hist.Turns) == 0 {
		return s.hydrateClaudeSession(ctx, sess)
	}
	keep := len(hist.Turns) - int(numTurns)
	if keep < 0 {
		keep = 0
	}
	return s.applyClaudeRewind(ctx, sess, hist, keep)
}

func (s *Service) revertClaudeSession(ctx context.Context, sess Session, beforeTurnID string) (HydrateResult, error) {
	if s.isTurnActive(sess.ID) {
		return HydrateResult{}, errors.New("cannot revert Claude session while a turn is active")
	}
	hist := s.loadClaudeSessionData(sess.ID)
	if len(hist.Turns) == 0 && sess.ActiveNativeThreadID() != "" {
		cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
		hist.Turns, _ = ReadClaudeTranscriptTurns(cfgDir, sess.ActiveNativeThreadID())
	}
	keep := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			keep = i
			break
		}
	}
	if keep < 0 {
		return HydrateResult{}, errors.New("turn not found in Claude session history")
	}
	return s.applyClaudeRewind(ctx, sess, hist, keep)
}

func (s *Service) applyClaudeRewind(ctx context.Context, sess Session, hist persistedClaudeSessionData, keep int) (HydrateResult, error) {
	s.closeLiveProviderSession(sess.ID)
	s.firstMessages.invalidate(sess.ID)
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)

	kept := make([]HydrateTurn, keep)
	for i := 0; i < keep; i++ {
		kept[i] = cloneTurnForBudget(hist.Turns[i])
	}
	nativeID := sess.ActiveNativeThreadID()
	instCfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
	resumeAt := ""
	if keep > 0 && nativeID != "" {
		resumeAt = ResolveClaudeResumeSessionAt(instCfgDir, nativeID, keep)
	} else if keep == 0 && strings.TrimSpace(hist.ForkHeadUUID) != "" && nativeID != "" {
		// Rewinding a forked thread to its start anchors at the fork point instead of discarding inherited history.
		resumeAt = strings.TrimSpace(hist.ForkHeadUUID)
	}
	hist.Turns = kept
	hist.ResumeSessionAt = resumeAt
	hist.TurnDiff = ""
	resetThread := keep == 0 && resumeAt == ""
	if resetThread {
		hist.ThreadID = ""
		hist.TokenUsage = nil
	}
	s.saveClaudeSessionData(sess.ID, hist)

	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.Status = "idle"
		st.AwaitingInput = false
		st.LastError = ""
		st.MessageCount = keep
		if resetThread {
			st.SetActiveNativeThreadID("")
		}
	})
	if err == nil {
		sess = updated
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	return s.hydrateClaudeSession(ctx, sess)
}

// SyncExternalClaudeThreads imports Claude Code CLI sessions from `<CLAUDE_CONFIG_DIR>/projects/`
// that match tracked Kong project workspaces (or one specific projectID).
func (s *Service) SyncExternalClaudeThreads(ctx context.Context, projectID string, _ bool) (int, IndexSnapshot, error) {
	_ = ctx
	snap := s.store.Snapshot()
	projects := snap.Projects
	if pid := strings.TrimSpace(projectID); pid != "" {
		var filtered []Project
		for _, p := range projects {
			if p.ID == pid {
				filtered = append(filtered, p)
				break
			}
		}
		projects = filtered
	}
	if len(projects) == 0 {
		return 0, s.withPendingCounts(snap), nil
	}

	// Check BOTH active and archived sessions so archived imported Claude sessions are never re-imported as duplicates.
	existingByNative := make(map[string]bool)
	for _, sess := range snap.Sessions {
		if sess.EffectiveEngine() == EngineClaude {
			if tid := strings.TrimSpace(sess.ActiveNativeThreadID()); tid != "" {
				existingByNative[tid] = true
			}
		}
	}
	for _, sess := range snap.ArchivedSessions {
		if sess.EffectiveEngine() == EngineClaude {
			if tid := strings.TrimSpace(sess.ActiveNativeThreadID()); tid != "" {
				existingByNative[tid] = true
			}
		}
	}

	cfgSnap := s.ClaudeConfigSnapshot()
	type scanHome struct {
		instID string
		dir    string
	}
	var homes []scanHome
	seenDirs := make(map[string]bool)
	addHome := func(instID, dir string) {
		clean := filepath.Clean(strings.TrimSpace(dir))
		if clean == "" || clean == "." || seenDirs[clean] {
			return
		}
		seenDirs[clean] = true
		homes = append(homes, scanHome{instID: "claude:" + normalizeClaudeInstanceID(instID), dir: clean})
	}
	addHome(cfgSnap.ActiveInstanceID, s.ResolveClaudeConfigDir())
	for _, inst := range cfgSnap.Instances {
		addHome(inst.ID, s.ResolveClaudeConfigDirForInstance(inst.ID))
	}

	imported := 0
	for _, proj := range projects {
		for _, home := range homes {
			summaries := ListExternalClaudeTranscripts(home.dir, proj.RootPath)
			for _, sum := range summaries {
				if sum.SessionID == "" || existingByNative[sum.SessionID] {
					continue
				}
				sess, _, err := s.store.CreateSessionWithOptions(CreateSessionOptions{
					ProjectID:   proj.ID,
					Title:       firstNonEmptyString(sum.Title, "Claude Code"),
					Engine:      EngineClaude,
					Model:       sum.Model,
					RuntimeMode: RuntimeModeFullAccess,
				})
				if err != nil {
					continue
				}
				nowMs := sum.UpdatedAtMs
				if nowMs <= 0 {
					nowMs = time.Now().UnixMilli()
				}
				_, _, _ = s.store.UpdateSession(sess.ID, func(st *Session) {
					st.BindProviderThread(DriverClaude, home.instID, "", sum.SessionID, nowMs)
					st.MessageCount = 1
					st.UpdatedAt = nowMs
				})
				existingByNative[sum.SessionID] = true
				imported++
			}
		}
	}
	latest := s.store.Snapshot()
	if imported > 0 {
		s.notifyIndexChanged(s.withPendingCounts(latest))
	}
	return imported, s.withPendingCounts(latest), nil
}

// ClaudeConfigDirs returns all unique resolved CLAUDE_CONFIG_DIR paths across the active
// and configured Claude account instances (used by usagesvc transcript scanning).
func (s *Service) ClaudeConfigDirs() []string {
	cfg := s.ClaudeConfigSnapshot()
	seen := make(map[string]bool)
	var out []string
	add := func(dir string) {
		clean := filepath.Clean(strings.TrimSpace(dir))
		if clean == "" || clean == "." || seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}
	add(s.ResolveClaudeConfigDir())
	for _, inst := range cfg.Instances {
		add(s.ResolveClaudeConfigDirForInstance(inst.ID))
	}
	return out
}

// ClaudeUsageLimitsSnapshots returns all cached Claude account rate-limit snapshots across instances
// without spawning any subprocesses.
func (s *Service) ClaudeUsageLimitsSnapshots() []usagesvc.ProviderAccountLimits {
	s.claudeMu.Lock()
	defer s.claudeMu.Unlock()
	seen := make(map[string]bool)
	var out []usagesvc.ProviderAccountLimits
	add := func(lim *usagesvc.ProviderAccountLimits) {
		if lim == nil {
			return
		}
		key := lim.AccountKey + "\x00" + lim.WorkspaceID
		if seen[key] {
			return
		}
		seen[key] = true
		cp := *lim
		if len(lim.Windows) > 0 {
			cp.Windows = append([]usagesvc.LimitWindow(nil), lim.Windows...)
		}
		out = append(out, cp)
	}
	for _, entry := range s.claudeProbesByInstance {
		if entry != nil {
			add(entry.status.UsageLimits)
		}
	}
	if s.claudeCachedProbe != nil {
		add(s.claudeCachedProbe.UsageLimits)
	}
	return out
}

// ClaudeConfigSnapshot returns a defensive copy of the current ClaudeCode configuration.
func (s *Service) ClaudeConfigSnapshot() ClaudeConfig {
	s.claudeMu.Lock()
	defer s.claudeMu.Unlock()
	return cloneClaudeConfig(s.claudeCfg)
}

// ClaudeConfigForInstance returns the effective ClaudeConfig for a specific named Claude instance
// (e.g. "claude:work", "work", or "default"), falling back to the active instance configuration.
func (s *Service) ClaudeConfigForInstance(providerInstanceID string) ClaudeConfig {
	s.claudeMu.Lock()
	defer s.claudeMu.Unlock()
	return cloneClaudeConfig(claudeConfigForInstance(s.claudeCfg, providerInstanceID))
}

func claudeConfigForInstance(cfg ClaudeConfig, providerInstanceID string) ClaudeConfig {
	targetID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(providerInstanceID), "claude:"))
	if targetID == "" || targetID == cfg.ActiveInstanceID {
		return cfg
	}
	for _, inst := range cfg.Instances {
		if inst.ID == targetID {
			return ClaudeConfig{
				ActiveInstanceID:   inst.ID,
				Instances:          cfg.Instances,
				ConfigDir:          inst.ConfigDir,
				AutoCompactWindow:  inst.AutoCompactWindow,
				DefaultEffort:      inst.DefaultEffort,
				CustomModels:       inst.CustomModels,
				LaunchArgs:         inst.LaunchArgs,
				Env:                inst.Env,
				IdleCompactionMode: inst.IdleCompactionMode,
			}
		}
	}
	return cfg
}

// ResolveClaudeConfigDirForInstance returns the resolved CLAUDE_CONFIG_DIR for a named Claude instance.
func (s *Service) ResolveClaudeConfigDirForInstance(providerInstanceID string) string {
	cfg := s.ClaudeConfigForInstance(providerInstanceID)
	return resolveClaudeConfigDir(cfg.ConfigDir)
}

func resolveClaudeConfigDir(configDir string) string {
	home, _ := os.UserHomeDir()
	if cfgDir := strings.TrimSpace(configDir); cfgDir != "" {
		if strings.HasPrefix(cfgDir, "~/") && home != "" {
			cfgDir = filepath.Join(home, cfgDir[2:])
		}
		if abs, err := filepath.Abs(cfgDir); err == nil {
			return abs
		}
		return cfgDir
	}
	if envDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); envDir != "" {
		if abs, err := filepath.Abs(envDir); err == nil {
			return abs
		}
		return envDir
	}
	if home != "" {
		return filepath.Join(home, ".claude")
	}
	return ""
}

// UpsertClaudeInstance adds or updates a named Claude account instance and activates it.
func (s *Service) UpsertClaudeInstance(ctx context.Context, rawInst ClaudeAccountInstance) (ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	inst := normalizeClaudeInstance(rawInst)
	s.claudeMu.Lock()
	cfg := normalizeClaudeConfig(s.claudeCfg)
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
	s.claudeMu.Unlock()
	return s.ConfigureClaude(ctx, cfg)
}

// SelectClaudeInstance switches the active Claude account instance and re-probes with its CLAUDE_CONFIG_DIR.
func (s *Service) SelectClaudeInstance(ctx context.Context, instanceID string) (ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(instanceID), "claude:"))
	if targetID == "" {
		targetID = DefaultClaudeInstanceID
	}
	s.claudeMu.Lock()
	cfg := normalizeClaudeConfig(s.claudeCfg)
	var chosen *ClaudeAccountInstance
	for i := range cfg.Instances {
		if cfg.Instances[i].ID == targetID {
			cp := cfg.Instances[i]
			chosen = &cp
			break
		}
	}
	s.claudeMu.Unlock()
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
func (s *Service) RemoveClaudeInstance(ctx context.Context, instanceID string) (ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(instanceID), "claude:"))
	if targetID == "" || targetID == DefaultClaudeInstanceID {
		return s.ClaudeStatus(ctx), errors.New("cannot remove the default Claude instance")
	}
	s.claudeMu.Lock()
	cfg := normalizeClaudeConfig(s.claudeCfg)
	kept := make([]ClaudeAccountInstance, 0, len(cfg.Instances))
	for _, inst := range cfg.Instances {
		if inst.ID != targetID {
			kept = append(kept, inst)
		}
	}
	cfg.Instances = kept
	delete(s.claudeProbesByInstance, targetID)
	if cfg.ActiveInstanceID == targetID {
		next := ClaudeAccountInstance{ID: DefaultClaudeInstanceID, Name: "Default"}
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
	s.claudeMu.Unlock()
	return s.ConfigureClaude(ctx, cfg)
}

// ClaudeModelCatalogAndRoutes returns the latest probed/merged Claude model catalog and
// canonical-slug -> wire-apiModel routing table for the active Claude instance.
func (s *Service) ClaudeModelCatalogAndRoutes() ([]ModelOption, map[string]string) {
	s.claudeMu.Lock()
	activeID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	s.claudeMu.Unlock()
	return s.ClaudeModelCatalogAndRoutesForInstance(activeID)
}

// ClaudeModelCatalogAndRoutesForInstance returns the probed model catalog and routing table
// isolated to one named Claude account instance (so concurrent OAuth & Bedrock/Gateway sessions
// never collide on models or wire routes).
func (s *Service) ClaudeModelCatalogAndRoutesForInstance(providerInstanceID string) ([]ModelOption, map[string]string) {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claudeMu.Lock()
	if entry := s.claudeProbesByInstance[instID]; entry != nil && len(entry.status.Models) > 0 {
		models := append([]ModelOption(nil), entry.status.Models...)
		routes := maps.Clone(entry.status.ModelRoutes)
		s.claudeMu.Unlock()
		return models, routes
	}
	if instID == normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID) && s.claudeCachedProbe != nil && len(s.claudeCachedProbe.Models) > 0 {
		models := append([]ModelOption(nil), s.claudeCachedProbe.Models...)
		routes := maps.Clone(s.claudeCachedProbe.ModelRoutes)
		s.claudeMu.Unlock()
		return models, routes
	}
	s.claudeMu.Unlock()
	cfg := s.ClaudeConfigForInstance(instID)
	return mergeClaudeModels(nil, cfg.CustomModels, "", nil), nil
}

// ProbeClaudeWorkspaceSnapshot probes a specific project cwd for a named Claude instance to inspect
// project-level `.claude/settings.json` model routes, effort caps, and settings fingerprint.
func (s *Service) ProbeClaudeWorkspaceSnapshot(ctx context.Context, instanceID, cwd string) (ClaudeCapabilitiesProbe, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	binPath := s.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return ClaudeCapabilitiesProbe{}, errors.New("Claude Code CLI (`claude`) is not installed")
	}
	instID := normalizeClaudeInstanceID(instanceID)
	cfg := s.ClaudeConfigForInstance(instID)
	cfgDir := s.ResolveClaudeConfigDirForInstance(instID)
	baseEnv, _ := s.buildBaseEnvironment(ctx)
	return ProbeClaudeWorkspaceSnapshot(ctx, binPath, cfgDir, cwd, baseEnv, cfg.Env)
}

// ClaudeProbeFingerprintForInstance returns the probe settings fingerprint captured for an instance
// (used by ClaudeCodeModelRoutes equivalence check before applying global routes to a project cwd).
func (s *Service) ClaudeProbeFingerprintForInstance(providerInstanceID string) string {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claudeMu.Lock()
	defer s.claudeMu.Unlock()
	if entry := s.claudeProbesByInstance[instID]; entry != nil {
		return entry.status.SettingsFingerprint
	}
	if instID == normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID) && s.claudeCachedProbe != nil {
		return s.claudeCachedProbe.SettingsFingerprint
	}
	return ""
}

// ClaudeScopedLimitName returns the probed model-scoped rate-limit bucket display name (if any).
func (s *Service) ClaudeScopedLimitName() string {
	s.claudeMu.Lock()
	activeID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	s.claudeMu.Unlock()
	return s.ClaudeScopedLimitNameForInstance(activeID)
}

// ClaudeScopedLimitNameForInstance returns the model-scoped rate-limit bucket display name for one instance.
func (s *Service) ClaudeScopedLimitNameForInstance(providerInstanceID string) string {
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claudeMu.Lock()
	defer s.claudeMu.Unlock()
	if entry := s.claudeProbesByInstance[instID]; entry != nil {
		return entry.status.ScopedLimitName
	}
	if instID == normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID) && s.claudeCachedProbe != nil {
		return s.claudeCachedProbe.ScopedLimitName
	}
	return ""
}

// HandleClaudeRateLimitEvent merges a streamed `rate_limit_event` frame into the active Claude instance.
func (s *Service) HandleClaudeRateLimitEvent(raw json.RawMessage) {
	s.claudeMu.Lock()
	activeID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	s.claudeMu.Unlock()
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
	s.claudeMu.Lock()
	activeID := normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID)
	scopedName := ""
	var current *usagesvc.ProviderAccountLimits
	var email, planLabel string
	var src *ClaudeStatus
	if entry := s.claudeProbesByInstance[instID]; entry != nil {
		src = &entry.status
	} else if instID == activeID && s.claudeCachedProbe != nil {
		src = s.claudeCachedProbe
	}
	if src != nil {
		scopedName = src.ScopedLimitName
		email = src.Email
		planLabel = src.PlanLabel
		if src.UsageLimits != nil {
			cp := *src.UsageLimits
			cp.Windows = append([]usagesvc.LimitWindow(nil), src.UsageLimits.Windows...)
			current = &cp
		}
	}
	s.claudeMu.Unlock()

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
		current = &usagesvc.ProviderAccountLimits{
			Driver:     usagesvc.ProviderClaude,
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

	s.claudeMu.Lock()
	if entry := s.claudeProbesByInstance[instID]; entry != nil {
		cp := *current
		cp.Windows = append([]usagesvc.LimitWindow(nil), current.Windows...)
		entry.status.UsageLimits = &cp
		entry.hasUsage = true
	}
	if instID == activeID && s.claudeCachedProbe != nil {
		cp := *current
		cp.Windows = append([]usagesvc.LimitWindow(nil), current.Windows...)
		s.claudeCachedProbe.UsageLimits = &cp
	}
	cb := s.onRateLimitsUpdated
	s.claudeMu.Unlock()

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
		_, _ = s.EnqueueTurn(ctx, StartTurnOptions{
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
		})
	}()
}

// GenerateClaudeSessionTitle runs a lightweight non-persistent Claude CLI text-generation call
// to generate a concise title for a Claude Code session (matching T3 Code ClaudeTextGeneration).
func (s *Service) GenerateClaudeSessionTitle(ctx context.Context, sess Session, regenerate bool) (string, error) {
	binPath := s.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return "", errors.New("Claude Code CLI (`claude`) is not installed")
	}
	hist := s.loadClaudeSessionData(sess.ID)
	turns := hist.Turns
	if len(turns) == 0 && sess.ActiveNativeThreadID() != "" {
		cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
		turns, _ = ReadClaudeTranscriptTurns(cfgDir, sess.ActiveNativeThreadID())
	}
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
				txt := truncateUTF8Runes(strings.TrimSpace(it.Text), min(1200, remaining))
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
	res, err := s.GenerateClaudeText(ctx, ClaudeTextGenRequest{
		Kind:              ClaudeTextGenKindTitle,
		Prompt:            prompt,
		Model:             "claude-haiku-4-5",
		InstanceID:        sess.UserSelection.ProviderInstanceID,
		IncludeJSONSchema: true,
	})
	if err != nil {
		return "", err
	}
	return sanitizeGeneratedSessionTitle(res.Title), nil
}

type claudePermissionRulesSession interface {
	ListPermissionRules(ctx context.Context) ([]ClaudePermissionRule, error)
}

// ClaudePermissionRules queries effective Claude Code permission rules on an active session.
func (s *Service) ClaudePermissionRules(ctx context.Context, sessionID string) ([]ClaudePermissionRule, error) {
	ps := s.activeProviderSession(sessionID)
	if ps == nil {
		return nil, errors.New("Claude session has no active process")
	}
	permSess, ok := ps.(claudePermissionRulesSession)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	return permSess.ListPermissionRules(ctx)
}

type claudeMCPOAuthSession interface {
	MCPServerStatus(ctx context.Context) ([]ClaudeMCPServerStatus, error)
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

func (s *Service) providerBackgroundTaskCountsBySession() map[string]int {
	s.providerMu.Lock()
	defer s.providerMu.Unlock()
	if len(s.providerSessions) == 0 {
		return nil
	}
	var counts map[string]int
	for sid, managed := range s.providerSessions {
		if managed == nil || managed.ps == nil || sid == "" {
			continue
		}
		var n int
		if cs, ok := managed.ps.(backgroundTaskCountSession); ok {
			n = cs.RunningBackgroundTaskCount()
		} else if guard, ok := managed.ps.(backgroundTaskGuardSession); ok && guard.HasRunningBackgroundTasks() {
			n = 1
		}
		if n > 0 {
			if counts == nil {
				counts = make(map[string]int, 2)
			}
			counts[sid] = n
		}
	}
	return counts
}

func (s *Service) providerBackgroundTaskCount(sessionID string) int {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return 0
	}
	ps := s.activeProviderSession(sid)
	if ps == nil {
		return 0
	}
	if cs, ok := ps.(backgroundTaskCountSession); ok {
		return cs.RunningBackgroundTaskCount()
	}
	if guard, ok := ps.(backgroundTaskGuardSession); ok && guard.HasRunningBackgroundTasks() {
		return 1
	}
	return 0
}

func (s *Service) activeProviderSession(sessionID string) ProviderSession {
	s.providerMu.Lock()
	defer s.providerMu.Unlock()
	if m := s.providerSessions[strings.TrimSpace(sessionID)]; m != nil {
		return m.ps
	}
	return nil
}

// ClaudeMCPServerStatus queries external MCP server authentication status on an active Claude session.
func (s *Service) ClaudeMCPServerStatus(ctx context.Context, sessionID string) ([]ClaudeMCPServerStatus, error) {
	ps := s.activeProviderSession(sessionID)
	if ps == nil {
		return nil, errors.New("Claude session has no active process")
	}
	mcpSess, ok := ps.(claudeMCPOAuthSession)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	return mcpSess.MCPServerStatus(ctx)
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
	s.claudeMu.Lock()
	cfg := cloneClaudeConfig(s.claudeCfg)
	if normalizeClaudeInstanceID(cfg.ActiveInstanceID) == instID {
		cfg.IdleCompactionMode = ClaudeIdleCompactionNever
	}
	for i := range cfg.Instances {
		if normalizeClaudeInstanceID(cfg.Instances[i].ID) == instID {
			cfg.Instances[i].IdleCompactionMode = ClaudeIdleCompactionNever
		}
	}
	s.claudeCfg = normalizeClaudeConfig(cfg)
	s.saveClaudeConfigLocked()
	s.claudeMu.Unlock()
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
	if _, snap, err := s.store.UpdateSession(sid, func(st *Session) {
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
	if mode == ClaudeIdleCompactionAfterIdle {
		return 5 * time.Minute
	}
	const lead = 2 * time.Minute
	if promptCacheTTLMs > int64(lead/time.Millisecond) {
		return time.Duration(promptCacheTTLMs)*time.Millisecond - lead
	}
	instID := normalizeClaudeInstanceID(providerInstanceID)
	s.claudeMu.Lock()
	var cached *ClaudeStatus
	if entry := s.claudeProbesByInstance[instID]; entry != nil {
		cp := entry.status
		cached = &cp
	} else if instID == normalizeClaudeInstanceID(s.claudeCfg.ActiveInstanceID) && s.claudeCachedProbe != nil {
		cp := *s.claudeCachedProbe
		cached = &cp
	}
	s.claudeMu.Unlock()
	// Fire 2m before prompt cache expires: 58m for 1h OAuth subscription cache, 3m for 5m API key/Bedrock/Vertex cache.
	if cached != nil && (cached.CustomEndpoint != "" || (cached.APIProvider != "" && cached.APIProvider != "firstParty") || cached.Account.AuthMode == "apiKey") {
		return 3 * time.Minute
	}
	return 58 * time.Minute
}

func lastClaudeTurnWasCompact(turns []HydrateTurn) bool {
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
	s.claudeMu.Lock()
	t := s.claudeIdleCompactTimers[sid]
	delete(s.claudeIdleCompactTimers, sid)
	s.claudeMu.Unlock()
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
	if !ok || sess.EffectiveEngine() != EngineClaude || sess.ArchivedAt != nil {
		return
	}
	// Never auto-compact hidden subagent/sidechat children or sessions with pending approvals/merge-backs.
	if sess.IsProviderNativeSubagent() || sess.IsSideChat() || sess.IsSwarmChild() || sess.Lineage.Kind == LineageKindSubagent {
		return
	}
	if s.pendingCountForSession(sid) > 0 || (sess.SideChat != nil && sess.SideChat.MergeBackPending) {
		return
	}
	instID := sess.UserSelection.ProviderInstanceID
	cfg := s.ClaudeConfigForInstance(instID)
	mode := cfg.IdleCompactionMode
	if mode != ClaudeIdleCompactionBeforeExpiry && mode != ClaudeIdleCompactionAfterIdle {
		return
	}
	hist := s.loadClaudeSessionData(sid)
	if lastClaudeTurnWasCompact(hist.Turns) {
		return
	}
	var ctxTok int64
	var ttlMs int64
	if hist.TokenUsage != nil {
		ctxTok = hist.TokenUsage.LastInputTokens
		if ctxTok <= 0 {
			ctxTok = hist.TokenUsage.InputTokens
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
	if ctxTok < ClaudeCompactionSuggestionMinTokens {
		return
	}
	delay := s.claudeIdleCompactionDelay(instID, mode, ttlMs)
	expectedUpdatedAt := sess.UpdatedAt

	s.claudeMu.Lock()
	if s.claudeIdleCompactTimers == nil {
		s.claudeIdleCompactTimers = make(map[string]*time.Timer)
	}
	s.claudeIdleCompactTimers[sid] = time.AfterFunc(delay, func() {
		s.claudeMu.Lock()
		delete(s.claudeIdleCompactTimers, sid)
		s.claudeMu.Unlock()
		cur, _, found := s.store.FindSession(sid)
		if !found || cur.EffectiveEngine() != EngineClaude || cur.ArchivedAt != nil || cur.Status == "running" ||
			s.isTurnActive(sid) || s.pendingCountForSession(sid) > 0 ||
			(cur.SideChat != nil && cur.SideChat.MergeBackPending) ||
			s.hasBackgroundWorkForSession(sid, time.Now()) || cur.UpdatedAt != expectedUpdatedAt {
			return
		}
		curMode := s.ClaudeConfigForInstance(cur.UserSelection.ProviderInstanceID).IdleCompactionMode
		if curMode != ClaudeIdleCompactionBeforeExpiry && curMode != ClaudeIdleCompactionAfterIdle {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = s.CompactSession(ctx, sid)
	})
	s.claudeMu.Unlock()
}
