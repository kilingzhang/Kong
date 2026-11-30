package chat

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (a *Controller) renderAgentUserMessageBody(c *ui.Context, body ui.Element, args agentUserMsgBodyArgs) {
	tones, p, tx, sv, location, item, sidebarPreview :=
		args.Tones, args.P, args.Tx, args.Sv, args.location, args.Item, args.sidebarPreview
	itemKey := agentchat.ItemKey(item)
	media, _ := AgentNormalizeMediaAndAttachments(item.Media, item.Attachments)
	media = agentUserMediaWithoutMentionFiles(media, item.Mentions)
	trimmedText := strings.TrimSpace(item.Text)
	hideText := trimmedText == "" || (len(media) > 0 && trimmedText == AgentOptimisticMediaLabel("", item.Media, item.Attachments))

	var imageItems, audioItems, fileItems []agentproto.MediaInput
	for _, m := range media {
		switch m.Kind {
		case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
			imageItems = append(imageItems, m)
		case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
			audioItems = append(audioItems, m)
		default:
			fileItems = append(fileItems, m)
		}
	}

	mc := userMessageBodyRenderCtx{
		Tones: tones, P: p, Tx: tx, Sv: sv,
		location: location, Item: item, itemKey: itemKey,
		trimmedText: trimmedText, sidebarPreview: sidebarPreview,
	}

	var measureEl ui.Element
	var hasMeasure bool
	var recordOverflow func(float32)
	body.Children(func() {
		ui.Column(c).MinWidth(0).Gap(7).Children(func() {
			a.renderUserMessageSkillMentionChips(c, mc)
			a.renderUserMessageImageGallery(c, mc, imageItems)
			a.renderUserMessageAudioList(c, mc, audioItems)
			a.renderUserMessageFileChips(c, mc, fileItems)
			if !hideText {
				measureEl, hasMeasure, recordOverflow = a.renderUserMessageTextAndClamp(c, mc)
			}
		})
	})
	if recordOverflow != nil && hasMeasure {
		if h := measureEl.LayoutBounds().H; h > 0 {
			recordOverflow(h)
		}
		el := measureEl
		body.Draw(func(_ *ui.Painter, _ ui.Rect) {
			if h := el.LayoutBounds().H; h > 0 {
				recordOverflow(h)
			}
		})
	}
}

// agentUserMediaWithoutMentionFiles keeps a file referenced by @ visible only
// through its mention chip, rather than also rendering the derived file chip.
func agentUserMediaWithoutMentionFiles(media []agentproto.MediaInput, mentions []agentproto.MentionInput) []agentproto.MediaInput {
	if len(media) == 0 || len(mentions) == 0 {
		return media
	}
	var out []agentproto.MediaInput
	for i, m := range media {
		if m.Kind == agentproto.MediaKindFile && agentMediaMatchesMention(m, mentions) {
			if out == nil {
				out = make([]agentproto.MediaInput, i, len(media))
				copy(out, media[:i])
			}
			continue
		}
		if out != nil {
			out = append(out, m)
		}
	}
	if out == nil {
		return media
	}
	return out
}

func agentMediaMatchesMention(media agentproto.MediaInput, mentions []agentproto.MentionInput) bool {
	mediaPath := strings.TrimSpace(media.Path)
	mediaName := strings.TrimSpace(media.Name)
	for _, mention := range mentions {
		mentionPath := strings.TrimSpace(mention.Path)
		if mediaPath != "" && mentionPath != "" {
			if mediaPath == mentionPath {
				return true
			}
			if !strings.Contains(mediaPath, "://") && !strings.Contains(mentionPath, "://") &&
				filepath.Clean(mediaPath) == filepath.Clean(mentionPath) {
				return true
			}
			continue
		}
		mentionName := strings.TrimSpace(mention.Name)
		if mediaName != "" && mediaName == mentionName {
			return true
		}
	}
	return false
}

// codexUserMessageMeasureCandidate reports whether a user message is long
// enough to measure for the 9em clamp. Short messages skip the extra layout;
// the threshold is low enough that narrow panes still get measured.
func agentUserMessageMeasureCandidate(text string) bool {
	if strings.Count(text, "\n") >= 2 {
		return true
	}
	return len([]rune(text)) > 80
}

