package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// ownerBar stands over the chat of a helper. It says what the chat is part of,
// leads there, and takes the chat into the user's list.
func (cp chatPane) ownerBar() {
	live.From(func() SessionOwnerLink { link, _ := cp.AgentSessionOwner(cp.Tx, cp.Sess()); return link }, func(owner SessionOwnerLink) {
		if owner.Kind == "" {
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(5, 10, 5, 6), s.Gap(10), s.Radius(10), s.Justify(s.SpaceBetween),
			s.Background(cp.P.Text.Alpha(.035)), s.BorderWidth(1), s.BorderColor(cp.Tones.CardBorder)).Children(func() {
			cp.owner(owner)
			type take struct{ may, kept bool }
			live.From(func() take {
				sess := cp.Sess()
				return take{cp.AgentMayShowInList(sess), sess.IsBotWork() && sess.ArchivedAt == nil}
			}, func(t take) {
				switch {
				case t.may:
					cp.takeIntoList()
				case t.kept:
					ui.Text(cp.Tx.BotWorkBannerInBotWorkspace()).Style(s.FontSize(kit.FontLabel), s.TextColor(cp.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
				}
			})
		})
	})
}

func (cp chatPane) owner(owner SessionOwnerLink) {
	says := owner.Says(cp.Tx)
	btn := ui.ButtonBase().Style(s.MinWidth(0), s.Shrink(1), s.Height(26), s.Padding(0, 6), s.Radius(6), s.Gap(7), s.Disabled(s.Opacity(1))).Label(says).Disabled(owner.Open == nil)
	if owner.Open != nil {
		btn.Tooltip(cp.Tx.HelperGoToOwnerHint()).Style(kit.Hovered(s.Background(cp.P.Hover)), s.Pressed(s.Background(cp.P.Pressed)))
		kit.ApplyHoverColorTransition(btn)
		kit.BindTouchClick(btn, func() {
			kit.PlayTouchHapticSelection()
			owner.Open()
		})
	}
	btn.Children(func() {
		if owner.Face.ID != "" {
			kit.RenderBotPicture(owner.Face, 18)
		} else {
			owner.Icon().StandardView(cp.Tones.Tertiary).Style(s.NoShrink(true))
		}
		ui.Text(says).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(cp.Tones.Secondary), s.SingleLine(true), s.MinWidth(0))
		if owner.Open != nil {
			kit.ChevronRightIcon.DrawView(11, cp.Tones.Tertiary, 0, true).Style(s.NoShrink(true))
		}
	})
}

func (cp chatPane) takeIntoList() {
	tone, label := cp.P.Accent, cp.Tx.HelperShowInList()
	btn := ui.ButtonBase().Style(s.Height(24), s.Padding(0, 9), s.Radius(6), s.NoShrink(true), s.Background(tone.Alpha(.14)), kit.Hovered(s.Background(tone.Alpha(.20))), s.Pressed(s.Background(tone.Alpha(.24)))).Label(label)
	kit.ApplyHoverColorTransition(btn)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(tone), s.SingleLine(true))
	})
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticSelection()
		cp.AgentSetSessionShowInSessions(cp.sid(), true)
	})
}
