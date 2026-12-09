package chat

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
)

func (a *Controller) agentQueuedTurnLabel(tx locales.Messages, qt agentproto.QueuedTurn) string {
	if refs := CollectAgentPromptReferences(qt.Prompt); len(refs) > 0 {
		// An attached file is short enough to keep the typed request beside it.
		if slices.ContainsFunc(refs, func(ref AgentPromptReference) bool { return ref.Citation.IsFile() }) {
			return strings.Join(strings.Fields(AgentSessionTitleText(qt.Prompt)), " ")
		}
		return a.agentPromptReferenceLabel(tx, refs[0])
	}
	trimmed := strings.TrimSpace(qt.Prompt)
	if trimmed != "" {
		collapsed := strings.Join(strings.Fields(trimmed), " ")
		if collapsed != "" {
			return collapsed
		}
	}
	if label := AgentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
		return label
	}
	if len(qt.Skills) > 0 {
		return "$" + qt.Skills[0].Name
	}
	if len(qt.Mentions) > 0 {
		return "@" + qt.Mentions[0].Name
	}
	return "…"
}

func (a *Controller) renderAgentQueuedTurnsDeck(c *ui.Context, args AgentComposerDeckArgs) {
	t, p, tones, surf, tx, blk, pv, sv, projectRoot, running, disableMotion :=
		args.T, args.P, args.Tones, args.Surf, args.Tx, args.Blk, args.Pv, args.Sv, args.ProjectRoot, args.Running, args.DisableMotion
	if blk == nil || pv == nil {
		return
	}
	hasQueue := sv != nil && len(sv.Sched.QueuedTurns) > 0
	if !hasQueue {
		st := a.getAgentQueueDeckState(blk.ID, true)
		if st == nil {
			return
		}
		if disableMotion || len(st.snap) == 0 || st.lastH <= 0 {
			st.seenClosed = true
			st.openPrimed = false
			st.animOut = false
			st.snap = nil
			st.lastH = 0
			return
		}
		st.animOut = true
		st.openPrimed = false
		deck := ui.Column(c.Key("composer-queue-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		prog := a.Host.AgentProgress(deck, "queue-deck-"+blk.ID, false, c)
		var inner ui.Element
		deck.Children(func() {
			inner = ui.Column(c.Key("composer-queue-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
			inner.Children(func() {
				a.renderAgentQueuedTurnsDeckBody(c, agentQueueDeckBodyArgs{T: t, P: p, Tones: tones, Surf: surf, Tx: tx, Blk: blk, Pv: args.Pv, st: st, ProjectRoot: projectRoot, items: st.snap, Running: st.snapRun, DisableMotion: disableMotion, closing: true})
			})
		})
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.lastH
		}
		if prog <= 0.005 || targetH <= 0 {
			deck.ClipY().Height(0).Opacity(0).IgnoreInput(true)
			st.seenClosed = true
			st.animOut = false
			st.snap = nil
			st.lastH = 0
			c.Invalidate()
			return
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog))).IgnoreInput(true)
		return
	}

	st := a.getAgentQueueDeckState(blk.ID, true)
	st.animOut = false
	st.snap = agentchat.CloneQueuedTurns(sv.Sched.QueuedTurns)
	st.snapRun = running
	if a.Host.Viewport().KeyboardOpen && !st.prevKBOpen {
		// Opening the mobile keyboard reclaims reading height for the live stream;
		// users can still tap the compact queue strip to expand without losing focus.
		st.mobileExpanded = false
	}
	st.prevKBOpen = a.Host.Viewport().KeyboardOpen

	deck := ui.Column(c.Key("composer-queue-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
	var prog float32
	if disableMotion {
		st.openPrimed = true
		prog = deck.Jump("queue-deck-"+blk.ID, 1)
	} else if st.seenClosed && !st.openPrimed {
		st.openPrimed = true
		deck.Jump("queue-deck-"+blk.ID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.openPrimed = true
		prog = a.Host.AgentProgress(deck, "queue-deck-"+blk.ID, true, c)
	}

	var inner ui.Element
	deck.Children(func() {
		inner = ui.Column(c.Key("composer-queue-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		inner.Children(func() {
			a.renderAgentQueuedTurnsDeckBody(c, agentQueueDeckBodyArgs{T: t, P: p, Tones: tones, Surf: surf, Tx: tx, Blk: blk, Pv: args.Pv, st: st, ProjectRoot: projectRoot, items: sv.Sched.QueuedTurns, Running: running, DisableMotion: disableMotion, closing: false})
		})
	})

	if ih := inner.LayoutBounds().H; ih > 0 {
		st.lastH = ih
	}
	if !disableMotion && prog < 0.999 {
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.lastH
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog)))
	}
}

type agentQueueDeckBodyArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Surf          kit.AgentSurfaceSpec
	Tx            locales.Messages
	Blk           *kit.UIBlock
	Pv            *PaneView
	st            *agentQueueDeckUIState
	ProjectRoot   string
	items         []agentproto.QueuedTurn
	Running       bool
	DisableMotion bool
	closing       bool
}

