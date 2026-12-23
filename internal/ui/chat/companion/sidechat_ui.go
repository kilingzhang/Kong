package companion

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderSideChatHeader draws the sidechat pane badge, title, and header action buttons.
func (ctrl *Controller) RenderSideChatHeader(c *ui.Context, args HeaderArgs) {
	if ctrl == nil {
		return
	}
	p, tx, blockID, sess := args.Palette, args.Tx, args.BlockID, args.Session
	parent, hasParent := ctrl.host.FindSessionAny(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = citation.PromptDisplayText(parent.Title)
		}
	}
	disableMotion := ctrl.host.MotionDisabled(c)
	inRightPanel := ctrl.host.RightPanelOwningSubBlock(blockID) != ""
	ui.Row(c.Key("sidechat-hdr-title-" + blockID)).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Clip().Children(func() {
		if inRightPanel {
			ctrl.renderSideChatParentContext(c, args, parent, hasParent, parentTitle)
			return
		}
		badge := ui.Box(c.Key("sidechat-badge-"+blockID)).Padding(2, 7).Radius(99).
			Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).Shrink(0)
		if !disableMotion {
			badge.Transition(ui.ElementTransition{Width: true, Duration: 170 * time.Millisecond, Ease: kit.MotionEaseOut})
		}
		badge.Children(func() {
			ui.Text(c, tx.AgentSideChatFleeting()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
		})

		if !inRightPanel {
			title := citation.PromptDisplayText(sess.Title)
			if title == "" {
				title = tx.AgentSideChatFleeting()
			}
			if md, ok := ctrl.renderAgentLine(c, blockID, title, p.Text); ok {
				md.Grow(1).Shrink(1).MinWidth(0).Tooltip(cleanAgentLabel(title))
			} else {
				ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(cleanAgentLabel(title))
			}
		}
	})

	ctrl.renderSideChatHeaderActions(c, args, parent, hasParent, parentTitle)
}

func (ctrl *Controller) renderSideChatParentContext(c *ui.Context, args HeaderArgs, parent agentproto.Session, hasParent bool, parentTitle string) {
	tones, tx, blockID := args.Tones, args.Tx, args.BlockID
	ui.Row(c.Key("sidechat-parent-context-" + blockID)).Grow(1).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
		kit.AgentSideChatIcon.StandardView(c, tones.Tertiary).Shrink(0)
		ui.Text(c, tx.AgentSideChatFromLabel()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		if !hasParent {
			ui.Text(c, parentTitle).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
			return
		}
		btnH := float32(22)
		if kit.UsesTouchControls(c) {
			btnH = 30
		}
		parentLabel := cleanAgentLabel(parentTitle)
		btn := ui.ButtonBase(c.Key("sidechat-parent-open-"+blockID)).
			MinHeight(btnH).Height(btnH).Padding(0, 6).Radius(6).MinWidth(0).Shrink(1).AlignItems(ui.Center).
			Label(tx.AgentSideChatFromParent(parentLabel)).Tooltip(tx.AgentSideChatParentHint() + " · " + parentLabel)
		if btn.Pressed() {
			btn.Background(args.Palette.Pressed)
		} else if kit.TouchHover(c, btn) {
			btn.Background(args.Palette.Hover)
		}
		kit.ApplyTouchPressScale(c, btn, 0.97, ctrl.host.MotionDisabled(c))
		btn.Children(func() {
			if md, ok := ctrl.renderAgentLine(c, blockID, parentTitle, tones.Secondary); ok {
				md.Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, parentTitle).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
			}
		})
		btn.OnClick(func() {
			ctrl.host.TouchHapticSelection(c)
			ctrl.FocusSessionBlock(parent.ID)
			c.Services().Invalidate()
		})
	})
}

