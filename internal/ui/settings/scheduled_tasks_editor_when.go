package settings

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// oneLine is text without its line breaks.
func oneLine(text string) string {
	if strings.Contains(text, "\n") {
		return strings.Join(strings.Fields(text), " ")
	}
	return text
}

// when picks the time of the task, and says in words what comes of it.
func (e *editorPen) when() {
	d, tx := e.draft, e.tx
	part := ui.Column().Key("when").Style(style.Width(style.Fill), style.Gap(10), style.NoShrink(true))
	e.here(draftWhen, part, nil)
	part.Children(func() {
		e.field(tx.SchedTaskFieldSchedule(), func() {
			segments("sched-ed-mode-seg", tx.SchedTaskFieldSchedule(), func() int { return d.ScheduleModeIdx }, func(mode int) {
				before := d.ScheduleModeIdx
				d.ScheduleModeIdx = mode
				d.modePicked(before)
			}, scheduleModeNames(tx)...).Style(style.Width(style.Fill))
		})
		live.From(func() int { return d.ScheduleModeIdx }, func(mode int) {
			if mode == scheduleModeWebhook {
				e.requests()
				return
			}
			ui.Row().Key("controls").Style(style.Width(style.Fill), style.Wrap(true), style.GapX(10), style.GapY(8)).Children(func() { e.times(mode) })
			e.outcome()
		})
	})
}

// times are the controls of a schedule that goes by the clock.
func (e *editorPen) times(mode int) {
	d, tx := e.draft, e.tx
	short := func(key string, value func() *string, label, example string) {
		e.wrong(draftWhen, e.entry(key, value, label, example, 74).Element)
	}
	clock := func(value func() *string) { short("sched-ed-time", value, tx.SchedTaskFieldRunAt(), "09:00") }
	switch mode {
	case scheduleModeTime:
		kit.ScheduleRepeatPicker("sched-ed-repeat", tx, live.Field(func() *string { return &d.Repeat }), e.off)
		live.From(func() string { return d.Repeat }, func(repeat string) {
			if repeat == agentproto.ScheduleTypeFixedTime {
				kit.WeekdayPicker("sched-ed-days", e.p, tx, func() map[int]bool { return d.Weekdays }, e.off)
			} else {
				kit.ScheduleDatePicker("sched-ed-on", tx, func() *kit.ScheduleDate { return &d.On }, repeat, e.off)
			}
		})
		clock(func() *string { return &d.TimeOfDay })
	case scheduleModeOnce:
		kit.ScheduleDatePicker("sched-ed-once", tx, func() *kit.ScheduleDate { return &d.Once }, agentproto.ScheduleTypeOnce, e.off)
		clock(func() *string { return &d.OnceTime })
	case scheduleModeInterval:
		e.text(tx.SchedTaskFieldRunEvery(), kit.FontBody, kit.WeightRegular, e.secondary)
		short("sched-ed-interval", func() *string { return &d.IntervalMinutes }, tx.SchedTaskFieldRunEvery(), "15")
		e.text(tx.SchedTaskMinutesUnit(), kit.FontBody, kit.WeightRegular, e.secondary)
	}
}

// outcome says when the task runs next, or what is wrong with its time.
func (e *editorPen) outcome() {
	type outcome struct {
		text, hint string
		bad, wrong bool
	}
	live.From(func() outcome {
		text, bad := e.draft.nextRun(e.tx, e.s.host.ScheduledTasksSnapshot(e.draft.ServerID).TimeZone, e.now())
		o := outcome{text: text}
		if bad.text != "" {
			o = outcome{text: bad.text, bad: true, wrong: e.bad().part == draftWhen}
		}
		if e.draft.ScheduleModeIdx == scheduleModeTime {
			o.hint = kit.ScheduleDateHint(e.tx, e.draft.Repeat, e.draft.On)
		}
		return o
	}, func(o outcome) {
		icon, tone := kit.ClockIcon, e.secondary
		switch {
		case o.wrong:
			icon, tone = kit.StatusErrorIcon, e.p.Danger
		case o.bad:
			tone = e.tertiary
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
			icon.DrawView(13, tone, sfsymbols.Medium, true).Style(style.NoShrink(true))
			ui.Text(o.text).Style(style.FontSize(kit.FontLabel), style.FontFeatures("tnum"), style.TextColor(tone), style.Grow(1), style.MinWidth(0))
		})
		if o.hint != "" {
			e.hint(o.hint)
		}
	})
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
func (e *editorPen) requests() {
	d, tx := e.draft, e.tx
	e.field(tx.SchedTaskWebhookURL(), func() {
		live.From(func() string {
			if d.WebhookURL != "" {
				return d.WebhookURL
			}
			return d.WebhookPath
		}, e.address)
	})
	ui.Column().Key("checks").Style(style.Width(style.Fill), style.Padding(0, 12), style.Radius(10), style.BorderWidth(.5), style.BorderColor(e.p.Text.Alpha(.13))).Children(func() {
		e.check(draftRules, tx.SchedTaskWebhookFilters(), e.rulesNow, e.rules)
		e.line(windowLine)
		e.check(draftRepeats, tx.SchedTaskWebhookRepeats(), e.repeatsNow, e.repeats)
		e.line(windowLine)
		e.check(draftSignature, tx.SchedTaskWebhookRequireSig(), e.signatureNow, e.signature)
	})
}

