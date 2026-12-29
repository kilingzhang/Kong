package overview

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// wallSpring moves the tiles: quick, and with hardly any swing.
var wallSpring = ui.SpringOptions{Duration: 340 * time.Millisecond, Bounce: 0.08}

func (ctrl *Controller) renderTile(c *ui.Context, f *overviewFrame, card SessionCard) {
	args, s := f.args, f.style
	to := f.rects[card.ID]
	full := ctrl.MaximizedID == card.ID
	if full {
		to = wallRect{0, 0, f.w, f.h}
	}
	held := ctrl.tile.id == card.ID && ctrl.tile.moved

	tile := ui.Box(c.Key("session-overview-tile-" + card.ID)).Absolute().Clip().Background(s.p.Canvas)
	move := func(key string, v float32, now bool) float32 {
		if now {
			return tile.Jump(key, v)
		}
		return tile.Spring(key, v, wallSpring)
	}
	at := to
	if held {
		x, y, _ := f.pointer(c)
		at.X, at.Y = x-min(ctrl.tile.grabX, to.W-24), y-ctrl.tile.grabY
	}
	now := wallRect{move("x", at.X, f.still || held), move("y", at.Y, f.still || held), move("w", at.W, f.still), move("h", at.H, f.still)}
	tile.Left(now.X).Top(now.Y).Width(max(0, now.W)).Height(max(0, now.H))

	lift := kit.BoolToFloat(held)
	if !args.MotionDisabled {
		lift = tile.AnimateTo("lift", lift, ui.Animation{Duration: 160 * time.Millisecond, Ease: kit.MotionEaseOut})
	}
	if lift > 0.01 {
		tile.Radius(10*lift).Shadow(0, 18*lift, 44*lift, 0, s.shadow(0.24*lift, 0.6*lift))
	}
	if full {
		ctrl.wall.covered = now.X < 0.5 && now.Y < 0.5 && now.W > f.w-0.5 && now.H > f.h-0.5
	}

	color := overviewStatusColor(card.StatusKind, s.colors, s.p)
	replyH := wallReplyH
	if !ctrl.hasReply(args, card) {
		replyH = 0
	}
	tile.Children(func() {
		// The chat is laid out once for the room it is going to have, not again
		// for every step on the way there.
		ui.Column(c).Width(to.W).Height(to.H).Shrink(0).Children(func() {
			ctrl.renderTileHeader(c, f, card, color, to, full)
			body := ui.ButtonBase(c.Key("session-overview-card-" + card.ID)).
				Grow(1).FillWidth().MinHeight(0).MinWidth(0).Padding(0).Clip().
				Label(card.Title)
			body.OnClick(func() {
				if args.OnSelect != nil {
					args.OnSelect(card.ID)
				}
			})
			body.Children(func() {
				ui.Box(c.Key("session-overview-transcript-body-" + card.ID)).Fill().MinHeight(0).MinWidth(0).Clip().Children(func() {
					if args.RenderTranscript != nil && !card.Quiet {
						args.RenderTranscript(c, card.ID, to.W, max(0, to.H-wallHeaderH-replyH))
						return
					}
					renderQuietTranscript(c, s.tones, s.tx.OverviewNoActivity())
				})
			})
			if replyH > 0 {
				ctrl.renderReply(c, f, card, color)
			}
		})
		if card.Active && !full {
			ui.Box(c.Key("session-overview-active-" + card.ID)).Absolute().Top(0).Left(0).Right(0).Height(2).
				IgnoreInput(true).Background(s.p.Accent)
		}
	})
}