func (ctrl *Controller) renderSideChatHeaderActions(c *ui.Context, args HeaderArgs, parent agentproto.Session, hasParent bool, parentTitle string) {
	p, tones, tx, blockID, sess, leafW, headerActionTone, showUnzoom, showClose :=
		args.Palette, args.Tones, args.Tx, args.BlockID, args.Session, args.LeafW, args.HeaderActionTone, args.ShowUnzoom, args.ShowClose
	narrow := leafW > 0 && leafW < 360
	disableMotion := ctrl.host.MotionDisabled(c)
	btnSize := float32(24)
	if kit.UsesTouchControls(c) {
		btnSize = 38
	}
	actionGap := float32(4)
	if leafW > 0 && leafW < 280 {
		actionGap = 2
	}

	ui.Row(c.Key("sidechat-hdr-actions-" + blockID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		if hasParent && !narrow && ctrl.host.RightPanelOwningSubBlock(blockID) == "" {
			parentLabel := cleanAgentLabel(parentTitle)
			parentBtn := ui.ButtonBase(c.Key("sidechat-parent-"+blockID)).Size(btnSize, btnSize).Radius(8).Center().Shrink(0).
				Label(parentLabel).Tooltip(tx.AgentSideChatParentHint() + " · " + parentLabel)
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
				ctrl.host.TouchHapticSelection(c)
				ctrl.FocusSessionBlock(parent.ID)
				c.Services().Invalidate()
			})
		}

		promotePending := sess.ID != "" && ctrl.host.IsPendingAction(c, "sidechat_promote", sess.ID)
		promoteDisabled := sess.ID == "" || promotePending
		promote := ui.ButtonBase(c.Key("sidechat-promote-"+blockID)).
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
			kit.AgentForkIcon.ActionView(c, color)
		})
		promote.OnClick(func() {
			if promoteDisabled {
				return
			}
			ctrl.host.TouchHapticMedium(c)
			ctrl.PromoteSideChat(sess.ID)
			c.Services().Invalidate()
		})

		bringBackReason := ""
		sideSnap := ctrl.host.SessionViewSnapshot(sess.ID)
		sideBusy := sess.HasActiveWork() || (sideSnap.Status == "running" || sideSnap.QueuedTurnCount > 0)
		completedTurnID := ""
		if sess.SideChat != nil {
			completedTurnID = sess.SideChat.CompletedTurnID
		}
		hasFinishedReply := completedTurnID != "" || sideSnap.SideChatCompletedTurnID != ""
		if !hasParent {
			bringBackReason = tx.AgentSideChatParentMissing()
		} else if parent.SideChat != nil && parent.SideChat.MergeBackPending && parent.SideChat.MergeBackSourceSessionID != sess.ID {
			bringBackReason = tx.AgentSideChatBringBackAlreadyPending()
		} else if sideBusy || !hasFinishedReply {
			bringBackReason = tx.AgentSideChatBringBackEmpty()
		}
		bringBackPending := sess.ID != "" && ctrl.host.IsPendingAction(c, "sidechat_merge_back", sess.ID)
		bringBackDisabled := bringBackReason != "" || bringBackPending
		bringBack := ui.ButtonBase(c.Key("sidechat-bringback-"+blockID)).
			Size(btnSize, btnSize).Radius(8).Center().Shrink(0).
			Label(tx.AgentSideChatBringBack()).
			Tooltip(firstNonEmptyString(bringBackReason, tx.AgentSideChatBringBackHint())).
			Disabled(bringBackDisabled)
		if !bringBackDisabled {
			if bringBack.Pressed() {
				bringBack.Background(p.Pressed)
			} else if kit.TouchHover(c, bringBack) {
				bringBack.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, bringBack, 0.92, disableMotion)
		}
		bringBack.Children(func() {
			color := headerActionTone
			if bringBackDisabled {
				color = tones.Tertiary.Alpha(0.55)
			}
			kit.ImgEditUndoIcon.ActionView(c, color)
		})
		bringBack.OnClick(func() {
			if bringBackDisabled {
				return
			}
			ctrl.host.TouchHapticSuccess(c)
			ctrl.MergeBackSideChat(sess.ID)
			c.Services().Invalidate()
		})

		del := ui.ButtonBase(c.Key("sidechat-delete-"+blockID)).Size(btnSize, btnSize).Radius(8).Center().Shrink(0).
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
			ctrl.host.TouchHapticWarning(c)
			if sess.ID == "" {
				ctrl.host.CloseRightPanelForSubBlock(blockID)
				c.Services().Invalidate()
				return
			}
			ctrl.RequestDeleteSideChat(sess)
			c.Services().Invalidate()
		})

		if showUnzoom {
			kit.LeafAction(c, p, headerActionTone, "zoom-"+blockID, kit.UnzoomIcon, tx.LayoutUnzoom(), func() {
				ctrl.host.ToggleZoomBlock(blockID)
			})
		}

		if showClose {
			kit.LeafAction(c, p, headerActionTone, "sidechat-close-"+blockID, kit.CloseIcon, tx.MenuClosePane(), func() {
				if ctrl.CloseSideChatPaneBlock(blockID) {
					ctrl.host.RecordWorkspaceNav()
				}
			})
		}
	})
}

