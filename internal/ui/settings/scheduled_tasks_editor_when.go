package settings

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const minuteStep = time.Minute

// oneLine is text without its line breaks.
func oneLine(text string) string {
	if strings.Contains(text, "\n") {
		return strings.Join(strings.Fields(text), " ")
	}
	return text
}

// when picks the time of the task, and says in words what comes of it.
func (e *editorPen) when(c *ui.Context) {
	d, tx := e.draft, e.tx
	_, _, _, motion, _ := e.s.host.AppearanceMirrors()
	part := ui.Column(c.Key("when")).FillWidth().Gap(10).Shrink(0)
	e.here(draftWhen, part)
	part.Children(func() {
		e.field(c, tx.SchedTaskFieldSchedule(), func() {
			before := d.ScheduleModeIdx
			kit.SettingsSegmented(c, "sched-ed-mode-seg", kit.MotionMode(*motion), &d.ScheduleModeIdx, scheduleModeNames(tx)...).
				Label(tx.SchedTaskFieldSchedule()).FillWidth().OnChange(func() { d.modePicked(before) })
		})
		controls := func(body func()) {
			ui.Row(c.Key("controls")).FillWidth().Wrap().GapX(10).GapY(8).AlignItems(ui.Center).Children(body)
		}
		clock := func(value *string) {
			e.wrong(draftWhen, kit.SettingsTextField(c, "sched-ed-time", value, tx.SchedTaskFieldRunAt(), "09:00", 74).Disabled(e.off))
		}
		switch d.ScheduleModeIdx {
		case scheduleModeTime:
			controls(func() {
				kit.ScheduleRepeatPicker(c, "sched-ed-repeat", tx, &d.Repeat, e.off)
				if d.Repeat == agentproto.ScheduleTypeFixedTime {
					kit.WeekdayPicker(c, "sched-ed-days", e.p, tx, d.Weekdays, e.off)
				} else {
					kit.ScheduleDatePicker(c, "sched-ed-on", tx, &d.On, d.Repeat, e.off)
				}
				clock(&d.TimeOfDay)
			})
		case scheduleModeOnce:
			controls(func() {
				kit.ScheduleDatePicker(c, "sched-ed-once", tx, &d.Once, agentproto.ScheduleTypeOnce, e.off)
				clock(&d.OnceTime)
			})
		case scheduleModeInterval:
			controls(func() {
				e.text(c, tx.SchedTaskFieldRunEvery(), kit.FontBody, kit.WeightRegular, e.secondary)
				e.wrong(draftWhen, kit.SettingsTextField(c, "sched-ed-interval", &d.IntervalMinutes, tx.SchedTaskFieldRunEvery(), "15", 74).Disabled(e.off))
				e.text(c, tx.SchedTaskMinutesUnit(), kit.FontBody, kit.WeightRegular, e.secondary)
			})
		case scheduleModeWebhook:
			e.requests(c)
			return
		}
		e.outcome(c)
	})
}

// outcome says when the task runs next, or what is wrong with its time.
func (e *editorPen) outcome(c *ui.Context) {
	text, bad := e.draft.nextRun(e.tx, e.s.host.ScheduledTasksSnapshot(e.draft.ServerID).TimeZone, e.now)
	icon, tone := kit.ClockIcon, e.secondary
	if bad.text != "" {
		text, tone = bad.text, e.tertiary
		if e.bad.part == draftWhen {
			icon, tone = kit.StatusErrorIcon, e.p.Danger
		}
	}
	ui.Row(c.Key("outcome")).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
		icon.DrawView(c, 13, tone, sfsymbols.Medium, true).Shrink(0)
		ui.Text(c, text).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(tone).Grow(1).MinWidth(0)
	})
	if hint := kit.ScheduleDateHint(e.tx, e.draft.Repeat, e.draft.On); hint != "" && e.draft.ScheduleModeIdx == scheduleModeTime {
		e.hint(c, hint)
	}
}

