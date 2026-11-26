//go:build !ios && !android

package pi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentsvc"
)

var (
	_ agentsvc.ProviderDriver  = (*Driver)(nil)
	_ agentsvc.ProviderSession = (*Session)(nil)
)

// Options configures the native Pi RPC ProviderDriver (`pi --mode rpc`).
type Options struct {
	// Service optionally backs local history hydration and session forking through HistoryProvider / SessionForkDriver.
	Service *agentsvc.Service
	// ExecutablePath optionally pins the `pi` binary path.
	ExecutablePath string
	// ResolveExecutablePath dynamically resolves the user's configured/detected `pi` binary.
	ResolveExecutablePath func(ctx context.Context) string
	// TransportFactory overrides subprocess spawning in unit tests.
	TransportFactory TransportFactory
	// ModelCatalogProvider optionally overrides model listing.
	ModelCatalogProvider func(ctx context.Context, providerInstanceID string) ([]agentsvc.ModelOption, error)
	// SkillCatalogProvider optionally supplies discovered skills.
	SkillCatalogProvider func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	// IdleTimeout overrides the idle subprocess reaping timeout (default 30m, matching T3 Code).
	IdleTimeout time.Duration
}

const defaultPiIdleTimeout = 30 * time.Minute

// Driver implements agentsvc.ProviderDriver for Pi Coding Agent via native `pi --mode rpc` JSONL.
type Driver struct {
	svc          *agentsvc.Service
	exePath      string
	resolveExe   func(ctx context.Context) string
	factory      TransportFactory
	modelCatalog func(ctx context.Context, providerInstanceID string) ([]agentsvc.ModelOption, error)
	skillCatalog func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	idleTimeout  time.Duration

	mu                   sync.RWMutex
	closed               bool
	sessions             map[*Session]struct{}
	discoveredModel      []agentsvc.ModelOption
	modelProviderBy      map[string]string // modelId -> provider
	modelContextWindowBy map[string]int64  // modelId / provider/modelId -> contextWindow
}

// NewDriver constructs a native Pi RPC ProviderDriver.
func NewDriver(opts Options) *Driver {
	idleTimeout := opts.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultPiIdleTimeout
	}
	return &Driver{
		svc:                  opts.Service,
		exePath:              strings.TrimSpace(opts.ExecutablePath),
		resolveExe:           opts.ResolveExecutablePath,
		factory:              opts.TransportFactory,
		modelCatalog:         opts.ModelCatalogProvider,
		skillCatalog:         opts.SkillCatalogProvider,
		idleTimeout:          idleTimeout,
		sessions:             make(map[*Session]struct{}),
		modelProviderBy:      make(map[string]string),
		modelContextWindowBy: make(map[string]int64),
	}
}

// Name returns `"pi"`.
func (d *Driver) Name() string {
	return agentsvc.DriverPi
}

func (d *Driver) resolveExecutable(ctx context.Context) string {
	if d.exePath != "" {
		return d.exePath
	}
	if d.resolveExe != nil {
		if p := strings.TrimSpace(d.resolveExe(ctx)); p != "" {
			return p
		}
	}
	return "pi"
}

type piStateData struct {
	SessionFile   string `json:"sessionFile"`
	SessionID     string `json:"sessionId"`
	ThinkingLevel string `json:"thinkingLevel"`
	IsStreaming   bool   `json:"isStreaming"`
	Model         *struct {
		Provider string `json:"provider"`
		ID       string `json:"id"`
		Model    string `json:"model"`
		Name     string `json:"name"`
	} `json:"model"`
}

type piModelEntry struct {
	Provider      string   `json:"provider"`
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Reasoning     bool     `json:"reasoning"`
	Input         []string `json:"input"`
	ContextWindow int      `json:"contextWindow"`
}

func parsePiModelsData(raw json.RawMessage) ([]agentsvc.ModelOption, map[string]string, map[string]int64) {
	if len(raw) == 0 {
		return nil, nil, nil
	}
	var wrapped struct {
		Models []piModelEntry `json:"models"`
	}
	var entries []piModelEntry
	if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Models) > 0 {
		entries = wrapped.Models
	} else {
		_ = json.Unmarshal(raw, &entries)
	}
	if len(entries) == 0 {
		return nil, nil, nil
	}
	out := make([]agentsvc.ModelOption, 0, len(entries))
	provMap := make(map[string]string, len(entries))
	ctxWinMap := make(map[string]int64, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		prov := strings.TrimSpace(e.Provider)
		id := strings.TrimSpace(e.ID)
		if id == "" {
			continue
		}
		slug := id
		if prov != "" && !strings.Contains(id, "/") {
			slug = prov + "/" + id
		}
		if seen[slug] {
			continue
		}
		seen[slug] = true
		if prov != "" {
			provMap[id] = prov
			provMap[slug] = prov
		}
		if e.ContextWindow > 0 {
			ctxWinMap[id] = int64(e.ContextWindow)
			ctxWinMap[slug] = int64(e.ContextWindow)
		}
		display := strings.TrimSpace(e.Name)
		if display == "" {
			display = slug
		} else if prov != "" && !strings.Contains(strings.ToLower(display), strings.ToLower(prov)) {
			display = display + " (" + prov + ")"
		}
		var efforts []string
		defEffort := ""
		if e.Reasoning {
			efforts = []string{"off", "minimal", "low", "medium", "high", "xhigh"}
			defEffort = "medium"
		}
		modalities := e.Input
		if len(modalities) == 0 {
			modalities = []string{"text"}
		}
		out = append(out, agentsvc.ModelOption{
			ID:                     slug,
			Model:                  slug,
			DisplayName:            display,
			SupportedEfforts:       efforts,
			DefaultReasoningEffort: defEffort,
			InputModalities:        modalities,
		})
	}
	return out, provMap, ctxWinMap
}

