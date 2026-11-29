package main

import (
	"kong/internal/agentproto"
	"slices"
	"strings"

	"kong/locales"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (a *app) agentCloseCompanionTab(blk *UIBlock, targetSessionID string) {
	if a == nil || blk == nil {
		return
	}
	targetID := firstNonEmptyString(strings.TrimSpace(targetSessionID), blk.SessionID)
	sess, hasSess := a.agentFindSession(targetID)
	closeSideChat := hasSess && sess.IsSideChat()

	if len(blk.SideChatTabs) <= 1 {
		if a.closeSideChatPaneBlock(blk) {
			a.recordWorkspaceNav()
		}
		if closeSideChat {
			a.agentDiscardUnusedSideChat(targetID)
		}
		return
	}

	idx := slices.Index(blk.SideChatTabs, targetID)
	kept := slices.DeleteFunc(slices.Clone(blk.SideChatTabs), func(id string) bool {
		return id == targetID
	})
	blk.SideChatTabs = kept
	if len(kept) == 0 {
		if a.closeSideChatPaneBlock(blk) {
			a.recordWorkspaceNav()
		}
		if closeSideChat {
			a.agentDiscardUnusedSideChat(targetID)
		}
		return
	}
	if blk.SessionID == targetID || !slices.Contains(kept, blk.SessionID) {
		nextIdx := min(max(0, idx), len(kept)-1)
		blk.SessionID = ""
		a.switchBlockSession(blk, kept[nextIdx])
		a.syncAgentAttachments()
	}
	if closeSideChat {
		a.agentDiscardUnusedSideChat(targetID)
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
}

func (a *app) renderAgentCompanionTabStrip(
	c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages,
	blk *UIBlock, currentSess agentproto.Session,
) {
	if blk == nil || len(blk.SideChatTabs) <= 1 {
		return
	}
	surf := a.agentSurfaces(t, p)
	sep := surf.HeaderHairline
	if sep.A == 0 {
		sep = tones.CardBorder
	}
	strip := ui.Row(c.Key("companion-tabs-"+blk.ID)).FillWidth().Height(28).Shrink(0).
		Padding(0, 10).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(sep)
	strip.Children(func() {
		win := a.ensureLayout().windowContainingBlock(blk.ID)
		for _, tabID := range blk.SideChatTabs {
			tabID := tabID
			tabSess, ok := a.agentFindSession(tabID)
			if !ok {
				continue
			}
			selected := currentSess.ID == tabID
			label := strings.TrimSpace(tabSess.Title)
			if tabSess.IsSubagent() {
				label = formatAgentSubagentSessionTitle(tabSess)
			} else if label == "" {
				if tabSess.IsRetainedSideChat() {
					label = tx.AgentSideChatBranch()
				} else {
					label = tx.AgentSideChatFleeting()
				}
			}
			tabRow := ui.Row(c.Key("companion-tab-"+blk.ID+"-"+tabID)).Height(22).Padding(0, 4, 0, 7).
				Radius(6).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0)
			if selected {
				tabRow.Background(p.Accent.Alpha(0.12)).Border(0.75, p.Accent.Alpha(0.35))
			} else {
				tabRow.Background(tones.CardBg.Alpha(0.65)).Border(0.5, tones.CardBorder)
			}
			tabRow.Children(func() {
				btn := ui.ButtonBase(c.Key("companion-tab-btn-"+blk.ID+"-"+tabID)).Height(20).
					Padding(0, 2).Radius(4).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Label(label)
				if btn.Hovered() && !selected {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					if tabSess.IsSubagent() {
						st := ""
						if tabSess.ProviderSubagent != nil {
							st = tabSess.ProviderSubagent.Status
						}
						subStatus := firstNonEmptyString(st, agentproto.SubagentStatusCompleted)
						ui.Box(c).Size(5, 5).Radius(2.5).Background(agentSubagentStatusTone(p, tones, subStatus)).Shrink(0)
					} else if need := a.agentSideChatAttentionKind(tabSess); need != "" {
						dotColor := p.Info
						if need == "approval" {
							dotColor = p.Warning
						}
						ui.Box(c).Size(5, 5).Radius(2.5).Background(dotColor).Shrink(0)
					}
					textCol := tones.Secondary
					if selected {
						textCol = p.Text
					}
					ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(textCol).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				})
				btn.OnClick(func() {
					if win != nil {
						a.activateSideChatTab(win, blk, tabID)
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
					a.agentCloseCompanionTab(blk, tabID)
				})
			})
		}
	})
}

func (a *app) renderAgentSubagentHeader(c *ui.Context, args agentCompanionHeaderArgs) {
	p, tones, tx, wl, blk, sess, leafW, headerActionTone, showUnzoom, showClose :=
		args.p, args.tones, args.tx, args.wl, args.blk, args.sess, args.leafW, args.headerActionTone, args.showUnzoom, args.showClose
	parent, hasParent := a.agentFindSession(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = parent.Title
		}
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
	title := formatAgentSubagentSessionTitle(sess)

	narrow := leafW > 0 && leafW < 340
	btnSize := float32(24)
	if kit.UsesTouchControls(c) {
		btnSize = 36
	}
	actionGap := float32(4)
	if leafW > 0 && leafW < 280 {
		actionGap = 2
	}
	modelText := strings.TrimSpace(sess.UserSelection.Model)
	showModel := modelText != "" && (leafW <= 0 || (!active && leafW >= 360) || (active && leafW >= 420))

	badgeLabel := tx.AgentSubagentLabel()
	stopHint := tx.AgentSubagentStopHint()
	if isAgentWorkflowSession(sess) {
		badgeLabel = tx.AgentWorkflowLabel()
		stopHint = tx.AgentWorkflowStopHint()
	}

	ui.Row(c.Key("subagent-hdr-title-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Clip().Children(func() {
		badge := ui.Box(c.Key("subagent-badge-"+blk.ID)).Padding(2, 7).Radius(99).
			Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).Shrink(0)
		badge.Children(func() {
			ui.Text(c, badgeLabel).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
		})

		ui.Box(c).Size(6, 6).Radius(3).Background(agentSubagentStatusTone(p, tones, subStatus)).Shrink(0)

		ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(p.Text).
			SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(title)

		if showModel {
			modelMaxW := float32(130)
			if leafW > 0 {
				modelMaxW = min(float32(130), max(float32(60), leafW*0.26))
			}
			ui.Text(c, modelText).FontSize(10.5).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).MaxWidth(modelMaxW).Tooltip(modelText)
		}
	})

	ui.Row(c.Key("subagent-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		if active {
			stopBtn := ui.ButtonBase(c.Key("subagent-bar-stop-"+blk.ID)).Height(24).Padding(0, 8).Radius(6).
				Gap(4).AlignItems(ui.Center).Shrink(0).Label(tx.AgentSubagentStopAction()).Tooltip(stopHint)
			if stopBtn.Hovered() {
				stopBtn.Background(p.Danger.Alpha(0.12))
			}
			stopBtn.Children(func() {
				agentStopIcon.StandardView(c, p.Danger).Shrink(0)
				if !narrow {
					ui.Text(c, tx.AgentSubagentStopAction()).FontSize(11.5).FontWeight(500).TextColor(p.Danger).SingleLine()
				}
			})
			stopBtn.OnClick(func() {
				a.agentInterruptTurn(sess.ID)
				c.Services().Invalidate()
			})
		}

		if hasParent && !narrow {
			parentBtn := ui.ButtonBase(c.Key("subagent-bar-parent-"+blk.ID)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
				Label(tx.AgentSubagentOpenParent()).Tooltip(tx.AgentSubagentOpenParent() + " · " + parentTitle)
			if parentBtn.Pressed() {
				parentBtn.Background(p.Pressed)
			} else if parentBtn.Hovered() {
				parentBtn.Background(p.Hover)
			}
			parentBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(c, headerActionTone)
			})
			parentBtn.OnClick(func() {
				a.agentSubagentParentNavigate(parent, blk.ID)
				c.Services().Invalidate()
			})
		}

		if showUnzoom {
			kit.LeafAction(c, p, headerActionTone, "zoom-"+blk.ID, kit.UnzoomIcon, tx.LayoutUnzoom(), func() {
				wl.toggleZoom(blk.ID)
			})
		}

		if showClose {
			kit.LeafAction(c, p, headerActionTone, "subagent-bar-close-"+blk.ID, kit.CloseIcon, tx.MenuClosePane(), func() {
				if a.closeSideChatPaneBlock(blk) {
					a.recordWorkspaceNav()
				}
			})
		}
	})
}

