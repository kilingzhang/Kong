package chat

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pixelart"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// contextRing tells how full the agent's memory of the chat is, and opens a
// card about it.
func (cp chatPane) contextRing() {
	open := func() *bool { return &cp.Pv.ReqDeck.ContextPopoverOpen }
	use, known := live.Two(func() (contextUse, bool) { return contextUseOf(cp.Sv) })
	live.Sync(func() {
		if _, ok := contextUseOf(cp.Sv); !ok {
			*open() = false
		}
	})
	live.Show(known, func() {
		surf := cp.surf()
		words := live.Of(func() string { return use().words(cp.Tx) })
		btn := ui.ButtonBase().Key("composer-context-"+cp.Blk.ID).Label(live.Of(func() string { return cp.Tx.AgentContextTitle() + " " + words() })).
			Tooltip(words).AccessSelected(live.Of(func() bool { return *open() })).
			Style(s.Height(live.Of(cp.composerMetaControlHeight)), s.MinWidth(kit.WorkspaceControlSize(0)), s.Padding(0, 7), s.Radius(6), s.Gap(5), s.Align(s.Center), s.NoShrink(true),
				s.Hover(s.Background(surf.RowHover)), kit.Holds(func() bool { return *open() }, s.Background(surf.RowSelected)), s.Pressed(s.Background(cp.P.Pressed)))
		if !kit.MotionContextDisabled() && !kit.UsesTouchControls() {
			btn.Style(s.Pressed(s.Scale(.96)))
		}
		btn.Children(func() {
			live.From(func() s.Color { return use().color(cp.P) }, func(color s.Color) {
				full := live.Of(func() bool { return use().Pct >= 75 })
				ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					live.Show(full, func() {
						ui.Box().IgnoreInput(true).Style(s.Position(s.Absolute), s.Insets(0)).Draw(func(pt *ui.Painter, r ui.Rect) {
							kit.DrawHD2DGlow(pt, r.X+r.W*.5, r.Y+r.H*.5, r.W*.68, color, kit.MapBoolFloat(cp.T.Dark, .32, .22))
						})
					})
					kit.RenderPixelProgressRing("composer-ctx-ring-"+cp.Blk.ID, 14, live.Of(func() float32 { return use().Share * 100 }), color, kit.MotionContextDisabled())
				})
				live.Show(func() bool { return use().Limit > 0 }, func() {
					ui.Text(live.Of(func() string { return percent(use().Share) })).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.SingleLine(true),
						s.TextColor(live.Of(func() s.Color {
							if full() {
								return color
							}
							return cp.Tones.Secondary
						})))
				})
			})
		})
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection()
			*open() = !*open()
		})
		card := contextCard{chatPane: cp, use: use, over: ui.NewSignal(-1).OwnedWrite(), model: ui.NewSignal("")}
		card.ground, card.edge = contextCardColors(cp.look)
		kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
			Key: "context-ring-sheet-" + cp.Blk.ID, Open: live.Field(open), Title: cp.Tx.AgentContextTitle(), SheetBg: card.ground, BorderCol: card.edge,
			OnOpenSheet: func() { cp.Pv.CompFocus.ComposerFocused = false }, Place: ui.Placement{Side: ui.SideTop, Align: s.End, Offset: 6, EdgeMargin: 10},
		}, card.render)
	})
}

func contextCardColors(l look) (ground, edge s.Color) {
	if !l.T.Dark {
		return l.P.Canvas.Mix(s.Hex("#ffffff"), .92).Alpha(1), l.P.Text.Alpha(.11)
	}
	ground = s.Hex("#171a24")
	if l.P.Canvas == s.Hex("#191919") {
		ground = s.Hex("#1c1d22")
	}
	return ground, s.RGBA(255, 255, 255, .13)
}

// contextCard is the card of the ring: what fills the agent's memory, and what
// the chat used so far.
type contextCard struct {
	chatPane
	use          func() contextUse
	ground, edge s.Color
	sheet        bool
	// over is the kind of tokens that is pointed at, -1 for none.
	over *ui.Signal[int]
	// model is the one whose use shows, empty for all.
	model *ui.Signal[string]

	kinds func() [4]kit.AgentContextCategory
	// split says that the kinds are known.
	split func() bool
	shown contextSweep
	// weight and lift are how much each kind stands out.
	weight, lift [4]*ui.Animated
}