func (d *Driver) cacheModels(models []agentsvc.ModelOption, provMap map[string]string, ctxWinMap map[string]int64) {
	if len(models) == 0 {
		return
	}
	cp := make([]agentsvc.ModelOption, len(models))
	copy(cp, models)
	d.mu.Lock()
	d.discoveredModel = cp
	for k, v := range provMap {
		d.modelProviderBy[k] = v
	}
	for k, v := range ctxWinMap {
		d.modelContextWindowBy[k] = v
	}
	d.mu.Unlock()
}

func (d *Driver) lookupContextWindow(model string) int64 {
	m := strings.TrimSpace(model)
	if m == "" {
		return 0
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if w := d.modelContextWindowBy[m]; w > 0 {
		return w
	}
	if _, rest, ok := strings.Cut(m, "/"); ok {
		return d.modelContextWindowBy[strings.TrimSpace(rest)]
	}
	return 0
}

func (d *Driver) lookupProviderForModel(rawModel string) (provider, modelID string) {
	m := strings.TrimSpace(rawModel)
	if m == "" {
		return "", ""
	}
	if p, rest, ok := strings.Cut(m, "/"); ok && strings.TrimSpace(p) != "" && strings.TrimSpace(rest) != "" {
		return strings.TrimSpace(p), strings.TrimSpace(rest)
	}
	d.mu.RLock()
	p := d.modelProviderBy[m]
	d.mu.RUnlock()
	return p, m
}

// OpenSession launches a `pi --mode rpc` subprocess, queries initial state and models,
// and applies any requested model/thinking overrides.
func (d *Driver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return nil, errors.New("pi driver closed")
	}
	d.mu.RUnlock()

	args := []string{"--mode", "rpc"}
	if resume := strings.TrimSpace(cfg.ResumeNativeThreadID); resume != "" {
		args = append(args, "--session", resume)
	}
	spec := SpawnSpec{
		ExecutablePath: d.resolveExecutable(ctx),
		Args:           args,
		Dir:            strings.TrimSpace(cfg.Cwd),
	}
	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "pi:default"
	}

	s := &Session{
		driver:             d,
		sessionID:          cfg.SessionID,
		providerInstanceID: instID,
		serverID:           strings.TrimSpace(cfg.ServerID),
		cwd:                strings.TrimSpace(cfg.Cwd),
		runtimeMode:        agentsvc.NormalizeRuntimeMode(cfg.RuntimeMode),
		model:              strings.TrimSpace(cfg.Profile.Model),
		effort:             strings.TrimSpace(cfg.Profile.Effort),
		defaultDevInstr:       strings.TrimSpace(cfg.DeveloperInstructions),
		delegatedTaskWillWake: cfg.DelegatedTaskWillWake,
		onEvent:               cfg.OnEvent,
		onStep:                cfg.OnStep,
		onApproval:            cfg.OnApproval,
		alive:                 true,
	}

	client, err := startRPCClient(ctx, rpcClientOptions{
		Spec:           spec,
		SessionID:      cfg.SessionID,
		ResourceEvent:  cfg.ResourceEvent,
		Factory:        d.factory,
		OnEvent:        s.handleRPCEvent,
		OnDisconnected: s.handleDisconnected,
	})
	if err != nil {
		return nil, err
	}
	s.client = client

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()

	// 1. Fetch available models so model switches can resolve provider/modelId cleanly.
	if mResp, mErr := client.Call(rpcCtx, "get_available_models", nil); mErr == nil {
		models, provMap, ctxWinMap := parsePiModelsData(mResp.Data)
		d.cacheModels(models, provMap, ctxWinMap)
	}

	// 2. Fetch current session state (sessionFile, active model, thinkingLevel).
	var serverModel, serverEffort string
	if stResp, stErr := client.Call(rpcCtx, "get_state", nil); stErr == nil {
		var st piStateData
		if json.Unmarshal(stResp.Data, &st) == nil {
			s.mu.Lock()
			if tid := strings.TrimSpace(st.SessionFile); tid != "" {
				s.nativeThreadID = tid
			} else if tid := strings.TrimSpace(st.SessionID); tid != "" {
				s.nativeThreadID = tid
			}
			if st.Model != nil {
				mid := strings.TrimSpace(st.Model.ID)
				if mid == "" {
					mid = strings.TrimSpace(st.Model.Model)
				}
				if prov := strings.TrimSpace(st.Model.Provider); prov != "" && mid != "" {
					serverModel = prov + "/" + mid
				} else {
					serverModel = mid
				}
			}
			serverEffort = strings.TrimSpace(st.ThinkingLevel)
			if s.model == "" {
				s.model = serverModel
			}
			if s.effort == "" {
				s.effort = serverEffort
			}
			s.mu.Unlock()
		}
	}

	// 3. Apply requested initial model / thinking level if explicitly configured.
	reqModel := strings.TrimSpace(cfg.Profile.Model)
	reqEffort := strings.TrimSpace(cfg.Profile.Effort)
	if (reqModel != "" && reqModel != serverModel) || (reqEffort != "" && reqEffort != serverEffort) {
		applyModel := ""
		if reqModel != "" && reqModel != serverModel {
			applyModel = reqModel
		}
		applyEffort := ""
		if reqEffort != "" && reqEffort != serverEffort {
			applyEffort = reqEffort
		}
		if err := s.SwitchModelInSession(rpcCtx, applyModel, applyEffort, ""); err != nil {
			_ = s.Close()
			return nil, err
		}
	}

	d.mu.Lock()
	d.sessions[s] = struct{}{}
	d.mu.Unlock()
	s.armIdleTimer()
	return s, nil
}

