package chat

import (
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	s "github.com/egoist/mygo/style"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func agentSnapshotContextTokens(u *agentproto.TokenUsageSnapshot) int64 {
	if u == nil {
		return 0
	}
	if u.LastTurnTotalTokens > 0 {
		return u.LastTurnTotalTokens
	}
	if sum := u.LastInputTokens + u.LastOutputTokens; sum > 0 {
		return sum
	}
	return 0
}

// A compaction item or /compact prompt resolves the reminder until the next user prompt.
func lastContextActionWasCompaction(items []*AgentRenderItem) bool {
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item == nil {
			continue
		}
		switch item.Kind {
		case "compaction":
			return true
		case "user":
			prompt := strings.TrimSpace(item.Text)
			return prompt == "/compact" || strings.HasPrefix(prompt, "/compact ")
		}
	}
	return false
}

func noteAgentClientCompactionRequested(sv *SessionView) {
	if sv == nil {
		return
	}
	if used := agentSnapshotContextTokens(sv.TokenUsage); used > 0 {
		sv.PreCompactTokens = used
	}
}

func noteAgentClientTokenUsageForCompaction(sv *SessionView, next *agentproto.TokenUsageSnapshot) bool {
	if sv == nil || next == nil {
		return false
	}
	nextUsed := agentSnapshotContextTokens(next)
	prevUsed := agentSnapshotContextTokens(sv.TokenUsage)
	if prevUsed > 0 && (nextUsed == 0 || (next.LastInputTokens == 0 && next.LastOutputTokens == 0 && nextUsed < prevUsed)) {
		sv.PreCompactTokens = prevUsed
	}

	backfilled := false
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || it.Kind != "compaction" {
			continue
		}
		running := !it.Completed || it.Status == "running"
		if running {
			if it.DetailMeta.CompactedFromTokens <= 0 && sv.PreCompactTokens > 0 {
				it.DetailMeta.CompactedFromTokens = sv.PreCompactTokens
				backfilled = true
			}
			if next.LastInputTokens == 0 && next.LastOutputTokens == 0 && nextUsed > 0 &&
				it.DetailMeta.CompactedFromTokens > 0 && nextUsed != it.DetailMeta.CompactedFromTokens && it.DetailMeta.CompactedToTokens != nextUsed {
				it.DetailMeta.CompactedToTokens = nextUsed
				backfilled = true
			}
		} else if it.Status != "failed" && it.Status != "interrupted" &&
			it.DetailMeta.CompactedFromTokens > 0 && it.DetailMeta.CompactedToTokens <= 0 && nextUsed > 0 && nextUsed != it.DetailMeta.CompactedFromTokens {
			it.DetailMeta.CompactedToTokens = nextUsed
			backfilled = true
		}
		break
	}
	return backfilled
}

func noteAgentClientCompactionStarted(sv *SessionView, ri *AgentRenderItem) {
	if sv == nil || ri == nil || ri.Kind != "compaction" {
		return
	}
	if ri.StartedAt.IsZero() {
		ri.StartedAt = time.Now()
	}
	if ri.DetailMeta.CompactedFromTokens <= 0 {
		if sv.TokenUsage != nil && (sv.TokenUsage.LastInputTokens > 0 || sv.TokenUsage.LastOutputTokens > 0) {
			ri.DetailMeta.CompactedFromTokens = agentSnapshotContextTokens(sv.TokenUsage)
		} else if sv.PreCompactTokens > 0 {
			ri.DetailMeta.CompactedFromTokens = sv.PreCompactTokens
		} else {
			ri.DetailMeta.CompactedFromTokens = agentSnapshotContextTokens(sv.TokenUsage)
		}
	}
	if ri.DetailMeta.CompactedFromTokens > 0 {
		sv.PreCompactTokens = ri.DetailMeta.CompactedFromTokens
	}
}

func noteAgentClientCompactionCompleted(sv *SessionView, ri *AgentRenderItem) {
	if sv == nil || ri == nil || ri.Kind != "compaction" {
		return
	}
	if ri.DurationMs <= 0 && !ri.StartedAt.IsZero() {
		if ms := time.Since(ri.StartedAt).Milliseconds(); ms > 0 {
			ri.DurationMs = ms
		}
	}
	if ri.DetailMeta.CompactedFromTokens <= 0 {
		if sv.PreCompactTokens > 0 {
			ri.DetailMeta.CompactedFromTokens = sv.PreCompactTokens
		} else {
			ri.DetailMeta.CompactedFromTokens = agentSnapshotContextTokens(sv.TokenUsage)
		}
	}
	if ri.Status != "failed" && ri.Status != "interrupted" {
		cur := agentSnapshotContextTokens(sv.TokenUsage)
		if ri.DetailMeta.CompactedToTokens <= 0 && cur > 0 && cur != ri.DetailMeta.CompactedFromTokens {
			ri.DetailMeta.CompactedToTokens = cur
		}
	}
	sv.PreCompactTokens = 0
}

