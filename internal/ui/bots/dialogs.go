package bots

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// dialogSpec is one bot dialog: a centered panel on the desktop, a bottom
// sheet on the phone. Escape, a click outside, and a swipe down close it.
type dialogSpec struct {
	key   string
	open  *bool
	width float32
	close func()
	// body fills the panel; maxH is the room for what scrolls inside it.
	body func(maxH float32)
}

func (ctl *Controller) dialog(c *ui.Context, spec dialogSpec) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	kit.DialogBase(c.Key(spec.key), spec.open, func(backdrop, panel ui.Element) {
		scrim := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadow, border := float32(.24), float32(.12)
		if t.Dark {
			shadow, border = .52, .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrim))
		sheet, maxH := ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, spec.width)
		panel.Column().Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadow)).Gap(dialogGap).Clip()
		ctl.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(border), DesktopRadius: 12, TopPad: 20, HorizPad: dialogPadX, BottomPad: dialogBottomPad,
		})
		if ctl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: spec.key, Sheet: sheet, Open: spec.open, OnDismiss: spec.close, BaseAlpha: scrim, BorderColor: t.Text.Alpha(border),
		}) {
			return
		}
		if !sheet {
			_, winH := c.Size()
			maxH = max(220, winH-200)
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, spec.close)
			spec.body(maxH)
		})
	})
}

// The room around a dialog's content, and between its parts.
const (
	dialogPadX      = float32(20)
	dialogBottomPad = float32(18)
	dialogGap       = float32(16)
)

// dialogFoot is the room between a dialog's content and its lower edge. A
// phone's sheet adds the room for the home indicator.
func dialogFoot(c *ui.Context) float32 {
	_, _, bottom, _ := c.SafeArea()
	if bottom >= kit.KeyboardIMEThreshold {
		bottom = 0 // the sheet stands on the keyboard
	}
	return dialogBottomPad + bottom
}

func dialogTitle(c *ui.Context, p kit.Palette, title, desc string) {
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
		if desc != "" {
			ui.Text(c, desc).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Muted)
		}
	})
}

func dialogError(c *ui.Context, p kit.Palette, key, text string) {
	if text == "" {
		return
	}
	ui.Box(c.Key(key)).FillWidth().Padding(8, 10).Radius(8).
		Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
		ui.Text(c, text).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
	})
}

// dialogButtons puts Cancel and the confirming button side by side.
func (ctl *Controller) dialogButtons(c *ui.Context, cancel, ok ui.Element) {
	h := ctl.host.TouchControlSize(c, 30)
	cancel.Grow(1).Basis(0).MinHeight(h)
	ok.Grow(1).Basis(0).MinHeight(h)
}

func formField(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
		content()
	})
}

// confirmState is the question asked before something that is hard to undo.
type confirmState struct {
	open  bool
	busy  bool
	title string
	desc  string
	label string
	// danger marks what cannot be undone.
	danger bool
	// run does it; the dialog closes when it reports back.
	run func(done func())
}

func (ctl *Controller) renderConfirm(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.confirm
	cancel := func() {
		if !st.busy {
			ctl.confirm = confirmState{}
		}
	}
	ctl.dialog(c, dialogSpec{key: "bots-confirm", open: &st.open, width: 360, close: cancel, body: func(float32) {
		dialogTitle(c, p, st.title, st.desc)
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			button := kit.SettingsPrimaryButton
			if st.danger {
				button = kit.SettingsDangerButton
			}
			ctl.dialogButtons(c,
				kit.SettingsButton(c, "bots-confirm-cancel", p, tx.BotsCancel()).Disabled(st.busy).OnClick(cancel),
				button(c, "bots-confirm-ok", p, st.label).Disabled(st.busy).OnClick(func() {
					st.busy = true
					st.run(func() { ctl.confirm = confirmState{} })
				}))
		})
	}})
}

// promptState asks for one line of text: a name for a bot or a section.
type promptState struct {
	open  bool
	title string
	label string
	value string
	limit int
	save  func(value string)
}

func (ctl *Controller) renderPrompt(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.prompt
	cancel := func() { ctl.prompt = promptState{} }
	submit := func() {
		value := agentproto.NormalizeBotName(st.value)
		if value == "" {
			return
		}
		save := st.save
		ctl.prompt = promptState{}
		save(value)
	}
	ctl.dialog(c, dialogSpec{key: "bots-prompt", open: &st.open, width: 340, close: cancel, body: func(float32) {
		dialogTitle(c, p, st.title, "")
		in := kit.SettingsTextField(c, "bots-prompt-value", &st.value, st.label, st.label, 0).FillWidth().MaxLength(st.limit).AutoFocus()
		if in.Submitted() {
			submit()
			return
		}
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			ctl.dialogButtons(c,
				kit.SettingsButton(c, "bots-prompt-cancel", p, tx.BotsCancel()).OnClick(cancel),
				kit.SettingsPrimaryButton(c, "bots-prompt-ok", p, tx.BotsSave()).
					Disabled(strings.TrimSpace(st.value) == "").OnClick(submit))
		})
	}})
}

func (ctl *Controller) askSection(tx locales.Messages, title, value string, save func(string)) {
	ctl.prompt = promptState{open: true, title: title, label: tx.BotsSectionName(), value: value, limit: agentproto.MaxBotSectionRunes, save: save}
}
