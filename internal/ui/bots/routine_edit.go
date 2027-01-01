package bots

import (
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// routineEdit is a routine while the user changes it. It stays until the user
// saves or discards it, also while the profile is closed.
type routineEdit struct {
	was         agentproto.BotRoutine
	name        string
	instruction string
	triggers    []*triggerEdit
	// flow is the Workflow its runs start, nil for none.
	flow   *agentproto.BotRoutineFlow
	saving bool
	err    string
	write  kit.MarkdownField
}

// How a schedule repeats, in the order the editor shows it.
const (
	scheduleAt = iota
	scheduleOnce
	scheduleEvery
)

// triggerEdit is one trigger while the user changes it.
type triggerEdit struct {
	was agentproto.BotTrigger
	// key tells the fields of two triggers apart.
	key string
	// mode is how a schedule repeats. clock is a time of day in the Bots' time
	// zone, and once is a moment.
	mode        int
	clock, once time.Time
	days        map[int]bool
	// repeat is the type of a schedule at a time of day, and on its date.
	repeat string
	on     kit.ScheduleDate
	// pace counts minutes, or hours with unit 1.
	pace string
	unit int

	events       []string
	url, command string
	filter       string
}

func editRoutine(r agentproto.BotRoutine, now time.Time) *routineEdit {
	ed := &routineEdit{was: r.Clone(), name: r.Name, instruction: r.Instruction, flow: r.Flow.Clone()}
	for _, t := range ed.was.Triggers {
		ed.add(t, now)
	}
	return ed
}

// add puts a trigger at the end of the list.
func (ed *routineEdit) add(t agentproto.BotTrigger, now time.Time) {
	n := 0
	if len(ed.triggers) > 0 {
		last, _ := strconv.Atoi(ed.triggers[len(ed.triggers)-1].key)
		n = last + 1
	}
	te := &triggerEdit{
		was: t, key: strconv.Itoa(n), days: map[int]bool{}, events: slices.Clone(t.Events),
		url: t.URL, command: t.Command, filter: t.Filter,
		clock:  time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC),
		once:   now.Truncate(time.Hour).Add(time.Hour),
		repeat: agentproto.ScheduleTypeFixedTime, on: kit.ScheduleDateOf(now),
	}
	if t.Day > 0 {
		te.repeat, te.on.Day = t.Schedule().Type, strconv.Itoa(t.Day)
	}
	if t.Month > 0 {
		te.on.Month = strconv.Itoa(t.Month)
	}
	days := t.Weekdays
	if len(days) == 0 {
		days = []int{0, 1, 2, 3, 4, 5, 6}
	}
	for _, d := range days {
		te.days[d] = true
	}
	if h, m, ok := agentproto.ParseTimeOfDay(t.TimeOfDay); ok {
		te.clock = time.Date(2000, 1, 1, h, m, 0, 0, time.UTC)
	}
	every := t.EveryMinutes
	if every == 0 {
		every = 60
	}
	te.pace = strconv.Itoa(every)
	if every%60 == 0 {
		te.pace, te.unit = strconv.Itoa(every/60), 1
	}
	if at, ok := agentproto.ParseScheduledISO(t.RunAt); ok {
		te.mode, te.once = scheduleOnce, at.Local()
	} else if t.EveryMinutes > 0 {
		te.mode = scheduleEvery
	}
	ed.triggers = append(ed.triggers, te)
}

// minutes is the pace, 0 for something that is not a number.
func (te *triggerEdit) minutes() int {
	n, err := strconv.Atoi(strings.TrimSpace(te.pace))
	if err != nil || n < 0 || n > 60*24*366 {
		return 0
	}
	if te.unit == 1 {
		n *= 60
	}
	return n
}

