package bots

import (
	"errors"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// errRaiseCancelled reports that the user kept the bot's runtime mode.
var errRaiseCancelled = errors.New("runtime mode change cancelled")

// ConfirmDelete asks before deleting a bot.
func (ctl *Controller) ConfirmDelete(serverID, botID string) {
	e, ok := ctl.host.Bots().Find(serverID, botID)
	if !ok {
		return
	}
	ctl.Delete = DeleteState{Open: true, ServerID: e.ServerID, BotID: e.ID, Name: e.Name}
}

type confirmSpec struct {
	key         string
	open        *bool
	title       string
	desc        string
	cancelLabel string
	okLabel     string
	danger      bool
	busy        bool
	onCancel    func()
	onConfirm   func()
}

func (ctl *Controller) renderConfirm(c *ui.Context, p kit.Palette, spec confirmSpec) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	ui.DialogBase(c.Key(spec.key), spec.open, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha, borderAlpha := float32(.24), float32(.12)
		if t.Dark {
			shadowAlpha, borderAlpha = .52, .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		ctl.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if ctl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: spec.key, Sheet: sheet, Open: spec.open, OnDismiss: spec.onCancel,
			BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha),
		}) {
			return
		}
		btnH := ctl.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, spec.onCancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, spec.title).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, spec.desc).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, spec.key+"-cancel", p, spec.cancelLabel).Grow(1).MinHeight(btnH).
					Disabled(spec.busy).OnClick(spec.onCancel)
				var ok ui.Element
				if spec.danger {
					ok = kit.SettingsDangerButton(c, spec.key+"-ok", p, spec.okLabel)
				} else {
					ok = kit.SettingsPrimaryButton(c, spec.key+"-ok", p, spec.okLabel)
				}
				ok.Grow(1).MinHeight(btnH).Disabled(spec.busy).OnClick(spec.onConfirm)
			})
		})
	})
}

func (ctl *Controller) renderDeleteDialog(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.Delete
	cancel := func() {
		if !st.Deleting {
			ctl.Delete = DeleteState{}
		}
	}
	ctl.renderConfirm(c, p, confirmSpec{
		key:         "bots-delete-confirm",
		open:        &st.Open,
		title:       tx.BotsDeleteConfirmTitle(st.Name),
		desc:        tx.BotsDeleteConfirmDesc(),
		cancelLabel: tx.BotsCancel(),
		okLabel:     tx.BotsDeleteAction(),
		danger:      true,
		busy:        st.Deleting,
		onCancel:    cancel,
		onConfirm: func() {
			sid, id, name := st.ServerID, st.BotID, st.Name
			st.Deleting = true
			ctl.host.Bots().DeleteAsync(sid, id, func(err error) {
				ctl.Delete = DeleteState{}
				if err != nil {
					ctl.host.QueueToast("error", name, ctl.host.FormatError(err))
					return
				}
				delete(ctl.pages, pageKey(sid, id))
			})
		},
	})
}

func (ctl *Controller) renderRaiseDialog(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.Raise
	cancel := func() {
		done := st.onDone
		ctl.Raise = RaiseState{}
		if done != nil {
			done(errRaiseCancelled)
		}
	}
	ctl.renderConfirm(c, p, confirmSpec{
		key:         "bots-raise-confirm",
		open:        &st.Open,
		title:       tx.BotsRaiseRuntimeTitle(st.Input.Name),
		desc:        tx.BotsRaiseRuntimeDesc(runtimeModeLabel(tx, st.Input.RuntimeMode)),
		cancelLabel: tx.BotsCancel(),
		okLabel:     tx.BotsRaiseRuntimeConfirm(),
		onCancel:    cancel,
		onConfirm: func() {
			in, sid, done := st.Input, st.ServerID, st.onDone
			in.Confirmed = true
			ctl.Raise = RaiseState{}
			ctl.host.Bots().UpsertAsync(sid, in, func(_ agentproto.BotView, err error) {
				if done != nil {
					done(err)
				}
			})
		},
	})
}
