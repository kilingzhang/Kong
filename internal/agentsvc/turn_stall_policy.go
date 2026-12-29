//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"math"
	"strings"
	"time"

	"kong/internal/resourcediag"
)

func buildSessionStallState(
	kind string,
	since, warnedAt, timeoutAt time.Time,
	command string,
	act resourcediag.SessionActivity,
	actOK bool,
) *agentproto.SessionStallState {
	st := &agentproto.SessionStallState{
		Kind:       kind,
		SinceMs:    since.UnixMilli(),
		WarnedAtMs: warnedAt.UnixMilli(),
		Command:    strings.TrimSpace(command),
	}
	if !timeoutAt.IsZero() {
		st.TimeoutAtMs = timeoutAt.UnixMilli()
	}
	if actOK && act.TopProcessPID > 0 {
		st.ProcessName = act.TopProcessName
		st.ProcessPID = act.TopProcessPID
		st.CPUPercent = bucketStallCPU(act.TopProcessCPU)
	}
	return st
}

func bucketStallCPU(cpu float64) float64 {
	if cpu <= 0 {
		return 0
	}
	return math.Round(cpu/5.0) * 5.0
}

func equalSessionStallState(a, b *agentproto.SessionStallState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func pickEarlierSessionStall(a, b *agentproto.SessionStallState) *agentproto.SessionStallState {
	if b == nil {
		return a
	}
	if a == nil {
		return agentproto.CloneSessionStallState(b)
	}
	if b.SinceMs > 0 && (a.SinceMs == 0 || b.SinceMs < a.SinceMs) {
		return agentproto.CloneSessionStallState(b)
	}
	// Work that fell silent at the same instant resolves to one step, so the
	// background banner keeps revealing the same timeline item across checks.
	if b.SinceMs == a.SinceMs && stallNamesEarlierStep(*a, *b) {
		return agentproto.CloneSessionStallState(b)
	}
	return a
}

// stallNamesEarlierStep reports whether b identifies a more stable reveal step
// than a: a named step beats an unnamed one, and the lower ID breaks a tie.
func stallNamesEarlierStep(a, b agentproto.SessionStallState) bool {
	switch {
	case a.ItemID == "" && b.ItemID != "":
		return true
	case a.ItemID != "" && b.ItemID != "":
		return b.ItemID < a.ItemID
	}
	return false
}

const (
	defaultDetachedCommandStallWarnAfter = 10 * time.Minute
	defaultDetachedCommandStallTimeout   = 45 * time.Minute
)

func detachedStallPolicy(act resourcediag.SessionActivity, actOK bool) (warnAfter, stallTimeout time.Duration, kind string) {
	warnAfter = defaultDetachedCommandStallWarnAfter
	stallTimeout = defaultDetachedCommandStallTimeout
	kind = agentproto.StallKindSilentOutput
	if !actOK {
		return warnAfter, stallTimeout, kind
	}
	switch {
	case act.SingleCoreSpinFor >= stallHighConfWarnAfter:
		kind = agentproto.StallKindSingleCoreSpin
	case act.IdleHungFor >= stallHighConfWarnAfter:
		kind = agentproto.StallKindIdleProcess
	default:
		return warnAfter, stallTimeout, kind
	}
	warnAfter = minPositiveDuration(warnAfter, stallHighConfWarnAfter)
	stallTimeout = minPositiveDuration(stallTimeout, stallHighConfTimeout)
	return warnAfter, stallTimeout, kind
}

// StallStopAt is when silent work is stopped: at limit, or later when the user
// chose to keep waiting until waitUntil. A wait always ends in a new warning
// first, which stands for a third of timeout before the stop.
func StallStopAt(limit, waitUntil time.Time, timeout time.Duration) time.Time {
	if waitUntil.IsZero() {
		return limit
	}
	if stop := waitUntil.Add(timeout / 3); stop.After(limit) {
		return stop
	}
	return limit
}

func minPositiveDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func formatStallDurationText(d time.Duration) string {
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

func formatStallTimeoutReason(st *agentproto.SessionStallState, timeoutAfter time.Duration) string {
	durText := formatStallDurationText(timeoutAfter)
	if st == nil {
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without output.", durText)
	}
	switch st.Kind {
	case agentproto.StallKindSingleCoreSpin:
		if st.ProcessName != "" {
			return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (%s · %.0f%% CPU, possible loop).", durText, st.ProcessName, st.CPUPercent)
		}
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (possible single-core loop).", durText)
	case agentproto.StallKindIdleProcess:
		if st.ProcessName != "" {
			return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (%s · %.0f%% CPU, waiting or blocked).", durText, st.ProcessName, st.CPUPercent)
		}
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (process idle or blocked).", durText)
	case agentproto.StallKindChannelSilent:
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without response.", durText)
	default:
		if st.ProcessName != "" {
			return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (%s).", durText, st.ProcessName)
		}
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without output.", durText)
	}
}

func formatDetachedStallTimeoutReason(st *agentproto.SessionStallState, timeoutAfter time.Duration) string {
	durText := formatStallDurationText(timeoutAfter)
	if st != nil && st.ProcessName != "" {
		switch st.Kind {
		case agentproto.StallKindSingleCoreSpin:
			return fmt.Sprintf("Background command timed out after %s without output (%s · %.0f%% CPU, possible loop).", durText, st.ProcessName, st.CPUPercent)
		case agentproto.StallKindIdleProcess:
			return fmt.Sprintf("Background command timed out after %s without output (%s · %.0f%% CPU, waiting or blocked).", durText, st.ProcessName, st.CPUPercent)
		}
	}
	return fmt.Sprintf("Background command timed out after %s without output.", durText)
}