func agentUserBubbleMaxLines(fontSize, lineHeight float32) int {
	if fontSize <= 0 || lineHeight <= 1 {
		return 5
	}
	return max(3, min(8, int((9*fontSize)/(fontSize*lineHeight))))
}

func (a *Controller) renderAgentUserMessageToggle(c *ui.Context, tones kit.AgentTones, p kit.Palette, tx locales.Messages, sv *SessionView, item *AgentRenderItem, expanded bool) {
	itemKey := agentchat.ItemKey(item)
	label := tx.AgentMessageShowMore()
	if expanded {
		label = tx.AgentMessageShowLess()
	}
	btnH := float32(20)
	if a.Host.UseTouchUI(c) {
		btnH = 38
	}
	btn := ui.ButtonBase(c.Key("user-msg-toggle-"+itemKey)).Height(btnH).Padding(0, 6).Radius(7).
		Gap(4).AlignItems(ui.Center).Justify(ui.Start).Label(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, btn, 0.96, a.Host.AgentMotionDisabled(c))
	btn.Children(func() {
		color := tones.Secondary
		if kit.TouchHover(c, btn) || btn.Pressed() {
			color = p.Text
		}
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(color).SingleLine()
		rot := float32(90)
		if expanded {
			rot = -90
		}
		kit.RenderDisclosureChevron(c, 12, 1, rot, color)
	})
	btn.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		if sv == nil {
			return
		}
		if sv.Disclosures.ExpandedUserMsgs == nil {
			sv.Disclosures.ExpandedUserMsgs = make(map[string]bool)
		}
		sv.Disclosures.ExpandedUserMsgs[itemKey] = !expanded
		if item.ID != "" && item.ID != itemKey {
			delete(sv.Disclosures.ExpandedUserMsgs, item.ID)
		}
	})
}

func (a *Controller) renderAgentRunningActionCluster(c *ui.Context, args agentRunningClusterArgs) {
	p, tx, pv, local, actionSize, hasContent, disableMotion, fireWithMode, onInterrupt :=
		args.P, args.Tx, args.Pv, args.local, args.actionSize, args.hasContent, args.DisableMotion, args.fireWithMode, args.onInterrupt
	showSendToQueue := hasContent && !pv.Creating.CreatingSession
	defaultSteer := a.gwMgr.DefaultFollowUpSteer()
	sendDraftWithMode := func(steerNow bool) {
		if pv.TransUI.Busy {
			return
		}
		text := pv.Draft
		fireWithMode(text, steerNow)
	}
	primaryLabel := tx.AgentQueueButton()
	primaryTooltip := tx.AgentQueueTooltip()
	primaryIcon := kit.AgentQueueIcon
	if defaultSteer {
		primaryLabel = tx.AgentSteerButton()
		primaryTooltip = tx.AgentSteerTooltip()
		primaryIcon = kit.AgentSteerIcon
	}
	now := c.Now()
	if !local.initialized {
		local.initialized = true
		local.steerVisible = showSendToQueue
		local.steerAppearedAt = time.Time{}
	} else if showSendToQueue && !local.steerVisible {
		local.steerVisible = true
		local.steerAppearedAt = now
	} else if !showSendToQueue {
		local.steerVisible = false
		local.steerAppearedAt = time.Time{}
	}

	scale := float32(1)
	alpha := float32(1)
	if showSendToQueue && !disableMotion && !c.Instant() && !local.steerAppearedAt.IsZero() {
		raw := now.Sub(local.steerAppearedAt).Seconds() / 0.14
		if raw >= 0 && raw < 1 {
			u := kit.PixelEaseOut(float32(raw))
			alpha = 0.72 + 0.28*u
			scale = 0.94 + 0.06*u
			c.AnimationFrame()
		}
	}
	sendPressedScale := float32(0)
	stopPressedScale := float32(0)
	if !disableMotion {
		sendPressedScale = scale * 0.94
		stopPressedScale = 0.96
	}
	if actionSize <= 0 {
		actionSize = kit.WorkspaceControlSize(c, 30)
	}
	if a.Host.UseTouchUI(c) {
		a.renderAgentTouchRunningActions(c, args, agentRunningClusterRenderState{
			actionSize: actionSize, scale: scale, alpha: alpha,
			sendPressedScale: sendPressedScale, stopPressedScale: stopPressedScale,
			showSendToQueue: showSendToQueue, defaultSteer: defaultSteer,
			primaryLabel: primaryLabel, primaryTooltip: primaryTooltip,
		})
		return
	}
	actions := workbench.ComposerActions{
		ShowSend: showSendToQueue,
		Running:  true,
		OnSend: func() {
			sendDraftWithMode(defaultSteer)
		},
		OnStop: onInterrupt,
		Style: workbench.ComposerActionStyle{
			Size:   actionSize,
			Radius: actionSize / 2,

			SendBackground: p.Accent,
			SendPressed:    p.Accent.Alpha(0.85),
			SendHover:      p.Accent.Alpha(0.92),
			SendForeground: p.AccentOnSolid,
			SendInset:      true,
			SendLabel:      primaryLabel,
			SendTooltip:    primaryTooltip + agentComposerSubmitHint(c),
			SendIcon:       func(c *ui.Context, col ui.Color) { primaryIcon.StandardView(c, col) },

			StopBackground: p.DangerContainer,
			StopBorder:     p.Danger,
			StopPressed:    p.Danger.Alpha(0.25),
			StopHover:      p.Danger.Alpha(0.18),
			StopForeground: p.DangerOnContainer,
			StopLabel:      tx.AgentStop(),
			StopTooltip:    tx.AgentStop() + " (Esc)",
			StopIcon:       func(c *ui.Context, col ui.Color) { kit.AgentStopIcon.StandardView(c, col) },
		},
		SendScale:        scale,
		SendPressedScale: sendPressedScale,
		StopScale:        1,
		StopPressedScale: stopPressedScale,
		SendAlpha:        alpha,
	}
	actions.Render(c)
}