func (a *Controller) renderAgentQueuedTurnsDeckBody(c *ui.Context, args agentQueueDeckBodyArgs) {
	t, p, tones, surf, tx := args.T, args.P, args.Tones, args.Surf, args.Tx
	blk, st, items := args.Blk, args.st, args.items
	running, disableMotion, closing := args.Running, args.DisableMotion, args.closing
	if len(items) == 0 {
		return
	}
	sessionID := blk.SessionID
	primary, _, _ := kit.PixelAccents(t.Dark, p)
	sectionBg := surf.SegmentTrackBg.Alpha(kit.MapBoolFloat(t.Dark, 0.55, 0.65))
	dotCol := primary
	if !running {
		dotCol = p.Warning
	}
	compactMobile := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort()
	canCollapseMobile := compactMobile && (a.Host.Viewport().KeyboardOpen || a.Host.Viewport().IsShort())
	if canCollapseMobile && (st == nil || !st.mobileExpanded) {
		a.renderCollapsedMobileQueueBar(c, args, sectionBg, dotCol)
		return
	}

	confirmed := 0
	for _, item := range items {
		if !isOptimisticQueueID(item.ID) {
			confirmed++
			if confirmed == 2 {
				break
			}
		}
	}
	var movedID, targetID string
	var moveBefore bool
	_, windowH := c.Size()
	availableH := windowH - a.Host.Viewport().SafeTop - a.Host.Viewport().SafeBottom
	listMaxH := max(56, min(300, availableH*0.35))
	if compactMobile {
		if a.Host.Viewport().KeyboardOpen {
			listMaxH = max(56, min(104, max(0, availableH-90)*0.30))
		} else {
			listMaxH = max(76, min(176, availableH*0.26))
		}
	}
	ui.Column(c.Key("composer-queue-section-" + blk.ID)).FillWidth().MinWidth(0).
		Background(sectionBg).
		Children(func() {
			padY, padX := float32(8), float32(12)
			if compactMobile {
				padY, padX = 6, 10
			}
			ui.Column(c.Key("composer-queue-pad-"+blk.ID)).FillWidth().MinWidth(0).
				Padding(padY, padX, padY, padX).Gap(5).Children(func() {
				ui.Row(c.Key("composer-queue-hdr-" + blk.ID)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelStateDot(c, 8, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					ui.Text(c, tx.AgentQueueDeckTitle(len(items))).
						FontSize(11).FontWeight(600).TextColor(tones.Secondary).SingleLine().Shrink(0)
					ui.Box(c).Grow(1).MinWidth(4)
					hintText, hintCol := tx.AgentQueueDeckHintRunning(), tones.Tertiary
					if !running {
						hintText, hintCol = tx.AgentQueueDeckHintPaused(), p.Warning
					}
					ui.Text(c, hintText).FontSize(11).TextColor(hintCol).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					if canCollapseMobile && st != nil {
						colBtn := ui.ButtonBase(c.Key("composer-queue-collapse-"+blk.ID)).
							Size(36, 32).Radius(8).Center().Shrink(0).
							Background(surf.PopoverBg).Border(0.5, tones.CardBorder).
							Label(tx.AgentQueueDeckTitle(len(items))).Disabled(closing)
						colBtn.KeepFocus()
						if colBtn.Pressed() {
							colBtn.Background(p.Pressed)
						}
						kit.ApplyTouchPressScale(c, colBtn, 0.93, disableMotion)
						colBtn.Children(func() {
							kit.RenderDisclosureChevron(c, 11, 0.85, -90, tones.Secondary)
						})
						colBtn.OnClick(func() {
							if !closing {
								a.Host.TouchHapticSelection(c)
								st.mobileExpanded = false
							}
						})
					}
				})

				listScroll := ui.Local(c.Root(), "composer-queue-scroll-st-"+blk.ID, func() ui.ScrollState { return ui.ScrollState{} })
				ui.Box(c.Key("composer-queue-scroll-wrap-" + blk.ID)).FillWidth().MinWidth(0).Children(func() {
					ui.Scroll(c.Key("composer-queue-scroll-" + blk.ID)).
						FillWidth().MinWidth(0).MaxHeight(listMaxH).Gap(5).TrackScroll(listScroll).Children(func() {
						for idx, qt := range items {
							if compactMobile {
								a.renderCompactMobileQueuedTurnRow(c, args, qt, idx)
								continue
							}
							if mID, tID, before := a.renderDesktopQueuedTurnRow(c, args, qt, idx, confirmed); mID != "" {
								movedID, targetID, moveBefore = mID, tID, before
							}
						}
					})
					// Queued turns past the list's height fade out at its
					// bottom edge instead of ending on a cut-off card.
					if listScroll.MaxY > 1 && listScroll.Y < listScroll.MaxY-1 {
						ui.Box(c.Key("composer-queue-scroll-fade-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).
							Height(22).IgnoreInput(true).
							LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
								{Color: sectionBg.Alpha(0), At: 0},
								{Color: sectionBg, At: 1},
							}})
					}
				})
			})
			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
		})
	if movedID != "" {
		a.agentMoveQueuedTurn(sessionID, movedID, targetID, moveBefore)
	}
}

