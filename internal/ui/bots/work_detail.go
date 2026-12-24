package bots

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderWorkDetail shows one work session inside the sidebar: a bar back to
// the sessions list, the session's status and actions, its live transcript,
// and a field to message it without moving it.
func (ctl *Controller) renderWorkDetail(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, w WorkSession) {
	ui.Column(c.Key("bot-work-detail")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ctl.renderWorkDetailBar(c, p, tx, st, w)
		ctl.renderWorkDetailMeta(c, p, tx, e, w)
		ctl.renderWorkTranscript(c, p, tx, w)
		ctl.renderWorkComposer(c, p, tx, e, st, w)
	})
}

func (ctl *Controller) renderWorkDetailBar(c *ui.Context, p kit.Palette, tx locales.Messages, st *pageState, w WorkSession) {
	side := ctl.host.TouchControlSize(c, 30)
	title := workSessionTitle(tx, w)
	titleFont, actionFont := kit.FontBody, kit.FontLabel
	if kit.IsPhoneWorkspace(c) {
		titleFont, actionFont = kit.FontHeading, kit.FontBody
	}
	ui.Row(c.Key("bot-work-detail-bar")).FillWidth().Height(side+18).Shrink(0).Padding(8, side+14, 8, 10).AlignItems(ui.Center).Gap(4).Children(func() {
		ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(1).Background(p.Border)
		back := ui.ButtonBase(c.Key("bot-work-back")).Row().Height(ctl.host.TouchControlSize(c, 28)).AlignItems(ui.Center).Gap(2).
			Padding(0, 7, 0, 5).Radius(8).Shrink(0).Label(tx.BotsWorkBackToSessions()).Tooltip(tx.BotsWorkBackToSessions())
		tone := p.Muted
		if back.Pressed() {
			back.Background(p.Pressed)
			tone = p.Text
		} else if kit.TouchHover(c, back) {
			back.Background(p.Hover)
			tone = p.Text
		}
		kit.ApplyHoverColorTransition(c, back)
		back.Children(func() {
			kit.BackIcon.DrawView(c, 13, tone, 0, true).Shrink(0)
			ui.Text(c, tx.BotsSessionsBack()).FontSize(kit.FontBody).TextColor(tone).SingleLine()
		})
		back.OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.closeWorkDetail(st)
			c.Invalidate()
		})
		ui.Text(c, title).FontSize(titleFont).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Padding(0, 2).Tooltip(title)
		open := ui.ButtonBase(c.Key("bot-work-open-wide")).Height(ctl.host.TouchControlSize(c, 26)).Padding(0, 8).Radius(7).Center().Shrink(0).
			Background(p.Text.Alpha(.05)).Border(1, p.Border).Label(tx.BotsWorkOpenWide()).Tooltip(tx.BotsWorkOpenWide())
		switch {
		case open.Pressed():
			open.Background(p.Pressed)
		case kit.TouchHover(c, open):
			open.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, open)
		open.Children(func() {
			ui.Text(c, tx.BotsWorkOpenWide()).FontSize(actionFont).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
		})
		sid := w.ID
		open.OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.closeWorkDetail(st)
			ctl.host.OpenWorkSession(sid)
		})
	})
}

func (ctl *Controller) renderWorkDetailMeta(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, w WorkSession) {
	status, tone := workSessionStatus(tx, p, w)
	sub := status
	if w.ProjectName != "" {
		sub = w.ProjectName + " · " + status
	}
	ui.Column(c.Key("bot-work-meta-wrap")).FillWidth().Padding(8, 12, 0, 12).Children(func() {
		quietCard(c, "bot-work-meta").Gap(8).Padding(9, 10).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(14, 14).Center().Shrink(0).Children(func() {
					if w.Running {
						kit.RenderPixelOrbitSpinner(c, 11, c.Theme().Dark, kit.SidebarStatusSpritePalette(tone), kit.MotionDisabled(ctl.host.Motion(), c))
					} else {
						ui.Box(c).Size(7, 7).Radius(3.5).Background(tone)
					}
				})
				ui.Text(c, sub).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if w.ShowInSessions {
					workTag(c, p, tx.BotsWorkInSessions())
				}
			})
			ui.Row(c.Key("actions")).FillWidth().MinWidth(0).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				ctl.renderWorkActions(c, p, tx, e, w, false, nil)
			})
		})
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
	fieldH, font := float32(32), kit.FontBody
	if kit.UsesTouchControls(c) || kit.IsPhoneWorkspace(c) {
		fieldH, font = 38, kit.FontHeading
	}
	focused := st.workInput.Focused(c)
	ui.Column(c.Key("bot-work-composer")).FillWidth().Shrink(0).Padding(8, 12, max(10, bottom+8), 12).Children(func() {
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(1).Background(p.Border)
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			field := ui.Row(c.Key("bot-work-say-box")).Grow(1).MinWidth(0).Height(fieldH).Radius(10).Padding(0, 10).AlignItems(ui.Center).Background(p.SurfaceSubtle)
			if focused {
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
			})
			btn := kit.ChatButton(c, "bot-work-send-"+w.ID, tx.AgentSend(), true).Disabled(e.Offline || strings.TrimSpace(st.workDraft) == "")
			btn.OnClick(send)
		})
	})
}
