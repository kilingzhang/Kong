package companion

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// RenderSideChatHeader draws the sidechat pane badge, title, and header action buttons.
func (ctrl *Controller) RenderSideChatHeader(args HeaderArgs) {
	if ctrl == nil {
		return
	}
	p, tx, blockID, sess := args.Palette, args.Tx, args.BlockID, args.Session
	parent, hasParent := live.Two(func() (agentproto.Session, bool) { return ctrl.host.FindSessionAny(sess.Lineage.ParentSessionID) })
	parentTitle := live.Of(func() string {
		parentTitle := tx.AgentSideChatParentMissing()
		if hasParent() {
			parentTitle = tx.AgentUntitledSession()
			if strings.TrimSpace(parent().Title) != "" {
				parentTitle = citation.PromptDisplayText(parent().Title)
			}
		}
		return parentTitle
	})
	disableMotion := kit.MotionContextDisabled()
	inRightPanel := live.Of(func() bool { return ctrl.host.RightPanelOwningSubBlock(blockID) != "" })
	ui.Row().Key("sidechat-hdr-title-"+blockID).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
		live.Show(inRightPanel, func() {
			ctrl.renderSideChatParentContext(args, parent, hasParent, parentTitle)
		}, func() {
			badge := ui.Box().Key("sidechat-badge-"+blockID).Style(s.Padding(2, 7), s.Radius(99), s.Background(p.Accent.Alpha(0.12)), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.28)), s.NoShrink(true))
			if !disableMotion {
				badge.Style(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 170 * time.Millisecond, Ease: kit.MotionEaseOut}, Width: true}))
			}
			badge.Children(func() {
				ui.Text(tx.AgentSideChatFleeting()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true))
			})

			if live.Read(func() bool { return !inRightPanel() }) {
				title := live.Of(func() string {
					title := citation.PromptDisplayText(sess.Title)
					if title == "" {
						title = tx.AgentSideChatFleeting()
					}
					return title
				})
				ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Tooltip(live.Of(func() string { return cleanAgentLabel(title()) })).Children(func() {
					ctrl.agentLine(blockID, title, live.Just(p.Text))
				})
			}
		})
	})

	live.View(func() {
		ctrl.renderSideChatHeaderActions(args, live.Read(parent), live.Read(hasParent), live.Read(parentTitle))
	})
}

func (ctrl *Controller) renderSideChatParentContext(args HeaderArgs, parent func() agentproto.Session, hasParent func() bool, parentTitle func() string) {
	tones, tx, blockID := args.Tones, args.Tx, args.BlockID
	ui.Row().Key("sidechat-parent-context-"+blockID).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center)).Children(func() {
		kit.AgentSideChatIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
		ui.Text(tx.AgentSideChatFromLabel()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
		live.Show(func() bool { return !hasParent() }, func() {
			ui.Text(parentTitle).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
		}, func() {
			btnH := float32(22)
			if kit.UsesTouchControls() {
				btnH = 30
			}
			parentLabel := live.Of(func() string { return cleanAgentLabel(parentTitle()) })
			btn := ui.ButtonBase().Key("sidechat-parent-open-"+blockID).
				Style(s.MinHeight(btnH), s.Height(btnH), s.Padding(0, 6), s.Radius(6), s.MinWidth(0), s.Shrink(1), s.Align(s.Center)).
				Label(live.Read(func() string { return tx.AgentSideChatFromParent(parentLabel()) })).Tooltip(live.Read(func() string { return tx.AgentSideChatParentHint() + " · " + parentLabel() }))
			btn.Style(s.Hover(s.Background(args.Palette.Hover)))
			btn.Style(s.Pressed(s.Background(args.Palette.Pressed)))
			kit.ApplyTouchPressScale(btn, 0.97, kit.MotionContextDisabled())
			btn.Children(func() {
				ctrl.agentLine(blockID, parentTitle, live.Just(tones.Secondary))
			})
			btn.OnClick(func() {
				kit.PlayTouchHapticSelection()
				ctrl.FocusSessionBlock(parent().ID)
			})
		})
	})
}

