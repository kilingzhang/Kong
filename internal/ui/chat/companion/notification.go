package companion

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

func firstPositiveInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// WorktreeHandoffNotificationLabel returns the localized display text for a worktree handoff notification.
func WorktreeHandoffNotificationLabel(tx locales.Messages, it *RenderItem) string {
	branch := ""
	if it != nil {
		branch = strings.TrimSpace(it.Text)
	}
	if branch != "" {
		return tx.WtHandoffContinuedBranchFmt(branch)
	}
	return tx.WtHandoffContinued()
}

// SystemEventNotificationLabel returns the localized display headline and tooltip for a system notification item.
func SystemEventNotificationLabel(tx locales.Messages, it *RenderItem) (label, badge, tooltip string) {
	if it == nil {
		return "", "", ""
	}
	// A wake or relay event carries a stored session title or a goal status
	// line. Both can embed prompt references, so they must read as display
	// text wherever the label is shown.
	title := strings.TrimSpace(citation.PromptDisplayText(it.Text))
	detail := strings.TrimSpace(citation.PromptDisplayText(it.Cwd))
	status := strings.ToLower(strings.TrimSpace(it.Status))
	switch it.Source {
	case agentproto.TurnItemSourceWorktreeHandoff:
		return WorktreeHandoffNotificationLabel(tx, it), "", detail
	case agentproto.TurnItemSourceAnswerHidden:
		return tx.SysNotifAnswerHidden(), "", ""
	case agentproto.TurnItemSourceAnswerBlocked:
		return tx.SysNotifAnswerBlocked(), "", ""
	case agentproto.TurnItemSourceAnswerWellbeing:
		return tx.SysNotifAnswerWellbeing(), "", ""
	case agentproto.TurnItemSourceSessionWake:
		subject := firstNonEmptyString(title, strings.TrimSpace(it.Query))
		switch status {
		case agentproto.SubagentStatusFailed:
			return tx.SysNotifSessionWakeFailedFmt(subject), "", detail
		case agentproto.SubagentStatusWaiting:
			return tx.SysNotifSessionWaitsFmt(subject), "", detail
		}
		return tx.SysNotifSessionWakeDoneFmt(subject), "", detail
	case agentproto.TurnItemSourceScriptEnded:
		if status == agentproto.SubagentStatusFailed {
			return tx.SysNotifScriptFailedFmt(title), "", ""
		}
		return tx.SysNotifScriptDoneFmt(title), "", ""
	case agentproto.TurnItemSourceSessionHandoff:
		subject := firstNonEmptyString(detail, title, strings.TrimSpace(it.Query))
		return tx.SysNotifSessionHandoffFmt(subject), "", title
	case agentproto.TurnItemSourceSessionMessage:
		subject := firstNonEmptyString(title, detail, strings.TrimSpace(it.Query))
		return tx.SysNotifSessionMessageFmt(subject), "", ""
	case agentproto.TurnItemSourceExtensionEvent:
		src := firstNonEmptyString(detail, "Extension")
		if title != "" {
			return tx.SysNotifExtensionEventFmt(src) + " · " + title, "", detail
		}
		return tx.SysNotifExtensionEventFmt(src), "", detail
	case agentproto.TurnItemSourceBotRoutine:
		return tx.SysNotifBotRoutineFmt(title), "", ""
	case agentproto.TurnItemSourceFlowWake:
		// The run by its name, and where it stands: the node it is at, or the
		// end it reached. Names that come with Kong show in the app's language.
		var at []string
		for _, name := range strings.Split(detail, ", ") {
			if name = strings.TrimSpace(name); name != "" {
				at = append(at, kit.FlowWord(tx, name))
			}
		}
		return tx.SysNotifFlowFmt(kit.FlowWord(tx, title)), strings.Join(at, ", "), ""
	case agentproto.TurnItemSourceRoomWake:
		// Who woke the member and what they said, or for Kong why, in the
		// person's words (docs/specs/hive.md 7.4). The room's rules and news
		// the turn got stay out of sight.
		_, who, text := kit.RoomWakeWords(tx, it.Cwd)
		return tx.RoomWakeLabelFmt(who, text), "", ""
	case agentproto.TurnItemSourceSchedulerRelay:
		switch strings.ToLower(detail) {
		case "orchestrator":
			if title != "" {
				return tx.SysNotifSchedulerPlan() + " · " + title, "", ""
			}
			return tx.SysNotifSchedulerPlan(), "", ""
		case "goal":
			return tx.SysNotifSchedulerGoal(), "", title
		}
	}
	if title == "" {
		return SubagentStatusLabel(tx, firstNonEmptyString(status, agentproto.SubagentStatusCompleted)), "", detail
	}
	return title, detail, detail
}

// SentTimeLabel is the time a notification shows for ms.
func (ctrl *Controller) SentTimeLabel(ms int64, now time.Time) string {
	if ctrl == nil || ctrl.host == nil || ms <= 0 {
		return ""
	}
	return ctrl.host.FormatSentTime(ms, now)
}

