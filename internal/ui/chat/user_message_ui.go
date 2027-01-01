package chat

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

func (a *Controller) renderAgentUserMessageBody(c *ui.Context, body ui.Element, args agentUserMsgBodyArgs) {
	tones, p, tx, sv, location, item, sidebarPreview :=
		args.Tones, args.P, args.Tx, args.Sv, args.location, args.Item, args.sidebarPreview
	itemKey := agentchat.ItemKey(item)
	media, _ := AgentNormalizeMediaAndAttachments(item.Media, item.Attachments)
	media = a.agentUserMediaWithoutMentionFiles(location, item, media)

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
	text := a.Host.Translation().UserBubbleDisplayText(a.TranslationSnapshotForBlock(location.BlockID, item))
	pics := &messagePictures{items: imageItems, words: text}
	if !args.picturesInText {
		pics = collectMessagePictures(text, imageItems)
	}
	trimmedText := strings.TrimSpace(item.Text)
	hideText := trimmedText == "" || strings.TrimSpace(pics.words) == "" ||
		(len(media) > 0 && trimmedText == AgentOptimisticMediaLabel("", item.Media, item.Attachments))

	mc := userMessageBodyRenderCtx{
		Tones: tones, P: p, Tx: tx, Sv: sv,
		pv:       args.Pv,
		location: location, Item: item, itemKey: itemKey,
		sidebarPreview: sidebarPreview,
		hideSteerBadge: args.hideSteerBadge,
		toBot:          args.toBot,
		pictures:       pics,
	}

	var measureEl ui.Element
	var hasMeasure bool
	var recordOverflow func(float32)
	body.Children(func() {
		ui.Column(c).MinWidth(0).Gap(7).Children(func() {
			a.renderUserMessagePhaseBadges(c, mc)
			a.renderUserMessagePictures(c, mc)
			a.renderUserMessageAudioList(c, mc, a.renderUserVoiceNotes(c, mc, audioItems))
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

// agentUserMediaWithoutMentionFiles keeps files and media already present inline
// inside the message text (as @mention or inline citation cards) out of the top
// attachment strip so they are shown only once. Pictures in the text join the
// strip through collectMessagePictures.
func (a *Controller) agentUserMediaWithoutMentionFiles(
	location UserMessageLocation, item *AgentRenderItem, media []agentproto.MediaInput,
) []agentproto.MediaInput {
	if item == nil || len(media) == 0 {
		return media
	}
	if strings.ContainsRune(item.Text, '[') {
		restored := citpkg.RestoreInPrompt(item.Text)
		media, _ = AgentFilterMediaNotInPrompt(restored, media, nil)
		if len(media) == 0 {
			return nil
		}
	}
	mentions := item.Mentions
	if strings.ContainsRune(item.Text, '@') {
		var fileExists func(string) bool
		if location.ProjectRoot != "" && a != nil && a.gwMgr != nil {
			fileExists = func(absPath string) bool {
				exists, _ := a.gwMgr.AgentCachedFileExistsForServer(a.FileServerID(location.BlockID, absPath), absPath)
				return exists
			}
		}
		if inlineToks := agentScanInlineMentionTokens(item.Text, location.ProjectRoot, item.Mentions, fileExists); len(inlineToks) > 0 {
			combined := make([]agentproto.MentionInput, len(mentions), len(mentions)+len(inlineToks))
			copy(combined, mentions)
			for _, tok := range inlineToks {
				combined = append(combined, tok.Mention)
			}
			mentions = combined
		}
	}
	return agentFilterMediaByMentions(media, mentions)
}

func agentFilterMediaByMentions(media []agentproto.MediaInput, mentions []agentproto.MentionInput) []agentproto.MediaInput {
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
				kit.CleanRemoteOrLocalPath(mediaPath) == kit.CleanRemoteOrLocalPath(mentionPath) {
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
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(color).SingleLine()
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

// agentFollowUp names what a message to a working agent does: it waits in the
// queue, or steers the turn.
func (a *Controller) agentFollowUp(tx locales.Messages, blk *kit.UIBlock) (label, tooltip string, steer bool) {
	steer = a.gwMgr.DefaultFollowUpSteer()
	if sv := a.State.Sessions[blk.SessionID]; sv != nil && len(agentchat.RedirectableApprovals(blk.SessionID, sv.PendingRequests)) > 0 {
		steer = true
	}
	if steer {
		return tx.AgentSteerButton(), tx.AgentSteerTooltip(), true
	}
	return tx.AgentQueueButton(), tx.AgentQueueTooltip(), false
}

func (a *Controller) renderAgentRunningActionCluster(c *ui.Context, args agentRunningClusterArgs) {
	p, tx, blk, pv, local, actionSize, hasContent, disableMotion, fireWithMode :=
		args.P, args.Tx, args.Blk, args.Pv, args.local, args.actionSize, args.hasContent, args.DisableMotion, args.fireWithMode
	showSendToQueue := hasContent && !pv.Creating.CreatingSession
	primaryLabel, primaryTooltip, defaultSteer := a.agentFollowUp(tx, blk)
	sendDraftWithMode := func(steerNow bool) {
		if pv.TransUI.Busy {
			return
		}
		text := pv.Draft
		fireWithMode(text, steerNow)
	}
	primaryIcon := kit.AgentQueueIcon
	if defaultSteer {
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
		OnStop: func() {
			a.AgentRequestStopTurn(blk.SessionID)
		},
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
			StopTooltip:    tx.AgentStop(),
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
	p, tx, blk, pv := args.P, args.Tx, args.Blk, args.Pv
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
	look := a.touchFollowUp(st.actionSize, args.wordless)
	ui.Row(c.Key("composer-running-actions-" + blk.ID)).Gap(look.gap).AlignItems(ui.Center).Shrink(0).Children(func() {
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
			a.AgentRequestStopTurn(blk.SessionID)
		})

		if st.showSendToQueue {
			queueBtn := ui.ButtonBase(c.Key("composer-queue-send-" + blk.ID)).
				Height(st.actionSize).MinWidth(st.actionSize).Radius(st.actionSize / 2).
				Center().Shrink(0).
				Label(st.primaryLabel).Tooltip(st.primaryTooltip)
			_, _, _ = queueBtn.PressedPointer()
			queueBtn.Children(func() {
				pill := ui.Row(c).Height(st.actionSize).Width(look.width(c, st.primaryLabel)).Radius(st.actionSize/2).
					Gap(touchFollowUpWordGap).Center().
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
					ui.Box(c).Size(kit.UIIconSize, kit.UIIconSize).Center().Shrink(0).Children(func() {
						primaryIcon.StandardView(c, p.AccentOnSolid)
					})
					if !look.wordless {
						ui.Text(c, st.primaryLabel).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
					}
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
		ui.Text(c, tx.SchedTaskThreadFreshDivider()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Tertiary).SingleLine().Shrink(0)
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
	title = citpkg.PromptDisplayText(title)
	firstLine := FirstSingleLine(citpkg.PromptDisplayText(item.Text))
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
			FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
			Label(agentproto.CleanSubagentResultPreview(title, 0))
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if kit.TouchHover(c, hdr) {
			hdr.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, hdr)
		hdr.Children(func() {
			kit.TdAutomateIcon.StandardView(c, p.Accent).Shrink(0)
			a.renderAgentLabelMarkdown(c, blockID, projectRoot, tx, title, p.Text).
				Grow(1).Shrink(1).MinWidth(0)
			ui.Box(c).Padding(1, 6).Radius(99).Background(p.Accent.Alpha(0.12)).Shrink(0).Children(func() {
				ui.Text(c, tx.SchedTaskPromptBadge()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
			})
			targetDeg := float32(0)
			if expanded {
				targetDeg = 90
			}
			deg := targetDeg
			if kit.MotionContextDisabled(c) {
				deg = hdr.Jump("sched-chev", targetDeg)
			} else {
				deg = hdr.AnimateTo("sched-chev", targetDeg, kit.MotionDisclosureAnimForMode(kit.MotionContextMode(c)))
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
				ui.Text(c, firstLine).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		}

		if expanded {
			wrap := kit.ApplyCollapseTransition(c, ui.Column(c.Key("sched-prompt-body-wrap-"+userKey)).FillWidth().MinWidth(0))
			wrap.Children(func() {
				ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
				body := ui.Box(c.Key("sched-prompt-body-"+userKey)).FillWidth().Padding(8, 14, 10, 14)
				a.renderAgentUserMessageBody(c, body, agentUserMsgBodyArgs{
					Tones: tones, P: p, Tx: tx, Sv: sv,
					Pv:       args.Pv,
					location: a.AgentMessageLocation(blockID, projectRoot), Item: item,
				})
			})
		}
	})
}
