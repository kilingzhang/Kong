package kit

import (
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// applyMobileSheetGlass applies Liquid Glass to mobile bottom sheets when
// active, keeping strong theme-tinted readability over dimmed backdrops, and
// falls back cleanly to an opaque surface otherwise.
func ApplyMobileSheetGlass(c *ui.Context, panel ui.Element, bg ui.Color) bool {
	solid := bg
	solid.A = 255
	if !MobileGlassContextActive(c) {
		panel.Background(solid)
		return false
	}
	tintAlpha := float32(0.88)
	if c.Theme().Dark {
		tintAlpha = 0.84
	}
	panel.Material(glass.Glass{
		Style:   glass.Regular,
		Tint:    solid.Alpha(tintAlpha),
		Clarity: 0.10,
	})
	return true
}

type PhonePopoverSheetOpts struct {
	Key              string
	Open             *bool
	Title            string
	SheetBg          ui.Color
	BorderCol        ui.Color
	DragHeaderHeight float32
	OnOpenSheet      func()
}

type AdaptiveSheetDragKey struct{ Key string }

type adaptiveSheetDragState struct {
	offset     ui.Point
	expanded   bool
	prevOpen   bool
	shown      bool
	opened     bool
	lastPanelH float32
}

func PhoneSheetActive(c *ui.Context, key string) bool {
	if c == nil || !IsPhoneWorkspace(c) || MotionContextDisabled(c) {
		return false
	}
	st := ui.Local(c.Root(), AdaptiveSheetDragKey{key}, func() adaptiveSheetDragState {
		return adaptiveSheetDragState{}
	})
	return st.shown
}

// phonePopoverOrSheet presents build as a viewport-clamped popover on larger
// screens and as a true iOS-grade spring bottom sheet with velocity-preserving
// drag-to-dismiss, detent expansion, and synchronized scrim fade on compact or
// short screens.
type phoneSheetOverlayFrame struct {
	born     bool
	closedY  float32
	dragOpts ui.DraggableOptions
}

func PhonePopoverOrSheet(c *ui.Context, anchor ui.Element, opts PhonePopoverSheetOpts, build func(panel ui.Element, sheet bool)) {
	key, open, onOpenSheet := opts.Key, opts.Open, opts.OnOpenSheet
	if !IsPhoneWorkspace(c) {
		ClearPhoneModalUnderlayProgress(c, key)
		winW, winH := c.Size()
		top, right, bottom, left := c.SafeArea()
		ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
			panel.MaxWidth(max(240, winW-left-right-24)).
				MaxHeight(max(220, winH-top-bottom-28))
			ApplyAttachedPopoverMotion(c, panel)
			build(panel, false)
		})
		return
	}
	st := ui.Local(c.Root(), AdaptiveSheetDragKey{key}, func() adaptiveSheetDragState {
		return adaptiveSheetDragState{}
	})
	isOpen := open != nil && *open
	disableMotion := MotionContextDisabled(c)
	if !isOpen {
		if !st.shown {
			ClearPhoneModalUnderlayProgress(c, key)
			st.offset = ui.Point{}
			st.prevOpen = false
			st.opened = false
			return
		}
		if disableMotion {
			ClearPhoneModalUnderlayProgress(c, key)
			st.shown = false
			st.opened = false
			st.prevOpen = false
			st.offset = ui.Point{}
			c.Invalidate()
			return
		}
	}
	_, winH := c.Size()
	panelH := st.lastPanelH
	if panelH < 180 {
		panelH = min(max(float32(240), winH*0.52), 420)
	}
	closedY := max(GestureSheetDismissDist*1.5, panelH+24)

	born := false
	if isOpen && !st.prevOpen {
		st.prevOpen = true
		if onOpenSheet != nil {
			onOpenSheet()
		}
		if !st.shown {
			born = true
			st.shown = true
			if disableMotion {
				st.opened = true
				st.offset = ui.Point{}
			} else {
				st.opened = false
				st.offset = ui.Point{Y: closedY}
			}
		} else {
			// Reopened mid-dismiss: catch the sheet smoothly back to rest.
			st.opened = true
			st.offset = ui.Point{}
		}
	} else if !isOpen && st.prevOpen {
		st.prevOpen = false
		st.opened = false
		st.offset = ui.Point{Y: closedY}
	}

	bounds := ui.Rect{Y: -72, H: closedY + 72}
	if st.expanded {
		bounds = ui.Rect{Y: -20, H: closedY + 20}
	}
	var startBounds *ui.Rect
	if opts.DragHeaderHeight > 0 {
		b := ui.Rect{X: 0, Y: 0, W: 10000, H: opts.DragHeaderHeight}
		startBounds = &b
	}
	dragOpts := ui.DraggableOptions{
		Axis:        ui.Vertical,
		Bounds:      &bounds,
		StartBounds: startBounds,
		Animation:   MobileSheetAnim(c),
		Snap: func(pt ui.Point) ui.Point {
			if pt.Y <= -GestureSheetExpandThreshold && !st.expanded {
				st.expanded = true
				PlayTouchHapticSelection(c)
				c.Invalidate()
				return ui.Point{}
			}
			if pt.Y >= GestureSheetDismissDist*0.5 {
				return ui.Point{Y: closedY}
			}
			return ui.Point{}
		},
	}

	renderPhoneSheetOverlay(c, opts, st, phoneSheetOverlayFrame{born: born, closedY: closedY, dragOpts: dragOpts}, build)
}

