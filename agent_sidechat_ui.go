package main

import (
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// renderCodexSideChatHeader renders a side chat pane's badge, title, parent
// link, and actions inside renderLeafBlock's shared header row.
func (a *app) renderAgentSideChatHeader(c *ui.Context, args agentCompanionHeaderArgs) {
	p, tx, blk, sess := args.p, args.tx, args.blk, args.sess
	parent, hasParent := a.agentFindSessionAny(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = parent.Title
		}
	}
	disableMotion := a.agentMotionDisabled(c)
	inRightPanel := a.rightPanelOwningSubBlock(blk.ID) != ""
	ui.Row(c.Key("sidechat-hdr-title-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Clip().Children(func() {
		badge := ui.Box(c.Key("sidechat-badge-"+blk.ID)).Padding(2, 7).Radius(99).
			Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).Shrink(0)
		if !disableMotion {
			badge.Transition(ui.ElementTransition{Width: true, Duration: 170 * time.Millisecond, Ease: kit.MotionEaseOut})
		}
		badge.Children(func() {
			label := tx.AgentSideChatFleeting()
			if sess.IsRetainedSideChat() {
				label = tx.AgentSideChatBranch()
			}
			ui.Text(c, label).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
		})

		if !inRightPanel {
			title := strings.TrimSpace(sess.Title)
			if title == "" {
				if sess.IsRetainedSideChat() {
					title = tx.AgentSideChatBranch()
				} else {
					title = tx.AgentSideChatFleeting()
				}
			}
			ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(p.Text).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(title)
		}
	})

	a.renderAgentSideChatHeaderActions(c, args, parent, hasParent, parentTitle)
}