func (d contextCard) render(panel ui.Element, sheet bool) {
	d.sheet = sheet
	d.over.Set(-1)
	if wireinspector.SupportsEngine(d.engine()) && d.sid() != "" {
		d.Host.WireInspector().FetchTrace(d.sid(), false)
	}
	d.kinds = live.Of(func() [4]kit.AgentContextCategory {
		use := d.use()
		return kit.AgentContextCategories(d.T.Dark, d.P, d.Tx, &use.Usage, use.Used)
	})
	d.split = live.Of(func() bool { use := d.use(); return kit.AgentContextHasBreakdown(&use.Usage) })
	d.shown = d.sweep()
	still := kit.MotionContextDisabled()
	for i := range d.weight {
		d.weight[i] = kit.Moving(func() float32 {
			switch d.over.Get() {
			case -1:
				return 1
			case i:
				return 1.35
			}
			return .28
		}, contextSettles, still)
		d.lift[i] = kit.Moving(func() float32 { return kit.BoolToFloat(d.over.Get() == i) }, contextSettles, still)
	}
	if !sheet {
		d.dress(panel)
	}
	d.body()
	d.speeds()
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(d.Tones.CardBorder))
	d.foot()
}

// dress is the card on a computer, an instrument with a light upper edge.
func (d contextCard) dress(panel ui.Element) {
	shade, top, low, rim := float32(.16), s.RGBA(255, 255, 255, .42), s.RGBA(0, 0, 0, .02), s.RGBA(255, 255, 255, .9)
	if d.T.Dark {
		shade, top, low, rim = .34, s.RGBA(255, 255, 255, .04), s.RGBA(0, 0, 0, .05), s.RGBA(255, 255, 255, .16)
	}
	panel.Style(s.Width(404), s.MaxWidth(s.Percent(94)), s.Radius(16), s.Overflow(s.Clip), s.Background(d.ground), s.BorderWidth(1), s.BorderColor(d.edge),
		s.Shadow(s.BoxShadow{Y: 12, Blur: 34, Color: s.RGBA(0, 0, 0, shade)}))
	panel.Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.FillGradient(r, ui.LinearGradient{Angle: 180, From: top, To: low}, 16)
		pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + .5, W: max(r.W-24, 0), H: .9}, rim, .45)
	})
}

// contextSettles is the pace at which a kind comes forward.
var contextSettles = ui.Animation{Duration: 160 * time.Millisecond, Ease: func(t float32) float32 {
	return float32((1 - math.Exp(-5*float64(t))) / (1 - math.Exp(-5)))
}}

// contextSweeps is the pace at which the donut and the numbers go to what they
// tell.
var contextSweeps = ui.Animation{Duration: 260 * time.Millisecond, Ease: func(t float32) float32 {
	left := 1 - t
	return 1 - left*left*left*left
}}

// contextShown is what the card shows of a contextUse.
type contextShown struct {
	Share float32
	Used  float64
	Arcs  [4][2]float32
}

// contextSweep has the card go from what it showed to what there is.
type contextSweep struct {
	at       *ui.Animated
	from, to *contextShown
}

func (w contextSweep) now() contextShown {
	m := w.at.Get()
	if m >= 1 {
		return *w.to
	}
	now := contextShown{Share: w.from.Share + (w.to.Share-w.from.Share)*m, Used: w.from.Used + (w.to.Used-w.from.Used)*float64(m)}
	for i := range now.Arcs {
		for k := range now.Arcs[i] {
			now.Arcs[i][k] = w.from.Arcs[i][k] + (w.to.Arcs[i][k]-w.from.Arcs[i][k])*m
		}
	}
	return now
}