// ListModels returns discovered Pi models (probing `pi --mode rpc --no-session` once if uncached).
func (d *Driver) ListModels(ctx context.Context, providerInstanceID string) ([]agentsvc.ModelOption, error) {
	if d.modelCatalog != nil {
		return d.modelCatalog(ctx, providerInstanceID)
	}
	d.mu.RLock()
	if len(d.discoveredModel) > 0 {
		out := make([]agentsvc.ModelOption, len(d.discoveredModel))
		copy(out, d.discoveredModel)
		d.mu.RUnlock()
		return out, nil
	}
	closed := d.closed
	d.mu.RUnlock()
	if closed {
		return nil, errors.New("pi driver closed")
	}

	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	client, err := startRPCClient(probeCtx, rpcClientOptions{
		Spec: SpawnSpec{
			ExecutablePath: d.resolveExecutable(probeCtx),
			Args:           []string{"--mode", "rpc", "--no-session"},
		},
		Factory: d.factory,
	})
	if err != nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	defer func() { _ = client.Close() }()

	resp, err := client.Call(probeCtx, "get_available_models", nil)
	if err != nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	models, provMap, ctxWinMap := parsePiModelsData(resp.Data)
	if len(models) == 0 {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	d.cacheModels(models, provMap, ctxWinMap)
	return models, nil
}

// ListSkills returns skills from an injected catalog provider or ErrUnsupportedCapability.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error) {
	if d.skillCatalog != nil {
		return d.skillCatalog(ctx, cwd)
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// Close closes all active Pi RPC sessions.
func (d *Driver) Close() error {
	d.mu.Lock()
	d.closed = true
	sessions := make([]*Session, 0, len(d.sessions))
	for s := range d.sessions {
		sessions = append(sessions, s)
	}
	d.sessions = make(map[*Session]struct{})
	d.mu.Unlock()

	var firstErr error
	for _, s := range sessions {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

type inFlightPiTool struct {
	ItemKind    string
	StepKind    agentsvc.StepKind
	ToolName    string
	Command     string
	Cwd         string
	StartedAtMs int64
}

// Session implements agentsvc.ProviderSession over one `pi --mode rpc` subprocess.
type Session struct {
	driver             *Driver
	client             *rpcClient
	sessionID          string
	providerInstanceID string
	serverID           string
	cwd                string
	runtimeMode        string
	defaultDevInstr       string
	delegatedTaskWillWake func() bool
	onEvent               func(agentsvc.SessionEvent)
	onStep                func(agentsvc.StepEvent)
	onApproval            func(ctx context.Context, req agentsvc.ApprovalRequest) (agentsvc.RequestDecision, error)

	turnSeq atomic.Int64
	itemSeq atomic.Int64

	mu              sync.Mutex
	alive           bool
	idleTimer       *time.Timer
	nativeThreadID  string
	model           string
	effort          string
	activeTurnID    string
	activeTurnDone  chan struct{}
	activeAborted   bool
	activeTurnErr   string
	openStreamKind  string
	openStreamID    string
	openStreamText  strings.Builder
	openStreamStart int64
	inFlightTools   map[string]inFlightPiTool
	cumUsage        agentsvc.TokenUsageSnapshot
}

func (s *Session) Driver() string             { return agentsvc.DriverPi }
func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }
func (s *Session) ServerID() string           { return s.serverID }
func (s *Session) Cwd() string                { return s.cwd }
func (s *Session) RuntimeMode() string        { return s.runtimeMode }

func (s *Session) NativeThreadID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nativeThreadID
}

func (s *Session) CurrentModel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *Session) CurrentEffort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effort
}

func (s *Session) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}

func (s *Session) emitEvent(ev agentsvc.SessionEvent) {
	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

func (s *Session) emitStep(ev agentsvc.StepEvent) {
	if s.onStep != nil {
		s.onStep(ev)
	}
}

func normalizePiThinkingLevel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "off":
		return "off"
	case "minimal":
		return "minimal"
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "max":
		return "xhigh"
	default:
		return ""
	}
}