func (a *Controller) renderCollapsedMobileQueueBar(c *ui.Context, args agentQueueDeckBodyArgs, sectionBg, dotCol ui.Color) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk, st, items := args.Blk, args.st, args.items
	running, disableMotion, closing := args.Running, args.DisableMotion, args.closing
	barH := float32(44)
	quickH := float32(34)
	if a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen {
		barH = 38
		quickH = 30
	}
	firstPreview := strings.Join(strings.Fields(items[0].Prompt), " ")
	if firstPreview == "" {
		firstPreview = a.agentQueuedTurnLabel(tx, items[0])
	}
	ui.Column(c.Key("composer-queue-section-" + blk.ID)).FillWidth().MinWidth(0).
		Background(sectionBg).Children(func() {
		row := ui.Row(c.Key("composer-queue-compact-bar-"+blk.ID)).
			FillWidth().MinWidth(0).Height(barH).Padding(0, 10).Gap(6).AlignItems(ui.Center)
		row.Children(func() {
			expandBtn := ui.ButtonBase(c.Key("composer-queue-expand-" + blk.ID)).
				Grow(1).MinWidth(0).Height(barH).Gap(6).AlignItems(ui.Center).
				Label(tx.AgentQueueDeckTitle(len(items))).Disabled(closing)
			expandBtn.KeepFocus()
			kit.ApplyTouchPressScale(c, expandBtn, 0.98, disableMotion)
			expandBtn.Children(func() {
				kit.RenderPixelStateDot(c, 7, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
				ui.Text(c, tx.AgentQueueDeckTitle(len(items))).
					FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
				ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				ui.Text(c, firstPreview).
					FontSize(12.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				kit.RenderDisclosureChevron(c, 11, 0.85, 90, tones.Secondary)
			})
			expandBtn.OnClick(func() {
				if closing || st == nil {
					return
				}
				a.Host.TouchHapticSelection(c)
				st.mobileExpanded = true
			})

			firstID := items[0].ID
			quickLabel := tx.AgentSteerButton()
			quickTooltip := tx.AgentSteerTooltip()
			quickKey := "queued-steer-" + blk.ID + "-" + firstID
			quickDisabled := closing
			if !running {
				quickLabel = tx.AgentQueueSendNowButton()
				quickTooltip = tx.AgentQueueSendNowTooltip()
				quickKey = "queued-send-now-" + blk.ID + "-" + firstID
			} else if items[0].FreshContext {
				quickDisabled = true
				quickTooltip = tx.SchedTaskFreshSteerDisabledTooltip()
			}
			quickBtn := ui.ButtonBase(c.Key(quickKey)).
				Height(quickH).Padding(0, 12).Radius(quickH / 2).Center().Shrink(0).
				Label(quickLabel).Tooltip(quickTooltip).Disabled(quickDisabled)
			quickBtn.KeepFocus()
			fg := p.Accent
			if quickDisabled {
				quickBtn.Background(p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.08, 0.06))).
					Border(0.75, p.Accent.Alpha(0.22))
				fg = tones.Tertiary
			} else if quickBtn.Pressed() {
				quickBtn.Background(p.Accent)
				fg = p.AccentOnSolid
			} else if kit.TouchHover(c, quickBtn) {
				quickBtn.Background(p.Accent)
				fg = p.AccentOnSolid
			} else {
				quickBtn.Background(p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.18, 0.12))).
					Border(0.75, p.Accent.Alpha(0.42))
			}
			if !quickDisabled {
				kit.ApplyTouchPressScale(c, quickBtn, 0.95, disableMotion)
			}
			quickBtn.Children(func() {
				ui.Text(c, quickLabel).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
			})
			quickBtn.OnClick(func() {
				if quickDisabled {
					return
				}
				a.Host.TouchHapticMedium(c)
				a.agentSteerQueuedTurn(blk.ID, blk.SessionID, firstID)
			})
		})
		ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
	})
}

