package chat

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
)

func (st *agentQueueDeckUIState) resetClosed() {
	st.seenClosed = true
	st.openPrimed = false
	st.animOut = false
	st.snap = nil
	st.lastH = 0
	st.collapse.lastBodyH = 0
	st.collapse.collapsed = false
	st.collapse.userToggled = false
	st.collapse.jumpBodyProg = true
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
			st.resetClosed()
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
			st.resetClosed()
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

	compactMobile := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort()
	kbOpen := a.Host.Viewport().KeyboardOpen
	autoCollapse := compactMobile && (kbOpen || a.Host.Viewport().IsShort())
	col := &st.collapse
	if col.sessionID != blk.SessionID {
		col.sessionID = blk.SessionID
		col.collapsed = autoCollapse
		col.userToggled = false
		col.lastBodyH = 0
		col.jumpBodyProg = true
	} else if st.seenClosed && !st.openPrimed {
		col.collapsed = autoCollapse
		col.userToggled = false
		col.lastBodyH = 0
		col.jumpBodyProg = true
	}
	if kbOpen && !col.prevKBOpen {
		// Opening the mobile keyboard reclaims reading height for the live stream;
		// users can still tap the compact queue strip to expand without losing focus.
		col.collapsed = true
	} else if autoCollapse != col.prevAutoCollapse && !col.userToggled {
		col.collapsed = autoCollapse
	}
	col.prevKBOpen = kbOpen
	col.prevAutoCollapse = autoCollapse

	deck := ui.Column(c.Key("composer-queue-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
	var prog float32
	if disableMotion {
		st.openPrimed = true
		st.seenClosed = false
		prog = deck.Jump("queue-deck-"+blk.ID, 1)
	} else if st.seenClosed && !st.openPrimed {
		st.openPrimed = true
		st.seenClosed = false
		deck.Jump("queue-deck-"+blk.ID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.openPrimed = true
		st.seenClosed = false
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
	t, p, surf := args.T, args.P, args.Surf
	st, items := args.st, args.items
	if len(items) == 0 {
		return
	}
	primary, _, _ := kit.PixelAccents(t.Dark, p)
	trayBg := surf.PopoverBg.Mix(p.Text, kit.MapBoolFloat(t.Dark, 0.035, 0.022))
	dotCol := primary
	if !args.Running {
		dotCol = args.Tones.Tertiary
	}
	compactMobile := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort()
	expanded := st == nil || !st.collapse.collapsed
	if compactMobile && !expanded {
		a.renderCollapsedMobileQueueBar(c, args, trayBg, dotCol)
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
	_, windowH := c.Size()
	availableH := windowH - a.Host.Viewport().SafeTop - a.Host.Viewport().SafeBottom
	listMaxH := max(64, min(220, availableH*0.28))
	if compactMobile {
		if a.Host.Viewport().KeyboardOpen {
			listMaxH = max(56, min(104, max(0, availableH-90)*0.30))
		} else {
			listMaxH = max(76, min(176, availableH*0.26))
		}
		a.renderExpandedMobileQueueDeck(c, args, trayBg, dotCol, listMaxH)
		return
	}
	movedID, targetID, moveBefore := a.renderDesktopQueueDeck(c, args, trayBg, dotCol, listMaxH, confirmed)
	if movedID != "" {
		a.agentMoveQueuedTurn(args.Blk.SessionID, movedID, targetID, moveBefore)
	}
}

func (a *Controller) renderExpandedMobileQueueDeck(
	c *ui.Context, args agentQueueDeckBodyArgs, sectionBg, dotCol ui.Color, listMaxH float32,
) {
	p, tones, tx := args.P, args.Tones, args.Tx
	blk, st, items := args.Blk, args.st, args.items
	running, disableMotion, closing := args.Running, args.DisableMotion, args.closing
	ui.Column(c.Key("composer-queue-section-" + blk.ID)).FillWidth().MinWidth(0).
		Background(sectionBg).Children(func() {
		ui.Column(c.Key("composer-queue-pad-"+blk.ID)).FillWidth().MinWidth(0).
			Padding(6, 10, 6, 10).Gap(5).Children(func() {
			hdrBtn := ui.ButtonBase(c.Key("composer-queue-collapse-"+blk.ID)).
				FillWidth().MinWidth(0).MinHeight(32).Padding(0, 4).Radius(8).Gap(6).
				AlignItems(ui.Center).Justify(ui.Start).
				Label(tx.AgentQueueDeckTitle(len(items))).
				Tooltip(tx.AgentQueueDeckCollapseTooltip()).Disabled(closing)
			hdrBtn.KeepFocus()
			if hdrBtn.Pressed() {
				hdrBtn.Background(p.Pressed)
			}
			kit.ApplyTouchPressScale(c, hdrBtn, 0.98, disableMotion)
			hdrBtn.Children(func() {
				kit.RenderPixelStateDot(c, 7, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
				ui.Text(c, tx.AgentQueueDeckTitle(len(items))).
					FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine().Shrink(0)
				kit.RenderDisclosureChevron(c, 11, 0.85, 90, tones.Tertiary)
				ui.Box(c).Grow(1).MinWidth(4)
				if running {
					ui.Text(c, tx.AgentQueueDeckHintRunning()).
						FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})
			hdrBtn.OnClick(func() {
				if closing || st == nil {
					return
				}
				a.Host.TouchHapticSelection(c)
				st.collapse.collapsed = true
				st.collapse.userToggled = true
			})

			a.renderAgentQueuedTurnsList(c, args, listMaxH, sectionBg, true, 0)
		})
		ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.75))
	})
}

func (a *Controller) renderDesktopQueueDeck(
	c *ui.Context, args agentQueueDeckBodyArgs, sectionBg, dotCol ui.Color, listMaxH float32, confirmed int,
) (movedID, targetID string, moveBefore bool) {
	p, tones, surf, tx := args.P, args.Tones, args.Surf, args.Tx
	blk, st, items := args.Blk, args.st, args.items
	running, disableMotion, closing := args.Running, args.DisableMotion, args.closing
	expanded := st == nil || !st.collapse.collapsed

	section := ui.Column(c.Key("composer-queue-section-" + blk.ID)).FillWidth().MinWidth(0).
		Background(sectionBg)

	var bodyProg float32
	if disableMotion || closing || (st != nil && st.collapse.jumpBodyProg) {
		if st != nil && !closing {
			st.collapse.jumpBodyProg = false
		}
		bodyProg = section.Jump("queue-deck-expand-"+blk.ID, kit.BoolToFloat(expanded))
	} else {
		bodyProg = a.Host.AgentProgress(section, "queue-deck-expand-"+blk.ID, expanded, c)
	}

	section.Children(func() {
		padTop := 5 + 1*bodyProg
		padBottom := 5 + 3*bodyProg
		ui.Column(c.Key("composer-queue-pad-"+blk.ID)).FillWidth().MinWidth(0).
			Padding(padTop, 6, padBottom, 6).Children(func() {
			ui.Row(c.Key("composer-queue-hdr-" + blk.ID)).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				toggleTooltip := tx.AgentQueueDeckCollapseTooltip()
				if !expanded {
					toggleTooltip = tx.AgentQueueDeckExpandTooltip()
				}
				toggleBtn := ui.ButtonBase(c.Key("composer-queue-toggle-"+blk.ID)).
					Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(7).
					Gap(6).AlignItems(ui.Center).Justify(ui.Start).
					Label(tx.AgentQueueDeckTitle(len(items))).Tooltip(toggleTooltip).
					Disabled(closing)
				toggleBtn.KeepFocus()
				activeToggle := toggleBtn.Hovered() || toggleBtn.Pressed()
				if toggleBtn.Pressed() {
					toggleBtn.Background(p.Pressed)
				} else if toggleBtn.Hovered() {
					toggleBtn.Background(surf.RowHover)
				}
				kit.ApplyHoverColorTransition(c, toggleBtn)
				toggleBtn.Children(func() {
					titleCol := tones.Secondary
					chevCol := tones.Tertiary
					if activeToggle {
						titleCol = p.Text
						chevCol = tones.Secondary
					}
					kit.RenderPixelStateDot(c, 7, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					ui.Text(c, tx.AgentQueueDeckTitle(len(items))).
						FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(titleCol).SingleLine().Shrink(0)
					kit.RenderDisclosureChevron(c, 11, 0.85, bodyProg*90, chevCol)
					if !expanded {
						a.renderCollapsedQueuedTurnPreview(c, args, items[0], "queued-collapsed-")
					} else {
						ui.Box(c).Grow(1).MinWidth(4)
						if running {
							ui.Text(c, tx.AgentQueueDeckHintRunning()).
								FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
						}
					}
				})
				toggleBtn.OnClick(func() {
					if closing || st == nil {
						return
					}
					st.collapse.collapsed = !st.collapse.collapsed
					st.collapse.userToggled = true
					c.Invalidate()
				})

				if !expanded {
					ui.Box(c).Padding(0, 8, 0, 0).Shrink(0).Children(func() {
						a.renderDesktopQueuedPrimaryAction(c, args, items[0], 0, "queued-collapsed-", true)
					})
				}
			})

			if expanded || bodyProg > 0.005 {
				bodyWrap := ui.Column(c.Key("composer-queue-body-wrap-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
				var bodyInner ui.Element
				bodyWrap.Children(func() {
					bodyInner = ui.Column(c.Key("composer-queue-body-inner-"+blk.ID)).FillWidth().MinWidth(0).Shrink(0).
						Padding(2, 0, 0, 0)
					if !disableMotion && bodyProg < 0.999 {
						bodyInner.Translate(0, (1-bodyProg)*-4)
						bodyInner.Opacity(max(0, min(1, bodyProg)))
					}
					bodyInner.Children(func() {
						movedID, targetID, moveBefore = a.renderAgentQueuedTurnsList(c, args, listMaxH, sectionBg, false, confirmed)
					})
				})
				if bh := bodyInner.LayoutBounds().H; bh > 0 && st != nil {
					st.collapse.lastBodyH = bh
				}
				if !disableMotion && bodyProg < 0.999 {
					targetH := bodyInner.LayoutBounds().H
					if targetH <= 0 && st != nil {
						targetH = st.collapse.lastBodyH
					}
					if targetH > 0 {
						bodyWrap.ClipY().Height(max(0, bodyProg) * targetH)
					} else if !expanded {
						bodyWrap.ClipY().Height(0)
					}
					if !expanded {
						bodyWrap.IgnoreInput(true)
					}
				}
			}
		})
		ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.75))
	})
	return movedID, targetID, moveBefore
}

// renderCollapsedQueuedTurnPreview draws the first queued turn in a collapsed
// queue bar. Inline session references must stay chips: their serialized
// prompt payload is provider wire data, never user-visible text.
func (a *Controller) renderCollapsedQueuedTurnPreview(c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, keyPrefix string) {
	preview := a.agentQueuedTurnPreviewLine(item)
	if preview == "" {
		if label := a.agentQueuedTurnLabel(args.Tx, item); label != "" {
			ui.Text(c, label).FontSize(kit.FontLabel).TextColor(args.Tones.Secondary).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			return
		}
		ui.Box(c).Grow(1).MinWidth(4)
		return
	}
	if refs := CollectAgentPromptReferences(preview); len(refs) > 0 {
		lineH := a.Host.ContentFontSize() * a.Host.ProseLineHeight()
		ui.Row(c.Key(keyPrefix + "preview-" + args.Blk.ID + "-" + item.ID)).
			Grow(1).MinWidth(0).
			MaxHeight(max(lineH+2, kit.AgentSidebarPreviewControlHeight)).
			Clip().AlignItems(ui.Center).Children(func() {
			a.renderAgentUserCitationBody(c, agentCitationCardArgs{
				P: args.P, Tones: args.Tones, Tx: args.Tx,
				BlockID: args.Blk.ID, ProjectRoot: args.ProjectRoot,
				Key: keyPrefix + item.ID, Text: preview, Pv: args.Pv,
				refs: refs, Item: &AgentRenderItem{Text: preview}, sidebarPreview: true,
			})
		})
		return
	}
	a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
		T: args.T, Pv: args.Pv, BlockID: args.Blk.ID, ProjectRoot: args.ProjectRoot, Tx: args.Tx,
		Source: preview, Style: AgentMarkdownUserStyle,
		Tone: args.Tones.Secondary, Streaming: true, MaxLines: 1,
	}).Grow(1).MinWidth(0)
}

func (a *Controller) renderAgentQueuedTurnsList(
	c *ui.Context, args agentQueueDeckBodyArgs, listMaxH float32, sectionBg ui.Color,
	compactMobile bool, confirmed int,
) (movedID, targetID string, moveBefore bool) {
	blk, items, tones := args.Blk, args.items, args.Tones
	listScroll := ui.Local(c.Root(), "composer-queue-scroll-st-"+blk.ID, func() ui.ScrollState { return ui.ScrollState{} })
	rowGap := float32(0)
	if compactMobile {
		rowGap = 5
	}
	ui.Box(c.Key("composer-queue-scroll-wrap-" + blk.ID)).FillWidth().MinWidth(0).Children(func() {
		ui.Scroll(c.Key("composer-queue-scroll-" + blk.ID)).
			FillWidth().MinWidth(0).MaxHeight(listMaxH).Gap(rowGap).TrackScroll(listScroll).Children(func() {
			for idx, qt := range items {
				if compactMobile {
					a.renderCompactMobileQueuedTurnRow(c, args, qt, idx)
					continue
				}
				if idx > 0 {
					ui.Box(c).FillWidth().Height(0.5).Margin(2, 8).Background(tones.CardBorder.Alpha(0.45))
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
				Height(24).IgnoreInput(true).
				LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
					{Color: sectionBg.Alpha(0), At: 0},
					{Color: sectionBg, At: 1},
				}})
		}
	})
	return movedID, targetID, moveBefore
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
	ui.Column(c.Key("composer-queue-section-" + blk.ID)).FillWidth().MinWidth(0).
		Background(sectionBg).Children(func() {
		row := ui.Row(c.Key("composer-queue-compact-bar-"+blk.ID)).
			FillWidth().MinWidth(0).Height(barH).Padding(0, 10).Gap(6).AlignItems(ui.Center)
		row.Children(func() {
			expandBtn := ui.ButtonBase(c.Key("composer-queue-expand-" + blk.ID)).
				Grow(1).MinWidth(0).Height(barH).Gap(6).AlignItems(ui.Center).
				Label(tx.AgentQueueDeckTitle(len(items))).
				Tooltip(tx.AgentQueueDeckExpandTooltip()).Disabled(closing)
			expandBtn.KeepFocus()
			kit.ApplyTouchPressScale(c, expandBtn, 0.98, disableMotion)
			expandBtn.Children(func() {
				kit.RenderPixelStateDot(c, 7, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
				ui.Text(c, tx.AgentQueueDeckTitle(len(items))).
					FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Shrink(0)
				kit.RenderDisclosureChevron(c, 11, 0.85, 0, tones.Tertiary)
				a.renderCollapsedQueuedTurnPreview(c, args, items[0], "queued-compact-")
			})
			expandBtn.OnClick(func() {
				if closing || st == nil {
					return
				}
				a.Host.TouchHapticSelection(c)
				st.collapse.collapsed = false
				st.collapse.userToggled = true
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
			fg := p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.85, 0.80))
			if quickDisabled {
				quickBtn.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.05, 0.04)))
				fg = tones.Tertiary
			} else if quickBtn.Pressed() || kit.TouchHover(c, quickBtn) {
				quickBtn.Background(p.Accent)
				fg = p.AccentOnSolid
			} else {
				quickBtn.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.09, 0.06)))
			}
			if !quickDisabled {
				kit.ApplyTouchPressScale(c, quickBtn, 0.95, disableMotion)
			}
			quickBtn.Children(func() {
				ui.Text(c, quickLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
			})
			quickBtn.OnClick(func() {
				if quickDisabled {
					return
				}
				a.Host.TouchHapticMedium(c)
				a.agentSteerQueuedTurn(blk.ID, blk.SessionID, firstID)
			})
		})
		ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.75))
	})
}

