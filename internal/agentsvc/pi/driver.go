//go:build !ios && !android

package pi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"path/filepath"
	"strings"
	"sync"
	"time"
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
	// RuntimePath dynamically resolves the merged shell PATH used to spawn `pi`.
	// Pi is a Node script, so its shebang needs the Node installation directory on PATH.
	RuntimePath func(ctx context.Context) string
	// TransportFactory overrides subprocess spawning in unit tests.
	TransportFactory TransportFactory
	// StdioFactory overrides child stdio spawning using the shared agentsvc signature.
	StdioFactory agentsvc.StdioPipeFactory
	// ModelCatalogProvider optionally overrides model listing.
	ModelCatalogProvider func(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error)
	// SkillCatalogProvider optionally supplies discovered skills.
	SkillCatalogProvider func(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error)
	// IdleTimeout overrides the idle subprocess reaping timeout (default 30m, matching T3 Code).
	IdleTimeout time.Duration
}

const defaultPiIdleTimeout = 30 * time.Minute

// Driver implements agentsvc.ProviderDriver for Pi Coding Agent via native `pi --mode rpc` JSONL.
type Driver struct {
	svc                 *agentsvc.Service
	exePath             string
	resolveExe          func(ctx context.Context) string
	runtimePath         func(ctx context.Context) string
	factory             TransportFactory
	modelCatalog        func(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error)
	skillCatalog        func(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error)
	idleTimeout         time.Duration
	settleCheckInterval time.Duration
	serviceProbe        func(rootPID int) agentsvc.ServiceProbeState

	mu                   sync.RWMutex
	closed               bool
	sessions             map[*Session]struct{}
	discoveredModel      []agentproto.ModelOption
	modelProviderBy      map[string]string // modelId -> provider
	modelIDBySlug        map[string]string // slug -> modelId
	modelContextWindowBy map[string]int64  // modelId / provider/modelId -> contextWindow
}

// NewDriver constructs a native Pi RPC ProviderDriver.
func NewDriver(opts Options) *Driver {
	idleTimeout := opts.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultPiIdleTimeout
	}
	factory := opts.TransportFactory
	if factory == nil && opts.StdioFactory != nil {
		stdioFactory := opts.StdioFactory
		factory = func(ctx context.Context, spec SpawnSpec) (StdioPipes, error) {
			return stdioFactory(ctx, spec.ExecutablePath, spec.Args, spec.Dir, spec.Env)
		}
	}
	return &Driver{
		svc:                  opts.Service,
		exePath:              strings.TrimSpace(opts.ExecutablePath),
		resolveExe:           opts.ResolveExecutablePath,
		runtimePath:          opts.RuntimePath,
		factory:              factory,
		modelCatalog:         opts.ModelCatalogProvider,
		skillCatalog:         opts.SkillCatalogProvider,
		idleTimeout:          idleTimeout,
		sessions:             make(map[*Session]struct{}),
		modelProviderBy:      make(map[string]string),
		modelIDBySlug:        make(map[string]string),
		modelContextWindowBy: make(map[string]int64),
	}
}