func (a *app) renderAgentSideChatHeaderActions(c *ui.Context, args agentCompanionHeaderArgs, parent agentproto.Session, hasParent bool, parentTitle string) {
	p, tones, tx, wl, blk, sess, leafW, headerActionTone, showUnzoom, showClose :=
		args.p, args.tones, args.tx, args.wl, args.blk, args.sess, args.leafW, args.headerActionTone, args.showUnzoom, args.showClose
	narrow := leafW > 0 && leafW < 360
	disableMotion := a.agentMotionDisabled(c)
	btnSize := float32(24)
	if kit.UsesTouchControls(c) {
		btnSize = 38
	}
	actionGap := float32(4)
	if leafW > 0 && leafW < 280 {
		actionGap = 2
	}

	ui.Row(c.Key("sidechat-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		if hasParent && !narrow {
			parentBtn := ui.ButtonBase(c.Key("sidechat-parent-"+blk.ID)).Size(btnSize, btnSize).Radius(8).Center().Shrink(0).
				Label(parentTitle).Tooltip(tx.AgentSideChatParentHint() + " · " + parentTitle)
			if parentBtn.Pressed() {
				parentBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, parentBtn) {
				parentBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, parentBtn, 0.92, disableMotion)
			parentBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(c, headerActionTone)
			})
			parentBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agentFocusSessionBlock(parent.ID)
				c.Services().Invalidate()
			})
		}

		if !sess.IsRetainedSideChat() {
			promoteDisabled := sess.ID == ""
			promote := ui.ButtonBase(c.Key("sidechat-promote-"+blk.ID)).
				Size(btnSize, btnSize).Radius(8).Center().Shrink(0).Label(tx.AgentSideChatPromote()).
				Tooltip(tx.AgentSideChatPromoteHint()).
				Disabled(promoteDisabled)
			if !promoteDisabled {
				if promote.Pressed() {
					promote.Background(p.Pressed)
				} else if kit.TouchHover(c, promote) {
					promote.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, promote, 0.92, disableMotion)
			}
			promote.Children(func() {
				color := headerActionTone
				if promoteDisabled {
					color = tones.Tertiary.Alpha(0.55)
				}
				agentForkIcon.ActionView(c, color)
			})
			promote.OnClick(func() {
				if promoteDisabled {
					return
				}
				a.touchHapticMedium(c)
				a.agentPromoteSideChat(sess.ID)
				c.Services().Invalidate()
			})
		}

		bringBackReason := ""
		sideSV := a.agent.sessions[sess.ID]
		sideBusy := sess.HasActiveWork() || (sideSV != nil && (sideSV.status == "running" || len(sideSV.schedUI.queuedTurns) > 0))
		completedTurnID := ""
		if sess.SideChat != nil {
			completedTurnID = sess.SideChat.CompletedTurnID
		}
		hasFinishedReply := completedTurnID != "" || (sideSV != nil && sideSV.sideChatCompletedTurnID != "")
		if !hasParent {
			bringBackReason = tx.AgentSideChatParentMissing()
		} else if parent.SideChat != nil && parent.SideChat.MergeBackPending && parent.SideChat.MergeBackSourceSessionID != sess.ID {
			bringBackReason = tx.AgentSideChatBringBackAlreadyPending()
		} else if sideBusy || !hasFinishedReply {
			bringBackReason = tx.AgentSideChatBringBackEmpty()
		}
		bringBack := ui.ButtonBase(c.Key("sidechat-bringback-"+blk.ID)).
			Size(btnSize, btnSize).Radius(8).Center().Shrink(0).
			Label(tx.AgentSideChatBringBack()).
			Tooltip(firstNonEmptyString(bringBackReason, tx.AgentSideChatBringBackHint())).
			Disabled(bringBackReason != "")
		if bringBackReason == "" {
			if bringBack.Pressed() {
				bringBack.Background(p.Pressed)
			} else if kit.TouchHover(c, bringBack) {
				bringBack.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, bringBack, 0.92, disableMotion)
		}
		bringBack.Children(func() {
			color := headerActionTone
			if bringBackReason != "" {
				color = tones.Tertiary.Alpha(0.55)
			}
			kit.AddIcon.ActionView(c, color)
		})
		bringBack.OnClick(func() {
			if bringBackReason != "" {
				return
			}
			a.touchHapticSuccess(c)
			a.agentMergeBackSideChat(sess.ID)
			c.Services().Invalidate()
		})

		del := ui.ButtonBase(c.Key("sidechat-delete-"+blk.ID)).Size(btnSize, btnSize).Radius(8).Center().Shrink(0).
			Label(tx.AgentSideChatDelete()).Tooltip(tx.AgentSideChatDelete())
		if del.Pressed() {
			del.Background(p.Danger.Alpha(0.16))
		} else if kit.TouchHover(c, del) {
			del.Background(p.Danger.Alpha(0.10))
		}
		kit.ApplyTouchPressScale(c, del, 0.92, disableMotion)
		del.Children(func() {
			delTone := headerActionTone
			if kit.TouchHover(c, del) || del.Pressed() {
				delTone = p.Danger
			}
			kit.AgentTrashIcon.ActionView(c, delTone)
		})
		del.OnClick(func() {
			a.touchHapticWarning(c)
			if sess.ID == "" {
				if rpID := a.rightPanelOwningSubBlock(blk.ID); rpID != "" {
					if rp := a.paneMaps.rightPanels[rpID]; rp != nil {
						for _, s := range rp.surfaces {
							if s.SubBlockID == blk.ID {
								a.closeRightPanelSurface(rpID, rp, s.ID)
								break
							}
						}
					}
				}
				c.Services().Invalidate()
				return
			}
			a.agentRequestDeleteSideChat(sess)
			c.Services().Invalidate()
		})

		if showUnzoom {
			kit.LeafAction(c, p, headerActionTone, "zoom-"+blk.ID, kit.UnzoomIcon, tx.LayoutUnzoom(), func() {
				wl.toggleZoom(blk.ID)
			})
		}

		if showClose {
			kit.LeafAction(c, p, headerActionTone, "sidechat-close-"+blk.ID, kit.CloseIcon, tx.MenuClosePane(), func() {
				if a.closeSideChatPaneBlock(blk) {
					a.recordWorkspaceNav()
				}
			})
		}
	})
}

