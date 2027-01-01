package settings

import (
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The editor makes a scheduled task or changes one: on the left what it is
// called, when it runs and what it is asked, and beside that where and with
// what. A window without the room, and a phone, have it all in one column.

// editorPen draws the editor.
type editorPen struct {
	*schedulePen
	ed *SchedTaskEditorModalState
	// draft is what is being written, and bad what is wrong with it once the
	// user tried to save it.
	draft *ScheduledTaskDraft
	bad   func() draftProblem
	// off tells while it is being saved.
	off  func() bool
	shut func()
}

const (
	editorSide = 292 // the width of the column at the side
	editorHead = 46
	editorFoot = 53
)

func (s *Controller) scheduledTaskEditorDialog(p kit.Palette) {
	ed := &s.SchedTasks.EditorUI
	e := &editorPen{schedulePen: s.schedulePen(p), ed: ed, draft: &ed.Draft}
	e.off = live.Of(func() bool { return ed.EditorSaving })
	e.shut = func() {
		switch {
		case ed.EditorSaving:
		case ed.Picker.Open:
			ed.Picker.Close()
		default:
			ed.EditorOpen, ed.EditorErr = false, ""
		}
	}
	e.window(scheduleWindow{key: "sched-task-editor", open: &ed.EditorOpen, opened: &ed.opened, width: 920, height: 640, shut: e.shut}, func(room windowRoom) {
		e.now = scheduleClock(func(time.Time) bool { return true }) // the next run comes closer
		e.bad = live.Memo(func() draftProblem {
			if !ed.tried {
				return draftProblem{}
			}
			return e.draft.problem(e.tx, e.now())
		})
		live.Sync(e.follow)
		ui.Shortcut(ui.Cmd, ui.KeyEnter, e.save)
		if room.sheet {
			e.sheet(room)
		} else {
			e.panel(room)
		}
	})
}

// follow keeps the draft fit to be shown, whatever changed it.
func (e *editorPen) follow() {
	ed, d := e.ed, e.draft
	if ed.tried {
		bad := e.bad()
		ed.EditorErr, ed.tried = bad.text, bad.text != ""
	}
	if ed.goTo == draftRules || ed.goTo == draftRepeats {
		e.open(ed.goTo, true)
	}
	if (ed.EditorSaving || e.bound()) && ed.Picker.Open {
		ed.Picker.Close()
	}
	d.Title = oneLine(d.Title)
	d.DevicePlacement.SelectHost(d.ServerID)
	e.s.syncScheduledTaskModels(d)
}

func (e *editorPen) save() {
	if !e.ed.EditorSaving {
		e.s.submitScheduledTaskEditor(e.tx)
	}
}

// here has the window go to el, which has the part, once it is asked to.
func (e *editorPen) here(part draftPart, el ui.Element, arrive func()) {
	live.Sync(func() {
		if e.ed.goTo != part {
			return
		}
		e.ed.goTo = draftElsewhere
		el.ScrollIntoView(ui.ScrollIntoViewOptions{})
		if arrive != nil {
			arrive()
		}
	})
}

// wrong marks the box of the part while something is wrong with it.
func (e *editorPen) wrong(part draftPart, box ui.Element) {
	width, color := style.BorderWidth(1.25), style.BorderColor(e.p.Danger.Alpha(.7))
	box.Style(style.When(func() bool { return e.bad().part == part }, width, color, style.Hover(width, color), style.Focused(width, color)))
}

func (e *editorPen) windowTitle() string {
	if e.draft.EditingID != "" {
		return e.tx.SchedTaskEditorEditTitle()
	}
	return e.tx.SchedTaskEditorNewTitle()
}

func (e *editorPen) saveLabel() string {
	switch {
	case e.off():
		return e.tx.SchedTaskSavingAction()
	case e.draft.EditingID != "":
		return e.tx.SchedTaskSaveAction()
	}
	return e.tx.SchedTaskCreateAction()
}

func (e *editorPen) panel(room windowRoom) {
	ui.Row().Key("head").Style(style.Width(style.Fill), style.Height(editorHead), style.Padding(0, 12, 0, 20), style.Gap(7), style.NoShrink(true)).Children(func() {
		live.Show(e.severalComputers, func() {
			e.computer(false)
			kit.WSChevronRightIcon.DrawView(8, e.tertiary, sfsymbols.Bold, true).Style(style.NoShrink(true))
		})
		e.text(e.windowTitle(), kit.FontBody, kit.WeightStrong, e.p.Text).Style(style.Grow(1), style.MinWidth(0))
		e.iconButton("sched-ed-close", kit.CloseIcon, e.tx.IssueDialogClose()).OnClick(e.shut)
	})
	ui.Row().Key("body").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
		live.From(func() bool { return room.width() >= 760 }, func(wide bool) {
			bottom := float32(14)
			if wide {
				bottom = 0 // the prompt ends there, and goes on under the line
			}
			ui.ScrollView().Key("sched-task-editor-scroll").TrackScroll(e.ed.EditorScroll).Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
				least := func() float32 { return room.height() - editorHead - editorFoot - 1 }
				ui.Column().Style(style.Width(style.Fill), style.MinHeight(least), style.Padding(6, 20, bottom, 20), style.Gap(16)).Children(func() {
					e.name()
					e.when()
					e.prompt(!wide)
					if !wide {
						e.line(windowLine)
						e.fields()
					}
				})
			})
			if wide {
				ui.Box().Style(style.Width(.5), style.Background(e.p.Text.Alpha(windowLine)), style.NoShrink(true))
				ui.ScrollView().Key("side").Style(style.Width(editorSide), style.NoShrink(true), style.Height(style.Fill), style.Background(e.p.Text.Alpha(.02))).Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.Padding(12, 16, 16, 16), style.Gap(10)).Children(e.fields)
				})
			}
		})
	})
	e.trouble(20)
	e.line(windowLine)
	ui.Row().Key("foot").Style(style.Width(style.Fill), style.Height(editorFoot), style.Padding(0, 16, 0, 20), style.Gap(9), style.NoShrink(true)).Children(func() {
		e.enabled()
		ui.Spacer()
		kit.SettingsButton("sched-ed-cancel", e.p, e.tx.SchedTaskCancelAction()).Style(style.Height(29)).Disabled(e.off).OnClick(e.shut)
		kit.SettingsPrimaryButton("sched-ed-save", e.p, e.saveLabel).Style(style.Height(29)).Tooltip("⌘↵").Disabled(e.off).OnClick(e.save)
	})
}

