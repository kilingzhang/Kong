package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// RequestBatchSettleRead opens the confirmation dialog before settling read sessions.
func (s *Controller) RequestBatchSettleRead(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.settleReadConfirm.IDs = append([]string(nil), ids...)
	s.settleReadConfirm.Open = true
}

func (s *Controller) closeSettleReadConfirm() {
	s.settleReadConfirm.Open = false
	s.settleReadConfirm.IDs = nil
}

// RenderSettleReadConfirmOverlay draws the batch settle-read confirmation dialog.
func (s *Controller) RenderSettleReadConfirmOverlay(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	kit.DialogBase(c.Key("sidebar-settle-read-confirm"), &s.settleReadConfirm.Open, func(backdrop, panel ui.Element) {
		if !s.settleReadConfirm.Open {
			kit.ClearPhoneModalUnderlayProgress(c, "dlg:sidebar-settle-read-confirm")
			return
		}
		tx := s.h.Tx(c)
		tones := kit.AgentChatTones(s.h.Material(), t, p)
		surf := s.h.AgentSurfaces(t, p)
		count := len(s.settleReadConfirm.IDs)
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet, _ := s.h.ConfigureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Column().Gap(14).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().
			Label(tx.SidebarSettleReadConfirmTitle())
		s.h.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if s.h.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "sidebar-settle-read-confirm", Sheet: sheet, Open: &s.settleReadConfirm.Open,
			OnDismiss: s.closeSettleReadConfirm, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder,
		}) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, s.closeSettleReadConfirm)
		btnH := s.h.TouchControlSize(c, 30)
		panel.Children(func() {
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.SidebarSettleReadConfirmTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Shrink(0)
				ui.Text(c, tx.SidebarSettleReadConfirmDetail(count)).FontSize(kit.FontBody).TextColor(tones.Secondary).Shrink(0)
			})
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "sidebar-settle-read-cancel", p, tx.ServerCancel()).
					Bind(&s.settleReadConfirm.Cancel).MinHeight(btnH).OnClick(s.closeSettleReadConfirm)
				kit.SettingsDangerButton(c, "sidebar-settle-read-confirm-action", p, tx.SidebarSettleReadConfirmAction()).
					MinHeight(btnH).OnClick(func() {
					ids := append([]string(nil), s.settleReadConfirm.IDs...)
					s.closeSettleReadConfirm()
					s.h.BatchSettleSessions(ids)
				})
			})
		})
	})
}
