package companion

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

func firstPositiveInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// RenderNotificationRow draws a system-initiated wake notification (such as subagent completion).
func (ctrl *Controller) RenderNotificationRow(c *ui.Context, args NotificationRowArgs) {
	if ctrl == nil || args.Item == nil {
		return
	}
	it, p, tones, tx := args.Item, args.Palette, args.Tones, args.Tx
	if it.Source == agentproto.TurnItemSourceSubagentWake || len(it.Subagents) > 0 {
		ctrl.renderSubagentNotificationRow(c, args)
		return
	}
	status := firstNonEmptyString(it.Status, agentproto.SubagentStatusCompleted)
	label := strings.TrimSpace(it.Text)
	if label == "" {
		label = SubagentStatusLabel(tx, status)
	}
	tsMs := firstPositiveInt64(it.CompletedAtMs, it.StartedAtMs, it.SentAtMs)
	timeLabel := ctrl.host.FormatSentTime(tsMs, c.Now())
	key := firstNonEmptyString(it.ItemKey, "notif")
	row := ui.Row(c.Key("generic-notif-"+key)).FillWidth().MinWidth(0).
		Radius(8).Padding(6, 10).Gap(8).AlignItems(ui.Center).
		Background(tones.CardBg.Alpha(0.45)).Border(0.5, tones.CardBorder)
	row.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(SubagentStatusTone(p, tones, status)).Shrink(0)
		ui.Text(c, label).FontSize(ctrl.host.ScaledDocFont(12)).TextColor(tones.Secondary).
			SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		if timeLabel != "" {
			ui.Text(c, timeLabel).FontSize(ctrl.host.ScaledDocFont(11)).FontFeatures("tnum").
				TextColor(tones.Tertiary).SingleLine().Shrink(0)
		}
	})
}

func (ctrl *Controller) renderSubagentNotificationRow(c *ui.Context, args NotificationRowArgs) {
	t, p, tones, tx, blockID, it := args.Theme, args.Palette, args.Tones, args.Tx, args.BlockID, args.Item
	meta, sess := ctrl.SubagentMetaForItem(it)
	title := FormatSubagentDisplayTitle(meta, sess)
	status := firstNonEmptyString(it.Status, meta.Status, agentproto.SubagentStatusCompleted)
	statusLabel := SubagentStatusLabel(tx, status)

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
	_, _, elapsedMs, _ := SubagentTiming(c.Now().UnixMilli(), it, meta, sess, status)
	elapsedLabel := ctrl.host.FormatWorkDuration(elapsedMs)
	tsMs := firstPositiveInt64(it.CompletedAtMs, it.StartedAtMs, meta.CompletedAtMs, it.SentAtMs)
	timeLabel := ctrl.host.FormatSentTime(tsMs, c.Now())

	targetID := ""
	if sess != nil && sess.ID != "" {
		targetID = sess.ID
	}
	canOpen := targetID != ""
	rowKey := "subagent-notif-" + firstNonEmptyString(it.ItemKey, targetID, "item")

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
		btn.OnClick(func() {
			ctrl.OpenSubagentPane(target, blockID)
			c.Services().Invalidate()
		})
		row = btn
	} else {
		row = ui.Row(c.Key(rowKey)).FillWidth().MinWidth(0).
			Radius(9).Padding(7, 10, 7, 9).Gap(9).AlignItems(ui.Center).
			Background(tones.CardBg.Alpha(0.55)).Border(0.5, borderCol)
	}

	activeRow := hovered || pressed
	metaCol := ctrl.host.TraceMetaColor(t.Dark, p, activeRow)
	engine := SubagentEffectiveEngine(meta, sess)

	row.Children(func() {
		RenderSubagentAvatar(c, SubagentAvatarOpts{
			Palette: p, Tones: tones, Model: model, Engine: engine,
			Status: status, Size: 22, ShowDot: true,
		})

		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(ctrl.host.ScaledDocFont(12.5)).FontWeight(500).TextColor(p.Text).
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
			ui.Text(c, detailLine).FontSize(ctrl.host.ScaledDocFont(11.5)).TextColor(detailColor).
				SingleLine().Ellipsis("…").FillWidth().MinWidth(0)
		})

		ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if preview != "" {
				statusCol := tones.Tertiary
				if status == agentproto.SubagentStatusFailed {
					statusCol = p.Danger
				}
				ui.Text(c, statusLabel).FontSize(ctrl.host.ScaledDocFont(11.5)).TextColor(statusCol).SingleLine().Shrink(0)
			}
			if timeLabel != "" {
				ui.Text(c, timeLabel).FontSize(ctrl.host.ScaledDocFont(11.5)).FontFeatures("tnum").
					TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
			if canOpen {
				ctrl.host.RenderTraceChevron(c, 0, metaCol)
			}
		})
	})

	ctrl.renderSubagentTooltip(c, row, subagentTooltipArgs{
		t: t, p: p, tones: tones, tx: tx,
		title: title, model: model, effort: effort, statusLabel: statusLabel,
		elapsedLabel: elapsedLabel, branch: branch, worktree: worktree,
		envLabel: envLabel, promptPreview: promptPreview, preview: tooltipPreview,
		status: status,
	})
}
