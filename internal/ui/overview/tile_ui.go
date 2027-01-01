package overview

import (
	"cmp"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// wallSpring moves the tiles: quick, and with hardly any swing.
var wallSpring = ui.Animation{Spring: ui.SpringOptions{Duration: 340 * time.Millisecond, Bounce: 0.08}}

func (ctrl *Controller) renderTile(f *overviewFrame, id string, card func() SessionCard) {
	args, st := f.args, f.style
	full := func() bool { return ctrl.MaximizedID == id }
	held := func() bool { return ctrl.tile.moved && ctrl.tile.id == id }
	to := func() wallRect {
		if full() {
			return wallRect{0, 0, f.w, f.h}
		}
		return f.rects[id]
	}
	at := live.Of(func() wallRect {
		at := to()
		if held() {
			at.X, at.Y = ctrl.tile.x-min(ctrl.tile.grabX, at.W-24), ctrl.tile.y-ctrl.tile.grabY
		}
		return at
	})
	first := live.Read(at)
	x, y := ui.NewAnimated(first.X, wallSpring), ui.NewAnimated(first.Y, wallSpring)
	w, h := ui.NewAnimated(first.W, wallSpring), ui.NewAnimated(first.H, wallSpring)
	ui.Watch(at, func(r, _ wallRect) {
		move := func(v *ui.Animated, to float32, still bool) {
			if still {
				v.Jump(to)
			} else {
				v.Animate(to, wallSpring)
			}
		}
		move(x, r.X, f.still || held())
		move(y, r.Y, f.still || held())
		move(w, r.W, f.still)
		move(h, r.H, f.still)
	})
	now := func() wallRect { return wallRect{x.Get(), y.Get(), w.Get(), h.Get()} }
	ui.Watch(live.Of(func() bool {
		r := now()
		return full() && r.X < 0.5 && r.Y < 0.5 && r.W > f.w-0.5 && r.H > f.h-0.5
	}), func(covers, did bool) {
		if covers || did {
			ctrl.wall.covered = covers
			live.Changed()
		}
	})
	lift := kit.Moving(func() float32 { return kit.BoolToFloat(held()) }, ui.Animation{Duration: 160 * time.Millisecond, Ease: kit.MotionEaseOut}, args.MotionDisabled())

	tile := ui.Box().Key("session-overview-tile-"+id).Style(s.Position(s.Absolute), s.Overflow(s.Clip), s.Background(st.p.Canvas),
		s.When(live.Of(func() bool { return ctrl.top() == id }), s.ZIndex(topTile)),
		s.Dynamic(func() s.Attr { return now().place() }),
		s.Dynamic(func() s.Attr {
			up := lift.Get()
			if up <= 0.01 {
				return s.Of()
			}
			return s.Of(s.Radius(10*up), s.Shadow(s.BoxShadow{Y: 18 * up, Blur: 44 * up, Color: st.shadow(0.24*up, 0.6*up)}))
		}))

	reply := live.Of(func() bool { return ctrl.hasReply(args, card()) })
	tile.Children(func() {
		// The chat is laid out once for the room it is going to have, not again
		// for every step on the way there.
		ui.Column().Style(live.Style(func() s.Attr { return s.Of(s.Width(to().W), s.Height(to().H)) }), s.NoShrink(true)).Children(func() {
			live.From(card, func(card SessionCard) { ctrl.renderTileHeader(f, card, func() float32 { return to().W }, full) })
			body := ui.ButtonBase().Key("session-overview-card-"+id).
				Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.MinWidth(0), s.Padding(0), s.Overflow(s.Clip)).
				Label(live.Of(func() string { return card().Title }))
			body.OnClick(func() {
				if args.OnSelect != nil {
					args.OnSelect(id)
				}
			})
			body.Children(func() {
				ui.Box().Key("session-overview-transcript-body-"+id).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
					live.Show(func() bool { return args.RenderTranscript != nil && !card().Quiet }, func() {
						args.RenderTranscript(id, func() float32 { return to().W }, func() float32 {
							room := to().H - wallHeaderH
							if reply() {
								room -= wallReplyH
							}
							return max(0, room)
						})
					}, func() { renderQuietTranscript(st.tones, st.tx.OverviewNoActivity()) })
				})
			})
			live.Show(reply, func() { ctrl.renderReply(f, id, card) })
		})
		live.Show(func() bool { return card().Active && !full() }, func() {
			ui.Box().Key("session-overview-active-"+id).Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(2), s.Background(st.p.Accent)).IgnoreInput(true)
		})
	})
}

