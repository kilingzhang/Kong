package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// AgentStopConfirm stores the modal confirmation state for stopping the active
// turn from the composer.
type AgentStopConfirm struct {
	Open      bool
	SessionID string
}

// AgentRequestStopTurn opens the confirmation dialog without interrupting the
// running turn yet.
func (a *Controller) AgentRequestStopTurn(sessionID string) {
	if a == nil || sessionID == "" {
		return
	}
	a.State.MediaModals.StopConfirm = AgentStopConfirm{
		Open:      true,
		SessionID: sessionID,
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) closeAgentStopConfirm() {
	a.State.MediaModals.StopConfirm = AgentStopConfirm{}
	a.Host.InvalidateAllWindows()
}

// AgentStopConfirmOverlay renders the confirmation dialog for the composer's
// stop button.
func (a *Controller) AgentStopConfirmOverlay(c *ui.Context, t *ui.Theme, p kit.Palette) {
	st := &a.State.MediaModals.StopConfirm
	if !st.Open {
		return
	}
	tx := a.Host.Tx(c)
	tones := a.Host.AgentChatTones(t, p)
	surf := a.Host.AgentSurfaces(t, p)
	closeDialog := a.closeAgentStopConfirm
	confirmDialog := func() {
		sessionID := st.SessionID
		a.closeAgentStopConfirm()
		if sessionID != "" {
			a.AgentInterruptTurn(sessionID)
		}
	}

	kit.DialogBase(c.Key("agent-stop-confirm"), &st.Open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet, _ := a.Host.ConfigureAdaptiveDialog(c, backdrop, panel, 380)
		panel.Column().
			Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.30)).
			Gap(12).Clip()
		a.Host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 14,
			TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if !st.Open {
			return
		}
		if a.Host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "agent-stop-confirm", Sheet: sheet, Open: &st.Open,
			OnDismiss: closeDialog, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder,
		}) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, closeDialog)
		btnH := a.Host.TouchControlSize(c, 28)
		panel.Children(func() {
			ui.Column(c).Gap(5).Shrink(0).Children(func() {
				ui.Text(c, tx.AgentStopConfirmTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.AgentStopConfirmBody()).FontSize(kit.FontBody).TextColor(tones.Secondary)
			})
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "agent-stop-confirm-cancel", p, tx.AgentStopConfirmCancel()).
					MinHeight(btnH).OnClick(closeDialog)
				kit.SettingsDangerButton(c, "agent-stop-confirm-action", p, tx.AgentStopConfirmAction()).
					MinHeight(btnH).OnClick(confirmDialog)
			})
		})
	})
}