func (a *Controller) renderCompactMobileQueuedTurnRow(c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, rowIdx int) {
	t, p, tones, surf, tx := args.T, args.P, args.Tones, args.Surf, args.Tx
	blk, items := args.Blk, args.items
	running, disableMotion, closing := args.Running, args.DisableMotion, args.closing
	sessionID := blk.SessionID
	preview := strings.Join(strings.Fields(item.Prompt), " ")
	if preview == "" {
		preview = a.agentQueuedTurnLabel(tx, item)
	}
	cardBg := surf.PopoverBg
	if t.Dark {
		cardBg = surf.PopoverBg.Mix(p.Text, 0.045)
	}
	inlineCompact := a.Host.Viewport().KeyboardOpen || a.Host.Viewport().IsShort()
	renderActions := func(compactBtns bool) {
		btnH, iconW, actPadX := float32(38), float32(40), float32(14)
		if compactBtns {
			btnH, iconW, actPadX = 34, 36, 11
		}
		actionLabel := tx.AgentSteerButton()
		actionTooltip := tx.AgentSteerTooltip()
		actionKey := "queued-steer-" + blk.ID + "-" + item.ID
		actionDisabled := closing
		if !running {
			actionLabel = tx.AgentQueueSendNowButton()
			actionTooltip = tx.AgentQueueSendNowTooltip()
			actionKey = "queued-send-now-" + blk.ID + "-" + item.ID
		} else if item.FreshContext {
			actionDisabled = true
			actionTooltip = tx.SchedTaskFreshSteerDisabledTooltip()
		}
		actBtn := ui.ButtonBase(c.Key(actionKey)).
			Height(btnH).Padding(0, actPadX).Radius(btnH / 2).Center().Shrink(0).
			Label(actionLabel).Tooltip(actionTooltip).Disabled(actionDisabled)
		actBtn.KeepFocus()
		fg := p.Accent
		if actBtn.Pressed() {
			actBtn.Background(p.Accent)
			fg = p.AccentOnSolid
		} else {
			actBtn.Background(p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.18, 0.12))).
				Border(0.75, p.Accent.Alpha(0.42))
		}
		kit.ApplyTouchPressScale(c, actBtn, 0.95, disableMotion)
		actBtn.Children(func() {
			ui.Text(c, actionLabel).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
		})
		actBtn.OnClick(func() {
			if closing {
				return
			}
			a.Host.TouchHapticMedium(c)
			a.agentSteerQueuedTurn(blk.ID, blk.SessionID, item.ID)
		})

		editBtn := ui.ButtonBase(c.Key("queued-edit-"+blk.ID+"-"+item.ID)).
			Size(iconW, btnH).Radius(8).Center().Shrink(0).
			Background(surf.SegmentTrackBg.Alpha(0.7)).
			Label(tx.AgentQueueEditTooltip()).Tooltip(tx.AgentQueueEditTooltip()).
			Disabled(closing)
		editBtn.KeepFocus()
		editCol := tones.Secondary
		if editBtn.Pressed() {
			editBtn.Background(p.Pressed)
			editCol = p.Text
		}
		kit.ApplyTouchPressScale(c, editBtn, 0.93, disableMotion)
		editBtn.Children(func() {
			kit.AgentSquarePenIcon.StandardView(c, editCol)
		})
		editBtn.OnClick(func() {
			if closing {
				return
			}
			a.Host.TouchHapticLight(c)
			a.AgentEditQueuedTurn(c, blk.ID, blk.SessionID, item.ID)
		})

		rmBtn := ui.ButtonBase(c.Key("queued-remove-"+blk.ID+"-"+item.ID)).
			Size(iconW, btnH).Radius(8).Center().Shrink(0).
			Background(surf.SegmentTrackBg.Alpha(0.7)).
			Label(tx.AgentQueueRemoveTooltip()).Tooltip(tx.AgentQueueRemoveTooltip()).
			Disabled(closing)
		rmBtn.KeepFocus()
		rmCol := tones.Tertiary
		if rmBtn.Pressed() {
			rmBtn.Background(p.DangerContainer)
			rmCol = p.DangerOnContainer
		}
		kit.ApplyTouchPressScale(c, rmBtn, 0.93, disableMotion)
		rmBtn.Children(func() {
			kit.CloseIcon.StandardView(c, rmCol)
		})
		rmBtn.OnClick(func() {
			if closing {
				return
			}
			a.Host.TouchHapticWarning(c)
			a.agentRemoveQueuedTurn(blk.SessionID, item.ID)
		})
	}
	if inlineCompact {
		ui.Row(c.Key("queued-turn-row-"+blk.ID+"-"+item.ID)).
			FillWidth().MinWidth(0).MinHeight(42).
			Padding(4, 6, 4, 9).Gap(6).Radius(10).AlignItems(ui.Center).
			Background(cardBg).Border(0.75, tones.CardBorder).
			Children(func() {
				ui.Row(c.Key("queued-message-" + blk.ID + "-" + item.ID)).
					Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
					if len(items) > 1 {
						ui.Box(c).Height(18).Padding(0, 5).Radius(5).Center().Shrink(0).
							Background(surf.SegmentTrackBg).Children(func() {
							ui.Text(c, fmt.Sprintf("#%d", rowIdx+1)).
								Font(a.Host.MonoFontFamily()).FontSize(10.5).FontWeight(600).
								TextColor(tones.Tertiary).SingleLine()
						})
					}
					ui.Text(c, preview).FontSize(12.5).TextColor(p.Text).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
				ui.Row(c.Key("queued-actions-" + blk.ID + "-" + item.ID)).
					Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
					renderActions(true)
				})
			})
		return
	}
	ui.Column(c.Key("queued-turn-row-"+blk.ID+"-"+item.ID)).
		FillWidth().MinWidth(0).
		Padding(6, 9, 5, 9).Gap(5).Radius(10).
		Background(cardBg).Border(0.75, tones.CardBorder).
		Children(func() {
			ui.Row(c.Key("queued-message-" + blk.ID + "-" + item.ID)).
				FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Start).Children(func() {
				if len(items) > 1 {
					ui.Box(c).Height(18).Padding(0, 5).Radius(5).Center().Shrink(0).
						Background(surf.SegmentTrackBg).Children(func() {
						ui.Text(c, fmt.Sprintf("#%d", rowIdx+1)).
							Font(a.Host.MonoFontFamily()).FontSize(10.5).FontWeight(600).
							TextColor(tones.Tertiary).SingleLine()
					})
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					if item.ScheduledTaskID != "" || item.FreshContext {
						ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
							if item.ScheduledTaskID != "" {
								lbl := a.Host.ScheduledTasks().TaskTitleByID(sessionID, item.ScheduledTaskID)
								if lbl == "" {
									lbl = tx.SchedTaskPromptBadge()
								}
								ui.Box(c).Padding(1, 6).Radius(99).Background(p.Accent.Alpha(0.12)).Children(func() {
									ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…").MaxWidth(160)
								})
							}
							if item.FreshContext {
								ui.Box(c).Padding(1, 6).Radius(99).Background(p.Text.Alpha(0.08)).Children(func() {
									ui.Text(c, tx.SchedTaskFreshContextBadge()).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
								})
							}
						})
					}
					previewMC := userMessageBodyRenderCtx{
						Tones: tones, P: p, Tx: tx, pv: args.Pv, location: a.AgentMessageLocation(blk.ID, args.ProjectRoot),
					}
					a.renderCompactQueuedTurnPreview(c, previewMC, preview, cardBg, blk.ID+"-"+item.ID)
				})
			})
			ui.Row(c.Key("queued-actions-" + blk.ID + "-" + item.ID)).
				FillWidth().MinWidth(0).Gap(6).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				renderActions(false)
			})
		})
}

