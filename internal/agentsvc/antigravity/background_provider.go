//go:build !ios && !android

package antigravity

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"runtime"
	"time"
)

func (d *Driver) HasBackgroundWorkForSession(sessionID string, now time.Time) bool {
	if d == nil {
		return false
	}
	return d.hasAntigravityBackgroundWorkForSession(sessionID, now)
}

func (d *Driver) BackgroundStateForSession(sessionID string, now time.Time) agentsvc.SessionBackgroundSnapshot {
	if d == nil || sessionID == "" {
		return agentsvc.SessionBackgroundSnapshot{}
	}
	var st agentsvc.SessionBackgroundSnapshot
	var check *agyPendingWakeupCheck
	var earliest *agyDetachedToolRef
	expired := false
	d.agy.rt.mu.Lock()
	if d.hasAnyAntigravityClientLocked() {
		for _, byTool := range d.agy.rt.detachedTools {
			for _, ref := range byTool {
				if ref == nil || ref.isDaemon || ref.sessionID != sessionID {
					continue
				}
				st.Count++
				if ref.stalledSinceMs > 0 && (st.StalledSinceMs == 0 || ref.stalledSinceMs < st.StalledSinceMs) {
					st.StalledSinceMs = ref.stalledSinceMs
				}
				st.Stall = agentsvc.PickEarlierSessionStall(st.Stall, ref.stallState)
				earliest = earlierAntigravityDetachedTool(earliest, ref)
			}
		}
		for tid, meta := range d.agy.rt.loadedSessions {
			if meta.heldPromptSessionID == sessionID {
				st.WakeupPending = true
			}
			if meta.pendingWakeupSessionID != sessionID {
				continue
			}
			if now.Before(meta.pendingWakeupUntil) {
				st.WakeupPending = true
			} else if meta.pendingWakeupDBPath != "" && (meta.pendingWakeupMaxUntil.IsZero() || now.Before(meta.pendingWakeupMaxUntil)) {
				check = &agyPendingWakeupCheck{
					threadID: tid, sessionID: sessionID,
					dbPath: meta.pendingWakeupDBPath, stepIdx: meta.pendingWakeupStepIdx,
				}
			} else {
				expired = true
				meta.clearPendingWakeup()
				d.agy.rt.loadedSessions[tid] = meta
			}
		}
	}
	if expired {
		d.agy.rt.wakeupFlushPending++
	}
	d.agy.rt.mu.Unlock()
	if expired {
		d.finishExpiredAntigravityWakeups([]string{sessionID})
	}
	if check != nil {
		d.reconcileAntigravityPendingWakeups(now, []agyPendingWakeupCheck{*check}, func(string) {
			st.WakeupPending = true
		})
	}
	st.ItemID = detachedToolRevealItemID(st.Stall, earliest)
	return st
}

// earlierAntigravityDetachedTool keeps the detached tool that started first so
// a session with several background tools reveals a stable step.
func earlierAntigravityDetachedTool(cur, ref *agyDetachedToolRef) *agyDetachedToolRef {
	if cur == nil || ref.startedAt.Before(cur.startedAt) ||
		(ref.startedAt.Equal(cur.startedAt) && ref.toolCallID < cur.toolCallID) {
		return ref
	}
	return cur
}

// detachedToolRevealItemID names the step the background banner reveals: the
// stalled tool while a stall is active, otherwise the one that started first.
func detachedToolRevealItemID(stall *agentproto.SessionStallState, earliest *agyDetachedToolRef) string {
	if stall != nil && stall.ItemID != "" {
		return stall.ItemID
	}
	if earliest == nil {
		return ""
	}
	return earliest.toolCallID
}