// renderCodexSideChatContextBanner shows T3's "Context from <parent>" system
// line centered at the top of a side chat's timeline and navigates back to the
// parent on click.
func (a *app) renderAgentSideChatContextBanner(c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages, blk *UIBlock, sess agentproto.Session) {
	if !sess.IsSideChat() || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
		return
	}
	parent, hasParent := a.agentFindSessionAny(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = parent.Title
		}
	}
	row := ui.Row(c.Key("sidechat-context-from-"+blk.ID)).FillWidth().Padding(4, 0, 2, 0).
		Gap(6).AlignItems(ui.Center).Justify(ui.Center).MinWidth(0)
	row.Children(func() {
		agentSideChatIcon.StandardView(c, tones.Tertiary).Shrink(0)
		ui.Text(c, tx.AgentSideChatContextFrom()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		if hasParent {
			btnH := float32(22)
			if kit.UsesTouchControls(c) {
				btnH = 34
			}
			parentBtn := ui.ButtonBase(c.Key("sidechat-context-open-"+blk.ID)).
				Height(btnH).Padding(0, 8).Radius(7).MinWidth(0).Shrink(1).AlignItems(ui.Center).
				Label(parentTitle).Tooltip(tx.AgentSideChatParentHint())
			if parentBtn.Pressed() {
				parentBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, parentBtn) {
				parentBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, parentBtn, 0.96, a.agentMotionDisabled(c))
			parentBtn.Children(func() {
				ui.Text(c, parentTitle).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			parentBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agentFocusSessionBlock(parent.ID)
				c.Services().Invalidate()
			})
		} else {
			ui.Text(c, parentTitle).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
		}
	})
}

// renderCodexSideChatWaitingBanner surfaces side chats waiting on approvals or
// questions at the end of the parent timeline, matching T3's childInputNowItem.
func (a *app) renderAgentSideChatWaitingBanner(c *ui.Context, p kit.Palette, tx locales.Messages, blk *UIBlock, sess agentproto.Session) {
	if sess.IsSideChat() || a.agentSideChatPendingRequestKind(sess) != "" {
		return
	}
	var waiting []agentproto.Session
	approvalCount := 0
	firstKind := ""
	for _, chat := range a.agentSideChatsFor(sess.ID) {
		kind := a.agentSideChatPendingRequestKind(chat)
		if kind == "" {
			continue
		}
		if len(waiting) == 0 {
			firstKind = kind
		}
		if kind == "approval" {
			approvalCount++
		}
		waiting = append(waiting, chat)
	}
	if len(waiting) == 0 {
		return
	}
	first := waiting[0]
	titleText := tx.AgentSideChatWaitingInput()
	actionLabel := tx.AgentSideChatOpenQuestion()
	if firstKind == "approval" {
		actionLabel = tx.AgentSideChatOpenApproval()
	}
	switch {
	case len(waiting) == 1 && approvalCount == 1:
		titleText = tx.AgentSideChatWaitingApproval()
	case len(waiting) > 1 && approvalCount == len(waiting):
		titleText = tx.AgentSideChatsWaitingApproval(len(waiting))
	case len(waiting) > 1 && approvalCount == 0:
		titleText = tx.AgentSideChatsWaitingInput(len(waiting))
	case len(waiting) > 1:
		titleText = tx.AgentSideChatsWaitingMixed(len(waiting))
	}
	bar := ui.Row(c.Key("sidechat-waiting-banner-"+blk.ID)).FillWidth().MinHeight(36).Padding(6, 10).Gap(8).
		AlignItems(ui.Center).Radius(10).
		Background(p.InfoContainer.Alpha(0.72)).Border(0.5, p.Info.Alpha(0.30))
	bar.Children(func() {
		kit.InfoIcon.StandardView(c, p.Info).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, titleText).FontSize(12).FontWeight(500).
				TextColor(p.InfoOnContainer).SingleLine().Ellipsis("…")
			ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(4).Children(func() {
				linkH := float32(20)
				if kit.UsesTouchControls(c) {
					linkH = 32
				}
				for _, chat := range waiting {
					title := firstNonEmptyString(strings.TrimSpace(chat.Title), tx.AgentSideChatFleeting())
					link := ui.ButtonBase(c.Key("sidechat-waiting-link-"+chat.ID)).
						MinHeight(linkH).Height(linkH).MinWidth(0).Padding(0, 6).Radius(6).
						AlignItems(ui.Center).Label(title).Tooltip(title)
					if link.Pressed() {
						link.Background(p.Pressed)
					} else if kit.TouchHover(c, link) {
						link.Background(p.Hover)
					}
					kit.ApplyTouchPressScale(c, link, 0.96, a.agentMotionDisabled(c))
					link.Children(func() {
						ui.Text(c, title).FontSize(11.5).TextColor(p.InfoOnContainer).SingleLine().Ellipsis("…")
					})
					link.OnClick(func() {
						a.touchHapticSelection(c)
						a.agentOpenSideChatPane(chat.ID, blk.ID)
					})
				}
			})
		})
		openBtnH := float32(24)
		if kit.UsesTouchControls(c) {
			openBtnH = 36
		}
		openBtn := ui.ButtonBase(c.Key("sidechat-waiting-open-"+blk.ID)).
			Height(openBtnH).Padding(0, 12).Radius(openBtnH / 2).Center().Shrink(0).
			Label(actionLabel)
		if openBtn.Pressed() {
			openBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, openBtn) {
			openBtn.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, openBtn, 0.95, a.agentMotionDisabled(c))
		openBtn.Children(func() {
			ui.Text(c, actionLabel).FontSize(11.5).FontWeight(500).TextColor(p.InfoOnContainer).SingleLine()
		})
		openBtn.OnClick(func() {
			a.touchHapticSelection(c)
			a.agentOpenSideChatPane(first.ID, blk.ID)
			c.Services().Invalidate()
		})
	})
}

