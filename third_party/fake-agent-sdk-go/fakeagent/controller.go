package fakeagent

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// TurnScript drives one turn deterministically via a TurnController.
type TurnScript func(ctx context.Context, ctrl *TurnController)

type activeTurn struct {
	sessionID  string
	turnID     string
	input      TurnInput
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	steerCh    chan TurnInput
	steerReady chan struct{}
	intrReady  chan struct{}

	mu            sync.Mutex
	completed     bool
	steerSeq      int
	deferredSteer *TurnInput
	onSteer       func(context.Context, *TurnController, TurnInput)
	openOrder     []string
	openItems     map[string]*openTrackedItem

	childMu  sync.Mutex
	children []*Session
}

// TurnController exposes typed streaming, pause/resume interaction gates,
// and explicit turn completion controls to a TurnScript.
type TurnController struct {
	sess *Session
	turn *activeTurn
}

// Input returns the TurnInput that initiated this turn.
func (c *TurnController) Input() TurnInput {
	return c.turn.input
}

// SessionID returns the fake session ID for this turn.
func (c *TurnController) SessionID() string {
	return c.turn.sessionID
}

// TurnID returns the deterministic turn ID assigned to this turn.
func (c *TurnController) TurnID() string {
	return c.turn.turnID
}

// Emit delivers one typed Event to the session listener.
func (c *TurnController) Emit(ev Event) {
	if tc, ok := ev.(TurnCompletedEvent); ok {
		c.finishOnce(tc)
		return
	}
	c.trackOpenItem(ev)
	c.sess.emit(ev)
}

// EmitThoughtDelta streams one reasoning delta chunk.
func (c *TurnController) EmitThoughtDelta(itemID, summary, delta string) {
	c.Emit(ThoughtDeltaEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		ItemID:    itemID,
		Summary:   summary,
		Delta:     delta,
	})
}

// CompleteThought marks a reasoning block finished.
func (c *TurnController) CompleteThought(itemID, summary, text string, durationMs int64) {
	c.Emit(ThoughtCompletedEvent{
		SessionID:  c.turn.sessionID,
		TurnID:     c.turn.turnID,
		ItemID:     itemID,
		Summary:    summary,
		Text:       text,
		DurationMs: durationMs,
	})
}

// EmitTextDelta streams one assistant or commentary text delta.
func (c *TurnController) EmitTextDelta(itemID, phase, delta string) {
	c.Emit(TextDeltaEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		ItemID:    itemID,
		Phase:     phase,
		Delta:     delta,
	})
}

// CompleteText marks an assistant or commentary message finished.
func (c *TurnController) CompleteText(itemID, phase, text string) {
	c.CompleteTextWithCitations(itemID, phase, text, nil)
}

// CompleteTextWithCitations marks an assistant message finished with optional source citations.
func (c *TurnController) CompleteTextWithCitations(itemID, phase, text string, citations []CitationEntry) {
	c.Emit(TextCompletedEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		ItemID:    itemID,
		Phase:     phase,
		Text:      text,
		Citations: append([]CitationEntry(nil), citations...),
	})
}

// EmitCommand emits a command tool step update.
func (c *TurnController) EmitCommand(ev CommandEvent) {
	ev.SessionID = c.turn.sessionID
	ev.TurnID = c.turn.turnID
	c.Emit(ev)
}

// EmitCommandOutputDelta streams an incremental command output chunk during this turn.
func (c *TurnController) EmitCommandOutputDelta(itemID, delta string) {
	if delta == "" {
		return
	}
	c.Emit(CommandOutputDeltaEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		ItemID:    itemID,
		Delta:     delta,
	})
}

// EmitFileChange emits a file diff step update.
func (c *TurnController) EmitFileChange(ev FileChangeEvent) {
	ev.SessionID = c.turn.sessionID
	ev.TurnID = c.turn.turnID
	c.Emit(ev)
}

// EmitMCPTool emits an MCP tool invocation update.
func (c *TurnController) EmitMCPTool(ev MCPToolEvent) {
	ev.SessionID = c.turn.sessionID
	ev.TurnID = c.turn.turnID
	c.Emit(ev)
}

// EmitWebSearch emits a web search step update.
func (c *TurnController) EmitWebSearch(itemID, query, output, status string, durationMs int64) {
	c.Emit(WebSearchEvent{
		SessionID:  c.turn.sessionID,
		TurnID:     c.turn.turnID,
		ItemID:     itemID,
		Query:      query,
		Output:     output,
		Status:     status,
		DurationMs: durationMs,
	})
}

// EmitPlan emits a structured plan step update.
func (c *TurnController) EmitPlan(itemID, text, status string) {
	c.Emit(PlanEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		ItemID:    itemID,
		Text:      text,
		Status:    status,
	})
}