// modePicked fills in what the kind of schedule needs first.
func (d *ScheduledTaskDraft) modePicked(before int) {
	switch {
	case d.ScheduleModeIdx == scheduleModeOnce && d.OnceTime == "":
		next := time.Now().Truncate(time.Hour).Add(time.Hour)
		d.Once, d.OnceTime = kit.ScheduleDateOf(next), next.Format("15:04")
		d.saved.runAtISO = agentproto.FormatScheduledISO(next)
	case d.ScheduleModeIdx == scheduleModeWebhook && before != scheduleModeWebhook && strings.TrimSpace(d.Prompt) == "":
		d.Prompt = agentproto.DefaultWebhookPrompt
	}
}

// requests has the address of a webhook, and which requests to it run the task.
func (e *editorPen) requests(c *ui.Context) {
	d, tx := e.draft, e.tx
	e.field(c, tx.SchedTaskWebhookURL(), func() {
		address := d.WebhookURL
		if address == "" {
			address = d.WebhookPath
		}
		if address == "" {
			ui.Text(c, tx.SchedTaskWebhookURLAfterSave()).FontSize(kit.FontLabel).TextColor(e.tertiary)
			return
		}
		ui.Row(c.Key("address")).FillWidth().MinHeight(34).Padding(3, 5, 3, 11).Gap(4).Radius(8).AlignItems(ui.Center).Background(e.p.Text.Alpha(.035)).Children(func() {
			e.text(c, address, kit.FontLabel, kit.WeightRegular, e.p.Text).Font(e.s.host.MonoFontFamily()).Grow(1).MinWidth(0).Tooltip(address)
			e.copyButton(c, "sched-ed-wh-copy", tx.SchedTaskWebhookCopyAction(), address)
			if d.EditingID != "" {
				kit.PageGhostButton(c, "sched-ed-wh-rotate", e.p, tx.SchedTaskWebhookRotateAction(), func() {
					e.text(c, tx.SchedTaskWebhookRotateAction(), kit.FontLabel, kit.WeightMedium, e.secondary)
				}).Tooltip(tx.SchedTaskRotateConfirmDesc()).Disabled(e.off).OnClick(func() {
					st := &e.s.SchedTasks
					st.RotateServerID, st.RotateTaskID, st.RotateOpen = d.ServerID, d.EditingID, true
					e.s.host.InvalidateAllWindows()
				})
			}
		})
	})
	ui.Column(c.Key("checks")).FillWidth().Padding(0, 12).Radius(10).Border(.5, e.p.Text.Alpha(.13)).Children(func() {
		e.check(c, draftRules, tx.SchedTaskWebhookFilters(), e.rulesNow(), e.rules)
		e.line(c, "rules-line")
		e.check(c, draftRepeats, tx.SchedTaskWebhookRepeats(), e.repeatsNow(), e.repeats)
		e.line(c, "repeats-line")
		e.check(c, draftSignature, tx.SchedTaskWebhookRequireSig(), e.signatureNow(), e.signature)
	})
}

// open shows what a check of the webhook can be set to.
func (e *editorPen) open(part draftPart, on bool) {
	if e.ed.checks == nil {
		e.ed.checks = map[draftPart]bool{}
	}
	e.ed.checks[part] = on
}

// check is a row that says how a check is set, and opens to change it.
func (e *editorPen) check(c *ui.Context, part draftPart, name, now string, body func(c *ui.Context)) {
	key, open := "sched-ed-check-"+strconv.Itoa(int(part)), e.ed.checks[part]
	col := ui.Column(c.Key(key + "-part")).FillWidth()
	e.here(part, col)
	col.Children(func() {
		kit.SettingsExpandCustomRow(c, key, e.p, name, open, func() { e.open(part, !open) }, func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				e.text(c, name, kit.FontBody, kit.WeightMedium, e.p.Text)
				e.text(c, now, kit.FontLabel, kit.WeightRegular, e.secondary)
			})
		})
		var content func()
		if open {
			content = func() {
				ui.Column(c).FillWidth().Padding(4, 0, 14, 0).Gap(12).Children(func() { body(c) })
			}
		}
		kit.Reveal(c, key+"-body", e.s.host.MotionDisabled(c), content)
	})
}

