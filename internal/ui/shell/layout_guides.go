package shell

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const layoutGuidesShortcutID = "client.layout_guides.toggle"

// layoutGuide is a region of the window that the layout guides show.
type layoutGuide struct {
	label func() string
	el    ui.Element
}

// guideBox is where a region is, and what it is called.
type guideBox struct {
	label string
	r     ui.Rect
	el    ui.Element
}

// LayoutGuidesState holds the regions that the layout guides show.
type LayoutGuidesState struct {
	regions []*layoutGuide
}

// LayoutGuidesOn reports whether the developer layout guides overlay is enabled.
func (ctrl *Controller) LayoutGuidesOn() bool {
	return ctrl.host.Prefs().Developer.LayoutGuides
}

// TrackLayoutGuide has the layout guides show the edges of el, under a name, as
// long as the view that el is made in lasts.
func (ctrl *Controller) TrackLayoutGuide(label func() string, el ui.Element) {
	g := &layoutGuide{label: label, el: el}
	st := &ctrl.LayoutGuides
	st.regions = append(st.regions, g)
	ui.OnCleanup(func() {
		st.regions = slices.DeleteFunc(st.regions, func(o *layoutGuide) bool { return o == g })
	})
}

// ToggleLayoutGuides flips the layout guides preference and saves preferences.
func (ctrl *Controller) ToggleLayoutGuides() {
	pr := ctrl.host.Prefs()
	pr.Developer.LayoutGuides = !pr.Developer.LayoutGuides
	ctrl.host.PreferencesChanged()
}

// boxes is where the regions of the window are.
func (st *LayoutGuidesState) boxes() []guideBox {
	var out []guideBox
	for _, g := range st.regions {
		label, r := strings.TrimSpace(g.label()), g.el.LayoutBounds()
		if label == "" || r.W < 2 || r.H < 2 {
			continue
		}
		if utf8.RuneCountInString(label) > 40 {
			label = string([]rune(label)[:40]) + "…"
		}
		out = append(out, guideBox{label, r, g.el})
	}
	return out
}

func layoutGuideNumber(v float32) string {
	return fmt.Sprintf("%d", int(math.Round(float64(v))))
}

func layoutGuideSize(w, h float32) string {
	return layoutGuideNumber(w) + " × " + layoutGuideNumber(h)
}

// RenderLayoutGuides paints region outlines and the bottom inspector HUD pill.
func (ctrl *Controller) RenderLayoutGuides(p kit.Palette) {
	live.Show(ctrl.LayoutGuidesOn, func() { ui.Overlay(func() { ctrl.layoutGuides(p) }) })
}

func (ctrl *Controller) layoutGuides(p kit.Palette) {
	seen := ui.NewSignalFunc[[]guideBox](nil, slices.Equal[[]guideBox])
	ui.AfterFrame(func() {
		live.Quiet()
		seen.Set(ctrl.LayoutGuides.boxes())
	})
	// The smallest region under the pointer: a pane wins over the window around it.
	hover := ui.NewMemo(func() guideBox {
		var best guideBox
		for _, g := range seen.Get() {
			if kit.Over(g.el)() && (best.label == "" || g.r.W*g.r.H < best.r.W*best.r.H) {
				best = g
			}
		}
		return best
	}).Get

	canvas := ui.Box().Key("layout-guides-canvas").IgnoreInput(true).Style(s.Position(s.Absolute), s.Insets(0))
	canvas.DrawOver(func(pt *ui.Painter, _ ui.Rect) {
		over := hover()
		for _, g := range seen.Peek() {
			if g == over {
				pt.Fill(g.r, p.PixelSecondary.Alpha(0.08), 0)
				pt.Border(g.r, p.PixelSecondary.Alpha(0.95), 2, 0)
				continue
			}
			pt.Border(g.r, p.PixelSecondary.Alpha(0.45), 1, 0)
		}
	})
	ui.WatchFunc(func() []guideBox { hover(); return seen.Get() }, func(_, _ []guideBox) { canvas.Repaint() }, func(_, _ []guideBox) bool { return false })

	ui.Row().Key("layout-guides-hud-row").IgnoreInput(true).
		Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(8), s.Justify(s.Center)).Children(func() {
		ctrl.layoutGuidesHUD(p, hover)
	})
}

// layoutGuidesHUD tells how large the window and the region under the pointer are.
func (ctrl *Controller) layoutGuidesHUD(p kit.Palette, hover func() guideBox) {
	c, tx := ui.Current(), ctrl.host.Tx()
	small := s.Of(s.FontSize(kit.FontMicro), s.TextColor(p.Muted), s.SingleLine(true))
	divider := func() { ui.Box().Style(s.Width(1), s.Height(10), s.Background(p.BorderStrong), s.NoShrink(true)) }
	legend := func(label string, color s.Color) {
		ui.Row().Style(s.Gap(4)).Children(func() {
			ui.Box().Style(s.Width(7), s.Height(7), s.Radius(1.5), s.Background(color), s.NoShrink(true))
			ui.Text(label).Style(small)
		})
	}
	ui.Row().Key("layout-guides-hud").Style(s.Height(24), s.MaxWidth(s.Percent(96)), s.Padding(0, 10), s.Gap(8), s.Radius(7),
		s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.BorderStrong),
		s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, 0.16)})).Children(func() {
		ui.Text(tx.LayoutGuidesTitle()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
		ui.Text(live.Of(func() string { return ctrl.host.ShortcutDisplayFor(layoutGuidesShortcutID) })).Style(small, s.NoShrink(true))
		divider()
		ui.Text(func() string {
			size := c.Size().Get()
			return tx.LayoutGuidesWindowFmt(layoutGuideSize(size.Width, size.Height))
		}).Style(small, s.NoShrink(true))
		divider()
		ui.Show(func() bool { return hover().label != "" }, func() {
			ui.Text(func() string { return hover().label }).Style(small, s.TextColor(p.Text))
			ui.Text(func() string {
				r := hover().r
				return tx.LayoutGuidesRectFmt(layoutGuideNumber(r.W), layoutGuideNumber(r.H), layoutGuideNumber(r.X), layoutGuideNumber(r.Y))
			}).Style(small, s.NoShrink(true))
		}, func() { ui.Text(tx.LayoutGuidesIdle()).Style(small) })
		divider()
		legend(tx.LayoutGuidesContent(), s.RGB(59, 130, 246))
		legend(tx.PanesPaddingHeading(), s.RGB(34, 197, 94))
		legend(tx.LayoutGuidesMargin(), s.RGB(249, 115, 22))
	})
}