// RenderNotificationRow draws a system-initiated wake or event notification in the timeline.
func (ctrl *Controller) RenderNotificationRow(c *ui.Context, args NotificationRowArgs) {
	if ctrl == nil || args.Item == nil {
		return
	}
	it, tones := args.Item, args.Tones
	if it.Source == agentproto.TurnItemSourceSubagentWake || len(it.Subagents) > 0 {
		ctrl.renderSubagentNotificationRow(c, args)
		return
	}
	tsMs := firstPositiveInt64(it.CompletedAtMs, it.StartedAtMs, it.SentAtMs)
	timeLabel := ""
	if ctrl.host != nil {
		timeLabel = ctrl.host.FormatSentTime(tsMs, c.Now())
	}
	key := firstNonEmptyString(it.ItemKey, "notif")
	if len(it.SystemEvents) > 1 {
		ui.Column(c.Key("generic-notif-batch-"+key)).FillWidth().MinWidth(0).
			Radius(8).Padding(6, 10).Gap(5).
			Background(tones.CardBg.Alpha(0.45)).Border(0.5, tones.CardBorder).Children(func() {
			for idx, ev := range it.SystemEvents {
				entryKey := key + "-" + strconv.Itoa(idx)
				entryItem := &RenderItem{
					ItemKey: entryKey,
					Source:  ev.Kind,
					Status:  firstNonEmptyString(ev.Status, agentproto.SubagentStatusCompleted),
					Text:    ev.Title,
					Query:   ev.SourceSessionID,
					Cwd:     ev.Detail,
					Output:  ev.Body,
				}
				rowTime := ""
				if idx == 0 {
					rowTime = timeLabel
				}
				ctrl.renderSystemNotificationEntry(c, args, entryKey, entryItem, rowTime, true)
			}
		})
		return
	}
	ctrl.renderSystemNotificationEntry(c, args, key, it, timeLabel, false)
}