func renderPhoneSheetOverlay(c *ui.Context, opts PhonePopoverSheetOpts, st *adaptiveSheetDragState, frame phoneSheetOverlayFrame, build func(panel ui.Element, sheet bool)) {
	key, open, title, sheetBg, borderCol := opts.Key, opts.Open, opts.Title, opts.SheetBg, opts.BorderCol
	born, closedY, dragOpts := frame.born, frame.closedY, frame.dragOpts
	isOpen := open != nil && *open
	disableMotion := MotionContextDisabled(c)
	top, right, bottom, left := c.SafeArea()
	maxPct := float32(82)
	if st.expanded || bottom >= KeyboardIMEThreshold {
		maxPct = 92
	}

	ui.Overlay(c, func() {
		imeOpen := bottom >= KeyboardIMEThreshold
		backdropBottom := float32(0)
		panelPadBottom := max(float32(14), bottom-8)
		if imeOpen {
			backdropBottom = bottom
			panelPadBottom = 12
		}
		backdrop := ui.Box(c.Key(key+"-backdrop")).Absolute().Top(0).Right(0).Bottom(0).Left(0).
			Modal().IgnoreInput(!isOpen).
			AlignItems(ui.Stretch).Justify(ui.End).
			Padding(max(20, top+4), right, backdropBottom, left)
		if isOpen && (backdrop.Clicked() || backdrop.OverlayShortcut(0, ui.KeyEscape)) {
			*open = false
			st.prevOpen = false
			st.opened = false
			PlayTouchHapticLight(c)
			if disableMotion {
				ClearPhoneModalUnderlayProgress(c, key)
				st.shown = false
				st.offset = ui.Point{}
				c.Invalidate()
				return
			}
			st.offset = ui.Point{Y: closedY}
			isOpen = false
		}
		var panel ui.Element
		backdrop.Children(func() {
			bg := sheetBg
			bg.A = 255
			panel = ui.Column(c.Key(key)).FillWidth().MaxHeightPercent(maxPct).
				Padding(4, 14, panelPadBottom, 14).Gap(8).
				Radius(20, 20, 0, 0).Clip().
				Shadow(0, -8, 28, 0, ui.RGBA(0, 0, 0, 0.28)).
				Role(ui.RoleDialog).Label(title).IgnoreInput(!isOpen)
			ApplyMobileSheetGlass(c, panel, bg)
			// Absorb clicks inside the sheet so they don't dismiss the backdrop.
			panel.Clicked()
			if !born && isOpen && !st.opened {
				st.opened = true
				st.offset = ui.Point{}
			}
			panel.Draggable(&st.offset, dragOpts)
			if h := panel.LayoutBounds().H; h > 80 {
				st.lastPanelH = h
			}
			DrawSheetCrystalRim(panel, c.Theme().Dark, c.Preferences().HighContrast, borderCol)

			switch {
			case born && !disableMotion:
				c.AnimationFrame()
			case !isOpen:
				st.offset = ui.Point{Y: closedY}
				st.opened = false
			case !panel.Dragging() && st.offset.Y >= closedY*0.5:
				*open = false
				st.prevOpen = false
				st.opened = false
				PlayTouchHapticLight(c)
				if disableMotion {
					ClearPhoneModalUnderlayProgress(c, key)
					st.shown = false
					st.offset = ui.Point{}
					backdrop.Background(ui.RGBA(0, 0, 0, 0))
					panel.Opacity(0)
					c.Invalidate()
					return
				}
				isOpen = false
			}

			shown := panel.DragOffset()
			dragFrac := max(float32(0), min(float32(1), shown.Y/max(float32(1), closedY)))
			backdrop.Background(ui.RGBA(0, 0, 0, 0.44*(1-dragFrac)))
			if shown.Y < -0.5 {
				up := -shown.Y
				// Keep the bottom edge glued to the keyboard/screen floor while stretching upward.
				panel.Translate(0, up)
				stretchedPct := min(float32(94), maxPct+(up/72)*12)
				panel.MaxHeightPercent(stretchedPct)
			}
			if !isOpen && !born && (!panel.Transitioning() || shown.Y >= closedY-2) {
				ClearPhoneModalUnderlayProgress(c, key)
				st.shown = false
				st.opened = false
				st.offset = ui.Point{}
				c.Invalidate()
				return
			}
			prog := max(float32(0), min(float32(1), 1-dragFrac))
			if (!isOpen && disableMotion) || !st.shown {
				prog = 0
			}
			if prog <= 0 {
				ClearPhoneModalUnderlayProgress(c, key)
			} else {
				SetPhoneModalUnderlayProgress(c, key, prog)
			}
			panel.Children(func() {
				grab := ui.ButtonBase(c.Key(key + "-grabber")).FillWidth().Height(22).
					Center().Shrink(0).TabStop(false).FocusRing(false).Label(title)
				grab.OnClick(func() {
					st.expanded = !st.expanded
					PlayTouchHapticSelection(c)
				})
				grabW := float32(36)
				grabCol := borderCol.Alpha(0.85)
				if panel.Dragging() || grab.Pressed() {
					grabW = 44
					grabCol = c.Theme().Text.Alpha(0.42)
				}
				if !disableMotion {
					grabW = grab.AnimateTo("sheet-grab-w", grabW, ui.Animation{Duration: 140 * time.Millisecond, Ease: PixelEaseOut})
				}
				grab.Children(func() {
					ui.Box(c).Size(grabW, 4.5).Radius(2.25).Background(grabCol)
				})
				build(panel, true)
			})
		})
	})
}