func (e *editorPen) address(address string) {
	d, tx := e.draft, e.tx
	if address == "" {
		ui.Text(tx.SchedTaskWebhookURLAfterSave()).Style(style.FontSize(kit.FontLabel), style.TextColor(e.tertiary))
		return
	}
	ui.Row().Key("address").Style(style.Width(style.Fill), style.MinHeight(34), style.Padding(3, 5, 3, 11), style.Gap(4), style.Radius(8), style.Background(e.p.Text.Alpha(.035))).Children(func() {
		e.text(address, kit.FontLabel, kit.WeightRegular, e.p.Text).Style(style.Font(e.s.host.MonoFontFamily()), style.Grow(1), style.MinWidth(0)).Tooltip(address)
		e.copyButton("sched-ed-wh-copy", live.Just(address))
		if d.EditingID == "" {
			return
		}
		kit.PageGhostButton("sched-ed-wh-rotate", e.p, tx.SchedTaskWebhookRotateAction(), func() {
			e.text(tx.SchedTaskWebhookRotateAction(), kit.FontLabel, kit.WeightMedium, e.secondary)
		}).Tooltip(tx.SchedTaskRotateConfirmDesc()).Disabled(e.off).OnClick(func() {
			st := &e.s.SchedTasks
			st.RotateServerID, st.RotateTaskID, st.RotateOpen = d.ServerID, d.EditingID, true
		})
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
func (e *editorPen) check(part draftPart, name string, now func() string, body func()) {
	key, open := "sched-ed-check-"+strconv.Itoa(int(part)), live.Of(func() bool { return e.ed.checks[part] })
	col := ui.Column().Key(key + "-part").Style(style.Width(style.Fill))
	e.here(part, col, nil)
	col.Children(func() {
		kit.SettingsExpandCustomRow(key, e.p, name, open, func() { e.open(part, !open()) }, func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				e.text(name, kit.FontBody, kit.WeightMedium, e.p.Text)
				e.text(live.Of(now), kit.FontLabel, kit.WeightRegular, e.secondary)
			})
		})
		kit.Reveal(key+"-body", kit.MotionContextDisabled(), open, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 14, 0), style.Gap(12)).Children(body)
		})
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
func (e *editorPen) rules() {
	d, tx := e.draft, e.tx
	ui.Column().Key("rules").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		e.hint(tx.SchedTaskWebhookFiltersHint())
		live.Each(func() []int {
			places := make([]int, len(d.Filters))
			for i := range places {
				places[i] = i
			}
			return places
		}, func(i int) int { return i }, func(i int, _ func() int) { e.rule(i) })
		full := func() bool { return e.off() || len(d.Filters) >= agentproto.MaxWebhookFilters }
		kit.SettingsButton("sched-ed-wh-add-filter", e.p, tx.SchedTaskWebhookAddFilter()).Style(style.AlignSelf(style.Start)).Disabled(live.Of(full)).OnClick(func() {
			d.Filters = append(d.Filters, WebhookFilterDraft{Op: agentproto.WebhookFilterOpEquals})
		})
	})
	ui.Row().Key("age").Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		e.caption(tx.SchedTaskWebhookMaxAge()).Style(style.Grow(1), style.MinWidth(0))
		e.wrong(draftRules, e.entry("sched-ed-wh-max-age", func() *string { return &d.MaxAgeMinutes }, tx.SchedTaskWebhookMaxAge(), "60", checkSide).Style(style.NoShrink(true)))
	})
}

