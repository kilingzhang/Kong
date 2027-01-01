package bots

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// dialogSpec is one bot dialog: a centered panel on the desktop, a bottom
// sheet on the phone. Escape, a click outside, and a swipe down close it.
type dialogSpec struct {
	key   string
	open  func() *bool
	width float32
	close func()
	// body fills the panel; maxH is the room for what scrolls inside it.
	body func(maxH func() float32)
}

func (ctl *Controller) dialog(spec dialogSpec) {
	c := ui.Current()
	kit.Dialog(live.Field(spec.open), kit.DialogOpts{
		Key: spec.key, Width: spec.width, Top: 20, Side: dialogPadX, Bottom: dialogBottomPad, Gap: dialogGap, Shut: spec.close,
	}, func(_ ui.Element, room kit.DialogRoom) {
		maxH := room.Height
		if !room.Sheet {
			maxH = func() float32 { return max(220, c.Size().Get().Height-200) }
		}
		spec.body(maxH)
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
func dialogFoot() float32 {
	bottom := ui.Current().SafeArea().Get().Bottom
	if bottom >= kit.KeyboardIMEThreshold {
		bottom = 0 // the sheet stands on the keyboard
	}
	return dialogBottomPad + bottom
}

func dialogTitle(p kit.Palette, title, desc string) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		if desc != "" {
			ui.Text(desc).Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(p.Muted))
		}
	})
}

// dialogError says what went wrong, while there is something.
func dialogError(p kit.Palette, key string, problem func() string) {
	live.From(problem, func(text string) {
		if text == "" {
			return
		}
		ui.Box().Key(key).Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.Danger.Alpha(.10)), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(.30))).Children(func() {
			ui.Text(text).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger)).Selectable()
		})
	})
}

// dialogButtons puts Cancel and the confirming button side by side.
func dialogButtons(buttons func() (cancel, ok ui.Element)) {
	ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
		cancel, ok := buttons()
		for _, b := range []ui.Element{cancel, ok} {
			b.Style(s.Grow(1), s.Basis(0), s.MinHeight(kit.WorkspaceControlSize(30)))
		}
	})
}

func formField(p kit.Palette, label string, content func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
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

func (ctl *Controller) renderConfirm(p kit.Palette, tx locales.Messages) {
	cancel := func() {
		if !ctl.confirm.busy {
			ctl.confirm = confirmState{}
		}
	}
	busy := live.Of(func() bool { return ctl.confirm.busy })
	ctl.dialog(dialogSpec{key: "bots-confirm", open: func() *bool { return &ctl.confirm.open }, width: 360, close: cancel, body: func(func() float32) {
		live.From(func() confirmState { return ctl.confirm }, func(q confirmState) {
			dialogTitle(p, q.title, q.desc)
			dialogButtons(func() (no, yes ui.Element) {
				button := kit.SettingsPrimaryButton[string]
				if q.danger {
					button = kit.SettingsDangerButton[string]
				}
				no = kit.SettingsButton("bots-confirm-cancel", p, tx.BotsCancel()).Disabled(busy).OnClick(cancel)
				yes = button("bots-confirm-ok", p, q.label).Disabled(busy).OnClick(func() {
					ctl.confirm.busy = true
					ctl.confirm.run(func() { ctl.confirm = confirmState{} })
				})
				return no, yes
			})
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

func (ctl *Controller) renderPrompt(p kit.Palette, tx locales.Messages) {
	cancel := func() { ctl.prompt = promptState{} }
	submit := func() {
		value := agentproto.NormalizeBotName(ctl.prompt.value)
		if value == "" {
			return
		}
		save := ctl.prompt.save
		ctl.prompt = promptState{}
		save(value)
	}
	type asked struct {
		title, label string
		limit        int
	}
	ctl.dialog(dialogSpec{key: "bots-prompt", open: func() *bool { return &ctl.prompt.open }, width: 340, close: cancel, body: func(func() float32) {
		live.From(func() asked { return asked{ctl.prompt.title, ctl.prompt.label, ctl.prompt.limit} }, func(q asked) {
			dialogTitle(p, q.title, "")
			value := live.Field(func() *string { return &ctl.prompt.value })
			kit.SettingsTextField("bots-prompt-value", value, q.label, q.label, 0).MaxLength(q.limit).OnSubmit(submit).Style(s.Width(s.Fill)).AutoFocus()
			dialogButtons(func() (no, yes ui.Element) {
				no = kit.SettingsButton("bots-prompt-cancel", p, tx.BotsCancel()).OnClick(cancel)
				yes = kit.SettingsPrimaryButton("bots-prompt-ok", p, tx.BotsSave()).Disabled(func() bool { return strings.TrimSpace(value.Get()) == "" }).OnClick(submit)
				return no, yes
			})
		})
	}})
}

func (ctl *Controller) askSection(tx locales.Messages, title, value string, save func(string)) {
	ctl.prompt = promptState{open: true, title: title, label: tx.BotsSectionName(), value: value, limit: agentproto.MaxBotSectionRunes, save: save}
}
