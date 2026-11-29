package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"math"
	"strconv"
	"strings"
	"time"
)

type pillToastModel struct {
	ID               string
	Title            string
	Body             string
	Status           string
	Progress         *float64
	ActionLabel      string
	OnAction         func()
	KeepOpenOnAction bool
	HideClose        bool
	OnClose          func()
}

func (a *app) measurePillToastGeometry(c *ui.Context, tx interface {
	NotifDismiss() string
}, m pillToastModel, tone pillToneSpec, expanded bool, availW float32) (targetW, targetH, targetR float32, padEnd float32) {
	padEnd = pillPadStart
	var trailingW float32
	hasAction := m.ActionLabel != "" && !tone.progress
	hasClose := !m.HideClose
	if hasAction || hasClose {
		padEnd = pillPadEnd
	}
	if hasAction {
		aw, _ := c.MeasureText(0, ui.Span{Text: m.ActionLabel, Size: 13, Weight: 500})
		aw = float32(math.Ceil(float64(aw))) + 2
		trailingW += pillGap + max(float32(36), aw+20)
	}
	if hasClose {
		if hasAction {
			trailingW += (pillGap + pillCloseJoinMargin) + pillCloseSize
		} else {
			trailingW += pillGap + pillCloseSize
		}
	}

	var pctW float32
	if tone.progress {
		pctW = pillGap + 38
	}

	var titleW, bodyW float32
	if m.Title != "" {
		titleW, _ = c.MeasureText(0, ui.Span{Text: m.Title, Size: 13, Weight: 600})
		titleW = float32(math.Ceil(float64(titleW))) + 2
	}
	if m.Body != "" {
		bodyW, _ = c.MeasureText(0, ui.Span{Text: m.Body, Size: 13, Weight: 500})
		bodyW = float32(math.Ceil(float64(bodyW))) + 2
	}

	inlineTextW := titleW
	if m.Body != "" && !expanded && !tone.progress {
		if inlineTextW > 0 {
			inlineTextW += 6
		}
		inlineTextW += bodyW
	}

	maxW := min(availW, float32(340))
	if m.Body == "" {
		maxW = min(availW, float32(420))
	}
	if maxW < 160 {
		maxW = availW
	}

	const borderAndSafety = float32(4)
	naturalW := pillPadStart + pillIndicatorSize + pillGap + inlineTextW + pctW + trailingW + padEnd + borderAndSafety
	targetW = min(maxW, max(float32(120), naturalW))

	if expanded && m.Body != "" && !tone.progress {
		expW := max(targetW, min(availW, float32(310)))
		if expW < 180 {
			expW = targetW
		}
		targetW = expW
		_, bodyH := c.MeasureText(max(float32(80), targetW-24), ui.Span{Text: m.Body, Size: 13, Weight: 400})
		targetH = pillMinHeight + 1 + 12 + max(float32(18), bodyH) + 11
		targetR = pillExpandedRadius
		return targetW, targetH, targetR, padEnd
	}

	return targetW, pillMinHeight, pillCollapsedRadius, padEnd
}

type pillToastCardArgs struct {
	p              kit.Palette
	cardKey        any
	instanceSeq    uint64
	m              pillToastModel
	closeLabel     string
	expandHint     string
	collapseHint   string
	pos            int
	shownAt        time.Time
	availW         float32
	expanded       bool
	disableMotion  bool
	onToggleExpand func()
	onHoverOrFocus func(held bool)
}

