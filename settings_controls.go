package main

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *app) segmented(c *ui.Context, value *int, labels ...string) ui.Element {
	return a.keyedSegmented(c, value, value, labels...)
}

// keyedSegmented renders a segmented control that keeps a stable element key
// separate from the selected index.
func (a *app) keyedSegmented(c *ui.Context, key any, value *int, labels ...string) ui.Element {
	return kit.SettingsSegmentedCustom(c, key, kit.MotionControlAnim(kit.MotionMode(a.motion)), 10, value, labels...)
}

// motionSegmented renders the 4-stop Animation style selector (Snappy, Natural,
// Overdrive, Off) while keeping persisted motionMode integers backward-compatible.
func (a *app) motionSegmented(c *ui.Context, key, label string, minW float32) ui.Element {
	tx := a.tx(c)
	if kit.IsPhoneWorkspace(c) {
		w, _ := c.Size()
		_, right, _, left := c.SafeArea()
		minW = min(minW, max(float32(180), w-left-right-88))
	}
	mMotion, mMotionSeg := &a.motion, &a.metalPerf.motionSeg
	*mMotionSeg = kit.MotionToSegmentIndex(kit.MotionMode(*mMotion))
	anim := kit.MotionControlAnim(kit.MotionMode(a.motion))
	return kit.SettingsSegmentedCustom(c, key, anim, 5.5, mMotionSeg,
		tx.MotionSnappy(), tx.MotionNatural(), tx.MotionOverdrive(), tx.MotionOff()).
		Label(label).MinWidth(minW).OnChange(func() {
		*mMotion = int(kit.SegmentIndexToMotion(*mMotionSeg))
		a.preferencesChanged()
	})
}

type settingsModelEffortPillOpts struct {
	key         string
	engine      string
	modelName   string
	effortLabel string
	isFast      bool
	is1M        bool
	isUltra     bool
	isOpen      bool
	disabled    bool
	fillWidth   bool
	minWidth    float32
	maxWidth    float32
}

// renderSettingsModelEffortPill renders a Settings-styled trigger capsule for the
// shared Model·Effort·Agent popover so Settings surfaces reuse one cohesive control.
func (a *app) renderSettingsModelEffortPill(
	c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages,
	opts settingsModelEffortPillOpts,
) ui.Element {
	combinedLabel := opts.modelName
	if opts.effortLabel != "" {
		combinedLabel = opts.modelName + " · " + opts.effortLabel
	}
	if opts.is1M {
		combinedLabel += " · 1M"
	}
	if opts.isUltra {
		combinedLabel += " · " + tx.ClaudeOptionUltracode()
	}

	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	pill := ui.ButtonBase(c.Key(opts.key)).
		Height(28).Padding(0, 8, 0, 10).Radius(8).Gap(6).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Label(combinedLabel).AccessSelected(opts.isOpen).Disabled(opts.disabled)
	if opts.fillWidth {
		pill.FillWidth()
	} else {
		pill.Shrink(0)
	}
	if opts.minWidth > 0 {
		pill.MinWidth(opts.minWidth)
	}
	if opts.maxWidth > 0 {
		pill.MaxWidth(opts.maxWidth)
	}
	if opts.disabled {
		pill.Opacity(0.55)
	} else {
		kit.ApplyInteractivePressScale(c, pill, 0.975, 0.95, false)
	}

	fill := kit.SettingsButtonFill(t, segmentColor, !opts.disabled && pill.Hovered(), !opts.disabled && pill.Pressed())
	if opts.isOpen && !opts.disabled {
		fill = p.Accent.Alpha(0.10)
		pill.Border(1, p.Accent.Alpha(0.40))
	} else {
		pill.Border(1, t.Text.Alpha(0.12))
	}
	pill.Background(fill).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Grow(1).Children(func() {
			engineBrandIcon(opts.engine).StandardView(c, p.Text).Shrink(0)
			ui.Text(c, opts.modelName).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if opts.effortLabel != "" {
				ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).Shrink(0)
				ui.Text(c, opts.effortLabel).FontSize(12).TextColor(tones.Secondary).SingleLine().Shrink(0)
			}
			if opts.is1M {
				ui.Text(c, "1M").FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine().Shrink(0)
			}
			if opts.isUltra {
				ui.Text(c, tx.ClaudeOptionUltracode()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine().Shrink(0)
			}
			if opts.isFast {
				kit.AgentBoltIcon.StandardView(c, p.Accent).Shrink(0)
			}
		})
		ui.Box(c).Size(16, 16).Radius(4).Shrink(0).Center().Background(t.Text.Alpha(0.06)).Children(func() {
			kit.ChevronUpDown.StandardView(c, t.TextMuted)
		})
	})
	return pill
}
