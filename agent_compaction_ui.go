package main

import (
	"kong/internal/agentproto"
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

func (sv *agentSessionView) hasRunningCompactionItem() bool {
	if sv == nil {
		return false
	}
	for i := len(sv.items) - 1; i >= 0; i-- {
		it := sv.items[i]
		if it != nil && it.Kind == "compaction" && (!it.Completed || it.Status == "running") {
			return true
		}
	}
	return false
}

func (sv *agentSessionView) isCompacting() bool {
	return sv != nil && (sv.compacting || sv.hasRunningCompactionItem())
}

func noteAgentClientCompactionRequested(sv *agentSessionView) {
	if sv == nil {
		return
	}
	if used := agentSnapshotContextTokens(sv.tokenUsage); used > 0 {
		sv.preCompactTokens = used
	}
}

func noteAgentClientTokenUsageForCompaction(sv *agentSessionView, next *agentproto.TokenUsageSnapshot) bool {
	if sv == nil || next == nil {
		return false
	}
	nextUsed := agentSnapshotContextTokens(next)
	prevUsed := agentSnapshotContextTokens(sv.tokenUsage)
	if prevUsed > 0 && (nextUsed == 0 || (next.LastInputTokens == 0 && next.LastOutputTokens == 0 && nextUsed < prevUsed)) {
		sv.preCompactTokens = prevUsed
	}

	backfilled := false
	for i := len(sv.items) - 1; i >= 0; i-- {
		it := sv.items[i]
		if it == nil || it.Kind != "compaction" {
			continue
		}
		running := !it.Completed || it.Status == "running"
		if running {
			if it.detailMeta.CompactedFromTokens <= 0 && sv.preCompactTokens > 0 {
				it.detailMeta.CompactedFromTokens = sv.preCompactTokens
				backfilled = true
			}
			if next.LastInputTokens == 0 && next.LastOutputTokens == 0 && nextUsed > 0 &&
				it.detailMeta.CompactedFromTokens > 0 && nextUsed != it.detailMeta.CompactedFromTokens && it.detailMeta.CompactedToTokens != nextUsed {
				it.detailMeta.CompactedToTokens = nextUsed
				backfilled = true
			}
		} else if it.Status != "failed" && it.Status != "interrupted" &&
			it.detailMeta.CompactedFromTokens > 0 && it.detailMeta.CompactedToTokens <= 0 && nextUsed > 0 && nextUsed != it.detailMeta.CompactedFromTokens {
			it.detailMeta.CompactedToTokens = nextUsed
			backfilled = true
		}
		break
	}
	return backfilled
}

func noteAgentClientCompactionStarted(sv *agentSessionView, ri *agentRenderItem) {
	if sv == nil || ri == nil || ri.Kind != "compaction" {
		return
	}
	if ri.StartedAt.IsZero() {
		ri.StartedAt = time.Now()
	}
	if ri.detailMeta.CompactedFromTokens <= 0 {
		if sv.tokenUsage != nil && (sv.tokenUsage.LastInputTokens > 0 || sv.tokenUsage.LastOutputTokens > 0) {
			ri.detailMeta.CompactedFromTokens = agentSnapshotContextTokens(sv.tokenUsage)
		} else if sv.preCompactTokens > 0 {
			ri.detailMeta.CompactedFromTokens = sv.preCompactTokens
		} else {
			ri.detailMeta.CompactedFromTokens = agentSnapshotContextTokens(sv.tokenUsage)
		}
	}
	if ri.detailMeta.CompactedFromTokens > 0 {
		sv.preCompactTokens = ri.detailMeta.CompactedFromTokens
	}
}

func noteAgentClientCompactionCompleted(sv *agentSessionView, ri *agentRenderItem) {
	if sv == nil || ri == nil || ri.Kind != "compaction" {
		return
	}
	if ri.DurationMs <= 0 && !ri.StartedAt.IsZero() {
		if ms := time.Since(ri.StartedAt).Milliseconds(); ms > 0 {
			ri.DurationMs = ms
		}
	}
	if ri.detailMeta.CompactedFromTokens <= 0 {
		if sv.preCompactTokens > 0 {
			ri.detailMeta.CompactedFromTokens = sv.preCompactTokens
		} else {
			ri.detailMeta.CompactedFromTokens = agentSnapshotContextTokens(sv.tokenUsage)
		}
	}
	if ri.Status != "failed" && ri.Status != "interrupted" {
		cur := agentSnapshotContextTokens(sv.tokenUsage)
		if ri.detailMeta.CompactedToTokens <= 0 && cur > 0 && cur != ri.detailMeta.CompactedFromTokens {
			ri.detailMeta.CompactedToTokens = cur
		}
	}
	sv.preCompactTokens = 0
}

func formatAgentCompactionNoticeText(tx locales.Messages, it *agentRenderItem) string {
	if it == nil {
		return tx.AgentToolCompacted()
	}
	running := !it.Completed || it.Status == "running"
	if running {
		base := tx.AgentToolCompacting()
		if it.detailMeta.CompactedFromTokens > 0 {
			return base + " · " + formatAgentTokenCount(it.detailMeta.CompactedFromTokens)
		}
		return base
	}

	if it.Status == "failed" || it.Status == "interrupted" {
		base := tx.AgentToolCompactFailed()
		if it.Status == "interrupted" {
			base = tx.AgentToolCompactInterrupted()
		}
		parts := []string{base}
		if it.detailMeta.CompactedFromTokens > 0 {
			parts = append(parts, formatAgentTokenCount(it.detailMeta.CompactedFromTokens))
		}
		if dur := formatAgentWorkDuration(it.DurationMs); dur != "" {
			parts = append(parts, dur)
		}
		return strings.Join(parts, " · ")
	}

	var parts []string
	parts = append(parts, tx.AgentToolCompacted())
	switch {
	case it.detailMeta.CompactedFromTokens > 0 && it.detailMeta.CompactedToTokens > 0:
		parts = append(parts, formatAgentTokenCount(it.detailMeta.CompactedFromTokens)+" → "+formatAgentTokenCount(it.detailMeta.CompactedToTokens))
	case it.detailMeta.CompactedFromTokens > 0:
		parts = append(parts, formatAgentTokenCount(it.detailMeta.CompactedFromTokens))
	case it.detailMeta.CompactedToTokens > 0:
		parts = append(parts, "→ "+formatAgentTokenCount(it.detailMeta.CompactedToTokens))
	}
	if dur := formatAgentWorkDuration(it.DurationMs); dur != "" {
		parts = append(parts, dur)
	}
	return strings.Join(parts, " · ")
}

func (a *app) renderAgentCompactionNotice(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	pv *agentPaneView,
	it *agentRenderItem,
) {
	if it == nil {
		return
	}
	running := !it.Completed || it.Status == "running"
	if running && pv != nil {
		pv.creating.streamingActive = true
	}
	key := agentItemKey(it)
	if key == "" {
		key = it.TurnID
	}
	label := formatAgentCompactionNoticeText(tx, it)
	textColor := tones.Secondary
	if !running && it.Status == "failed" {
		textColor = p.Danger
	}
	ui.Row(c.Key("compaction-notice-" + key)).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(12).Height(1).Shrink(1).Background(tones.CardBorder)
		ui.Row(c.Key("compaction-center-" + key)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if running {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.agentMotionDisabled(c))
			}
			ui.Text(c, label).FontSize(11).TextColor(textColor).FontFeatures("tnum").SingleLine()
		})
		ui.Box(c).Grow(1).MinWidth(12).Height(1).Shrink(1).Background(tones.CardBorder)
	})
}
