package companion

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// CloseCompanionTab closes a tab inside a multi-tab companion pane or closes the whole pane if it is the last tab.
func (ctrl *Controller) CloseCompanionTab(blockID, targetSessionID string) {
	if ctrl == nil || blockID == "" {
		return
	}
	blk, ok := ctrl.host.BlockByID(blockID)
	if !ok {
		return
	}
	targetID := firstNonEmptyString(strings.TrimSpace(targetSessionID), blk.SessionID)
	sess, hasSess := ctrl.host.FindSession(targetID)
	closeSideChat := hasSess && sess.IsSideChat()

	if len(blk.SideChatTabs) <= 1 {
		if ctrl.CloseSideChatPaneBlock(blockID) {
			ctrl.host.RecordWorkspaceNav()
		}
		if closeSideChat {
			ctrl.DiscardUnusedSideChat(targetID)
		}
		return
	}

	idx := slices.Index(blk.SideChatTabs, targetID)
	kept := slices.DeleteFunc(slices.Clone(blk.SideChatTabs), func(id string) bool {
		return id == targetID
	})
	ctrl.host.SetBlockSideChatTabs(blockID, kept)
	if len(kept) == 0 {
		if ctrl.CloseSideChatPaneBlock(blockID) {
			ctrl.host.RecordWorkspaceNav()
		}
		if closeSideChat {
			ctrl.DiscardUnusedSideChat(targetID)
		}
		return
	}
	if blk.SessionID == targetID || !slices.Contains(kept, blk.SessionID) {
		nextIdx := min(max(0, idx), len(kept)-1)
		ctrl.host.ResetAndSwitchBlockSession(blockID, kept[nextIdx])
		ctrl.host.SyncAgentAttachments()
	}
	if closeSideChat {
		ctrl.DiscardUnusedSideChat(targetID)
	}
	ctrl.host.RecordWorkspaceNav()
	ctrl.host.InvalidateAllWindows()
}

// RenderCompanionTabStrip draws the multi-tab strip across shared sidechat/subagent splits.
func (ctrl *Controller) RenderCompanionTabStrip(c *ui.Context, args CompanionTabStripArgs) {
	if ctrl == nil || args.BlockID == "" {
		return
	}
	blk, ok := ctrl.host.BlockByID(args.BlockID)
	if !ok || len(blk.SideChatTabs) <= 1 {
		return
	}
	t, p, tones, tx, currentSess := args.Theme, args.Palette, args.Tones, args.Tx, args.Session
	surf := ctrl.host.AgentSurfaces(t, p)
	sep := surf.HeaderHairline
	if sep.A == 0 {
		sep = tones.CardBorder
	}
	strip := ui.Row(c.Key("companion-tabs-"+blk.ID)).FillWidth().Height(28).Shrink(0).
		Padding(0, 10).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(sep)
	strip.Children(func() {
		winID, _, hasWin := ctrl.host.WindowContainingBlock(blk.ID)
		for _, tabID := range blk.SideChatTabs {
			tabID := tabID
			tabSess, ok := ctrl.host.FindSession(tabID)
			if !ok {
				continue
			}
			selected := currentSess.ID == tabID
			label := strings.TrimSpace(citation.PromptDisplayText(tabSess.Title))
			if tabSess.IsSubagent() {
				label = FormatSubagentSessionTitle(tabSess)
			} else if label == "" && tabSess.IsSideChat() {
				label = tx.AgentSideChatFleeting()
			} else if label == "" {
				label = tx.AgentUntitledSession()
			}
			labelPlain := cleanAgentLabel(label)
			tabRow := ui.Row(c.Key("companion-tab-"+blk.ID+"-"+tabID)).Height(22).Padding(0, 4, 0, 7).
				Radius(6).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0)
			if selected {
				tabRow.Background(p.Accent.Alpha(0.12)).Border(0.75, p.Accent.Alpha(0.35))
			} else {
				tabRow.Background(tones.CardBg.Alpha(0.65)).Border(0.5, tones.CardBorder)
			}
			tabRow.Children(func() {
				btn := ui.ButtonBase(c.Key("companion-tab-btn-"+blk.ID+"-"+tabID)).Height(20).
					Padding(0, 2).Radius(4).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Label(labelPlain)
				if btn.Hovered() && !selected {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					if !tabSess.IsSideChat() {
						renderHelperMark(c, p, tones, helperSeedOf(&tabSess), agentproto.HelperStatus(&tabSess), 18)
					} else if need := ctrl.SideChatAttentionKind(tabSess); need != "" {
						dotColor := p.Info
						if need == "approval" {
							dotColor = p.Warning
						}
						kit.RenderStatusDot(c, 6, dotColor)
					}
					textCol := tones.Secondary
					if selected {
						textCol = p.Text
					}
					if md, ok := ctrl.renderAgentLine(c, blk.ID, label, textCol); ok {
						md.Grow(1).Shrink(1).MinWidth(0)
					} else {
						ui.Text(c, cleanAgentLabel(label)).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(textCol).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
				})
				btn.OnClick(func() {
					if hasWin {
						ctrl.ActivateSideChatTab(winID, blk.ID, tabID)
					}
				})

				xBtn := ui.ButtonBase(c.Key("companion-tab-close-"+blk.ID+"-"+tabID)).Size(16, 16).
					Radius(8).Center().Shrink(0).Label(tx.MenuClosePane())
				if xBtn.Hovered() {
					xBtn.Background(p.Hover)
				}
				xBtn.Children(func() {
					kit.CloseIcon.DrawView(c, 9, p.Muted, 0, false).AccessHidden(true)
				})
				xBtn.OnClick(func() {
					ctrl.CloseCompanionTab(blk.ID, tabID)
				})
			})
		}
	})
}