// trigger is what the fields say. What the editor does not show stays.
func (te *triggerEdit) trigger() agentproto.BotTrigger {
	t := te.was
	t.Filter = strings.Join(strings.Fields(te.filter), " ")
	switch t.Type {
	case agentproto.BotTriggerSchedule:
		t.TimeOfDay, t.Weekdays, t.RunAt, t.EveryMinutes = "", nil, "", 0
		t.Day, t.Month = 0, 0
		switch te.mode {
		case scheduleAt:
			t.TimeOfDay = te.clock.Format("15:04")
			if _, month, day := te.on.Numbers(); te.repeat != agentproto.ScheduleTypeFixedTime {
				if t.Day = day; te.repeat == agentproto.ScheduleTypeYearly {
					t.Month = int(month)
				}
			} else if len(te.days) < 7 {
				for d := range te.days {
					t.Weekdays = append(t.Weekdays, d)
				}
				t.Weekdays = agentproto.NormalizeWeekdays(t.Weekdays)
			}
		case scheduleOnce:
			t.RunAt = te.was.RunAt
			if at, ok := agentproto.ParseScheduledISO(t.RunAt); !ok || !at.Equal(te.once) {
				t.RunAt = te.once.Format(time.RFC3339)
			}
		case scheduleEvery:
			t.EveryMinutes = te.minutes()
		}
	case agentproto.BotTriggerKongEvent:
		t.Events = te.events
	case agentproto.BotTriggerWatch:
		t.EveryMinutes = te.minutes()
		t.Command = strings.TrimSpace(te.command)
		if t.URL = strings.TrimSpace(te.url); t.URL != "" && !strings.Contains(t.URL, "://") {
			t.URL = "https://" + t.URL
		}
	}
	return t
}

// sameTrigger reports whether two triggers say the same.
func sameTrigger(a, b agentproto.BotTrigger) bool {
	a.Weekdays, b.Weekdays = agentproto.NormalizeWeekdays(a.Weekdays), agentproto.NormalizeWeekdays(b.Weekdays)
	return reflect.DeepEqual(a, b)
}

// input is what the user changed, and whether there is anything.
func (ed *routineEdit) input() (in agentproto.BotRoutineSaveInput, changed bool) {
	in.ID = ed.was.ID
	if name := strings.Join(strings.Fields(ed.name), " "); name != ed.was.Name {
		in.Name, changed = &name, true
	}
	if text := strings.TrimSpace(ed.instruction); text != strings.TrimSpace(ed.was.Instruction) {
		in.Instruction, changed = &text, true
	}
	triggers := make([]agentproto.BotTrigger, 0, len(ed.triggers))
	for _, te := range ed.triggers {
		triggers = append(triggers, te.trigger())
	}
	if !slices.EqualFunc(triggers, ed.was.Triggers, sameTrigger) {
		in.Triggers, changed = triggers, true
	}
	if !sameFlow(ed.flow, ed.was.Flow) {
		// An empty one gives the routine back to the Bot.
		if in.Flow, changed = ed.flow.Clone(), true; in.Flow == nil {
			in.Flow = &agentproto.BotRoutineFlow{}
		}
	}
	return in, changed
}

// sameFlow reports whether two routines start the same Workflow, in the same
// project and with the same yes ahead.
func sameFlow(a, b *agentproto.BotRoutineFlow) bool {
	if a == nil || b == nil {
		return a == b
	}
	yes := func(f *agentproto.BotRoutineFlow) []string { return slices.Sorted(slices.Values(f.Allowed)) }
	return a.Template == b.Template && a.ProjectID == b.ProjectID && slices.Equal(yes(a), yes(b))
}

// problem says what cannot be saved yet, "" for nothing.
func (ed *routineEdit) problem(tx locales.Messages, in agentproto.BotRoutineSaveInput, now time.Time) string {
	switch {
	case in.Name != nil && *in.Name == "":
		return tx.BotsRoutineNeedsName()
	case in.Instruction != nil && *in.Instruction == "":
		return tx.BotsRoutineNeedsInstruction()
	case in.Instruction != nil && len(*in.Instruction) > agentproto.MaxBotRoutineInstruction:
		return tx.BotsRoutineTooLong()
	}
	for _, t := range in.Triggers {
		// One the user left alone was fine before, such as a moment that passed.
		if slices.ContainsFunc(ed.was.Triggers, func(old agentproto.BotTrigger) bool { return sameTrigger(old, t) }) {
			continue
		}
		if text := triggerProblem(tx, t, now); text != "" {
			return text
		}
	}
	return ""
}