func (a *Controller) renderAgentTouchRunningActions(
	c *ui.Context, args agentRunningClusterArgs, st agentRunningClusterRenderState,
) {
	p, tx, blk, pv, onInterrupt := args.P, args.Tx, args.Blk, args.Pv, args.onInterrupt
	sendDraftWithMode := func(steerNow bool) {
		if pv.TransUI.Busy {
			return
		}
		args.fireWithMode(pv.Draft, steerNow)
	}
	primaryIcon := kit.AgentQueueIcon
	if st.defaultSteer {
		primaryIcon = kit.AgentSteerIcon
	}
	clusterGap := float32(10)
	pillPadX := float32(13)
	if a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen {
		clusterGap = 8
		pillPadX = 11
	}
	ui.Row(c.Key("composer-running-actions-" + blk.ID)).Gap(clusterGap).AlignItems(ui.Center).Shrink(0).Children(func() {
		stopBtn := ui.ButtonBase(c.Key("composer-stop-"+blk.ID)).
			Size(st.actionSize, st.actionSize).Radius(st.actionSize / 2).Center().Shrink(0).
			Label(tx.AgentStop()).Tooltip(tx.AgentStop())
		stopVisual := min(st.actionSize, float32(36))
		stopBtn.Children(func() {
			stopCircle := ui.Box(c).Size(stopVisual, stopVisual).Radius(stopVisual/2).Center().
				Background(p.DangerContainer).Border(0.75, p.Danger.Alpha(0.32))
			if stopBtn.Pressed() {
				stopCircle.Background(p.Danger.Alpha(0.24))
				if st.stopPressedScale > 0 {
					stopCircle.Scale(st.stopPressedScale, st.stopPressedScale)
				}
			} else if stopBtn.Hovered() {
				stopCircle.Background(p.Danger.Alpha(0.18))
			}
			stopCircle.Children(func() {
				kit.AgentStopIcon.StandardView(c, p.DangerOnContainer)
			})
		})
		kit.BindTouchClick(c, stopBtn, func() {
			a.Host.TouchHapticWarning(c)
			if onInterrupt != nil {
				onInterrupt()
			}
		})

		if st.showSendToQueue {
			queueBtn := ui.ButtonBase(c.Key("composer-queue-send-"+blk.ID)).
				Height(st.actionSize).MinWidth(st.actionSize).Radius(st.actionSize / 2).
				Center().Shrink(0).
				Label(st.primaryLabel).Tooltip(st.primaryTooltip)
			_, _, _ = queueBtn.PressedPointer()
			queueBtn.Children(func() {
				pill := ui.Row(c).Height(st.actionSize).MinWidth(st.actionSize).Padding(0, pillPadX).Radius(st.actionSize/2).
					Gap(5).Center().
					Background(p.Accent).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28)).
					Opacity(st.alpha)
				if queueBtn.Pressed() {
					pill.Background(p.Accent.Alpha(0.85))
					if st.sendPressedScale > 0 {
						pill.Scale(st.sendPressedScale, st.sendPressedScale)
					}
				} else if kit.TouchHover(c, queueBtn) {
					pill.Background(p.Accent.Alpha(0.92))
				} else if st.scale != 1 {
					pill.Scale(st.scale, st.scale)
				}
				pill.Children(func() {
					primaryIcon.StandardView(c, p.AccentOnSolid).Shrink(0)
					ui.Text(c, st.primaryLabel).FontSize(13).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				})
			})
			queueBtn.OnClick(func() {
				a.Host.TouchHapticMedium(c)
				sendDraftWithMode(st.defaultSteer)
			})
			a.Host.AttachAdaptiveContextMenuLazy(c, p, queueBtn, "composer-followup-mode-"+blk.ID, tx.AgentFollowUpMenuTitle(), func() []kit.ActionSheetItem {
				queueItem := kit.ActionSheetItem{
					Label:    tx.AgentQueueButton(),
					Subtitle: tx.AgentFollowUpQueueShortDesc(),
					Icon:     &kit.AgentQueueIcon,
					Checked:  !st.defaultSteer,
					Run:      func() { sendDraftWithMode(false) },
				}
				steerItem := kit.ActionSheetItem{
					Label:    tx.AgentFollowUpSteerNowAction(),
					Subtitle: tx.AgentFollowUpSteerShortDesc(),
					Icon:     &kit.AgentSteerIcon,
					Checked:  st.defaultSteer,
					Run:      func() { sendDraftWithMode(true) },
				}
				if st.defaultSteer {
					return []kit.ActionSheetItem{steerItem, queueItem}
				}
				return []kit.ActionSheetItem{queueItem, steerItem}
			})
		}
	})
}

