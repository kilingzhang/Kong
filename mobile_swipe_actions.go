package main

import (
	"kong/internal/agentproto"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	mobileSwipeScrollGateWindow     = 60 * time.Millisecond
	mobileSwipeActionBtnWidth       = float32(76)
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
	commitAnim      mobileSwipeCommitState
}

type mobileSwipeCommitState struct {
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
	switch kit.MotionMode(a.motion) {
	case kit.MotionSnappy:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  340 * time.Millisecond,
			Bounce:    0,
			Precision: 0.2,
		}}
	case kit.MotionOverdrive:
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
	curY := a.agent.sidebarShelves.sidebarListScroll.Y
	curSearchY := a.agent.sidebarShelves.sidebarSearchScroll.Y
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
		a.agent.sidebarShelves.sidebarListScroll.Scrolling() || a.agent.sidebarShelves.sidebarListScroll.Active() ||
		a.agent.sidebarShelves.sidebarSearchScroll.Scrolling() || a.agent.sidebarShelves.sidebarSearchScroll.Active()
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
	sess        agentproto.Session
	turnRunning bool
	sessRowH    float32
	sessRadius  float32
	actionLabel string
	actionIcon  kit.IconRef
}

// mobileSwipeRowWrap wraps a session row on touch UI with horizontal left-swipe
// actions (Archive + Settle/Reopen for idle sessions; Pin/Unpin for running
// sessions), rubber-band right-swipe feedback, zero-lag same-frame action tray
// reveal, spring-animated full-swipe settle/reopen detent with hysteresis and
// haptic feedback, animated row slide-out + height collapse, single-open-row
// exclusivity, and a vertical scroll-momentum gate so fast list scrolling stays
// smooth while horizontal swipes remain immediately responsive at rest.
type mobileSwipeEvalCtx struct {
	t                  *ui.Theme
	p                  kit.Palette
	tx                 locales.Messages
	spec               mobileSwipeRowSpec
	listSt             *mobileSwipeListState
	rowSt              *mobileSwipeRowState
	setRowActive       func(bool)
	beginCommit        func(action string, startX float32)
	measuredW          float32
	measuredH          float32
	actionsW           float32
	fullSwipeThresh    float32
	scrollGate         bool
	isOpen             bool
	canFullSwipeSettle bool
	disableMotion      bool
}

type mobileSwipeActionBtnSpec struct {
	key          string
	label        string
	displayLabel string
	icon         kit.IconRef
	circleBg     ui.Color
	textCol      ui.Color
	width        float32
	circleW      float32
	badgeScale   float32
	alpha        float32
	parallaxX    float32
	hidden       bool
	onTap        func()
}

func mobileSwipeOpaqueBacking(t *ui.Theme, p kit.Palette) ui.Color {
	out := p.Canvas
	out.A = 255
	if !t.Dark {
		if p.SurfaceRaised.A > 0 {
			out = p.SurfaceRaised
			out.A = 255
		}
	} else {
		out = p.Canvas.Mix(p.Text, 0.045)
		out.A = 255
	}
	return out
}