// renderCompactQueuedRowActions renders the steer/send, edit, and remove
// controls shared by both compact queued-turn row layouts.
func (a *Controller) renderCompactQueuedRowActions(c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, compactBtns bool) {
	t, p, tones, surf, tx := args.T, args.P, args.Tones, args.Surf, args.Tx
	blk := args.Blk
	running, disableMotion, closing := args.Running, args.DisableMotion, args.closing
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
		ui.Text(c, actionLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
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

func (a *Controller) renderDesktopQueuedTurnRow(
	c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, rowIdx, confirmed int,
) (movedID, targetID string, moveBefore bool) {
	p, tones, surf, tx := args.P, args.Tones, args.Surf, args.Tx
	blk, projectRoot, items := args.Blk, args.ProjectRoot, args.items
	closing := args.closing
	sessionID := blk.SessionID
	row := ui.Row(c.Key("queued-turn-row-"+blk.ID+"-"+item.ID)).
		FillWidth().MinWidth(0).MinHeight(34).
		Padding(7, 8).Gap(10).Radius(8).AlignItems(ui.Start)
	if row.Hovered() {
		row.Background(surf.RowHover)
	}
	kit.ApplyHoverColorTransition(c, row)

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
				ui.Row(c).Height(22).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					kit.IconRef{
						Symbol: "line.3.horizontal",
						SVG: ui.MustParseSVG([]byte(
							`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round">` +
								`<path d="M3 4.75h10M3 8h10M3 11.25h10"/>` +
								`</svg>`,
						)),
					}.StandardView(c, gripColor)
					ui.Text(c, fmt.Sprintf("#%d", rowIdx+1)).
						Font(a.Host.MonoFontFamily()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
						TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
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
								a.renderAgentLabelMarkdown(c, blk.ID, projectRoot, tx, lbl, p.Accent).
									Shrink(1).MaxWidth(180)
							})
						}
						if item.FreshContext {
							ui.Box(c).Padding(1, 6).Radius(99).Background(p.Text.Alpha(0.08)).Children(func() {
								ui.Text(c, tx.SchedTaskFreshContextBadge()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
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
					picturesInText: true,
				})
			})
		})

		a.renderDesktopQueuedTurnRowActions(c, args, item, rowIdx, row.Hovered())
	})
	return movedID, targetID, moveBefore
}

