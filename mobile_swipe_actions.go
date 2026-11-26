package main

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

const (
	mobileSwipeScrollGateWindow     = 60 * time.Millisecond
	mobileSwipeActionBtnWidth       = float32(74)
	mobileSwipeSingleBtnWidth       = float32(84)
	mobileSwipeOpenPhysicalRatio    = float32(0.45)
	mobileSwipeOpenFlickMinPhys     = float32(24)
	mobileSwipeOpenFlickProjRatio   = float32(0.72)
	mobileSwipeClosePhysicalRatio   = float32(0.68)
	mobileSwipeCloseProjRatio       = float32(0.62)
	mobileSwipeFullCommitWidthRatio = float32(0.115)
	mobileSwipeFullCommitMinOver    = float32(38)
	mobileSwipeFullCommitMaxOver    = float32(48)
	mobileSwipeDetentHysteresis     = float32(10)
	mobileSwipeOpenHapticRatio      = float32(0.92)
	mobileSwipeOpenHapticResetRatio = float32(0.76)
	mobileSwipeCollapseDuration     = 200 * time.Millisecond
)

type mobileSwipeListStateKey struct{}

type mobileSwipeListState struct {
	openKey            string
	activeRows         map[string]struct{}
	lastScrollActiveAt time.Time
	lastScrollY        float32
	lastSearchScrollY  float32
	scrollInitialized  bool
}

type mobileSwipeRowStateKey struct{ key string }

type mobileSwipeRowState struct {
	offset          ui.Point
	lastShownX      float32
	dragStartX      float32
	crossedOpen     bool
	crossedFull     bool
	hadRightDrag    bool
	commitFullSwipe bool
	wasDragging     bool
	committing      string // "", "archive", "settle"
	commitStartH    float32
	commitStartW    float32
	commitStartX    float32
	commitSeedSlide bool
	commitTriggered bool
}

func mobileSwipeAbs(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func mobileSwipeClamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// mobileSwipeLeadingCushion tightly damps rightward overdrag on a row with no
// leading actions so the leading edge feels firmly anchored (~11pt cap) rather
// than flopping loosely across the list.
func mobileSwipeLeadingCushion(over float32) float32 {
	if over <= 0 {
		return 0
	}
	const maxShift = float32(11)
	const stiffness = float32(0.35)
	return (over * stiffness * maxShift) / (maxShift + over*stiffness)
}

func mobileSwipeListStateFor(c *ui.Context) *mobileSwipeListState {
	return ui.Local(c.Root(), mobileSwipeListStateKey{}, func() mobileSwipeListState {
		return mobileSwipeListState{}
	})
}

func (a *app) mobileSwipeSnapAnim(c *ui.Context) ui.Animation {
	if a.agentMotionDisabled(c) || (c != nil && c.Instant()) {
		return ui.Animation{Duration: time.Millisecond}
	}
	// Critically damped, weighted iOS-style springs: carry the finger's release
	// velocity into a grounded settle without papery overshoot or wobble.
	switch motionMode(a.motion) {
	case motionSnappy:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  340 * time.Millisecond,
			Bounce:    0,
			Precision: 0.2,
		}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  300 * time.Millisecond,
			Bounce:    0.04,
			Precision: 0.2,
		}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  400 * time.Millisecond,
			Bounce:    0,
			Precision: 0.2,
		}}
	}
}

func (a *app) mobileSwipeScrollGateActive(c *ui.Context, listSt *mobileSwipeListState) bool {
	if a == nil || c == nil || listSt == nil {
		return false
	}
	now := c.Now()
	curY := a.agent.sidebarListScroll.Y
	curSearchY := a.agent.sidebarSearchScroll.Y
	scrolledDelta := false
	if listSt.scrollInitialized {
		if mobileSwipeAbs(curY-listSt.lastScrollY) > 1.5 ||
			mobileSwipeAbs(curSearchY-listSt.lastSearchScrollY) > 1.5 {
			scrolledDelta = true
		}
	}
	listSt.lastScrollY = curY
	listSt.lastSearchScrollY = curSearchY
	listSt.scrollInitialized = true

	scrolling := scrolledDelta ||
		a.agent.sidebarListScroll.Scrolling() || a.agent.sidebarListScroll.Active() ||
		a.agent.sidebarSearchScroll.Scrolling() || a.agent.sidebarSearchScroll.Active()
	if scrolling {
		listSt.lastScrollActiveAt = now
		// Scrolling the list vertically closes any currently revealed row tray.
		if listSt.openKey != "" {
			listSt.openKey = ""
		}
		// Schedule one wake-up after the brief cooldown so Draggable re-attaches
		// promptly once scroll momentum settles, then drop back to 0 idle redraws.
		c.After(mobileSwipeScrollGateWindow)
		return true
	}
	if !listSt.lastScrollActiveAt.IsZero() {
		elapsed := now.Sub(listSt.lastScrollActiveAt)
		if elapsed < mobileSwipeScrollGateWindow {
			c.After(mobileSwipeScrollGateWindow - elapsed)
			return true
		}
		listSt.lastScrollActiveAt = time.Time{}
	}
	return false
}