func (ctrl *Controller) renderSystemNotificationEntry(
	c *ui.Context,
	args NotificationRowArgs,
	key string,
	it *RenderItem,
	timeLabel string,
	nested bool,
) {
	p, tones, tx := args.Palette, args.Tones, args.Tx
	status := firstNonEmptyString(it.Status, agentproto.SubagentStatusCompleted)
	label, badge, tooltip := SystemEventNotificationLabel(tx, it)
	bodyText := strings.TrimSpace(citation.PromptDisplayText(it.Output))
	linkedSessionID := strings.TrimSpace(it.Query)
	canOpenSession := linkedSessionID != "" && args.OnOpenSession != nil
	hasBody := bodyText != ""

	docFont12 := kit.FontLabel
	docFont11 := kit.FontCaption
	if ctrl.host != nil {
		docFont12 = ctrl.host.ScaledDocFont(kit.FontLabel)
		docFont11 = ctrl.host.ScaledDocFont(kit.FontCaption)
	}
	expanded := hasBody && ctrl.notifExpanded != nil && ctrl.notifExpanded[key]

	bgAlpha := float32(0.45)
	padY, padX, gap, radius := float32(6), float32(10), float32(6), float32(8)
	if nested {
		bgAlpha = 0.62
		padY, padX, gap, radius = 5, 8, 5, 7
	}
	col := ui.Column(c.Key("generic-notif-"+key)).FillWidth().MinWidth(0).
		Radius(radius).Padding(padY, padX).Gap(gap).
		Background(tones.CardBg.Alpha(bgAlpha)).Border(0.5, tones.CardBorder)
	if tooltip != "" {
		col.Tooltip(cleanAgentLabel(tooltip))
	}
	col.Children(func() {
		// A helpline note must read in full, so it wraps instead of truncating and
		// the status dot stays centered on its first line.
		wrapsLabel := it.Source == agentproto.TurnItemSourceAnswerWellbeing
		header := ui.Row(c.Key("generic-notif-hdr-" + key)).FillWidth().MinWidth(0).Gap(8)
		if wrapsLabel {
			header = header.AlignItems(ui.Start)
		} else {
			header = header.AlignItems(ui.Center)
		}
		header.Children(func() {
			dot := ui.Box(c).Size(6, 6).Radius(3).Background(SubagentStatusTone(p, tones, status)).Shrink(0)
			maxLines := 1
			if wrapsLabel {
				maxLines = 3
				dot.MarginTop(docFont12*0.68 - 3)
			}
			if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
				BlockID: args.BlockID, Source: label, Tone: tones.Secondary, ToneOverride: true, MaxLines: maxLines,
			}); ok {
				md.Grow(1).Shrink(1).MinWidth(0)
			} else {
				labelText := ui.Text(c, cleanAgentLabel(label)).FontSize(docFont12).TextColor(tones.Secondary).Grow(1).Shrink(1).MinWidth(0)
				if wrapsLabel {
					labelText.LineHeight(1.45)
				} else {
					labelText.SingleLine().Ellipsis("…")
				}
			}
			if badge != "" {
				ui.Box(c).Padding(1, 6).Radius(99).Background(p.Hover).Shrink(0).Children(func() {
					ui.Text(c, badge).FontSize(docFont11).TextColor(tones.Tertiary).SingleLine()
				})
			}
			if canOpenSession {
				openBtn := ui.ButtonBase(c.Key("notif-open-"+key)).Padding(2, 7).Radius(6).
					Background(p.Accent.Alpha(0.12)).Label(tx.SysNotifOpenSession()).Shrink(0)
				openBtn.Children(func() {
					ui.Text(c, tx.SysNotifOpenSession()).FontSize(docFont11).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
				})
				target := linkedSessionID
				onOpen := args.OnOpenSession
				openBtn.OnClick(func() {
					onOpen(target)
					c.Services().Invalidate()
				})
			}
			if hasBody {
				toggleLabel := tx.SysNotifShowDetails()
				if expanded {
					toggleLabel = tx.SysNotifHideDetails()
				}
				detBtn := ui.ButtonBase(c.Key("notif-det-"+key)).Padding(2, 6).Radius(6).
					Background(p.Hover).Label(toggleLabel).Shrink(0)
				detBtn.Children(func() {
					ui.Text(c, toggleLabel).FontSize(docFont11).TextColor(tones.Secondary).SingleLine()
				})
				k := key
				detBtn.OnClick(func() {
					if ctrl.notifExpanded == nil {
						ctrl.notifExpanded = make(map[string]bool)
					}
					ctrl.notifExpanded[k] = !ctrl.notifExpanded[k]
					c.Services().Invalidate()
				})
			}
			if timeLabel != "" {
				ui.Text(c, timeLabel).FontSize(docFont11).FontFeatures("tnum").
					TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
		})
		if expanded {
			ui.Box(c.Key("notif-body-"+key)).FillWidth().MinWidth(0).Padding(6, 8).Radius(6).
				Background(p.Canvas.Alpha(0.6)).Border(0.5, tones.CardBorder).Children(func() {
				if _, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: args.BlockID, Source: bodyText, Tone: tones.Secondary, ToneOverride: true,
				}); !ok {
					ui.Text(c, cleanAgentLabel(bodyText)).FontSize(docFont11).TextColor(tones.Secondary).FillWidth().MinWidth(0)
				}
			})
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
		selection := sess.EffectiveUserSelection()
		model = firstNonEmptyString(model, selection.Model)
		effort = firstNonEmptyString(effort, selection.Effort)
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
	promptSource = citation.PromptDisplayText(promptSource)
	previewSource = citation.PromptDisplayText(previewSource)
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
			Label(cleanAgentLabel(title) + " · " + statusLabel).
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
				if md, ok := ctrl.renderAgentLine(c, blockID, title, p.Text); ok {
					md.Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, cleanAgentLabel(title)).FontSize(ctrl.host.ScaledDocFont(kit.FontBody)).FontWeight(kit.WeightMedium).TextColor(p.Text).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
				if envLabel != "" {
					ui.Box(c).Padding(1, 5).Radius(99).
						Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.24)).Shrink(0).
						Children(func() {
							ui.Text(c, envLabel).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
						})
				}
			})

			detailLine := strings.TrimSpace(previewSource)
			if detailLine == "" {
				detailLine = statusLabel
			}
			detailColor := tones.Secondary
			if status == agentproto.SubagentStatusFailed {
				detailColor = p.Danger
			}
			if _, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
				BlockID: args.BlockID, Source: previewSource, Tone: detailColor,
				ToneOverride: true, Preview: true, MaxLines: 1,
			}); !ok {
				ui.Text(c, detailLine).FontSize(ctrl.host.ScaledDocFont(kit.FontLabel)).TextColor(detailColor).
					SingleLine().Ellipsis("…").FillWidth().MinWidth(0)
			}
		})

		ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if strings.TrimSpace(previewSource) != "" {
				statusCol := tones.Tertiary
				if status == agentproto.SubagentStatusFailed {
					statusCol = p.Danger
				}
				ui.Text(c, statusLabel).FontSize(ctrl.host.ScaledDocFont(kit.FontLabel)).TextColor(statusCol).SingleLine().Shrink(0)
			}
			if timeLabel != "" {
				ui.Text(c, timeLabel).FontSize(ctrl.host.ScaledDocFont(kit.FontLabel)).FontFeatures("tnum").
					TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
			if canOpen {
				ctrl.host.RenderTraceChevron(c, 0, metaCol)
			}
		})
	})

	ctrl.renderSubagentCard(c, row, subagentTooltipArgs{
		t: t, p: p, tones: tones, tx: tx,
		rowKey: firstNonEmptyString(it.ItemKey, it.ID),
		title:  title, model: model, effort: effort, statusLabel: statusLabel,
		elapsedLabel: elapsedLabel, branch: branch, worktree: worktree,
		envLabel: envLabel, blockID: args.BlockID,
		promptSource: promptSource, resultSource: previewSource,
		status: status,
	})
}
