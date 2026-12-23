package kit

import (
	"math"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
)

// PillToastModel carries display content and callbacks for an expandable toast pill.
type PillToastModel struct {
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
	// Lead is drawn in place of the glyph of the status.
	Lead func(c *ui.Context)
	// Open says that the card shows its whole text from the start. Such a card
	// goes away by itself, while one the user opened stays.
	Open bool
}

// PillToastCardArgs configures geometry, motion, and state for RenderPillToastCard.
type PillToastCardArgs struct {
	Palette        Palette
	CardKey        any
	InstanceSeq    uint64
	Model          PillToastModel
	CloseLabel     string
	ExpandHint     string
	CollapseHint   string
	Pos            int
	ShownAt        time.Time
	AvailW         float32
	Expanded       bool
	DisableMotion  bool
	GlassMaterial  bool
	SheetAnim      ui.Animation
	OnToggleExpand func()
	OnHoverOrFocus func(held bool)
}

func measurePillToastGeometry(c *ui.Context, m PillToastModel, tone PillToneSpec, expanded bool, availW float32) (targetW, targetH, targetR float32, padEnd float32) {
	padEnd = PillPadStart
	var trailingW float32
	hasAction := m.ActionLabel != "" && !tone.Progress
	hasClose := !m.HideClose
	if hasAction || hasClose {
		padEnd = PillPadEnd
	}
	if hasAction {
		aw, _ := c.MeasureText(0, ui.Span{Text: m.ActionLabel, Size: FontBody, Weight: WeightMedium})
		aw = float32(math.Ceil(float64(aw))) + 2
		trailingW += PillGap + max(float32(36), aw+20)
	}
	if hasClose {
		if hasAction {
			trailingW += (PillGap + PillCloseJoinMargin) + PillCloseSize
		} else {
			trailingW += PillGap + PillCloseSize
		}
	}

	var pctW float32
	if tone.Progress {
		pctW = PillGap + 38
	}

	var titleW, bodyW float32
	if m.Title != "" {
		titleW, _ = c.MeasureText(0, ui.Span{Text: m.Title, Size: FontBody, Weight: WeightStrong})
		titleW = float32(math.Ceil(float64(titleW))) + 2
	}
	if m.Body != "" {
		bodyW, _ = c.MeasureText(0, ui.Span{Text: m.Body, Size: FontBody, Weight: WeightMedium})
		bodyW = float32(math.Ceil(float64(bodyW))) + 2
	}

	inlineTextW := titleW
	if m.Body != "" && !expanded && !tone.Progress {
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
	naturalW := PillPadStart + PillIndicatorSize + PillGap + inlineTextW + pctW + trailingW + padEnd + borderAndSafety
	targetW = min(maxW, max(float32(120), naturalW))

	if expanded && m.Body != "" && !tone.Progress {
		expW := max(targetW, min(availW, float32(310)))
		if expW < 180 {
			expW = targetW
		}
		targetW = expW
		_, bodyH := c.MeasureText(max(float32(80), targetW-24), ui.Span{Text: m.Body, Size: FontBody, Weight: WeightRegular})
		targetH = PillMinHeight + 1 + 12 + max(float32(18), bodyH) + 11
		targetR = PillExpandedRadius
		return targetW, targetH, targetR, padEnd
	}

	return targetW, PillMinHeight, PillCollapsedRadius, padEnd
}

// RenderPillToastCard renders a Lenso/Kong optical-rim toast pill with spring morph and swipe-to-dismiss.
func RenderPillToastCard(c *ui.Context, args PillToastCardArgs) {
	p, cardKey, instanceSeq, m := args.Palette, args.CardKey, args.InstanceSeq, args.Model
	expanded, onToggleExpand := args.Expanded, args.OnToggleExpand
	pos, shownAt, disableMotion, availW, onHoverOrFocus := args.Pos, args.ShownAt, args.DisableMotion, args.AvailW, args.OnHoverOrFocus
	t := c.Theme()
	tone := ResolvePillTone(m.Status, p)
	canExpand := onToggleExpand != nil && m.Body != "" && !tone.Progress
	isExpanded := canExpand && expanded

	targetW, targetH, targetR, padEnd := measurePillToastGeometry(c, m, tone, isExpanded, availW)

	card := ui.Column(c.Key(cardKey)).Clip()

	type cardAnimState struct {
		seq          uint64
		hadAction    bool
		hadClose     bool
		hoverOrFocus bool
		swipeOffset  ui.Point
	}
	st := ui.Local(card, "card-state", func() cardAnimState { return cardAnimState{} })
	sameInstance := st.seq == instanceSeq && st.seq != 0
	hasAction := m.ActionLabel != "" && !tone.Progress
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
			Animation: args.SheetAnim,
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
			PlayTouchHapticLight(c)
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
		liveW = card.AnimateTo("pill-w", targetW, PillResizeSpring)
		liveH = card.AnimateTo("pill-h", targetH, PillResizeSpring)
		liveR = card.AnimateTo("pill-r", targetR, PillResizeSpring)
	}

	ApplyPillSurface(card, c, p, liveR, tone.AccentTint, args.GlassMaterial)
	if tone.AccentTint && !c.Preferences().HighContrast {
		card.Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Clip(r, liveR, func() {
				DrawHD2DPixelLattice(pt, r, 14, MapBoolFloat(t.Dark, 0.028, 0.020), t.Dark, p)
			})
		})
	}
	card.Size(liveW, liveH)

	if !disableMotion && !shownAt.IsZero() {
		raw := c.Now().Sub(shownAt).Seconds() / PillEnterDuration.Seconds()
		if raw < 0 {
			raw = 0
		}
		if raw < 1 {
			u := PillFluidEase(float32(raw))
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

	held := card.Hovered() || card.FocusWithin() || isExpanded && !m.Open
	if onHoverOrFocus != nil {
		onHoverOrFocus(held)
	}
	st.hoverOrFocus = held

	var trailingReserved float32
	if hasAction || hasClose {
		if hasAction {
			aw, _ := c.MeasureText(0, ui.Span{Text: m.ActionLabel, Size: FontBody, Weight: WeightMedium})
			aw = float32(math.Ceil(float64(aw))) + 2
			trailingReserved += PillGap + max(float32(36), aw+20)
		}
		if hasClose {
			if hasAction {
				trailingReserved += (PillGap + PillCloseJoinMargin) + PillCloseSize
			} else {
				trailingReserved += PillGap + PillCloseSize
			}
		}
	}
	var pctReserved float32
	if tone.Progress {
		pctReserved = PillGap + 38
	}
	centerMaxW := max(float32(20), targetW-PillPadStart-PillIndicatorSize-PillGap-pctReserved-trailingReserved-padEnd-2)

	card.Children(func() {
		renderPillToastCardBody(c, args, pillToastContentSpec{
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

func renderPillToastCardBody(c *ui.Context, args PillToastCardArgs, spec pillToastContentSpec) {
	t := c.Theme()
	p, m, onToggleExpand := args.Palette, args.Model, args.OnToggleExpand
	closeLabel, expandHint, collapseHint, disableMotion := args.CloseLabel, args.ExpandHint, args.CollapseHint, args.DisableMotion
	tone := ResolvePillTone(m.Status, p)
	hasAction := m.ActionLabel != "" && !tone.Progress
	hasClose := !m.HideClose
	ui.Row(c).Height(PillMinHeight).FillWidth().Padding(PillPadBlock, spec.padEnd, PillPadBlock, PillPadStart).
		Gap(PillGap).AlignItems(ui.Center).Children(func() {
		if m.Lead != nil {
			m.Lead(c)
		} else if tone.Progress {
			pctVal := float32(0)
			if m.Progress != nil {
				pctVal = float32(*m.Progress)
			}
			RenderPillProgressRing(c, "progress-ring", pctVal, tone.IndicatorColor, t.Dark, disableMotion)
		} else {
			RenderPillStatusGlyph(c, "indicator-swap", tone.GlyphKind, tone.IndicatorColor, t.Dark, p, disableMotion)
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
					RenderPillSwap(c, "title-swap", swapIdentity, disableMotion, func(ctx *ui.Context) {
						if spec.isExpanded {
							ui.Text(ctx, m.Title).FontSize(FontBody).FontWeight(WeightStrong).TextColor(tone.TitleColor).SingleLine().Ellipsis("…")
						} else {
							RenderPillInlineTextOrMarquee(ctx, PillMarqueeOpts{
								Key: "marquee", Title: m.Title, Body: m.Body,
								TitleColor: tone.TitleColor, BodyColor: p.Muted,
								MaxTextW: spec.centerMaxW, DisableMotion: disableMotion,
							})
						}
					})
				})
				trigger.OnClick(onToggleExpand)
			} else {
				RenderPillSwap(c, "title-swap", swapIdentity, disableMotion, func(ctx *ui.Context) {
					RenderPillInlineTextOrMarquee(ctx, PillMarqueeOpts{
						Key: "marquee", Title: m.Title, Body: m.Body,
						TitleColor: tone.TitleColor, BodyColor: p.Muted,
						MaxTextW: spec.centerMaxW, DisableMotion: disableMotion,
					})
				})
			}
		})

		if tone.Progress {
			pctInt := 0
			if m.Progress != nil {
				pctInt = int(math.Round(*m.Progress))
			}
			RenderPillRollingNumber(c, "progress-num", pctInt, p.Text, disableMotion)
		}

		if hasAction {
			RenderPillActionControl(c, "notif-action", m.ActionLabel, tone.ControlColor, disableMotion, spec.actionAppear, func() {
				if m.OnAction != nil {
					m.OnAction()
				}
				if !m.KeepOpenOnAction && m.OnClose != nil {
					m.OnClose()
				}
			})
		}

		if hasClose {
			RenderPillCloseControl(c, PillCloseControlOpts{
				Key: "notif-dismiss", Label: closeLabel, Tone: p.Text,
				HasPrevAction: hasAction, DisableMotion: disableMotion,
				DynamicAppear: spec.closeAppear, OnClick: m.OnClose,
			})
		}
	})

	showDetails := spec.isExpanded || (!disableMotion && spec.canExpand && spec.liveH > PillMinHeight+1.0)
	if showDetails {
		detailOp := float32(1)
		if !spec.isExpanded && !disableMotion {
			detailOp = clamp01f((spec.liveH - PillMinHeight) / 18)
		}
		sep := p.Text.Alpha(0.09)
		if c.Preferences().HighContrast {
			sep = p.Border
		}
		ui.Box(c).FillWidth().Height(1).Shrink(0).Opacity(detailOp).Background(sep)
		ui.Box(c).FillWidth().Padding(12, 12, 11, 12).Opacity(detailOp).Children(func() {
			ui.Text(c, m.Body).FontSize(FontBody).TextColor(p.Muted).Selectable()
		})
	}
}
