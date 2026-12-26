package kit

import (
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// ApplyMobileSheetGlass applies high-frost Liquid Glass to mobile bottom sheets
// when Glass mode is active, falling back to an opaque raised surface when
// Reduce Transparency or Classic material is active.
func ApplyMobileSheetGlass(c *ui.Context, panel ui.Element, bg ui.Color) bool {
	solid := bg
	if solid.A == 0 && c != nil {
		solid = c.Theme().Surface
	}
	solid.A = 255
	if !MobileGlassContextActive(c) {
		panel.Background(solid)
		return false
	}
	if useShaderBackdropGlass(c, PlatformDesktop) {
		tintAlpha := float32(0.56)
		if c != nil && c.Theme().Dark {
			tintAlpha = 0.52
		}
		panel.Material(glass.Glass{
			Style:   glass.Regular,
			Tint:    solid.Alpha(tintAlpha),
			Clarity: 0.04,
		})
		return true
	}
	panel.Background(solid.Alpha(0.92))
	return true
}

// PhoneSheetPadX is the margin on both sides of a sheet's content.
const PhoneSheetPadX = float32(14)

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
	lastProg   float32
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
			st.lastProg = 0
			return
		}
		if disableMotion {
			ClearPhoneModalUnderlayProgress(c, key)
			st.shown = false
			st.opened = false
			st.prevOpen = false
			st.offset = ui.Point{}
			st.lastProg = 0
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
	dragHdrH := opts.DragHeaderHeight
	if dragHdrH == 0 {
		dragHdrH = 56
	}
	var startBounds *ui.Rect
	if dragHdrH > 0 {
		b := ui.Rect{X: 0, Y: 0, W: 10000, H: dragHdrH}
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

	// Publish underlay progress synchronously before Overlay runs so same-frame
	// consumers (like Cosmos freeze checks) observe active sheet state immediately.
	if st.shown {
		earlyProg := st.lastProg
		if (born && disableMotion) || (isOpen && st.opened && st.offset.Y <= 0.5 && earlyProg == 0) {
			earlyProg = 1
		}
		SetPhoneModalUnderlayProgress(c, key, earlyProg)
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
		panelPadBottom := max(float32(14), bottom)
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
				st.lastProg = 0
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
				Padding(4, PhoneSheetPadX, panelPadBottom, PhoneSheetPadX).Gap(8).
				Radius(20, 20, 0, 0).Clip().
				Shadow(0, -4, 14, 0, ui.RGBA(0, 0, 0, 0.22)).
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
					st.lastProg = 0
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
				// Gently damp upward overdrag without mutating MaxHeightPercent, avoiding full sheet relayout per frame.
				panel.Translate(0, up*0.78)
			}
			if !isOpen && !born && (!panel.Transitioning() || shown.Y >= closedY-2) {
				ClearPhoneModalUnderlayProgress(c, key)
				st.shown = false
				st.opened = false
				st.offset = ui.Point{}
				st.lastProg = 0
				c.Invalidate()
				return
			}
			prog := max(float32(0), min(float32(1), 1-dragFrac))
			if isOpen && st.opened && !panel.Dragging() && shown.Y <= 0.5 {
				prog = 1
			}
			if (!isOpen && disableMotion) || !st.shown {
				prog = 0
			}
			st.lastProg = prog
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
				dragging := panel.Dragging()
				pressed := grab.Pressed()
				if dragging || pressed {
					grabW = 44
					grabCol = c.Theme().Text.Alpha(0.42)
				}
				if !disableMotion && (dragging || pressed || !grab.Settled("sheet-grab-w")) {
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

// RenderModalFocusAnchor emits an invisible, in-flow, non-tab-stop focus sink
// for zero-gap modal containers (such as full-screen stages) so MyGo's modal
// focus trap lands on a neutral sibling rather than bouncing focus back into
// the first TextInput when the iOS/iPadOS software keyboard is dismissed.
func RenderModalFocusAnchor(c *ui.Context, key string) {
	ui.Box(c.Key(key)).Size(0, 0).Shrink(0).
		AccessHidden(true).TabStop(false).FocusRing(false)
}