// renderTileHeader is the one line that says which session this is and how it
// is doing. It is also the handle of the tile.
func (ctrl *Controller) renderTileHeader(f *overviewFrame, card SessionCard, width func() float32, full func() bool) {
	st := f.style
	left, right := live.Two(func() (float32, float32) {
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
		return left, right
	})
	room := live.Of(func() float32 { return width() - left() - right() })
	loud, color := wantsUser(card), overviewStatusColor(card.StatusKind, st.colors, st.p)

	hdr := ui.Row().Key("session-overview-card-hdr-"+card.ID).
		Style(s.Width(s.Fill), s.Height(wallHeaderH), s.NoShrink(true), live.Style(func() s.Attr { return s.Padding(0, right(), 0, left()) }), s.Gap(7), s.Align(s.Center), s.MinWidth(0), s.Background(st.p.SurfaceSubtle)).
		DragAxis().OnPointer(func(ev ui.PointerEvent) { ctrl.holdTile(f, card.ID, ev) })
	if loud {
		hdr.Style(s.Background(st.p.SurfaceSubtle.Mix(color, 0.14)))
	}
	hdrOver := kit.Over(hdr)

	hdr.Children(func() {
		live.Show(func() bool { return card.ID == f.first && f.left > 0 }, func() {
			ui.Box().Key("session-overview-window-grip").Style(s.Position(s.Absolute), s.Top(0), s.Left(0), live.Style(func() s.Attr { return s.Width(f.left) }), s.Height(wallHeaderH)).DragWindow()
		})
		kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: st.dark, P: st.p, Name: card.Project, Size: 18, Radius: 5})
		if card.HasUnread {
			kit.RenderStatusDot(6, st.colors.Completed).Key("session-overview-unread-" + card.ID).Label(st.tx.OverviewUnread())
		}
		ui.Text(card.Title).
			Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(st.p.Text), s.SingleLine(true)).TruncateMiddle()
		live.Show(func() bool { return hdrOver() && ctrl.tile.id == "" && !ctrl.Panel }, func() {
			live.From(full, func(full bool) { ctrl.renderTileTools(f, card, full) })
		}, func() {
			if live.Read(func() bool { return room() >= 280 }) {
				switch {
				case card.Devices.Files != "":
					kit.RenderSessionDevices(st.tx, kit.SessionDevicesOpts{
						Devices: card.Devices, Dark: st.dark, FontSize: kit.FontMicro, Color: st.tones.Tertiary, NameMaxWidth: 84,
					}).Style(s.NoShrink(true))
				case card.Engine != "":
					ui.Text(card.Engine).Style(s.NoShrink(true), s.FontSize(kit.FontMicro), s.TextColor(st.tones.Tertiary), s.SingleLine(true))
				}
			}
			state, fg := live.Two(func() (string, s.Color) {
				state, fg := card.Elapsed, st.tones.Secondary
				if loud || state == "" {
					state = card.StatusLabel
				}
				if loud {
					fg = color
				} else if card.BackgroundLabel != "" && room() >= 420 {
					state = card.BackgroundLabel + " · " + state
				}
				return state, fg
			})
			ui.Row().Style(s.Gap(5), s.NoShrink(true), s.Align(s.Center)).Label(card.StatusLabel).Tooltip(card.StatusLabel).Children(func() {
				kit.RenderStatusDot(6, color)
				ui.Text(state).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true))
			})
		})
	})
}

func (ctrl *Controller) renderTileTools(f *overviewFrame, card SessionCard, full bool) {
	st := f.style
	tool := func(key, label string, icon kit.IconRef, act func()) {
		b := ui.ButtonBase().Key(key+card.ID).Style(s.Width(22), s.Height(22), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(label).Tooltip(label)
		b.Style(kit.Hovered(s.Background(st.p.Hover)))
		b.Style(s.Pressed(s.Background(st.p.Pressed)))
		b.OnClick(act)
		b.Children(func() { icon.StandardView(st.tones.Secondary) })
	}
	if full {
		tool("session-overview-zoom-", st.tx.OverviewCardUnzoom(), kit.UnzoomIcon, func() { ctrl.ToggleMaximize(card.ID) })
		return
	}
	tool("session-overview-zoom-", st.tx.OverviewCardZoom(), kit.ZoomIcon, func() { ctrl.ToggleMaximize(card.ID) })
	tool("session-overview-dismiss-", st.tx.OverviewCardDismiss(), kit.CloseIcon, func() { ctrl.TakeOff(card.ID) })
}

func (ctrl *Controller) hasReply(args RenderArgs, card SessionCard) bool {
	return card.StatusKind == StatusWaiting || (card.CanQuickSend && args.OnQuickSend != nil)
}

// renderReply is the last line of a tile: a message box, or the question the
// session waits with.
func (ctrl *Controller) renderReply(f *overviewFrame, id string, card func() SessionCard) {
	ui.Row().Key("session-overview-footer-"+id).
		Style(s.Width(s.Fill), s.Height(wallReplyH), s.NoShrink(true), s.Padding(2, 8, 8, 8), s.Align(s.Center)).Children(func() {
		live.Show(func() bool { return card().StatusKind == StatusWaiting && ctrl.ComposingID != id }, func() {
			live.From(card, func(card SessionCard) {
				ctrl.renderAsk(f, card, overviewStatusColor(card.StatusKind, f.style.colors, f.style.p))
			})
		}, func() {
			live.From(func() string { return card().Title }, func(title string) { ctrl.renderMessageBox(f, id, title) })
		})
	})
}

func (ctrl *Controller) renderAsk(f *overviewFrame, card SessionCard, color s.Color) {
	args, st := f.args, f.style
	button := func(label string, strong bool, act func()) {
		b := ui.ButtonBase().Key("session-overview-ask-"+label+card.ID).Style(s.Height(22), s.Padding(0, 9), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
			Label(label + ": " + card.Title)
		fg := st.p.Text
		if strong {
			b.Style(s.Background(color))
			fg = s.RGB(255, 255, 255)
		} else {
			b.Style(s.Background(st.p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(st.p.BorderStrong))
		}
		b.Style(kit.Hovered(s.Opacity(0.86)), s.Pressed(s.Opacity(0.86)))
		b.OnClick(act)
		b.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(fg), s.SingleLine(true))
		})
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Radius(8), s.Padding(0, 3, 0, 10), s.Gap(6), s.Align(s.Center), s.Background(color.Alpha(0.12))).Children(func() {
		ask := card.Ask
		if ask == "" {
			ask = card.StatusLabel
		}
		ui.Text(ask).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(st.p.Text), s.SingleLine(true)).Tooltip(ask)
		if card.AskID != "" && args.OnAnswer != nil {
			button(st.tx.AgentReqDecline(), false, func() { args.OnAnswer(cmp.Or(card.AskedBy, card.ID), card.AskID, false) })
			button(st.tx.AgentReqAllowOnce(), true, func() { args.OnAnswer(cmp.Or(card.AskedBy, card.ID), card.AskID, true) })
			return
		}
		button(st.tx.OverviewOpenAction(), true, func() {
			if args.OnSelect != nil {
				args.OnSelect(card.ID)
			}
		})
	})
}