func (e *editorPen) rulesNow() string {
	d, n := e.draft, 0
	for _, rule := range d.Filters {
		if strings.TrimSpace(rule.Path) != "" {
			n++
		}
	}
	rules, age := "", ""
	if n > 0 {
		rules = e.tx.SchedTaskWebhookRulesFmt(n)
	}
	if text := strings.TrimSpace(d.MaxAgeMinutes); text != "" {
		age = e.tx.SchedTaskWebhookAgeFmt(text)
	}
	if now := e.join(rules, age); now != "" {
		return now
	}
	return e.tx.SchedTaskWebhookMaxAgePlaceholder()
}

func (e *editorPen) repeatsNow() string {
	d := e.draft
	once, merged := "", ""
	if strings.TrimSpace(d.ReplayKey) != "" {
		once = e.tx.SchedTaskWebhookOnce()
	}
	if strings.TrimSpace(d.CoalesceKey) != "" {
		wait := strings.TrimSpace(d.CoalesceWindow)
		if wait == "" {
			wait = strconv.Itoa(agentproto.DefaultWebhookCoalesceWindowSeconds)
		}
		merged = e.tx.SchedTaskWebhookMergedFmt(wait)
	}
	if now := e.join(once, merged); now != "" {
		return now
	}
	return e.tx.SchedTaskWebhookEachRuns()
}

func (e *editorPen) signatureNow() string {
	if e.draft.SigEnabled {
		return e.join("HMAC-SHA256", strings.TrimSpace(e.draft.SigHeader))
	}
	return e.tx.SchedTaskWebhookUnsigned()
}

// rules are the conditions that a request has to meet.
func (e *editorPen) rules(c *ui.Context) {
	d, tx := e.draft, e.tx
	ops := []kit.SelectOption{
		{Value: agentproto.WebhookFilterOpEquals, Label: tx.SchedTaskWebhookFilterOpEquals()},
		{Value: agentproto.WebhookFilterOpNotEquals, Label: tx.SchedTaskWebhookFilterOpNotEquals()},
		{Value: agentproto.WebhookFilterOpStartsWith, Label: tx.SchedTaskWebhookFilterOpStartsWith()},
		{Value: agentproto.WebhookFilterOpIn, Label: tx.SchedTaskWebhookFilterOpIn()},
		{Value: agentproto.WebhookFilterOpExists, Label: tx.SchedTaskWebhookFilterOpExists()},
	}
	ui.Column(c.Key("rules")).FillWidth().Gap(7).Children(func() {
		e.hint(c, tx.SchedTaskWebhookFiltersHint())
		for i := range d.Filters {
			rule, key := &d.Filters[i], strconv.Itoa(i)
			ui.Row(c.Key("sched-ed-wh-filter-" + key)).FillWidth().Wrap().GapX(6).GapY(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "sched-ed-wh-fpath-"+key, &rule.Path, tx.SchedTaskWebhookFilterPath(), tx.SchedTaskWebhookFilterPathPlaceholder(), 0).
					Grow(1).Basis(150).Disabled(e.off)
				kit.SettingsSelect(c.Key("sched-ed-wh-fop-"+key), &rule.Op, ops).Label(tx.SchedTaskWebhookFilterOp()).MinWidth(108).Disabled(e.off)
				if rule.Op != agentproto.WebhookFilterOpExists {
					kit.SettingsTextField(c, "sched-ed-wh-fval-"+key, &rule.Value, tx.SchedTaskWebhookFilterValuePlaceholder(), tx.SchedTaskWebhookFilterValuePlaceholder(), 0).
						Grow(1).Basis(110).Disabled(e.off)
				}
				e.iconButton(c, "sched-ed-wh-frem-"+key, kit.CloseIcon, tx.SchedTaskWebhookRemoveFilter()).Disabled(e.off).OnClick(func() {
					d.Filters = slices.Delete(slices.Clone(d.Filters), i, i+1)
				})
			})
		}
		kit.SettingsButton(c, "sched-ed-wh-add-filter", e.p, tx.SchedTaskWebhookAddFilter()).AlignSelf(ui.Start).
			Disabled(e.off || len(d.Filters) >= agentproto.MaxWebhookFilters).OnClick(func() {
			d.Filters = append(d.Filters, WebhookFilterDraft{Op: agentproto.WebhookFilterOpEquals})
		})
	})
	ui.Row(c.Key("age")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		e.caption(c, tx.SchedTaskWebhookMaxAge()).Grow(1).MinWidth(0)
		e.wrong(draftRules, kit.SettingsTextField(c, "sched-ed-wh-max-age", &d.MaxAgeMinutes, tx.SchedTaskWebhookMaxAge(), "60", checkSide).Shrink(0).Disabled(e.off))
	})
}