func (a *app) stepMobileSwipeCollapseAnim(c *ui.Context, host ui.Element, sc *mobileSwipeEvalCtx) bool {
	rowSt, spec, setRowActive, disableMotion := sc.rowSt, sc.spec, sc.setRowActive, sc.disableMotion
	// Drive animated row height collapse once an action commits.
	if rowSt.commitAnim.committing != "" {
		startH := rowSt.commitAnim.commitStartH
		if startH <= 0 {
			startH = spec.sessRowH
		}
		if disableMotion {
			host.Jump("swipe-collapse-h", 0)
			if !rowSt.commitAnim.commitTriggered {
				rowSt.commitAnim.commitTriggered = true
				act := rowSt.commitAnim.committing
				rowSt.commitAnim.committing = ""
				rowSt.commitAnim.commitSeedSlide = false
				rowSt.offset = ui.Point{}
				setRowActive(false)
				a.executeMobileSwipeRowCommit(c, spec.sess.ID, act)
			}
			host.Height(0).Opacity(0)
			return true
		}
		// Seed initial height on first committing frame.
		if !rowSt.commitAnim.commitTriggered {
			rowSt.commitAnim.commitTriggered = true
			host.Jump("swipe-collapse-h", startH)
			c.AnimationFrame()
		}
		collapseH := host.AnimateTo("swipe-collapse-h", 0, ui.Animation{
			Duration: mobileSwipeCollapseDuration,
			Ease:     kit.PixelEaseOut,
		})
		frac := max(float32(0), min(float32(1), collapseH/max(float32(1), startH)))
		host.Height(collapseH).Opacity(frac)
		if collapseH <= 0.75 {
			act := rowSt.commitAnim.committing
			rowSt.commitAnim.committing = ""
			rowSt.commitAnim.commitSeedSlide = false
			rowSt.commitAnim.commitTriggered = false
			rowSt.offset = ui.Point{}
			setRowActive(false)
			a.executeMobileSwipeRowCommit(c, spec.sess.ID, act)
			return true
		}
	}

	return false
}

func (a *app) stepMobileSwipeForegroundDrag(c *ui.Context, fg ui.Element, sc *mobileSwipeEvalCtx) (float32, bool, bool) {
	spec, listSt, rowSt := sc.spec, sc.listSt, sc.rowSt
	measuredW, measuredH, actionsW, fullSwipeThresh := sc.measuredW, sc.measuredH, sc.actionsW, sc.fullSwipeThresh
	scrollGate, isOpen, canFullSwipeSettle, disableMotion := sc.scrollGate, sc.isOpen, sc.canFullSwipeSettle, sc.disableMotion
	beginCommit := sc.beginCommit
	var shownX float32
	var dragging, transitioning bool
	if rowSt.commitAnim.committing == "" && (!scrollGate || isOpen || rowSt.wasDragging || mobileSwipeAbs(rowSt.offset.X) > 0.5 || mobileSwipeAbs(rowSt.lastShownX) > 0.5) {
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
	} else if rowSt.commitAnim.committing != "" {
		slideTarget := -max(rowSt.commitAnim.commitStartW, 380)
		if disableMotion {
			shownX = fg.Jump("swipe-slide-out", slideTarget)
		} else {
			if rowSt.commitAnim.commitSeedSlide {
				rowSt.commitAnim.commitSeedSlide = false
				fg.Jump("swipe-slide-out", rowSt.commitAnim.commitStartX)
				c.AnimationFrame()
			}
			shownX = fg.AnimateTo("swipe-slide-out", slideTarget, ui.Animation{
				Duration: mobileSwipeCollapseDuration,
				Ease:     kit.PixelEaseOut,
			})
		}
		rowSt.lastShownX = shownX
		fg.Translate(shownX, 0)
	} else {
		rowSt.lastShownX = 0
	}

	return shownX, dragging, transitioning
}

func renderMobileSwipeTrayButton(c *ui.Context, b mobileSwipeActionBtnSpec, disableMotion bool) {
	key, label, icon, circleBg, textCol := b.key, b.label, b.icon, b.circleBg, b.textCol
	width, circleW, badgeScale, alpha, parallaxX, hidden, onTap := b.width, b.circleW, b.badgeScale, b.alpha, b.parallaxX, b.hidden, b.onTap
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
		kit.ApplyTouchPressScale(c, btn, 0.92, disableMotion)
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
			icon.StandardView(c, ui.RGB(255, 255, 255)).Shrink(0)
		})
		shownLabel := label
		if b.displayLabel != "" {
			shownLabel = b.displayLabel
		}
		ui.Text(c, shownLabel).FontSize(10.5).FontWeight(600).TextColor(textCol).SingleLine()
	})
}