func formatAgentTokenCount(n int64) string {
	if n >= 1_000_000 {
		v := float64(n) / 1_000_000
		if v >= 100 || math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%.0fM", math.Round(v))
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "M"
	}
	if n >= 1_000 {
		v := float64(n) / 1_000
		if v >= 100 || math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%.0fK", math.Round(v))
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "K"
	}
	return strconv.FormatInt(n, 10)
}

func agentContextUsedTokens(tu *agentproto.TokenUsageSnapshot) int64 {
	if tu == nil {
		return 0
	}
	if tu.LastTurnTotalTokens > 0 {
		return tu.LastTurnTotalTokens
	}
	if sum := tu.LastInputTokens + tu.LastOutputTokens; sum > 0 {
		return sum
	}
	return 0
}

type agentContextCategory = kit.AgentContextCategory

// renderAgentFreshSessionDivider renders a compact horizontal context-boundary divider
// immediately above a fresh-context scheduled run (aligned with T3 Code's FreshSessionRow).
func (a *Controller) renderAgentFreshSessionDivider(c *ui.Context, tones kit.AgentTones, tx locales.Messages, key string) {
	ui.Row(c.Key(key)).FillWidth().Padding(8, 0, 4, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).Height(0.75).Background(tones.CardBorder)
		ui.Text(c, tx.SchedTaskThreadFreshDivider()).FontSize(11).FontWeight(500).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		ui.Box(c).Grow(1).Height(0.75).Background(tones.CardBorder)
	})
}

