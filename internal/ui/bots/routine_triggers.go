package bots

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// triggerKind is the icon and the name of what starts a routine.
func triggerKind(tx locales.Messages, t agentproto.BotTrigger) (kit.IconRef, string) {
	switch t.Type {
	case agentproto.BotTriggerKongEvent:
		return kit.AgentBoltOutlineIcon, tx.BotsTriggerEvent()
	case agentproto.BotTriggerWebhook:
		return kit.NetworkLinksIcon, tx.BotsWhenWebhook()
	case agentproto.BotTriggerWatch:
		switch {
		case t.App != "":
			return kit.AgentBoltOutlineIcon, tx.BotsWhenApp(t.App)
		case t.Command != "":
			return kit.AgentBoltOutlineIcon, tx.BotsTriggerCommand()
		}
		return kit.GlobeIcon, tx.BotsTriggerPage()
	}
	return kit.ClockIcon, tx.BotsTriggerSchedule()
}

// renderTriggers lists what starts the routine, each with its fields, and the
// way to add another.
func (ctl *Controller) renderTriggers(c *ui.Context, p kit.Palette, tx locales.Messages, ed *routineEdit, off bool) {
	ui.Column(c.Key("bot-routine-triggers")).FillWidth().Gap(8).Children(func() {
		for _, te := range ed.triggers {
			ctl.renderTrigger(c, p, tx, ed, te, off)
		}
		if items := addTriggerItems(tx, ed); len(items) > 0 && !off {
			add := ui.ButtonBase(c.Key("bot-trigger-add")).Row().MinHeight(ctl.host.TouchControlSize(c, 30)).Padding(0, pageInset).Margin(0, 0, -rowPad, 0).Gap(markGap).Radius(9).
				AlignItems(ui.Center).AlignSelf(ui.Start).Label(tx.BotsTriggerAdd())
			tone := p.Muted
			if add.Pressed() || kit.TouchHover(c, add) {
				add.Background(p.Hover)
				tone = p.Text
			}
			kit.ApplyHoverColorTransition(c, add)
			add.Children(func() {
				rowMark(c, kit.AddIcon, tone)
				ui.Text(c, tx.BotsTriggerAdd()).FontSize(kit.FontBody).TextColor(tone).SingleLine()
			})
			ctl.host.AttachAdaptiveMenuButtonLazy(c, p, add, "bot-trigger-kinds", tx.BotsTriggerAdd(), func() []kit.ActionSheetItem { return addTriggerItems(tx, ed) })
		}
	})
}

// addTriggerItems lists what the user can add. Commands and apps are set up by
// the Bot, which knows what to ask them.
func addTriggerItems(tx locales.Messages, ed *routineEdit) []kit.ActionSheetItem {
	if len(ed.triggers) >= agentproto.MaxBotTriggers {
		return nil
	}
	count := func(kind string) (n int) {
		for _, te := range ed.triggers {
			if te.was.Type == kind {
				n++
			}
		}
		return n
	}
	item := func(label string, t agentproto.BotTrigger) kit.ActionSheetItem {
		return kit.ActionSheetItem{Label: label, Run: func() { ed.add(t, time.Now()) }}
	}
	items := []kit.ActionSheetItem{
		item(tx.BotsTriggerSchedule(), agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule}),
		item(tx.BotsTriggerEvent(), agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventSessionFinished}}),
	}
	if count(agentproto.BotTriggerWatch) < agentproto.MaxBotWatchesPerRoutine {
		items = append(items, item(tx.BotsTriggerPage(), agentproto.BotTrigger{Type: agentproto.BotTriggerWatch}))
	}
	if count(agentproto.BotTriggerWebhook) == 0 {
		items = append(items, item(tx.BotsWhenWebhook(), agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook}))
	}
	return items
}