// sweep starts from nothing as the card opens.
func (d contextCard) sweep() contextSweep {
	target := live.Of(func() contextShown {
		use := d.use()
		to := contextShown{Share: use.Share, Used: float64(use.Used)}
		for i, arc := range kit.ComputeAgentContextSegments(d.kinds(), use.Used, use.Share) {
			to.Arcs[i] = [2]float32{arc.Start, arc.End}
		}
		return to
	})
	w := contextSweep{at: ui.NewAnimated(0, contextSweeps), from: &contextShown{}, to: &contextShown{}}
	ui.Watch(target, func(to, _ contextShown) {
		*w.from, *w.to = ui.Untrack(w.now), to
		if kit.MotionContextDisabled() {
			w.at.Jump(1)
			return
		}
		w.at.Jump(0)
		w.at.Animate(1, contextSweeps)
	})
	return w
}

// points has el point at the kind that at tells, or at none for -1. A finger
// points while it is down.
func (d contextCard) points(el ui.Element, at func(x, y float32) int) {
	look := func(kind int) {
		if d.over.Peek() != kind && (d.split() || d.use().Used == 0) {
			d.over.Set(kind)
		}
	}
	el.ObserveInput(func(ev ui.InputEvent) {
		if !kit.HasTouchPointer() {
			return
		}
		switch ev.Kind {
		case ui.InputPointerDown:
			ui.Current().Post(func() { look(at(ev.X, ev.Y)) })
		case ui.InputPointerUp:
			ui.Current().Post(func() { look(-1) })
		}
	})
	if kit.HasTouchPointer() {
		return
	}
	el.OnPointerMove(func(x, y float32) {
		live.Quiet()
		look(at(x, y))
	})
	el.OnHover(func(in bool) {
		live.Quiet()
		if !in {
			look(-1)
		}
	})
}

// label is one line of the card's small print.
func (d contextCard) label(text string, size float32, color s.Color) ui.Element {
	return ui.Text(text).Style(s.FontSize(size), s.FontFeatures("tnum"), s.TextColor(color), s.SingleLine(true))
}

func (d contextCard) body() {
	pads := s.Padding(16, 16, 10, 16)
	if d.sheet {
		pads = s.Padding(4, 2, 6, 2)
	}
	ui.Row().Style(s.Width(s.Fill), pads, s.Gap(14)).Children(func() {
		d.donut()
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
			d.label(d.Tx.AgentContextTitle(), kit.FontCaption, d.Tones.Tertiary).Style(s.FontWeight(kit.WeightStrong))
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Baseline)).Children(func() {
				ui.Text(func() string { return formatAgentTokenCount(int64(math.Round(d.shown.now().Used))) }).
					Style(s.FontSize(kit.FontDisplay), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(d.P.Text), s.SingleLine(true))
				ui.Text(live.Of(func() string {
					if use := d.use(); use.Limit > 0 {
						return d.Tx.AgentContextOfLimit(formatAgentTokenCount(use.Limit))
					}
					return d.Tx.AgentContextTokensUnit()
				})).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(d.Tones.Secondary), s.MinWidth(0), s.SingleLine(true))
			})
			live.Show(func() bool { return d.use().Limit > 0 }, func() {
				live.From(func() s.Color { return d.use().color(d.P) }, func(color s.Color) {
					kit.RenderHD2DDitherProgressBar("ctx-popover-dither-"+d.Blk.ID, d.P, pixelart.DitherProgressBarSpec{
						Height: 6, Frac: func() float32 { return d.shown.now().Share }, Dark: d.T.Dark, OverridePrimary: color, DisableMotion: true,
					})
				})
			})
			d.tells()
			d.rows()
		})
	})
}