// SwitchModelInSession hot-swaps Pi's active model (`set_model`) and/or thinking level (`set_thinking_level`).
func (s *Session) SwitchModelInSession(ctx context.Context, model, effort, _ string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	alive := s.alive
	client := s.client
	s.mu.Unlock()
	if !alive || client == nil {
		return errors.New("pi session is not alive")
	}

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()

	if m := strings.TrimSpace(model); m != "" {
		prov, mid := s.driver.lookupProviderForModel(m)
		fields := map[string]any{
			"modelId": mid,
		}
		if prov != "" {
			fields["provider"] = prov
		}
		if _, err := client.Call(rpcCtx, "set_model", fields); err != nil {
			return err
		}
		s.mu.Lock()
		if prov != "" && !strings.Contains(mid, "/") {
			s.model = prov + "/" + mid
		} else {
			s.model = m
		}
		s.mu.Unlock()
	}

	if level := normalizePiThinkingLevel(effort); level != "" {
		if _, err := client.Call(rpcCtx, "set_thinking_level", map[string]any{"level": level}); err != nil {
			return err
		}
		s.mu.Lock()
		s.effort = level
		s.mu.Unlock()
	}
	return nil
}

// AttachMCP returns ErrDynamicMCPNotSupported because Pi RPC does not support live MCP injection.
func (s *Session) AttachMCP(_ context.Context, _, _ string) error {
	return agentsvc.ErrDynamicMCPNotSupported
}

func (s *Session) composePromptMessage(req agentsvc.ProviderTurnRequest) string {
	var parts []string
	if instr := strings.TrimSpace(req.DeveloperInstr); instr != "" {
		parts = append(parts, instr)
	} else if s.defaultDevInstr != "" {
		parts = append(parts, s.defaultDevInstr)
	}
	if req.Handoff != nil {
		if h := strings.TrimSpace(req.Handoff.Instruction); h != "" {
			parts = append(parts, h)
		}
		if d := strings.TrimSpace(req.Handoff.UnifiedDiff); d != "" {
			parts = append(parts, "Recent workspace diff:\n```diff\n"+d+"\n```")
		}
	}
	for _, extra := range req.AppendContext {
		if t := strings.TrimSpace(extra); t != "" {
			if !strings.Contains(t, "<kong_scheduler_context>") {
				t = "<kong_scheduler_context>\n" + t + "\n</kong_scheduler_context>"
			}
			parts = append(parts, t)
		}
	}
	if p := strings.TrimSpace(req.Prompt); p != "" {
		parts = append(parts, p)
	}
	return strings.Join(parts, "\n\n")
}

func inferPiImageMimeType(path, explicit string) string {
	if trimmed := strings.ToLower(strings.TrimSpace(explicit)); strings.HasPrefix(trimmed, "image/") {
		return trimmed
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	default:
		return ""
	}
}

func encodePiPromptImages(req agentsvc.ProviderTurnRequest) []map[string]any {
	var images []map[string]any
	seen := make(map[string]bool)
	addFile := func(path, mimeType string) {
		p := strings.TrimSpace(path)
		if p == "" {
			return
		}
		cleaned := filepath.Clean(p)
		if seen[cleaned] {
			return
		}
		raw, err := os.ReadFile(cleaned)
		if err != nil || len(raw) == 0 {
			return
		}
		seen[cleaned] = true
		effMime := inferPiImageMimeType(cleaned, mimeType)
		if effMime == "" {
			effMime = "image/png"
		}
		images = append(images, map[string]any{
			"type":     "image",
			"data":     base64.StdEncoding.EncodeToString(raw),
			"mimeType": effMime,
		})
	}
	for _, m := range req.Media {
		lowerMime := strings.ToLower(strings.TrimSpace(m.MimeType))
		isImg := m.Kind == agentsvc.MediaKindLocalImage ||
			strings.EqualFold(m.Kind, agentsvc.MediaKindImage) ||
			strings.HasPrefix(lowerMime, "image/") ||
			inferPiImageMimeType(m.Path, "") != ""
		if isImg {
			addFile(m.Path, m.MimeType)
		}
	}
	for _, att := range req.Attachments {
		if inferPiImageMimeType(att, "") != "" {
			addFile(att, "")
		}
	}
	return images
}

// StartTurn sends a `prompt` RPC command and streams Pi events chronologically until `agent_end`.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	turnID := strings.TrimSpace(req.TurnIDHint)
	if turnID == "" {
		turnID = fmt.Sprintf("pi-turn-%d", s.turnSeq.Add(1))
	}

	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("pi session is closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return "", errors.New("pi session already has an active turn")
	}
	client := s.client
	nativeID := s.nativeThreadID
	doneCh := make(chan struct{})
	s.stopIdleTimerLocked()
	s.activeTurnID = turnID
	s.activeTurnDone = doneCh
	s.activeAborted = false
	s.activeTurnErr = ""
	s.mu.Unlock()

	if m := strings.TrimSpace(req.Model); m != "" && m != s.CurrentModel() {
		_ = s.SwitchModelInSession(ctx, m, "", "")
	}
	if e := strings.TrimSpace(req.Effort); e != "" && normalizePiThinkingLevel(e) != "" && normalizePiThinkingLevel(e) != s.CurrentEffort() {
		_ = s.SwitchModelInSession(ctx, "", e, "")
	}

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})

	fields := map[string]any{
		"message": s.composePromptMessage(req),
	}
	if imgs := encodePiPromptImages(req); len(imgs) > 0 {
		fields["images"] = imgs
	}

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if _, err := client.Call(rpcCtx, "prompt", fields); err != nil {
		s.finishActiveTurn("failed", err.Error())
		return "", err
	}
	return turnID, nil
}

