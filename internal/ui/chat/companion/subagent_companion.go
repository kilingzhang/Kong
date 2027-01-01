package companion

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (ctrl *Controller) RenderCompanionTabStrip(args CompanionTabStripArgs) {
	if ctrl == nil || args.BlockID == "" {
		return
	}
	blk, ok := live.Two(func() (BlockRef, bool) { return ctrl.host.BlockByID(args.BlockID) })
	live.Show(func() bool { return ok() && len(blk().SideChatTabs) > 1 }, func() {
		t, p, tones, tx := args.Theme, args.Palette, args.Tones, args.Tx
		surf := ctrl.host.AgentSurfaces(t, p)
		sep := surf.HeaderHairline
		if sep.A == 0 {
			sep = tones.CardBorder
		}
		strip := ui.Row().Key("companion-tabs-"+blk().ID).Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(4), s.Align(s.Center), s.BorderColor(sep), s.BorderWidth(0, 0, 0.5, 0))
		strip.Children(func() {
			winID, _, hasWin := live.Triple(func() (string, []string, bool) { return ctrl.host.WindowContainingBlock(blk().ID) })
			for _, tabID := range live.Read(func() []string { return blk().SideChatTabs }) {
				tabID := tabID
				tabSess, ok := live.Pair(func() (agentproto.Session, bool) { return ctrl.host.FindSession(tabID) })
				if live.Read(func() bool { return !ok }) {
					return
				}
				selected := args.SessionID == tabID
				label := live.Of(func() string {
					label := strings.TrimSpace(citation.PromptDisplayText(tabSess.Title))
					if tabSess.IsSubagent() {
						label = FormatSubagentSessionTitle(tabSess)
					} else if label == "" && tabSess.IsSideChat() {
						label = tx.AgentSideChatFleeting()
					} else if label == "" {
						label = tx.AgentUntitledSession()
					}
					return label
				})
				labelPlain := live.Of(func() string { return cleanAgentLabel(label()) })
				tabRow := ui.Row().Key("companion-tab-"+blk().ID+"-"+tabID).Style(s.Height(22), s.Padding(0, 4, 0, 7), s.Radius(6), s.Gap(4), s.Align(s.Center), s.Shrink(1), s.MinWidth(0))
				if selected {
					tabRow.Style(s.Background(p.Accent.Alpha(0.12)), s.BorderWidth(0.75), s.BorderColor(p.Accent.Alpha(0.35)))
				} else {
					tabRow.Style(s.Background(tones.CardBg.Alpha(0.65)), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder))
				}
				tabRow.Children(func() {
					btn := ui.ButtonBase().Key("companion-tab-btn-"+blk().ID+"-"+tabID).Style(s.Height(20), s.Padding(0, 2), s.Radius(4), s.Gap(4), s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).Label(labelPlain)
					btn.Style(s.When(live.Of(func() bool { return !selected }), s.Hover(s.Background(p.Hover))))
					btn.Children(func() {
						live.View(func() {
							if live.Read(func() bool { return !tabSess.IsSideChat() }) {
								renderHelperMark(p, tones, func() string { return helperSeedOf(&tabSess) }, func() string { return agentproto.HelperStatus(&tabSess) }, 18)
							} else if need := live.Read(func() string { return ctrl.SideChatAttentionKind(tabSess) }); need != "" {
								dotColor := p.Info
								if need == "approval" {
									dotColor = p.Warning
								}
								kit.RenderStatusDot(6, dotColor)
							}
						})
						textCol := tones.Secondary
						if selected {
							textCol = p.Text
						}
						ctrl.agentLine(live.Read(func() string { return blk().ID }), label, live.Just(textCol))
					})
					btn.OnClick(func() {
						if hasWin {
							ctrl.ActivateSideChatTab(winID, blk().ID, tabID)
						}
					})

					xBtn := ui.ButtonBase().Key("companion-tab-close-"+blk().ID+"-"+tabID).Style(s.Width(16), s.Height(16), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(tx.MenuClosePane())
					xBtn.Style(s.Hover(s.Background(p.Hover)))
					xBtn.Children(func() {
						kit.CloseIcon.DrawView(9, p.Muted, 0, false).AccessHidden(true)
					})
					xBtn.OnClick(func() {
						ctrl.CloseCompanionTab(blk().ID, tabID)
					})
				})
			}
		})
	})
}