// sheet is the same on a phone, with its buttons at the top.
func (e *editorPen) sheet(room windowRoom) {
	ui.Row().Key("head").Style(style.Width(style.Fill), style.Height(44), style.Padding(0, 18), style.NoShrink(true)).Children(func() {
		word := func(key string, label func() string, weight int, tone style.Color, at style.Alignment, run func()) {
			ui.ButtonBase().Key(key).Style(style.Width(72), style.Height(style.Fill), style.Justify(at), style.NoShrink(true)).KeepFocus().Label(label).Disabled(e.off).
				Children(func() { e.text(label, kit.FontHeading, weight, tone) }).OnClick(run)
		}
		word("sched-ed-cancel", e.tx.SchedTaskCancelAction, kit.WeightRegular, e.secondary, style.Start, e.shut)
		ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Justify(style.Center)).Children(func() {
			e.text(e.windowTitle(), kit.FontHeading, kit.WeightStrong, e.p.Text)
		})
		word("sched-ed-save", e.saveLabel, kit.WeightStrong, e.p.Accent, style.End, e.save)
	})
	e.trouble(18)
	ui.ScrollView().Key("sched-task-editor-scroll").TrackScroll(e.ed.EditorScroll).Style(style.Width(style.Fill), style.MaxHeight(room.height), style.Shrink(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(6, 18, 24, 18), style.Gap(16)).Children(func() {
			live.Show(e.severalComputers, func() { e.computer(true) })
			e.name()
			e.when()
			e.line(windowLine)
			e.prompt(true)
			e.line(windowLine)
			e.fields()
			e.line(windowLine)
			ui.Row().Style(style.Width(style.Fill), style.Gap(10)).Children(e.enabled)
		})
	})
}

// trouble says why the draft is not saved, unless its field does.
func (e *editorPen) trouble(side float32) {
	why := live.Of(func() string {
		switch e.bad().part {
		case draftTitle, draftWhen, draftPrompt:
			return ""
		}
		return e.ed.EditorErr
	})
	ui.Show(func() bool { return why() != "" }, func() {
		ui.Row().Key("trouble").Style(style.Width(style.Fill), style.Padding(8, side), style.Gap(8), style.NoShrink(true), style.Background(e.p.Danger.Alpha(.08))).Children(func() {
			kit.StatusErrorIcon.DrawView(13, e.p.Danger, sfsymbols.Medium, true).Style(style.NoShrink(true))
			ui.Text(why).Style(style.FontSize(kit.FontLabel), style.TextColor(e.p.Danger), style.Grow(1), style.MinWidth(0)).Selectable()
		})
	})
}

