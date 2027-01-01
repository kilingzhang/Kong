package sidebar

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// RequestBatchSettleRead asks whether to put away the chats the user has read.
func (ctl *Controller) RequestBatchSettleRead(ids []string) {
	if len(ids) > 0 {
		ctl.settleReadConfirm = SettleReadConfirmState{Open: true, IDs: slices.Clone(ids)}
	}
}

// RenderSettleReadConfirmOverlay draws that question.
func (ctl *Controller) RenderSettleReadConfirmOverlay(p kit.Palette) {
	tx, st := ctl.h.Tx(), &ctl.settleReadConfirm
	kit.Dialog(live.Field(func() *bool { return &st.Open }), kit.DialogOpts{
		Key: "sidebar-settle-read-confirm", Title: tx.SidebarSettleReadConfirmTitle(), Width: 360, Radius: 14, Top: 18, Side: 18, Bottom: 18, Gap: 14, Shade: .36,
		Shadow: s.BoxShadow{Y: 18, Blur: 48, Color: s.RGBA(0, 0, 0, .32)},
	}, func(ui.Element, kit.DialogRoom) {
		tones := kit.AgentChatTones(ctl.h.Material(), kit.Theme(), p)
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(tx.SidebarSettleReadConfirmTitle()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), stays)
			ui.Text(tx.SidebarSettleReadConfirmDetail(len(st.IDs))).Style(s.FontSize(kit.FontBody), s.TextColor(tones.Secondary), stays)
		})
		high := s.MinHeight(kit.WorkspaceControlSize(30))
		ui.Row().Style(wide, s.Gap(8), s.Justify(s.End)).Children(func() {
			kit.SettingsButton("sidebar-settle-read-cancel", p, tx.ServerCancel()).Style(high).OnClick(func() { st.Open = false })
			kit.SettingsDangerButton("sidebar-settle-read-confirm-action", p, tx.SidebarSettleReadConfirmAction()).Style(high).OnClick(func() {
				st.Open = false
				ctl.h.BatchSettleSessions(st.IDs)
			})
		})
	})
}
