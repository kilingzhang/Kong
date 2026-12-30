//go:build !ios && !android

package antigravity

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"strings"
	"time"
)

type agyDetachedLogTailState struct {
	ref            *agyDetachedToolRef
	sessionID      string
	threadID       string
	turnID         string
	toolCallID     string
	dbPath         string
	preStepIdx     int64
	interval       time.Duration
	logPath        string
	offset         int64
	initializedLog bool
}

func (d *Driver) startAntigravityDetachedLogTailer(ref *agyDetachedToolRef) {
	if ref == nil || ref.toolCallID == "" {
		return
	}
	if ref.isDaemon && ref.dbPath == "" {
		return
	}
	interval := agyDetachedLogTailInterval
	if interval <= 0 {
		return
	}
	tailCtx, cancel := context.WithCancel(context.Background())
	d.agy.rt.mu.Lock()
	byTool := d.agy.rt.detachedTools[ref.threadID]
	if byTool == nil || byTool[ref.toolCallID] != ref {
		d.agy.rt.mu.Unlock()
		cancel()
		return
	}
	ref.tailCancel = cancel
	st := &agyDetachedLogTailState{
		ref:        ref,
		sessionID:  ref.sessionID,
		threadID:   ref.threadID,
		turnID:     ref.turnID,
		toolCallID: ref.toolCallID,
		dbPath:     ref.dbPath,
		preStepIdx: ref.preStepIdx,
		interval:   interval,
	}
	d.agy.rt.mu.Unlock()

	go func() {
		defer cancel()
		keepGoing, currentInterval := d.pollAntigravityDetachedLogOnce(st)
		if !keepGoing {
			return
		}
		ticker := time.NewTicker(currentInterval)
		defer ticker.Stop()
		for {
			select {
			case <-tailCtx.Done():
				return
			case <-ticker.C:
				ok, nextInterval := d.pollAntigravityDetachedLogOnce(st)
				if !ok {
					return
				}
				if nextInterval != currentInterval {
					currentInterval = nextInterval
					ticker.Reset(currentInterval)
				}
			}
		}
	}()
}

func (d *Driver) readAntigravityDetachedLogChunk(st *agyDetachedLogTailState) (readNewBytes, keepGoing bool) {
	const maxChunkBytes = 32 * 1024
	if st.dbPath == "" {
		return false, true
	}
	if st.logPath == "" {
		if logs, err := inspectAntigravityBackgroundTaskLogsFn(st.dbPath, st.preStepIdx); err == nil {
			st.logPath = logs[st.toolCallID]
		}
	}
	if st.logPath == "" {
		return false, true
	}
	fi, err := os.Stat(st.logPath)
	if err != nil {
		return false, true
	}
	size := fi.Size()
	modTime := fi.ModTime()
	if size < st.offset {
		st.offset = 0
	}
	if !st.initializedLog && size == 0 {
		st.initializedLog = true
	}
	if size <= st.offset {
		return false, true
	}
	f, err := os.Open(st.logPath)
	if err != nil {
		return false, true
	}
	isInitialRead := !st.initializedLog
	st.initializedLog = true
	toRead := size - st.offset
	if toRead > maxChunkBytes {
		// Skip ahead if a burst wrote far more than one chunk so we stay near the live tail.
		st.offset = size - maxChunkBytes
		toRead = maxChunkBytes
	}
	buf := make([]byte, toRead)
	n, rErr := f.ReadAt(buf, st.offset)
	_ = f.Close()
	if n <= 0 && rErr != nil {
		return false, true
	}
	st.offset += int64(n)
	if n <= 0 {
		return false, true
	}

	now := time.Now()
	// On the initial read of a pre-existing task log, seed lastOutputAt from
	// the file's real ModTime instead of resetting the stall clock to now.
	outputAt := now
	if isInitialRead && !modTime.IsZero() && modTime.Before(now) {
		outputAt = modTime
	} else {
		readNewBytes = true
	}
	delta := sanitizeAntigravityTaskLogDelta(buf[:n])
	clearedStall := false
	st.ref.emitMu.Lock()
	if st.ref.settled {
		st.ref.emitMu.Unlock()
		return false, false
	}
	d.agy.rt.mu.Lock()
	if d.agy.rt.detachedTools[st.threadID] == nil || d.agy.rt.detachedTools[st.threadID][st.toolCallID] != st.ref {
		d.agy.rt.mu.Unlock()
		st.ref.emitMu.Unlock()
		return false, false
	}
	if isInitialRead {
		if !st.ref.startedAt.IsZero() && outputAt.Before(st.ref.startedAt) {
			outputAt = st.ref.startedAt
		}
		st.ref.lastOutputAt = outputAt
	} else {
		st.ref.lastOutputAt = now
		if st.ref.stalledSinceMs != 0 || st.ref.stallState != nil {
			st.ref.stalledSinceMs = 0
			st.ref.stallState = nil
			clearedStall = true
		}
	}
	if delta != "" {
		st.ref.item.Output = agentsvc.TruncateHeadTailUTF8Bytes(st.ref.item.Output+delta, agentsvc.MaxItemOutputBytes)
	}
	d.agy.rt.mu.Unlock()
	if delta != "" {
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:      "command_output_delta",
			SessionID: st.sessionID,
			ThreadID:  st.threadID,
			TurnID:    st.turnID,
			ItemID:    st.toolCallID,
			Delta:     delta,
		})
	}
	st.ref.emitMu.Unlock()
	if clearedStall {
		d.svc.NotifyIndexChanged(d.svc.Store().BumpRuntimeRevisionSnapshot())
	}
	return readNewBytes, true
}