func (e *editorPen) enabled() {
	touch := kit.UsesTouchControls()
	about := func() {
		e.text(e.tx.SchedTaskFieldEnabled(), kit.FontBody, kit.WeightMedium, e.p.Text).Style(style.NoShrink(true))
		e.text(e.tx.SchedTaskFieldEnabledDesc(), kit.FontLabel, kit.WeightRegular, e.tertiary).Style(style.MinWidth(0))
	}
	if touch {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(about)
	}
	e.switchFor("sched-ed-enabled", e.tx.SchedTaskFieldEnabled(), &e.draft.Enabled)
	if !touch {
		about()
	}
}

// switchFor turns a part of the draft on and off.
func (e *editorPen) switchFor(key, label string, value *bool) {
	kit.SettingsSwitch(live.Field(func() *bool { return value })).Key(key).Label(label).Disabled(e.off).Style(style.NoShrink(true))
}

// computers are those that can keep the task.
func (e *editorPen) computers() []string {
	all, sid := e.s.host.ScheduledTasksServerIDs(), kit.NormalizeServerID(e.draft.ServerID)
	if sid != "" && !slices.Contains(all, sid) {
		all = append(slices.Clone(all), sid)
	}
	return all
}

func (e *editorPen) severalComputers() bool { return len(e.computers()) > 1 }

// computer names the computer that keeps the task, in a row of its own or in
// the head of the window. A new task can go to another one.
func (e *editorPen) computer(row bool) {
	type keeper struct {
		name  string
		fixed bool
	}
	s := e.s
	live.From(func() keeper {
		return keeper{s.SettingsTargetLabel(e.tx, kit.NormalizeServerID(e.draft.ServerID)), e.draft.EditingID != "" || e.off()}
	}, func(on keeper) {
		var b ui.Element
		if on.fixed {
			b = ui.Row().Key("sched-ed-server-name")
		} else {
			b = ui.ButtonBase().Key("sched-ed-server").Label(e.tx.SchedTaskFieldSavedOn() + ": " + on.name).KeepFocus().FocusRing(false)
		}
		if row {
			b.Style(style.Width(style.Fill), style.Height(44), style.Padding(0, 12, 0, 14), style.Radius(12), style.Gap(10), style.Background(e.p.Text.Alpha(.04)))
		} else {
			b.Style(style.Height(24), style.Padding(0, 6), style.MarginLeft(-6), style.Radius(7), style.Gap(5), style.MaxWidth(240), style.Shrink(1), style.MinWidth(0)).Tooltip(e.tx.SchedTaskFieldSavedOn())
			if !on.fixed {
				b.Style(kit.Hovered(style.Background(e.p.Hover)), style.Pressed(style.Background(e.p.Hover)))
			}
		}
		b.Children(func() {
			if row {
				e.text(e.tx.SchedTaskFieldSavedOn(), kit.FontHeading, kit.WeightRegular, e.secondary).Style(style.NoShrink(true))
				ui.Spacer()
				e.text(on.name, kit.FontHeading, kit.WeightMedium, e.p.Text).Style(style.Shrink(1), style.MinWidth(0))
			} else {
				kit.WSDeviceIcon.DrawView(13, e.secondary, sfsymbols.Medium, true).Style(style.NoShrink(true))
				e.text(on.name, kit.FontBody, kit.WeightMedium, e.secondary).Style(style.Shrink(1), style.MinWidth(0))
			}
			if !on.fixed {
				kit.WSChevronDownIcon.DrawView(8, e.tertiary, sfsymbols.Bold, true).Style(style.NoShrink(true))
			}
		})
		if on.fixed {
			return
		}
		s.host.AttachAdaptiveMenuButtonLazy(e.p, b, "sched-ed-server-menu", e.tx.SchedTaskFieldSavedOn(), func() (items []kit.ActionSheetItem) {
			for _, id := range e.computers() {
				items = append(items, kit.ActionSheetItem{
					Label: s.SettingsTargetLabel(e.tx, id), Checked: id == kit.NormalizeServerID(e.draft.ServerID), Run: func() { s.keepScheduleOn(id) },
				})
			}
			return items
		})
	})
}

