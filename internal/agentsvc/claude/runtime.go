//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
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

func (d *Driver) initClaudeRuntime() {
	if d == nil || d.rt == nil {
		return
	}
	if d.svc != nil {
		LoadClaudeModelManifestFromDisk(d.svc.StateDir())
	}
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	d.rt.authState = agentproto.ClaudeAuthState{Phase: agentproto.ClaudeAuthPhaseIdle}
	d.rt.idleCompactTimers = make(map[string]*time.Timer)
	d.rt.probesByInstance = make(map[string]*claudeInstanceProbeEntry)
	d.rt.textOnlyModels = make(map[string]bool)
	d.rt.firstProbeDone = make(chan struct{})
	var doc persistedClaudeConfigDoc
	if d.svc == nil || !d.svc.ReadConfigJSON(claudeConfigKey, &doc) {
		return
	}
	d.rt.cfg = normalizeClaudeConfig(doc.Config)
	if doc.CachedStatus != nil {
		cp := cloneClaudeStatus(*doc.CachedStatus)
		d.rt.cachedProbe = &cp
		d.rt.probedAt = time.UnixMilli(doc.CachedProbedAtMs)
		d.rt.probedKey = doc.CachedBinaryPath + "\x00" + doc.CachedConfigDir
		instID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
		d.rt.probesByInstance[instID] = &claudeInstanceProbeEntry{
			status:   cloneClaudeStatus(cp),
			probedAt: d.rt.probedAt,
			key:      d.rt.probedKey,
			hasUsage: cp.UsageLimits != nil,
		}
		if !d.rt.firstProbeClosed {
			d.rt.firstProbeClosed = true
			close(d.rt.firstProbeDone)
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

func (d *Driver) markClaudeFirstProbeSettledLocked() {
	if d.rt.firstProbeDone != nil && !d.rt.firstProbeClosed {
		d.rt.firstProbeClosed = true
		close(d.rt.firstProbeDone)
	}
}

// WaitForClaudeFirstProbe waits briefly (up to ctx deadline, or 2m max) for the initial Claude
// capability probe to settle so Bedrock/Vertex model routes are ready before the first turn starts.
// Once it times out or completes, it marks settled so subsequent turns never stall repeatedly.
func (d *Driver) WaitForClaudeFirstProbe(ctx context.Context) {
	d.rt.mu.Lock()
	ch := d.rt.firstProbeDone
	closed := d.rt.firstProbeClosed
	d.rt.mu.Unlock()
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
			d.rt.mu.Lock()
			d.markClaudeFirstProbeSettledLocked()
			d.rt.mu.Unlock()
		}
	}
}

func (d *Driver) closeClaudeRuntime() {
	d.rt.mu.Lock()
	flow := d.rt.loginFlow
	d.rt.loginFlow = nil
	timers := d.rt.idleCompactTimers
	d.rt.idleCompactTimers = nil
	d.rt.runtimeClosed = true
	d.markClaudeFirstProbeSettledLocked()
	d.cancelClaudeStatusRefreshesLocked()
	d.rt.mu.Unlock()
	if flow != nil && flow.cancel != nil {
		flow.cancel()
	}
	for _, t := range timers {
		if t != nil {
			t.Stop()
		}
	}
	d.descendantTracker().Stop()
}

func (d *Driver) cancelClaudeStatusRefreshesLocked() {
	for id := range d.rt.statusRefreshes {
		d.cancelClaudeStatusRefreshLocked(id)
	}
}

func (d *Driver) cancelClaudeStatusRefreshLocked(id string) {
	if refresh := d.rt.statusRefreshes[id]; refresh != nil {
		delete(d.rt.statusRefreshes, id)
		refresh.cancel()
	}
}

func (d *Driver) saveClaudeConfigLocked() {
	if d == nil || d.rt == nil || d.svc == nil {
		return
	}
	doc := persistedClaudeConfigDoc{
		Config: d.rt.cfg,
	}
	if d.rt.cachedProbe != nil {
		cp := cloneClaudeStatus(*d.rt.cachedProbe)
		cp.AuthState = agentproto.ClaudeAuthState{Phase: agentproto.ClaudeAuthPhaseIdle}
		doc.CachedStatus = &cp
		doc.CachedProbedAtMs = d.rt.probedAt.UnixMilli()
		doc.CachedBinaryPath = cp.BinaryPath
		doc.CachedConfigDir = d.resolveClaudeConfigDirLocked()
	}
	_ = d.svc.WriteConfigJSON(claudeConfigKey, doc)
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
func (d *Driver) ResolveClaudeConfigDir() string {
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	return d.resolveClaudeConfigDirLocked()
}

func (d *Driver) resolveClaudeConfigDirLocked() string {
	return resolveClaudeConfigDir(d.rt.cfg.ConfigDir)
}

// ResolveClaudeBinaryPath returns the currently resolved Claude Code CLI executable path
// (respecting Settings custom binary path and auto-discovered installations).
func (d *Driver) ResolveClaudeBinaryPath(ctx context.Context) string {
	if d != nil && d.exePath != "" {
		return d.exePath
	}
	if d != nil && d.svc != nil {
		if st, err := d.svc.ExternalCLIBinaryStatus(ctx, agentproto.EngineClaude); err == nil && st.Installed && strings.TrimSpace(st.ExecutablePath) != "" {
			return strings.TrimSpace(st.ExecutablePath)
		}
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	return ""
}

// ClaudeStatus returns a zero-idle-subprocess snapshot of Claude Code CLI health,
// authentication state, discovered models, slash commands, and active config.
func (d *Driver) ClaudeStatus(ctx context.Context) agentproto.ClaudeStatus {
	d.rt.mu.Lock()
	activeID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	d.rt.mu.Unlock()
	return d.ClaudeStatusForInstance(ctx, activeID)
}

// ClaudeStatusForInstance returns a zero-idle-subprocess status snapshot for a specific Claude instance.
func (d *Driver) ClaudeStatusForInstance(ctx context.Context, instanceID string) agentproto.ClaudeStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := normalizeClaudeInstanceID(instanceID)
	var binSt agentproto.ProviderBinaryState
	if d.svc != nil {
		binSt, _ = d.svc.ExternalCLIBinaryStatus(ctx, agentproto.EngineClaude)
	} else if exe := d.executablePath(); exe != "" {
		binSt = agentproto.ProviderBinaryState{Driver: agentproto.EngineClaude, Installed: true, ExecutablePath: exe}
	}
	stateDir := ""
	if d.svc != nil {
		stateDir = d.svc.StateDir()
	}
	pluginDirs := d.runtimePluginDirs(stateDir)
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	return d.claudeStatusForInstanceLocked(instID, binSt, pluginDirs)
}

func (d *Driver) claudeStatusForInstanceLocked(instID string, binSt agentproto.ProviderBinaryState, pluginDirs []string) agentproto.ClaudeStatus {
	binPath := strings.TrimSpace(binSt.ExecutablePath)
	version := strings.TrimSpace(binSt.InstalledVersion)

	cfg := cloneClaudeConfig(claudeConfigForInstance(d.rt.cfg, instID))
	cfgDir := resolveClaudeConfigDir(cfg.ConfigDir)
	cacheKey := binPath + "\x00" + cfgDir + "\x00" + strings.Join(pluginDirs, "\x1f")

	activeID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	authState := d.rt.authState
	var cached *agentproto.ClaudeStatus
	probedKey := ""
	if entry := d.rt.probesByInstance[instID]; entry != nil {
		cached = &entry.status
		probedKey = entry.key
	} else if instID == activeID && d.rt.cachedProbe != nil {
		cached = d.rt.cachedProbe
		probedKey = d.rt.probedKey
	}
	lastErr := ""
	if instID == activeID {
		lastErr = d.rt.lastErr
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

func (d *Driver) maybeBroadcastClaudeStatus(ctx context.Context) agentproto.ClaudeStatus {
	st := d.ClaudeStatus(ctx)
	d.broadcastClaudeStatus(st, nil)
	return st
}

func (d *Driver) broadcastClaudeStatus(st agentproto.ClaudeStatus, refresh *claudeStatusRefresh) {
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	sig := string(raw)
	d.rt.mu.Lock()
	if refresh != nil && d.rt.statusRefreshes[normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)] != refresh {
		d.rt.mu.Unlock()
		return
	}
	changed := sig != d.rt.lastBroadcast
	if changed {
		d.rt.lastBroadcast = sig
	}
	cb := d.rt.onStatusChanged
	d.rt.mu.Unlock()
	if changed {
		snap := cloneClaudeStatus(st)
		if cb != nil {
			cb(snap)
		}
		if d.svc != nil {
			d.svc.NotifyProviderStatusChanged(agentproto.BuildClaudeProviderStatusSnapshot("", snap))
		}
	}
}

// RefreshClaudeStatus performs a zero-token local Claude CLI capability probe (cached for 5m unless force=true),
// updates the cached status snapshot, and broadcasts `claude_status_changed` if anything changed.
func (d *Driver) RefreshClaudeStatus(ctx context.Context, force bool) (agentproto.ClaudeStatus, error) {
	d.rt.mu.Lock()
	activeID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	d.rt.mu.Unlock()
	return d.RefreshClaudeStatusForInstance(ctx, activeID, force)
}

// RefreshClaudeStatusForInstance probes one named Claude account instance independently and caches
// its models, routes, effort caps, slash commands, and usage limits without colliding with other instances.
func (d *Driver) RefreshClaudeStatusForInstance(ctx context.Context, instanceID string, force bool) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return agentproto.ClaudeStatus{}, err
	}
	instID := normalizeClaudeInstanceID(instanceID)

	d.rt.mu.Lock()
	if d.rt.runtimeClosed {
		d.rt.mu.Unlock()
		return agentproto.ClaudeStatus{}, context.Canceled
	}
	cfg := claudeConfigForInstance(d.rt.cfg, instID)
	cfgDir := resolveClaudeConfigDir(cfg.ConfigDir)
	refresh := d.rt.statusRefreshes[instID]
	if refresh != nil && !refresh.matchesConfig(cfg, cfgDir) {
		d.cancelClaudeStatusRefreshLocked(instID)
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
		if d.rt.statusRefreshes == nil {
			d.rt.statusRefreshes = make(map[string]*claudeStatusRefresh)
		}
		d.rt.statusRefreshes[instID] = refresh
		go d.runClaudeStatusRefresh(probeCtx, instID, refresh)
	} else if force {
		refresh.force = true
	}
	refresh.waiters++
	d.rt.mu.Unlock()

	select {
	case <-refresh.done:
		return cloneClaudeStatus(refresh.status), refresh.err
	case <-ctx.Done():
		d.rt.mu.Lock()
		refresh.waiters--
		if refresh.waiters == 0 && d.rt.statusRefreshes[instID] == refresh {
			d.cancelClaudeStatusRefreshLocked(instID)
		}
		d.rt.mu.Unlock()
		return agentproto.ClaudeStatus{}, ctx.Err()
	}
}

func (r *claudeStatusRefresh) matchesConfig(cfg agentproto.ClaudeConfig, dir string) bool {
	return r.configDir == dir && r.config.ActiveInstanceID == cfg.ActiveInstanceID &&
		maps.Equal(r.config.Env, cfg.Env) && slices.Equal(r.config.CustomModels, cfg.CustomModels)
}

func (d *Driver) runClaudeStatusRefresh(ctx context.Context, instID string, refresh *claudeStatusRefresh) {
	defer refresh.cancel()
	refresh.status, refresh.err = d.refreshClaudeStatusOnce(ctx, instID, refresh)
	d.rt.mu.Lock()
	if d.rt.statusRefreshes[instID] == refresh {
		delete(d.rt.statusRefreshes, instID)
	}
	close(refresh.done)
	d.rt.mu.Unlock()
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

func (d *Driver) refreshClaudeStatusOnce(ctx context.Context, instID string, refresh *claudeStatusRefresh) (agentproto.ClaudeStatus, error) {
	var baseEnv []string
	var binSt agentproto.ProviderBinaryState
	if d.svc != nil {
		baseEnv, _ = d.svc.BuildBaseEnvironment(ctx)
	} else {
		baseEnv = d.baseEnv
	}
	if err := ctx.Err(); err != nil {
		return agentproto.ClaudeStatus{}, err
	}
	if d.svc != nil {
		binSt, _ = d.svc.ExternalCLIBinaryStatus(ctx, agentproto.EngineClaude)
	} else if exe := d.executablePath(); exe != "" {
		binSt = agentproto.ProviderBinaryState{Driver: agentproto.EngineClaude, Installed: true, ExecutablePath: exe}
	}
	binPath := strings.TrimSpace(binSt.ExecutablePath)
	version := strings.TrimSpace(binSt.InstalledVersion)
	cfg := refresh.config
	cfgDir := refresh.configDir
	stateDir := ""
	if d.svc != nil {
		stateDir = d.svc.StateDir()
	}
	pluginDirs := d.runtimePluginDirs(stateDir)
	cacheKey := binPath + "\x00" + cfgDir + "\x00" + strings.Join(pluginDirs, "\x1f")

	d.rt.mu.Lock()
	if err := ctx.Err(); err != nil {
		d.rt.mu.Unlock()
		return agentproto.ClaudeStatus{}, err
	}
	active := instID == normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	if !binSt.Installed || binPath == "" {
		d.markClaudeFirstProbeSettledLocked()
		st := d.claudeStatusForInstanceLocked(instID, binSt, pluginDirs)
		d.rt.mu.Unlock()
		if active {
			d.broadcastClaudeStatus(st, refresh)
		}
		return st, nil
	}

	entry := d.rt.probesByInstance[instID]
	sameAccount := entry != nil && entry.key == cacheKey && maps.Equal(entry.status.Config.Env, cfg.Env)
	// Match T3 Code ClaudeDriver: only honor 5m TTL when fresh AND usage limits were present
	// (usage-less probes get TTL 0 so the next refresh retries usage).
	if !refresh.force && sameAccount && slices.Equal(entry.status.Config.CustomModels, cfg.CustomModels) &&
		entry.hasUsage && time.Since(entry.probedAt) < claudeProbeTTL {
		// A forced call arriving after this decision must start a fresh probe.
		delete(d.rt.statusRefreshes, instID)
		st := d.claudeStatusForInstanceLocked(instID, binSt, pluginDirs)
		d.rt.mu.Unlock()
		return st, nil
	}
	probeFn := d.rt.probeFunc
	d.rt.mu.Unlock()

	var (
		probe agentproto.ClaudeCapabilitiesProbe
		err   error
	)
	if probeFn != nil {
		probeEnv := BuildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, d.svc.StateDir())
		probe, err = probeFn(ctx, binPath, cfgDir, probeEnv)
	} else {
		probe, err = probeClaudeCapabilitiesWithOptions(ctx, binPath, cfgDir, d.svc.StateDir(), baseEnv, cfg.Env, pluginDirs)
	}
	now := time.Now()
	if err != nil {
		return d.handleClaudeProbeFailure(ctx, claudeProbeFailureContext{
			instID: instID, cacheKey: cacheKey, cfgDir: cfgDir, binPath: binPath,
			version: version, cfg: cfg, binSt: binSt, pluginDirs: pluginDirs, refresh: refresh,
		}, err)
	}

	status := buildClaudeStatusFromProbe(probe, binSt, cfg, binPath, version, now)
	return d.commitAndBroadcastClaudeStatus(ctx, instID, cacheKey, status, now, refresh)
}

func (d *Driver) handleClaudeProbeFailure(ctx context.Context, fail claudeProbeFailureContext, err error) (agentproto.ClaudeStatus, error) {
	d.rt.mu.Lock()
	if ctxErr := ctx.Err(); ctxErr != nil {
		d.rt.mu.Unlock()
		return agentproto.ClaudeStatus{}, ctxErr
	}
	active := fail.instID == normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	entry := d.rt.probesByInstance[fail.instID]
	d.markClaudeFirstProbeSettledLocked()
	if active {
		d.rt.lastErr = err.Error()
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
				d.rt.cachedProbe = &cp
			}
		} else if active {
			d.rt.cachedProbe = nil
		}
	} else if entry != nil && entry.fallbackUsed && active {
		// On 2nd consecutive failure, drop the stale authenticated fallback.
		d.rt.cachedProbe = nil
	}
	if active {
		st := d.claudeStatusForInstanceLocked(fail.instID, fail.binSt, fail.pluginDirs)
		d.rt.mu.Unlock()
		d.broadcastClaudeStatus(st, fail.refresh)
		return st, err
	}
	d.rt.mu.Unlock()
	return agentproto.ClaudeStatus{Installed: true, BinaryPath: fail.binPath, Version: fail.version, Error: err.Error()}, err
}

