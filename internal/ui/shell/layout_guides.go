package shell

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const layoutGuidesShortcutID = "client.layout_guides.toggle"

type layoutGuideTarget struct {
	label  string
	handle *ui.Handle
}

// LayoutGuidesState holds registered layout guide regions for the current frame.
type LayoutGuidesState struct {
	targets []layoutGuideTarget
	Sidebar ui.Handle
	hover   int
}

// LayoutGuidesOn reports whether the developer layout guides overlay is enabled.
func (ctrl *Controller) LayoutGuidesOn() bool {
	return ctrl.host.Prefs().Developer.LayoutGuides
}

// BeginLayoutGuides clears the previous frame's layout guide regions.
func (ctrl *Controller) BeginLayoutGuides() {
	ctrl.LayoutGuides.targets = ctrl.LayoutGuides.targets[:0]
	ctrl.LayoutGuides.hover = -1
}

// TrackLayoutGuide registers one named layout element bounds handle for inspection.
func (ctrl *Controller) TrackLayoutGuide(label string, handle *ui.Handle) {
	if !ctrl.LayoutGuidesOn() || handle == nil {
		return
	}
	label = strings.TrimSpace(label)
	if label == "" {
		return
	}
	if utf8.RuneCountInString(label) > 40 {
		label = string([]rune(label)[:40]) + "…"
	}
	ctrl.LayoutGuides.targets = append(ctrl.LayoutGuides.targets, layoutGuideTarget{label: label, handle: handle})
}

// ToggleLayoutGuides flips the layout guides preference and saves preferences.
func (ctrl *Controller) ToggleLayoutGuides() {
	pr := ctrl.host.Prefs()
	pr.Developer.LayoutGuides = !pr.Developer.LayoutGuides
	ctrl.host.PreferencesChanged()
}

// updateLayoutGuidesHover finds the smallest registered region under the
// pointer so a pane wins over the sidebar or window around it.
func (ctrl *Controller) updateLayoutGuidesHover(c *ui.Context) int {
	st := &ctrl.LayoutGuides
	st.hover = -1
	if !ctrl.LayoutGuidesOn() {
		return -1
	}
	x, y, over := c.Root().PointerPosition()
	if !over {
		return -1
	}
	bestArea := float32(0)
	for i := range st.targets {
		b := st.targets[i].handle.Bounds(c)
		if b.W <= 0 || b.H <= 0 {
			continue
		}
		if x < b.X || y < b.Y || x > b.X+b.W || y > b.Y+b.H {
			continue
		}
		if area := b.W * b.H; st.hover < 0 || area < bestArea {
			st.hover, bestArea = i, area
		}
	}
	return st.hover
}

func layoutGuideNumber(v float32) string {
	return fmt.Sprintf("%d", int(math.Round(float64(v))))
}

func layoutGuideSize(w, h float32) string {
	return layoutGuideNumber(w) + " × " + layoutGuideNumber(h)
}

// RenderLayoutGuides paints region outlines and the bottom inspector HUD pill.
func (ctrl *Controller) RenderLayoutGuides(c *ui.Context, p kit.Palette) {
	if !ctrl.LayoutGuidesOn() {
		return
	}
	tx := ctrl.host.Messages(c)
	hover := ctrl.updateLayoutGuidesHover(c)
	st := &ctrl.LayoutGuides
	width, height := c.Size()

	ui.Overlay(c, func() {
		canvas := ui.Box(c.Key("layout-guides-canvas")).Absolute().Fill().IgnoreInput(true)
		regionColor := p.PixelSecondary
		canvas.DrawOver(func(pt *ui.Painter, _ ui.Rect) {
			for i := range st.targets {
				r := st.targets[i].handle.Bounds(c)
				if r.W < 2 || r.H < 2 {
					continue
				}
				if i == hover {
					pt.Fill(r, regionColor.Alpha(0.08), 0)
					pt.Stroke(r, regionColor.Alpha(0.95), 0, 2)
					continue
				}
				pt.Stroke(r, regionColor.Alpha(0.45), 0, 1)
			}
		})

		ui.Row(c.Key("layout-guides-hud-row")).Absolute().Left(0).Right(0).Bottom(8).
			Justify(ui.Center).IgnoreInput(true).Children(func() {
			hud := ui.Row(c.Key("layout-guides-hud")).Height(24).MaxWidthPercent(96).
				Padding(0, 10).Gap(8).Radius(7).
				Background(p.SurfaceRaised).Border(0.5, p.BorderStrong).
				Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.16)).
				IgnoreInput(true).AlignItems(ui.Center)
			hud.Children(func() {
				ui.Text(c, tx.LayoutGuidesTitle()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
				ui.Text(c, ctrl.host.ShortcutDisplayFor(layoutGuidesShortcutID)).FontSize(kit.FontMicro).TextColor(p.Muted).SingleLine().Shrink(0)
				layoutGuideDivider(c, p)
				ui.Text(c, tx.LayoutGuidesWindowFmt(layoutGuideSize(width, height))).
					FontSize(kit.FontMicro).TextColor(p.Muted).SingleLine().Shrink(0)
				layoutGuideDivider(c, p)
				if hover >= 0 {
					b := st.targets[hover].handle.Bounds(c)
					ui.Text(c, st.targets[hover].label).FontSize(kit.FontMicro).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.LayoutGuidesRectFmt(layoutGuideNumber(b.W), layoutGuideNumber(b.H), layoutGuideNumber(b.X), layoutGuideNumber(b.Y))).
						FontSize(kit.FontMicro).TextColor(p.Muted).SingleLine().Shrink(0)
				} else {
					ui.Text(c, tx.LayoutGuidesIdle()).FontSize(kit.FontMicro).TextColor(p.Muted).SingleLine()
				}
				layoutGuideDivider(c, p)
				layoutGuideLegend(c, tx.LayoutGuidesContent(), ui.RGB(59, 130, 246), p)
				layoutGuideLegend(c, tx.PanesPaddingHeading(), ui.RGB(34, 197, 94), p)
				layoutGuideLegend(c, tx.LayoutGuidesMargin(), ui.RGB(249, 115, 22), p)
			})
		})
	})
}

func layoutGuideDivider(c *ui.Context, p kit.Palette) {
	ui.Box(c).Size(1, 10).Background(p.BorderStrong).Shrink(0)
}

func layoutGuideLegend(c *ui.Context, label string, color ui.Color, p kit.Palette) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(7, 7).Radius(1.5).Background(color).Shrink(0)
		ui.Text(c, label).FontSize(kit.FontMicro).TextColor(p.Muted).SingleLine()
	})
}