// Name returns `"pi"`.
func (d *Driver) Name() string {
	return agentproto.DriverPi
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

func (d *Driver) spawnEnv(ctx context.Context, extra map[string]string) []string {
	var env []string
	mergedPath := ""
	if d.runtimePath != nil {
		mergedPath = strings.TrimSpace(d.runtimePath(ctx))
	}
	if mergedPath == "" && d.svc != nil {
		mergedPath = strings.TrimSpace(d.svc.MergedRuntimePath(ctx))
	}
	if mergedPath != "" {
		env = append(env, "PATH="+mergedPath)
	}
	for k, v := range extra {
		if strings.TrimSpace(k) != "" {
			env = agentsvc.ReplaceOrSetEnv(env, k, v)
		}
	}
	return env
}

type piStateData struct {
	SessionFile   string `json:"sessionFile"`
	SessionID     string `json:"sessionId"`
	ThinkingLevel string `json:"thinkingLevel"`
	IsStreaming   bool   `json:"isStreaming"`
	IsCompacting  bool   `json:"isCompacting"`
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

func parsePiModelsData(raw json.RawMessage) ([]agentproto.ModelOption, map[string]string, map[string]string, map[string]int64) {
	if len(raw) == 0 {
		return nil, nil, nil, nil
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
		return nil, nil, nil, nil
	}
	out := make([]agentproto.ModelOption, 0, len(entries))
	provMap := make(map[string]string, len(entries))
	idMap := make(map[string]string, len(entries))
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
		idMap[id] = id
		idMap[slug] = id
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
		out = append(out, agentproto.ModelOption{
			ID:                     slug,
			Model:                  slug,
			DisplayName:            display,
			SupportedEfforts:       efforts,
			DefaultReasoningEffort: defEffort,
			InputModalities:        modalities,
			FixedContextTokens:     int64(e.ContextWindow),
		})
	}
	return out, provMap, idMap, ctxWinMap
}

func (d *Driver) cacheModels(models []agentproto.ModelOption, provMap, idMap map[string]string, ctxWinMap map[string]int64) {
	if len(models) == 0 {
		return
	}
	cp := make([]agentproto.ModelOption, len(models))
	copy(cp, models)
	d.mu.Lock()
	d.discoveredModel = cp
	for k, v := range provMap {
		d.modelProviderBy[k] = v
	}
	for k, v := range idMap {
		d.modelIDBySlug[k] = v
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
	d.mu.RLock()
	p := d.modelProviderBy[m]
	id := d.modelIDBySlug[m]
	d.mu.RUnlock()
	if p != "" {
		if id == "" {
			id = m
		}
		return p, id
	}
	if p, rest, ok := strings.Cut(m, "/"); ok && strings.TrimSpace(p) != "" && strings.TrimSpace(rest) != "" {
		return strings.TrimSpace(p), strings.TrimSpace(rest)
	}
	return "", m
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
		return nil, fmt.Errorf("pi driver closed: %w", agentsvc.ErrDriverClosed)
	}
	d.mu.RUnlock()

	devInstr := strings.TrimSpace(cfg.DeveloperInstructions)
	if d.svc != nil && strings.TrimSpace(cfg.SessionID) != "" {
		if sess, proj, ok := d.svc.FindSessionByID(cfg.SessionID); ok {
			if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
				return nil, err
			}
			devInstr = d.svc.ComposeSessionDeveloperInstructions(sess, proj, devInstr)
		}
	}

	args := []string{"--mode", "rpc"}
	if resume := strings.TrimSpace(cfg.ResumeNativeThreadID); resume != "" {
		args = append(args, "--session", resume)
	}
	spec := SpawnSpec{
		ExecutablePath: d.resolveExecutable(ctx),
		Args:           args,
		Dir:            strings.TrimSpace(cfg.Cwd),
		Env:            d.spawnEnv(ctx, cfg.ExtraEnv),
	}
	if err := d.addProject(&spec, cfg); err != nil {
		return nil, err
	}
	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "pi:default"
	}

	s := &Session{
		driver:                d,
		sessionID:             cfg.SessionID,
		providerInstanceID:    instID,
		cwd:                   strings.TrimSpace(cfg.Cwd),
		runtimeMode:           agentproto.NormalizeRuntimeMode(cfg.RuntimeMode),
		model:                 strings.TrimSpace(cfg.Profile.Model),
		effort:                strings.TrimSpace(cfg.Profile.Effort),
		defaultDevInstr:       devInstr,
		delegatedTaskWillWake: cfg.DelegatedTaskWillWake,
		onEvent:               cfg.OnEvent,
		onStep:                cfg.OnStep,
		onApproval:            cfg.OnApproval,
		alive:                 true,
		saved:                 piSavedPosition{resumed: strings.TrimSpace(cfg.ResumeNativeThreadID) != ""},
	}
	s.idle = s.newIdleReaper()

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
		models, provMap, idMap, ctxWinMap := parsePiModelsData(mResp.Data)
		d.cacheModels(models, provMap, idMap, ctxWinMap)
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
func (d *Driver) ListModels(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error) {
	if d.modelCatalog != nil {
		return d.modelCatalog(ctx, providerInstanceID)
	}
	d.mu.RLock()
	if len(d.discoveredModel) > 0 {
		out := make([]agentproto.ModelOption, len(d.discoveredModel))
		copy(out, d.discoveredModel)
		d.mu.RUnlock()
		return out, nil
	}
	closed := d.closed
	d.mu.RUnlock()
	if closed {
		return nil, fmt.Errorf("pi driver closed: %w", agentsvc.ErrDriverClosed)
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
			Env:            d.spawnEnv(probeCtx, nil),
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
	models, provMap, idMap, ctxWinMap := parsePiModelsData(resp.Data)
	if len(models) == 0 {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	d.cacheModels(models, provMap, idMap, ctxWinMap)
	return models, nil
}

// ListSkills returns skills from an injected catalog provider or ErrUnsupportedCapability.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error) {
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
	TurnID      string
	ItemKind    string
	StepKind    agentsvc.StepKind
	ToolName    string
	Command     string
	Cwd         string
	StartedAtMs int64
}

// Session implements agentsvc.ProviderSession over one `pi --mode rpc` subprocess.
type Session struct {
	driver                *Driver
	client                *rpcClient
	sessionID             string
	providerInstanceID    string
	cwd                   string
	runtimeMode           string
	defaultDevInstr       string
	delegatedTaskWillWake func() bool
	onEvent               func(agentproto.SessionEvent)
	onStep                func(agentsvc.StepEvent)
	onApproval            func(ctx context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error)

	emitMu              sync.Mutex
	awaitingPromptAck   bool
	flushingStartEvents bool
	bufferedStartEvents []agentproto.SessionEvent

	mu                    sync.Mutex
	alive                 bool
	idle                  *agentsvc.IdleServiceReaper
	servicePinned         bool
	nativeThreadID        string
	model                 string
	effort                string
	activeTurnID          string
	activeTurnDone        chan struct{}
	activeAborted         bool
	activeTurnErr         string
	pendingEndTurnID      string
	pendingEndStatus      string
	pendingEndErr         string
	pendingEndGen         uint64
	itemSeq               int64
	stream                agentsvc.TextStreamState
	inFlightTools         map[string]inFlightPiTool
	outlivingTools        map[string]inFlightPiTool
	cumUsage              agentproto.TokenUsageSnapshot
	turnStepUsageRecorded bool
	saved                 piSavedPosition
}

// piSavedPosition is where the last finished turn stands in Pi's session file.
type piSavedPosition struct {
	resumed      bool   // the session file held entries before this process
	leafID       string // the newest entry
	anchorTurnID string
	anchor       agentproto.NativeAnchor
}

func (s *Session) Driver() string { return agentproto.DriverPi }

func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }

