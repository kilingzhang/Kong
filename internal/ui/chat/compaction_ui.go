package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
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

func (a *Controller) renderAgentInlineCompactionRow(c *ui.Context, tc AgentTimelineTraceCtx, it *AgentRenderItem) {
	if it == nil {
		return
	}
	running := !it.Completed || it.Status == "running"
	if running && tc.Pv != nil {
		tc.Pv.Creating.streamingActive = true
	}
	key := agentchat.ItemKey(it)
	if key == "" {
		key = it.TurnID
	}
	disableMotion := a.Host.AgentMotionDisabled(c)
	headline, meta := formatAgentCompactionParts(tc.Tx, it)
	textColor := tc.Tones.Tertiary
	if running {
		textColor = tc.Tones.Secondary
	} else if it.Status == "failed" {
		textColor = tc.P.Danger
	}
	ui.Row(c.Key("compaction-inline-"+key)).FillWidth().MinWidth(0).
		MinHeight(kit.TraceRowSize(c, 22)).Padding(2, 0, 2, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		drawCompactIcon := func(iconSize float32) {
			switch {
			case running:
				kit.RenderPixelOrbitSpinner(c, iconSize-1, tc.T.Dark, tc.P, disableMotion)
			case it.Status == "failed":
				kit.RenderPixelStateDot(c, 6, tc.P.Danger, tc.P.Danger.Mix(tc.P.Warning, 0.25), false, disableMotion)
			default:
				kit.AgentCompactIcon.DrawView(c, iconSize, tc.Tones.Tertiary, 0, false).Shrink(0)
			}
		}
		if tc.CompactSubagents {
			ui.Box(c.Key("compaction-rail-node-" + key)).Absolute().Left(-20).Top(0).Bottom(0).
				Width(12).Center().IgnoreInput(true).AccessHidden(true).Children(func() {
				ui.Box(c).Size(12, 12).Radius(6).Center().Background(tc.P.Canvas).Children(func() {
					drawCompactIcon(11)
				})
			})
		}
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if !tc.CompactSubagents {
				drawCompactIcon(12)
			}
			ui.Text(c, headline).FontSize(max(11.5, a.Host.ScaledDocFont(12.0))).
				TextColor(textColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		})
		if meta != "" {
			ui.Text(c, meta).FontSize(max(11.0, a.Host.ScaledDocFont(11.5))).
				TextColor(tc.Tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
		}
	})
}

func (a *Controller) renderAgentCompactionNotice(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tones kit.AgentTones,
	tx locales.Messages,
	pv *PaneView,
	it *AgentRenderItem,
) {
	if it == nil {
		return
	}
	running := !it.Completed || it.Status == "running"
	if running && pv != nil {
		pv.Creating.streamingActive = true
	}
	key := agentchat.ItemKey(it)
	if key == "" {
		key = it.TurnID
	}
	label := formatAgentCompactionNoticeText(tx, it)
	textColor := tones.Tertiary
	if running {
		textColor = tones.Secondary
	} else if it.Status == "failed" {
		textColor = p.Danger
	}
	ruleAlpha := float32(0.08)
	if t.Dark {
		ruleAlpha = 0.11
	}
	ruleCol := p.Text.Alpha(ruleAlpha)
	ui.Row(c.Key("compaction-notice-"+key)).FillWidth().MinWidth(0).Padding(4, 0, 4, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(12).Height(0.75).Shrink(1).Background(ruleCol)
		ui.Row(c.Key("compaction-center-" + key)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if running {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.Host.AgentMotionDisabled(c))
			}
			ui.Text(c, label).FontSize(kit.FontCaption).TextColor(textColor).FontFeatures("tnum").SingleLine()
		})
		ui.Box(c).Grow(1).MinWidth(12).Height(0.75).Shrink(1).Background(ruleCol)
	})
}