func (a *app) renderPillToastCard(c *ui.Context, args pillToastCardArgs) {
	p, cardKey, instanceSeq, m := args.p, args.cardKey, args.instanceSeq, args.m
	expanded, onToggleExpand := args.expanded, args.onToggleExpand
	pos, shownAt, disableMotion, availW, onHoverOrFocus := args.pos, args.shownAt, args.disableMotion, args.availW, args.onHoverOrFocus
	t := c.Theme()
	tone := resolvePillTone(m.Status, p)
	canExpand := onToggleExpand != nil && m.Body != "" && !tone.progress
	isExpanded := canExpand && expanded

	targetW, targetH, targetR, padEnd := a.measurePillToastGeometry(c, a.tx(c), m, tone, isExpanded, availW)

	card := ui.Column(c.Key(cardKey)).Clip()

	// Track whether this card instance previously rendered so newly opened toasts
	// jump to initial dimensions while in-place status/disclosure changes spring resize.
	type cardAnimState struct {
		seq          uint64
		hadAction    bool
		hadClose     bool
		hoverOrFocus bool
		swipeOffset  ui.Point
	}
	st := ui.Local(card, "card-state", func() cardAnimState { return cardAnimState{} })
	sameInstance := st.seq == instanceSeq && st.seq != 0
	hasAction := m.ActionLabel != "" && !tone.progress
	hasClose := !m.HideClose
	actionAppear := sameInstance && !st.hadAction && hasAction
	closeAppear := sameInstance && !st.hadClose && hasClose
	if !sameInstance {
		st.seq = instanceSeq
		st.swipeOffset = ui.Point{}
	}
	st.hadAction = hasAction
	st.hadClose = hasClose

	var pillDragY float32
	if !m.HideClose && m.OnClose != nil {
		// Allow swipe-to-dismiss for both top toasts (swipe up/down) and bottom
		// toasts (swipe down/up) so default bottom-anchored mobile toasts dismiss naturally.
		dragOpts := ui.DraggableOptions{
			Axis:   ui.Vertical,
			Bounds: &ui.Rect{Y: -76, H: 152},
			Snap: func(pt ui.Point) ui.Point {
				if pt.Y <= -30 {
					return ui.Point{Y: -76}
				}
				if pt.Y >= 30 {
					return ui.Point{Y: 76}
				}
				return ui.Point{}
			},
			Animation: a.gestureSheetAnim(c),
		}
		if disableMotion || c.Preferences().ReduceMotion {
			dragOpts.Animation = ui.Animation{Duration: time.Millisecond}
		}
		card.Draggable(&st.swipeOffset, dragOpts)
		pillDragY = card.DragOffset().Y
		absDragY := max(pillDragY, -pillDragY)
		absOffY := max(st.swipeOffset.Y, -st.swipeOffset.Y)
		if !card.Dragging() && absOffY >= 42 && (!card.Transitioning() || absDragY >= 56) {
			st.swipeOffset = ui.Point{}
			a.touchHapticLight(c)
			m.OnClose()
			return
		}
	}

	var liveW, liveH, liveR float32
	if !sameInstance || disableMotion {
		liveW = card.Jump("pill-w", targetW)
		liveH = card.Jump("pill-h", targetH)
		liveR = card.Jump("pill-r", targetR)
	} else {
		liveW = card.AnimateTo("pill-w", targetW, pillResizeSpring)
		liveH = card.AnimateTo("pill-h", targetH, pillResizeSpring)
		liveR = card.AnimateTo("pill-r", targetR, pillResizeSpring)
	}

	a.applyPillSurface(card, c, p, liveR, tone.accentTint)
	if tone.accentTint && !c.Preferences().HighContrast {
		card.Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Clip(r, liveR, func() {
				kit.DrawHD2DPixelLattice(pt, r, 14, mapBoolFloat(t.Dark, 0.028, 0.020), t.Dark, p)
			})
		})
	}
	card.Size(liveW, liveH)

	if !disableMotion && !shownAt.IsZero() {
		raw := c.Now().Sub(shownAt).Seconds() / pillEnterDuration.Seconds()
		if raw < 0 {
			raw = 0
		}
		if raw < 1 {
			u := kit.PillFluidEase(float32(raw))
			dy := 8 * (1 - u)
			if pos < 3 {
				dy = -8 * (1 - u)
			}
			sc := 0.96 + 0.04*u
			card.Opacity(0.15+0.85*u).Scale(sc, sc).Translate(0, dy)
			c.AnimationFrame()
		}
	}
	if absDragY := max(pillDragY, -pillDragY); absDragY > 0.5 {
		card.Opacity(max(0.25, 1-min(1, absDragY/64)*0.75))
	}

	held := card.Hovered() || card.FocusWithin() || isExpanded
	if onHoverOrFocus != nil {
		onHoverOrFocus(held)
	}
	st.hoverOrFocus = held

	// Calculate available center text width inside the current live pill width so
	// trailing controls stay 10pt from the live right edge without scaling.
	var trailingReserved float32
	if hasAction || hasClose {
		if hasAction {
			aw, _ := c.MeasureText(0, ui.Span{Text: m.ActionLabel, Size: 13, Weight: 500})
			aw = float32(math.Ceil(float64(aw))) + 2
			trailingReserved += pillGap + max(float32(36), aw+20)
		}
		if hasClose {
			if hasAction {
				trailingReserved += (pillGap + pillCloseJoinMargin) + pillCloseSize
			} else {
				trailingReserved += pillGap + pillCloseSize
			}
		}
	}
	var pctReserved float32
	if tone.progress {
		pctReserved = pillGap + 38
	}
	centerMaxW := max(float32(20), targetW-pillPadStart-pillIndicatorSize-pillGap-pctReserved-trailingReserved-padEnd-2)

	card.Children(func() {
		a.renderPillToastCardBody(c, args, pillToastContentSpec{
			padEnd: padEnd, centerMaxW: centerMaxW, liveH: liveH,
			canExpand: canExpand, isExpanded: isExpanded, actionAppear: actionAppear, closeAppear: closeAppear,
		})
	})
}