func (ctl *Controller) renderTrigger(c *ui.Context, p kit.Palette, tx locales.Messages, ed *routineEdit, te *triggerEdit, off bool) {
	key := "bot-trigger-" + te.key
	quietCard(c, key).Gap(10).Padding(cardPad).Children(func() {
		icon, title := triggerKind(tx, te.was)
		ui.Row(c.Key("head")).FillWidth().MinWidth(0).MinHeight(24).Gap(markGap).AlignItems(ui.Center).Children(func() {
			rowMark(c, icon, p.Muted)
			ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).Grow(1).MinWidth(0).MaxLines(2)
			if len(ed.triggers) > 1 {
				ctl.quietButton(c, p, key+"-remove", tx.BotsTriggerRemove(title), kit.CloseIcon).Margin(-4, -pageInset, -4, 0).Disabled(off).OnClick(func() {
					ed.triggers = slices.DeleteFunc(ed.triggers, func(other *triggerEdit) bool { return other == te })
				})
			}
		})
		switch te.was.Type {
		case agentproto.BotTriggerSchedule:
			ctl.renderSchedule(c, p, tx, te, off)
			return
		case agentproto.BotTriggerKongEvent:
			ctl.renderEvents(c, p, tx, te, off)
		case agentproto.BotTriggerWatch:
			switch {
			case te.was.Command != "":
				routineInput(c, p, key+"-command", &te.command, tx.BotsTriggerCommandField()).Font(ctl.host.MonoFontFamily()).Placeholder(tx.BotsTriggerCommandField()).Disabled(off)
			case te.was.App == "":
				routineInput(c, p, key+"-url", &te.url, tx.BotsWebhookAddress()).Placeholder("https://").Keyboard(ui.KeyboardURL).Disabled(off)
			}
			ctl.renderPace(c, p, tx, te, off)
		}
		ui.Column(c.Key("filter")).FillWidth().Gap(5).Children(func() {
			ui.Text(c, tx.BotsTriggerFilter()).FontSize(kit.FontLabel).TextColor(p.Muted)
			routineInput(c, p, key+"-filter", &te.filter, tx.BotsTriggerFilter()).Placeholder(tx.BotsTriggerFilterNone()).
				MaxLength(agentproto.MaxBotTriggerTextRunes).Disabled(off)
		})
	})
}

// renderSchedule picks a time of day with its days, one moment, or a pace.
func (ctl *Controller) renderSchedule(c *ui.Context, p kit.Palette, tx locales.Messages, te *triggerEdit, off bool) {
	key := "bot-trigger-" + te.key
	kit.SettingsSegmented(c, key+"-mode", kit.MotionContextMode(c), &te.mode, tx.SchedTaskModeFixed(), tx.SchedTaskModeOnce(), tx.SchedTaskModeInterval()).
		Label(tx.BotsRoutineWhen()).FillWidth().Disabled(off)
	switch te.mode {
	case scheduleAt:
		ui.Row(c.Key("on")).FillWidth().Wrap().GapX(8).GapY(10).AlignItems(ui.Center).Children(func() {
			kit.ScheduleRepeatPicker(c, key+"-repeat", tx, &te.repeat, off).Grow(1).MaxWidth(130) // to the end of the line
			if te.repeat == agentproto.ScheduleTypeFixedTime {
				kit.WeekdayPicker(c, key+"-days", p, tx, te.days, off)
			} else {
				kit.ScheduleDatePicker(c, key+"-on", tx, &te.on, te.repeat, off)
			}
		})
		ui.Row(c.Key("at")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			timeLook(c, p, ui.TimeInput(c.Key(key+"-clock"), &te.clock)).Label(tx.SchedTaskFieldRunAt()).Disabled(off)
			if note := kit.ScheduledTaskShortZone(ctl.zone(c.Now())); note != "" {
				ui.Text(c, note).FontSize(kit.FontLabel).TextColor(p.Muted)
			}
		})
		if hint := kit.ScheduleDateHint(tx, te.repeat, te.on); hint != "" {
			ui.Text(c, hint).FontSize(kit.FontLabel).TextColor(p.Muted)
		}
	case scheduleOnce:
		ui.Row(c.Key("once")).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			timeLook(c, p, ui.DateInput(c.Key(key+"-date"), &te.once)).Label(tx.SchedTaskFieldRunOn()).Disabled(off)
			timeLook(c, p, ui.TimeInput(c.Key(key+"-time"), &te.once)).Label(tx.SchedTaskFieldRunAt()).Disabled(off)
		})
	case scheduleEvery:
		ctl.renderPace(c, p, tx, te, off)
	}
}