// RenderHelperHeader draws the header of what works for a chat, in the split
// beside it: a badge, its character, the title, the model, and actions. That is
// an engine's subagent, a workflow of an engine, or a helper with a chat.
func (ctrl *Controller) RenderHelperHeader(c *ui.Context, args HeaderArgs) {
	if ctrl == nil {
		return
	}
	p, tones, tx, blockID, sess, leafW, headerActionTone, showUnzoom, showClose :=
		args.Palette, args.Tones, args.Tx, args.BlockID, args.Session, args.LeafW, args.HeaderActionTone, args.ShowUnzoom, args.ShowClose
	parentID := sess.Lineage.ParentSessionID
	if !sess.IsSubagent() {
		parentID, _, _, _ = ctrl.host.BlockOwnerSlot(blockID)
	}
	parent, hasParent := ctrl.host.FindSession(parentID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = citation.PromptDisplayText(parent.Title)
		}
	}
	subStatus := agentproto.HelperStatus(&sess)
	if sess.Status == "running" && !agentproto.IsSubagentSettledStatus(subStatus) && subStatus != agentproto.SubagentStatusWaiting {
		subStatus = agentproto.SubagentStatusRunning
	}
	active := agentproto.IsSubagentActiveStatus(subStatus) || sess.Status == "running"

	narrow := leafW > 0 && leafW < 340
	btnSize := float32(24)
	if kit.UsesTouchControls(c) {
		btnSize = 36
	}
	actionGap := float32(4)
	if leafW > 0 && leafW < 280 {
		actionGap = 2
	}
	modelText := strings.TrimSpace(sess.EffectiveUserSelection().Model)
	showModel := modelText != "" && (leafW <= 0 || (!active && leafW >= 360) || (active && leafW >= 420))

	title := FormatSubagentSessionTitle(sess)
	badgeLabel := tx.AgentSubagentLabel()
	stopHint := tx.AgentSubagentStopHint()
	switch {
	case IsWorkflowSession(sess):
		badgeLabel = tx.AgentWorkflowLabel()
		stopHint = tx.AgentWorkflowStopHint()
	case !sess.IsSubagent():
		title = firstNonEmptyString(citation.PromptDisplayText(sess.Title), tx.AgentUntitledSession())
		badgeLabel = tx.HelperLabel()
		stopHint = tx.HelperStopHint()
	}

	// It is as tall as the header, so that it cuts off a long title and not what
	// a character has over its head.
	ui.Row(c.Key("subagent-hdr-title-" + blockID)).FillHeight().Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Clip().Children(func() {
		badge := ui.Box(c.Key("subagent-badge-"+blockID)).Padding(2, 7).Radius(99).
			Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).Shrink(0)
		badge.Children(func() {
			ui.Text(c, badgeLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
		})

		renderHelperMark(c, p, tones, helperSeedOf(&sess), subStatus, 18)

		if md, ok := ctrl.renderAgentLine(c, blockID, title, p.Text); ok {
			md.Grow(1).Shrink(1).MinWidth(0).Tooltip(cleanAgentLabel(title))
		} else {
			ui.Text(c, cleanAgentLabel(title)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(cleanAgentLabel(title))
		}

		if showModel {
			modelMaxW := float32(130)
			if leafW > 0 {
				modelMaxW = min(float32(130), max(float32(60), leafW*0.26))
			}
			ui.Text(c, modelText).FontSize(kit.FontCaption).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).MaxWidth(modelMaxW).Tooltip(modelText)
		}
	})

	ui.Row(c.Key("subagent-hdr-actions-" + blockID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		if active {
			stopBtn := ui.ButtonBase(c.Key("subagent-bar-stop-"+blockID)).Height(24).Padding(0, 8).Radius(6).
				Gap(4).AlignItems(ui.Center).Shrink(0).Label(tx.AgentSubagentStopAction()).Tooltip(stopHint)
			if stopBtn.Hovered() {
				stopBtn.Background(p.Danger.Alpha(0.12))
			}
			stopBtn.Children(func() {
				kit.AgentStopIcon.StandardView(c, p.Danger).Shrink(0)
				if !narrow {
					ui.Text(c, tx.AgentSubagentStopAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).SingleLine()
				}
			})
			stopBtn.OnClick(func() {
				ctrl.host.InterruptTurn(sess.ID)
				c.Services().Invalidate()
			})
		}

		if args.OnList != nil {
			label, icon := tx.HelperShowInList(), kit.AgentListPlusIcon
			if args.InList {
				label, icon = tx.HelperTakeOutOfList(), kit.AgentListMinusIcon
			}
			kit.LeafAction(c, p, headerActionTone, "helper-bar-list-"+blockID, icon, label, func() {
				args.OnList()
				c.Services().Invalidate()
			})
		}

		if hasParent && !narrow {
			parentBtn := ui.ButtonBase(c.Key("subagent-bar-parent-"+blockID)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
				Label(tx.AgentSubagentOpenParent()).Tooltip(tx.AgentSubagentOpenParent() + " · " + cleanAgentLabel(parentTitle))
			if parentBtn.Pressed() {
				parentBtn.Background(p.Pressed)
			} else if parentBtn.Hovered() {
				parentBtn.Background(p.Hover)
			}
			parentBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(c, headerActionTone)
			})
			parentBtn.OnClick(func() {
				ctrl.SubagentParentNavigate(parent, blockID)
				c.Services().Invalidate()
			})
		}

		if showUnzoom {
			kit.LeafAction(c, p, headerActionTone, "zoom-"+blockID, kit.UnzoomIcon, tx.LayoutUnzoom(), func() {
				ctrl.host.ToggleZoomBlock(blockID)
			})
		}

		if showClose {
			kit.LeafAction(c, p, headerActionTone, "subagent-bar-close-"+blockID, kit.CloseIcon, tx.MenuClosePane(), func() {
				if ctrl.CloseSideChatPaneBlock(blockID) {
					ctrl.host.RecordWorkspaceNav()
				}
			})
		}
	})
}