func (d *Driver) BackgroundStatesBySession() map[string]agentsvc.SessionBackgroundSnapshot {
	if d == nil {
		return nil
	}
	now := time.Now()
	var states map[string]agentsvc.SessionBackgroundSnapshot
	var earliest map[string]*agyDetachedToolRef
	var checks []agyPendingWakeupCheck
	var expired []string
	d.agy.rt.mu.Lock()
	if d.hasAnyAntigravityClientLocked() {
		for _, byTool := range d.agy.rt.detachedTools {
			for _, ref := range byTool {
				if ref == nil || ref.isDaemon || ref.sessionID == "" {
					continue
				}
				if states == nil {
					states = make(map[string]agentsvc.SessionBackgroundSnapshot, len(d.agy.rt.detachedTools))
				}
				cur := states[ref.sessionID]
				cur.Count++
				if ref.stalledSinceMs > 0 && (cur.StalledSinceMs == 0 || ref.stalledSinceMs < cur.StalledSinceMs) {
					cur.StalledSinceMs = ref.stalledSinceMs
				}
				cur.Stall = agentsvc.PickEarlierSessionStall(cur.Stall, ref.stallState)
				if earliest == nil {
					earliest = make(map[string]*agyDetachedToolRef, len(d.agy.rt.detachedTools))
				}
				earliest[ref.sessionID] = earlierAntigravityDetachedTool(earliest[ref.sessionID], ref)
				cur.ItemID = detachedToolRevealItemID(cur.Stall, earliest[ref.sessionID])
				states[ref.sessionID] = cur
			}
		}
		for tid, meta := range d.agy.rt.loadedSessions {
			if meta.heldPromptSessionID != "" {
				if states == nil {
					states = make(map[string]agentsvc.SessionBackgroundSnapshot, 1)
				}
				cur := states[meta.heldPromptSessionID]
				cur.WakeupPending = true
				states[meta.heldPromptSessionID] = cur
			}
			sid := meta.pendingWakeupSessionID
			if sid == "" {
				continue
			}
			if now.Before(meta.pendingWakeupUntil) {
				if states == nil {
					states = make(map[string]agentsvc.SessionBackgroundSnapshot, 1)
				}
				cur := states[sid]
				cur.WakeupPending = true
				states[sid] = cur
			} else if meta.pendingWakeupDBPath != "" && (meta.pendingWakeupMaxUntil.IsZero() || now.Before(meta.pendingWakeupMaxUntil)) {
				checks = append(checks, agyPendingWakeupCheck{
					threadID: tid, sessionID: sid,
					dbPath: meta.pendingWakeupDBPath, stepIdx: meta.pendingWakeupStepIdx,
				})
			} else {
				expired = append(expired, sid)
				meta.clearPendingWakeup()
				d.agy.rt.loadedSessions[tid] = meta
			}
		}
	}
	if len(expired) > 0 {
		d.agy.rt.wakeupFlushPending++
	}
	d.agy.rt.mu.Unlock()
	d.finishExpiredAntigravityWakeups(expired)
	if len(checks) > 0 {
		d.reconcileAntigravityPendingWakeups(now, checks, func(sid string) {
			if states == nil {
				states = make(map[string]agentsvc.SessionBackgroundSnapshot, 1)
			}
			cur := states[sid]
			cur.WakeupPending = true
			states[sid] = cur
		})
	}
	return states
}