// mobileSwipeRowSpec configures a touch-swipeable session row.
type mobileSwipeRowSpec struct {
	rowKey      string
	sess        agentsvc.Session
	turnRunning bool
	sessRowH    float32
	sessRadius  float32
	actionLabel string
	actionIcon  iconRef
}

// mobileSwipeRowWrap wraps a session row on touch UI with horizontal left-swipe
// actions (Archive + Settle/Reopen for idle sessions; Pin/Unpin for running
// sessions), rubber-band right-swipe feedback, zero-lag same-frame action tray
// reveal, spring-animated full-swipe settle/reopen detent with hysteresis and
// haptic feedback, animated row slide-out + height collapse, single-open-row
// exclusivity, and a vertical scroll-momentum gate so fast list scrolling stays
// smooth while horizontal swipes remain immediately responsive at rest.
func (a *app) mobileSwipeRowWrap(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tx locales.Messages,
	spec mobileSwipeRowSpec,
	buildRow func(host ui.Element, fgBacking ui.Color, suppressClick func() bool) ui.Element,
) {
	listSt := mobileSwipeListStateFor(c)
	scrollGate := a.mobileSwipeScrollGateActive(c, listSt)
	isOpen := listSt.openKey == spec.rowKey

	// Fast path: during active vertical scrolling on a closed row with no
	// active swipe/collapse state, avoid per-row ui.Local lookups, LayoutBounds,
	// Draggable, and Clip altogether so scrolling stays at peak FPS.
	if scrollGate && !isOpen {
		if _, active := listSt.activeRows[spec.rowKey]; !active {
			host := ui.Box(c.Key(spec.rowKey + "-swipe-host")).FillWidth().Radius(spec.sessRadius).Shrink(0)
			host.Children(func() {
				buildRow(host, ui.Color{}, func() bool {
					if listSt.openKey != "" && listSt.openKey != spec.rowKey {
						listSt.openKey = ""
						c.Invalidate()
						return true
					}
					return false
				})
			})
			return
		}
	}

	rowSt := ui.Local(c.Root(), mobileSwipeRowStateKey{key: spec.rowKey}, func() mobileSwipeRowState {
		return mobileSwipeRowState{}
	})
	setRowActive := func(active bool) {
		if active {
			if listSt.activeRows == nil {
				listSt.activeRows = make(map[string]struct{}, 4)
			}
			listSt.activeRows[spec.rowKey] = struct{}{}
		} else if listSt.activeRows != nil {
			delete(listSt.activeRows, spec.rowKey)
		}
	}
	disableMotion := a.agentMotionDisabled(c) || c.Instant()

	actionsW := mobileSwipeActionBtnWidth * 2
	canFullSwipeSettle := !spec.turnRunning
	if spec.turnRunning {
		actionsW = mobileSwipeSingleBtnWidth
	}

	// Enforce single-open-row exclusivity without interrupting an active drag
	// or a rightward rubber-band bounce on this row.
	if !isOpen && !rowSt.wasDragging && rowSt.committing == "" && rowSt.offset.X < 0 {
		rowSt.offset = ui.Point{}
		rowSt.crossedOpen = false
		rowSt.crossedFull = false
	}

	host := ui.Box(c.Key(spec.rowKey + "-swipe-host")).FillWidth().Radius(spec.sessRadius).Shrink(0)
	measuredW := host.LayoutBounds().W
	if measuredW < 180 {
		measuredW = 360
	}
	measuredH := host.LayoutBounds().H
	if measuredH < spec.sessRowH {
		measuredH = spec.sessRowH
	}
	// Bounds stop at -actionsW so Draggable's native iOS Rubberband creates
	// progressive elastic tension past the open tray up to fullSwipeThresh.
	fullOver := max(mobileSwipeFullCommitMinOver, min(mobileSwipeFullCommitMaxOver, measuredW*mobileSwipeFullCommitWidthRatio))
	fullSwipeThresh := actionsW + fullOver

	beginCommit := func(action string, startX float32) {
		if rowSt.committing != "" {
			return
		}
		rowSt.committing = action
		rowSt.commitStartH = measuredH
		rowSt.commitStartW = measuredW
		rowSt.commitStartX = startX
		rowSt.commitSeedSlide = true
		rowSt.commitTriggered = false
		rowSt.offset = ui.Point{X: -max(measuredW, 380)}
		if listSt.openKey == spec.rowKey {
			listSt.openKey = ""
		}
		setRowActive(true)
		c.Invalidate()
	}

	// Drive animated row height collapse once an action commits.
	if rowSt.committing != "" {
		startH := rowSt.commitStartH
		if startH <= 0 {
			startH = spec.sessRowH
		}
		if disableMotion {
			host.Jump("swipe-collapse-h", 0)
			if !rowSt.commitTriggered {
				rowSt.commitTriggered = true
				act := rowSt.committing
				rowSt.committing = ""
				rowSt.commitSeedSlide = false
				rowSt.offset = ui.Point{}
				setRowActive(false)
				a.executeMobileSwipeRowCommit(c, spec.sess.ID, act)
			}
			host.Height(0).Opacity(0)
			return
		}
		// Seed initial height on first committing frame.
		if !rowSt.commitTriggered {
			rowSt.commitTriggered = true
			host.Jump("swipe-collapse-h", startH)
			c.AnimationFrame()
		}
		collapseH := host.AnimateTo("swipe-collapse-h", 0, ui.Animation{
			Duration: mobileSwipeCollapseDuration,
			Ease:     pixelEaseOut,
		})
		frac := max(float32(0), min(float32(1), collapseH/max(float32(1), startH)))
		host.Height(collapseH).Opacity(frac)
		if collapseH <= 0.75 {
			act := rowSt.committing
			rowSt.committing = ""
			rowSt.commitSeedSlide = false
			rowSt.commitTriggered = false
			rowSt.offset = ui.Point{}
			setRowActive(false)
			a.executeMobileSwipeRowCommit(c, spec.sess.ID, act)
			return
		}
	}

	// Compute opaque foreground backing when displaced so the action tray never
	// bleeds through translucent dark-mode row fills while sliding.
	opaqueBacking := p.Canvas
	opaqueBacking.A = 255
	if !t.Dark {
		if p.SurfaceRaised.A > 0 {
			opaqueBacking = p.SurfaceRaised
			opaqueBacking.A = 255
		}
	} else {
		opaqueBacking = p.Canvas.Mix(p.Text, 0.045)
		opaqueBacking.A = 255
	}

	host.Children(func() {
		// Build the foreground session row FIRST (at ZIndex 1) so Draggable runs
		// before the action tray and the tray tracks exact same-frame DragOffset
		// with zero frame lag.
		fgBg := ui.Color{}
		if rowSt.lastShownX < -0.5 || rowSt.offset.X < -0.5 || rowSt.committing != "" {
			fgBg = opaqueBacking
		}
		suppressClick := func() bool {
			if rowSt.committing != "" {
				return true
			}
			if rowSt.offset.X < -6 || rowSt.lastShownX < -6 {
				rowSt.offset = ui.Point{}
				if listSt.openKey == spec.rowKey {
					listSt.openKey = ""
				}
				c.Invalidate()
				return true
			}
			if listSt.openKey != "" && listSt.openKey != spec.rowKey {
				listSt.openKey = ""
				c.Invalidate()
				return true
			}
			return false
		}
		fg := buildRow(host, fgBg, suppressClick)
		fg.ZIndex(1)

		var shownX float32
		var dragging, transitioning bool
		if rowSt.committing == "" && (!scrollGate || isOpen || rowSt.wasDragging || mobileSwipeAbs(rowSt.offset.X) > 0.5 || mobileSwipeAbs(rowSt.lastShownX) > 0.5) {
			// Setting StartBounds over the full row lets MyGo's overScroller delay
			// content touches (100ms UIKit delaysContentTouches) so vertical scrolls
			// and horizontal swipes never flash row press highlights on finger-down.
			startRect := ui.Rect{X: 0, Y: 0, W: max(measuredW, 2000), H: max(measuredH, 400)}
			fg.Draggable(&rowSt.offset, ui.DraggableOptions{
				Axis:        ui.Horizontal,
				Bounds:      &ui.Rect{X: -actionsW, W: actionsW},
				StartBounds: &startRect,
				Snap: func(pt ui.Point) ui.Point {
					// Draggable updates *offset to the exact physical rubber-banded
					// release position right before invoking Snap(projected).
					physX := rowSt.offset.X
					rowSt.commitFullSwipe = false
					// Commit full-swipe settle when pulled physically past the elastic
					// detent (with hysteresis) and not actively flicking right to cancel.
					latched := (rowSt.crossedFull && -physX >= fullSwipeThresh-mobileSwipeDetentHysteresis) ||
						-physX >= fullSwipeThresh
					if canFullSwipeSettle && latched && -pt.X >= actionsW*0.90 {
						rowSt.commitFullSwipe = true
						return ui.Point{X: -actionsW}
					}
					// Balance physical displacement and projected velocity so tiny
					// accidental touches never fly open while decisive flicks feel crisp.
					if rowSt.dragStartX <= -actionsW*0.5 {
						if -physX >= actionsW*mobileSwipeClosePhysicalRatio && -pt.X >= actionsW*mobileSwipeCloseProjRatio {
							return ui.Point{X: -actionsW}
						}
						return ui.Point{}
					}
					pulledOpen := -physX >= actionsW*mobileSwipeOpenPhysicalRatio && -pt.X >= actionsW*0.28
					flickedOpen := -physX >= mobileSwipeOpenFlickMinPhys && -pt.X >= actionsW*mobileSwipeOpenFlickProjRatio
					if pulledOpen || flickedOpen {
						return ui.Point{X: -actionsW}
					}
					return ui.Point{}
				},
				Animation: a.mobileSwipeSnapAnim(c),
			})
			dragOff := fg.DragOffset()
			rawShownX := dragOff.X
			shownX = rawShownX
			dragging = fg.Dragging()
			transitioning = fg.Transitioning()
			if rawShownX > 0 {
				if dragging && rowSt.dragStartX > -4 {
					rowSt.hadRightDrag = true
				}
				if rowSt.hadRightDrag {
					shownX = mobileSwipeLeadingCushion(rawShownX)
				} else {
					// Closing flicks settle dead-flush at 0 with zero rightward flap.
					shownX = 0
				}
				fg.Translate(shownX-rawShownX, 0)
			} else if rawShownX <= 0.05 && !dragging {
				rowSt.hadRightDrag = false
			}
			rowSt.lastShownX = shownX
			if dragging {
				if !rowSt.wasDragging {
					rowSt.dragStartX = shownX
					rowSt.crossedOpen = -shownX >= actionsW*mobileSwipeOpenHapticRatio
				}
				if shownX < -1 && listSt.openKey != spec.rowKey {
					listSt.openKey = spec.rowKey
				} else if shownX > 1 && listSt.openKey != "" && listSt.openKey != spec.rowKey {
					listSt.openKey = ""
				}
				if !rowSt.crossedOpen && -shownX >= actionsW*mobileSwipeOpenHapticRatio {
					rowSt.crossedOpen = true
					a.touchHapticSelection(c)
				} else if rowSt.crossedOpen && -shownX < actionsW*mobileSwipeOpenHapticResetRatio {
					rowSt.crossedOpen = false
				}
				if canFullSwipeSettle {
					if !rowSt.crossedFull && -shownX >= fullSwipeThresh {
						rowSt.crossedFull = true
						a.touchHapticMedium(c)
					} else if rowSt.crossedFull && -shownX < fullSwipeThresh-mobileSwipeDetentHysteresis {
						rowSt.crossedFull = false
						a.touchHapticLight(c)
					}
				}
			} else {
				if rowSt.commitFullSwipe {
					rowSt.commitFullSwipe = false
					rowSt.crossedOpen = false
					rowSt.crossedFull = false
					a.touchHapticSuccess(c)
					beginCommit("settle", shownX)
				} else if rowSt.wasDragging {
					if rowSt.offset.X <= -actionsW*0.5 {
						listSt.openKey = spec.rowKey
					} else if listSt.openKey == spec.rowKey {
						listSt.openKey = ""
					}
					rowSt.crossedOpen = false
					rowSt.crossedFull = false
				}
			}
			rowSt.wasDragging = dragging
		} else if rowSt.committing != "" {
			slideTarget := -max(rowSt.commitStartW, 380)
			if disableMotion {
				shownX = fg.Jump("swipe-slide-out", slideTarget)
			} else {
				if rowSt.commitSeedSlide {
					rowSt.commitSeedSlide = false
					fg.Jump("swipe-slide-out", rowSt.commitStartX)
					c.AnimationFrame()
				}
				shownX = fg.AnimateTo("swipe-slide-out", slideTarget, ui.Animation{
					Duration: mobileSwipeCollapseDuration,
					Ease:     pixelEaseOut,
				})
			}
			rowSt.lastShownX = shownX
			fg.Translate(shownX, 0)
		} else {
			rowSt.lastShownX = 0
		}

		// Only attach Clip when the row is actively displaced or collapsing;
		// resting rows avoid rounded clip masks on every scrolling list item.
		if mobileSwipeAbs(shownX) > 0.5 || rowSt.committing != "" {
			host.Clip()
		}
		if shownX < -0.5 {
			if fgBg.A == 0 {
				fg.Background(opaqueBacking)
			}
			// Subtle trailing edge lift shadow while the card slides over the action well.
			shadowFrac := min(float32(1), (-shownX)/28)
			shadowAlpha := float32(0.14) * shadowFrac
			if t.Dark {
				shadowAlpha = 0.28 * shadowFrac
			}
			fg.Shadow(4, 0, 12, 0, ui.RGBA(0, 0, 0, shadowAlpha))
		}

		// Render modern circular floating swipe action controls (iOS 26 style)
		// behind the sliding row at ZIndex 0 using exact same-frame shownX.
		if shownX < -0.5 {
			revealW := max(actionsW, -shownX)
			dragRatio := mobileSwipeClamp01((-shownX - 8) / max(float32(1), actionsW-8))
			revealEase := 1 - (1-dragRatio)*(1-dragRatio)
			revealScale := 0.72 + 0.28*revealEase
			revealAlpha := mobileSwipeClamp01(dragRatio * 1.25)
			anticipation := float32(0)
			if canFullSwipeSettle && -shownX > actionsW {
				anticipation = mobileSwipeClamp01((-shownX - actionsW) / max(float32(1), fullSwipeThresh-actionsW))
			}
			// Arm full-swipe only during active drag or commit — never from settle momentum.
			fullArmed := (rowSt.committing == "settle") || (canFullSwipeSettle && dragging && (rowSt.crossedFull || -shownX >= fullSwipeThresh))
			archiveCommitting := rowSt.committing == "archive"

			trayBg := p.Canvas
			if t.Dark {
				trayBg = p.Canvas.Mix(p.SurfaceSubtle, 0.45)
			}
			trayBg.A = 255
			tray := ui.Row(c.Key(spec.rowKey + "-swipe-tray")).
				Absolute().Top(0).Bottom(0).Right(0).Width(revealW).ZIndex(0).
				Radius(spec.sessRadius).Background(trayBg).Padding(0, 8).Gap(6).
				AlignItems(ui.Center).Justify(ui.End).Clip()

			fullTarget := float32(0)
			if fullArmed {
				fullTarget = 1
			}
			fullT := fullTarget
			if !disableMotion && canFullSwipeSettle && !archiveCommitting {
				fullT = tray.AnimateTo("swipe-full-t", fullTarget, ui.Animation{
					Spring: ui.SpringOptions{
						Duration:  240 * time.Millisecond,
						Bounce:    0.08,
						Precision: 0.005,
					},
				})
				fullT = max(float32(0), min(float32(1.06), fullT))
			}
			fullClamp := mobileSwipeClamp01(fullT)
			// Subtle trailing parallax while opening that settles to 0 at rest so
			// resting UI geometry stays identical to the original circular layout.
			parallaxX := (1 - revealEase) * 14 * (1 - fullClamp)

			tray.Children(func() {
				renderAction := func(key, label string, icon iconRef, circleBg, textCol ui.Color, width, circleW, badgeScale, alpha float32, hidden bool, onTap func()) {
					if width <= 1 || alpha <= 0.02 {
						return
					}
					btn := ui.ButtonBase(c.Key(key)).
						Width(width).FillHeight().Center().Column().Gap(3).
						Opacity(alpha).Label(label)
					if !disableMotion && parallaxX > 0.25 {
						btn.Translate(parallaxX, 0)
					}
					if hidden {
						btn.IgnoreInput(true).AccessHidden(true)
					} else {
						applyTouchPressScale(c, btn, 0.92, disableMotion)
						btn.OnClick(onTap)
					}
					btn.Children(func() {
						circleH := float32(34)
						badge := ui.Box(c).Size(circleW, circleH).Radius(circleH / 2).Center().
							Background(circleBg)
						if !disableMotion && mobileSwipeAbs(badgeScale-1) > 0.002 {
							badge.Scale(badgeScale, badgeScale)
						}
						badge.Children(func() {
							icon.standardView(c, ui.RGB(255, 255, 255)).Shrink(0)
						})
						ui.Text(c, label).FontSize(10.5).FontWeight(600).TextColor(textCol).SingleLine()
					})
				}

				if spec.turnRunning {
					pinLbl := tx.AgentPinSession()
					pinIcon := agentPinIcon
					if spec.sess.PinnedAt != nil {
						pinLbl = tx.AgentUnpinSession()
						pinIcon = agentPinSlashIcon
					}
					renderAction(
						spec.rowKey+"-swipe-pin",
						pinLbl,
						pinIcon,
						p.Accent,
						p.Accent,
						mobileSwipeSingleBtnWidth-16,
						34,
						revealScale,
						revealAlpha,
						false,
						func() {
							a.touchHapticLight(c)
							rowSt.offset = ui.Point{}
							listSt.openKey = ""
							a.agentToggleSessionPin(spec.sess.ID)
						},
					)
					return
				}

				baseBtnW := mobileSwipeActionBtnWidth - 10
				if archiveCommitting {
					pillW := max(float32(56), min(revealW-24, 108))
					renderAction(
						spec.rowKey+"-swipe-archive",
						tx.AgentArchiveSession(),
						agentArchiveIcon,
						p.Danger,
						p.Danger,
						max(baseBtnW, revealW-16),
						pillW,
						1.04,
						revealAlpha,
						true,
						nil,
					)
					return
				}

				archVis := 1 - fullClamp
				if archVis > 0.04 {
					renderAction(
						spec.rowKey+"-swipe-archive",
						tx.AgentArchiveSession(),
						agentArchiveIcon,
						p.Danger,
						p.Danger,
						baseBtnW*archVis,
						34,
						revealScale*(0.72+0.28*archVis),
						revealAlpha*archVis,
						fullArmed,
						func() {
							a.touchHapticMedium(c)
							beginCommit("archive", shownX)
						},
					)
				}

				expandedBtnW := max(baseBtnW, revealW-16)
				settleBtnW := baseBtnW + (expandedBtnW-baseBtnW)*fullClamp
				baseCircleW := float32(34) + 6*anticipation
				pillCircleW := max(float32(56), min(revealW-24, 108))
				settleCircleW := baseCircleW + (pillCircleW-baseCircleW)*fullClamp
				settleScale := revealScale*(1+0.04*anticipation)*(1-fullClamp) + (1+0.05*fullT)*fullClamp
				renderAction(
					spec.rowKey+"-swipe-settle",
					spec.actionLabel,
					spec.actionIcon,
					p.Accent,
					p.Accent,
					settleBtnW,
					settleCircleW,
					settleScale,
					revealAlpha,
					rowSt.committing != "",
					func() {
						a.touchHapticLight(c)
						beginCommit("settle", shownX)
					},
				)
			})
		}

		setRowActive(rowSt.committing != "" || dragging || transitioning || mobileSwipeAbs(rowSt.offset.X) > 0.5 || mobileSwipeAbs(shownX) > 0.5)
	})
}

func (a *app) executeMobileSwipeRowCommit(c *ui.Context, sessionID, action string) {
	if a == nil || sessionID == "" {
		return
	}
	switch action {
	case "archive":
		a.requestArchiveSessionWithWorktreeCheck(sessionID)
	case "settle":
		a.agentToggleSessionSettled(sessionID)
	}
	if c != nil {
		c.Invalidate()
	}
}