// RenderSideChatContextBanner renders the centered "Context from <parent>" header line inside a sidechat timeline.
func (ctrl *Controller) RenderSideChatContextBanner(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID string, sess agentproto.Session) {
	if ctrl == nil || !sess.IsSideChat() || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
		return
	}
	parent, hasParent := ctrl.host.FindSessionAny(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = citation.PromptDisplayText(parent.Title)
		}
	}
	row := ui.Row(c.Key("sidechat-context-from-"+blockID)).FillWidth().Padding(4, 0, 2, 0).
		Gap(6).AlignItems(ui.Center).Justify(ui.Center).MinWidth(0)
	row.Children(func() {
		kit.AgentSideChatIcon.StandardView(c, tones.Tertiary).Shrink(0)
		ui.Text(c, tx.AgentSideChatContextFrom()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		if hasParent {
			btnH := float32(22)
			if kit.UsesTouchControls(c) {
				btnH = 34
			}
			parentBtn := ui.ButtonBase(c.Key("sidechat-context-open-"+blockID)).
				Height(btnH).Padding(0, 8).Radius(7).MinWidth(0).Shrink(1).AlignItems(ui.Center).
				Label(cleanAgentLabel(parentTitle)).Tooltip(tx.AgentSideChatParentHint())
			if parentBtn.Pressed() {
				parentBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, parentBtn) {
				parentBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, parentBtn, 0.96, ctrl.host.MotionDisabled(c))
			parentBtn.Children(func() {
				if md, ok := ctrl.renderAgentLine(c, blockID, parentTitle, tones.Secondary); ok {
					md.Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, parentTitle).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				}
			})
			parentBtn.OnClick(func() {
				ctrl.host.TouchHapticSelection(c)
				ctrl.FocusSessionBlock(parent.ID)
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

// SideChatHeaderShowsParentContext reports whether the side chat header already
// names the parent thread. The timeline banner repeats that context, so callers
// can skip it when the header carries the same information.
func (ctrl *Controller) SideChatHeaderShowsParentContext(blockID string) bool {
	if ctrl == nil || blockID == "" {
		return false
	}
	return ctrl.host.RightPanelOwningSubBlock(blockID) != ""
}

// RenderSideChatWaitingBanner renders the waiting-for-approval/input banner at the bottom of a parent chat timeline.
func (ctrl *Controller) RenderSideChatWaitingBanner(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, sess agentproto.Session) {
	if ctrl == nil || sess.IsSideChat() || ctrl.SideChatPendingRequestKind(sess) != "" {
		return
	}
	var waiting []agentproto.Session
	approvalCount := 0
	firstKind := ""
	for _, chat := range ctrl.SideChatsFor(sess.ID) {
		kind := ctrl.SideChatPendingRequestKind(chat)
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
	t := c.Theme()
	surf := ctrl.host.AgentSurfaces(t, p)
	tones := ctrl.host.ChatTones(t, p)
	disableMotion := ctrl.host.MotionDisabled(c)
	stacked := kit.NoticeCompactStack(c, 0)

	var bar ui.Element
	if stacked {
		bar = ui.Column(c.Key("sidechat-waiting-banner-" + blockID + "-" + sess.ID))
	} else {
		bar = ui.Row(c.Key("sidechat-waiting-banner-" + blockID + "-" + sess.ID))
	}
	dismiss := kit.NoticeDismissAction(bar, struct {
		firstID   string
		approvals int
		waiting   int
	}{first.ID, approvalCount, len(waiting)})
	if dismiss == nil {
		return
	}
	style := kit.ApplyNoticeSurface(bar, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: tones.CardBorder,
		BaseBg:     surf.PopoverBg,
		Tone:       kit.NoticeToneNeutral,
		Radius:     16,
	})
	renderDot := func() {
		kit.RenderPixelStateDot(c, 6, p.Accent, p.Accent.Mix(ui.Hex("#ffffff"), 0.30), false, disableMotion)
	}
	renderLinks := func() {
		linkH := float32(22)
		if kit.UsesTouchControls(c) {
			linkH = 26
		}
		for _, chat := range waiting {
			title := firstNonEmptyString(strings.TrimSpace(chat.Title), tx.AgentSideChatFleeting())
			titleLabel := cleanAgentLabel(title)
			link := ui.ButtonBase(c.Key("sidechat-waiting-link-"+chat.ID)).
				MinHeight(linkH).Height(linkH).MinWidth(0).Padding(0, 8).Radius(linkH/2).
				AlignItems(ui.Center).Border(0.5, tones.CardBorder).Label(titleLabel).Tooltip(titleLabel)
			if link.Pressed() {
				link.Background(p.Pressed)
			} else if kit.TouchHover(c, link) {
				link.Background(p.Hover)
			} else {
				link.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.08, 0.05)))
			}
			kit.ApplyTouchPressScale(c, link, 0.96, disableMotion)
			link.Children(func() {
				if md, ok := ctrl.renderAgentLine(c, blockID, title, tones.Secondary); ok {
					md.Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, cleanAgentLabel(title)).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				}
			})
			link.OnClick(func() {
				ctrl.host.TouchHapticSelection(c)
				ctrl.OpenSideChatPane(chat.ID, blockID)
			})
		}
	}
	renderOpen := func() {
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    tones.CardBorder,
			Key:           "sidechat-waiting-open-" + blockID,
			Label:         actionLabel,
			Variant:       kit.NoticeActionAccentTint,
			DisableMotion: disableMotion,
			OnClick: func() {
				ctrl.OpenSideChatPane(first.ID, blockID)
				c.Services().Invalidate()
			},
		})
	}

	if !stacked {
		bar.FillWidth().MinHeight(kit.NoticeRowHeight(c)).Padding(6, 6, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
		bar.Children(func() {
			renderDot()
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, titleText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
					TextColor(style.Text).SingleLine().Ellipsis("…")
				ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(4).Children(renderLinks)
			})
			renderOpen()
			kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
		})
		return
	}

	bar.FillWidth().Padding(6, 7, 7, 12).Gap(6).MinWidth(0)
	bar.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
			renderDot()
			ui.Text(c, titleText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
				TextColor(style.Text).Grow(1).MinWidth(0)
			kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
		})
		ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().Gap(4).AlignItems(ui.Center).Children(renderLinks)
			renderOpen()
		})
	})
}