// renderPace is "every 15 minutes".
func (ctl *Controller) renderPace(c *ui.Context, p kit.Palette, tx locales.Messages, te *triggerEdit, off bool) {
	key := "bot-trigger-" + te.key
	ui.Row(c.Key("pace")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx.BotsTriggerEvery()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Shrink(0)
		routineInput(c, p, key+"-pace", &te.pace, tx.BotsTriggerEvery()).Width(64).Shrink(0).Keyboard(ui.KeyboardNumber).MaxLength(4).Disabled(off)
		kit.SettingsSegmented(c, key+"-unit", kit.MotionContextMode(c), &te.unit, tx.BotsUnitMinutes(), tx.BotsUnitHours()).
			Label(tx.BotsTriggerEvery()).Width(160).Disabled(off)
	})
}

// renderEvents ticks the events, and says in words what narrows them.
func (ctl *Controller) renderEvents(c *ui.Context, p kit.Palette, tx locales.Messages, te *triggerEdit, off bool) {
	ui.Column(c.Key("events")).FillWidth().Gap(2).Children(func() {
		for _, event := range agentproto.BotKongEvents {
			on, label := slices.Contains(te.events, event), tx.BotsWhenEvent(event)
			row := ui.ButtonBase(c.Key(event)).Row().FillWidth().MinHeight(ctl.host.TouchControlSize(c, 28)).Margin(0, -6).Padding(0, 6).Gap(9).Radius(8).
				AlignItems(ui.Center).Justify(ui.Start).Role(ui.RoleCheckBox).Checked(on).Label(label).Disabled(off)
			if row.Pressed() || kit.TouchHover(c, row) {
				row.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, row)
			row.Children(func() {
				mark := ui.Box(c).Size(16, 16).Radius(5).Center().Shrink(0)
				if on {
					mark.Background(p.Accent).Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
				} else {
					mark.Border(1, p.BorderStrong)
				}
				ui.Text(c, label).FontSize(kit.FontBody).TextColor(p.Text).MinWidth(0)
			})
			row.OnClick(func() {
				ctl.host.TouchHapticSelection(c)
				if on {
					te.events = slices.DeleteFunc(slices.Clone(te.events), func(e string) bool { return e == event })
				} else {
					te.events = append(slices.Clone(te.events), event)
				}
			})
		}
		var only []string
		for _, part := range []struct {
			value string
			say   func(string) string
		}{{te.was.Session, tx.BotsWhenSession}, {te.was.Project, tx.BotsWhenProject}, {te.was.Device, tx.BotsWhenDevice}} {
			if part.value != "" {
				only = append(only, part.say(part.value))
			}
		}
		if len(only) > 0 {
			ui.Text(c, strings.Join(only, " · ")).FontSize(kit.FontLabel).TextColor(p.Muted).Margin(4, 0, 0, 0)
		}
	})
}

// timeLook gives the fields for times the look of the other fields.
func timeLook(c *ui.Context, p kit.Palette, in ui.Element) ui.Element {
	h, font := float32(30), kit.FontBody
	if kit.IsPhoneWorkspace(c) {
		h, font = 40, kit.FontHeading
	}
	return in.Height(h).Radius(9).FontSize(font).Background(p.SurfaceSubtle).Border(1, p.Border).Shrink(0)
}

// quietCard is a soft surface that holds what belongs together on the page.
func quietCard(c *ui.Context, key string) ui.Element {
	t := c.Theme()
	return ui.Column(c.Key(key)).FillWidth().MinWidth(0).Radius(13).Background(t.Text.Alpha(.03)).Border(1, t.Text.Alpha(.07))
}

// zone is the Bots' time zone where its clocks differ from this device's, ""
// where they do not.
func (ctl *Controller) zone(now time.Time) string {
	_, zone := ctl.host.Bots().TimeZone()
	if loc, err := time.LoadLocation(zone); err == nil && zone != "" {
		_, there := now.In(loc).Zone()
		_, here := now.Local().Zone()
		if there == here {
			return ""
		}
	}
	return zone
}