func (d *Driver) pollAntigravityDetachedLogOnce(st *agyDetachedLogTailState) (bool, time.Duration) {
	wantInterval := st.interval
	d.agy.rt.mu.Lock()
	stillActive := d.agy.rt.detachedTools[st.threadID] != nil && d.agy.rt.detachedTools[st.threadID][st.toolCallID] == st.ref
	isDaemon := false
	if stillActive {
		isDaemon = st.ref.isDaemon
	}
	d.agy.rt.mu.Unlock()
	if !stillActive {
		return false, wantInterval
	}

	readNewBytes, keepGoing := d.readAntigravityDetachedLogChunk(st)
	if !keepGoing {
		return false, wantInterval
	}
	if !readNewBytes && st.dbPath != "" {
		if stepStatus, settled := inspectAntigravityToolStepStatusFn(st.dbPath, st.preStepIdx, st.toolCallID, !isDaemon); settled {
			d.settleAntigravityDetachedToolFromDB(st.ref, stepStatus)
			return false, wantInterval
		}
	}
	if isDaemon {
		return true, wantInterval
	}

	now := time.Now()
	var startedAt, lastOutputAt, extendedUntil time.Time
	var wasStalled bool
	var prevStall *agentproto.SessionStallState
	var cmdTitle string
	d.agy.rt.mu.Lock()
	if d.agy.rt.detachedTools[st.threadID] == nil || d.agy.rt.detachedTools[st.threadID][st.toolCallID] != st.ref {
		d.agy.rt.mu.Unlock()
		return false, wantInterval
	}
	if st.ref.isDaemon {
		d.agy.rt.mu.Unlock()
		return true, wantInterval
	}
	if st.ref.startedAt.IsZero() {
		st.ref.startedAt = now
	}
	if st.ref.lastOutputAt.IsZero() {
		st.ref.lastOutputAt = now
	}
	startedAt = st.ref.startedAt
	lastOutputAt = st.ref.lastOutputAt
	extendedUntil = st.ref.extendedUntil
	wasStalled = st.ref.stalledSinceMs != 0
	prevStall = agentproto.CloneSessionStallState(st.ref.stallState)
	cmdTitle = strings.TrimSpace(agentsvc.FirstNonEmptyString(st.ref.item.Command, st.ref.item.Text))
	d.agy.rt.mu.Unlock()

	return d.evaluateAntigravityDetachedLogStall(agyDetachedLogStallInput{
		st:            st,
		now:           now,
		startedAt:     startedAt,
		lastOutputAt:  lastOutputAt,
		extendedUntil: extendedUntil,
		wasStalled:    wasStalled,
		prevStall:     prevStall,
		cmdTitle:      cmdTitle,
		readNewBytes:  readNewBytes,
	})
}

