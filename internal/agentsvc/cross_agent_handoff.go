//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const (
	// DefaultCrossAgentHandoffTimeout bounds the warm-cache handoff generation pass on the previous agent
	// so cross-agent switches remain responsive and fall back cleanly if the old runtime is slow or offline.
	DefaultCrossAgentHandoffTimeout = 20 * time.Second

	crossAgentHandoffPrompt = `You are handing off this active coding session to another AI agent running in an isolated session with no shared conversation memory.
Write a concise 10-20 line structured handoff brief in the same language as the conversation covering:
1. Goal & Current Stage
2. Key Decisions, Findings & Constraints
3. Modified / Relevant Files & Key Symbols
4. Verification Results So Far
5. Remaining Issues, Risks & Exact Next Step
Do NOT call any tools, run commands, or edit files. Reply ONLY with the handoff brief.`
)

// SetWarmHandoffEnabled toggles optional synchronous LLM warm-cache handoff sampling on cross-agent switches.
// Default is false (T3 Code-aligned zero-latency deterministic budgeted portable history + kong_thread_read).
func (s *Service) SetWarmHandoffEnabled(enabled bool) {
	if s == nil {
		return
	}
	s.warmHandoff.Store(enabled)
}

func (s *Service) warmHandoffEnabled() bool {
	if s != nil && s.warmHandoff.Load() {
		return true
	}
	return strings.TrimSpace(os.Getenv("KONG_WARM_HANDOFF")) == "1"
}

// buildWarmOrFallbackHandoff builds a bounded cross-agent HandoffBundle. By default it uses
// T3 Code-aligned zero-latency deterministic budgeted portable history (+ kong_thread_read
// recovery notice) plus diff/files; when warm handoff is explicitly enabled (KONG_WARM_HANDOFF=1
// or SetWarmHandoffEnabled(true)), it first attempts silent warm-cache sampling on the previous agent.
func (s *Service) buildWarmOrFallbackHandoff(ctx context.Context, sess Session, proj Project, cwd string) HandoffBundle {
	hb, _ := s.buildSwitchHandoffWithStrategy(ctx, sess, proj, cwd, "", TurnOptions{}, TransitionDecision{}, true)
	return hb
}

func (s *Service) buildWarmOrFallbackHandoffForSwitch(
	ctx context.Context,
	sess Session,
	proj Project,
	cwd string,
	userPrompt string,
	opts TurnOptions,
	decision TransitionDecision,
) HandoffBundle {
	hb, _ := s.buildSwitchHandoffWithStrategy(ctx, sess, proj, cwd, userPrompt, opts, decision, true)
	return hb
}

func (s *Service) buildSwitchHandoffWithStrategy(
	ctx context.Context,
	sess Session,
	proj Project,
	cwd string,
	userPrompt string,
	opts TurnOptions,
	decision TransitionDecision,
	allowThreadReadHint bool,
) (HandoffBundle, string) {
	diff, cmds, files := s.SessionDiffAndCommands(sess.ID)
	if s.warmHandoffEnabled() {
		if prevBinding, ok := sess.ActiveThread(); ok && strings.TrimSpace(prevBinding.NativeThreadID) != "" {
			sampleCtx, cancel := context.WithTimeout(ctx, DefaultCrossAgentHandoffTimeout)
			summary, err := s.sampleWarmThreadHandoff(sampleCtx, sess, proj, cwd, prevBinding)
			cancel()
			if err == nil && strings.TrimSpace(summary) != "" {
				// Previous agent authored a structured working-set brief: pass it directly with bounded diff + file list
				// (omitting noisy historical shell command dumps).
				return BuildHandoffBundle(
					"agent_switch_handoff",
					strings.TrimSpace(summary),
					CapUTF8BytesHead(diff, 16*1024),
					nil,
					files,
					nil,
				), "agent_switch_handoff"
			}
		}
	}

	targetEngine := EngineForProfile(decision.TargetProfile)
	returningToExisting := strings.TrimSpace(decision.ResumeNativeThreadID) != ""
	return s.buildDeterministicSwitchHandoff(ctx, sess, proj, userPrompt, opts, targetEngine, returningToExisting, allowThreadReadHint, diff, cmds, files)
}