func (ctrl *Controller) renderSideChatHeaderActions(args HeaderArgs, parent agentproto.Session, hasParent bool, parentTitle string) {
	live.View(func() {
		p := args.Palette
		tones := args.Tones
		tx := args.Tx
		blockID := args.BlockID
		sess := args.Session
		// under reports whether the pane is narrower than w.
		under := func(w float32) bool {
			return live.Read(func() bool { leaf := args.LeafW(); return leaf > 0 && leaf < w })
		}
		headerActionTone := args.HeaderActionTone
		showUnzoom := live.Of(args.ShowUnzoom)
		showClose := args.ShowClose
		narrow := under(360)
		disableMotion := kit.MotionContextDisabled()
		btnSize := float32(24)
		if kit.UsesTouchControls() {
			btnSize = 38
		}
		actionGap := float32(4)
		if under(280) {
			actionGap = 2
		}

		ui.Row().Key("sidechat-hdr-actions-"+blockID).Style(s.NoShrink(true), s.Gap(actionGap), s.Align(s.Center)).Children(func() {
			live.Show(func() bool { return hasParent && !narrow && ctrl.host.RightPanelOwningSubBlock(blockID) == "" }, func() {
				parentLabel := live.Of(func() string { return cleanAgentLabel(parentTitle) })
				parentBtn := ui.ButtonBase().Key("sidechat-parent-"+blockID).Style(s.Width(btnSize), s.Height(btnSize), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
					Label(parentLabel).Tooltip(live.Of(func() string { return tx.AgentSideChatParentHint() + " · " + parentLabel() }))
				parentBtn.Style(s.Hover(s.Background(p.Hover)))
				parentBtn.Style(s.Pressed(s.Background(p.Pressed)))
				kit.ApplyTouchPressScale(parentBtn, 0.92, disableMotion)
				parentBtn.Children(func() {
					kit.ExternalOpenIcon.ActionView(headerActionTone)
				})
				parentBtn.OnClick(func() {
					kit.PlayTouchHapticSelection()
					ctrl.FocusSessionBlock(parent.ID)
				})
			})

			promotePending := live.Of(func() bool { return sess.ID != "" && ctrl.host.IsPendingAction("sidechat_promote", sess.ID) })
			promoteDisabled := live.Of(func() bool { return sess.ID == "" || promotePending() })
			promote := ui.ButtonBase().Key("sidechat-promote-"+blockID).
				Style(s.Width(btnSize), s.Height(btnSize), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(tx.AgentSideChatPromote()).
				Tooltip(tx.AgentSideChatPromoteHint()).
				Disabled(promoteDisabled)
			if live.Read(func() bool { return !promoteDisabled() }) {
				promote.Style(s.Hover(s.Background(p.Hover)))
				promote.Style(s.Pressed(s.Background(p.Pressed)))
				kit.ApplyTouchPressScale(promote, 0.92, disableMotion)
			}
			promote.Children(func() {
				color := live.Of(func() s.Color {
					if promoteDisabled() {
						return tones.Tertiary.Alpha(0.55)
					}
					return headerActionTone
				})
				kit.AgentForkIcon.ActionView(color)
			})
			promote.OnClick(func() {
				if promoteDisabled() {
					return
				}
				kit.PlayTouchHapticMedium()
				ctrl.PromoteSideChat(sess.ID)
			})

			sideSnap := live.Of(func() SessionStatusSnapshot { return ctrl.host.SessionViewSnapshot(sess.ID) })
			sideBusy := live.Of(func() bool {
				return sess.HasActiveWork() || (sideSnap().Status == "running" || sideSnap().QueuedTurnCount > 0)
			})
			completedTurnID := live.Of(func() string {
				if sess.SideChat != nil {
					return sess.SideChat.CompletedTurnID
				}
				return ""
			})
			hasFinishedReply := live.Of(func() bool { return completedTurnID() != "" || sideSnap().SideChatCompletedTurnID != "" })
			bringBackReason := live.Of(func() string {
				switch {
				case !hasParent:
					return tx.AgentSideChatParentMissing()
				case parent.SideChat != nil && parent.SideChat.MergeBackPending && parent.SideChat.MergeBackSourceSessionID != sess.ID:
					return tx.AgentSideChatBringBackAlreadyPending()
				case sideBusy() || !hasFinishedReply():
					return tx.AgentSideChatBringBackEmpty()
				}
				return ""
			})
			bringBackPending := live.Of(func() bool { return sess.ID != "" && ctrl.host.IsPendingAction("sidechat_merge_back", sess.ID) })
			bringBackDisabled := live.Of(func() bool { return bringBackReason() != "" || bringBackPending() })
			bringBack := ui.ButtonBase().Key("sidechat-bringback-"+blockID).
				Style(s.Width(btnSize), s.Height(btnSize), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.AgentSideChatBringBack()).
				Tooltip(live.Of(func() string { return firstNonEmptyString(bringBackReason(), tx.AgentSideChatBringBackHint()) })).
				Disabled(bringBackDisabled)
			if live.Read(func() bool { return !bringBackDisabled() }) {
				bringBack.Style(s.Hover(s.Background(p.Hover)))
				bringBack.Style(s.Pressed(s.Background(p.Pressed)))
				kit.ApplyTouchPressScale(bringBack, 0.92, disableMotion)
			}
			bringBack.Children(func() {
				color := live.Of(func() s.Color {
					if bringBackDisabled() {
						return tones.Tertiary.Alpha(0.55)
					}
					return headerActionTone
				})
				kit.ImgEditUndoIcon.ActionView(color)
			})
			bringBack.OnClick(func() {
				if bringBackDisabled() {
					return
				}
				kit.PlayTouchHapticSuccess()
				ctrl.MergeBackSideChat(sess.ID)
			})

			del := ui.ButtonBase().Key("sidechat-delete-"+blockID).Style(s.Width(btnSize), s.Height(btnSize), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.AgentSideChatDelete()).Tooltip(tx.AgentSideChatDelete())
			delOver := kit.Over(del)
			delDown := kit.Down(del)
			del.Style(s.Hover(s.Background(p.Danger.Alpha(0.10))))
			del.Style(s.Pressed(s.Background(p.Danger.Alpha(0.16))))
			kit.ApplyTouchPressScale(del, 0.92, disableMotion)
			del.Children(func() {
				delTone := live.Of(func() s.Color {
					if delOver() || delDown() {
						return p.Danger
					}
					return headerActionTone
				})
				kit.AgentTrashIcon.ActionView(delTone)
			})
			del.OnClick(func() {
				kit.PlayTouchHapticWarning()
				if sess.ID == "" {
					ctrl.host.CloseRightPanelForSubBlock(blockID)
					return
				}
				ctrl.RequestDeleteSideChat(sess)
			})

			live.Show(showUnzoom, func() {
				kit.LeafAction(p, headerActionTone, "zoom-"+blockID, kit.UnzoomIcon, tx.LayoutUnzoom(), func() {
					ctrl.host.ToggleZoomBlock(blockID)
				})
			})

			if showClose {
				kit.LeafAction(p, headerActionTone, "sidechat-close-"+blockID, kit.CloseIcon, tx.MenuClosePane(), func() {
					if ctrl.CloseSideChatPaneBlock(blockID) {
						ctrl.host.RecordWorkspaceNav()
					}
				})
			}
		})
	})
}

// RenderSideChatContextBanner renders the centered "Context from <parent>" header line inside a sidechat timeline.
func (ctrl *Controller) RenderSideChatContextBanner(p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID string, sess func() agentproto.Session) {
	live.Show(func() bool {
		return ctrl != nil && sess().IsSideChat() && strings.TrimSpace(sess().Lineage.ParentSessionID) != ""
	}, func() {
		parent, hasParent := live.Two(func() (agentproto.Session, bool) { return ctrl.host.FindSessionAny(sess().Lineage.ParentSessionID) })
		parentTitle := live.Of(func() string {
			parentTitle := tx.AgentSideChatParentMissing()
			if hasParent() {
				parentTitle = tx.AgentUntitledSession()
				if strings.TrimSpace(parent().Title) != "" {
					parentTitle = citation.PromptDisplayText(parent().Title)
				}
			}
			return parentTitle
		})
		row := ui.Row().Key("sidechat-context-from-"+blockID).Style(s.Width(s.Fill), s.Padding(4, 0, 2, 0), s.Gap(6), s.Align(s.Center), s.Justify(s.Center), s.MinWidth(0))
		row.Children(func() {
			kit.AgentSideChatIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
			ui.Text(tx.AgentSideChatContextFrom()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			live.Show(hasParent, func() {
				btnH := float32(22)
				if kit.UsesTouchControls() {
					btnH = 34
				}
				parentBtn := ui.ButtonBase().Key("sidechat-context-open-"+blockID).
					Style(s.Height(btnH), s.Padding(0, 8), s.Radius(7), s.MinWidth(0), s.Shrink(1), s.Align(s.Center)).
					Label(live.Of(func() string { return cleanAgentLabel(parentTitle()) })).Tooltip(tx.AgentSideChatParentHint())
				parentBtn.Style(s.Hover(s.Background(p.Hover)))
				parentBtn.Style(s.Pressed(s.Background(p.Pressed)))
				kit.ApplyTouchPressScale(parentBtn, 0.96, kit.MotionContextDisabled())
				parentBtn.Children(func() {
					ctrl.agentLine(blockID, parentTitle, live.Just(tones.Secondary))
				})
				parentBtn.OnClick(func() {
					kit.PlayTouchHapticSelection()
					ctrl.FocusSessionBlock(parent().ID)
				})
			}, func() {
				ctrl.agentLine(blockID, parentTitle, live.Just(tones.Tertiary))
			})
		})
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

// sideChatWaits is a side chat that waits for the user, and for what.
type sideChatWaits struct {
	id, title string
	approval  bool
}

// sideChatsWaiting are the side chats of sess that wait for the user, where the
// chat itself does not.
func (ctrl *Controller) sideChatsWaiting(sess agentproto.Session) (waiting []sideChatWaits) {
	if sess.IsSideChat() || ctrl.SideChatPendingRequestKind(sess) != "" {
		return nil
	}
	for _, chat := range ctrl.SideChatsFor(sess.ID) {
		if kind := ctrl.SideChatPendingRequestKind(chat); kind != "" {
			waiting = append(waiting, sideChatWaits{id: chat.ID, title: strings.TrimSpace(chat.Title), approval: kind == "approval"})
		}
	}
	return waiting
}

// RenderSideChatWaitingBanner renders the waiting-for-approval/input banner at the bottom of a parent chat timeline.
func (ctrl *Controller) RenderSideChatWaitingBanner(p kit.Palette, tx locales.Messages, blockID string, sess func() agentproto.Session) {
	waiting := live.Memo(func() []sideChatWaits { return ctrl.sideChatsWaiting(sess()) })
	approvals := func() (n int) {
		for _, chat := range waiting() {
			if chat.approval {
				n++
			}
		}
		return n
	}
	live.Show(func() bool { return len(waiting()) > 0 }, func() {
		title := live.Of(func() string {
			n, approvals := len(waiting()), approvals()
			switch {
			case n == 1 && approvals == 1:
				return tx.AgentSideChatWaitingApproval()
			case n > 1 && approvals == n:
				return tx.AgentSideChatsWaitingApproval(n)
			case n > 1 && approvals == 0:
				return tx.AgentSideChatsWaitingInput(n)
			case n > 1:
				return tx.AgentSideChatsWaitingMixed(n)
			}
			return tx.AgentSideChatWaitingInput()
		})
		t := kit.Theme()
		surf, tones := ctrl.host.AgentSurfaces(t, p), ctrl.host.ChatTones(t, p)
		disableMotion := kit.MotionContextDisabled()
		renderDot := func() {
			kit.RenderPixelStateDot(6, p.Accent, p.Accent.Mix(s.Hex("#ffffff"), 0.30), false, disableMotion)
		}
		renderLinks := func() {
			linkH := float32(22)
			if kit.UsesTouchControls() {
				linkH = 26
			}
			live.Each(waiting, func(chat sideChatWaits) string { return chat.id }, func(id string, chat func() sideChatWaits) {
				name := func() string { return firstNonEmptyString(chat().title, tx.AgentSideChatFleeting()) }
				label := live.Of(func() string { return cleanAgentLabel(name()) })
				link := ui.ButtonBase().Key("sidechat-waiting-link-"+id).
					Style(s.MinHeight(linkH), s.Height(linkH), s.MinWidth(0), s.Padding(0, 8), s.Radius(linkH/2), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder),
						s.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.08, 0.05))), s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
					Label(label).Tooltip(label).
					OnClick(func() {
						kit.PlayTouchHapticSelection()
						ctrl.OpenSideChatPane(id, blockID)
					})
				kit.ApplyTouchPressScale(link, 0.96, disableMotion)
				link.Children(func() { ctrl.agentLine(blockID, name, live.Just(tones.Secondary)) })
			})
		}
		renderOpen := func() {
			live.From(func() string {
				if waiting()[0].approval {
					return tx.AgentSideChatOpenApproval()
				}
				return tx.AgentSideChatOpenQuestion()
			}, func(label string) {
				kit.NoticeActionButton(kit.NoticeActionButtonOpts{
					Palette: p, CardBorder: tones.CardBorder, Key: "sidechat-waiting-open-" + blockID,
					Label: label, Variant: kit.NoticeActionAccentTint,
					OnClick: func() { ctrl.OpenSideChatPane(waiting()[0].id, blockID) },
				})
			})
		}

		key := "sidechat-waiting-banner-" + blockID + "-" + live.Read(func() string { return sess().ID })
		surface := func(bar ui.Element) (words s.Color, dismiss func()) {
			dismiss = kit.NoticeDismissAction(bar, func() struct {
				first              string
				approvals, waiting int
			} {
				return struct {
					first              string
					approvals, waiting int
				}{waiting()[0].id, approvals(), len(waiting())}
			})
			look := kit.ApplyNoticeSurface(bar, kit.NoticeSurfaceOpts{
				Palette: p, CardBorder: tones.CardBorder, BaseBg: surf.PopoverBg, Tone: kit.NoticeToneNeutral, Radius: 16,
			})
			return look.Text, dismiss
		}
		headline := s.Of(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium))
		if !kit.NoticeCompactStack(0) {
			bar := ui.Row().Key(key).Style(s.Width(s.Fill), s.MinHeight(kit.NoticeRowHeight()), s.Padding(6, 6, 6, 12), s.Gap(8), s.Align(s.Center), s.MinWidth(0))
			words, dismiss := surface(bar)
			bar.Children(func() {
				renderDot()
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text(title).Style(headline, s.TextColor(words), s.SingleLine(true), s.Ellipsis("…"))
					ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(4)).Children(renderLinks)
				})
				renderOpen()
				kit.NoticeCloseButton(p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
			})
			return
		}
		bar := ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(6, 7, 7, 12), s.Gap(6), s.MinWidth(0))
		words, dismiss := surface(bar)
		bar.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(7), s.Align(s.Center)).Children(func() {
				renderDot()
				ui.Text(title).Style(headline, s.TextColor(words), s.Grow(1), s.MinWidth(0))
				kit.NoticeCloseButton(p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
			})
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Wrap(true), s.Gap(4), s.Align(s.Center)).Children(renderLinks)
				renderOpen()
			})
		})
	})
}