type pillToastContentSpec struct {
	padEnd       float32
	centerMaxW   float32
	liveH        float32
	canExpand    bool
	isExpanded   bool
	actionAppear bool
	closeAppear  bool
}

func (a *app) renderPillToastCardBody(c *ui.Context, args pillToastCardArgs, spec pillToastContentSpec) {
	t := c.Theme()
	p, m, onToggleExpand := args.p, args.m, args.onToggleExpand
	closeLabel, expandHint, collapseHint, disableMotion := args.closeLabel, args.expandHint, args.collapseHint, args.disableMotion
	tone := resolvePillTone(m.Status, p)
	hasAction := m.ActionLabel != "" && !tone.progress
	hasClose := !m.HideClose
	ui.Row(c).Height(pillMinHeight).FillWidth().Padding(pillPadBlock, spec.padEnd, pillPadBlock, pillPadStart).
		Gap(pillGap).AlignItems(ui.Center).Children(func() {
		if tone.progress {
			pctVal := float32(0)
			if m.Progress != nil {
				pctVal = float32(*m.Progress)
			}
			renderPillProgressRing(c, "progress-ring", pctVal, tone.indicatorColor, t.Dark, disableMotion)
		} else {
			renderPillStatusGlyph(c, "indicator-swap", tone.glyphKind, tone.indicatorColor, t.Dark, p, disableMotion)
		}

		titleSlot := ui.Row(c).Grow(1).MinWidth(0).Height(24).AlignItems(ui.Center).Clip()
		titleSlot.Children(func() {
			swapIdentity := m.Title + "\x00" + strconv.FormatBool(spec.isExpanded)
			if spec.canExpand {
				disclLabel := m.Title
				if m.Body != "" {
					disclLabel += ". " + m.Body
				}
				tip := expandHint
				if spec.isExpanded {
					tip = collapseHint
				}
				trigger := ui.ButtonBase(c.Key("notif-disclosure")).FillWidth().Height(24).
					AlignItems(ui.Center).Justify(ui.Start).Label(disclLabel).Tooltip(tip).Expanded(spec.isExpanded)
				trigger.Children(func() {
					renderPillSwap(c, "title-swap", swapIdentity, disableMotion, func(ctx *ui.Context) {
						if spec.isExpanded {
							ui.Text(ctx, m.Title).FontSize(13).FontWeight(600).TextColor(tone.titleColor).SingleLine().Ellipsis("…")
						} else {
							renderPillInlineTextOrMarquee(ctx, pillMarqueeOpts{
								key: "marquee", title: m.Title, body: m.Body,
								titleColor: tone.titleColor, bodyColor: p.Muted,
								maxTextW: spec.centerMaxW, disableMotion: disableMotion,
							})
						}
					})
				})
				trigger.OnClick(onToggleExpand)
			} else {
				renderPillSwap(c, "title-swap", swapIdentity, disableMotion, func(ctx *ui.Context) {
					renderPillInlineTextOrMarquee(ctx, pillMarqueeOpts{
						key: "marquee", title: m.Title, body: m.Body,
						titleColor: tone.titleColor, bodyColor: p.Muted,
						maxTextW: spec.centerMaxW, disableMotion: disableMotion,
					})
				})
			}
		})

		if tone.progress {
			pctInt := 0
			if m.Progress != nil {
				pctInt = int(math.Round(*m.Progress))
			}
			renderPillRollingNumber(c, "progress-num", pctInt, p.Text, disableMotion)
		}

		if hasAction {
			renderPillActionControl(c, "notif-action", m.ActionLabel, tone.controlColor, disableMotion, spec.actionAppear, func() {
				if m.OnAction != nil {
					m.OnAction()
				}
				if !m.KeepOpenOnAction && m.OnClose != nil {
					m.OnClose()
				}
			})
		}

		if hasClose {
			renderPillCloseControl(c, pillCloseControlOpts{
				key: "notif-dismiss", label: closeLabel, tone: p.Text,
				hasPrevAction: hasAction, disableMotion: disableMotion,
				dynamicAppear: spec.closeAppear, onClick: m.OnClose,
			})
		}
	})

	showDetails := spec.isExpanded || (!disableMotion && spec.canExpand && spec.liveH > pillMinHeight+1.0)
	if showDetails {
		detailOp := float32(1)
		if !spec.isExpanded && !disableMotion {
			detailOp = clamp01f((spec.liveH - pillMinHeight) / 18)
		}
		sep := p.Text.Alpha(0.09)
		if c.Preferences().HighContrast {
			sep = p.Border
		}
		ui.Box(c).FillWidth().Height(1).Shrink(0).Opacity(detailOp).Background(sep)
		ui.Box(c).FillWidth().Padding(12, 12, 11, 12).Opacity(detailOp).Children(func() {
			ui.Text(c, m.Body).FontSize(13).TextColor(p.Muted).Selectable()
		})
	}
}

