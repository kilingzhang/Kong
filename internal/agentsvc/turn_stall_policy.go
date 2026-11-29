//go:build !ios && !android

// Active spec: docs/specs/resource-protection.md
package agentsvc

import (
	"fmt"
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
) *SessionStallState {
	st := &SessionStallState{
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

func equalSessionStallState(a, b *SessionStallState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func pickEarlierSessionStall(a, b *SessionStallState) *SessionStallState {
	if b == nil {
		return a
	}
	if a == nil {
		return cloneSessionStallState(b)
	}
	if b.SinceMs > 0 && (a.SinceMs == 0 || b.SinceMs < a.SinceMs) {
		return cloneSessionStallState(b)
	}
	return a
}

func detachedStallPolicy(act resourcediag.SessionActivity, actOK bool) (warnAfter, stallTimeout time.Duration, kind string) {
	warnAfter = agyDetachedCommandStallWarnAfter
	stallTimeout = agyDetachedCommandStallTimeout
	kind = StallKindSilentOutput
	if !actOK {
		return warnAfter, stallTimeout, kind
	}
	switch {
	case act.SingleCoreSpinFor >= stallHighConfWarnAfter:
		kind = StallKindSingleCoreSpin
	case act.IdleHungFor >= stallHighConfWarnAfter:
		kind = StallKindIdleProcess
	default:
		return warnAfter, stallTimeout, kind
	}
	warnAfter = minPositiveDuration(warnAfter, stallHighConfWarnAfter)
	stallTimeout = minPositiveDuration(stallTimeout, stallHighConfTimeout)
	return warnAfter, stallTimeout, kind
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

func formatStallTimeoutReason(st *SessionStallState, timeoutAfter time.Duration) string {
	durText := formatStallDurationText(timeoutAfter)
	if st == nil {
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without output.", durText)
	}
	switch st.Kind {
	case StallKindSingleCoreSpin:
		if st.ProcessName != "" {
			return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (%s · %.0f%% CPU, possible loop).", durText, st.ProcessName, st.CPUPercent)
		}
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (possible single-core loop).", durText)
	case StallKindIdleProcess:
		if st.ProcessName != "" {
			return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (%s · %.0f%% CPU, waiting or blocked).", durText, st.ProcessName, st.CPUPercent)
		}
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (process idle or blocked).", durText)
	case StallKindChannelSilent:
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without response.", durText)
	default:
		if st.ProcessName != "" {
			return fmt.Sprintf("Turn timed out and auto-stopped after %s without output (%s).", durText, st.ProcessName)
		}
		return fmt.Sprintf("Turn timed out and auto-stopped after %s without output.", durText)
	}
}

func formatDetachedStallTimeoutReason(st *SessionStallState, timeoutAfter time.Duration) string {
	durText := formatStallDurationText(timeoutAfter)
	if st != nil && st.ProcessName != "" {
		switch st.Kind {
		case StallKindSingleCoreSpin:
			return fmt.Sprintf("Background command timed out after %s without output (%s · %.0f%% CPU, possible loop).", durText, st.ProcessName, st.CPUPercent)
		case StallKindIdleProcess:
			return fmt.Sprintf("Background command timed out after %s without output (%s · %.0f%% CPU, waiting or blocked).", durText, st.ProcessName, st.CPUPercent)
		}
	}
	return fmt.Sprintf("Background command timed out after %s without output.", durText)
}