func buildClaudeStatusFromProbe(probe agentproto.ClaudeCapabilitiesProbe, binSt agentproto.ProviderBinaryState, cfg agentproto.ClaudeConfig, binPath, version string, now time.Time) agentproto.ClaudeStatus {
	authStatus, acct, planLabel := classifyClaudeAuth(probe)
	effVersion := agentsvc.FirstNonEmptyString(probe.Version, version)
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

func (d *Driver) commitAndBroadcastClaudeStatus(ctx context.Context, instID, cacheKey string, status agentproto.ClaudeStatus, now time.Time, refresh *claudeStatusRefresh) (agentproto.ClaudeStatus, error) {
	d.rt.mu.Lock()
	if err := ctx.Err(); err != nil {
		d.rt.mu.Unlock()
		return agentproto.ClaudeStatus{}, err
	}
	active := instID == normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	status.Config = cloneClaudeConfig(claudeConfigForInstance(d.rt.cfg, instID))
	status.AuthState = d.rt.authState
	cp := cloneClaudeStatus(status)
	if d.rt.probesByInstance == nil {
		d.rt.probesByInstance = make(map[string]*claudeInstanceProbeEntry)
	}
	if status.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
		delete(d.rt.probesByInstance, instID)
	} else {
		d.rt.probesByInstance[instID] = &claudeInstanceProbeEntry{
			status:       cloneClaudeStatus(cp),
			probedAt:     now,
			key:          cacheKey,
			hasUsage:     cp.UsageLimits != nil,
			fallbackUsed: false,
		}
	}
	if active {
		d.rt.cachedProbe = &cp
		d.rt.probedAt = now
		d.rt.probedKey = cacheKey
		d.rt.lastErr = ""
		d.saveClaudeConfigLocked()
	}
	d.markClaudeFirstProbeSettledLocked()
	svc := d.svc
	d.rt.mu.Unlock()

	if status.UsageLimits != nil && svc != nil {
		lim := *status.UsageLimits
		lim.InstanceIDs = []string{instID}
		svc.NotifyRateLimitsUpdated(lim)
	}
	if active {
		d.broadcastClaudeStatus(status, refresh)
	}
	return status, nil
}