func (a *Controller) renderDesktopQueuedTurnRow(
	c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, rowIdx, confirmed int,
) (movedID, targetID string, moveBefore bool) {
	p, tones, surf, tx := args.P, args.Tones, args.Surf, args.Tx
	blk, projectRoot, items := args.Blk, args.ProjectRoot, args.items
	closing := args.closing
	sessionID := blk.SessionID
	row := ui.Row(c.Key("queued-turn-row-"+blk.ID+"-"+item.ID)).
		FillWidth().MinWidth(0).MinHeight(32).
		Padding(4, 6, 4, 10).Gap(8).Radius(8).AlignItems(ui.Start).
		Background(surf.PopoverBg).Border(0.5, tones.CardBorder)

	reorderable := !closing && confirmed >= 2 && !isOptimisticQueueID(item.ID)
	if reorderable {
		drag, dropped := ui.Drop[agentQueueDrag](row)
		if !dropped {
			drag, _ = ui.DragOver[agentQueueDrag](row)
		}
		if drag.BlockID == blk.ID && drag.SessionID == sessionID && drag.queueID != item.ID {
			from := slices.IndexFunc(items, func(qt agentproto.QueuedTurn) bool { return qt.ID == drag.queueID })
			if from >= 0 {
				before := from > rowIdx
				if dropped {
					movedID, targetID, moveBefore = drag.queueID, item.ID, before
				} else {
					row.DrawOver(func(pt *ui.Painter, r ui.Rect) {
						y := r.Y
						if !before {
							y += r.H - 2
						}
						pt.Fill(ui.Rect{X: r.X + 4, Y: y, W: max(0, r.W-8), H: 2}, p.Accent, 1)
					})
				}
			}
		}
	}

	row.Children(func() {
		messageKey := "queued-message-" + blk.ID + "-" + item.ID
		message := ui.Row(c.Key(messageKey)).
			Grow(1).MinWidth(0).MinHeight(24).AlignItems(ui.Start).Gap(8).Radius(5)
		gripColor := tones.Tertiary
		if reorderable {
			message.Drag(agentQueueDrag{blk.ID, sessionID, item.ID}).
				Cursor(ui.CursorGrab).Tooltip(tx.AgentQueueReorderTooltip()).
				Focusable().FocusRing(true).Label(a.agentQueuedTurnLabel(tx, item))
			if message.Dragging() {
				message.Cursor(ui.CursorGrabbing).Opacity(0.38).Background(surf.SegmentTrackBg)
			} else if message.Hovered() || message.FocusVisible() {
				gripColor = tones.Secondary
			}
			if rowIdx > 0 && !isOptimisticQueueID(items[rowIdx-1].ID) {
				previous := items[rowIdx-1].ID
				message.OnShortcut(0, ui.KeyUp, func() {
					a.agentMoveQueuedTurn(sessionID, item.ID, previous, true)
				})
			}
			if rowIdx+1 < len(items) && !isOptimisticQueueID(items[rowIdx+1].ID) {
				next := items[rowIdx+1].ID
				message.OnShortcut(0, ui.KeyDown, func() {
					a.agentMoveQueuedTurn(sessionID, item.ID, next, false)
				})
			}
		}
		message.Children(func() {
			if len(items) > 1 {
				ui.Row(c).Height(24).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					kit.IconRef{
						Symbol: "line.3.horizontal",
						SVG: ui.MustParseSVG([]byte(
							`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round">` +
								`<path d="M3 4.75h10M3 8h10M3 11.25h10"/>` +
								`</svg>`,
						)),
					}.StandardView(c, gripColor)
					ui.Box(c).Height(18).Padding(0, 5).Radius(5).Center().Shrink(0).
						Background(surf.SegmentTrackBg).Children(func() {
						ui.Text(c, fmt.Sprintf("#%d", rowIdx+1)).
							Font(a.Host.MonoFontFamily()).FontSize(10.5).FontWeight(600).
							TextColor(tones.Tertiary).SingleLine()
					})
				})
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				if item.ScheduledTaskID != "" || item.FreshContext {
					ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
						if item.ScheduledTaskID != "" {
							lbl := a.Host.ScheduledTasks().TaskTitleByID(sessionID, item.ScheduledTaskID)
							if lbl == "" {
								lbl = tx.SchedTaskPromptBadge()
							}
							ui.Row(c).Padding(1, 6).Radius(99).Gap(4).AlignItems(ui.Center).Background(p.Accent.Alpha(0.12)).Children(func() {
								kit.TdAutomateIcon.StandardView(c, p.Accent).Shrink(0)
								ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…").MaxWidth(180)
							})
						}
						if item.FreshContext {
							ui.Box(c).Padding(1, 6).Radius(99).Background(p.Text.Alpha(0.08)).Children(func() {
								ui.Text(c, tx.SchedTaskFreshContextBadge()).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
							})
						}
					})
				}
				body := ui.Box(c.Key("queued-message-body")).FillWidth().MinWidth(0)
				qItem := &AgentRenderItem{
					UIKey: messageKey, Text: item.Prompt, Attachments: item.Attachments,
					Media: item.Media, Skills: item.Skills, Mentions: item.Mentions,
				}
				a.renderAgentUserMessageBody(c, body, agentUserMsgBodyArgs{
					Tones: tones, P: p, Tx: tx,
					Pv:       args.Pv,
					location: a.AgentMessageLocation(blk.ID, projectRoot), Item: qItem,
				})
			})
		})

		a.renderDesktopQueuedTurnRowActions(c, args, item, rowIdx)
	})
	return movedID, targetID, moveBefore
}