func (a *app) renderMobileSwipeActionTray(c *ui.Context, sc *mobileSwipeEvalCtx, shownX float32, dragging bool) {
	t, p, tx, spec, listSt, rowSt := sc.t, sc.p, sc.tx, sc.spec, sc.listSt, sc.rowSt
	actionsW, fullSwipeThresh := sc.actionsW, sc.fullSwipeThresh
	canFullSwipeSettle, disableMotion, beginCommit := sc.canFullSwipeSettle, sc.disableMotion, sc.beginCommit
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
	fullArmed := (rowSt.commitAnim.committing == "settle") || (canFullSwipeSettle && dragging && (rowSt.crossedFull || -shownX >= fullSwipeThresh))
	archiveCommitting := rowSt.commitAnim.committing == "archive"

	trayBg := p.Canvas
	if t.Dark {
		trayBg = p.Canvas.Mix(p.SurfaceSubtle, 0.45)
	}
	trayBg.A = 255
	tray := ui.Row(c.Key(spec.rowKey+"-swipe-tray")).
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
		renderAction := func(b mobileSwipeActionBtnSpec) {
			b.parallaxX = parallaxX
			renderMobileSwipeTrayButton(c, b, disableMotion)
		}
		if spec.turnRunning {
			pinLbl := tx.AgentPinSession()
			pinIcon := agentPinIcon
			if spec.sess.PinnedAt != nil {
				pinLbl = tx.AgentUnpinSession()
				pinIcon = agentPinSlashIcon
			}
			renderAction(mobileSwipeActionBtnSpec{
				key: spec.rowKey + "-swipe-pin", label: pinLbl, icon: pinIcon,
				circleBg: p.Accent, textCol: p.Accent,
				width: mobileSwipeSingleBtnWidth - 16, circleW: 34,
				badgeScale: revealScale, alpha: revealAlpha,
				onTap: func() {
					a.touchHapticLight(c)
					rowSt.offset = ui.Point{}
					listSt.openKey = ""
					a.agentToggleSessionPin(spec.sess.ID)
				},
			})
			return
		}

		baseBtnW := mobileSwipeActionBtnWidth - 10
		if archiveCommitting {
			pillW := max(float32(56), min(revealW-24, 108))
			renderAction(mobileSwipeActionBtnSpec{
				key: spec.rowKey + "-swipe-archive", label: tx.AgentArchiveSession(), displayLabel: tx.CatArchive(), icon: kit.AgentArchiveIcon,
				circleBg: p.Danger, textCol: p.Danger,
				width: max(baseBtnW, revealW-16), circleW: pillW,
				badgeScale: 1.04, alpha: revealAlpha, hidden: true,
			})
			return
		}

		archVis := 1 - fullClamp
		if archVis > 0.04 {
			renderAction(mobileSwipeActionBtnSpec{
				key: spec.rowKey + "-swipe-archive", label: tx.AgentArchiveSession(), displayLabel: tx.CatArchive(), icon: kit.AgentArchiveIcon,
				circleBg: p.Danger, textCol: p.Danger,
				width: baseBtnW * archVis, circleW: 34,
				badgeScale: revealScale * (0.72 + 0.28*archVis), alpha: revealAlpha * archVis,
				hidden: fullArmed,
				onTap: func() {
					a.touchHapticMedium(c)
					beginCommit("archive", shownX)
				},
			})
		}

		expandedBtnW := max(baseBtnW, revealW-16)
		settleBtnW := baseBtnW + (expandedBtnW-baseBtnW)*fullClamp
		baseCircleW := float32(34) + 6*anticipation
		pillCircleW := max(float32(56), min(revealW-24, 108))
		settleCircleW := baseCircleW + (pillCircleW-baseCircleW)*fullClamp
		settleScale := revealScale*(1+0.04*anticipation)*(1-fullClamp) + (1+0.05*fullT)*fullClamp
		renderAction(mobileSwipeActionBtnSpec{
			key: spec.rowKey + "-swipe-settle", label: spec.actionLabel, icon: spec.actionIcon,
			circleBg: p.Accent, textCol: p.Accent,
			width: settleBtnW, circleW: settleCircleW,
			badgeScale: settleScale, alpha: revealAlpha,
			hidden: rowSt.commitAnim.committing != "",
			onTap: func() {
				a.touchHapticLight(c)
				beginCommit("settle", shownX)
			},
		})
	})
}