// renderTileHeader is the one line that says which session this is and how it
// is doing. It is also the handle of the tile.
func (ctrl *Controller) renderTileHeader(c *ui.Context, f *overviewFrame, card SessionCard, color ui.Color, r wallRect, full bool) {
	s := f.style
	left, right := float32(10), float32(10)
	if card.ID == f.first && f.left > 0 {
		left = f.left + 6
	}
	if card.ID == f.corner {
		right += f.right
	}
	if f.pillLeft && card.ID == f.first {
		left += f.pillW + 4
	} else if !f.pillLeft && card.ID == f.corner {
		right += f.pillW + 4
	}
	room := r.W - left - right
	loud := wantsUser(card)

	hdr := ui.Row(c.Key("session-overview-card-hdr-"+card.ID)).
		FillWidth().Height(wallHeaderH).Shrink(0).
		Padding(0, right, 0, left).Gap(7).AlignItems(ui.Center).MinWidth(0).
		Background(s.p.SurfaceSubtle)
	if loud {
		hdr.Background(s.p.SurfaceSubtle.Mix(color, 0.14))
	}
	if hdr.DoubleClicked() {
		ctrl.ToggleMaximize(card.ID)
		c.Invalidate()
	} else if !full {
		ctrl.holdTile(c, f, hdr, card.ID)
	}
	tools := hdr.Hovered() && ctrl.tile.id == "" && !ctrl.Panel

	hdr.Children(func() {
		if card.ID == f.first && f.left > 0 {
			ui.Box(c.Key("session-overview-window-grip")).Absolute().Top(0).Left(0).Width(f.left).Height(wallHeaderH).DragWindow()
		}
		kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: s.dark, P: s.p, Name: card.Project, Size: 18, Radius: 5})
		if card.HasUnread {
			ui.Box(c.Key("session-overview-unread-"+card.ID)).Size(5, 5).Radius(2.5).Shrink(0).
				Background(s.colors.Completed).Label(s.tx.OverviewUnread())
		}
		ui.Text(c, card.Title).
			Grow(1).Shrink(1).MinWidth(0).
			FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(s.p.Text).
			SingleLine().TruncateMiddle()
		if tools {
			ctrl.renderTileTools(c, f, card, full)
			return
		}
		if room >= 280 {
			switch {
			case card.Devices.Files != "":
				kit.RenderSessionDevices(c, s.tx, kit.SessionDevicesOpts{
					Devices: card.Devices, Dark: s.dark, FontSize: kit.FontMicro, Color: s.tones.Tertiary, NameMaxWidth: 84,
				}).Shrink(0)
			case card.Engine != "":
				ui.Text(c, card.Engine).Shrink(0).FontSize(kit.FontMicro).TextColor(s.tones.Tertiary).SingleLine()
			}
		}
		state, fg := card.Elapsed, s.tones.Secondary
		if loud || state == "" {
			state = card.StatusLabel
		}
		if loud {
			fg = color
		} else if card.BackgroundLabel != "" && room >= 420 {
			state = card.BackgroundLabel + " · " + state
		}
		ui.Row(c).Gap(5).Shrink(0).AlignItems(ui.Center).Label(card.StatusLabel).Tooltip(card.StatusLabel).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(color)
			ui.Text(c, state).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(fg).SingleLine()
		})
	})
}

func (ctrl *Controller) renderTileTools(c *ui.Context, f *overviewFrame, card SessionCard, full bool) {
	s := f.style
	tool := func(key, label string, icon kit.IconRef, act func()) {
		b := ui.ButtonBase(c.Key(key+card.ID)).Size(22, 22).Radius(6).Center().Shrink(0).Label(label).Tooltip(label)
		if b.Pressed() {
			b.Background(s.p.Pressed)
		} else if b.Hovered() {
			b.Background(s.p.Hover)
		}
		b.OnClick(act)
		b.Children(func() { icon.StandardView(c, s.tones.Secondary) })
	}
	if full {
		tool("session-overview-zoom-", s.tx.OverviewCardUnzoom(), kit.UnzoomIcon, func() { ctrl.ToggleMaximize(card.ID) })
		return
	}
	tool("session-overview-zoom-", s.tx.OverviewCardZoom(), kit.ZoomIcon, func() { ctrl.ToggleMaximize(card.ID) })
	tool("session-overview-dismiss-", s.tx.OverviewCardDismiss(), kit.CloseIcon, func() { ctrl.TakeOff(card.ID) })
}

func (ctrl *Controller) hasReply(args RenderArgs, card SessionCard) bool {
	return card.StatusKind == StatusWaiting || (card.CanQuickSend && args.OnQuickSend != nil)
}

// renderReply is the last line of a tile: a message box, or the question the
// session waits with.
func (ctrl *Controller) renderReply(c *ui.Context, f *overviewFrame, card SessionCard, color ui.Color) {
	ui.Row(c.Key("session-overview-footer-"+card.ID)).
		FillWidth().Height(wallReplyH).Shrink(0).Padding(2, 8, 8, 8).AlignItems(ui.Center).Children(func() {
		if card.StatusKind == StatusWaiting && ctrl.ComposingID != card.ID {
			ctrl.renderAsk(c, f, card, color)
			return
		}
		ctrl.renderMessageBox(c, f, card)
	})
}