// RenderSubagentContextBanner draws the centered "Spawned by <parent>" pill above a subagent timeline.
func (ctrl *Controller) RenderSubagentContextBanner(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blockID string, sess agentproto.Session,
) {
	if ctrl == nil || !sess.IsSubagent() || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
		return
	}
	parent, hasParent := ctrl.host.FindSession(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = citation.PromptDisplayText(parent.Title)
		}
	}
	row := ui.Row(c.Key("subagent-spawned-by-"+blockID)).FillWidth().Padding(4, 0, 2, 0).
		Gap(6).AlignItems(ui.Center).Justify(ui.Center).MinWidth(0)
	row.Children(func() {
		SubagentProviderIcon(sess.EffectiveUserSelection().Model, sess.EffectiveEngine()).DrawView(c, 13, tones.Tertiary, 0, false).Shrink(0)
		ui.Text(c, tx.AgentSubagentSpawnedBy()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		if hasParent {
			parentBtn := ui.ButtonBase(c.Key("subagent-context-open-"+blockID)).
				Height(22).Padding(0, 6).Radius(6).MinWidth(0).Shrink(1).
				Label(cleanAgentLabel(parentTitle)).Tooltip(tx.AgentSubagentOpenParent())
			if parentBtn.Hovered() {
				parentBtn.Background(p.Hover)
			}
			parentBtn.Children(func() {
				if md, ok := ctrl.renderAgentLine(c, blockID, parentTitle, tones.Secondary); ok {
					md.Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, parentTitle).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				}
			})
			parentBtn.OnClick(func() {
				ctrl.SubagentParentNavigate(parent, blockID)
				c.Services().Invalidate()
			})
		} else {
			if md, ok := ctrl.renderAgentLine(c, blockID, parentTitle, tones.Tertiary); ok {
				md.Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, parentTitle).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
			}
		}
	})
}