// RefreshClaudeModels forces a fresh zero-token Claude CLI capability/model probe.
func (d *Driver) RefreshClaudeModels(ctx context.Context) (agentproto.ClaudeStatus, error) {
	return d.RefreshClaudeStatus(ctx, true)
}

// ConfigureClaude persists Claude Code config (custom CLAUDE_CONFIG_DIR, custom models, autoCompactWindow,
// launch args, env vars, idle compaction policy) and invalidates the capability probe cache when needed.
func (d *Driver) ConfigureClaude(ctx context.Context, cfg agentproto.ClaudeConfig) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	norm := normalizeClaudeConfig(cfg)
	d.rt.mu.Lock()
	activeID := normalizeClaudeInstanceID(norm.ActiveInstanceID)
	changed := d.rt.cfg.ConfigDir != norm.ConfigDir || !maps.Equal(d.rt.cfg.Env, norm.Env) || d.rt.cfg.ActiveInstanceID != norm.ActiveInstanceID
	d.rt.cfg = norm
	for id, refresh := range d.rt.statusRefreshes {
		cfg := claudeConfigForInstance(norm, id)
		if !refresh.matchesConfig(cfg, resolveClaudeConfigDir(cfg.ConfigDir)) {
			d.cancelClaudeStatusRefreshLocked(id)
		}
	}
	for id, entry := range d.rt.probesByInstance {
		cfg := claudeConfigForInstance(norm, id)
		if entry.status.Config.ActiveInstanceID != cfg.ActiveInstanceID ||
			!maps.Equal(entry.status.Config.Env, cfg.Env) ||
			entry.status.Config.ConfigDir != cfg.ConfigDir {
			delete(d.rt.probesByInstance, id)
		}
	}
	if changed {
		d.rt.cachedProbe = nil
		d.rt.probedKey = ""
		d.rt.probedAt = time.Time{}
		d.rt.lastErr = ""
		delete(d.rt.probesByInstance, activeID)
	} else if d.rt.cachedProbe != nil {
		d.rt.cachedProbe.Config = norm
		// Re-merge from clean ProbedBaseModels (not already-merged Models) and retain GlobalMaxEffort/EffortCapSources!
		baseProbed := d.rt.cachedProbe.ProbedBaseModels
		d.rt.cachedProbe.Models = mergeClaudeModelsForVersion(
			baseProbed,
			norm.CustomModels,
			d.rt.cachedProbe.Version,
			d.rt.cachedProbe.GlobalMaxEffort,
			d.rt.cachedProbe.EffortCaps,
			d.rt.cachedProbe.EffortCapSources...,
		)
		if entry := d.rt.probesByInstance[activeID]; entry != nil {
			entry.status.Config = norm
			entry.status.Models = append([]agentproto.ModelOption(nil), d.rt.cachedProbe.Models...)
		}
	}
	d.saveClaudeConfigLocked()
	d.rt.mu.Unlock()

	if changed {
		_, _ = d.RefreshClaudeStatus(ctx, true)
	}
	return d.maybeBroadcastClaudeStatus(ctx), nil
}

// StartClaudeLogin launches `claude auth login` in the background, captures any browser authorization
// URL printed by the CLI, and automatically refreshes ClaudeStatus when sign-in finishes.
func (d *Driver) StartClaudeLogin(ctx context.Context) (agentproto.ClaudeStatus, error) {
	return d.StartClaudeLoginForInstance(ctx, "")
}