type agyDetachedLogStallInput struct {
	st            *agyDetachedLogTailState
	now           time.Time
	startedAt     time.Time
	lastOutputAt  time.Time
	extendedUntil time.Time
	wasStalled    bool
	prevStall     *agentproto.SessionStallState
	cmdTitle      string
	readNewBytes  bool
}

func (d *Driver) evaluateAntigravityDetachedLogStall(in agyDetachedLogStallInput) (bool, time.Duration) {
	st, now, startedAt, lastOutputAt, extendedUntil := in.st, in.now, in.startedAt, in.lastOutputAt, in.extendedUntil
	wasStalled, prevStall, cmdTitle, readNewBytes := in.wasStalled, in.prevStall, in.cmdTitle, in.readNewBytes
	wantInterval := st.interval
	var hardStopAt time.Time
	if maxDur := d.detachedRunLimit(st.sessionID); maxDur > 0 {
		hardStopAt = agentsvc.StallStopAt(startedAt.Add(maxDur), extendedUntil, maxDur)
	}
	if !hardStopAt.IsZero() && !now.Before(hardStopAt) {
		d.timeoutAntigravityDetachedTool(st.ref, fmt.Sprintf("Background command timed out after %v.", hardStopAt.Sub(startedAt).Round(time.Second)))
		return false, wantInterval
	}
	if !extendedUntil.IsZero() && now.Before(extendedUntil) {
		if wasStalled || prevStall != nil {
			cleared := false
			d.agy.rt.mu.Lock()
			if d.agy.rt.detachedTools[st.threadID] != nil && d.agy.rt.detachedTools[st.threadID][st.toolCallID] == st.ref &&
				(st.ref.stalledSinceMs != 0 || st.ref.stallState != nil) {
				st.ref.stalledSinceMs = 0
				st.ref.stallState = nil
				cleared = true
			}
			d.agy.rt.mu.Unlock()
			if cleared {
				d.svc.NotifyIndexChanged(d.svc.Store().BumpRuntimeRevisionSnapshot())
			}
		}
		return true, wantInterval
	}

	act, actOK := d.svc.SessionResourceActivity(st.sessionID)
	warnAfter, stallTimeout, stallKind := d.detachedStallPolicy(st.sessionID, act, actOK)
	silentFor := now.Sub(lastOutputAt)

	var timeoutAt time.Time
	if stallTimeout > 0 {
		timeoutAt = agentsvc.StallStopAt(lastOutputAt.Add(stallTimeout), extendedUntil, stallTimeout)
	}
	if !timeoutAt.IsZero() && !now.Before(timeoutAt) {
		reason := agentsvc.FormatDetachedStallTimeoutReason(agentsvc.BuildSessionStallState(stallKind, lastOutputAt, now, timeoutAt, cmdTitle, act, actOK), timeoutAt.Sub(lastOutputAt))
		d.svc.EmitSchedulerEventWithID(st.sessionID, agentsvc.NewEntityID("stall"), agentproto.SchedulerEventMeta{
			Module:       "turn_stall",
			EventKind:    "stall_timeout",
			TargetTurnID: st.turnID,
			ReasonCode:   stallKind,
			Title:        "Auto-stopped stalled background task",
			Detail:       reason,
			CreatedAtMs:  now.UnixMilli(),
		})
		d.timeoutAntigravityDetachedTool(st.ref, reason)
		return false, wantInterval
	}

	if warnAfter > 0 && silentFor >= warnAfter && !readNewBytes {
		nextStall := agentsvc.BuildSessionStallState(stallKind, lastOutputAt, now, timeoutAt, cmdTitle, act, actOK)
		nextStall.ItemID = st.toolCallID
		changed := false
		d.agy.rt.mu.Lock()
		if d.agy.rt.detachedTools[st.threadID] != nil && d.agy.rt.detachedTools[st.threadID][st.toolCallID] == st.ref && !st.ref.isDaemon {
			if st.ref.stalledSinceMs == 0 {
				st.ref.stalledSinceMs = lastOutputAt.UnixMilli()
				changed = true
			}
			if !agentsvc.EqualSessionStallState(st.ref.stallState, nextStall) {
				st.ref.stallState = nextStall
				changed = true
			}
		}
		d.agy.rt.mu.Unlock()
		if changed {
			d.svc.NotifyIndexChanged(d.svc.Store().BumpRuntimeRevisionSnapshot())
		}
		if backoff := agyDetachedLogTailBackoffInterval; backoff > st.interval {
			wantInterval = backoff
		}
	}
	if !timeoutAt.IsZero() {
		if rem := timeoutAt.Sub(now); rem > 0 && rem < wantInterval {
			wantInterval = max(rem, 10*time.Millisecond)
		}
	}
	if !hardStopAt.IsZero() {
		if rem := hardStopAt.Sub(now); rem > 0 && rem < wantInterval {
			wantInterval = max(rem, 10*time.Millisecond)
		}
	}
	return true, wantInterval
}