func (a *app) mobileSwipeRowWrap(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	spec mobileSwipeRowSpec,
	buildRow func(host ui.Element, fgBacking ui.Color, suppressClick func() bool) ui.Element,
) {
	listSt := mobileSwipeListStateFor(c)
	scrollGate := a.mobileSwipeScrollGateActive(c, listSt)
	isOpen := listSt.openKey == spec.rowKey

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
	if !isOpen && !rowSt.wasDragging && rowSt.commitAnim.committing == "" && rowSt.offset.X < 0 {
		rowSt.offset = ui.Point{}
		rowSt.crossedOpen = false
		rowSt.crossedFull = false
	}

	host := ui.Box(c.Key(spec.rowKey + "-swipe-host")).FillWidth().Radius(spec.sessRadius).Shrink(0)
	measuredW := max(host.LayoutBounds().W, float32(180))
	if host.LayoutBounds().W < 180 {
		measuredW = 360
	}
	measuredH := max(host.LayoutBounds().H, spec.sessRowH)
	fullOver := max(mobileSwipeFullCommitMinOver, min(mobileSwipeFullCommitMaxOver, measuredW*mobileSwipeFullCommitWidthRatio))
	fullSwipeThresh := actionsW + fullOver

	beginCommit := func(action string, startX float32) {
		if rowSt.commitAnim.committing != "" {
			return
		}
		rowSt.commitAnim.committing = action
		rowSt.commitAnim.commitStartH = measuredH
		rowSt.commitAnim.commitStartW = measuredW
		rowSt.commitAnim.commitStartX = startX
		rowSt.commitAnim.commitSeedSlide = true
		rowSt.commitAnim.commitTriggered = false
		rowSt.offset = ui.Point{X: -max(measuredW, 380)}
		if listSt.openKey == spec.rowKey {
			listSt.openKey = ""
		}
		setRowActive(true)
		c.Invalidate()
	}

	sc := &mobileSwipeEvalCtx{
		t: t, p: p, tx: tx, spec: spec, listSt: listSt, rowSt: rowSt,
		setRowActive: setRowActive, beginCommit: beginCommit,
		measuredW: measuredW, measuredH: measuredH, actionsW: actionsW, fullSwipeThresh: fullSwipeThresh,
		scrollGate: scrollGate, isOpen: isOpen, canFullSwipeSettle: canFullSwipeSettle, disableMotion: disableMotion,
	}
	if a.stepMobileSwipeCollapseAnim(c, host, sc) {
		return
	}

	opaqueBacking := mobileSwipeOpaqueBacking(t, p)
	host.Children(func() {
		fgBg := ui.Color{}
		if rowSt.lastShownX < -0.5 || rowSt.offset.X < -0.5 || rowSt.commitAnim.committing != "" {
			fgBg = opaqueBacking
		}
		suppressClick := func() bool {
			if rowSt.commitAnim.committing != "" {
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

		shownX, dragging, transitioning := a.stepMobileSwipeForegroundDrag(c, fg, sc)
		if mobileSwipeAbs(shownX) > 0.5 || rowSt.commitAnim.committing != "" {
			host.Clip()
		}
		if shownX < -0.5 {
			if fgBg.A == 0 {
				fg.Background(opaqueBacking)
			}
			shadowFrac := min(float32(1), (-shownX)/28)
			shadowAlpha := float32(0.14) * shadowFrac
			if t.Dark {
				shadowAlpha = 0.28 * shadowFrac
			}
			fg.Shadow(4, 0, 12, 0, ui.RGBA(0, 0, 0, shadowAlpha))
			a.renderMobileSwipeActionTray(c, sc, shownX, dragging)
		}
		setRowActive(rowSt.commitAnim.committing != "" || dragging || transitioning || mobileSwipeAbs(rowSt.offset.X) > 0.5 || mobileSwipeAbs(shownX) > 0.5)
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