func (a *Controller) renderDesktopQueuedTurnRowActions(c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, rowIdx int) {
	t, p, tones, surf, tx := args.T, args.P, args.Tones, args.Surf, args.Tx
	blk := args.Blk
	running, disableMotion, closing := args.Running, args.DisableMotion, args.closing
	if running {
		steerTooltip := tx.AgentSteerTooltip()
		steerDisabled := closing
		if item.FreshContext {
			steerDisabled = true
			steerTooltip = tx.SchedTaskFreshSteerDisabledTooltip()
		} else if rowIdx == 0 && !kit.UsesTouchControls(c) {
			steerTooltip += kit.PlatformCmdKeyText(" (⌘↩)", " (Ctrl+Enter)")
		}
		steerBtn := ui.ButtonBase(c.Key("queued-steer-"+blk.ID+"-"+item.ID)).
			Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Label(tx.AgentSteerButton()).Tooltip(steerTooltip).
			Disabled(steerDisabled)
		fg := p.Accent
		if steerBtn.Pressed() {
			steerBtn.Background(p.Accent)
			fg = p.AccentOnSolid
			if !disableMotion && !kit.UsesTouchControls(c) {
				steerBtn.Scale(0.96, 0.96)
			}
		} else if steerBtn.Hovered() {
			steerBtn.Background(p.Accent)
			fg = p.AccentOnSolid
		} else {
			steerBtn.Background(p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.18, 0.12))).
				Border(0.75, p.Accent.Alpha(0.42))
		}
		steerBtn.Children(func() {
			ui.Text(c, tx.AgentSteerButton()).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
		})
		steerBtn.OnClick(func() {
			if closing {
				return
			}
			a.agentSteerQueuedTurn(blk.ID, blk.SessionID, item.ID)
		})
	} else {
		sendNowTooltip := tx.AgentQueueSendNowTooltip()
		if rowIdx == 0 && !kit.UsesTouchControls(c) {
			sendNowTooltip += kit.PlatformCmdKeyText(" (⌘↩)", " (Ctrl+Enter)")
		}
		sendNowBtn := ui.ButtonBase(c.Key("queued-send-now-"+blk.ID+"-"+item.ID)).
			Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Label(tx.AgentQueueSendNowButton()).Tooltip(sendNowTooltip).
			Disabled(closing)
		fg := p.Accent
		if sendNowBtn.Pressed() {
			sendNowBtn.Background(p.Accent)
			fg = p.AccentOnSolid
			if !disableMotion && !kit.UsesTouchControls(c) {
				sendNowBtn.Scale(0.96, 0.96)
			}
		} else if sendNowBtn.Hovered() {
			sendNowBtn.Background(p.Accent)
			fg = p.AccentOnSolid
		} else {
			sendNowBtn.Background(p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.18, 0.12))).
				Border(0.75, p.Accent.Alpha(0.42))
		}
		sendNowBtn.Children(func() {
			ui.Text(c, tx.AgentQueueSendNowButton()).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
		})
		sendNowBtn.OnClick(func() {
			if closing {
				return
			}
			a.agentSteerQueuedTurn(blk.ID, blk.SessionID, item.ID)
		})
	}

	editBtn := ui.ButtonBase(c.Key("queued-edit-"+blk.ID+"-"+item.ID)).
		Size(24, 24).Radius(6).Center().Shrink(0).
		Label(tx.AgentQueueEditTooltip()).Tooltip(tx.AgentQueueEditTooltip()).
		Disabled(closing)
	editCol := tones.Secondary
	if editBtn.Pressed() {
		editBtn.Background(p.Pressed)
		editCol = p.Text
		if !disableMotion && !kit.UsesTouchControls(c) {
			editBtn.Scale(0.95, 0.95)
		}
	} else if editBtn.Hovered() {
		editBtn.Background(surf.RowHover)
		editCol = p.Text
	}
	editBtn.Children(func() {
		kit.AgentSquarePenIcon.StandardView(c, editCol)
	})
	editBtn.OnClick(func() {
		if closing {
			return
		}
		a.AgentEditQueuedTurn(c, blk.ID, blk.SessionID, item.ID)
	})

	rmBtn := ui.ButtonBase(c.Key("queued-remove-"+blk.ID+"-"+item.ID)).
		Size(24, 24).Radius(6).Center().Shrink(0).
		Label(tx.AgentQueueRemoveTooltip()).Tooltip(tx.AgentQueueRemoveTooltip()).
		Disabled(closing)
	rmCol := tones.Tertiary
	if rmBtn.Pressed() {
		rmBtn.Background(p.DangerContainer)
		rmCol = p.DangerOnContainer
		if !disableMotion && !kit.UsesTouchControls(c) {
			rmBtn.Scale(0.95, 0.95)
		}
	} else if rmBtn.Hovered() {
		rmBtn.Background(surf.RowHover)
		rmCol = p.Danger
	}
	rmBtn.Children(func() {
		kit.CloseIcon.StandardView(c, rmCol)
	})
	rmBtn.OnClick(func() {
		if closing {
			return
		}
		a.agentRemoveQueuedTurn(blk.SessionID, item.ID)
	})
}

