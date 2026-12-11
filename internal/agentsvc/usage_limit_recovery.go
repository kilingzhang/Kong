//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"math/rand/v2"
	"strings"
	"sync"
	"time"
)

const (
	maxUsageLimitRecoveryAttempts = 5
	usageLimitResolveTimeout      = 5 * time.Second
)

// ClassifyErrorClass classifies a terminal turn error into a durable error class.
func ClassifyErrorClass(errText string) string {
	isRL, isTrans := classifyFaultError(errText)
	if isRL {
		return "usage_limit"
	}
	if isTrans {
		return "transient"
	}
	return ""
}

// ResolveUsageLimitResetAt resolves the earliest known future RFC3339 reset time
// for engine/instanceID/model from cached provider limit snapshots, performing a
// single bounded live refresh when no future reset timestamp is cached yet.
func (s *Service) ResolveUsageLimitResetAt(ctx context.Context, engine, instanceID, model string) string {
	if s == nil {
		return ""
	}
	driver := usageLimitProviderID(engine)
	if driver == "" {
		return ""
	}
	now := s.currentTime()
	if resetAt := resolveUsageLimitResetAtFromAccounts(s.collectUsageLimitAccounts(ctx, driver, false), driver, instanceID, model, now); resetAt != "" {
		return resetAt
	}
	if ctx == nil {
		ctx = context.Background()
	}
	refreshCtx, cancel := context.WithTimeout(ctx, usageLimitResolveTimeout)
	defer cancel()
	return resolveUsageLimitResetAtFromAccounts(s.collectUsageLimitAccounts(refreshCtx, driver, true), driver, instanceID, model, s.currentTime())
}

func usageLimitProviderID(engine string) kongproto.ProviderKind {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case agentproto.EngineClaude:
		return kongproto.ProviderClaude
	case agentproto.EngineCodex:
		return kongproto.ProviderCodex
	default:
		return ""
	}
}

func (s *Service) collectUsageLimitAccounts(ctx context.Context, driver kongproto.ProviderKind, refresh bool) []kongproto.ProviderAccountLimits {
	var accounts []kongproto.ProviderAccountLimits
	if refresh {
		accounts = append(accounts, s.ProbeDriverUsageLimits(ctx, true)...)
		if driver == kongproto.ProviderCodex {
			accounts = append(accounts, s.UsageLimits(ctx, true))
		}
		return accounts
	}
	accounts = append(accounts, s.CachedDriverUsageLimits()...)
	if driver == kongproto.ProviderCodex {
		accounts = append(accounts, s.UsageLimits(ctx, false))
	}
	return accounts
}

func resolveUsageLimitResetAtFromAccounts(
	accounts []kongproto.ProviderAccountLimits,
	driver kongproto.ProviderKind,
	instanceID string,
	model string,
	now time.Time,
) string {
	instSlug := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(instanceID)), string(driver)+":")
	var allDriver []kongproto.ProviderAccountLimits
	var matched []kongproto.ProviderAccountLimits
	for _, acc := range accounts {
		if acc.Driver != driver {
			continue
		}
		allDriver = append(allDriver, acc)
		if instSlug != "" && usageLimitAccountMatchesInstance(acc, driver, instSlug) {
			matched = append(matched, acc)
		}
	}
	pool := allDriver
	if len(matched) > 0 {
		pool = matched
	}
	if len(pool) == 0 {
		return ""
	}
	if raw := kongproto.HubPoolResetAt(pool, model, now); raw != "" {
		if ts, err := time.Parse(time.RFC3339, raw); err == nil && ts.After(now) {
			return ts.UTC().Format(time.RFC3339)
		}
	}
	var earliest time.Time
	for _, acc := range pool {
		for _, w := range acc.Windows {
			if !usageWindowExhausted(acc, w) {
				continue
			}
			ts, err := time.Parse(time.RFC3339, strings.TrimSpace(w.ResetsAt))
			if err != nil || !ts.After(now) {
				continue
			}
			if earliest.IsZero() || ts.Before(earliest) {
				earliest = ts
			}
		}
	}
	if earliest.IsZero() {
		return ""
	}
	return earliest.UTC().Format(time.RFC3339)
}

// usageWindowExhausted reports whether a quota window can explain a
// usage-limit error. Rounded spend can read 0% before its cap is hit, so a
// reported spend cap counts only when the server says it is reached.
func usageWindowExhausted(acc kongproto.ProviderAccountLimits, w kongproto.LimitWindow) bool {
	if reached, known := w.Spend.SpendCapReached(); known {
		return reached
	}
	return w.UsedPercent >= 99 || strings.TrimSpace(acc.UnavailableReason) != ""
}