func (d *Driver) settleAntigravityDetachedToolFromDB(ref *agyDetachedToolRef, status string) {
	if ref == nil {
		return
	}
	d.agy.rt.mu.Lock()
	byTool := d.agy.rt.detachedTools[ref.threadID]
	if byTool == nil || byTool[ref.toolCallID] != ref {
		d.agy.rt.mu.Unlock()
		return
	}
	prev := agentsvc.CloneTurnItem(ref.item)
	merged := agentsvc.CloneTurnItem(ref.item)
	sessionID := ref.sessionID
	threadID := ref.threadID
	turnID := ref.turnID
	dbPath := ref.dbPath
	preStepIdx := ref.preStepIdx
	toolCallID := ref.toolCallID
	isDaemon := ref.isDaemon
	d.agy.rt.mu.Unlock()

	nowMs := time.Now().UnixMilli()
	merged.Status = status
	if merged.CompletedAtMs <= 0 {
		merged.CompletedAtMs = nowMs
	}
	if merged.DurationMs <= 0 {
		merged.DurationMs = d.svc.TakeThoughtDurationMs(sessionID, turnID, merged.ID)
		if merged.DurationMs <= 0 && merged.StartedAtMs > 0 && nowMs > merged.StartedAtMs {
			merged.DurationMs = nowMs - merged.StartedAtMs
		}
	}
	d.commitAntigravityDetachedUpdate(agyDetachedUpdateCommitArgs{
		threadID:   threadID,
		sessionID:  sessionID,
		turnID:     turnID,
		dbPath:     dbPath,
		preStepIdx: preStepIdx,
		toolCallID: toolCallID,
		ref:        ref,
		prev:       prev,
		merged:     merged,
		settled:    true,
		isDaemon:   isDaemon,
	})
	d.emitAntigravityDetachedToolEvents(ref, sessionID, threadID, turnID, prev, merged, true)
}

// sanitizeAntigravityTaskLogDelta normalizes raw PTY task logs into clean UTF-8 lines,
// stripping ANSI CSI/OSC escape sequences and spinner-only carriage-return frames.
func sanitizeAntigravityTaskLogDelta(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var cleaned strings.Builder
	cleaned.Grow(len(raw))
	for i := 0; i < len(raw); {
		b := raw[i]
		if b == 0x1b && i+1 < len(raw) {
			next := raw[i+1]
			if next == '[' {
				i += 2
				for i < len(raw) && !(raw[i] >= 0x40 && raw[i] <= 0x7e) {
					i++
				}
				if i < len(raw) {
					i++
				}
				continue
			}
			if next == ']' {
				i += 2
				for i < len(raw) {
					if raw[i] == 0x07 {
						i++
						break
					}
					if raw[i] == 0x1b && i+1 < len(raw) && raw[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				continue
			}
		}
		if b == '\r' {
			if i+1 < len(raw) && raw[i+1] == '\n' {
				cleaned.WriteByte('\n')
				i += 2
				continue
			}
			cleaned.WriteByte('\n')
			i++
			continue
		}
		cleaned.WriteByte(b)
		i++
	}
	s := strings.ToValidUTF8(cleaned.String(), "")
	lines := strings.Split(s, "\n")
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if isSpinnerOnlyLine(trimmed) {
			continue
		}
		kept = append(kept, line)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\n") + "\n"
}
