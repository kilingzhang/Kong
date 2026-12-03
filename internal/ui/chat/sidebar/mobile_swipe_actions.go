package sidebar

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	mobileSwipeScrollGateWindow     = 120 * time.Millisecond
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

func (s *Controller) mobileSwipeSnapAnim(c *ui.Context) ui.Animation {
	if kit.MotionDisabled(s.h.Motion(), c) || (c != nil && c.Instant()) {
		return ui.Animation{Duration: time.Millisecond}
	}
	// Critically damped, weighted iOS-style springs: carry the finger's release
	// velocity into a grounded settle without papery overshoot or wobble.
	switch kit.MotionMode(s.h.Motion()) {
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

func (s *Controller) mobileSwipeScrollGateActive(c *ui.Context, listSt *kit.MobileSwipeListState) bool {
	if c == nil || listSt == nil {
		return false
	}
	now := c.Now()
	curY := s.shelves.SidebarListScroll.Y
	curSearchY := s.shelves.SidebarSearchScroll.Y
	scrolledDelta := false
	if listSt.ScrollInitialized {
		if kit.AbsF(curY-listSt.LastScrollY) > 0.1 ||
			kit.AbsF(curSearchY-listSt.LastSearchScrollY) > 0.1 {
			scrolledDelta = true
		}
	}
	listSt.LastScrollY = curY
	listSt.LastSearchScrollY = curSearchY
	listSt.ScrollInitialized = true

	scrolling := scrolledDelta ||
		s.shelves.SidebarListScroll.Scrolling() || s.shelves.SidebarListScroll.Active() ||
		s.shelves.SidebarSearchScroll.Scrolling() || s.shelves.SidebarSearchScroll.Active()
	if scrolling {
		listSt.LastScrollActiveAt = now
		// Scrolling the list vertically closes any currently revealed row tray.
		if listSt.OpenKey != "" {
			listSt.OpenKey = ""
		}
		// Schedule one wake-up after the brief cooldown so Draggable re-attaches
		// promptly once scroll momentum settles, then drop back to 0 idle redraws.
		c.After(mobileSwipeScrollGateWindow)
		return true
	}
	if !listSt.LastScrollActiveAt.IsZero() {
		elapsed := now.Sub(listSt.LastScrollActiveAt)
		if elapsed < mobileSwipeScrollGateWindow {
			c.After(mobileSwipeScrollGateWindow - elapsed)
			return true
		}
		listSt.LastScrollActiveAt = time.Time{}
	}
	return false
}

type mobileSwipeEvalCtx struct {
	t                  *ui.Theme
	p                  kit.Palette
	tx                 locales.Messages
	spec               kit.MobileSwipeRowSpec
	listSt             *kit.MobileSwipeListState
	rowSt              *kit.MobileSwipeRowState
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

func (s *Controller) touchHapticMedium(c *ui.Context) {
	if s != nil && s.h.RuntimeReady() && kit.HasTouchPointer(c) {
		mygo.Haptics.Medium()
	}
}

func (s *Controller) touchHapticSuccess(c *ui.Context) {
	if s != nil && s.h.RuntimeReady() && kit.HasTouchPointer(c) {
		mygo.Haptics.Success()
	}
}

func (s *Controller) stepMobileSwipeCollapseAnim(c *ui.Context, host ui.Element, sc *mobileSwipeEvalCtx) bool {
	rowSt, spec, setRowActive, disableMotion := sc.rowSt, sc.spec, sc.setRowActive, sc.disableMotion
	if rowSt.CommitAnim.Committing != "" {
		startH := rowSt.CommitAnim.CommitStartH
		if startH <= 0 {
			startH = spec.SessRowH
		}
		if disableMotion {
			host.Jump("swipe-collapse-h", 0)
			if !rowSt.CommitAnim.CommitTriggered {
				rowSt.CommitAnim.CommitTriggered = true
				act := rowSt.CommitAnim.Committing
				rowSt.CommitAnim.Committing = ""
				rowSt.CommitAnim.CommitSeedSlide = false
				rowSt.Offset = ui.Point{}
				setRowActive(false)
				s.executeMobileSwipeRowCommit(c, spec.Sess.ID, act)
			}
			host.Height(0).Opacity(0)
			return true
		}
		if !rowSt.CommitAnim.CommitTriggered {
			rowSt.CommitAnim.CommitTriggered = true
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
			act := rowSt.CommitAnim.Committing
			rowSt.CommitAnim.Committing = ""
			rowSt.CommitAnim.CommitSeedSlide = false
			rowSt.CommitAnim.CommitTriggered = false
			rowSt.Offset = ui.Point{}
			setRowActive(false)
			s.executeMobileSwipeRowCommit(c, spec.Sess.ID, act)
			return true
		}
	}
	return false
}

func (s *Controller) stepMobileSwipeForegroundDrag(c *ui.Context, fg, press ui.Element, sc *mobileSwipeEvalCtx) (float32, bool, bool) {
	spec, listSt, rowSt := sc.spec, sc.listSt, sc.rowSt
	measuredW, measuredH, actionsW, fullSwipeThresh := sc.measuredW, sc.measuredH, sc.actionsW, sc.fullSwipeThresh
	scrollGate, isOpen, canFullSwipeSettle, disableMotion := sc.scrollGate, sc.isOpen, sc.canFullSwipeSettle, sc.disableMotion
	beginCommit := sc.beginCommit
	// The session button takes the press, so the drag must be attached to it:
	// a draggable ancestor never receives a press that lands on a button.
	dragEl := fg
	dragOnPress := press.Valid()
	if dragOnPress {
		dragEl = press
	}
	var shownX float32
	var dragging, transitioning bool
	if rowSt.CommitAnim.Committing == "" && (!scrollGate || isOpen || rowSt.WasDragging || kit.AbsF(rowSt.Offset.X) > 0.5 || kit.AbsF(rowSt.LastShownX) > 0.5) {
		startRect := ui.Rect{X: 0, Y: 0, W: max(measuredW, 2000), H: max(measuredH, 400)}
		dragEl.Draggable(&rowSt.Offset, ui.DraggableOptions{
			Axis:        ui.Horizontal,
			Bounds:      &ui.Rect{X: -actionsW, W: actionsW},
			StartBounds: &startRect,
			Snap: func(pt ui.Point) ui.Point {
				physX := rowSt.Offset.X
				rowSt.CommitFullSwipe = false
				latched := (rowSt.CrossedFull && -physX >= fullSwipeThresh-mobileSwipeDetentHysteresis) ||
					-physX >= fullSwipeThresh
				if canFullSwipeSettle && latched && -pt.X >= actionsW*0.90 {
					rowSt.CommitFullSwipe = true
					return ui.Point{X: -actionsW}
				}
				if rowSt.DragStartX <= -actionsW*0.5 {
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
			Animation: s.mobileSwipeSnapAnim(c),
		})
		if dragEl.Dragging() || dragEl.Transitioning() || isOpen || rowSt.WasDragging || kit.AbsF(rowSt.Offset.X) > 0.05 || kit.AbsF(rowSt.LastShownX) > 0.05 {
			dragOff := dragEl.DragOffset()
			rawShownX := dragOff.X
			shownX = rawShownX
			dragging = dragEl.Dragging()
			transitioning = dragEl.Transitioning()
			if rawShownX > 0 {
				if dragging && rowSt.DragStartX > -4 {
					rowSt.HadRightDrag = true
				}
				if rowSt.HadRightDrag {
					shownX = mobileSwipeLeadingCushion(rawShownX)
				} else {
					shownX = 0
				}
			} else if rawShownX <= 0.05 && !dragging {
				rowSt.HadRightDrag = false
			}
			if dragOnPress {
				// The session button carries the drag, so the framework moves the
				// button alone. Move the whole foreground instead, and cancel the
				// button's own drag: otherwise the row's opaque backing stays over
				// the tray and hides the revealed actions.
				if shownX != 0 || rawShownX != 0 {
					fg.Translate(shownX, 0)
					press.Translate(-rawShownX, 0)
				}
			} else if rawShownX > 0 {
				fg.Translate(shownX-rawShownX, 0)
			}
			rowSt.LastShownX = shownX
			if dragging {
				if !rowSt.WasDragging {
					rowSt.DragStartX = shownX
					rowSt.CrossedOpen = -shownX >= actionsW*mobileSwipeOpenHapticRatio
				}
				if shownX < -1 && listSt.OpenKey != spec.RowKey {
					listSt.OpenKey = spec.RowKey
				} else if shownX > 1 && listSt.OpenKey != "" && listSt.OpenKey != spec.RowKey {
					listSt.OpenKey = ""
				}
				if !rowSt.CrossedOpen && -shownX >= actionsW*mobileSwipeOpenHapticRatio {
					rowSt.CrossedOpen = true
					s.h.TouchHapticSelection(c)
				} else if rowSt.CrossedOpen && -shownX < actionsW*mobileSwipeOpenHapticResetRatio {
					rowSt.CrossedOpen = false
				}
				if canFullSwipeSettle {
					if !rowSt.CrossedFull && -shownX >= fullSwipeThresh {
						rowSt.CrossedFull = true
						s.touchHapticMedium(c)
					} else if rowSt.CrossedFull && -shownX < fullSwipeThresh-mobileSwipeDetentHysteresis {
						rowSt.CrossedFull = false
						s.h.TouchHapticLight(c)
					}
				}
			} else {
				if rowSt.CommitFullSwipe {
					rowSt.CommitFullSwipe = false
					rowSt.CrossedOpen = false
					rowSt.CrossedFull = false
					s.touchHapticSuccess(c)
					beginCommit("settle", shownX)
				} else if rowSt.WasDragging {
					if rowSt.Offset.X <= -actionsW*0.5 {
						listSt.OpenKey = spec.RowKey
					} else if listSt.OpenKey == spec.RowKey {
						listSt.OpenKey = ""
					}
					rowSt.CrossedOpen = false
					rowSt.CrossedFull = false
				}
			}
			rowSt.WasDragging = dragging
		} else {
			rowSt.HadRightDrag = false
			rowSt.LastShownX = 0
			rowSt.WasDragging = false
		}
	} else if rowSt.CommitAnim.Committing != "" {
		slideTarget := -max(rowSt.CommitAnim.CommitStartW, 380)
		if disableMotion {
			shownX = fg.Jump("swipe-slide-out", slideTarget)
		} else {
			if rowSt.CommitAnim.CommitSeedSlide {
				rowSt.CommitAnim.CommitSeedSlide = false
				fg.Jump("swipe-slide-out", rowSt.CommitAnim.CommitStartX)
				c.AnimationFrame()
			}
			shownX = fg.AnimateTo("swipe-slide-out", slideTarget, ui.Animation{
				Duration: mobileSwipeCollapseDuration,
				Ease:     kit.PixelEaseOut,
			})
		}
		rowSt.LastShownX = shownX
		fg.Translate(shownX, 0)
	} else {
		rowSt.LastShownX = 0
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
		if !disableMotion && kit.AbsF(badgeScale-1) > 0.002 {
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

func (s *Controller) renderMobileSwipeActionTray(c *ui.Context, sc *mobileSwipeEvalCtx, shownX float32, dragging bool) {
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
	fullArmed := (rowSt.CommitAnim.Committing == "settle") || (canFullSwipeSettle && dragging && (rowSt.CrossedFull || -shownX >= fullSwipeThresh))
	archiveCommitting := rowSt.CommitAnim.Committing == "archive"

	trayBg := p.Canvas
	if t.Dark {
		trayBg = p.Canvas.Mix(p.SurfaceSubtle, 0.45)
	}
	trayBg.A = 255
	tray := ui.Row(c.Key(spec.RowKey+"-swipe-tray")).
		Absolute().Top(0).Bottom(0).Right(0).Width(revealW).ZIndex(0).
		Radius(spec.SessRadius).Background(trayBg).Padding(0, 8).Gap(6).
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
	parallaxX := (1 - revealEase) * 14 * (1 - fullClamp)

	tray.Children(func() {
		renderAction := func(b mobileSwipeActionBtnSpec) {
			b.parallaxX = parallaxX
			renderMobileSwipeTrayButton(c, b, disableMotion)
		}
		if spec.TurnRunning {
			pinLbl := tx.AgentPinSession()
			pinIcon := kit.AgentPinIcon
			if spec.Sess.PinnedAt != nil {
				pinLbl = tx.AgentUnpinSession()
				pinIcon = kit.AgentPinSlashIcon
			}
			renderAction(mobileSwipeActionBtnSpec{
				key: spec.RowKey + "-swipe-pin", label: pinLbl, icon: pinIcon,
				circleBg: p.Accent, textCol: p.Accent,
				width: mobileSwipeSingleBtnWidth - 16, circleW: 34,
				badgeScale: revealScale, alpha: revealAlpha,
				onTap: func() {
					s.h.TouchHapticLight(c)
					rowSt.Offset = ui.Point{}
					listSt.OpenKey = ""
					s.h.ToggleSessionPin(spec.Sess.ID)
				},
			})
			return
		}

		baseBtnW := mobileSwipeActionBtnWidth - 10
		if archiveCommitting {
			pillW := max(float32(56), min(revealW-24, 108))
			renderAction(mobileSwipeActionBtnSpec{
				key: spec.RowKey + "-swipe-archive", label: tx.AgentArchiveSession(), displayLabel: tx.CatArchive(), icon: kit.AgentArchiveIcon,
				circleBg: p.Danger, textCol: p.Danger,
				width: max(baseBtnW, revealW-16), circleW: pillW,
				badgeScale: 1.04, alpha: revealAlpha, hidden: true,
			})
			return
		}

		archVis := 1 - fullClamp
		if archVis > 0.04 {
			renderAction(mobileSwipeActionBtnSpec{
				key: spec.RowKey + "-swipe-archive", label: tx.AgentArchiveSession(), displayLabel: tx.CatArchive(), icon: kit.AgentArchiveIcon,
				circleBg: p.Danger, textCol: p.Danger,
				width: baseBtnW * archVis, circleW: 34,
				badgeScale: revealScale * (0.72 + 0.28*archVis), alpha: revealAlpha * archVis,
				hidden: fullArmed,
				onTap: func() {
					s.touchHapticMedium(c)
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
			key: spec.RowKey + "-swipe-settle", label: spec.ActionLabel, icon: spec.ActionIcon,
			circleBg: p.Accent, textCol: p.Accent,
			width: settleBtnW, circleW: settleCircleW,
			badgeScale: settleScale, alpha: revealAlpha,
			hidden: rowSt.CommitAnim.Committing != "",
			onTap: func() {
				s.h.TouchHapticLight(c)
				beginCommit("settle", shownX)
			},
		})
	})
}

func (s *Controller) mobileSwipeRowWrap(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	spec kit.MobileSwipeRowSpec,
	buildRow func(host ui.Element, fgBacking ui.Color, suppressClick func() bool) (row ui.Element, press ui.Element),
) {
	listSt := kit.MobileSwipeListStateFor(c)
	scrollGate := spec.ScrollGate
	if !spec.ScrollGateReady {
		scrollGate = s.mobileSwipeScrollGateActive(c, listSt)
	}
	isOpen := listSt.OpenKey == spec.RowKey

	if scrollGate && !isOpen {
		if _, active := listSt.ActiveRows[spec.RowKey]; !active {
			host := ui.Box(c.Key(spec.RowKey + "-swipe-host")).FillWidth().Radius(spec.SessRadius).Shrink(0)
			host.Children(func() {
				_, _ = buildRow(host, ui.Color{}, func() bool {
					if listSt.OpenKey != "" && listSt.OpenKey != spec.RowKey {
						listSt.OpenKey = ""
						c.Invalidate()
						return true
					}
					return false
				})
			})
			return
		}
	}

	rowSt := ui.Local(c.Root(), kit.MobileSwipeRowStateKey{Key: spec.RowKey}, func() kit.MobileSwipeRowState {
		return kit.MobileSwipeRowState{}
	})
	setRowActive := func(active bool) {
		if active {
			if listSt.ActiveRows == nil {
				listSt.ActiveRows = make(map[string]struct{}, 4)
			}
			listSt.ActiveRows[spec.RowKey] = struct{}{}
		} else if listSt.ActiveRows != nil {
			delete(listSt.ActiveRows, spec.RowKey)
		}
	}
	disableMotion := kit.MotionDisabled(s.h.Motion(), c) || c.Instant()
	actionsW := mobileSwipeActionBtnWidth * 2
	canFullSwipeSettle := !spec.TurnRunning
	if spec.TurnRunning {
		actionsW = mobileSwipeSingleBtnWidth
	}
	if !isOpen && !rowSt.WasDragging && rowSt.CommitAnim.Committing == "" && rowSt.Offset.X < 0 {
		rowSt.Offset = ui.Point{}
		rowSt.CrossedOpen = false
		rowSt.CrossedFull = false
	}

	host := ui.Box(c.Key(spec.RowKey + "-swipe-host")).FillWidth().Radius(spec.SessRadius).Shrink(0)
	measuredW := max(host.LayoutBounds().W, float32(180))
	if host.LayoutBounds().W < 180 {
		measuredW = 360
	}
	measuredH := max(host.LayoutBounds().H, spec.SessRowH)
	fullOver := max(mobileSwipeFullCommitMinOver, min(mobileSwipeFullCommitMaxOver, measuredW*mobileSwipeFullCommitWidthRatio))
	fullSwipeThresh := actionsW + fullOver

	beginCommit := func(action string, startX float32) {
		if rowSt.CommitAnim.Committing != "" {
			return
		}
		rowSt.CommitAnim.Committing = action
		rowSt.CommitAnim.CommitStartH = measuredH
		rowSt.CommitAnim.CommitStartW = measuredW
		rowSt.CommitAnim.CommitStartX = startX
		rowSt.CommitAnim.CommitSeedSlide = true
		rowSt.CommitAnim.CommitTriggered = false
		rowSt.Offset = ui.Point{X: -max(measuredW, 380)}
		if listSt.OpenKey == spec.RowKey {
			listSt.OpenKey = ""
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
	if s.stepMobileSwipeCollapseAnim(c, host, sc) {
		return
	}

	opaqueBacking := mobileSwipeOpaqueBacking(t, p)
	host.Children(func() {
		fgBg := ui.Color{}
		if rowSt.LastShownX < -0.5 || rowSt.Offset.X < -0.5 || rowSt.CommitAnim.Committing != "" {
			fgBg = opaqueBacking
		}
		suppressClick := func() bool {
			if rowSt.CommitAnim.Committing != "" {
				return true
			}
			if rowSt.Offset.X < -6 || rowSt.LastShownX < -6 {
				rowSt.Offset = ui.Point{}
				if listSt.OpenKey == spec.RowKey {
					listSt.OpenKey = ""
				}
				c.Invalidate()
				return true
			}
			if listSt.OpenKey != "" && listSt.OpenKey != spec.RowKey {
				listSt.OpenKey = ""
				c.Invalidate()
				return true
			}
			return false
		}
		fg, press := buildRow(host, fgBg, suppressClick)
		fg.ZIndex(1)

		shownX, dragging, transitioning := s.stepMobileSwipeForegroundDrag(c, fg, press, sc)
		if kit.AbsF(shownX) > 0.5 || rowSt.CommitAnim.Committing != "" {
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
			s.renderMobileSwipeActionTray(c, sc, shownX, dragging)
		}
		setRowActive(rowSt.CommitAnim.Committing != "" || dragging || transitioning || kit.AbsF(rowSt.Offset.X) > 0.5 || kit.AbsF(shownX) > 0.5)
	})
}

func (s *Controller) executeMobileSwipeRowCommit(c *ui.Context, sessionID, action string) {
	if s == nil || sessionID == "" {
		return
	}
	switch action {
	case "archive":
		s.h.RequestArchiveWithCheck(sessionID)
	case "settle":
		s.h.ToggleSessionSettled(sessionID)
	}
	if c != nil {
		c.Invalidate()
	}
}
