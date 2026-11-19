package main

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

// renderCodexSideChatHeader renders a side chat pane's badge, title, parent
// link, and actions inside renderLeafBlock's shared header row.
func (a *app) renderAgentSideChatHeader(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	wl *workspaceLayout, blk *UIBlock, sess agentsvc.Session,
	leafW float32, headerActionTone ui.Color, showUnzoom, showClose bool,
) {
	parent, hasParent := a.agentFindSession(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = parent.Title
		}
	}
	narrow := leafW > 0 && leafW < 360
	veryNarrow := leafW > 0 && leafW < 300
	btnSize := float32(24)
	if usesTouchControls(c) {
		btnSize = 36
	}
	actionGap := float32(4)
	if leafW > 0 && leafW < 280 {
		actionGap = 2
	}

	ui.Row(c.Key("sidechat-hdr-title-"+blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Clip().Children(func() {
		badge := ui.Box(c.Key("sidechat-badge-"+blk.ID)).Padding(2, 7).Radius(99).
			Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).Shrink(0)
		badge.Children(func() {
			label := tx.AgentSideChatFleeting()
			if sess.IsRetainedSideChat() {
				label = tx.AgentSideChatBranch()
			}
			ui.Text(c, label).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
		})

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
	})

	ui.Row(c.Key("sidechat-hdr-actions-"+blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		if hasParent && !narrow {
			parentBtn := ui.ButtonBase(c.Key("sidechat-parent-"+blk.ID)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
				Label(parentTitle).Tooltip(tx.AgentSideChatParentHint() + " · " + parentTitle)
			if parentBtn.Pressed() {
				parentBtn.Background(p.Pressed)
			} else if parentBtn.Hovered() {
				parentBtn.Background(p.Hover)
			}
			parentBtn.Children(func() {
				externalOpenIcon.actionView(c, headerActionTone)
			})
			parentBtn.OnClick(func() {
				a.agentFocusSessionBlock(parent.ID)
				c.Services().Invalidate()
			})
		}

		if !sess.IsRetainedSideChat() {
			promote := ui.ButtonBase(c.Key("sidechat-promote-"+blk.ID)).
				Size(btnSize, btnSize).Radius(6).Center().Shrink(0).Label(tx.AgentSideChatPromote()).
				Tooltip(tx.AgentSideChatPromoteHint())
			if promote.Pressed() {
				promote.Background(p.Pressed)
			} else if promote.Hovered() {
				promote.Background(p.Hover)
			}
			promote.Children(func() {
				agentForkIcon.actionView(c, headerActionTone)
			})
			promote.OnClick(func() {
				a.agentPromoteSideChat(sess.ID)
				c.Services().Invalidate()
			})
		}

		bringBackReason := ""
		sideSV := a.agent.sessions[sess.ID]
		sideBusy := sess.Status == "running" || (sideSV != nil && (sideSV.status == "running" || len(sideSV.queuedTurns) > 0))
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
		bringBack := ui.ButtonBase(c.Key("sidechat-bringback-" + blk.ID)).
			Label(tx.AgentSideChatBringBack()).
			Tooltip(firstNonEmptyString(bringBackReason, tx.AgentSideChatBringBackHint())).
			Disabled(bringBackReason != "").Shrink(0)
		if veryNarrow {
			bringBack.Size(btnSize, btnSize).Radius(6).Center()
		} else {
			bringBack.Height(24).Padding(0, 8).Radius(6).Center()
		}
		if bringBack.Hovered() && bringBackReason == "" {
			bringBack.Background(p.Hover)
		}
		bringBack.Children(func() {
			color := tones.Secondary
			if bringBackReason != "" {
				color = tones.Tertiary
			}
			if veryNarrow {
				agentRollbackIcon.actionView(c, color)
			} else {
				ui.Text(c, tx.AgentSideChatBringBack()).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
			}
		})
		bringBack.OnClick(func() {
			if bringBackReason != "" {
				return
			}
			a.agentMergeBackSideChat(sess.ID)
			c.Services().Invalidate()
		})

		del := ui.ButtonBase(c.Key("sidechat-delete-"+blk.ID)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
			Label(tx.AgentSideChatDelete()).Tooltip(tx.AgentSideChatDelete())
		if del.Hovered() {
			del.Background(p.Danger.Alpha(0.10))
		}
		del.Children(func() {
			delTone := headerActionTone
			if del.Hovered() {
				delTone = p.Danger
			}
			agentTrashIcon.actionView(c, delTone)
		})
		del.OnClick(func() {
			a.agentRequestDeleteSideChat(sess)
			c.Services().Invalidate()
		})

		if showUnzoom {
			leafAction(c, p, headerActionTone, "zoom-"+blk.ID, unzoomIcon, tx.LayoutUnzoom(), func() {
				wl.toggleZoom(blk.ID)
			})
		}

		if showClose {
			leafAction(c, p, headerActionTone, "sidechat-close-"+blk.ID, closeIcon, tx.MenuClosePane(), func() {
				if a.closeSideChatPaneBlock(blk) {
					a.recordWorkspaceNav()
				}
			})
		}
	})
}

// renderCodexSideChatRow lists a parent's side chats and subagents above its
// composer so closed companion panes stay reachable in one click.
func (a *app) renderAgentSideChatRow(c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, sess agentsvc.Session) {
	chats := a.agentSideChatsFor(sess.ID)
	subs := a.agentSubagentsFor(sess.ID)
	if len(chats) == 0 && len(subs) == 0 {
		return
	}
	wl := a.ensureLayout()
	row := ui.Row(c.Key("sidechat-row-"+blk.ID)).FillWidth().Shrink(0).
		Padding(0, 12).Gap(6).GapY(4).AlignItems(ui.Center).Wrap()
	row.Children(func() {
		if len(chats) > 0 {
			ui.Text(c, tx.AgentSideChatRowLabel()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		for _, chat := range chats {
			chat := chat
			label := strings.TrimSpace(chat.Title)
			if label == "" {
				if chat.IsRetainedSideChat() {
					label = tx.AgentSideChatBranch()
				} else {
					label = tx.AgentSideChatFleeting()
				}
			}
			pane := wl.Blocks[a.agentSideChatBlockFor(chat.ID)]
			active := pane != nil && pane.SessionID == chat.ID
			chip := ui.ButtonBase(c.Key("sidechat-chip-"+blk.ID+"-"+chat.ID)).
				Height(22).Padding(0, 8).Radius(11).Gap(5).AlignItems(ui.Center).
				Label(label).Tooltip(label)
			if chip.Hovered() {
				chip.Background(p.Hover)
			} else if active {
				chip.Background(p.Accent.Alpha(0.10))
			} else {
				chip.Background(tones.CardBg)
			}
			if active {
				chip.Current(ui.CurrentItem).Border(0.75, p.Accent.Alpha(0.38))
			} else {
				chip.Border(0.5, tones.CardBorder)
			}
			chip.Children(func() {
				if need := a.agentSideChatAttentionKind(chat); need != "" {
					dotColor := p.Info
					if need == "approval" {
						dotColor = p.Warning
					}
					ui.Box(c.Key("sidechat-dot-"+chat.ID)).Size(5, 5).Radius(2.5).
						Background(dotColor).Shrink(0)
				}
				if chat.IsRetainedSideChat() {
					agentForkIcon.standardView(c, tones.Tertiary).Shrink(0)
				}
				ui.Text(c, label).FontSize(10.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			chip.OnClick(func() {
				a.agentOpenSideChatPane(chat.ID, blk.ID)
				c.Services().Invalidate()
			})
		}
		add := ui.ButtonBase(c.Key("sidechat-add-"+blk.ID)).
			Size(24, 22).Radius(11).Center().Shrink(0).Label(tx.AgentSideChatNew()).
			Tooltip(tx.AgentSideChatNewHint())
		if add.Hovered() {
			add.Background(p.Hover)
		}
		add.Children(func() {
			newTabIcon.standardView(c, tones.Tertiary)
		})
			add.OnClick(func() {
				a.agentStartSideChat(blk.ID, "")
				c.Services().Invalidate()
			})
		}
		if len(subs) > 0 {
			ui.Text(c, tx.AgentSubagentRowLabel()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Shrink(0)
			for _, sub := range subs {
				sub := sub
				subPath, subRole, subSt := "", "", ""
				if sub.ProviderSubagent != nil {
					subPath = sub.ProviderSubagent.AgentPath
					subRole = sub.ProviderSubagent.Role
					subSt = sub.ProviderSubagent.Status
				}
				label := agentsvc.FormatSubagentDisplayTitle(subPath, subRole, sub.Title, sub.ActiveNativeThreadID())
				pane := wl.Blocks[a.agentSideChatBlockFor(sub.ID)]
				active := pane != nil && pane.SessionID == sub.ID
				subStatus := firstNonEmptyString(subSt, agentsvc.SubagentStatusCompleted)
				chip := ui.ButtonBase(c.Key("subagent-chip-"+blk.ID+"-"+sub.ID)).
					Height(22).Padding(0, 8).Radius(11).Gap(5).AlignItems(ui.Center).
					Label(label).Tooltip(tx.AgentSubagentOpenHint() + " · " + agentSubagentStatusLabel(tx, subStatus))
				if chip.Hovered() {
					chip.Background(p.Hover)
				} else if active {
					chip.Background(p.Accent.Alpha(0.10))
				} else {
					chip.Background(tones.CardBg)
				}
				if active {
					chip.Current(ui.CurrentItem).Border(0.75, p.Accent.Alpha(0.38))
				} else {
					chip.Border(0.5, tones.CardBorder)
				}
				chip.Children(func() {
					ui.Box(c.Key("subagent-dot-"+sub.ID)).Size(5, 5).Radius(2.5).
						Background(agentSubagentStatusTone(p, tones, subStatus)).Shrink(0)
					ui.Text(c, label).FontSize(10.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				})
				chip.OnClick(func() {
					a.agentOpenSubagentPane(sub.ID, blk.ID)
					c.Services().Invalidate()
				})
			}
		}
	})
}

// renderCodexSideChatContextBanner shows T3's "Context from <parent>" header at
// the top of a side chat's timeline and navigates back to the parent on click.
func (a *app) renderAgentSideChatContextBanner(c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, sess agentsvc.Session) {
	if !sess.IsSideChat() || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
		return
	}
	parent, hasParent := a.agentFindSession(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = parent.Title
		}
	}
	row := ui.Row(c.Key("sidechat-context-from-"+blk.ID)).FillWidth().Padding(4, 0, 2, 0).
		Gap(6).AlignItems(ui.Center).MinWidth(0)
	row.Children(func() {
		agentSideChatIcon.standardView(c, tones.Tertiary).Shrink(0)
		ui.Text(c, tx.AgentSideChatContextFrom()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		if hasParent {
			parentBtn := ui.ButtonBase(c.Key("sidechat-context-open-"+blk.ID)).
				Height(22).Padding(0, 6).Radius(6).MinWidth(0).Shrink(1).
				Label(parentTitle).Tooltip(tx.AgentSideChatParentHint())
			if parentBtn.Hovered() {
				parentBtn.Background(p.Hover)
			}
			parentBtn.Children(func() {
				ui.Text(c, parentTitle).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			parentBtn.OnClick(func() {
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
func (a *app) renderAgentSideChatWaitingBanner(c *ui.Context, p uiPalette, tx locales.Messages, blk *UIBlock, sess agentsvc.Session) {
	if sess.IsSideChat() || a.agentSideChatPendingRequestKind(sess) != "" {
		return
	}
	var waiting []agentsvc.Session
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
		infoIcon.standardView(c, p.Info).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, titleText).FontSize(12).FontWeight(500).
				TextColor(p.InfoOnContainer).SingleLine().Ellipsis("…")
			ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(4).Children(func() {
				for _, chat := range waiting {
					title := firstNonEmptyString(strings.TrimSpace(chat.Title), tx.AgentSideChatFleeting())
					link := ui.ButtonBase(c.Key("sidechat-waiting-link-"+chat.ID)).
						MinHeight(20).Height(20).MinWidth(0).Padding(0, 4).Radius(4).
						AlignItems(ui.Center).Label(title).Tooltip(title)
					if link.Hovered() {
						link.Background(p.Hover)
					}
					link.Children(func() {
						ui.Text(c, title).FontSize(11.5).TextColor(p.InfoOnContainer).SingleLine().Ellipsis("…")
					})
					link.OnClick(func() { a.agentOpenSideChatPane(chat.ID, blk.ID) })
				}
			})
		})
		openBtn := ui.ButtonBase(c.Key("sidechat-waiting-open-"+blk.ID)).
			Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Label(actionLabel)
		if openBtn.Hovered() {
			openBtn.Background(p.Hover)
		}
		openBtn.Children(func() {
			ui.Text(c, actionLabel).FontSize(11.5).FontWeight(500).TextColor(p.InfoOnContainer).SingleLine()
		})
		openBtn.OnClick(func() {
			a.agentOpenSideChatPane(first.ID, blk.ID)
			c.Services().Invalidate()
		})
	})
}

// codexSideChatDeleteOverlay confirms permanent side-chat deletion before
// clearing its history, matching T3's confirmThreadDelete guard.
func (a *app) agentSideChatDeleteOverlay(c *ui.Context, t *ui.Theme, p uiPalette) {
	state := &a.agent.sideChatDeleteConfirm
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
		a.styleAdaptiveDialogPanel(c, panel, sheet, surf.PopoverBorder, 14, 18, 18, 18)
		if !state.open {
			return
		}
		if a.bindAdaptiveSheetGesture(c, "sidechat-delete-confirm", sheet, &state.open, closeDialog, backdrop, panel, 0.36, surf.PopoverBorder) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, closeDialog)
		btnH := a.touchControlSize(c, 28)
		panel.Children(func() {
			ui.Text(c, tx.AgentSideChatDeleteConfirmTitle(state.title)).FontSize(14.5).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.AgentSideChatDeleteConfirmBody()).FontSize(12.5).TextColor(tones.Secondary)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				settingsButton(c, "sidechat-delete-cancel", p, tx.AgentRollbackCancelAction()).
					MinHeight(btnH).OnClick(closeDialog)
				settingsDangerButton(c, "sidechat-delete-confirm-btn", p, tx.AgentSideChatDeleteConfirmAction()).
					MinHeight(btnH).OnClick(confirmDialog)
			})
		})
	})
}

// renderCodexMergeBackNotice tells the parent that a side chat's delta rides
// its next message.
func (a *app) renderAgentMergeBackNotice(c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, sess agentsvc.Session) {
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

func (a *app) agentSideChatPendingRequestKind(chat agentsvc.Session) string {
	if sv := a.agent.sessions[chat.ID]; sv != nil && len(sv.pendingRequests) > 0 {
		for _, req := range sv.pendingRequests {
			if req.Kind != agentsvc.PendingRequestUserInput {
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

func (a *app) agentSideChatAttentionKind(chat agentsvc.Session) string {
	if kind := a.agentSideChatPendingRequestKind(chat); kind != "" {
		return kind
	}
	if chat.Status == "running" {
		return "running"
	}
	if sv := a.agent.sessions[chat.ID]; sv != nil && sv.status == "running" {
		return "running"
	}
	return ""
}