func (s *Session) Cwd() string { return s.cwd }

func (s *Session) RuntimeMode() string { return s.runtimeMode }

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

func (s *Session) emitEvent(ev agentproto.SessionEvent) {
	if s.onEvent == nil {
		return
	}
	s.emitMu.Lock()
	if s.awaitingPromptAck || s.flushingStartEvents {
		s.bufferedStartEvents = append(s.bufferedStartEvents, ev)
		s.emitMu.Unlock()
		return
	}
	s.emitMu.Unlock()
	s.onEvent(ev)
}

func (s *Session) beginPromptStartBuffering() {
	s.emitMu.Lock()
	s.awaitingPromptAck = true
	s.bufferedStartEvents = nil
	s.emitMu.Unlock()
}

func (s *Session) confirmPromptStartAndFlush(startEv agentproto.SessionEvent) {
	s.emitMu.Lock()
	s.awaitingPromptAck = false
	s.flushingStartEvents = true
	buffered := s.bufferedStartEvents
	s.bufferedStartEvents = nil
	s.emitMu.Unlock()
	if s.onEvent == nil {
		s.discardPromptStartBuffering()
		return
	}
	s.onEvent(startEv)
	for _, ev := range buffered {
		s.onEvent(ev)
	}
	// Events emitted while the start block is being delivered were buffered by
	// emitEvent; drain them in order before releasing the flush gate.
	for {
		s.emitMu.Lock()
		pending := s.bufferedStartEvents
		s.bufferedStartEvents = nil
		if len(pending) == 0 {
			s.flushingStartEvents = false
			s.emitMu.Unlock()
			return
		}
		s.emitMu.Unlock()
		for _, ev := range pending {
			s.onEvent(ev)
		}
	}
}

func (s *Session) discardPromptStartBuffering() {
	s.emitMu.Lock()
	s.awaitingPromptAck = false
	s.flushingStartEvents = false
	s.bufferedStartEvents = nil
	s.emitMu.Unlock()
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
	devInstr := agentsvc.FirstNonEmptyTrimmed(req.DeveloperInstr, s.defaultDevInstr)
	if s.driver != nil && s.driver.svc != nil && strings.TrimSpace(s.sessionID) != "" {
		if sess, proj, ok := s.driver.svc.FindSessionByID(s.sessionID); ok {
			devInstr = s.driver.svc.ComposeSessionDeveloperInstructions(sess, proj, devInstr)
		}
	}
	if devInstr != "" {
		parts = append(parts, devInstr)
	}
	if req.Handoff != nil {
		if h := strings.TrimSpace(agentsvc.FormatHandoffContext(*req.Handoff)); h != "" {
			parts = append(parts, h)
		}
	}
	for _, extra := range req.AppendContext {
		if t := agentsvc.WrapSchedulerContext(extra); t != "" {
			parts = append(parts, t)
		}
	}
	if p := strings.TrimSpace(req.Prompt); p != "" {
		parts = append(parts, p)
	}
	return strings.Join(parts, "\n\n")
}