// PhoneSheetShown reports whether a phone popover bottom sheet is currently shown.
func PhoneSheetShown(c *ui.Context, key string) bool {
	if c == nil {
		return false
	}
	st := ui.Local(c.Root(), AdaptiveSheetDragKey{Key: key}, func() adaptiveSheetDragState {
		return adaptiveSheetDragState{}
	})
	return st.shown
}

// PhoneActionSheetOpenKey identifies open state stored on the UI root for phone action sheets.
type PhoneActionSheetOpenKey struct{ Key string }

// MobileSwipeListStateKey identifies list-level mobile row swipe state on the UI root.
type MobileSwipeListStateKey struct{}

// MobileSwipeListState coordinates active open rows and vertical scroll gating across session rows.
type MobileSwipeListState struct {
	OpenKey            string
	ActiveRows         map[string]struct{}
	LastScrollActiveAt time.Time
	LastScrollY        float32
	LastSearchScrollY  float32
	ScrollInitialized  bool
}

// MobileSwipeRowStateKey identifies per-row swipe physics state stored on the UI root.
type MobileSwipeRowStateKey struct{ Key string }

// MobileSwipeCommitState tracks the animated slide-out and collapse after committing an action.
type MobileSwipeCommitState struct {
	Committing      string // "", "archive", "settle"
	CommitStartH    float32
	CommitStartW    float32
	CommitStartX    float32
	CommitSeedSlide bool
	CommitTriggered bool
}

// MobileSwipeRowState tracks interactive horizontal swipe offsets and haptic detents for one row.
type MobileSwipeRowState struct {
	Offset          ui.Point
	LastShownX      float32
	DragStartX      float32
	CrossedOpen     bool
	CrossedFull     bool
	HadRightDrag    bool
	CommitFullSwipe bool
	WasDragging     bool
	CommitAnim      MobileSwipeCommitState
}

// MobileSwipeListStateFor returns or initializes the root-scoped swipe list state.
func MobileSwipeListStateFor(c *ui.Context) *MobileSwipeListState {
	return ui.Local(c.Root(), MobileSwipeListStateKey{}, func() MobileSwipeListState {
		return MobileSwipeListState{}
	})
}
