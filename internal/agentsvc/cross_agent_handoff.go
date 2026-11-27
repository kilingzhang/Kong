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
	s.hooks.warmHandoff.Store(enabled)
}

func (s *Service) warmHandoffEnabled() bool {
	if s != nil && s.hooks.warmHandoff.Load() {
		return true
	}
	return strings.TrimSpace(os.Getenv("KONG_WARM_HANDOFF")) == "1"
}

//archlint:keep platform-specific helper invoked by package tests
func (s *Service) buildWarmOrFallbackHandoffForSwitch(ctx context.Context, in switchHandoffInput) HandoffBundle {
	in.allowThreadReadHint = true
	hb, _ := s.buildSwitchHandoffWithStrategy(ctx, in)
	return hb
}

type switchHandoffInput struct {
	sess                Session
	proj                Project
	cwd                 string
	userPrompt          string
	opts                TurnOptions
	decision            TransitionDecision
	targetEngine        string
	returningToExisting bool
	allowThreadReadHint bool
	diff                string
	cmds                []CommandSummary
	files               []string
}

func (s *Service) buildSwitchHandoffWithStrategy(ctx context.Context, in switchHandoffInput) (HandoffBundle, string) {
	sess, proj, cwd, decision := in.sess, in.proj, in.cwd, in.decision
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

	in.targetEngine = EngineForProfile(decision.TargetProfile)
	in.returningToExisting = strings.TrimSpace(decision.ResumeNativeThreadID) != ""
	in.diff, in.cmds, in.files = diff, cmds, files
	return s.buildDeterministicSwitchHandoff(ctx, in)
}

func (s *Service) buildDeterministicSwitchHandoff(ctx context.Context, in switchHandoffInput) (HandoffBundle, string) {
	sess, proj, userPrompt, opts := in.sess, in.proj, in.userPrompt, in.opts
	targetEngine, returningToExisting, allowThreadReadHint := in.targetEngine, in.returningToExisting, in.allowThreadReadHint
	diff, cmds, files := in.diff, in.cmds, in.files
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
	prevProf := ExecutionProfile{
		Driver:             prevBinding.Driver,
		ProviderInstanceID: prevBinding.ProviderInstanceID,
		ServerID:           prevBinding.ServerID,
	}
	drv, hasDrv := s.DriverForProfile(prevProf)
	if !hasDrv || drv == nil {
		return "", fmt.Errorf("provider driver %q unavailable for handoff sampling", prevProf.Driver)
	}
	if sampler, ok := drv.(HandoffSampler); ok {
		return sampler.SampleHandoff(ctx, ProviderHandoffRequest{
			Session: sess,
			Project: proj,
			Cwd:     cwd,
			Binding: prevBinding,
			Prompt:  crossAgentHandoffPrompt,
		})
	}
	return s.sampleProviderDriverThreadHandoff(ctx, drv, sess, cwd, prevBinding, crossAgentHandoffPrompt)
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
	reqID := fmt.Sprintf("kong-handoff-%d", s.turnRT.titleSeq.Add(1))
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
	s.agy.rt.mu.Lock()
	client := s.antigravityClientForThreadLocked(threadID)
	s.agy.rt.mu.Unlock()
	if client == nil {
		var err error
		client, err = s.ensureAntigravityClientForMode(ctx, proj.RootPath, false)
		if err != nil || client == nil {
			return "", fmt.Errorf("antigravity client unavailable: %w", err)
		}
	}
	if _, _, _, err := s.ensureAntigravitySession(ctx, antigravitySessionSetupParams{
		client: client, sess: sess, proj: proj,
	}); err != nil {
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
	s.agy.rt.mu.Lock()
	if s.agy.rt.activeTurns == nil {
		s.agy.rt.activeTurns = make(map[string]*agyActiveTurnState)
	}
	if s.agy.rt.activeTurns[threadID] != nil {
		s.agy.rt.mu.Unlock()
		return "", errors.New("antigravity thread already busy")
	}
	s.agy.rt.activeTurns[threadID] = ts
	s.agy.rt.mu.Unlock()
	defer func() {
		s.agy.rt.mu.Lock()
		if s.agy.rt.activeTurns[threadID] == ts {
			delete(s.agy.rt.activeTurns, threadID)
		}
		s.agy.rt.mu.Unlock()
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