// SteerTurn injects a mid-stream steering prompt (`streamingBehavior: "steer"`) when a turn is active,
// or starts a fresh turn when idle.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	s.mu.Lock()
	activeID := s.activeTurnID
	client := s.client
	alive := s.alive
	s.mu.Unlock()

	if activeID == "" {
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}
	if !alive || client == nil {
		return "", false, errors.New("pi session is closed")
	}
	fields := map[string]any{
		"message":           s.composePromptMessage(req),
		"streamingBehavior": "steer",
	}
	if imgs := encodePiPromptImages(req); len(imgs) > 0 {
		fields["images"] = imgs
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if _, err := client.Call(rpcCtx, "prompt", fields); err != nil {
		return "", false, err
	}
	return activeID, true, nil
}

// InterruptTurn sends Pi's `abort` RPC command to stop the active generation/tool execution.
func (s *Session) InterruptTurn(ctx context.Context, _ string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	client := s.client
	alive := s.alive
	s.activeAborted = true
	s.mu.Unlock()

	if !alive || client == nil {
		return nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := client.Call(rpcCtx, "abort", nil)
	return err
}

// Compact triggers native Pi RPC context compaction (`{"type":"compact"}`).
func (s *Session) Compact(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	alive := s.alive
	client := s.client
	s.mu.Unlock()
	if !alive || client == nil {
		return errors.New("pi session is not alive")
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := client.Call(rpcCtx, "compact", nil)
	return err
}

func (s *Session) stopIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

func (s *Session) armIdleTimer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopIdleTimerLocked()
	if !s.alive || s.activeTurnID != "" || s.client == nil || s.driver == nil || s.driver.idleTimeout <= 0 {
		return
	}
	s.idleTimer = time.AfterFunc(s.driver.idleTimeout, s.onIdleTimeout)
}

func (s *Session) onIdleTimeout() {
	s.mu.Lock()
	if !s.alive || s.activeTurnID != "" || s.client == nil {
		s.idleTimer = nil
		s.mu.Unlock()
		return
	}
	guard := s.delegatedTaskWillWake
	s.mu.Unlock()

	// Match T3 Code ProviderSessionManager's delegatedTaskWillWake guard.
	if guard != nil && guard() {
		s.armIdleTimer()
		return
	}
	_ = s.Close()
}

// ForkSession returns ErrUnsupportedCapability so Kong falls back to portable history handoff.
func (s *Session) ForkSession(_ context.Context, _ agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}

// Close terminates the underlying `pi --mode rpc` subprocess.
func (s *Session) Close() error {
	s.mu.Lock()
	wasAlive := s.alive
	s.alive = false
	s.stopIdleTimerLocked()
	client := s.client
	s.mu.Unlock()

	if s.driver != nil {
		s.driver.mu.Lock()
		delete(s.driver.sessions, s)
		s.driver.mu.Unlock()
	}
	if !wasAlive || client == nil {
		return nil
	}
	return client.Close()
}

func (s *Session) handleDisconnected(err error) {
	s.mu.Lock()
	s.alive = false
	s.stopIdleTimerLocked()
	activeID := s.activeTurnID
	aborted := s.activeAborted
	s.mu.Unlock()
	if activeID != "" {
		status := "failed"
		errText := "pi process exited unexpectedly"
		if aborted {
			status = "interrupted"
			errText = ""
		} else if err != nil {
			errText = err.Error()
		}
		s.finishActiveTurn(status, errText)
	}
}

func (s *Session) finishActiveTurn(status, errText string) {
	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	doneCh := s.activeTurnDone
	if turnID == "" {
		s.mu.Unlock()
		return
	}
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.activeAborted = false
	s.activeTurnErr = ""
	s.inFlightTools = nil
	s.mu.Unlock()

	s.flushOpenStreamItem(nativeID, turnID)
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    status,
		Error:     errText,
	})
	if doneCh != nil {
		close(doneCh)
	}
	s.armIdleTimer()
}