// RenderHelperHeader draws the header of what works for a chat, in the split
// beside it: a badge, how its character, the title, the model, and actions. That is
// an engine's subagent, a workflow of an engine, or a helper with a chat.
func (ctrl *Controller) RenderHelperHeader(args HeaderArgs) {
	if ctrl == nil {
		return
	}
	p := args.Palette
	tones := args.Tones
	tx := args.Tx
	blockID := args.BlockID
	sess := args.Session
	leafW := args.LeafW
	// under reports whether the pane is narrower than w.
	under := func(w float32) bool {
		return live.Read(func() bool { leaf := leafW(); return leaf > 0 && leaf < w })
	}
	headerActionTone := args.HeaderActionTone
	showUnzoom := live.Of(args.ShowUnzoom)
	showClose := args.ShowClose
	parentID := live.Of(func() string {
		parentID := sess.Lineage.ParentSessionID
		if !sess.IsSubagent() {
			parentID, _, _, _ = ctrl.host.BlockOwnerSlot(blockID)
		}
		return parentID
	})
	parent, hasParent := live.Two(func() (agentproto.Session, bool) { return ctrl.host.FindSession(parentID()) })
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
	subStatus := live.Of(func() string {
		subStatus := agentproto.HelperStatus(&sess)
		if sess.Status == "running" && !agentproto.IsSubagentSettledStatus(subStatus) && subStatus != agentproto.SubagentStatusWaiting {
			subStatus = agentproto.SubagentStatusRunning
		}
		return subStatus
	})
	active := live.Of(func() bool { return agentproto.IsSubagentActiveStatus(subStatus()) || sess.Status == "running" })

	narrow := under(340)
	btnSize := float32(24)
	if kit.UsesTouchControls() {
		btnSize = 36
	}
	actionGap := float32(4)
	if under(280) {
		actionGap = 2
	}
	modelText := live.Of(func() string { return strings.TrimSpace(sess.EffectiveUserSelection().Model) })
	showModel := live.Of(func() bool {
		least := float32(360)
		if active() {
			least = 420
		}
		return modelText() != "" && (leafW() <= 0 || leafW() >= least)
	})

	title := live.Of(func() string {
		switch {
		case IsWorkflowSession(sess):
			return FormatSubagentSessionTitle(sess)
		case !sess.IsSubagent():
			return firstNonEmptyString(citation.PromptDisplayText(sess.Title), tx.AgentUntitledSession())
		}
		return FormatSubagentSessionTitle(sess)
	})
	badgeLabel := live.Of(func() string {
		switch {
		case IsWorkflowSession(sess):
			return tx.AgentWorkflowLabel()
		case !sess.IsSubagent():
			return tx.HelperLabel()
		}
		return tx.AgentSubagentLabel()
	})
	stopHint := live.Of(func() string {
		switch {
		case IsWorkflowSession(sess):
			return tx.AgentWorkflowStopHint()
		case !sess.IsSubagent():
			return tx.HelperStopHint()
		}
		return tx.AgentSubagentStopHint()
	})

	// It is as tall as the header, so that it cuts off a long title and not what
	// a character has over its head.
	ui.Row().Key("subagent-hdr-title-"+blockID).Style(s.Height(s.Fill), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
		badge := ui.Box().Key("subagent-badge-"+blockID).Style(s.Padding(2, 7), s.Radius(99), s.Background(p.Accent.Alpha(0.12)), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.28)), s.NoShrink(true))
		badge.Children(func() {
			ui.Text(badgeLabel).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true))
		})

		renderHelperMark(p, tones, func() string { return helperSeedOf(&sess) }, subStatus, 18)

		ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Tooltip(live.Of(func() string { return cleanAgentLabel(title()) })).Children(func() {
			ctrl.agentLine(blockID, title, live.Just(p.Text))
		})

		live.Show(showModel, func() {
			modelMaxW := live.Of(func() float32 {
				if w := leafW(); w > 0 {
					return min(130, max(60, w*0.26))
				}
				return 130
			})
			ui.Text(modelText).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0), s.MaxWidth(modelMaxW)).Tooltip(modelText)
		})
	})

	ui.Row().Key("subagent-hdr-actions-"+blockID).Style(s.NoShrink(true), s.Gap(actionGap), s.Align(s.Center)).Children(func() {
		live.Show(active, func() {
			stopBtn := ui.ButtonBase().Key("subagent-bar-stop-"+blockID).Style(s.Height(24), s.Padding(0, 8), s.Radius(6), s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Label(tx.AgentSubagentStopAction()).Tooltip(stopHint)
			stopBtn.Style(s.Hover(s.Background(p.Danger.Alpha(0.12))))
			stopBtn.Children(func() {
				kit.AgentStopIcon.StandardView(p.Danger).Style(s.NoShrink(true))
				if !narrow {
					ui.Text(tx.AgentSubagentStopAction()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Danger), s.SingleLine(true))
				}
			})
			stopBtn.OnClick(func() {
				ctrl.host.InterruptTurn(sess.ID)
			})
		})

		if args.OnList != nil {
			label, icon := tx.HelperShowInList(), kit.AgentListPlusIcon
			if args.InList {
				label, icon = tx.HelperTakeOutOfList(), kit.AgentListMinusIcon
			}
			kit.LeafAction(p, headerActionTone, "helper-bar-list-"+blockID, icon, label, func() {
				args.OnList()
			})
		}

		live.Show(func() bool { return hasParent() && !narrow }, func() {
			parentBtn := ui.ButtonBase().Key("subagent-bar-parent-"+blockID).Style(s.Width(btnSize), s.Height(btnSize), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.AgentSubagentOpenParent()).Tooltip(live.Of(func() string { return tx.AgentSubagentOpenParent() + " · " + cleanAgentLabel(parentTitle()) }))
			parentBtn.Style(s.Hover(s.Background(p.Hover)))
			parentBtn.Style(s.Pressed(s.Background(p.Pressed)))
			parentBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(headerActionTone)
			})
			parentBtn.OnClick(func() {
				ctrl.SubagentParentNavigate(parent(), blockID)
			})
		})

		live.Show(showUnzoom, func() {
			kit.LeafAction(p, headerActionTone, "zoom-"+blockID, kit.UnzoomIcon, tx.LayoutUnzoom(), func() {
				ctrl.host.ToggleZoomBlock(blockID)
			})
		})

		if showClose {
			kit.LeafAction(p, headerActionTone, "subagent-bar-close-"+blockID, kit.CloseIcon, tx.MenuClosePane(), func() {
				if ctrl.CloseSideChatPaneBlock(blockID) {
					ctrl.host.RecordWorkspaceNav()
				}
			})
		}
	})
}

