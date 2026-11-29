package main

import (
	"kong/internal/agentproto"
	"strings"

	"kong/locales"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func firstPositiveInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// renderAgentNotificationRow renders system-initiated wake notifications
// (such as an idle parent notified of a finished subagent) as a compact
// left-aligned row instead of a right-aligned user bubble.
func (a *app) renderAgentNotificationRow(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	blockID string,
	it *agentRenderItem,
) {
	if it == nil {
		return
	}
	if it.Source == agentproto.TurnItemSourceSubagentWake || len(it.Subagents) > 0 {
		a.renderAgentSubagentNotificationRow(c, t, p, tones, tx, blockID, it)
		return
	}
	status := firstNonEmptyString(it.Status, agentproto.SubagentStatusCompleted)
	label := strings.TrimSpace(it.Text)
	if label == "" {
		label = agentSubagentStatusLabel(tx, status)
	}
	tsMs := firstPositiveInt64(it.CompletedAtMs, it.StartedAtMs, it.SentAtMs)
	timeLabel := formatAgentSentTime(tsMs, c.Now())
	key := firstNonEmptyString(agentItemKey(it), "notif")
	row := ui.Row(c.Key("generic-notif-"+key)).FillWidth().MinWidth(0).
		Radius(8).Padding(6, 10).Gap(8).AlignItems(ui.Center).
		Background(tones.CardBg.Alpha(0.45)).Border(0.5, tones.CardBorder)
	row.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(agentSubagentStatusTone(p, tones, status)).Shrink(0)
		ui.Text(c, label).FontSize(a.scaledDocFont(12)).TextColor(tones.Secondary).
			SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		if timeLabel != "" {
			ui.Text(c, timeLabel).FontSize(a.scaledDocFont(11)).FontFeatures("tnum").
				TextColor(tones.Tertiary).SingleLine().Shrink(0)
		}
	})
}