// rule is the condition at a place in the list.
func (e *editorPen) rule(i int) {
	d, tx, key := e.draft, e.tx, strconv.Itoa(i)
	var gone WebhookFilterDraft
	rule := func() *WebhookFilterDraft {
		if i < len(d.Filters) {
			return &d.Filters[i]
		}
		return &gone
	}
	ui.Row().Key("sched-ed-wh-filter-"+key).Style(style.Width(style.Fill), style.Wrap(true), style.GapX(6), style.GapY(6)).Children(func() {
		e.entry("sched-ed-wh-fpath-"+key, func() *string { return &rule().Path }, tx.SchedTaskWebhookFilterPath(), tx.SchedTaskWebhookFilterPathPlaceholder(), 0).Style(style.Grow(1), style.Basis(150))
		kit.SettingsSelect(live.Field(func() *string { return &rule().Op }), live.Just([]kit.SelectOption{
			{Value: agentproto.WebhookFilterOpEquals, Label: tx.SchedTaskWebhookFilterOpEquals()},
			{Value: agentproto.WebhookFilterOpNotEquals, Label: tx.SchedTaskWebhookFilterOpNotEquals()},
			{Value: agentproto.WebhookFilterOpStartsWith, Label: tx.SchedTaskWebhookFilterOpStartsWith()},
			{Value: agentproto.WebhookFilterOpIn, Label: tx.SchedTaskWebhookFilterOpIn()},
			{Value: agentproto.WebhookFilterOpExists, Label: tx.SchedTaskWebhookFilterOpExists()},
		})).Key("sched-ed-wh-fop-" + key).Label(tx.SchedTaskWebhookFilterOp()).Style(style.MinWidth(108)).Disabled(e.off)
		live.Show(func() bool { return rule().Op != agentproto.WebhookFilterOpExists }, func() {
			value := tx.SchedTaskWebhookFilterValuePlaceholder()
			e.entry("sched-ed-wh-fval-"+key, func() *string { return &rule().Value }, value, value, 0).Style(style.Grow(1), style.Basis(110))
		})
		e.iconButton("sched-ed-wh-frem-"+key, kit.CloseIcon, tx.SchedTaskWebhookRemoveFilter()).Disabled(e.off).OnClick(func() {
			d.Filters = slices.Delete(slices.Clone(d.Filters), i, i+1)
		})
	})
}

// checkSide is the width of the shorter fields in a check.
const checkSide = 132

// setting is a field in a check with its label. It is wrong when part is.
func (e *editorPen) setting(key string, part draftPart, value func() *string, label, example string) ui.Element {
	return ui.Column().Key(key+"-field").Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
		e.caption(label)
		box := e.entry(key, value, label, example, 0).Style(style.Width(style.Fill))
		if part != draftElsewhere {
			e.wrong(part, box)
		}
	})
}

// long and side are the fields that share a line in a check.
func long(field ui.Element) { field.Style(style.Grow(1), style.Basis(0), style.MinWidth(0)) }
func side(field ui.Element) { field.Style(style.Width(checkSide), style.NoShrink(true)) }

// together draws two fields in a line.
func together(fields func()) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Start)).Children(fields)
}

// repeats says what happens to requests that belong together.
func (e *editorPen) repeats() {
	d, tx := e.draft, e.tx
	ui.Column().Key("replay").Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
		e.setting("sched-ed-wh-replay", draftElsewhere, func() *string { return &d.ReplayKey }, tx.SchedTaskWebhookReplayKey(), "{{headers.x-delivery-id}}")
		e.hint(tx.SchedTaskWebhookReplayKeyHint())
	})
	ui.Column().Key("merge").Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
		together(func() {
			long(e.setting("sched-ed-wh-coalesce-key", draftElsewhere, func() *string { return &d.CoalesceKey }, tx.SchedTaskWebhookCoalesceKey(), "{{body.id}}"))
			side(e.setting("sched-ed-wh-coalesce-win", draftRepeats, func() *string { return &d.CoalesceWindow }, tx.SchedTaskWebhookCoalesceWindow(), "120"))
		})
		e.hint(tx.SchedTaskWebhookCoalesceHint())
	})
}

// signature is how a request proves who sent it.
func (e *editorPen) signature() {
	d, tx := e.draft, e.tx
	ui.Row().Key("sig-on").Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		ui.Text(tx.SchedTaskWebhookRequireSigDesc()).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.45), style.TextColor(e.secondary), style.Grow(1), style.MinWidth(0))
		e.switchFor("sched-ed-wh-sig", tx.SchedTaskWebhookRequireSig(), &d.SigEnabled)
	})
	live.Show(func() bool { return d.SigEnabled }, func() {
		together(func() {
			long(e.setting("sched-ed-wh-sig-hdr", draftElsewhere, func() *string { return &d.SigHeader }, tx.SchedTaskWebhookSigHeader(), "x-hub-signature-256"))
			side(e.setting("sched-ed-wh-sig-pfx", draftElsewhere, func() *string { return &d.SigPrefix }, tx.SchedTaskWebhookSigPrefix(), "sha256="))
		})
		together(func() {
			long(ui.Column().Key("secret").Style(style.Gap(5)).Children(func() {
				example := tx.SchedTaskWebhookSigSecretPlaceholder()
				if d.HasExistingSig {
					example = tx.SchedTaskWebhookSigSecretUnchanged()
				}
				e.caption(tx.SchedTaskWebhookSigSecret())
				e.entry("sched-ed-wh-sig-sec", func() *string { return &d.SigSecret }, tx.SchedTaskWebhookSigSecret(), example, 0).Password(true).Style(style.Width(style.Fill))
			}))
			side(ui.Column().Key("encoding").Style(style.Gap(5)).Children(func() {
				e.caption(tx.SchedTaskWebhookSigEncoding())
				e.choice("sched-ed-wh-sig-enc", tx.SchedTaskWebhookSigEncoding(), &d.SigEncoding, live.Just([]kit.SelectOption{{Value: "hex", Label: "hex"}, {Value: "base64", Label: "base64"}}), nil)
			}))
		})
	})
}