// renderCompactQueuedTurnPreview shows a phone queued turn's prompt clipped
// to two lines. When the prompt runs past them, the end of the last line
// fades out, so it never stops mid-word with no sign that more follows.
func (a *Controller) renderCompactQueuedTurnPreview(c *ui.Context, mc userMessageBodyRenderCtx, preview string, cardBg ui.Color, key string) {
	lineH := a.Host.ContentFontSize() * a.Host.ProseLineHeight()
	ui.Box(c.Key("queued-preview-" + key)).FillWidth().MinWidth(0).Children(func() {
		md := a.renderUserMessageMarkdown(c, mc, preview).
			FillWidth().MinWidth(0).MaxHeight(2 * lineH).Clip()
		w := md.LayoutBounds().W
		if w <= 0 {
			return
		}
		span := ui.Span{Text: preview, Size: a.Host.ContentFontSize()}
		_, oneH := c.MeasureText(0, ui.Span{Text: "Ag", Size: span.Size})
		if _, h := c.MeasureText(w, span); oneH <= 0 || h <= 2.5*oneH {
			return
		}
		ui.Box(c.Key("queued-preview-fade-" + key)).Absolute().Right(0).Bottom(0).
			Width(64).Height(lineH).IgnoreInput(true).
			LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
				{Color: cardBg.Alpha(0), At: 0},
				{Color: cardBg, At: 0.75},
			}})
	})
}