// RenderSideChatDeleteOverlay draws the sidechat delete confirmation dialog when open.
func (ctrl *Controller) RenderSideChatDeleteOverlay(t *ui.Theme, p kit.Palette) {
	live.View(func() {
		if ctrl == nil {
			return
		}
		state := live.Read(func() *SideChatDeleteConfirm { return ctrl.host.SideChatDeleteConfirm() })
		live.Show(func() bool { return state != nil }, func() {
			tx := ctrl.host.Tx()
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
			kit.Dialog(live.Field(func() *bool { return &state.Open }), kit.DialogOpts{
				Key:   "sidechat-delete-confirm",
				Width: 380, Radius: 14, Top: 18, Side: 18, Bottom: 18, Gap: 12,
				Ground: surf.PopoverBg, Edge: surf.PopoverBorder, Shade: 0.36, Shadow: kit.DialogShadow(0.30),
				Shut: closeDialog,
			}, func(_ ui.Element, _ kit.DialogRoom) {
				ui.Shortcut(0, ui.KeyEscape, closeDialog)
				btnH := kit.WorkspaceControlSize(28)
				title := live.Of(func() string { return tx.AgentSideChatDeleteConfirmTitle(state.Title) })
				ctrl.host.RenderAgentMarkdown(AgentMarkdownOpts{
					Source: title, Tone: p.Text, ToneOverride: true, MaxLines: live.Just(3),
				}).Style(s.Width(s.Fill), s.MinWidth(0))
				ui.Text(tx.AgentSideChatDeleteConfirmBody()).Style(s.FontSize(kit.FontBody), s.TextColor(tones.Secondary))
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End), s.Align(s.Center)).Children(func() {
					kit.SettingsButton("sidechat-delete-cancel", p, tx.AgentRollbackCancelAction()).
						Style(s.MinHeight(btnH)).OnClick(closeDialog)
					kit.SettingsDangerButton("sidechat-delete-confirm-btn", p, tx.AgentSideChatDeleteConfirmAction()).
						Style(s.MinHeight(btnH)).OnClick(confirmDialog)
				})
			})

		})
	})
}

