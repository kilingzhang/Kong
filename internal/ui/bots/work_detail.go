package bots

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderWorkDetail shows one work session inside the sidebar: a bar with the
// way back, how the session stands and what can be done with it, its live
// transcript, and a field to message it without moving it.
func (ctl *Controller) renderWorkDetail(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, w WorkSession) {
	ui.Column(c.Key("bot-work-detail")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ctl.renderWorkDetailBar(c, p, tx, e, st, w)
		ctl.renderWorkTranscript(c, p, tx, w)
		ctl.renderWorkComposer(c, p, tx, e, st, w)
	})
}

func (ctl *Controller) renderWorkDetailBar(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, w WorkSession) {
	side := ctl.host.TouchControlSize(c, 30)
	title := workSessionTitle(tx, w)
	titleFont, noteFont := kit.FontBody, kit.FontCaption
	if kit.IsPhoneWorkspace(c) {
		titleFont, noteFont = kit.FontHeading, kit.FontLabel
	}
	// The close button of the profile lies over the end of the bar.
	ui.Row(c.Key("bot-work-detail-bar")).FillWidth().Height(ctl.barHeight(c)).Shrink(0).Padding(0, side+pageEdge+2, 0, pageEdge).AlignItems(ui.Center).Gap(2).Children(func() {
		ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(1).Background(p.Border)
		ctl.quietButton(c, p, "bot-work-back", tx.BotsWorkBackToSessions(), kit.BackIcon).OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.closeWorkDetail(st)
		})
		ui.Column(c.Key("what")).Grow(1).MinWidth(0).Gap(1).Padding(0, 6, 0, 2).Children(func() {
			ui.Text(c, title).FontSize(titleFont).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Tooltip(title)
			status, tone := workSessionStatus(tx, p, w)
			notes := []workNote{{status, tone}}
			for _, n := range workNotes(tx, p, w) {
				if n.text != status {
					notes = append(notes, n)
				}
			}
			renderWorkNotes(c, p, notes, noteFont)
		})
		sid := w.ID
		ctl.quietButton(c, p, "bot-work-wide", tx.BotsWorkOpenWide(), kit.ExternalOpenIcon).OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.closeWorkDetail(st)
			ctl.host.OpenWorkSession(sid)
		})
		if w.CanMoveToSessions {
			label, icon := workMove(tx, w)
			ctl.quietButton(c, p, "bot-work-move", label, icon).OnClick(func() {
				ctl.host.TouchHapticSelection(c)
				ctl.moveWork(tx, e, w)
			})
		}
	})
}

func (ctl *Controller) renderWorkTranscript(c *ui.Context, p kit.Palette, tx locales.Messages, w WorkSession) {
	box := ui.Box(c.Key("bot-work-transcript-" + w.ID)).Grow(1).FillWidth().MinHeight(0).Clip()
	r := box.LayoutBounds()
	box.Children(func() {
		if r.W <= 1 || r.H <= 1 {
			c.AnimationFrame()
			return
		}
		if !ctl.host.RenderWorkSessionTranscript(c, p, w.ID, r.W, r.H) {
			ui.Text(c, tx.BotsWorkGone()).FontSize(kit.FontBody).TextColor(p.Muted).TextAlign(ui.Center).FillWidth().Margin(24, 0, 0, 0)
		}
	})
}

func (ctl *Controller) renderWorkComposer(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, w WorkSession) {
	_, _, bottom, _ := c.SafeArea()
	send := func() {
		text := strings.TrimSpace(st.workDraft)
		if text == "" || e.Offline {
			return
		}
		ctl.host.TouchHapticSelection(c)
		st.workDraft = ""
		st.workInput = ui.Handle{}
		ctl.host.SendWorkSessionMessage(w.ID, text)
		c.Invalidate()
	}
	// It is the pill of the Bot's own chat, with one round button at its end:
	// Stop while the session works and nothing is written, and Send otherwise.
	height, font := float32(40), kit.FontBody
	if kit.UsesTouchControls(c) || kit.IsPhoneWorkspace(c) {
		height, font = 46, kit.FontHeading
	}
	writes := strings.TrimSpace(st.workDraft) != ""
	ui.Column(c.Key("bot-work-composer")).FillWidth().Shrink(0).Padding(8, pageEdge, max(pageEdge, bottom+8), pageEdge).Children(func() {
		field := ui.Row(c.Key("bot-work-say-box")).FillWidth().MinWidth(0).Height(height).Radius(height/2).Padding(0, 5, 0, 15).Gap(8).AlignItems(ui.Center).Background(p.SurfaceRaised)
		if st.workInput.Focused(c) {
			field.Border(1, p.Accent.Alpha(.6))
		} else {
			field.Border(1, p.Border)
		}
		field.Children(func() {
			in := ui.TextInputBase(c.Key("bot-work-say-"+w.ID), &st.workDraft).Bind(&st.workInput).Grow(1).FillHeight().MinWidth(0).FontSize(font).
				TextColor(p.Text).PlaceholderColor(p.Tertiary).Placeholder(tx.BotsWorkSayPlaceholder()).Label(tx.BotsWorkSayPlaceholder())
			in.Disabled(e.Offline)
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape && st.workDraft != "" {
					st.workDraft = ""
					c.Invalidate()
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					send()
					return true
				}
				return false
			})
			if w.Running && !writes {
				ctl.roundButton(c, p, "bot-work-stop", tx.BotsWorkStop(), kit.AgentStopIcon, height-10, false).OnClick(func() {
					ctl.host.TouchHapticSelection(c)
					ctl.stopWork(tx, e, w)
				})
				return
			}
			ctl.roundButton(c, p, "bot-work-send", tx.AgentSend(), kit.AgentSendIcon, height-10, writes).Disabled(e.Offline || !writes).OnClick(send)
		})
	})
}

// roundButton is the button at the end of a message field, in the accent while
// there is something to send.
func (ctl *Controller) roundButton(c *ui.Context, p kit.Palette, key, label string, icon kit.IconRef, side float32, ready bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Size(side, side).Radius(side / 2).Center().Shrink(0).KeepFocus().Label(label).Tooltip(label)
	fill, tone := p.Text.Alpha(.09), p.Text
	if ready {
		fill, tone = p.Accent, p.AccentOnSolid
	}
	switch {
	case b.Pressed():
		fill = fill.Mix(p.Text, .16)
	case kit.TouchHover(c, b):
		fill = fill.Mix(p.Text, .08)
	}
	b.Background(fill)
	kit.ApplyHoverColorTransition(c, b)
	kit.ApplyTouchPressScale(c, b, .94, kit.MotionDisabled(ctl.host.Motion(), c))
	b.Children(func() { icon.StandardView(c, tone) })
	return b
}