func (ctrl *Controller) renderAsk(c *ui.Context, f *overviewFrame, card SessionCard, color ui.Color) {
	args, s := f.args, f.style
	button := func(label string, strong bool, act func()) {
		b := ui.ButtonBase(c.Key("session-overview-ask-"+label+card.ID)).Height(22).Padding(0, 9).Radius(6).Center().Shrink(0).
			Label(label + ": " + card.Title)
		fg := s.p.Text
		if strong {
			b.Background(color)
			fg = ui.RGB(255, 255, 255)
		} else {
			b.Background(s.p.SurfaceRaised).Border(0.5, s.p.BorderStrong)
		}
		if b.Pressed() || b.Hovered() {
			b.Opacity(0.86)
		}
		b.OnClick(act)
		b.Children(func() {
			ui.Text(c, label).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
		})
	}
	ui.Row(c).FillWidth().Height(28).Radius(8).Padding(0, 3, 0, 10).Gap(6).AlignItems(ui.Center).
		Background(color.Alpha(0.12)).Children(func() {
		ask := card.Ask
		if ask == "" {
			ask = card.StatusLabel
		}
		ui.Text(c, ask).Grow(1).Shrink(1).MinWidth(0).
			FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(s.p.Text).SingleLine().Tooltip(ask)
		if card.AskID != "" && args.OnAnswer != nil {
			button(s.tx.AgentReqDecline(), false, func() { args.OnAnswer(card.ID, card.AskID, false) })
			button(s.tx.AgentReqAllowOnce(), true, func() { args.OnAnswer(card.ID, card.AskID, true) })
			return
		}
		button(s.tx.OverviewOpenAction(), true, func() {
			if args.OnSelect != nil {
				args.OnSelect(card.ID)
			}
		})
	})
}

func (ctrl *Controller) renderMessageBox(c *ui.Context, f *overviewFrame, card SessionCard) {
	args, s := f.args, f.style
	draft := ctrl.draft(card.ID)
	writing := ctrl.ComposingID == card.ID
	box := ui.Row(c.Key("session-overview-reply-"+card.ID)).
		FillWidth().Height(28).Radius(8).Padding(0, 4, 0, 10).Gap(6).AlignItems(ui.Center).
		Background(s.p.Text.Alpha(0.04))
	if writing {
		box.Background(s.p.SurfaceRaised).Border(1, s.p.Accent.Alpha(0.6))
	} else if box.Hovered() {
		box.Background(s.p.Text.Alpha(0.07))
	}
	if !writing {
		box.Children(func() {
			open := ui.ButtonBase(c.Key("session-overview-compose-" + card.ID)).
				Grow(1).Height(28).MinWidth(0).AlignItems(ui.Center).Cursor(ui.CursorText).
				Label(s.tx.OverviewQuickSend() + ": " + card.Title)
			open.OnClick(func() { ctrl.StartComposing(card.ID) })
			open.Children(func() {
				text, fg := s.tx.OverviewQuickSendPlaceholder(), s.tones.Tertiary
				if *draft != "" {
					text, fg = *draft, s.p.Text
				}
				ui.Text(c, text).Grow(1).MinWidth(0).FontSize(kit.FontLabel).TextColor(fg).SingleLine()
			})
		})
		return
	}
	send := func() {
		text := strings.TrimSpace(*draft)
		ctrl.StopComposing()
		if text == "" {
			return
		}
		*draft = ""
		args.OnQuickSend(card.ID, text)
	}
	box.Children(func() {
		in := ui.TextInputBase(c.Key("session-overview-input-"+card.ID), draft).
			Grow(1).MinWidth(0).FontSize(kit.FontLabel).TextColor(s.p.Text).
			Placeholder(s.tx.OverviewQuickSendPlaceholder()).PlaceholderColor(s.tones.Tertiary).
			Label(s.tx.OverviewQuickSendPlaceholder())
		if focused := ui.Local(in, "session-overview-focused", func() bool { return false }); !*focused {
			*focused = true
			in.Focus()
		}
		in.OnSubmit(send)
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape {
				return false
			}
			ctrl.StopComposing()
			return true
		})
		b := ui.ButtonBase(c.Key("session-overview-send-"+card.ID)).Size(20, 20).Radius(6).Center().Shrink(0).
			Background(s.p.Accent).Label(s.tx.OverviewQuickSendAction()).Tooltip(s.tx.OverviewQuickSendAction())
		if strings.TrimSpace(*draft) == "" {
			b.Opacity(0.4)
		}
		b.OnClick(send)
		b.Children(func() { kit.AgentSendIcon.DrawView(c, 11, ui.RGB(255, 255, 255), 0, true) })
	})
}

func renderQuietTranscript(c *ui.Context, tones kit.AgentTones, label string) {
	ui.Column(c).Fill().Center().Children(func() {
		ui.Text(c, label).FontSize(kit.FontMicro).TextColor(tones.Tertiary).SingleLine()
	})
}

func overviewStatusColor(kind StatusKind, colors kit.SidebarSessionColors, p kit.Palette) ui.Color {
	switch kind {
	case StatusBackground, StatusInterrupted:
		return colors.Pending
	case StatusWaiting:
		return colors.AwaitingInput
	case StatusStalled, StatusFailed:
		return colors.Failed
	case StatusIdle:
		return p.Tertiary
	default:
		return colors.Running
	}
}