// EmitProposedPlan emits an expandable proposed plan deliverable card step update.
func (c *TurnController) EmitProposedPlan(itemID, text, status string) {
	c.Emit(PlanEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		ItemID:    itemID,
		Source:    "proposed",
		Text:      text,
		Status:    status,
	})
}

// EmitImageView emits a workspace image view step update.
func (c *TurnController) EmitImageView(itemID, path, status string) {
	c.Emit(ImageViewEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		ItemID:    itemID,
		Path:      path,
		Status:    status,
	})
}

// EmitSubagent emits a subagent lifecycle step update.
func (c *TurnController) EmitSubagent(ev SubagentEvent) {
	ev.SessionID = c.turn.sessionID
	ev.TurnID = c.turn.turnID
	c.Emit(ev)
}

// EmitCompaction emits a context compaction summary card.
func (c *TurnController) EmitCompaction(itemID string, fromTokens, toTokens int64) {
	c.Emit(CompactionEvent{
		SessionID:           c.turn.sessionID,
		TurnID:              c.turn.turnID,
		ItemID:              itemID,
		CompactedFromTokens: fromTokens,
		CompactedToTokens:   toTokens,
	})
}

// EmitTokenUsage reports context token utilization for the turn.
func (c *TurnController) EmitTokenUsage(in, out, cached, window int64) {
	c.Emit(TokenUsageEvent{
		SessionID:         c.turn.sessionID,
		TurnID:            c.turn.turnID,
		InputTokens:       in,
		OutputTokens:      out,
		CachedInputTokens: cached,
		ContextWindow:     window,
	})
}

// EmitPromptSuggestion advertises a predicted follow-up user message.
func (c *TurnController) EmitPromptSuggestion(text string) {
	c.Emit(PromptSuggestionEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		Text:      text,
	})
}

// EmitMCPAuthRequired emits an external MCP authentication prompt notice.
func (c *TurnController) EmitMCPAuthRequired(serverName string) {
	c.Emit(MCPAuthRequiredEvent{
		SessionID:  c.turn.sessionID,
		TurnID:     c.turn.turnID,
		ServerName: serverName,
	})
}

// SetSteerHandler attaches a fallback steer executor invoked atomically if a steer
// arrives right as the active script is finishing before TurnCompletedEvent emits.
func (c *TurnController) SetSteerHandler(fn func(context.Context, *TurnController, TurnInput)) {
	c.turn.mu.Lock()
	c.turn.onSteer = fn
	c.turn.mu.Unlock()
}

// RequestInteraction pauses the script until the client/UI resolves req or a steer/interrupt cancels it.
func (c *TurnController) RequestInteraction(ctx context.Context, req InteractionRequest) (InteractionDecision, error) {
	if req.ID == "" {
		req.ID = fmt.Sprintf("%s-req-%d", c.turn.turnID, c.sess.nextSeq())
	}
	req.SessionID = c.turn.sessionID
	req.TurnID = c.turn.turnID
	if c.sess.onInteraction == nil {
		return InteractionDecision{Action: "decline"}, nil
	}
	waitCtx := ctx
	if waitCtx == nil {
		waitCtx = c.turn.ctx
	}
	if err := waitCtx.Err(); err != nil {
		return InteractionDecision{}, err
	}
	c.sess.markReadyOnce(c.turn.steerReady)

	interCtx, cancelInter := context.WithCancel(waitCtx)
	defer cancelInter()

	type interResult struct {
		dec InteractionDecision
		err error
	}
	resCh := make(chan interResult, 1)
	go func() {
		dec, err := c.sess.onInteraction(interCtx, req)
		resCh <- interResult{dec: dec, err: err}
	}()

	select {
	case r := <-resCh:
		return r.dec, r.err
	case in := <-c.turn.steerCh:
		cancelInter()
		c.sess.emit(InteractionCancelledEvent{
			SessionID: c.turn.sessionID,
			TurnID:    c.turn.turnID,
			ItemID:    req.ItemID,
			RequestID: req.ID,
			Kind:      req.Kind,
			Reason:    "steered",
		})
		c.acceptSteer(in)
		return InteractionDecision{Action: "cancel", SteerInput: &in}, nil
	case <-waitCtx.Done():
		cancelInter()
		reason := "interrupted"
		if !c.sess.Alive() {
			reason = "closed"
		}
		c.sess.emit(InteractionCancelledEvent{
			SessionID: c.turn.sessionID,
			TurnID:    c.turn.turnID,
			ItemID:    req.ItemID,
			RequestID: req.ID,
			Kind:      req.Kind,
			Reason:    reason,
		})
		return InteractionDecision{}, waitCtx.Err()
	}
}

