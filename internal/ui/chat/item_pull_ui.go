package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// itemPullStatus is under an item of which only the beginning came: a button
// that loads the rest, and how that goes.
func (cp chatPane) itemPullStatus(item *AgentRenderItem) { cp.pullStatus(cp.sid(), cp.Sv, item) }

func (l look) pullStatus(sid string, sv *SessionView, item *AgentRenderItem) {
	type status struct{ short, loading bool }
	live.From(func() status {
		return status{item.DetailMeta.DetailTruncated, item.DetailMeta.DetailTruncated && item.DetailMeta.DetailLoading}
	}, func(now status) {
		p, tones, tx, high := l.P, l.Tones, l.Tx, kit.WorkspaceControlSize(22)
		switch {
		case !now.short:
		case now.loading:
			ui.Row().Style(s.MinHeight(high), s.Gap(6)).Children(func() {
				kit.RenderPixelOrbitSpinner(11, l.T.Dark, p, kit.MotionContextDisabled()).Style(s.NoShrink(true))
				ui.Text(tx.AgentItemLoadingFull()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true))
			})
		default:
			ui.ButtonBase().Label(tx.AgentItemLoadFull()).Style(
				s.Height(high), s.PaddingX(9), s.Radius(11), s.AlignSelf(s.Start), s.Background(tones.CardBg), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder),
				s.TextColor(tones.Secondary), s.Hover(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)),
			).OnClick(func() {
				if sid == "" || item.ID == "" {
					return
				}
				if l.agentPullUnsupported(sid, sv) {
					l.Host.QueueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
					return
				}
				item.DetailMeta.DetailError = false
				l.AgentPullItemDetail(sid, item.TurnID, item.ID)
			}).Children(func() {
				ui.Text(tx.AgentItemLoadFull()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.SingleLine(true))
			})
		}
	})
}