func usageLimitAccountMatchesInstance(acc kongproto.ProviderAccountLimits, driver kongproto.ProviderKind, instSlug string) bool {
	prefixed := string(driver) + ":" + instSlug
	return strings.EqualFold(strings.TrimSpace(acc.AccountKey), instSlug) ||
		strings.EqualFold(strings.TrimSpace(acc.AccountKey), prefixed) ||
		strings.EqualFold(strings.TrimSpace(acc.SourceID), instSlug) ||
		strings.EqualFold(strings.TrimSpace(acc.HubAccountID), instSlug) ||
		strings.EqualFold(strings.TrimSpace(acc.SourceLabel), instSlug)
}

type usageLimitRecoveryWorker struct {
	svc      *Service
	mu       sync.Mutex
	closed   bool
	nextGen  uint64
	timers   map[string]*time.Timer
	gens     map[string]uint64
	jitterFn func() time.Duration
}

func newUsageLimitRecoveryWorker(svc *Service) *usageLimitRecoveryWorker {
	return &usageLimitRecoveryWorker{
		svc:    svc,
		timers: make(map[string]*time.Timer),
		gens:   make(map[string]uint64),
		jitterFn: func() time.Duration {
			return time.Second + time.Duration(rand.IntN(2000))*time.Millisecond
		},
	}
}

func (w *usageLimitRecoveryWorker) stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.closed = true
	for id, t := range w.timers {
		if t != nil {
			t.Stop()
		}
		delete(w.timers, id)
	}
	clear(w.gens)
	w.mu.Unlock()
}

func (w *usageLimitRecoveryWorker) cancelTimer(sessionID string) {
	if w == nil || sessionID == "" {
		return
	}
	w.mu.Lock()
	if t := w.timers[sessionID]; t != nil {
		t.Stop()
	}
	delete(w.timers, sessionID)
	delete(w.gens, sessionID)
	w.mu.Unlock()
}

func eligibleForUsageLimitRecovery(sess agentproto.Session) bool {
	if sess.ArchivedAt != nil || sess.SettledAt != nil || sess.IsHiddenChild() || sess.ResourcePaused() {
		return false
	}
	switch sess.EffectiveEngine() {
	case agentproto.EngineClaude, agentproto.EngineCodex:
		return true
	default:
		return false
	}
}

func (w *usageLimitRecoveryWorker) arm(sessionID, errMsg, resetAt string) {
	if w == nil || w.svc == nil || sessionID == "" {
		return
	}
	sess, _, ok := w.svc.store.FindSession(sessionID)
	if !ok || !eligibleForUsageLimitRecovery(sess) || sess.Status != "error" {
		return
	}
	resetTS, err := time.Parse(time.RFC3339, strings.TrimSpace(resetAt))
	now := w.svc.currentTime()
	if err != nil || !resetTS.After(now) {
		return
	}
	prevAttempt := 0
	if sess.UsageLimitRecovery != nil {
		prevAttempt = sess.UsageLimitRecovery.Attempt
	}
	nextAttempt := prevAttempt + 1
	if nextAttempt > maxUsageLimitRecoveryAttempts {
		_, snap, uErr := w.svc.store.UpdateSession(sessionID, func(st *agentproto.Session) {
			st.UsageLimitRecovery = nil
		})
		if uErr == nil {
			w.svc.notifyIndexChanged(w.svc.withPendingCounts(snap))
		}
		return
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if prev := w.timers[sessionID]; prev != nil {
		prev.Stop()
		delete(w.timers, sessionID)
	}
	w.nextGen++
	gen := w.nextGen
	w.gens[sessionID] = gen
	delay := resetTS.Sub(now)
	if w.jitterFn != nil {
		delay += w.jitterFn()
	}
	if delay < time.Millisecond {
		delay = time.Millisecond
	}
	w.timers[sessionID] = time.AfterFunc(delay, func() {
		w.onTimer(sessionID, gen)
	})
	w.mu.Unlock()

	effective := sess.EffectiveUserSelection()
	rec := &agentproto.UsageLimitRecoveryState{
		Engine:             agentproto.EngineForProfile(effective),
		ProviderInstanceID: strings.TrimSpace(effective.ProviderInstanceID),
		Model:              strings.TrimSpace(effective.Model),
		ResetAt:            resetTS.UTC().Format(time.RFC3339),
		Attempt:            nextAttempt,
		ArmedAtMs:          now.UnixMilli(),
		LastError:          agentproto.TruncateWireUTF8Bytes(strings.TrimSpace(errMsg), 512),
		Generation:         gen,
	}
	_, snap, uErr := w.svc.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.UsageLimitRecovery = rec
	})
	if uErr == nil {
		w.svc.notifyIndexChanged(w.svc.withPendingCounts(snap))
	}
}