// RenderSideChatDeleteOverlay draws the sidechat delete confirmation dialog when open.
func (ctrl *Controller) RenderSideChatDeleteOverlay(c *ui.Context, t *ui.Theme, p kit.Palette) {
	if ctrl == nil {
		return
	}
	state := ctrl.host.SideChatDeleteConfirm()
	if state == nil || !state.Open {
		return
	}
	tx := ctrl.host.Tx(c)
	tones := ctrl.host.ChatTones(t, p)
	surf := ctrl.host.AgentSurfaces(t, p)
	closeDialog := func() {
		state.Open = false
		state.SessionID = ""
		state.Title = ""
		ctrl.host.InvalidateAllWindows()
	}
	confirmDialog := func() {
		targetID := state.SessionID
		closeDialog()
		if targetID != "" {
			ctrl.host.DeleteSession(targetID)
		}
	}
	ui.DialogBase(c.Key("sidechat-delete-confirm"), &state.Open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet := ctrl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 380)
		panel.Column().
			Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.30)).
			Gap(12).Clip()
		ctrl.host.StyleAdaptiveDialogPanel(c, panel, AdaptivePanelOpts{
			Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if !state.Open {
			return
		}
		if ctrl.host.BindAdaptiveSheetGesture(c, backdrop, panel, SheetGestureOpts{
			Key: "sidechat-delete-confirm", Sheet: sheet, Open: &state.Open, OnDismiss: closeDialog, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder,
		}) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, closeDialog)
		btnH := ctrl.host.TouchControlSize(c, 28)
		panel.Children(func() {
			title := tx.AgentSideChatDeleteConfirmTitle(state.Title)
			if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
				Source: title, Tone: p.Text, ToneOverride: true, MaxLines: 3,
			}); ok {
				md.FillWidth().MinWidth(0)
			} else {
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
			}
			ui.Text(c, tx.AgentSideChatDeleteConfirmBody()).FontSize(kit.FontBody).TextColor(tones.Secondary)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "sidechat-delete-cancel", p, tx.AgentRollbackCancelAction()).
					MinHeight(btnH).OnClick(closeDialog)
				kit.SettingsDangerButton(c, "sidechat-delete-confirm-btn", p, tx.AgentSideChatDeleteConfirmAction()).
					MinHeight(btnH).OnClick(confirmDialog)
			})
		})
	})
}