func triggerProblem(tx locales.Messages, t agentproto.BotTrigger, now time.Time) string {
	least := 0
	switch t.Type {
	case agentproto.BotTriggerSchedule:
		if at, ok := agentproto.ParseScheduledISO(t.RunAt); ok && !at.After(now) {
			return tx.BotsRoutinePast()
		}
		if t.TimeOfDay == "" && t.RunAt == "" {
			least = agentproto.MinBotScheduleEveryMinutes
		}
	case agentproto.BotTriggerKongEvent:
		if len(t.Events) == 0 {
			return tx.BotsRoutineNeedsEvent()
		}
	case agentproto.BotTriggerWatch:
		least = agentproto.MinBotWatchCommandMinutes
		if t.App == "" && t.Command == "" {
			least = agentproto.MinBotWatchPageMinutes
			if u, err := url.Parse(t.URL); err != nil || u.Host == "" {
				return tx.BotsRoutineNeedsSource()
			}
		}
	}
	if t.EveryMinutes < least {
		if t.Type == agentproto.BotTriggerSchedule {
			// Looking more often is what a watch is for, at no cost.
			return tx.BotsRoutineScheduleTooOften()
		}
		return tx.BotsRoutineTooOften(least)
	}
	return ""
}

// editRoutine opens a routine's page to change it.
func (ctl *Controller) editRoutine(e agentchat.BotEntry, r agentproto.BotRoutineView) {
	ctl.showProfile(e)
	st := ctl.page(e)
	st.edit = nil
	if st.routineID != r.ID {
		st.showRoutine(r.ID)
	}
	if st.drafts[r.ID] == nil {
		st.drafts[r.ID] = editRoutine(r.BotRoutine, time.Now())
	}
	*st.place() = ui.ScrollState{}
}

// closeDraft goes back to the routine as it is saved.
func (st *pageState) closeDraft(ed *routineEdit) {
	delete(st.drafts, ed.was.ID)
}

// leaveDraft drops what the user wrote, and asks first when there is something.
func (ctl *Controller) leaveDraft(tx locales.Messages, st *pageState, ed *routineEdit) {
	if ed.saving {
		return
	}
	if _, changed := ed.input(); !changed {
		st.closeDraft(ed)
		return
	}
	ctl.confirm = confirmState{open: true, title: tx.BotsRoutineDiscardTitle(), desc: tx.BotsRoutineDiscardDesc(), label: tx.BotsRoutineDiscard(), danger: true,
		run: func(done func()) {
			st.closeDraft(ed)
			done()
		}}
}

func (ctl *Controller) saveDraft(tx locales.Messages, e agentchat.BotEntry, st *pageState, ed *routineEdit) {
	if ed.saving || e.Offline {
		return
	}
	in, changed := ed.input()
	if !changed {
		st.closeDraft(ed)
		return
	}
	if ed.err = ed.problem(tx, in, time.Now()); ed.err != "" {
		return
	}
	ed.saving = true
	ctl.host.Bots().SaveRoutineAsync(e, in, func(err error) {
		ed.saving = false
		if err != nil {
			ed.err = ctl.host.FormatError(err)
			return
		}
		st.closeDraft(ed)
	})
}