// renderAgentScheduledPromptCard renders a compact collapsible prompt card for turns triggered by
// a scheduled task or webhook (aligned with T3 Code's AutomationMessageRow).
func (a *Controller) renderAgentScheduledPromptCard(c *ui.Context, args ScheduledPromptCardArgs) {
	tones, p, tx, sv, blockID, sessionID, projectRoot, item, paneW :=
		args.Tones, args.P, args.Tx, args.Sv, args.BlockID, args.SessionID, args.ProjectRoot, args.Item, args.PaneW
	userKey := agentchat.ItemKey(item)
	expanded := sv != nil && sv.Disclosures.SchedPromptExpanded != nil && sv.Disclosures.SchedPromptExpanded[userKey]

	title := a.Host.ScheduledTasks().TaskTitleByID(sessionID, item.DetailMeta.ScheduledTaskID)
	if title == "" {
		title = strings.TrimSpace(item.DetailMeta.ScheduledTaskTitle)
	}
	firstLine := FirstSingleLine(item.Text)
	if title == "" {
		title = firstLine
	}
	if title == "" {
		title = tx.SchedTaskPromptBadge()
	}

	dark := c.Theme().Dark
	cardBg := tones.UserBubbleBg
	cardBorder := p.Text.Alpha(0.08)
	if dark {
		cardBorder = p.Text.Alpha(0.11)
	} else if a.Host.Material() == 0 {
		cardBg = ui.RGBA(255, 255, 255, 0.78)
	} else if p.SurfaceRaised.A > 0 {
		cardBg = p.SurfaceRaised
	}

	card := ui.Column(c.Key("sched-prompt-card-"+userKey)).
		MaxWidthPercent(80).MaxWidth(a.Host.AgentUserBubbleMaxWidth(paneW)).MinWidth(0).Shrink(1).
		Radius(14).Background(cardBg).Border(0.75, cardBorder)
	card.Children(func() {
		hdr := ui.ButtonBase(c.Key("sched-prompt-toggle-"+userKey)).
			FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Justify(ui.Start).Label(title)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if kit.TouchHover(c, hdr) {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			kit.TdAutomateIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Box(c).Padding(1, 6).Radius(99).Background(p.Accent.Alpha(0.12)).Shrink(0).Children(func() {
				ui.Text(c, tx.SchedTaskPromptBadge()).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
			})
			deg := float32(0)
			if expanded {
				deg = 90
			}
			kit.RenderDisclosureChevron(c, 12, 0.8, deg, tones.Tertiary)
		})
		hdr.OnClick(func() {
			if sv == nil {
				return
			}
			if sv.Disclosures.SchedPromptExpanded == nil {
				sv.Disclosures.SchedPromptExpanded = make(map[string]bool)
			}
			sv.Disclosures.SchedPromptExpanded[userKey] = !sv.Disclosures.SchedPromptExpanded[userKey]
			c.Services().Invalidate()
		})

		if !expanded && firstLine != "" && firstLine != title {
			ui.Box(c).FillWidth().Padding(0, 12, 8, 12).Children(func() {
				ui.Text(c, firstLine).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		}

		if expanded {
			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
			body := ui.Box(c.Key("sched-prompt-body-"+userKey)).FillWidth().Padding(8, 14, 10, 14)
			a.renderAgentUserMessageBody(c, body, agentUserMsgBodyArgs{
				Tones: tones, P: p, Tx: tx, Sv: sv,
				location: a.AgentMessageLocation(blockID, projectRoot), Item: item,
			})
		}
	})
}

// scheduledTaskMCPToolLabel formats Kong's 5 scheduled-task MCP tools into crisp localized step labels.
func ScheduledTaskMCPToolLabel(tx locales.Messages, rawToolName string, running bool) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(rawToolName))
	for _, pfx := range []string{"mcp__kong-ctrlmcp__", "kong-ctrlmcp:", "kong-ctrlmcp/", "kong-ctrlmcp."} {
		if strings.HasPrefix(name, pfx) {
			name = strings.TrimPrefix(name, pfx)
			break
		}
	}
	if strings.HasPrefix(name, "mcp_kong-ctrlmcp_") {
		rest := strings.TrimPrefix(name, "mcp_kong-ctrlmcp_")
		if idx := strings.IndexByte(rest, '_'); idx >= 0 && idx+1 < len(rest) {
			name = rest[idx+1:]
		}
	}
	switch name {
	case "schedule_task":
		if running {
			return tx.SchedTaskMcpScheduleRunning(), true
		}
		return tx.SchedTaskMcpScheduleDone(), true
	case "update_scheduled_task":
		if running {
			return tx.SchedTaskMcpUpdateRunning(), true
		}
		return tx.SchedTaskMcpUpdateDone(), true
	case "list_scheduled_tasks":
		if running {
			return tx.SchedTaskMcpListRunning(), true
		}
		return tx.SchedTaskMcpListDone(), true
	case "delete_scheduled_task":
		if running {
			return tx.SchedTaskMcpDeleteRunning(), true
		}
		return tx.SchedTaskMcpDeleteDone(), true
	case "run_scheduled_task_now":
		if running {
			return tx.SchedTaskMcpRunRunning(), true
		}
		return tx.SchedTaskMcpRunDone(), true
	default:
		return "", false
	}
}