// codexSideChatDeleteOverlay confirms permanent side-chat deletion before
// clearing its history, matching T3's confirmThreadDelete guard.
func (a *app) agentSideChatDeleteOverlay(c *ui.Context, t *ui.Theme, p kit.Palette) {
	state := &a.agent.mediaModals.sideChatDeleteConfirm
	if !state.open {
		return
	}
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)
	closeDialog := func() {
		state.open = false
		state.sessionID = ""
		state.title = ""
		a.invalidateAllWindows()
	}
	confirmDialog := func() {
		targetID := state.sessionID
		closeDialog()
		if targetID != "" {
			a.agentDeleteSession(targetID)
		}
	}
	ui.DialogBase(c.Key("sidechat-delete-confirm"), &state.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 380)
		panel.Column().
			Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.30)).
			Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: surf.PopoverBorder, desktopRadius: 14, topPad: 18, horizPad: 18, bottomPad: 18})
		if !state.open {
			return
		}
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "sidechat-delete-confirm", sheet: sheet, open: &state.open, onDismiss: closeDialog, baseAlpha: 0.36, borderColor: surf.PopoverBorder}) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, closeDialog)
		btnH := a.touchControlSize(c, 28)
		panel.Children(func() {
			ui.Text(c, tx.AgentSideChatDeleteConfirmTitle(state.title)).FontSize(14.5).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.AgentSideChatDeleteConfirmBody()).FontSize(12.5).TextColor(tones.Secondary)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "sidechat-delete-cancel", p, tx.AgentRollbackCancelAction()).
					MinHeight(btnH).OnClick(closeDialog)
				kit.SettingsDangerButton(c, "sidechat-delete-confirm-btn", p, tx.AgentSideChatDeleteConfirmAction()).
					MinHeight(btnH).OnClick(confirmDialog)
			})
		})
	})
}

// renderCodexMergeBackNotice tells the parent that a side chat's delta rides
// its next message.
func (a *app) renderAgentMergeBackNotice(c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages, blk *UIBlock, sess agentproto.Session) {
	if sess.SideChat == nil || !sess.SideChat.MergeBackPending {
		return
	}
	row := ui.Row(c.Key("sidechat-mergeback-"+blk.ID)).FillWidth().Height(28).Shrink(0).
		Padding(0, 12).Gap(7).AlignItems(ui.Center)
	row.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(p.Accent).Shrink(0)
		ui.Text(c, tx.AgentSideChatPendingMerge()).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
	})
}

func (a *app) agentSideChatPendingRequestKind(chat agentproto.Session) string {
	if sv := a.agent.sessions[chat.ID]; sv != nil && len(sv.pendingRequests) > 0 {
		for _, req := range sv.pendingRequests {
			if req.Kind != agentproto.PendingRequestUserInput {
				return "approval"
			}
		}
		return "input"
	}
	if chat.PendingApprovalCount > 0 {
		return "approval"
	}
	if chat.PendingCount > 0 {
		return "input"
	}
	return ""
}

func (a *app) agentSideChatAttentionKind(chat agentproto.Session) string {
	if kind := a.agentSideChatPendingRequestKind(chat); kind != "" {
		return kind
	}
	if chat.HasActiveWork() {
		return "running"
	}
	if sv := a.agent.sessions[chat.ID]; sv != nil && sv.status == "running" {
		return "running"
	}
	return ""
}