// renderRoutineEdit is the page of a routine with everything in fields.
func (ctl *Controller) renderRoutineEdit(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, ed *routineEdit) {
	off := ed.saving || e.Offline
	form := ui.Column(c.Key("bot-routine-edit-" + ed.was.ID)).FillWidth().Gap(sectionGap)
	form.OnShortcut(ui.Cmd, ui.KeyEnter, func() { ctl.saveDraft(tx, e, st, ed) })
	form.OnShortcut(0, ui.KeyEscape, func() { ctl.leaveDraft(tx, st, ed) })
	form.Children(func() {
		pagePart{key: "name", title: tx.BotsFieldName()}.render(c, p, func() {
			in := routineInput(c, p, "bot-routine-name", &ed.name, tx.BotsFieldName()).MaxLength(agentproto.MaxBotRoutineNameRunes).Disabled(off)
			if !kit.UsesTouchControls(c) && !kit.IsPhoneWorkspace(c) {
				in.AutoFocus()
			}
			if in.Changed() {
				ed.err = ""
			}
			if in.Submitted() {
				ctl.saveDraft(tx, e, st, ed)
			}
		})
		pagePart{key: "when", title: tx.BotsRoutineWhen()}.render(c, p, func() { ctl.renderTriggers(c, p, tx, ed, off) })
		pagePart{key: "what", title: tx.BotsRoutineInstruction()}.render(c, p, func() {
			// It grows with the text. The page scrolls, not the field.
			box := routineFieldBox(ui.Column(c.Key("bot-routine-instruction")), p, ed.write.Focused()).Padding(cardPad)
			box.Children(func() {
				if _, changed := ed.write.Render(c, &ed.instruction, kit.MarkdownFieldOpts{
					Theme: kit.MarkdownThemeOf(ctl.host, c, kit.MarkdownNotes, routineFieldFont(c)), Label: tx.BotsRoutineInstruction(),
					Hint: tx.BotsRoutineInstructionHint(), HintColor: p.Tertiary, Disabled: off, MinLines: 6,
				}); changed {
					ed.err = ""
				}
			})
			if !off {
				box.OnClick(ed.write.Focus)
			}
		})
		pagePart{key: "flow", title: tx.FlowTitle()}.render(c, p, func() {
			quietCard(c, "bot-routine-flow").Gap(8).Padding(cardPad).Children(func() {
				ctl.host.RenderFlowField(c, p, FlowField{ServerID: e.ServerID, Flow: ed.flow, Disabled: off, Set: func(f *agentproto.BotRoutineFlow) { ed.flow, ed.err = f, "" }})
			})
		})
	})
}

// renderRoutineSave keeps Save and Cancel in reach below the fields.
func (ctl *Controller) renderRoutineSave(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, ed *routineEdit) {
	_, _, bottom, _ := c.SafeArea()
	ui.Column(c.Key("bot-routine-save")).FillWidth().Shrink(0).Gap(10).Padding(pageEdge, pageEdge, max(pageEdge, bottom+8), pageEdge).Children(func() {
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(1).Background(p.Border)
		dialogError(c, p, "bot-routine-err", ed.err)
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			save := tx.BotsSave()
			if ed.saving {
				save = tx.BotsKeySaving()
			}
			kit.ChatButton(c, "bot-routine-cancel", tx.BotsCancel(), false).Grow(1).Basis(0).Disabled(ed.saving).
				OnClick(func() { ctl.leaveDraft(tx, st, ed) })
			kit.ChatButton(c, "bot-routine-ok", save, true).Grow(1).Basis(0).Disabled(ed.saving || e.Offline).
				OnClick(func() { ctl.saveDraft(tx, e, st, ed) })
		})
	})
}

// routineInput is a field of one line in the editor.
func routineInput(c *ui.Context, p kit.Palette, key string, value *string, label string) ui.Element {
	h := float32(34)
	if kit.IsPhoneWorkspace(c) {
		h = 44
	}
	in := ui.TextInputBase(c.Key(key), value).Label(label).FontSize(routineFieldFont(c)).TextColor(p.Text).PlaceholderColor(p.Tertiary)
	return routineFieldBox(in, p, in.Focused()).Height(h).Padding(0, cardPad)
}

func routineFieldFont(c *ui.Context) float32 {
	if kit.IsPhoneWorkspace(c) {
		return kit.FontHeading
	}
	return kit.FontBody
}

func routineFieldBox(in ui.Element, p kit.Palette, focused bool) ui.Element {
	in.FillWidth().MinWidth(0).Radius(10).Background(p.SurfaceSubtle)
	if focused {
		return in.Border(1, p.Accent.Alpha(.6))
	}
	return in.Border(1, p.Border)
}
