package main

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// layoutGuidesShortcutID is the rebindable shortcut that toggles the layout
// guides, so the hint in the HUD follows the user's own binding.
const layoutGuidesShortcutID = "client.layout_guides.toggle"

// layoutGuideTarget is one region the guides outline by name: a pane, the
// sidebar, or another surface a layout question usually names.
type layoutGuideTarget struct {
	label  string
	handle *ui.Handle
}

type layoutGuidesState struct {
	targets []layoutGuideTarget
	sidebar ui.Handle
	hover   int
}

func (a *app) layoutGuidesOn() bool {
	return a.prefs.Developer.LayoutGuides
}

// beginLayoutGuides starts a frame's list of named targets; the view
// registers them as it builds, so closing panes never leave stale regions.
func (a *app) beginLayoutGuides() {
	a.subsystems.layoutGuides.targets = a.subsystems.layoutGuides.targets[:0]
	a.subsystems.layoutGuides.hover = -1
}

func (a *app) trackLayoutGuide(label string, handle *ui.Handle) {
	if !a.layoutGuidesOn() || handle == nil {
		return
	}
	label = strings.TrimSpace(label)
	if label == "" {
		return
	}
	if utf8.RuneCountInString(label) > 40 {
		label = string([]rune(label)[:40]) + "…"
	}
	a.subsystems.layoutGuides.targets = append(a.subsystems.layoutGuides.targets, layoutGuideTarget{label: label, handle: handle})
}

func (a *app) toggleLayoutGuides() {
	a.prefs.Developer.LayoutGuides = !a.prefs.Developer.LayoutGuides
	a.preferencesChanged()
}

// updateLayoutGuidesHover finds the smallest registered region under the
// pointer, so a pane wins over the sidebar or window around it.
func (a *app) updateLayoutGuidesHover(c *ui.Context) int {
	st := &a.subsystems.layoutGuides
	st.hover = -1
	if !a.layoutGuidesOn() {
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

// renderLayoutGuides draws the named region outlines and the HUD over the
// window. MyGo's own Debug pass, which the view enables with the same
// preference, paints every element's box, padding, and margin underneath.
func (a *app) renderLayoutGuides(c *ui.Context, p kit.Palette) {
	if !a.layoutGuidesOn() {
		return
	}
	tx := a.tx(c)
	hover := a.updateLayoutGuidesHover(c)
	st := &a.subsystems.layoutGuides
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

		// A single status line at the bottom stays out of the composer and
		// the pane headers that most layout questions are about.
		ui.Row(c.Key("layout-guides-hud-row")).Absolute().Left(0).Right(0).Bottom(8).
			Justify(ui.Center).IgnoreInput(true).Children(func() {
			hud := ui.Row(c.Key("layout-guides-hud")).Height(24).MaxWidthPercent(96).
				Padding(0, 10).Gap(8).Radius(7).
				Background(p.SurfaceRaised).Border(0.5, p.BorderStrong).
				Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.16)).
				IgnoreInput(true).AlignItems(ui.Center)
			hud.Children(func() {
				ui.Text(c, tx.LayoutGuidesTitle()).FontSize(10.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
				ui.Text(c, a.shortcutDisplayFor(layoutGuidesShortcutID)).FontSize(10).TextColor(p.Muted).SingleLine().Shrink(0)
				layoutGuideDivider(c, p)
				ui.Text(c, tx.LayoutGuidesWindowFmt(layoutGuideSize(width, height))).
					FontSize(10).TextColor(p.Muted).SingleLine().Shrink(0)
				layoutGuideDivider(c, p)
				if hover >= 0 {
					b := st.targets[hover].handle.Bounds(c)
					ui.Text(c, st.targets[hover].label).FontSize(10).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.LayoutGuidesRectFmt(layoutGuideNumber(b.W), layoutGuideNumber(b.H), layoutGuideNumber(b.X), layoutGuideNumber(b.Y))).
						FontSize(10).TextColor(p.Muted).SingleLine().Shrink(0)
				} else {
					ui.Text(c, tx.LayoutGuidesIdle()).FontSize(10).TextColor(p.Muted).SingleLine()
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
		ui.Text(c, label).FontSize(9.5).TextColor(p.Muted).SingleLine()
	})
}