// RenderMergeBackNotice displays a pending merge-back status indicator above the parent composer.
func (ctrl *Controller) RenderMergeBackNotice(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID string, sess agentproto.Session) {
	if sess.SideChat == nil || !sess.SideChat.MergeBackPending {
		return
	}
	row := ui.Row(c.Key("sidechat-mergeback-"+blockID+"-"+sess.ID)).FillWidth().MinHeight(28).Shrink(0).
		Padding(0, 10).Gap(7).AlignItems(ui.Center).
		Radius(8).Background(p.Accent.Alpha(0.08)).Border(0.5, p.Accent.Alpha(0.18))
	row.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(p.Accent).Shrink(0)
		ui.Text(c, tx.AgentSideChatPendingMerge()).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		sourceID := strings.TrimSpace(sess.SideChat.MergeBackSourceSessionID)
		undo := ui.ButtonBase(c.Key("sidechat-mergeback-undo-"+blockID)).MinHeight(22).Padding(0, 8).Radius(6).Center().Shrink(0).
			Label(tx.AgentSideChatBringBackUndo()).Tooltip(tx.AgentSideChatBringBackUndo()).
			Disabled(sourceID == "")
		if undo.Pressed() {
			undo.Background(p.Pressed)
		} else if kit.TouchHover(c, undo) {
			undo.Background(p.Hover)
		}
		undo.Children(func() {
			ui.Text(c, tx.AgentSideChatBringBackUndo()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
		})
		undo.OnClick(func() {
			if sourceID == "" {
				return
			}
			ctrl.host.TouchHapticSelection(c)
			ctrl.CancelMergeBackSideChat(sourceID)
			c.Services().Invalidate()
		})
	})
}

// SideChatPendingRequestKind reports "approval", "input", or "" for chat's pending requests.
func (ctrl *Controller) SideChatPendingRequestKind(chat agentproto.Session) string {
	if ctrl != nil {
		snap := ctrl.host.SessionViewSnapshot(chat.ID)
		if len(snap.PendingRequests) > 0 {
			for _, req := range snap.PendingRequests {
				if req.Kind != agentproto.PendingRequestUserInput {
					return "approval"
				}
			}
			return "input"
		}
	}
	if chat.PendingApprovalCount > 0 {
		return "approval"
	}
	if chat.PendingCount > 0 {
		return "input"
	}
	return ""
}

// SideChatAttentionKind reports "approval", "input", "running", or "" for companion tab indicators.
func (ctrl *Controller) SideChatAttentionKind(chat agentproto.Session) string {
	if kind := ctrl.SideChatPendingRequestKind(chat); kind != "" {
		return kind
	}
	if chat.HasActiveWork() {
		return "running"
	}
	if ctrl != nil {
		snap := ctrl.host.SessionViewSnapshot(chat.ID)
		if snap.Status == "running" {
			return "running"
		}
	}
	return ""
}