func (a *app) renderAgentSubagentNotificationRow(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	blockID string,
	it *agentRenderItem,
) {
	meta, sess := agentSubagentMetaForItem(a, it)
	title := formatAgentSubagentDisplayTitle(meta, sess)
	status := firstNonEmptyString(it.Status, meta.Status, agentproto.SubagentStatusCompleted)
	statusLabel := agentSubagentStatusLabel(tx, status)

	model := meta.Model
	effort := meta.ReasoningEffort
	branch := meta.Branch
	worktree := meta.WorktreePath
	envLabel := meta.RemoteEnvironmentLabel
	promptSource := strings.TrimSpace(meta.Message)
	fallbackResult := meta.Result
	if sess != nil {
		model = firstNonEmptyString(model, sess.UserSelection.Model)
		effort = firstNonEmptyString(effort, sess.UserSelection.Effort)
		if sess.ProviderSubagent != nil {
			branch = firstNonEmptyString(branch, sess.ProviderSubagent.Branch)
			worktree = firstNonEmptyString(worktree, sess.ProviderSubagent.WorktreePath)
			envLabel = firstNonEmptyString(envLabel, sess.ProviderSubagent.RemoteEnvironmentLabel)
			if promptSource == "" {
				promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
			}
			if fallbackResult == "" {
				fallbackResult = sess.ProviderSubagent.Result
			}
		}
	}

	previewSource := firstNonEmptyString(it.Text, fallbackResult)
	preview := agentproto.CleanSubagentResultPreview(previewSource, 160)
	tooltipPreview := agentproto.CleanSubagentResultPreview(previewSource, 280)
	promptPreview := agentproto.CleanSubagentResultPreview(promptSource, 220)
	_, _, elapsedMs, _ := agentSubagentTiming(c.Now().UnixMilli(), it, meta, sess, status)
	elapsedLabel := formatAgentWorkDuration(elapsedMs)
	tsMs := firstPositiveInt64(it.CompletedAtMs, it.StartedAtMs, meta.CompletedAtMs, it.SentAtMs)
	timeLabel := formatAgentSentTime(tsMs, c.Now())

	targetID := ""
	if sess != nil && sess.ID != "" {
		targetID = sess.ID
	}
	canOpen := targetID != ""
	rowKey := "subagent-notif-" + firstNonEmptyString(agentItemKey(it), targetID, "item")

	borderCol := tones.CardBorder
	if status == agentproto.SubagentStatusFailed {
		borderCol = p.Danger.Alpha(0.28)
	}

	var row ui.Element
	var hovered, pressed bool
	if canOpen {
		btn := ui.ButtonBase(c.Key(rowKey)).FillWidth().MinWidth(0).
			Radius(9).Padding(7, 10, 7, 9).Gap(9).AlignItems(ui.Center).Justify(ui.Start).
			Label(title + " · " + statusLabel).
			Description(tx.AgentSubagentOpenHint())
		switch {
		case btn.Pressed():
			btn.Background(p.Pressed).Border(0.5, borderCol)
			pressed = true
		case btn.Hovered():
			btn.Background(p.Hover).Border(0.5, borderCol)
			hovered = true
		default:
			btn.Background(tones.CardBg.Alpha(0.55)).Border(0.5, borderCol)
		}
		target := targetID
		blkID := blockID
		btn.OnClick(func() {
			a.agentOpenSubagentPane(target, blkID)
			c.Services().Invalidate()
		})
		row = btn
	} else {
		box := ui.Row(c.Key(rowKey)).FillWidth().MinWidth(0).
			Radius(9).Padding(7, 10, 7, 9).Gap(9).AlignItems(ui.Center).
			Background(tones.CardBg.Alpha(0.55)).Border(0.5, borderCol)
		row = box
	}

	activeRow := hovered || pressed
	metaCol := agentTraceMetaColor(t.Dark, p, activeRow)
	engine := agentSubagentEffectiveEngine(meta, sess)

	row.Children(func() {
		renderAgentSubagentAvatar(c, agentSubagentAvatarOpts{
			p: p, tones: tones, model: model, engine: engine,
			status: status, size: 22, showDot: true,
		})

		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(a.scaledDocFont(12.5)).FontWeight(500).TextColor(p.Text).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if envLabel != "" {
					ui.Box(c).Padding(1, 5).Radius(99).
						Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.24)).Shrink(0).
						Children(func() {
							ui.Text(c, envLabel).FontSize(10).FontWeight(500).TextColor(p.Accent).SingleLine()
						})
				}
			})

			detailLine := preview
			if detailLine == "" {
				detailLine = statusLabel
			}
			detailColor := tones.Secondary
			if status == agentproto.SubagentStatusFailed {
				detailColor = p.Danger
			}
			ui.Text(c, detailLine).FontSize(a.scaledDocFont(11.5)).TextColor(detailColor).
				SingleLine().Ellipsis("…").FillWidth().MinWidth(0)
		})

		ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if preview != "" {
				statusCol := tones.Tertiary
				if status == agentproto.SubagentStatusFailed {
					statusCol = p.Danger
				}
				ui.Text(c, statusLabel).FontSize(a.scaledDocFont(11.5)).TextColor(statusCol).SingleLine().Shrink(0)
			}
			if timeLabel != "" {
				ui.Text(c, timeLabel).FontSize(a.scaledDocFont(11.5)).FontFeatures("tnum").
					TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
			if canOpen {
				renderAgentTraceChevron(c, 0, metaCol)
			}
		})
	})

	a.renderAgentSubagentTooltip(c, row, agentSubagentTooltipArgs{
		t: t, p: p, tones: tones, tx: tx,
		title: title, model: model, effort: effort, statusLabel: statusLabel,
		elapsedLabel: elapsedLabel, branch: branch, worktree: worktree,
		envLabel: envLabel, promptPreview: promptPreview, preview: tooltipPreview,
		status: status,
	})
}
