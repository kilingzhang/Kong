package bots

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (ctl *Controller) renderTriggers(p kit.Palette, tx locales.Messages, ed *routineEdit, off func() bool) {
	ui.Column().Key("bot-routine-triggers").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		live.Each(func() []*triggerEdit { return ed.triggers }, func(te *triggerEdit) string { return te.key }, func(_ string, te func() *triggerEdit) {
			ctl.renderTrigger(p, tx, ed, live.Which(te), off)
		})
		live.Show(func() bool { return !off() && len(addTriggerItems(tx, ed)) > 0 }, func() {
			add := ui.ButtonBase().Key("bot-trigger-add").Label(tx.BotsTriggerAdd()).
				Style(s.MinHeight(kit.WorkspaceControlSize(30)), s.Padding(0, pageInset), s.Margin(0, 0, -rowPad, 0), s.Gap(markGap), s.Radius(9), s.Align(s.Center), s.AlignSelf(s.Start))
			lights(fills(add, p.Hover, p.Hover), p.Muted, p.Text)
			kit.ApplyHoverColorTransition(add)
			add.Children(func() {
				rowMark(kit.AddIcon, s.Color{})
				ui.Text(tx.BotsTriggerAdd()).Style(s.FontSize(kit.FontBody), s.SingleLine(true))
			})
			ctl.host.AttachAdaptiveMenuButtonLazy(p, add, "bot-trigger-kinds", tx.BotsTriggerAdd(), func() []kit.ActionSheetItem { return addTriggerItems(tx, ed) })
		})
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

func (ctl *Controller) renderTrigger(p kit.Palette, tx locales.Messages, ed *routineEdit, te *triggerEdit, off func() bool) {
	key := "bot-trigger-" + te.key
	quietCard(key).Style(s.Gap(10), s.Padding(cardPad)).Children(func() {
		icon, title := triggerKind(tx, te.was)
		ui.Row().Key("head").Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(24), s.Gap(markGap), s.Align(s.Center)).Children(func() {
			rowMark(icon, p.Muted)
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.MaxLines(2))
			live.Show(func() bool { return len(ed.triggers) > 1 }, func() {
				quietButton(p, key+"-remove", tx.BotsTriggerRemove(title), kit.CloseIcon).Style(s.Margin(-4, -pageInset, -4, 0)).Disabled(off).OnClick(func() {
					ed.triggers = slices.DeleteFunc(slices.Clone(ed.triggers), func(other *triggerEdit) bool { return other == te })
				})
			})
		})
		switch te.was.Type {
		case agentproto.BotTriggerSchedule:
			ctl.renderSchedule(p, tx, te, off)
			return
		case agentproto.BotTriggerKongEvent:
			renderEvents(p, tx, te, off)
		case agentproto.BotTriggerWatch:
			switch {
			case te.was.Command != "":
				kit.AsTyped(routineInput(p, key+"-command", func() *string { return &te.command }, tx.BotsTriggerCommandField())).Placeholder(tx.BotsTriggerCommandField()).Style(s.Font(ctl.host.MonoFontFamily())).Disabled(off)
			case te.was.App == "":
				routineInput(p, key+"-url", func() *string { return &te.url }, tx.BotsWebhookAddress()).Placeholder("https://").Keyboard(ui.KeyboardURL).Disabled(off)
			}
			renderPace(p, tx, te, off)
		}
		ui.Column().Key("filter").Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(tx.BotsTriggerFilter()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			routineInput(p, key+"-filter", func() *string { return &te.filter }, tx.BotsTriggerFilter()).Placeholder(tx.BotsTriggerFilterNone()).
				MaxLength(agentproto.MaxBotTriggerTextRunes).Disabled(off)
		})
	})
}