// keepScheduleOn has another computer keep the new task. What was picked of the
// one before is not there.
func (s *Controller) keepScheduleOn(serverID string) {
	ed := &s.SchedTasks.EditorUI
	d := &ed.Draft
	if d.ServerID == serverID {
		return
	}
	d.ServerID, d.ProjectID, d.SessionID, d.Flow = serverID, "", "", nil
	d.DevicePlacement.SelectHost(serverID)
	if projs := s.host.ProjectsOnServer(serverID); len(projs) > 0 {
		_, d.ProjectID = kit.SplitServerEntityID(projs[0].ID)
	}
	s.syncScheduledTaskModels(d)
}

// name is the box of the task's name.
func (e *editorPen) name() {
	d := e.draft
	missing := func() bool { return e.bad().part == draftTitle }
	box := ui.TextAreaBase(live.Field(func() *string { return &d.Title })).Lines(1, 3).Placeholder(func() string {
		if missing() {
			return e.bad().text
		}
		return e.tx.SchedTaskFieldNamePlaceholder()
	})
	box.OnTextKey(func(k ui.TextKey) bool {
		// A name is one line; Return goes on to the prompt.
		if k.Key == ui.KeyEnter && k.Mods == 0 {
			e.ed.prompt.Focus()
			return true
		}
		return false
	})
	box.Key("sched-ed-title").Label(e.tx.SchedTaskFieldName()).Disabled(e.off).Style(style.Width(style.Fill), style.NoShrink(true), style.FontSize(kit.FontTitle), style.FontWeight(kit.WeightStrong), style.TextColor(e.p.Text),
		style.PlaceholderColor(func() style.Color {
			if missing() {
				return e.p.Danger
			}
			return e.tertiary
		}))
	if d.EditingID == "" && !kit.UsesTouchControls() {
		box.AutoFocus()
	}
	e.here(draftTitle, box.Element, func() { box.Focus() })
}

// promptLines is how many lines of the prompt show where it has no room of its
// own.
const promptLines = 14

// prompt is what the agent is asked, formatted as it is written. It takes the
// room that is left, or as much as its text needs.
func (e *editorPen) prompt(grows bool) {
	part := ui.Column().Key("prompt").Style(style.Width(style.Fill), style.Gap(6))
	if !grows {
		part.Style(style.Grow(1), style.Basis(0), style.MinHeight(170))
	}
	part.Children(func() {
		e.caption(e.tx.SchedTaskFieldPrompt()).Style(style.NoShrink(true))
		live.Show(func() bool { return e.draft.ScheduleModeIdx == scheduleModeWebhook }, func() {
			ui.Text(e.tx.SchedTaskWebhookPlaceholderHint()).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.5), style.TextColor(e.tertiary), style.NoShrink(true))
		})
		o := kit.MarkdownFieldOpts{
			Theme: kit.MarkdownThemeOf(e.s.host, kit.MarkdownNotes, kit.FontReading), Label: e.tx.SchedTaskFieldPrompt(), Hint: e.tx.SchedTaskFieldPromptPlaceholder(), HintColor: e.tertiary,
			Wrong: func() string {
				if bad := e.bad(); bad.part == draftPrompt {
					return bad.text
				}
				return ""
			}, WrongColor: e.p.Danger,
			Disabled: e.off, Fill: !grows,
		}
		if grows {
			o.MinLines, o.MaxLines = 5, promptLines
		}
		field := &e.ed.prompt
		e.here(draftPrompt, field.Render(live.Field(func() *string { return &e.draft.Prompt }), o), field.Focus)
	})
}

func (e *editorPen) field(label string, content func()) { labeledBy(4, e.p, label, content) }

// hint explains a field below it.
func (e *editorPen) hint(text string) {
	ui.Text(text).Style(style.FontSize(kit.FontCaption), style.LineHeight(1.45), style.TextColor(e.tertiary))
}

// scheduleModeNames are the kinds of schedules, in the order of the modes.
func scheduleModeNames(tx locales.Messages) []string {
	return []string{tx.SchedTaskModeFixed(), tx.SchedTaskModeOnce(), tx.SchedTaskModeInterval(), tx.SchedTaskModeWebhook()}
}
