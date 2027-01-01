package bots

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// renderWorkDetail shows one work session inside the sidebar: a bar with the
// way back, how the session stands and what can be done with it, its live
// transcript, and a field to message it without moving it.
func (v *profile) renderWorkDetail(id string) {
	last := WorkSession{ID: id}
	now := func() WorkSession {
		e := v.bot()
		if w, ok := findWorkSession(v.ctl.host.BotWorkSessions(e.ServerID, e.ID), id); ok {
			last = w
		}
		return last
	}
	ui.Column().Key("bot-work-detail").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		live.From(now, v.renderWorkDetailBar)
		v.renderWorkTranscript(id)
		v.renderWorkComposer(id, now)
	})
}

func (v *profile) renderWorkDetailBar(w WorkSession) {
	ctl, p, tx := v.ctl, v.p, v.tx
	title := workSessionTitle(tx, w)
	titleFont, noteFont := kit.FontBody, kit.FontCaption
	if v.phone {
		titleFont, noteFont = kit.FontHeading, kit.FontLabel
	}
	// The close button of the profile lies over the end of the bar.
	ui.Row().Key("bot-work-detail-bar").Style(s.Width(s.Fill), s.Height(barHeight()), s.NoShrink(true), s.Padding(0, kit.WorkspaceControlSize(30)+pageEdge+2, 0, pageEdge), s.Align(s.Center), s.Gap(2)).Children(func() {
		barLine(p)
		press(quietButton(p, "bot-work-back", tx.BotsWorkBackToSessions(), kit.BackIcon), func() { ctl.closeWorkDetail(v.st) })
		ui.Column().Key("what").Style(s.Grow(1), s.MinWidth(0), s.Gap(1), s.Padding(0, 6, 0, 2)).Children(func() {
			ui.Text(title).Style(s.FontSize(titleFont), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…")).Tooltip(title)
			status, tone := workSessionStatus(tx, p, w)
			notes := []workNote{{status, tone}}
			for _, n := range workNotes(tx, p, w) {
				if n.text != status {
					notes = append(notes, n)
				}
			}
			renderWorkNotes(p, notes, noteFont)
		})
		press(quietButton(p, "bot-work-wide", tx.BotsWorkOpenWide(), kit.ExternalOpenIcon), func() {
			ctl.closeWorkDetail(v.st)
			ctl.host.OpenWorkSession(w.ID)
		})
		if w.MayShowInList {
			label, icon := workMove(tx, w)
			press(quietButton(p, "bot-work-move", label, icon), func() { ctl.moveWork(tx, v.bot(), w) })
		}
	})
}

func (v *profile) renderWorkTranscript(id string) {
	box := ui.Box().Key("bot-work-transcript-"+id).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip))
	size := box.Size()
	box.Children(func() {
		live.Show(func() bool { return v.ctl.host.HasWorkSession(id) }, func() {
			ui.Show(func() bool { return size.Get().Width > 1 && size.Get().Height > 1 }, func() {
				v.ctl.host.RenderWorkSessionTranscript(v.p, id, func() float32 { return size.Get().Width }, func() float32 { return size.Get().Height })
			})
		}, func() {
			ui.Text(v.tx.BotsWorkGone()).Style(s.FontSize(kit.FontBody), s.TextColor(v.p.Muted), s.TextAlign(s.Center), s.Width(s.Fill), s.Margin(24, 0, 0, 0))
		})
	})
}

func (v *profile) renderWorkComposer(id string, now func() WorkSession) {
	c, ctl, p, tx, st := ui.Current(), v.ctl, v.p, v.tx, v.st
	draft := live.Field(func() *string { return &st.workDraft })
	send := func() {
		text := strings.TrimSpace(draft.Peek())
		if text == "" || v.away() {
			return
		}
		kit.PlayTouchHapticSelection()
		draft.Set("")
		ctl.host.SendWorkSessionMessage(id, text)
	}
	// It is the pill of the Bot's own chat, with one round button at its end:
	// Stop while the session works and nothing is written, and Send otherwise.
	height, font := float32(40), kit.FontBody
	if kit.UsesTouchControls() || v.phone {
		height, font = 46, kit.FontHeading
	}
	pad := s.Dynamic(func() s.Attr { return s.Padding(8, pageEdge, max(pageEdge, c.SafeArea().Get().Bottom+8), pageEdge) })
	ui.Column().Key("bot-work-composer").Style(s.Width(s.Fill), s.NoShrink(true), pad).Children(func() {
		field := ui.Row().Key("bot-work-say-box").Style(s.Width(s.Fill), s.MinWidth(0), s.Height(height), s.Radius(height/2), s.Padding(0, 5, 0, 15), s.Gap(8), s.Align(s.Center),
			s.Background(p.SurfaceRaised), s.BorderWidth(1), s.BorderColor(p.Border))
		field.Children(func() {
			in := ui.TextInputBase(draft).Placeholder(tx.BotsWorkSayPlaceholder()).OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape && draft.Peek() != "" {
					draft.Set("")
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					send()
					return true
				}
				return false
			})
			in.Key("bot-work-say-"+id).Label(tx.BotsWorkSayPlaceholder()).Disabled(live.Of(v.away)).
				Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.FontSize(font), s.TextColor(p.Text), s.PlaceholderColor(p.Tertiary))
			field.Style(s.When(in.Focused, s.BorderColor(p.Accent.Alpha(.6))))
			type end struct{ stop, writes bool }
			live.From(func() end {
				writes := strings.TrimSpace(draft.Get()) != ""
				return end{now().Running && !writes, writes}
			}, func(at end) {
				if at.stop {
					press(roundButton(p, "bot-work-stop", tx.BotsWorkStop(), kit.AgentStopIcon, height-10, false), func() { ctl.stopWork(tx, v.bot(), now()) })
					return
				}
				roundButton(p, "bot-work-send", tx.AgentSend(), kit.AgentSendIcon, height-10, at.writes).Disabled(live.Of(func() bool { return v.away() || !at.writes })).OnClick(send)
			})
		})
	})
}

// roundButton is the button at the end of a message field, in the accent while
// there is something to send.
func roundButton(p kit.Palette, key, label string, icon kit.IconRef, side float32, ready bool) ui.Element {
	fill, tone := p.Text.Alpha(.09), p.Text
	if ready {
		fill, tone = p.Accent, p.AccentOnSolid
	}
	b := ui.ButtonBase().Key(key).KeepFocus().Label(label).Tooltip(label).
		Style(s.Width(side), s.Height(side), s.Radius(side/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(fill))
	fills(b, fill.Mix(p.Text, .08), fill.Mix(p.Text, .16))
	kit.ApplyHoverColorTransition(b)
	kit.ApplyTouchPressScale(b, .94, false)
	return b.Children(func() { icon.StandardView(tone) })
}