// renderSchedule picks a time of day with its days, one moment, or a pace.
func (ctl *Controller) renderSchedule(p kit.Palette, tx locales.Messages, te *triggerEdit, off func() bool) {
	c, key := ui.Current(), "bot-trigger-"+te.key
	quiet := s.Of(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
	kit.SettingsSegmented(key+"-mode", live.Field(func() *int { return &te.mode }), tx.SchedTaskModeFixed(), tx.SchedTaskModeOnce(), tx.SchedTaskModeInterval()).
		Label(tx.BotsRoutineWhen()).Style(s.Width(s.Fill)).Disabled(off)
	clock := func(at *ui.Signal[time.Time], key string) {
		timeLook(p, ui.TimeInput(at).Key(key)).Label(tx.SchedTaskFieldRunAt()).Disabled(off)
	}
	ui.DynamicOn(live.Of(func() int { return te.mode }), func(mode int) {
		switch mode {
		case scheduleAt:
			ui.Row().Key("on").Style(s.Width(s.Fill), s.Wrap(true), s.GapX(8), s.GapY(10), s.Align(s.Center)).Children(func() {
				kit.ScheduleRepeatPicker(key+"-repeat", tx, live.Field(func() *string { return &te.repeat }), off).Style(s.Grow(1), s.MaxWidth(130)) // to the end of the line
				live.From(func() string { return te.repeat }, func(repeat string) {
					if repeat == agentproto.ScheduleTypeFixedTime {
						kit.WeekdayPicker(key+"-days", p, tx, func() map[int]bool { return te.days }, off)
					} else {
						kit.ScheduleDatePicker(key+"-on", tx, func() *kit.ScheduleDate { return &te.on }, repeat, off)
					}
				})
			})
			ui.Row().Key("at").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				clock(live.Field(func() *time.Time { return &te.clock }), key+"-clock")
				live.From(func() string { return kit.ScheduledTaskShortZone(ctl.zone(c.Now())) }, func(zone string) {
					if zone != "" {
						ui.Text(zone).Style(quiet)
					}
				})
			})
			live.From(func() string { return kit.ScheduleDateHint(tx, te.repeat, te.on) }, func(hint string) {
				if hint != "" {
					ui.Text(hint).Style(quiet)
				}
			})
		case scheduleOnce:
			ui.Row().Key("once").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center)).Children(func() {
				once := live.Field(func() *time.Time { return &te.once })
				timeLook(p, ui.DateInput(once).Key(key+"-date")).Label(tx.SchedTaskFieldRunOn()).Disabled(off)
				clock(once, key+"-time")
			})
		case scheduleEvery:
			renderPace(p, tx, te, off)
		}
	})
}

// renderPace is "every 15 minutes".
func renderPace(p kit.Palette, tx locales.Messages, te *triggerEdit, off func() bool) {
	key := "bot-trigger-" + te.key
	ui.Row().Key("pace").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(tx.BotsTriggerEvery()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
		routineInput(p, key+"-pace", func() *string { return &te.pace }, tx.BotsTriggerEvery()).MaxLength(4).Keyboard(ui.KeyboardNumber).Style(s.Width(64), s.NoShrink(true)).Disabled(off)
		kit.SettingsSegmented(key+"-unit", live.Field(func() *int { return &te.unit }), tx.BotsUnitMinutes(), tx.BotsUnitHours()).
			Label(tx.BotsTriggerEvery()).Style(s.Width(160)).Disabled(off)
	})
}

// renderEvents ticks the events, and says in words what narrows them.
func renderEvents(p kit.Palette, tx locales.Messages, te *triggerEdit, off func() bool) {
	ui.Column().Key("events").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		for _, event := range agentproto.BotKongEvents {
			label := tx.BotsWhenEvent(event)
			on := live.Of(func() bool { return slices.Contains(te.events, event) })
			row := ui.ButtonBase().Key(event).Role(ui.RoleCheckBox).Checked(on).Label(label).Disabled(off).
				Style(s.Width(s.Fill), s.MinHeight(kit.WorkspaceControlSize(28)), s.Margin(0, -6), s.Padding(0, 6), s.Gap(9), s.Radius(8), s.Align(s.Center), s.Justify(s.Start))
			fills(row, p.Hover, p.Hover)
			kit.ApplyHoverColorTransition(row)
			row.Children(func() {
				ui.Box().Style(s.Width(16), s.Height(16), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.BorderWidth(1), s.BorderColor(p.BorderStrong),
					s.When(on, s.BorderWidth(0), s.Background(p.Accent))).Children(func() {
					live.Show(on, func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
				})
				ui.Text(label).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.MinWidth(0))
			})
			press(row, func() {
				if on() {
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
			ui.Text(strings.Join(only, " · ")).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.Margin(4, 0, 0, 0))
		}
	})
}

// timeLook gives the fields for times the look of the other fields.
func timeLook(p kit.Palette, in ui.Element) ui.Element {
	h, font := float32(30), kit.FontBody
	if kit.IsPhoneWorkspace() {
		h, font = 40, kit.FontHeading
	}
	return in.Style(s.Height(h), s.Radius(9), s.FontSize(font), s.Background(p.SurfaceSubtle), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true))
}

// quietCard is a soft surface that holds what belongs together on the page.
func quietCard(key string) ui.Element {
	t := kit.Theme()
	return ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(13), s.Background(t.Text.Alpha(.03)), s.BorderWidth(1), s.BorderColor(t.Text.Alpha(.07)))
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