func formatAgentCompactionParts(tx locales.Messages, it *AgentRenderItem) (headline, meta string) {
	if it == nil {
		return tx.AgentToolCompacted(), ""
	}
	running := !it.Completed || it.Status == "running"
	if running {
		if it.DetailMeta.CompactedFromTokens > 0 {
			meta = formatAgentTokenCount(it.DetailMeta.CompactedFromTokens)
		}
		return tx.AgentToolCompacting(), meta
	}
	if it.Status == "failed" || it.Status == "interrupted" {
		headline = tx.AgentToolCompactFailed()
		if it.Status == "interrupted" {
			headline = tx.AgentToolCompactInterrupted()
		}
		var parts []string
		if it.DetailMeta.CompactedFromTokens > 0 {
			parts = append(parts, formatAgentTokenCount(it.DetailMeta.CompactedFromTokens))
		}
		if dur := FormatAgentWorkDuration(it.DurationMs); dur != "" {
			parts = append(parts, dur)
		}
		return headline, strings.Join(parts, " · ")
	}
	var parts []string
	switch {
	case it.DetailMeta.CompactedFromTokens > 0 && it.DetailMeta.CompactedToTokens > 0:
		parts = append(parts, formatAgentTokenCount(it.DetailMeta.CompactedFromTokens)+" → "+formatAgentTokenCount(it.DetailMeta.CompactedToTokens))
	case it.DetailMeta.CompactedFromTokens > 0:
		parts = append(parts, formatAgentTokenCount(it.DetailMeta.CompactedFromTokens))
	case it.DetailMeta.CompactedToTokens > 0:
		parts = append(parts, "→ "+formatAgentTokenCount(it.DetailMeta.CompactedToTokens))
	}
	if dur := FormatAgentWorkDuration(it.DurationMs); dur != "" {
		parts = append(parts, dur)
	}
	return tx.AgentToolCompacted(), strings.Join(parts, " · ")
}

func formatAgentCompactionNoticeText(tx locales.Messages, it *AgentRenderItem) string {
	headline, meta := formatAgentCompactionParts(tx, it)
	if meta != "" {
		return headline + " · " + meta
	}
	return headline
}

// compactionTone is the color of the words about a compaction.
func (l look) compactionTone(item *AgentRenderItem) s.Color {
	switch {
	case agentTurnItemRunning(item):
		return l.Tones.Secondary
	case item.Status == "failed":
		return l.P.Danger
	}
	return l.Tones.Tertiary
}

// compactionStep is the line of a compaction among the steps of an agent.
func (cp chatPane) compactionStep(item *AgentRenderItem, set traceSet) {
	tone := live.Of(func() s.Color { return cp.compactionTone(item) })
	headline, meta := live.Two(func() (string, string) { return formatAgentCompactionParts(cp.Tx, item) })
	icon := func(size float32) {
		type state struct{ runs, failed bool }
		live.From(func() state { return state{agentTurnItemRunning(item), item.Status == "failed"} }, func(now state) {
			switch {
			case now.runs:
				kit.RenderPixelOrbitSpinner(size-1, cp.T.Dark, cp.P, kit.MotionContextDisabled())
			case now.failed:
				kit.RenderPixelStateDot(traceMarkSize, cp.P.Danger, cp.P.Danger.Mix(cp.P.Warning, 0.25), false, kit.MotionContextDisabled())
			default:
				kit.AgentCompactIcon.DrawView(size, cp.Tones.Tertiary, 0, false).Style(s.NoShrink(true))
			}
		})
	}
	ui.Row().Style(s.MinWidth(0), s.MinHeight(kit.TraceRowSize(22)), s.PaddingY(2), s.Gap(8)).Children(func() {
		if set == traceRail {
			ui.Row().Style(s.Position(s.Absolute), s.Left(-20), s.Top(0), s.Bottom(0), s.Width(12), s.Justify(s.Center)).IgnoreInput(true).AccessHidden(true).Children(func() {
				ui.Row().Style(s.Width(12), s.Height(12), s.Radius(6), s.Justify(s.Center), s.Background(cp.P.Canvas)).Children(func() { icon(11) })
			})
		}
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
			if set != traceRail {
				icon(12)
			}
			ui.Text(headline).Style(s.FontSize(cp.Host.ScaledDocFont(kit.FontLabel)), s.TextColor(tone), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
		})
		live.Show(func() bool { return meta() != "" }, func() {
			ui.Text(meta).Style(s.FontSize(cp.Host.ScaledDocFont(kit.FontCaption)), s.TextColor(cp.Tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		})
	})
}

// compactionNotice stands between two turns where the chat was compacted.
func (cp chatPane) compactionNotice(item *AgentRenderItem) {
	rule := func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(12), s.Height(0.75), s.Background(cp.P.Text.Alpha(kit.MapBoolFloat(cp.T.Dark, 0.11, 0.08))))
	}
	ui.Row().Style(s.MinWidth(0), s.PaddingY(4), s.Gap(10)).Children(func() {
		rule()
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			live.Show(func() bool { return agentTurnItemRunning(item) }, func() {
				kit.RenderPixelOrbitSpinner(11, cp.T.Dark, cp.P, kit.MotionContextDisabled())
			})
			ui.Text(live.Of(func() string { return formatAgentCompactionNoticeText(cp.Tx, item) })).Style(
				s.FontSize(kit.FontCaption), s.TextColor(live.Of(func() s.Color { return cp.compactionTone(item) })), s.FontFeatures("tnum"), s.SingleLine(true))
		})
		rule()
	})
}