func (w *usageLimitRecoveryWorker) rearmFromStore() {
	if w == nil || w.svc == nil || w.svc.store == nil {
		return
	}
	now := w.svc.currentTime()
	snap := w.svc.store.Snapshot()
	for _, sess := range snap.Sessions {
		rec := sess.UsageLimitRecovery
		if rec == nil || rec.ResetAt == "" || rec.Attempt > maxUsageLimitRecoveryAttempts {
			continue
		}
		if !eligibleForUsageLimitRecovery(sess) || sess.Status != "error" || sess.LastErrorClass != "usage_limit" {
			continue
		}
		resetTS, err := time.Parse(time.RFC3339, strings.TrimSpace(rec.ResetAt))
		if err != nil {
			continue
		}
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		if prev := w.timers[sess.ID]; prev != nil {
			prev.Stop()
		}
		w.nextGen++
		gen := w.nextGen
		w.gens[sess.ID] = gen
		delay := resetTS.Sub(now)
		if delay < 0 {
			delay = 0
		}
		if w.jitterFn != nil {
			delay += w.jitterFn()
		}
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		sessID := sess.ID
		w.timers[sessID] = time.AfterFunc(delay, func() {
			w.onTimer(sessID, gen)
		})
		w.mu.Unlock()

		_, _, _ = w.svc.store.UpdateSession(sessID, func(st *agentproto.Session) {
			if st.UsageLimitRecovery != nil {
				st.UsageLimitRecovery.Generation = gen
				effective := st.EffectiveUserSelection()
				st.UsageLimitRecovery.Engine = agentproto.EngineForProfile(effective)
				st.UsageLimitRecovery.ProviderInstanceID = strings.TrimSpace(effective.ProviderInstanceID)
				st.UsageLimitRecovery.Model = strings.TrimSpace(effective.Model)
			}
		})
	}
}

func (w *usageLimitRecoveryWorker) onTimer(sessionID string, gen uint64) {
	if w == nil || w.svc == nil {
		return
	}
	w.mu.Lock()
	if w.closed || w.gens[sessionID] != gen {
		w.mu.Unlock()
		return
	}
	delete(w.timers, sessionID)
	delete(w.gens, sessionID)
	w.mu.Unlock()

	sess, _, ok := w.svc.store.FindSession(sessionID)
	if !ok || !eligibleForUsageLimitRecovery(sess) || sess.Status != "error" {
		return
	}
	rec := sess.UsageLimitRecovery
	if rec == nil || rec.Generation != gen || rec.ResetAt == "" {
		return
	}
	if w.svc.hasActiveOrStartingTurn(sessionID) || w.svc.hasBackgroundWorkForSession(sessionID, w.svc.currentTime()) {
		return
	}
	resetTS, err := time.Parse(time.RFC3339, strings.TrimSpace(rec.ResetAt))
	if err != nil {
		return
	}
	now := w.svc.currentTime()
	if remaining := resetTS.Sub(now); remaining > 0 {
		w.mu.Lock()
		if !w.closed && w.gens[sessionID] == 0 {
			w.gens[sessionID] = gen
			if w.jitterFn != nil {
				remaining += w.jitterFn()
			}
			w.timers[sessionID] = time.AfterFunc(remaining, func() {
				w.onTimer(sessionID, gen)
			})
		}
		w.mu.Unlock()
		return
	}

	// Clear timer schedule while retaining Attempt so an immediate repeat rate-limit
	// increments Attempt toward maxUsageLimitRecoveryAttempts; a clean turn completion
	// removes UsageLimitRecovery completely.
	_, snap, uErr := w.svc.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		if st.UsageLimitRecovery != nil {
			st.UsageLimitRecovery.ResetAt = ""
			st.UsageLimitRecovery.Generation = 0
		}
	})
	if uErr == nil {
		w.svc.notifyIndexChanged(w.svc.withPendingCounts(snap))
	}

	ctx := w.svc.SchedulerContext()
	if ctx.Err() != nil {
		return
	}
	opts := agentproto.TurnOptions{
		IsSchedulerTurn: true,
	}
	_, _, _ = w.svc.executeScheduledOrDirectTurn(ctx, sessionID, "Continue", opts)
}

func (s *Service) maybeArmUsageLimitRecovery(sessionID, errMsg, resetAt string) {
	if s == nil || s.sched.usageLimitRecovery == nil || strings.TrimSpace(resetAt) == "" {
		return
	}
	s.sched.usageLimitRecovery.arm(sessionID, errMsg, resetAt)
}

func (s *Service) cancelUsageLimitRecovery(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	if s.sched.usageLimitRecovery != nil {
		s.sched.usageLimitRecovery.cancelTimer(sessionID)
	}
	if sess, _, ok := s.store.FindSessionAny(sessionID); ok && sess.UsageLimitRecovery != nil {
		_, snap, _, err := s.store.UpdateSessionAny(sessionID, true, func(st *agentproto.Session) bool {
			if st.UsageLimitRecovery == nil {
				return false
			}
			st.UsageLimitRecovery = nil
			return true
		})
		if err == nil {
			s.notifyIndexChanged(s.withPendingCounts(snap))
		}
	}
}