// RenderMergeBackNotice displays a pending merge-back status indicator above the parent composer.
func (ctrl *Controller) RenderMergeBackNotice(p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID string, sess func() agentproto.Session) {
	live.Show(func() bool { chat := sess().SideChat; return chat != nil && chat.MergeBackPending }, func() {
		row := ui.Row().Key("sidechat-mergeback-"+blockID).Style(s.Width(s.Fill), s.MinHeight(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(7), s.Align(s.Center), s.Radius(8), s.Background(p.Accent.Alpha(0.08)), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.18)))
		row.Children(func() {
			kit.RenderStatusDot(6, p.Accent)
			ui.Text(tx.AgentSideChatPendingMerge()).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			sourceID := live.Of(func() string {
				if chat := sess().SideChat; chat != nil {
					return strings.TrimSpace(chat.MergeBackSourceSessionID)
				}
				return ""
			})
			undo := ui.ButtonBase().Key("sidechat-mergeback-undo-"+blockID).Style(s.MinHeight(22), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.AgentSideChatBringBackUndo()).Tooltip(tx.AgentSideChatBringBackUndo()).
				Disabled(live.Of(func() bool { return sourceID() == "" }))
			undo.Style(s.Hover(s.Background(p.Hover)))
			undo.Style(s.Pressed(s.Background(p.Pressed)))
			undo.Children(func() {
				ui.Text(tx.AgentSideChatBringBackUndo()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true))
			})
			undo.OnClick(func() {
				if sourceID() == "" {
					return
				}
				kit.PlayTouchHapticSelection()
				ctrl.CancelMergeBackSideChat(sourceID())
			})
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