func (d *Driver) ActiveSessions(now time.Time) []string {
	if d == nil {
		return nil
	}
	var checks []agyPendingWakeupCheck
	var expired []string
	var seen map[string]struct{}
	addSession := func(sid string) {
		if sid == "" {
			return
		}
		if seen == nil {
			seen = make(map[string]struct{}, 2)
		}
		seen[sid] = struct{}{}
	}
	d.agy.rt.mu.Lock()
	if d.hasAnyAntigravityClientLocked() && (len(d.agy.rt.activeTurns) > 0 || len(d.agy.rt.detachedTools) > 0 || len(d.agy.rt.loadedSessions) > 0) {
		for _, ts := range d.agy.rt.activeTurns {
			if ts != nil {
				addSession(ts.sessionID)
			}
		}
		for _, byTool := range d.agy.rt.detachedTools {
			for _, ref := range byTool {
				if ref != nil && !ref.isDaemon {
					addSession(ref.sessionID)
				}
			}
		}
		for tid, meta := range d.agy.rt.loadedSessions {
			if meta.heldPromptSessionID != "" {
				addSession(meta.heldPromptSessionID)
			}
			if meta.pendingWakeupSessionID == "" {
				continue
			}
			if now.Before(meta.pendingWakeupUntil) {
				addSession(meta.pendingWakeupSessionID)
				continue
			}
			if meta.pendingWakeupDBPath != "" && (meta.pendingWakeupMaxUntil.IsZero() || now.Before(meta.pendingWakeupMaxUntil)) {
				checks = append(checks, agyPendingWakeupCheck{
					threadID: tid, sessionID: meta.pendingWakeupSessionID,
					dbPath: meta.pendingWakeupDBPath, stepIdx: meta.pendingWakeupStepIdx,
				})
			} else {
				expired = append(expired, meta.pendingWakeupSessionID)
				meta.clearPendingWakeup()
				d.agy.rt.loadedSessions[tid] = meta
			}
		}
	}
	if len(expired) > 0 {
		d.agy.rt.wakeupFlushPending++
	}
	d.agy.rt.mu.Unlock()
	d.finishExpiredAntigravityWakeups(expired)
	if len(checks) > 0 {
		d.reconcileAntigravityPendingWakeups(now, checks, addSession)
	}
	for range 200 {
		if len(seen) > 0 {
			break
		}
		d.agy.rt.mu.Lock()
		pending := d.agy.rt.wakeupFlushPending
		d.agy.rt.mu.Unlock()
		if pending == 0 {
			break
		}
		runtime.Gosched()
		time.Sleep(50 * time.Microsecond)
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for sid := range seen {
		out = append(out, sid)
	}
	return out
}

func (d *Driver) EnsurePendingWakeupQueueWatcher(sessionID string) {
	if d == nil {
		return
	}
	d.ensureAntigravityPendingWakeupQueueWatcher(sessionID)
}

func (d *Driver) OverlayDetachedToolOutputs(threadID string, turns []agentproto.HydrateTurn) {
	if d == nil {
		return
	}
	d.overlayAntigravityDetachedToolOutputs(threadID, turns)
}

func (d *Driver) HealHydratedTokenUsage(sess agentproto.Session, turns []agentproto.HydrateTurn) {
	if d == nil || d.svc == nil {
		return
	}
	agyTID := sess.NativeThreadIDForEngine(agentproto.EngineAntigravity)
	if agyTID == "" {
		return
	}
	cur := d.svc.TokenUsageForSession(sess.ID)
	healed := d.healAntigravityHydratedTokenUsage(sess, agyTID, cur)
	if healed != nil && cur == nil {
		d.svc.SetSessionTokenUsage(sess.ID, *agentsvc.CloneTokenUsage(healed))
	}
}

func (d *Driver) OnThreadRewound(oldThreadID string) {
	if d == nil || oldThreadID == "" {
		return
	}
	var cancels []context.CancelFunc
	d.agy.rt.mu.Lock()
	curClient := d.antigravityClientForThreadLocked(oldThreadID)
	delete(d.agy.rt.loadedSessions, oldThreadID)
	for _, ref := range d.agy.rt.detachedTools[oldThreadID] {
		if ref != nil && ref.tailCancel != nil {
			cancels = append(cancels, ref.tailCancel)
		}
	}
	delete(d.agy.rt.detachedTools, oldThreadID)
	d.agy.rt.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if curClient != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = curClient.SessionClose(closeCtx, oldThreadID)
		cancel()
	}
}

func (d *Driver) IsThreadLoaded(threadID string) bool {
	if d == nil || threadID == "" {
		return false
	}
	d.agy.rt.mu.Lock()
	_, ok := d.agy.rt.loadedSessions[threadID]
	d.agy.rt.mu.Unlock()
	return ok
}