func (ctrl *Controller) renderMessageBox(f *overviewFrame, id, title string) {
	args, st := f.args, f.style
	draft := ctrl.draft(id)
	writing := live.Of(func() bool { return ctrl.ComposingID == id })
	blank := live.Of(func() bool { return strings.TrimSpace(*draft) == "" })
	box := ui.Row().Key("session-overview-reply-"+id).
		Style(s.Width(s.Fill), s.Height(28), s.Radius(8), s.Padding(0, 4, 0, 10), s.Gap(6), s.Align(s.Center), s.Background(st.p.Text.Alpha(0.04)), kit.Hovered(s.Background(st.p.Text.Alpha(0.07))))
	lit := s.Background(st.p.SurfaceRaised)
	box.Style(s.When(writing, lit, kit.Hovered(lit), s.BorderWidth(1), s.BorderColor(st.p.Accent.Alpha(0.6))))
	box.Children(func() {
		live.Show(writing, func() {
			send := func() {
				text := strings.TrimSpace(*draft)
				ctrl.StopComposing()
				if text == "" {
					return
				}
				*draft = ""
				args.OnQuickSend(id, text)
			}
			in := ui.TextInputBase(live.Field(func() *string { return draft })).Placeholder(st.tx.OverviewQuickSendPlaceholder()).OnSubmit(send)
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEscape {
					return false
				}
				ctrl.StopComposing()
				return true
			})
			in.Key("session-overview-input-"+id).Label(st.tx.OverviewQuickSendPlaceholder()).
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.TextColor(st.p.Text), s.PlaceholderColor(st.tones.Tertiary)).Focus()
			b := ui.ButtonBase().Key("session-overview-send-"+id).Label(st.tx.OverviewQuickSendAction()).Tooltip(st.tx.OverviewQuickSendAction()).
				Style(s.Width(20), s.Height(20), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(st.p.Accent), s.When(blank, s.Opacity(0.4)))
			b.OnClick(send)
			b.Children(func() { kit.AgentSendIcon.DrawView(11, s.RGB(255, 255, 255), 0, true) })
		}, func() {
			open := ui.ButtonBase().Key("session-overview-compose-"+id).
				Style(s.Grow(1), s.Height(28), s.MinWidth(0), s.Align(s.Center), s.Cursor(s.CursorText)).
				Label(st.tx.OverviewQuickSend() + ": " + title)
			open.OnClick(func() { ctrl.StartComposing(id) })
			open.Children(func() {
				ui.Text(live.Of(func() string { return cmp.Or(*draft, st.tx.OverviewQuickSendPlaceholder()) })).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.SingleLine(true), live.Style(func() s.Attr {
						if *draft == "" {
							return s.TextColor(st.tones.Tertiary)
						}
						return s.TextColor(st.p.Text)
					}))
			})
		})
	})
}

func renderQuietTranscript(tones kit.AgentTones, label string) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontMicro), s.TextColor(tones.Tertiary), s.SingleLine(true))
	})
}

func overviewStatusColor(kind StatusKind, colors kit.SidebarSessionColors, p kit.Palette) s.Color {
	switch kind {
	case StatusBackground, StatusInterrupted:
		return p.Muted
	case StatusWaiting:
		return colors.Pending
	case StatusStalled, StatusFailed:
		return colors.Failed
	case StatusIdle:
		return p.Tertiary
	default:
		return colors.Running
	}
}