// RenderSubagentContextBanner draws the centered "Spawned by <parent>" pill above a subagent timeline.
func (ctrl *Controller) RenderSubagentContextBanner(
	p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blockID string, sess func() agentproto.Session,
) {
	live.Show(func() bool {
		return ctrl != nil && sess().IsSubagent() && strings.TrimSpace(sess().Lineage.ParentSessionID) != ""
	}, func() {
		parent, hasParent := live.Two(func() (agentproto.Session, bool) { return ctrl.host.FindSession(sess().Lineage.ParentSessionID) })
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
		row := ui.Row().Key("subagent-spawned-by-"+blockID).Style(s.Width(s.Fill), s.Padding(4, 0, 2, 0), s.Gap(6), s.Align(s.Center), s.Justify(s.Center), s.MinWidth(0))
		row.Children(func() {
			live.View(func() {
				live.Read(func() kit.IconRef {
					return SubagentProviderIcon(sess().EffectiveUserSelection().Model, sess().EffectiveEngine())
				}).DrawView(13, tones.Tertiary, 0, false).Style(s.NoShrink(true))
			})
			ui.Text(tx.AgentSubagentSpawnedBy()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			live.Show(hasParent, func() {
				parentBtn := ui.ButtonBase().Key("subagent-context-open-"+blockID).
					Style(s.Height(22), s.Padding(0, 6), s.Radius(6), s.MinWidth(0), s.Shrink(1)).
					Label(live.Of(func() string { return cleanAgentLabel(parentTitle()) })).Tooltip(tx.AgentSubagentOpenParent())
				parentBtn.Style(s.Hover(s.Background(p.Hover)))
				parentBtn.Children(func() {
					ctrl.agentLine(blockID, parentTitle, live.Just(tones.Secondary))
				})
				parentBtn.OnClick(func() {
					ctrl.SubagentParentNavigate(parent(), blockID)
				})
			}, func() {
				ctrl.agentLine(blockID, parentTitle, live.Just(tones.Tertiary))
			})
		})
	})
}

// RenderProviderSubagentBar draws the autonomous-execution dock bar inside provider-native subagent panes.
func (ctrl *Controller) RenderProviderSubagentBar(
	p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blockID string, sess func() agentproto.Session, paneW func() float32,
) {
	if ctrl == nil {
		return
	}
	rawSt := live.Of(func() string {
		if sub := sess().ProviderSubagent; sub != nil {
			return sub.Status
		}
		return ""
	})
	subStatus := live.Of(func() string {
		subStatus := firstNonEmptyString(rawSt(), agentproto.SubagentStatusCompleted)
		if sess().Status == "running" && !agentproto.IsSubagentSettledStatus(subStatus) && subStatus != agentproto.SubagentStatusWaiting {
			subStatus = agentproto.SubagentStatusRunning
		}
		return subStatus
	})
	active := live.Of(func() bool { return agentproto.IsSubagentActiveStatus(subStatus()) || sess().Status == "running" })
	sidePad := float32(16)
	colMaxW := live.Of(func() float32 { return ctrl.host.ChatColumnMaxWidth(paneW()) })
	insetStart, insetEnd := live.Two(func() (float32, float32) {
		return ctrl.host.ResolveChatLaneInsets(blockID, paneW(), sidePad, colMaxW())
	})
	rootID := live.Of(func() string { return ctrl.RootCompanionParentID(sess().ID) })
	openTargetID := live.Of(func() string { return firstNonEmptyString(rootID(), sess().Lineage.ParentSessionID) })

	t := kit.Theme()
	surf := ctrl.host.AgentSurfaces(t, p)
	hasActions := live.Of(func() bool { return openTargetID() != "" || active() })
	stacked := live.Of(func() bool { return hasActions() && kit.NoticeCompactStack(paneW()) })
	rowH := kit.NoticeRowHeight()
	radius := live.Of(func() float32 {
		if stacked() {
			return 16
		}
		return rowH / 2
	})

	renderAvatarAndText := func(singleLine bool) {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
			live.From(func() string { now := sess(); return kit.HelperSeed(&now) }, func(seed string) { kit.RenderHelperFace(seed, subStatus, 26) })
			txt := ui.Text(tx.AgentSubagentRunsOnItsOwn()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.Grow(1), s.Shrink(1), s.MinWidth(0))
			if singleLine {
				txt.Style(s.SingleLine(true), s.Ellipsis("…"))
			}
		})
	}
	renderActions := func() {
		live.Show(func() bool { return openTargetID() != "" }, func() {
			kit.NoticeActionButton(kit.NoticeActionButtonOpts{
				Palette:     p,
				CardBorder:  tones.CardBorder,
				Key:         "provider-subagent-parent-" + blockID,
				Label:       tx.AgentSubagentOpenParent(),
				Variant:     kit.NoticeActionNeutral,
				LeadingIcon: &kit.ExternalOpenIcon,
				OnClick: func() {
					ctrl.FocusSessionBlock(openTargetID())
				},
			})
		})
		live.Show(active, func() {
			kit.NoticeActionButton(kit.NoticeActionButtonOpts{
				Palette:     p,
				CardBorder:  tones.CardBorder,
				Key:         "provider-subagent-stop-" + blockID,
				Label:       tx.AgentSubagentStopAction(),
				Variant:     kit.NoticeActionDangerTint,
				LeadingIcon: &kit.AgentStopIcon,
				OnClick: func() {
					ctrl.host.InterruptTurn(sess().ID)
				},
			})
		})
	}

	dock := ui.Row().Key("provider-subagent-dock-"+blockID).Style(s.Width(s.Fill), s.NoShrink(true), live.Style(func() s.Attr { return s.Padding(6, sidePad+insetEnd(), 12, sidePad+insetStart()) }), s.Justify(s.Center))
	dock.Children(func() {
		live.Show(func() bool { return !stacked() }, func() {
			card := ui.Row().Key("provider-subagent-bar-"+blockID).Style(s.Grow(1), s.MaxWidth(colMaxW), s.MinWidth(0), s.MinHeight(rowH), s.Padding(6, 8, 6, 12), s.Gap(8), s.Align(s.Center))
			kit.ApplyNoticeSurface(card, live.Read(func() kit.NoticeSurfaceOpts {
				return kit.NoticeSurfaceOpts{
					Palette:    p,
					CardBorder: tones.CardBorder,
					BaseBg:     surf.PopoverBg,
					Tone:       kit.NoticeToneNeutral,
					Radius:     radius(),
				}
			}))
			card.Children(func() {
				renderAvatarAndText(true)
				live.Show(hasActions, func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(renderActions)
				})
			})
		}, func() {
			card := ui.Column().Key("provider-subagent-bar-"+blockID).Style(s.Grow(1), s.MaxWidth(colMaxW), s.MinWidth(0), s.Padding(8, 10, 8, 12), s.Gap(7))
			kit.ApplyNoticeSurface(card, live.Read(func() kit.NoticeSurfaceOpts {
				return kit.NoticeSurfaceOpts{
					Palette:    p,
					CardBorder: tones.CardBorder,
					BaseBg:     surf.PopoverBg,
					Tone:       kit.NoticeToneNeutral,
					Radius:     radius(),
				}
			}))
			card.Children(func() {
				renderAvatarAndText(false)
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Justify(s.End), s.Wrap(true)).Children(renderActions)
			})
		})
	})
}