func (s *Session) streamTextChunk(nativeID, turnID, itemKind, deltaType, text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	if s.openStreamKind != "" && s.openStreamKind != itemKind {
		prevKind := s.openStreamKind
		prevID := s.openStreamID
		prevText := s.openStreamText.String()
		prevStart := s.openStreamStart
		s.openStreamKind = ""
		s.openStreamID = ""
		s.openStreamText.Reset()
		s.openStreamStart = 0
		s.mu.Unlock()

		nowMs := time.Now().UnixMilli()
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    prevID,
			Item: &agentsvc.TurnItem{
				ID:            prevID,
				Kind:          prevKind,
				Text:          prevText,
				Status:        "completed",
				StartedAtMs:   prevStart,
				CompletedAtMs: nowMs,
				DurationMs:    max(int64(0), nowMs-prevStart),
			},
		})
		s.mu.Lock()
	}
	startedNew := false
	if s.openStreamKind == "" {
		s.openStreamKind = itemKind
		s.openStreamID = fmt.Sprintf("pi-%s-%d", itemKind, s.itemSeq.Add(1))
		s.openStreamStart = time.Now().UnixMilli()
		s.openStreamText.Reset()
		startedNew = true
	}
	itemID := s.openStreamID
	startMs := s.openStreamStart
	s.openStreamText.WriteString(text)
	s.mu.Unlock()

	if startedNew {
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_started",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    itemID,
			Item: &agentsvc.TurnItem{
				ID:          itemID,
				Kind:        itemKind,
				Status:      "inProgress",
				StartedAtMs: startMs,
			},
		})
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:      deltaType,
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    itemID,
		Delta:     text,
	})
}

func (s *Session) flushOpenStreamItem(nativeID, turnID string) {
	s.mu.Lock()
	if s.openStreamKind == "" {
		s.mu.Unlock()
		return
	}
	kind := s.openStreamKind
	itemID := s.openStreamID
	text := s.openStreamText.String()
	startMs := s.openStreamStart
	s.openStreamKind = ""
	s.openStreamID = ""
	s.openStreamText.Reset()
	s.openStreamStart = 0
	s.mu.Unlock()

	nowMs := time.Now().UnixMilli()
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    itemID,
		Item: &agentsvc.TurnItem{
			ID:            itemID,
			Kind:          kind,
			Text:          text,
			Status:        "completed",
			StartedAtMs:   startMs,
			CompletedAtMs: nowMs,
			DurationMs:    max(int64(0), nowMs-startMs),
		},
	})
}

func piToolClassification(toolName string) (itemKind string, stepKind agentsvc.StepKind) {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "bash", "shell", "exec", "command":
		return "command", agentsvc.StepKindCommand
	case "edit", "write", "patch", "apply_patch", "file_change":
		return "file_change", agentsvc.StepKindFileChange
	default:
		return "mcp_tool", agentsvc.StepKindToolCall
	}
}