const maxPiInlineImageBytes = 10 << 20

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
		raw, tooLarge, err := agentsvc.ReadBoundedFile(cleaned, maxPiInlineImageBytes)
		if err != nil || tooLarge || len(raw) == 0 {
			return
		}
		effMime := agentsvc.InferMediaMime(raw, mimeType, cleaned)
		if !strings.HasPrefix(effMime, "image/") {
			return
		}
		seen[cleaned] = true
		images = append(images, map[string]any{
			"type":     "image",
			"data":     base64.StdEncoding.EncodeToString(raw),
			"mimeType": effMime,
		})
	}
	for _, m := range req.Media {
		inferred := agentsvc.InferMediaMime(nil, m.MimeType, m.Path)
		isImg := m.Kind == agentproto.MediaKindLocalImage ||
			strings.EqualFold(m.Kind, agentproto.MediaKindImage) ||
			strings.HasPrefix(inferred, "image/")
		if isImg {
			addFile(m.Path, m.MimeType)
		}
	}
	for _, att := range req.Attachments {
		if strings.HasPrefix(agentsvc.InferMediaMime(nil, "", att), "image/") {
			addFile(att, "")
		}
	}
	return images
}

// StartTurn sends a `prompt` RPC command and streams Pi events chronologically until `agent_end`.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if s.driver != nil && s.driver.svc != nil && strings.TrimSpace(s.sessionID) != "" {
		if sess, proj, ok := s.driver.svc.FindSessionByID(s.sessionID); ok {
			if err := s.driver.svc.CheckCreationPolicy(sess, proj); err != nil {
				return "", err
			}
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ForceModel && strings.TrimSpace(req.Model) == "" {
		resolved, resolveErr := agentsvc.ResolveDefaultModelForProvider(ctx, s.driver, s.providerInstanceID, s.cwd)
		if resolveErr != nil {
			return "", resolveErr
		}
		req.Model = resolved
	}
	turnID := strings.TrimSpace(req.TurnIDHint)
	if turnID == "" {
		turnID = agentsvc.NewProviderTurnID("pi-turn")
	}

	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("pi session is closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return "", fmt.Errorf("pi session already has an active turn: %w", agentsvc.ErrTurnInProgress)
	}
	client := s.client
	nativeID := s.nativeThreadID
	doneCh := make(chan struct{})
	s.stopIdleTimerLocked()
	needLeaf := s.saved.resumed && s.saved.leafID == ""
	s.activeTurnID = turnID
	s.activeTurnDone = doneCh
	s.activeAborted = false
	s.activeTurnErr = ""
	s.pendingEndTurnID = ""
	s.pendingEndStatus = ""
	s.pendingEndErr = ""
	s.pendingEndGen++
	s.turnStepUsageRecorded = false
	s.stream.Reset()
	s.mu.Unlock()

	if m := strings.TrimSpace(req.Model); m != "" && m != s.CurrentModel() {
		if err := s.SwitchModelInSession(ctx, m, "", ""); err != nil {
			s.releaseUnstartedTurn(turnID, doneCh)
			return "", err
		}
	}
	if e := strings.TrimSpace(req.Effort); e != "" && normalizePiThinkingLevel(e) != "" && normalizePiThinkingLevel(e) != s.CurrentEffort() {
		if err := s.SwitchModelInSession(ctx, "", e, ""); err != nil {
			s.releaseUnstartedTurn(turnID, doneCh)
			return "", err
		}
	}

	if needLeaf {
		s.loadLeafEntry(ctx, client)
	}
	fields := map[string]any{
		"message": s.composePromptMessage(req),
	}
	if imgs := encodePiPromptImages(req); len(imgs) > 0 {
		fields["images"] = imgs
	}

	startEv := agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	}
	s.beginPromptStartBuffering()

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if _, err := client.Call(rpcCtx, "prompt", fields); err != nil {
		if agentsvc.IsTurnInProgressError(err) {
			s.discardPromptStartBuffering()
			s.releaseUnstartedTurn(turnID, doneCh)
			return "", err
		}
		s.confirmPromptStartAndFlush(startEv)
		s.finishActiveTurn("failed", err.Error())
		return "", err
	}
	s.confirmPromptStartAndFlush(startEv)
	return turnID, nil
}

// releaseUnstartedTurn frees a turn claimed by StartTurn whose prompt was never
// sent, so a later turn can start and idle reclamation resumes.
func (s *Session) releaseUnstartedTurn(turnID string, doneCh chan struct{}) {
	s.mu.Lock()
	if s.activeTurnID == turnID {
		s.activeTurnID = ""
		s.activeTurnDone = nil
		s.activeAborted = false
		s.activeTurnErr = ""
		s.pendingEndTurnID = ""
		s.pendingEndStatus = ""
		s.pendingEndErr = ""
		s.pendingEndGen++
	}
	s.mu.Unlock()
	if doneCh != nil {
		close(doneCh)
	}
	s.armIdleTimer()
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