// donut has an arc for each kind of tokens, with how full the memory is in its
// middle.
func (d contextCard) donut() {
	box := ui.Box().Style(s.Width(132), s.Height(132), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center))
	type state struct {
		contextShown
		At            float32
		Weights, Lift [4]float32
		Over          int
		Color         s.Color
	}
	now := func() state {
		st := state{contextShown: d.shown.now(), At: d.shown.at.Get(), Over: d.over.Get(), Color: d.use().color(d.P)}
		for i := range st.Weights {
			st.Weights[i], st.Lift[i] = d.weight[i].Get(), d.lift[i].Get()
		}
		return st
	}
	ui.Watch(now, func(_, _ state) { box.Repaint() })
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		st := ui.Untrack(now)
		kit.DrawAgentStippledDonut(pt, kit.AgentStippledDonutOpts{
			R: r, Dark: d.T.Dark, P: d.P, Tones: d.Tones, Cats: ui.Untrack(d.kinds),
			AnimSegs: st.Arcs, Weights: st.Weights, Lifts: st.Lift,
			HoveredIdx: st.Over, SweepProgress: st.At, FallbackFrac: st.Share, FallbackCol: st.Color,
		})
	})
	d.points(box, func(x, y float32) int {
		return kit.AgentHitTestDonutSegment(x, y, box.LayoutBounds().W, 37, 58.5, kit.AgentSegsFromAnim(ui.Untrack(d.shown.now).Arcs))
	})
	box.Children(func() {
		ui.Column().Style(s.Align(s.Center), s.Gap(1)).IgnoreInput(true).Children(func() {
			ui.Text(func() string {
				now := d.shown.now()
				if d.use().Limit > 0 {
					return percent(now.Share)
				}
				return formatAgentTokenCount(int64(math.Round(now.Used)))
			}).Style(s.FontSize(kit.FontDisplay), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(d.P.Text), s.SingleLine(true))
			d.label(d.Tx.AgentContextUsedShort(), kit.FontCaption, d.Tones.Tertiary)
		})
	})
}

// tells is the line about the kind that is pointed at, or about the room left.
// It keeps its height, so nothing under it moves.
func (d contextCard) tells() {
	type words struct {
		Name, Text string
		Color      s.Color
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(16), s.Gap(6)).Children(func() {
		live.From(func() (w words) {
			use, kind := d.use(), d.over.Get()
			if kind < 0 {
				if use.Limit > 0 {
					w.Text = d.Tx.AgentContextFreeTokens(formatAgentTokenCount(max(use.Limit-use.Used, 0)))
				}
				return w
			}
			of := d.kinds()[kind]
			w = words{of.Label, formatAgentTokenCount(of.Val), of.Color}
			if use.Limit > 0 {
				w.Text = d.Tx.AgentContextSliceShare(w.Text, kit.AgentFormatWindowShare(of.Val, use.Limit))
			}
			return w
		}, func(w words) {
			if w.Name != "" {
				d.label(w.Name, kit.FontCaption, w.Color).Style(s.FontWeight(kit.WeightStrong))
			}
			if w.Text != "" {
				d.label(w.Text, kit.FontCaption, d.Tones.Secondary).Style(s.MinWidth(0))
			}
		})
	})
}

// Each kind has a row of contextRowHigh, contextRowGap apart.
const contextRowHigh, contextRowGap = float32(26), float32(3)

// rows are the kinds of tokens. A light glides to the one that is pointed at.
func (d contextCard) rows() {
	still := kit.MotionContextDisabled()
	last := ui.NewSignal(0)
	lit := kit.Moving(func() float32 { return kit.BoolToFloat(d.over.Get() >= 0) }, contextSettles, still)
	y := ui.NewAnimated(0, contextSettles)
	ui.Watch(d.over.Get, func(kind, _ int) {
		if kind < 0 {
			return
		}
		last.Set(kind)
		to := float32(kind) * (contextRowHigh + contextRowGap)
		if still || lit.Peek() < .02 {
			y.Jump(to)
			return
		}
		y.Animate(to, contextSettles)
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(contextRowGap)).Children(func() {
		ui.Show(func() bool { return lit.Get() > .01 }, func() {
			color := func() s.Color { return d.kinds()[last.Get()].Color }
			light := ui.Box().IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Height(contextRowHigh), s.Radius(7), s.BorderWidth(.75),
				s.Background(func() s.Color { return color().Alpha(.115) }), s.BorderColor(func() s.Color { return color().Alpha(.34) }), s.Opacity(lit.Get), s.Y(y.Get))
			if !still {
				light.Style(ui.Animate(&ui.Transition{Animation: contextSettles, Colors: true}))
			}
		})
		for i := range d.weight {
			d.row(i)
		}
	})
}