func (s *Service) buildDeterministicSwitchHandoff(
	ctx context.Context,
	sess Session,
	proj Project,
	userPrompt string,
	opts TurnOptions,
	targetEngine string,
	returningToExisting bool,
	allowThreadReadHint bool,
	diff string,
	cmds []CommandSummary,
	files []string,
) (HandoffBundle, string) {
	instruction := "Continue the conversation directly on the newly selected model/provider."
	strategy := "full_thread_summary"
	if returningToExisting {
		strategy = "delta_since_target_last_seen"
	}
	if turns, resolvedStrategy := s.collectSessionTurnsForHandoff(ctx, sess, proj, targetEngine, returningToExisting); len(turns) > 0 {
		strategy = resolvedStrategy
		capBytes := min(ResolveHandoffTokenCap(), MaxHandoffInstructionBytes-256)
		portable := BuildPortableHistoryHandoff(strategy, sess.ID, turns, HandoffBudgetInput{
			TokenCap:           capBytes,
			UserText:           userPrompt,
			Media:              opts.Media,
			Attachments:        opts.Attachments,
			ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
			OmitThreadReadHint: !allowThreadReadHint,
		})
		if strings.TrimSpace(portable) != "" {
			instruction = strings.TrimSpace(portable)
		}
	}
	return BuildHandoffBundle(
		"user_switch",
		instruction,
		diff,
		cmds,
		files,
		nil,
	), strategy
}

func (s *Service) sampleWarmThreadHandoff(
	ctx context.Context,
	sess Session,
	proj Project,
	cwd string,
	prevBinding ProviderThreadBinding,
) (string, error) {
	threadID := strings.TrimSpace(prevBinding.NativeThreadID)
	if threadID == "" {
		return "", errors.New("empty previous native thread id")
	}
	drvKey := strings.ToLower(strings.TrimSpace(prevBinding.Driver))
	if srvID := strings.TrimSpace(prevBinding.ServerID); srvID != "" && !strings.EqualFold(srvID, "local") {
		drvKey = DriverRemote
	}

	drv, hasDrv := s.Driver(drvKey)

	// 1. Shared Antigravity ACP runtime: run silent prompt collector without emitting timeline items.
	prevProf := ExecutionProfile{
		Driver:             prevBinding.Driver,
		ProviderInstanceID: prevBinding.ProviderInstanceID,
		ServerID:           prevBinding.ServerID,
	}
	if drvKey == DriverACP && EngineForProfile(prevProf) == EngineAntigravity && (s.agyConnFactory != nil || !hasDrv || isSharedAntigravityDriver(drv)) {
		return s.sampleAntigravityThreadHandoff(ctx, sess, proj, threadID, crossAgentHandoffPrompt)
	}

	// 2. ProviderDriver path (Claude, generic ACP, Remote, or custom test ProviderDriver):
	// close any existing live session lock first, then run a silent read-only forked/resumed pass.
	if hasDrv && (drvKey != DriverCodex || !isSharedCodexDriver(drv)) {
		return s.sampleProviderDriverThreadHandoff(ctx, drv, sess, cwd, prevBinding, crossAgentHandoffPrompt)
	}

	// 3. Built-in shared Codex app-server path: use side-effect-free `thread/sample` against the warm KV cache.
	return s.sampleCodexThreadHandoff(ctx, threadID, crossAgentHandoffPrompt)
}

func (s *Service) sampleCodexThreadHandoff(ctx context.Context, threadID, prompt string) (string, error) {
	if !s.ProtocolProfile().SupportsPromptSuggestion {
		return "", errors.New("codex runtime does not support side-effect-free thread/sample")
	}
	proc, _, ok := s.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return "", errors.New("codex process unavailable")
	}
	paramsBytes, err := json.Marshal(threadSampleParams{
		ThreadID: threadID,
		Prompt:   prompt,
		Effort:   "low",
	})
	if err != nil {
		return "", err
	}
	reqID := fmt.Sprintf("kong-handoff-%d", s.titleSeq.Add(1))
	resp, err := proc.Client.Send(ctx, protocol.Request{
		JSONRPC: "2.0",
		ID:      protocol.RequestID{Value: reqID},
		Method:  "thread/sample",
		Params:  paramsBytes,
	})
	if err != nil {
		return "", err
	}
	if len(resp.Result) == 0 {
		return "", errors.New("empty thread/sample response")
	}
	var decoded threadSampleResponse
	if err := json.Unmarshal(resp.Result, &decoded); err != nil {
		return "", err
	}
	if decoded.Text == nil || strings.TrimSpace(*decoded.Text) == "" {
		return "", errors.New("empty thread/sample text")
	}
	return strings.TrimSpace(*decoded.Text), nil
}