// RenderProviderSubagentBar draws the autonomous-execution dock bar inside provider-native subagent panes.
func (ctrl *Controller) RenderProviderSubagentBar(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blockID string, sess agentproto.Session, paneW float32,
) {
	if ctrl == nil {
		return
	}
	rawSt := ""
	if sess.ProviderSubagent != nil {
		rawSt = sess.ProviderSubagent.Status
	}
	subStatus := firstNonEmptyString(rawSt, agentproto.SubagentStatusCompleted)
	if sess.Status == "running" && !agentproto.IsSubagentSettledStatus(subStatus) && subStatus != agentproto.SubagentStatusWaiting {
		subStatus = agentproto.SubagentStatusRunning
	}
	active := agentproto.IsSubagentActiveStatus(subStatus) || sess.Status == "running"
	sidePad := float32(16)
	colMaxW := ctrl.host.ChatColumnMaxWidth(paneW)
	insetStart, insetEnd := ctrl.host.ResolveChatLaneInsets(c, blockID, paneW, sidePad, colMaxW)
	rootID := ctrl.RootCompanionParentID(sess.ID)
	openTargetID := firstNonEmptyString(rootID, sess.Lineage.ParentSessionID)

	t := c.Theme()
	surf := ctrl.host.AgentSurfaces(t, p)
	disableMotion := ctrl.host.MotionDisabled(c)
	hasActions := openTargetID != "" || active
	stacked := hasActions && kit.NoticeCompactStack(c, paneW)
	rowH := kit.NoticeRowHeight(c)
	radius := rowH / 2
	if stacked {
		radius = 16
	}

	renderAvatarAndText := func(singleLine bool) {
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.RenderHelperFace(c, kit.HelperSeed(&sess), subStatus, 26)
			txt := ui.Text(c, tx.AgentSubagentRunsOnItsOwn()).FontSize(kit.FontLabel).TextColor(tones.Secondary).
				Grow(1).Shrink(1).MinWidth(0)
			if singleLine {
				txt.SingleLine().Ellipsis("…")
			}
		})
	}
	renderActions := func() {
		if openTargetID != "" {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "provider-subagent-parent-" + blockID,
				Label:         tx.AgentSubagentOpenParent(),
				Variant:       kit.NoticeActionNeutral,
				LeadingIcon:   &kit.ExternalOpenIcon,
				DisableMotion: disableMotion,
				OnClick: func() {
					ctrl.FocusSessionBlock(openTargetID)
					c.Services().Invalidate()
				},
			})
		}
		if active {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "provider-subagent-stop-" + blockID,
				Label:         tx.AgentSubagentStopAction(),
				Variant:       kit.NoticeActionDangerTint,
				LeadingIcon:   &kit.AgentStopIcon,
				DisableMotion: disableMotion,
				OnClick: func() {
					ctrl.host.InterruptTurn(sess.ID)
					c.Services().Invalidate()
				},
			})
		}
	}

	dock := ui.Row(c.Key("provider-subagent-dock-"+blockID)).FillWidth().Shrink(0).
		Padding(6, sidePad+insetEnd, 12, sidePad+insetStart).Justify(ui.Center)
	dock.Children(func() {
		if !stacked {
			card := ui.Row(c.Key("provider-subagent-bar-"+blockID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).
				MinHeight(rowH).Padding(6, 8, 6, 12).Gap(8).AlignItems(ui.Center)
			kit.ApplyNoticeSurface(card, c, kit.NoticeSurfaceOpts{
				Palette:    p,
				CardBorder: tones.CardBorder,
				BaseBg:     surf.PopoverBg,
				Tone:       kit.NoticeToneNeutral,
				Radius:     radius,
			})
			card.Children(func() {
				renderAvatarAndText(true)
				if hasActions {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(renderActions)
				}
			})
			return
		}
		card := ui.Column(c.Key("provider-subagent-bar-"+blockID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).
			Padding(8, 10, 8, 12).Gap(7)
		kit.ApplyNoticeSurface(card, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: tones.CardBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneNeutral,
			Radius:     radius,
		})
		card.Children(func() {
			renderAvatarAndText(false)
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(renderActions)
		})
	})
}