// queueToast posts a toast from a callback that has no ui.Context, such as an
// RPC completion or a tray action. The next frame of whichever window renders
// the toast viewport hands it to that window, so the result appears where the
// user is looking instead of in a hidden or occluded window.
func (a *app) queueToast(kind, title, body string) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	a.pendingToasts = append(a.pendingToasts, ui.Toast{Type: kind, Title: title, Description: body})
	a.invalidateAllWindows()
}

func (a *app) queueErrorToast(err error) {
	if err == nil {
		return
	}
	if msg := a.formatAppError(err); msg != "" {
		if a.diag.enabled.Load() {
			a.recordDiag("ui", "error_toast", diagnosticErrorFields(err))
		}
		a.queueToast("error", a.msg().NotifStatusError(), msg)
	}
}

// queueToastID posts a toast that a later toast with the same ID replaces, as
// for work that reports its progress and then its result.
func (a *app) queueToastID(id, kind, title, body string, timeout time.Duration) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	a.dropPendingToast(id)
	a.pendingToasts = append(a.pendingToasts, ui.Toast{ID: id, Type: kind, Title: title, Description: body, Timeout: timeout})
	a.invalidateAllWindows()
}

// closeToastID closes a toast posted with queueToastID, including one queued
// but not yet handed to a window.
func (a *app) closeToastID(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	a.dropPendingToast(id)
	a.pendingToastCloses = append(a.pendingToastCloses, id)
	a.invalidateAllWindows()
}

func (a *app) dropPendingToast(id string) {
	if len(a.pendingToasts) == 0 {
		return
	}
	kept := a.pendingToasts[:0]
	for _, t := range a.pendingToasts {
		if t.ID != id {
			kept = append(kept, t)
		}
	}
	a.pendingToasts = kept
}

func (a *app) flushQueuedToasts(c *ui.Context) {
	if len(a.pendingToasts) == 0 && len(a.pendingToastCloses) == 0 {
		return
	}
	// A background window must not consume a toast the focused window should
	// show, or the result lands behind the window the user is looking at.
	if w := mygo.FocusedWindow(); w != nil && !w.IsDestroyed() && !c.WindowActive() {
		return
	}
	closes := a.pendingToastCloses
	a.pendingToastCloses = nil
	for _, id := range closes {
		c.CloseToast(id)
	}
	pending := a.pendingToasts
	a.pendingToasts = nil
	for _, t := range pending {
		c.AddToast(t)
	}
}