func (a *Controller) renderDesktopQueuedPrimaryAction(
	c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, rowIdx int, keyPrefix string, keepFocus bool,
) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk := args.Blk
	running, disableMotion, closing := args.Running, args.DisableMotion, args.closing
	actionLabel := tx.AgentSteerButton()
	actionTooltip := tx.AgentSteerTooltip()
	actionKey := keyPrefix + "steer-" + blk.ID + "-" + item.ID
	actionDisabled := closing
	if running {
		if item.FreshContext {
			actionDisabled = true
			actionTooltip = tx.SchedTaskFreshSteerDisabledTooltip()
		} else if rowIdx == 0 && !kit.UsesTouchControls(c) {
			actionTooltip += kit.PlatformCmdKeyText(" (⌘↩)", " (Ctrl+Enter)")
		}
	} else {
		actionLabel = tx.AgentQueueSendNowButton()
		actionTooltip = tx.AgentQueueSendNowTooltip()
		actionKey = keyPrefix + "send-now-" + blk.ID + "-" + item.ID
		if rowIdx == 0 && !kit.UsesTouchControls(c) {
			actionTooltip += kit.PlatformCmdKeyText(" (⌘↩)", " (Ctrl+Enter)")
		}
	}
	actBtn := ui.ButtonBase(c.Key(actionKey)).
		Height(24).Padding(0, 9).Radius(12).Center().Shrink(0).
		Label(actionLabel).Tooltip(actionTooltip).
		Disabled(actionDisabled)
	if keepFocus {
		actBtn.KeepFocus()
	}
	fg := tones.Secondary
	if actionDisabled {
		actBtn.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.05, 0.04)))
		fg = tones.Tertiary
	} else if actBtn.Pressed() {
		actBtn.Background(p.Accent)
		fg = p.AccentOnSolid
		if !disableMotion && !kit.UsesTouchControls(c) {
			actBtn.Scale(0.96, 0.96)
		}
	} else if actBtn.Hovered() {
		actBtn.Background(p.Accent)
		fg = p.AccentOnSolid
	} else {
		actBtn.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.08, 0.06)))
		fg = p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.82, 0.78))
	}
	kit.ApplyHoverColorTransition(c, actBtn)
	actBtn.Children(func() {
		ui.Text(c, actionLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
	actBtn.OnClick(func() {
		if actionDisabled {
			return
		}
		a.agentSteerQueuedTurn(blk.ID, blk.SessionID, item.ID)
	})
}

func (a *Controller) renderDesktopQueuedTurnRowActions(c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, rowIdx int, rowHovered bool) {
	p, tones, surf, tx := args.P, args.Tones, args.Surf, args.Tx
	blk := args.Blk
	disableMotion, closing := args.DisableMotion, args.closing
	ui.Row(c.Key("queued-actions-" + blk.ID + "-" + item.ID)).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
		a.renderDesktopQueuedPrimaryAction(c, args, item, rowIdx, "queued-", false)

		editBtn := ui.ButtonBase(c.Key("queued-edit-"+blk.ID+"-"+item.ID)).
			Size(24, 24).Radius(6).Center().Shrink(0).
			Label(tx.AgentQueueEditTooltip()).Tooltip(tx.AgentQueueEditTooltip()).
			Disabled(closing)
		editCol := tones.Tertiary
		if rowHovered {
			editCol = tones.Secondary
		}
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
		kit.ApplyHoverColorTransition(c, editBtn)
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
		if rowHovered {
			rmCol = tones.Secondary
		}
		if rmBtn.Pressed() {
			rmBtn.Background(p.DangerContainer)
			rmCol = p.DangerOnContainer
			if !disableMotion && !kit.UsesTouchControls(c) {
				rmBtn.Scale(0.95, 0.95)
			}
		} else if rmBtn.Hovered() {
			rmBtn.Background(p.DangerContainer.Alpha(0.55))
			rmCol = p.Danger
		}
		kit.ApplyHoverColorTransition(c, rmBtn)
		rmBtn.Children(func() {
			kit.CloseIcon.StandardView(c, rmCol)
		})
		rmBtn.OnClick(func() {
			if closing {
				return
			}
			a.agentRemoveQueuedTurn(blk.SessionID, item.ID)
		})
	})
}
