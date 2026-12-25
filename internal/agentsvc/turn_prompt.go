//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// TurnPromptTransform rewrites a user's message right before it goes to the
// agent, for example into another language.
type TurnPromptTransform func(ctx context.Context, sessionID, engine, prompt string, skipTranslation bool) (sentPrompt string, transformed bool, err error)

// SetTurnPromptTransform registers the transform for turns that ask for it
// with TranslationOnStart, and for queued messages that are steered.
func (s *Service) SetTurnPromptTransform(fn TurnPromptTransform) {
	if s == nil {
		return
	}
	s.queue.queueMu.Lock()
	s.queue.beforeSend = fn
	s.queue.queueMu.Unlock()
}

func (s *Service) transformTurnPrompt(ctx context.Context, sessionID, engine, prompt string, skip bool) (string, bool, error) {
	if s == nil || skip {
		return prompt, false, nil
	}
	s.queue.queueMu.Lock()
	fn := s.queue.beforeSend
	s.queue.queueMu.Unlock()
	if fn == nil {
		return prompt, false, nil
	}
	return fn(ctx, sessionID, engine, prompt, skip)
}

// promptTranslation is a message being translated. That takes seconds, so the
// agent starts meanwhile and only sending waits for it. nil is a message that
// goes out as written.
type promptTranslation struct {
	cancel context.CancelFunc
	done   chan struct{}

	engine, prompt string

	sent        string
	transformed bool
	err         error
	took        time.Duration
}

func (s *Service) startPromptTranslation(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) *promptTranslation {
	if opts.Translation != agentproto.TranslationOnStart || strings.TrimSpace(prompt) == "" {
		return nil
	}
	if t := s.queue.translating.take(sessionID); t != nil {
		if t.engine == opts.Engine && t.prompt == prompt {
			context.AfterFunc(ctx, t.cancel)
			return t
		}
		t.stop()
	}
	ctx, cancel := context.WithCancel(ctx)
	t := &promptTranslation{cancel: cancel, done: make(chan struct{}), engine: opts.Engine, prompt: prompt}
	started := time.Now()
	go func() {
		defer close(t.done)
		t.sent, t.transformed, t.err = s.transformTurnPrompt(ctx, sessionID, opts.Engine, prompt, false)
		t.took = time.Since(started)
	}()
	return t
}

// translationsAhead has the messages that are translated while something else
// has to be ready before their turn starts, by session.
type translationsAhead struct {
	mu        sync.Mutex
	bySession map[string]*promptTranslation
}

func (a *translationsAhead) put(sessionID string, t *promptTranslation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.bySession == nil {
		a.bySession = make(map[string]*promptTranslation)
	}
	a.bySession[sessionID] = t
}

func (a *translationsAhead) take(sessionID string) *promptTranslation {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.bySession[sessionID]
	delete(a.bySession, sessionID)
	return t
}

// translateAhead starts to translate a message whose turn cannot start yet.
// startPromptTranslation goes on with it. A message that has to wait longer
// leaves it: the translator remembers what it finished.
func (s *Service) translateAhead(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) {
	if t := s.startPromptTranslation(context.WithoutCancel(ctx), sessionID, prompt, opts); t != nil {
		s.queue.translating.put(sessionID, t)
	}
}

// apply waits for the translation and puts it in place of the message. An
// error means that the message must not be sent. It may be called again.
func (t *promptTranslation) apply(prompt *string, opts *agentproto.TurnOptions) error {
	if t == nil {
		return nil
	}
	<-t.done
	if t.err != nil || !t.transformed {
		return t.err
	}
	if strings.TrimSpace(opts.TitleSeed) == "" {
		opts.TitleSeed = *prompt // the title is in the user's own words
	}
	*prompt = t.sent
	return nil
}

// stop ends a translation that nobody waits for any more.
func (t *promptTranslation) stop() {
	if t != nil {
		t.cancel()
	}
}

// translateBeforeOpening reports whether the message has to be ready before the
// agent starts: a handover to another agent counts its length, and opening a
// side chat uses up its one chance to branch from the parent.
func (s *Service) translateBeforeOpening(sess agentproto.Session, decision TransitionDecision) bool {
	if sess.IsSideChat() || sess.PendingHandoff != nil {
		return true
	}
	return decision.Kind == TransitionCreateWithHandoff && sess.HasConversationHistory() && !s.sessionHasDeferredNativeFork(sess)
}

// turnStartTimes says where the time before a turn went.
type turnStartTimes struct {
	began  time.Time
	open   time.Duration // getting the agent ready
	waited time.Duration // for the translation, after the agent was ready
	files  time.Duration // recording the worktree
	send   time.Duration // until the agent took the message; Codex opens its thread here
	reused bool
}

func (s *Service) diagTurnStart(sessionID, turnID string, t turnStartTimes, translation *promptTranslation) {
	fields := map[string]any{
		"session_id": sessionID, "turn_id": turnID, "agent_reused": t.reused,
		"open_ms": t.open.Milliseconds(), "files_ms": t.files.Milliseconds(),
		"send_ms": t.send.Milliseconds(), "total_ms": time.Since(t.began).Milliseconds(),
	}
	if translation != nil {
		fields["translate_ms"], fields["translate_wait_ms"] = translation.took.Milliseconds(), t.waited.Milliseconds()
	}
	s.diagEvent("agent", "turn.start_timing", fields)
}