// AwaitSteer blocks until a SteerTurn message arrives or ctx/turn is cancelled.
func (c *TurnController) AwaitSteer(ctx context.Context) (TurnInput, error) {
	c.sess.markReadyOnce(c.turn.steerReady)
	if in, ok := c.popDeferredSteer(); ok {
		return in, nil
	}
	waitCtx := ctx
	if waitCtx == nil {
		waitCtx = c.turn.ctx
	}
	select {
	case in := <-c.turn.steerCh:
		c.acceptSteer(in)
		return in, nil
	case <-waitCtx.Done():
		return TurnInput{}, waitCtx.Err()
	}
}

// AwaitInterrupt blocks until InterruptTurn cancels the turn or ctx expires.
func (c *TurnController) AwaitInterrupt(ctx context.Context) error {
	c.sess.markReadyOnce(c.turn.intrReady)
	waitCtx := ctx
	if waitCtx == nil {
		waitCtx = c.turn.ctx
	}
	<-waitCtx.Done()
	return waitCtx.Err()
}

func (c *TurnController) popDeferredSteer() (TurnInput, bool) {
	c.turn.mu.Lock()
	defer c.turn.mu.Unlock()
	if c.turn.deferredSteer == nil {
		return TurnInput{}, false
	}
	in := *c.turn.deferredSteer
	c.turn.deferredSteer = nil
	return in, true
}

// TrySteer marks steer readiness and returns a queued steer input without blocking.
func (c *TurnController) TrySteer() (TurnInput, bool) {
	c.sess.markReadyOnce(c.turn.steerReady)
	if in, ok := c.popDeferredSteer(); ok {
		return in, true
	}
	select {
	case in := <-c.turn.steerCh:
		c.acceptSteer(in)
		return in, true
	default:
		return TurnInput{}, false
	}
}

// StepDelay waits up to d while remaining responsive to SteerTurn and InterruptTurn.
func (c *TurnController) StepDelay(ctx context.Context, d time.Duration) (*TurnInput, error) {
	c.sess.markReadyOnce(c.turn.steerReady)
	c.sess.markReadyOnce(c.turn.intrReady)
	waitCtx := ctx
	if waitCtx == nil {
		waitCtx = c.turn.ctx
	}
	if err := waitCtx.Err(); err != nil {
		return nil, err
	}
	if in, ok := c.TrySteer(); ok {
		return &in, nil
	}
	if d <= 0 {
		return nil, nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case in := <-c.turn.steerCh:
		c.acceptSteer(in)
		return &in, nil
	case <-waitCtx.Done():
		return nil, waitCtx.Err()
	case <-timer.C:
		return nil, nil
	}
}

// Complete marks the turn successfully completed.
func (c *TurnController) Complete() {
	c.finishOnce(TurnCompletedEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		Status:    "completed",
	})
}

// Fail marks the turn failed with errMsg.
func (c *TurnController) Fail(errMsg string) {
	c.FailWithAction(errMsg, "")
}

// FailWithAction marks the turn failed with errMsg and an optional recovery URL.
func (c *TurnController) FailWithAction(errMsg, actionURL string) {
	c.finishOnce(TurnCompletedEvent{
		SessionID:      c.turn.sessionID,
		TurnID:         c.turn.turnID,
		Status:         "failed",
		ErrorMessage:   errMsg,
		ErrorActionURL: actionURL,
	})
}

// CompleteInterrupted marks the turn as interrupted.
func (c *TurnController) CompleteInterrupted() {
	c.finishOnce(TurnCompletedEvent{
		SessionID: c.turn.sessionID,
		TurnID:    c.turn.turnID,
		Status:    "interrupted",
	})
}

func (c *TurnController) finishOnce(ev TurnCompletedEvent) {
	ev.SessionID = c.turn.sessionID
	ev.TurnID = c.turn.turnID
	if ev.Status == "" {
		ev.Status = "completed"
	}
	for {
		c.turn.mu.Lock()
		if c.turn.completed {
			c.turn.mu.Unlock()
			return
		}
		handler := c.turn.onSteer
		if ev.Status == "completed" && handler != nil && c.turn.ctx.Err() == nil {
			if c.turn.deferredSteer != nil {
				in := *c.turn.deferredSteer
				c.turn.deferredSteer = nil
				c.turn.mu.Unlock()
				handler(c.turn.ctx, c, in)
				if c.turn.ctx.Err() != nil {
					ev.Status = "interrupted"
				}
				continue
			}
			select {
			case in := <-c.turn.steerCh:
				c.turn.mu.Unlock()
				c.acceptSteer(in)
				handler(c.turn.ctx, c, in)
				if c.turn.ctx.Err() != nil {
					ev.Status = "interrupted"
				}
				continue
			default:
			}
		}
		c.turn.completed = true
		c.turn.mu.Unlock()
		break
	}

	c.settleOpenItems(ev.Status)
	c.interruptChildSubagents()
	c.sess.mu.Lock()
	if c.sess.active == c.turn {
		c.sess.active = nil
	}
	c.sess.mu.Unlock()
	c.sess.emit(ev)
}