func (s *Service) sampleProviderDriverThreadHandoff(
	ctx context.Context,
	drv ProviderDriver,
	sess Session,
	cwd string,
	prevBinding ProviderThreadBinding,
	prompt string,
) (string, error) {
	// Release any active managed session lock for this session before opening the silent sampler.
	s.closeLiveProviderSession(sess.ID)

	var (
		mu       sync.Mutex
		streamed strings.Builder
		finalTxt string
		turnErr  error
		doneOnce sync.Once
		doneCh   = make(chan struct{})
	)
	finish := func() {
		doneOnce.Do(func() { close(doneCh) })
	}

	openCfg := ProviderSessionConfig{
		SessionID:              sess.ID + ":handoff-sample",
		ProviderInstanceID:     prevBinding.ProviderInstanceID,
		ServerID:               prevBinding.ServerID,
		Cwd:                    cwd,
		RuntimeMode:            "read-only",
		ForkFromNativeThreadID: prevBinding.NativeThreadID,
		OnEvent: func(ev SessionEvent) {
			mu.Lock()
			defer mu.Unlock()
			switch ev.Type {
			case "item_delta", "assistant_delta":
				if ev.Delta != "" {
					streamed.WriteString(ev.Delta)
				}
			case "item_started", "item_completed":
				if ev.Item != nil && ev.Item.Kind == "assistant" && strings.TrimSpace(ev.Item.Text) != "" {
					finalTxt = strings.TrimSpace(ev.Item.Text)
				} else if strings.TrimSpace(ev.Text) != "" {
					finalTxt = strings.TrimSpace(ev.Text)
				}
			case "turn_completed":
				if strings.TrimSpace(ev.Error) != "" {
					turnErr = errors.New(strings.TrimSpace(ev.Error))
				}
				for _, it := range ev.TurnItems {
					if it.Kind == "assistant" && strings.TrimSpace(it.Text) != "" {
						finalTxt = strings.TrimSpace(it.Text)
					}
				}
				finish()
			}
		},
		OnApproval: func(_ context.Context, _ ApprovalRequest) (RequestDecision, error) {
			return RequestDecision{Action: "decline"}, nil
		},
	}

	ps, err := drv.OpenSession(ctx, openCfg)
	if err != nil {
		// Fallback to direct read-only resume if underlying driver does not implement ForkFromNativeThreadID.
		openCfg.ForkFromNativeThreadID = ""
		openCfg.ResumeNativeThreadID = prevBinding.NativeThreadID
		ps, err = drv.OpenSession(ctx, openCfg)
		if err != nil {
			return "", err
		}
	}
	defer func() { _ = ps.Close() }()

	if _, err := ps.StartTurn(ctx, ProviderTurnRequest{
		SessionID:   openCfg.SessionID,
		Prompt:      prompt,
		Effort:      "low",
		RuntimeMode: "read-only",
	}); err != nil {
		return "", err
	}

	select {
	case <-doneCh:
	case <-ctx.Done():
		return "", ctx.Err()
	}

	mu.Lock()
	defer mu.Unlock()
	if turnErr != nil {
		return "", turnErr
	}
	if finalTxt != "" {
		return finalTxt, nil
	}
	return strings.TrimSpace(streamed.String()), nil
}

func (s *Service) sampleAntigravityThreadHandoff(
	ctx context.Context,
	sess Session,
	proj Project,
	threadID string,
	prompt string,
) (string, error) {
	s.agyRuntimeMu.Lock()
	client := s.antigravityClientForThreadLocked(threadID)
	s.agyRuntimeMu.Unlock()
	if client == nil {
		var err error
		client, err = s.ensureAntigravityClientForMode(ctx, proj.RootPath, false)
		if err != nil || client == nil {
			return "", fmt.Errorf("antigravity client unavailable: %w", err)
		}
	}
	if _, _, _, err := s.ensureAntigravitySession(ctx, client, sess, proj, "", "", "", "", "", "", false); err != nil {
		return "", err
	}
	var (
		mu  sync.Mutex
		buf strings.Builder
	)
	ts := &agyActiveTurnState{
		sessionID: sess.ID,
		threadID:  threadID,
		turnID:    "handoff-sample",
		doneCh:    make(chan struct{}),
		silentCollector: func(delta string) {
			mu.Lock()
			buf.WriteString(delta)
			mu.Unlock()
		},
	}
	s.agyRuntimeMu.Lock()
	if s.agyActiveTurns == nil {
		s.agyActiveTurns = make(map[string]*agyActiveTurnState)
	}
	if s.agyActiveTurns[threadID] != nil {
		s.agyRuntimeMu.Unlock()
		return "", errors.New("antigravity thread already busy")
	}
	s.agyActiveTurns[threadID] = ts
	s.agyRuntimeMu.Unlock()
	defer func() {
		s.agyRuntimeMu.Lock()
		if s.agyActiveTurns[threadID] == ts {
			delete(s.agyActiveTurns, threadID)
		}
		s.agyRuntimeMu.Unlock()
		close(ts.doneCh)
	}()

	blocks := []map[string]any{{"type": "text", "text": prompt}}
	_, promptErr := client.SessionPrompt(ctx, threadID, blocks)
	time.Sleep(15 * time.Millisecond)
	if promptErr != nil {
		return "", promptErr
	}
	mu.Lock()
	out := strings.TrimSpace(buf.String())
	mu.Unlock()
	if out == "" {
		return "", errors.New("empty antigravity handoff response")
	}
	return out, nil
}