func (a *app) renderAgentSubagentContextBanner(
	c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages,
	blk *UIBlock, sess agentproto.Session,
) {
	if !sess.IsSubagent() || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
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
	row := ui.Row(c.Key("subagent-spawned-by-"+blk.ID)).FillWidth().Padding(4, 0, 2, 0).
		Gap(6).AlignItems(ui.Center).Justify(ui.Center).MinWidth(0)
	row.Children(func() {
		agentSubagentProviderIcon(sess.UserSelection.Model, sess.EffectiveEngine()).DrawView(c, 13, tones.Tertiary, 0, false).Shrink(0)
		ui.Text(c, tx.AgentSubagentSpawnedBy()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		if hasParent {
			parentBtn := ui.ButtonBase(c.Key("subagent-context-open-"+blk.ID)).
				Height(22).Padding(0, 6).Radius(6).MinWidth(0).Shrink(1).
				Label(parentTitle).Tooltip(tx.AgentSubagentOpenParent())
			if parentBtn.Hovered() {
				parentBtn.Background(p.Hover)
			}
			parentBtn.Children(func() {
				ui.Text(c, parentTitle).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			parentBtn.OnClick(func() {
				a.agentSubagentParentNavigate(parent, blk.ID)
				c.Services().Invalidate()
			})
		} else {
			ui.Text(c, parentTitle).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
		}
	})
}

func (a *app) renderAgentProviderSubagentBar(
	c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages,
	blk *UIBlock, sess agentproto.Session, paneW float32,
) {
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
	colMaxW := a.agentChatColumnMaxWidth(paneW)
	lane := a.threadDetails().ResolveChatLane(c, tdBlockRef(blk), a.agent.panes[blk.ID].tdState(), paneW, sidePad, colMaxW)
	rootID := a.agentRootCompanionParentID(sess.ID)
	openTargetID := firstNonEmptyString(rootID, sess.Lineage.ParentSessionID)

	dock := ui.Row(c.Key("provider-subagent-dock-"+blk.ID)).FillWidth().Shrink(0).
		Padding(6, sidePad+lane.InsetEnd, 12, sidePad+lane.InsetStart).Justify(ui.Center)
	dock.Children(func() {
		card := ui.Row(c.Key("provider-subagent-bar-"+blk.ID)).Grow(1).MaxWidth(colMaxW).
			MinHeight(42).Padding(8, 12).Radius(12).Gap(10).AlignItems(ui.Center).
			Background(tones.CardBg).Border(0.75, tones.CardBorder)
		card.Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				renderAgentSubagentAvatar(c, agentSubagentAvatarOpts{p: p, tones: tones, model: sess.UserSelection.Model, engine: sess.EffectiveEngine(), status: subStatus, size: 20, showDot: true})
				ui.Text(c, tx.AgentSubagentRunsOnItsOwn()).FontSize(12).TextColor(tones.Secondary).
					SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if openTargetID != "" {
					openBtn := ui.ButtonBase(c.Key("provider-subagent-parent-"+blk.ID)).Height(26).Padding(0, 10).
						Radius(7).Gap(5).AlignItems(ui.Center).
						Background(p.Hover.Alpha(0.55)).Border(0.5, tones.CardBorder).
						Label(tx.AgentSubagentOpenParent())
					if openBtn.Hovered() {
						openBtn.Background(p.Hover)
					}
					openBtn.Children(func() {
						kit.ExternalOpenIcon.DrawView(c, 12, tones.Secondary, 0, false).AccessHidden(true)
						ui.Text(c, tx.AgentSubagentOpenParent()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					openBtn.OnClick(func() {
						a.agentFocusSessionBlock(openTargetID)
						c.Services().Invalidate()
					})
				}
				if active {
					stopBtn := ui.ButtonBase(c.Key("provider-subagent-stop-"+blk.ID)).Height(26).Padding(0, 10).
						Radius(7).Gap(5).AlignItems(ui.Center).
						Background(p.Danger.Alpha(0.12)).Border(0.5, p.Danger.Alpha(0.35)).
						Label(tx.AgentSubagentStopAction())
					if stopBtn.Hovered() {
						stopBtn.Background(p.Danger.Alpha(0.20))
					}
					stopBtn.Children(func() {
						agentStopIcon.DrawView(c, 11, p.Danger, 0, false).AccessHidden(true)
						ui.Text(c, tx.AgentSubagentStopAction()).FontSize(11.5).FontWeight(600).TextColor(p.Danger).SingleLine()
					})
					stopBtn.OnClick(func() {
						a.agentInterruptTurn(sess.ID)
						c.Services().Invalidate()
					})
				}
			})
		})
	})
}