// renderWindowPillToasts replaces MyGo's default rectangular window toast viewport
// with the Lenso Pill Toast component for all c.Toast / c.ToastAction calls.
func (a *app) renderWindowPillToasts(c *ui.Context, p kit.Palette) {
	a.flushQueuedToasts(c)
	tx := a.tx(c)
	pos := a.prefs.Notifications.Position
	disableMotion := a.pillMotionDisabled(c)
	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		vp := a.viewport
		if vp.WindowW == 0 {
			vp = a.updateViewportProfile(c)
		}
		if vp.IsCompact() {
			// Compact phones dock the composer and Home Indicator along the bottom edge,
			// so anchor pill toasts cleanly below the top Dynamic Island safe area.
			pos = 1
		}
		topPad := max(float32(16), vp.SafeTop+8)
		rightPad := max(float32(16), vp.SafeRight+8)
		bottomPad := max(float32(16), vp.SafeBottom+8)
		leftPad := max(float32(16), vp.SafeLeft+8)
		viewport.Padding(topPad, rightPad, bottomPad, leftPad).Gap(8)
		if pos < 3 {
			viewport.Justify(ui.Start)
		} else {
			viewport.Justify(ui.End)
		}
		switch pos % 3 {
		case 0:
			viewport.AlignItems(ui.Start)
		case 1:
			viewport.AlignItems(ui.Center)
		default:
			viewport.AlignItems(ui.End)
		}
		if len(toasts) == 0 {
			return
		}
		availW := max(float32(180), vp.WindowW-leftPad-rightPad)
		if availW <= 0 {
			availW = 420
		}
		exitY := float32(10)
		if pos < 3 {
			exitY = -10
		}
		for _, ts := range toasts {
			parts := ui.ToastBase(c, ts)
			if !disableMotion {
				parts.Root.Transition(ui.ElementTransition{
					Position:     true,
					Duration:     180 * time.Millisecond,
					ExitDuration: 135 * time.Millisecond,
					Ease:         kit.MotionEaseOut,
					Exit:         &ui.Motion{Y: exitY, Scale: 0.95, Opacity: 0},
				})
			}
			seq := ui.Local(parts.Root, "win-toast-seq", func() uint64 { return uint64(c.Now().UnixNano()) | 1 })
			shown := ui.Local(parts.Root, "win-toast-at", func() time.Time { return c.Now() })
			exp := ui.Local(parts.Root, "win-toast-exp", func() bool { return false })
			parts.Root.Children(func() {
				a.renderPillToastCard(c, pillToastCardArgs{
					p:           p,
					cardKey:     "win-toast-" + ts.ID,
					instanceSeq: *seq,
					m: pillToastModel{
						ID:          ts.ID,
						Title:       ts.Title,
						Body:        ts.Description,
						Status:      ts.Type,
						ActionLabel: ts.Action,
						OnAction:    ts.OnAction,
						OnClose:     func() { c.CloseToast(ts.ID) },
					},
					expanded:       *exp,
					onToggleExpand: func() { *exp = !*exp },
					closeLabel:     tx.NotifDismiss(),
					expandHint:     tx.PillExpandDetails(),
					collapseHint:   tx.PillCollapseDetails(),
					pos:            pos,
					shownAt:        *shown,
					disableMotion:  disableMotion,
					availW:         availW,
				})
			})
		}
	})
}

type pillWarpStar struct {
	uX, uY float32
	size   float32
	layer  float32
	hue    uint8
	phase  float32
	speed  float32
}

type pillWarpState struct {
	initialized  bool
	stars        [22]pillWarpStar
	lastTick     time.Time
	hovered      bool
	pressed      bool
	wasPressed   bool
	highContr    bool
	mx, my       float32
	smx, smy     float32
	energy       float32
	phase        float32
	warpOffset   float32
	pressFlash   float32
	holdElapsed  float32
	holdCharge   float32
	releaseBurst float32
}