// row is one kind of tokens. It stands out as it is pointed at, and steps back
// as another one is.
func (d contextCard) row(i int) {
	kind := func() kit.AgentContextCategory { return d.kinds()[i] }
	// up and back are how far it stands out, and how far it steps back.
	up := func() float32 { return min(max((d.weight[i].Get()-1)/.35, 0), 1) }
	back := func() float32 { return min(max((1-d.weight[i].Get())/.72, 0), 1) }
	badge := func(alpha, more float32) func() s.Color {
		return func() s.Color { return kind().Color.Alpha((alpha + more*up()) * (1 - .45*back())) }
	}
	row := ui.Row().Key("composer-ctx-row-"+ui.Untrack(kind).ID+"-"+d.Blk.ID).Style(s.Width(s.Fill), s.Height(contextRowHigh), s.Padding(0, 7), s.Radius(7), s.Gap(7))
	d.points(row, func(_, _ float32) int { return i })
	row.Children(func() {
		ui.Box().Style(s.Width(15), s.Height(15), s.Radius(4), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
			s.Background(badge(.12, .10)), s.BorderWidth(.5), s.BorderColor(badge(.28, .22))).Children(func() {
			glyph := ui.Box().Style(s.Width(9), s.Height(9))
			color := func() s.Color { return kind().Color.Alpha(1 - .58*back()) }
			ui.Watch(color, func(_, _ s.Color) { glyph.Repaint() })
			glyph.Draw(func(pt *ui.Painter, r ui.Rect) {
				kit.DrawAgentContextCategoryGlyph(pt, r, ui.Untrack(kind).Glyph, ui.Untrack(color))
			})
		})
		ui.Text(live.Of(func() string { return kind().Label })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
			s.TextColor(func() s.Color {
				if d.over.Get() == i || d.weight[i].Get() > 1.03 {
					return d.P.Text
				}
				return d.Tones.Secondary.Mix(d.Tones.Tertiary, back()*.75)
			}))
		unknown := live.Of(func() bool { return d.use().Used > 0 && !d.split() })
		ui.Text(live.Of(func() string {
			if unknown() {
				return "—"
			}
			return formatAgentTokenCount(kind().Val)
		})).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.SingleLine(true), s.TextColor(func() s.Color {
			if unknown() {
				return d.Tones.Tertiary
			}
			return d.P.Text.Alpha(1 - .52*back())
		}))
	})
}

// speeds are how much came from the cache, and how fast the agent writes.
func (d contextCard) speeds() {
	ground, edge, pads := d.Tones.CardBg, d.Tones.CardBorder, s.Padding(0, 16, 12, 16)
	if d.T.Dark {
		ground, edge = s.RGBA(0, 0, 0, .22), s.RGBA(255, 255, 255, .08)
	}
	if d.sheet {
		pads = s.Padding(0, 2, 6, 2)
	}
	type fact struct {
		Text       string
		Dot, Color s.Color
	}
	part := func(name string, of func() fact) {
		ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(28), s.Padding(0, 10), s.Radius(8), s.Gap(6), s.Background(ground), s.BorderWidth(.5), s.BorderColor(edge)).Children(func() {
			live.From(of, func(f fact) {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(2), s.Background(f.Dot), s.NoShrink(true))
				d.label(name, kit.FontCaption, d.Tones.Secondary).Style(s.FontWeight(kit.WeightMedium), s.Grow(1), s.MinWidth(0))
				d.label(f.Text, kit.FontLabel, f.Color).Style(s.FontWeight(kit.WeightStrong), s.NoShrink(true))
			})
		})
	}
	ui.Row().Style(s.Width(s.Fill), pads, s.Gap(8)).Children(func() {
		part(d.Tx.AgentContextCacheHitRate(), func() fact {
			use := d.use()
			text, current, ok := kit.AgentContextCacheHitDisplay(&use.Usage)
			switch {
			case !ok:
				return fact{text, d.Tones.Tertiary, d.Tones.Tertiary}
			case !current:
				return fact{text, d.P.Info.Alpha(.55), d.Tones.Secondary}
			}
			return fact{text, d.P.Info, d.P.Text}
		})
		part(d.Tx.AgentContextSpeedLabel(), func() fact {
			if rate, ok := kit.FormatAgentTokensPerSec(d.use().Usage.TokensPerSecond); ok {
				return fact{d.Tx.AgentContextTokensPerSec(rate), d.P.Success, d.P.Text}
			}
			return fact{"—", d.Tones.Tertiary, d.Tones.Tertiary}
		})
	})
}