// checkSide is the width of the shorter fields in a check.
const checkSide = 132

// setting is a field in a check with its label.
func (e *editorPen) setting(c *ui.Context, key string, value *string, label, example string) ui.Element {
	return ui.Column(c.Key(key + "-field")).FillWidth().Gap(5).Children(func() {
		e.caption(c, label)
		box := kit.SettingsTextField(c, key, value, label, example, 0).FillWidth().Disabled(e.off)
		if value == &e.draft.CoalesceWindow {
			e.wrong(draftRepeats, box)
		}
	})
}

// repeats says what happens to requests that belong together.
func (e *editorPen) repeats(c *ui.Context) {
	d, tx := e.draft, e.tx
	ui.Column(c.Key("replay")).FillWidth().Gap(5).Children(func() {
		e.setting(c, "sched-ed-wh-replay", &d.ReplayKey, tx.SchedTaskWebhookReplayKey(), "{{headers.x-delivery-id}}")
		e.hint(c, tx.SchedTaskWebhookReplayKeyHint())
	})
	ui.Column(c.Key("merge")).FillWidth().Gap(5).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
			e.setting(c, "sched-ed-wh-coalesce-key", &d.CoalesceKey, tx.SchedTaskWebhookCoalesceKey(), "{{body.id}}").Grow(1).Basis(0).MinWidth(0)
			e.setting(c, "sched-ed-wh-coalesce-win", &d.CoalesceWindow, tx.SchedTaskWebhookCoalesceWindow(), "120").Width(checkSide).Shrink(0)
		})
		e.hint(c, tx.SchedTaskWebhookCoalesceHint())
	})
}

// signature is how a request proves who sent it.
func (e *editorPen) signature(c *ui.Context) {
	d, tx := e.draft, e.tx
	ui.Row(c.Key("sig-on")).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx.SchedTaskWebhookRequireSigDesc()).FontSize(kit.FontLabel).LineHeight(1.45).TextColor(e.secondary).Grow(1).MinWidth(0)
		kit.SettingsSwitchKeyed(c.Key("sched-ed-wh-sig"), &d.SigEnabled).Label(tx.SchedTaskWebhookRequireSig()).Disabled(e.off).Shrink(0)
	})
	if !d.SigEnabled {
		return
	}
	pair := func(key string, left, right func()) {
		ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
			left()
			right()
		})
	}
	pair("sig-where", func() {
		e.setting(c, "sched-ed-wh-sig-hdr", &d.SigHeader, tx.SchedTaskWebhookSigHeader(), "x-hub-signature-256").Grow(1).Basis(0).MinWidth(0)
	}, func() {
		e.setting(c, "sched-ed-wh-sig-pfx", &d.SigPrefix, tx.SchedTaskWebhookSigPrefix(), "sha256=").Width(checkSide).Shrink(0)
	})
	pair("sig-key", func() {
		ui.Column(c.Key("secret")).Grow(1).Basis(0).MinWidth(0).Gap(5).Children(func() {
			example := tx.SchedTaskWebhookSigSecretPlaceholder()
			if d.HasExistingSig {
				example = tx.SchedTaskWebhookSigSecretUnchanged()
			}
			e.caption(c, tx.SchedTaskWebhookSigSecret())
			kit.SettingsTextField(c, "sched-ed-wh-sig-sec", &d.SigSecret, tx.SchedTaskWebhookSigSecret(), example, 0).Password().FillWidth().Disabled(e.off)
		})
	}, func() {
		ui.Column(c.Key("encoding")).Width(checkSide).Shrink(0).Gap(5).Children(func() {
			e.caption(c, tx.SchedTaskWebhookSigEncoding())
			kit.SettingsSelect(c.Key("sched-ed-wh-sig-enc"), &d.SigEncoding, []kit.SelectOption{{Value: "hex", Label: "hex"}, {Value: "base64", Label: "base64"}}).
				Label(tx.SchedTaskWebhookSigEncoding()).FillWidth().Disabled(e.off)
		})
	})
}