func extractPiToolCommand(args json.RawMessage) string {
	if len(args) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	for _, key := range []string{"command", "cmd", "script", "path", "file_path"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func extractPiToolOutput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Text   string `json:"text"`
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		if len(obj.Content) > 0 {
			var parts []string
			for _, c := range obj.Content {
				if c.Text != "" {
					parts = append(parts, c.Text)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
		if obj.Output != "" {
			return obj.Output
		}
		if obj.Text != "" {
			return obj.Text
		}
		if obj.Error != "" {
			return obj.Error
		}
	}
	return string(raw)
}

func (s *Session) handleRPCEvent(raw json.RawMessage) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	aborted := s.activeAborted
	s.mu.Unlock()

	if head.Type == "extension_ui_request" {
		go s.handleExtensionUIRequest(raw, turnID)
		return
	}
	if turnID == "" && head.Type != "agent_start" {
		return
	}

	switch head.Type {
	case "message_end", "turn_end":
		s.recordPiMessageUsage(raw, nativeID, turnID)

	case "message_update":
		var ev struct {
			AssistantMessageEvent *struct {
				Type  string `json:"type"`
				Delta string `json:"delta"`
				Error string `json:"error"`
			} `json:"assistantMessageEvent"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.AssistantMessageEvent == nil {
			return
		}
		switch ev.AssistantMessageEvent.Type {
		case "thinking_delta":
			s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", ev.AssistantMessageEvent.Delta)
		case "text_delta":
			s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", ev.AssistantMessageEvent.Delta)
		case "error":
			if msg := strings.TrimSpace(ev.AssistantMessageEvent.Error); msg != "" {
				s.mu.Lock()
				s.activeTurnErr = msg
				s.mu.Unlock()
			}
		}

	case "tool_execution_start":
		var ev struct {
			ToolCallID string          `json:"toolCallId"`
			ToolName   string          `json:"toolName"`
			Args       json.RawMessage `json:"args"`
		}
		if json.Unmarshal(raw, &ev) != nil || strings.TrimSpace(ev.ToolCallID) == "" {
			return
		}
		// Flush any open thought/assistant block before starting the tool card to preserve chronological order.
		s.flushOpenStreamItem(nativeID, turnID)

		callID := strings.TrimSpace(ev.ToolCallID)
		toolName := strings.TrimSpace(ev.ToolName)
		itemKind, stepKind := piToolClassification(toolName)
		cmd := extractPiToolCommand(ev.Args)
		if stepKind == agentsvc.StepKindCommand && cmd == "" {
			cmd = toolName
		}
		nowMs := time.Now().UnixMilli()
		meta := inFlightPiTool{
			ItemKind:    itemKind,
			StepKind:    stepKind,
			ToolName:    toolName,
			Command:     cmd,
			Cwd:         s.cwd,
			StartedAtMs: nowMs,
		}
		s.mu.Lock()
		if s.inFlightTools == nil {
			s.inFlightTools = make(map[string]inFlightPiTool)
		}
		s.inFlightTools[callID] = meta
		s.mu.Unlock()

		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_started",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    callID,
			Item: &agentsvc.TurnItem{
				ID:          callID,
				Kind:        meta.ItemKind,
				ToolName:    meta.ToolName,
				Command:     meta.Command,
				Cwd:         meta.Cwd,
				Status:      "running",
				StartedAtMs: nowMs,
			},
		})

	case "tool_execution_update":
		var ev struct {
			ToolCallID    string          `json:"toolCallId"`
			PartialResult json.RawMessage `json:"partialResult"`
		}
		if json.Unmarshal(raw, &ev) != nil || strings.TrimSpace(ev.ToolCallID) == "" {
			return
		}
		delta := extractPiToolOutput(ev.PartialResult)
		if delta == "" {
			return
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "command_delta",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    strings.TrimSpace(ev.ToolCallID),
			Delta:     delta,
		})

	case "tool_execution_end":
		var ev struct {
			ToolCallID string          `json:"toolCallId"`
			ToolName   string          `json:"toolName"`
			Result     json.RawMessage `json:"result"`
			IsError    bool            `json:"isError"`
		}
		if json.Unmarshal(raw, &ev) != nil || strings.TrimSpace(ev.ToolCallID) == "" {
			return
		}
		callID := strings.TrimSpace(ev.ToolCallID)
		s.mu.Lock()
		meta, hasMeta := s.inFlightTools[callID]
		delete(s.inFlightTools, callID)
		s.mu.Unlock()
		if !hasMeta {
			ik, sk := piToolClassification(ev.ToolName)
			meta = inFlightPiTool{
				ItemKind:    ik,
				StepKind:    sk,
				ToolName:    strings.TrimSpace(ev.ToolName),
				Cwd:         s.cwd,
				StartedAtMs: time.Now().UnixMilli(),
			}
		}

		nowMs := time.Now().UnixMilli()
		durMs := max(int64(0), nowMs-meta.StartedAtMs)
		output := extractPiToolOutput(ev.Result)
		status := "completed"
		var exitCode *int32
		var stderrTail string
		if meta.StepKind == agentsvc.StepKindCommand {
			code := int32(0)
			if ev.IsError {
				code = 1
			}
			exitCode = &code
		}
		if ev.IsError {
			status = "failed"
			stderrTail = agentsvc.CapUTF8BytesTail(output, agentsvc.MaxHandoffCommandTailBytes)
		}

		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    callID,
			Item: &agentsvc.TurnItem{
				ID:            callID,
				Kind:          meta.ItemKind,
				ToolName:      meta.ToolName,
				Command:       meta.Command,
				Cwd:           meta.Cwd,
				Output:        output,
				ExitCode:      exitCode,
				Status:        status,
				StartedAtMs:   meta.StartedAtMs,
				CompletedAtMs: nowMs,
				DurationMs:    durMs,
			},
		})
		s.emitStep(agentsvc.StepEvent{
			TurnID:      turnID,
			ItemID:      callID,
			Kind:        meta.StepKind,
			ToolName:    meta.ToolName,
			Command:     meta.Command,
			Cwd:         meta.Cwd,
			ExitCode:    exitCode,
			StderrTail:  stderrTail,
			Output:      output,
			StartedAtMs: meta.StartedAtMs,
			DurationMs:  durMs,
		})

	case "agent_end":
		var ev struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &ev)
		s.mu.Lock()
		turnErr := strings.TrimSpace(s.activeTurnErr)
		s.mu.Unlock()
		if turnErr == "" {
			turnErr = strings.TrimSpace(ev.Error)
		}
		status := "completed"
		if aborted {
			status = "interrupted"
			turnErr = ""
		} else if turnErr != "" {
			status = "failed"
		}
		s.finishActiveTurn(status, turnErr)
	}
}

func (s *Session) handleExtensionUIRequest(raw json.RawMessage, turnID string) {
	var req struct {
		ID          string   `json:"id"`
		Method      string   `json:"method"`
		Title       string   `json:"title"`
		Message     string   `json:"message"`
		Placeholder string   `json:"placeholder"`
		Prefill     string   `json:"prefill"`
		Options     []string `json:"options"`
	}
	if json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.ID) == "" {
		return
	}
	method := strings.ToLower(strings.TrimSpace(req.Method))
	// Fire-and-forget UI notifications do not expect an extension_ui_response.
	switch method {
	case "notify", "setstatus", "set_status", "setwidget", "set_widget", "settitle", "set_title", "set_editor_text", "seteditortext":
		return
	}

	s.mu.Lock()
	client := s.client
	alive := s.alive
	s.mu.Unlock()
	if !alive || client == nil {
		return
	}

	sendResp := func(fields map[string]any) {
		payload := map[string]any{
			"type": "extension_ui_response",
			"id":   req.ID,
		}
		for k, v := range fields {
			payload[k] = v
		}
		_ = client.SendRaw(payload)
	}

	if s.onApproval == nil {
		if method == "confirm" && s.runtimeMode == agentsvc.RuntimeModeFullAccess {
			sendResp(map[string]any{"confirmed": true})
			return
		}
		sendResp(map[string]any{"cancelled": true})
		return
	}

	// Ensure non-empty header/question so Kong's interactive card never rejects blank titles (matching T3 Code Pi fix).
	header := strings.TrimSpace(req.Title)
	if header == "" {
		header = "Pi"
	}
	question := strings.TrimSpace(req.Message)
	if question == "" {
		question = strings.TrimSpace(req.Title)
	}
	if question == "" {
		question = strings.TrimSpace(req.Placeholder)
	}
	if question == "" {
		question = "Input requested by Pi extension"
	}

	opts := make([]map[string]string, 0, len(req.Options))
	if method == "confirm" && len(req.Options) == 0 {
		opts = append(opts, map[string]string{"label": "Confirm"}, map[string]string{"label": "Cancel"})
	} else {
		for _, o := range req.Options {
			if t := strings.TrimSpace(o); t != "" {
				opts = append(opts, map[string]string{"label": t})
			}
		}
	}

	argsRaw, _ := json.Marshal(map[string]any{
		"questions": []map[string]any{{
			"id":       req.ID,
			"header":   header,
			"question": question,
			"options":  opts,
		}},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:   req.ID,
		TurnID:      turnID,
		ItemID:      req.ID,
		Kind:        agentsvc.PendingRequestUserInput,
		ToolName:    "PiExtensionUI",
		Cwd:         s.cwd,
		Arguments:   argsRaw,
		IsUserInput: true,
	})
	if err != nil {
		sendResp(map[string]any{"cancelled": true})
		return
	}

	action := strings.ToLower(strings.TrimSpace(dec.Action))
	if action == "cancel" {
		sendResp(map[string]any{"cancelled": true})
		return
	}
	if method == "confirm" {
		if action == "deny" || action == "decline" || action == "reject" {
			sendResp(map[string]any{"confirmed": false})
			return
		}
		if ans := firstAnswerValue(dec.Answers, req.ID); strings.EqualFold(ans, "cancel") || strings.EqualFold(ans, "no") || strings.EqualFold(ans, "false") {
			sendResp(map[string]any{"confirmed": false})
			return
		}
		sendResp(map[string]any{"confirmed": true})
		return
	}

	if action == "deny" || action == "decline" || action == "reject" {
		sendResp(map[string]any{"cancelled": true})
		return
	}
	val := firstAnswerValue(dec.Answers, req.ID)
	if val == "" && method == "editor" {
		val = req.Prefill
	}
	sendResp(map[string]any{"value": val})
}

func firstAnswerValue(answers map[string][]string, preferredKey string) string {
	if len(answers) == 0 {
		return ""
	}
	if vals := answers[preferredKey]; len(vals) > 0 {
		return strings.TrimSpace(vals[0])
	}
	for _, vals := range answers {
		if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
			return strings.TrimSpace(vals[0])
		}
	}
	return ""
}

func (s *Session) recordPiMessageUsage(raw json.RawMessage, nativeID, turnID string) {
	var ev struct {
		Message *struct {
			Role  string `json:"role"`
			Usage *struct {
				Input       int64 `json:"input"`
				Output      int64 `json:"output"`
				CacheRead   int64 `json:"cacheRead"`
				CacheWrite  int64 `json:"cacheWrite"`
				TotalTokens int64 `json:"totalTokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Message == nil || ev.Message.Usage == nil {
		return
	}
	u := ev.Message.Usage
	inTok := max(u.Input, 0) + max(u.CacheRead, 0) + max(u.CacheWrite, 0)
	cachedTok := max(u.CacheRead, 0)
	outTok := max(u.Output, 0)
	total := u.TotalTokens
	if total <= 0 {
		total = inTok + outTok
	}
	if total <= 0 {
		return
	}

	s.mu.Lock()
	s.cumUsage.InputTokens += inTok
	s.cumUsage.CachedInputTokens += cachedTok
	s.cumUsage.OutputTokens += outTok
	s.cumUsage.TotalTokens += total
	cum := s.cumUsage
	curModel := s.model
	s.mu.Unlock()

	var ctxWin *int64
	if s.driver != nil {
		if w := s.driver.lookupContextWindow(curModel); w > 0 {
			cw := w
			ctxWin = &cw
		}
	}
	snap := &agentsvc.TokenUsageSnapshot{
		TotalTokens:           cum.TotalTokens,
		InputTokens:           cum.InputTokens,
		CachedInputTokens:     cum.CachedInputTokens,
		OutputTokens:          cum.OutputTokens,
		LastTurnTotalTokens:   total,
		LastInputTokens:       inTok,
		LastCachedInputTokens: cachedTok,
		LastOutputTokens:      outTok,
		ModelContextWindow:    ctxWin,
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		TokenUsage: snap,
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:      turnID,
		Kind:        agentsvc.StepKindTokenUsage,
		TokensDelta: total,
		TotalTokens: cum.TotalTokens,
	})
}
