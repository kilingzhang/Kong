package room

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// dialogSpec is one room dialog: a centered panel on the desktop, a bottom
// sheet on the phone. Escape, a click outside, and a swipe down close it.
type dialogSpec struct {
	key   string
	open  *bool
	width float32
	close func()
	body  func(maxH float32)
}

func (ctrl *Controller) dialog(c *ui.Context, spec dialogSpec) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	ui.DialogBase(c.Key(spec.key), spec.open, func(backdrop, panel ui.Element) {
		scrim := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadow, border := float32(.24), float32(.12)
		if t.Dark {
			shadow, border = .52, .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrim))
		sheet, maxH := ctrl.host.ConfigureAdaptiveDialog(c, backdrop, panel, spec.width)
		panel.Column().Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadow)).Gap(16).Clip()
		ctrl.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(border), DesktopRadius: 12, TopPad: 20, HorizPad: 20, BottomPad: 18,
		})
		if ctrl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: spec.key, Sheet: sheet, Open: spec.open, OnDismiss: spec.close, BaseAlpha: scrim, BorderColor: t.Text.Alpha(border),
		}) {
			return
		}
		if !sheet {
			_, winH := c.Size()
			maxH = max(220, winH-160)
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, spec.close)
			spec.body(maxH)
		})
	})
}

func dialogTitle(c *ui.Context, p kit.Palette, title, desc string) {
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
		if desc != "" {
			ui.Text(c, desc).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Muted)
		}
	})
}

func formField(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
		content()
	})
}

// confirmSpec is a question asked before something that is hard to undo.
type confirmSpec struct {
	key         string
	open        *bool
	title, desc string
	ok          string
	danger      bool
	busy        bool
	run         func()
	// other is a second way to go on, beside ok.
	other    string
	runOther func()
	// problem says why the last answer did not work out.
	problem string
}

func (ctrl *Controller) confirm(c *ui.Context, p kit.Palette, tx locales.Messages, spec confirmSpec) {
	cancel := func() {
		if !spec.busy {
			*spec.open = false
		}
	}
	width := float32(380)
	if spec.other != "" {
		width = 440
	}
	ctrl.dialog(c, dialogSpec{key: spec.key, open: spec.open, width: width, close: cancel, body: func(float32) {
		dialogTitle(c, p, spec.title, spec.desc)
		if spec.problem != "" {
			ui.Text(c, spec.problem).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Warning).MinWidth(0)
		}
		h := ctrl.host.TouchControlSize(c, 30)
		no := func() ui.Element {
			return kit.SettingsButton(c, spec.key+"-cancel", p, tx.RoomCancel()).MinHeight(h).Disabled(spec.busy).OnClick(cancel)
		}
		other := func() ui.Element {
			return kit.SettingsButton(c, spec.key+"-other", p, spec.other).MinHeight(h).Disabled(spec.busy).OnClick(spec.runOther)
		}
		yes := func() ui.Element {
			button := kit.SettingsPrimaryButton
			if spec.danger {
				button = kit.SettingsDangerButton
			}
			return button(c, spec.key+"-ok", p, spec.ok).MinHeight(h).Disabled(spec.busy).OnClick(spec.run)
		}
		switch {
		case spec.other == "":
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				no().Grow(1).Basis(0)
				yes().Grow(1).Basis(0)
			})
		case kit.IsPhoneWorkspace(c):
			// Three words do not fit beside each other there.
			ui.Column(c).Gap(8).FillWidth().Children(func() {
				yes().AlignSelf(ui.Stretch)
				other().AlignSelf(ui.Stretch)
				no().AlignSelf(ui.Stretch)
			})
		default:
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				no()
				ui.Box(c).Grow(1)
				other()
				yes()
			})
		}
	}})
}
