package settings

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The editor makes a scheduled task or changes one: on the left what it is
// called, when it runs and what it is asked, and beside that where and with
// what. A window without the room, and a phone, have it all in one column.

// editorPen draws the editor for one frame.
type editorPen struct {
	*schedulePen
	ed *SchedTaskEditorModalState
	// draft is what is being written, and bad what is wrong with it once the
	// user tried to save it.
	draft *ScheduledTaskDraft
	bad   draftProblem
	// off is set while it is being saved.
	off bool
}

const (
	editorSide = 292 // the width of the column at the side
	editorHead = 46
	editorFoot = 53
)

func (s *Controller) scheduledTaskEditorDialog(c *ui.Context, p kit.Palette) {
	ed := &s.SchedTasks.EditorUI
	e := &editorPen{schedulePen: s.windowPen(c, p), ed: ed, draft: &ed.Draft, off: ed.EditorSaving}
	shut := func() {
		switch {
		case ed.EditorSaving:
		case ed.Picker.Open:
			ed.Picker.Close()
		default:
			ed.EditorOpen, ed.EditorErr = false, ""
		}
	}
	e.window(c, scheduleWindow{key: "sched-task-editor", open: &ed.EditorOpen, width: 920, height: 640, held: ed.EditorSaving, shut: shut, escape: shut}, func(room windowRoom) {
		c.OnShortcut(ui.Cmd, ui.KeyEnter, func() {
			if !ed.EditorSaving {
				s.submitScheduledTaskEditor(e.tx)
			}
		})
		if ed.tried {
			e.bad = e.draft.problem(e.tx, e.now)
			ed.EditorErr, ed.tried = e.bad.text, e.bad.text != ""
		}
		if ed.goTo == draftRules || ed.goTo == draftRepeats {
			e.open(ed.goTo, true)
		}
		e.draft.DevicePlacement.SelectHost(e.draft.ServerID)
		s.syncScheduledTaskModelDevice(e.draft)
		if room.sheet {
			e.sheet(c, room, shut)
		} else {
			e.panel(c, room, shut)
		}
		ed.goTo = draftElsewhere
		if e.off {
			return
		}
		if _, bad := e.draft.schedule(e.tx, e.now); bad.text == "" {
			c.After(e.now.Truncate(minuteStep).Add(minuteStep).Sub(e.now)) // the next run comes closer
		}
	})
}

// here says that the window goes to el, which has the part.
func (e *editorPen) here(part draftPart, el ui.Element) {
	if e.ed.goTo == part {
		el.ScrollIntoView()
	}
}

// wrong marks the box of the part that something is wrong with.
func (e *editorPen) wrong(part draftPart, box ui.Element) {
	if part != draftElsewhere && e.bad.part == part {
		box.Border(1.25, e.p.Danger.Alpha(.7))
	}
}

func (e *editorPen) windowTitle() string {
	if e.draft.EditingID != "" {
		return e.tx.SchedTaskEditorEditTitle()
	}
	return e.tx.SchedTaskEditorNewTitle()
}

func (e *editorPen) saveLabel() string {
	switch {
	case e.off:
		return e.tx.SchedTaskSavingAction()
	case e.draft.EditingID != "":
		return e.tx.SchedTaskSaveAction()
	}
	return e.tx.SchedTaskCreateAction()
}

func (e *editorPen) panel(c *ui.Context, room windowRoom, shut func()) {
	wide := room.width >= 760
	ui.Row(c.Key("head")).FillWidth().Height(editorHead).Padding(0, 12, 0, 20).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
		if e.computer(c, false) {
			kit.WSChevronRightIcon.DrawView(c, 8, e.tertiary, sfsymbols.Bold, true).Shrink(0)
		}
		e.text(c, e.windowTitle(), kit.FontBody, kit.WeightStrong, e.p.Text).Grow(1).MinWidth(0)
		e.iconButton(c, "sched-ed-close", kit.CloseIcon, e.tx.IssueDialogClose()).OnClick(shut)
	})
	ui.Row(c.Key("body")).FillWidth().Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Scroll(c.Key("sched-task-editor-scroll")).TrackScroll(&e.ed.EditorScroll).Grow(1).MinWidth(0).FillHeight().Children(func() {
			ui.Column(c).FillWidth().MinHeight(room.height-editorHead-editorFoot-1).Padding(6, 20, 14, 20).Gap(16).Children(func() {
				e.name(c)
				e.when(c)
				e.prompt(c, !wide)
				if !wide {
					e.line(c, "fields-line")
					e.fields(c)
				}
			})
		})
		if wide {
			ui.Box(c.Key("side-line")).Width(.5).Background(e.p.Text.Alpha(.10)).Shrink(0)
			ui.Scroll(c.Key("side")).Width(editorSide).Shrink(0).FillHeight().Background(e.p.Text.Alpha(.02)).Children(func() {
				ui.Column(c).FillWidth().Padding(12, 16, 16, 16).Gap(10).Children(func() { e.fields(c) })
			})
		}
	})
	e.trouble(c, 20)
	e.line(c, "foot-line")
	ui.Row(c.Key("foot")).FillWidth().Height(editorFoot).Padding(0, 16, 0, 20).Gap(9).AlignItems(ui.Center).Shrink(0).Children(func() {
		e.enabled(c)
		ui.Spacer(c)
		kit.SettingsButton(c, "sched-ed-cancel", e.p, e.tx.SchedTaskCancelAction()).Height(29).Disabled(e.off).OnClick(shut)
		kit.SettingsPrimaryButton(c, "sched-ed-save", e.p, e.saveLabel()).Height(29).Tooltip("⌘↵").Disabled(e.off).OnClick(func() { e.s.submitScheduledTaskEditor(e.tx) })
	})
}

// sheet is the same on a phone, with its buttons at the top.
func (e *editorPen) sheet(c *ui.Context, room windowRoom, shut func()) {
	ui.Row(c.Key("head")).FillWidth().Height(44).Padding(0, 18).AlignItems(ui.Center).Shrink(0).Children(func() {
		word := func(key, label string, weight int, tone ui.Color, at ui.Align, fn func()) {
			ui.ButtonBase(c.Key(key)).Width(72).FillHeight().AlignItems(ui.Center).Justify(at).Shrink(0).KeepFocus().Label(label).Disabled(e.off).
				Children(func() { e.text(c, label, kit.FontHeading, weight, tone) }).OnClick(fn)
		}
		word("sched-ed-cancel", e.tx.SchedTaskCancelAction(), kit.WeightRegular, e.secondary, ui.Start, shut)
		ui.Row(c.Key("title")).Grow(1).MinWidth(0).Justify(ui.Center).Children(func() {
			e.text(c, e.windowTitle(), kit.FontHeading, kit.WeightStrong, e.p.Text)
		})
		word("sched-ed-save", e.saveLabel(), kit.WeightStrong, e.p.Accent, ui.End, func() { e.s.submitScheduledTaskEditor(e.tx) })
	})
	e.trouble(c, 18)
	ui.Scroll(c.Key("sched-task-editor-scroll")).TrackScroll(&e.ed.EditorScroll).FillWidth().MaxHeight(room.height + 60).Shrink(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(6, 18, 24, 18).Gap(16).Children(func() {
			e.computer(c, true)
			e.name(c)
			e.when(c)
			e.line(c, "prompt-line")
			e.prompt(c, true)
			e.line(c, "fields-line")
			e.fields(c)
			e.line(c, "enabled-line")
			ui.Row(c.Key("on")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() { e.enabled(c) })
		})
	})
}

// trouble says why the draft is not saved, unless its field does.
func (e *editorPen) trouble(c *ui.Context, side float32) {
	if e.ed.EditorErr == "" || e.bad.part == draftTitle || e.bad.part == draftWhen || e.bad.part == draftPrompt {
		return
	}
	ui.Row(c.Key("trouble")).FillWidth().Padding(8, side).Gap(8).AlignItems(ui.Center).Shrink(0).Background(e.p.Danger.Alpha(.08)).Children(func() {
		kit.StatusErrorIcon.DrawView(c, 13, e.p.Danger, sfsymbols.Medium, true).Shrink(0)
		ui.Text(c, e.ed.EditorErr).FontSize(kit.FontLabel).TextColor(e.p.Danger).Grow(1).MinWidth(0).Selectable()
	})
}

func (e *editorPen) enabled(c *ui.Context) {
	touch := kit.UsesTouchControls(c)
	about := func() {
		e.text(c, e.tx.SchedTaskFieldEnabled(), kit.FontBody, kit.WeightMedium, e.p.Text).Shrink(0)
		e.text(c, e.tx.SchedTaskFieldEnabledDesc(), kit.FontLabel, kit.WeightRegular, e.tertiary).MinWidth(0)
	}
	if touch {
		ui.Column(c.Key("enabled")).Grow(1).MinWidth(0).Gap(2).Children(about)
	}
	kit.SettingsSwitchKeyed(c.Key("sched-ed-enabled"), &e.draft.Enabled).Label(e.tx.SchedTaskFieldEnabled()).Disabled(e.off).Shrink(0)
	if !touch {
		about()
	}
}

// computer names the computer that keeps the task, where there are several. A
// new task can go to another one. It reports whether there is a name.
func (e *editorPen) computer(c *ui.Context, row bool) bool {
	s, sid := e.s, kit.NormalizeServerID(e.draft.ServerID)
	all := s.host.ScheduledTasksServerIDs()
	if sid != "" && !slices.Contains(all, sid) {
		all = append(slices.Clone(all), sid)
	}
	if len(all) < 2 {
		return false
	}
	name, fixed := s.SettingsTargetLabel(e.tx, sid), e.draft.EditingID != "" || e.off
	var b ui.Element
	if fixed {
		b = ui.Row(c.Key("sched-ed-server-name")).AlignItems(ui.Center)
	} else {
		b = ui.ButtonBase(c.Key("sched-ed-server")).AlignItems(ui.Center).Label(e.tx.SchedTaskFieldSavedOn() + ": " + name).KeepFocus().FocusRing(false)
	}
	if row {
		b.FillWidth().Height(44).Padding(0, 12, 0, 14).Radius(12).Gap(10).Background(e.p.Text.Alpha(.04))
	} else {
		b.Height(24).Padding(0, 6).Margin(0, 0, 0, -6).Radius(7).Gap(5).MaxWidth(240).Shrink(1).MinWidth(0).Tooltip(e.tx.SchedTaskFieldSavedOn())
		if !fixed && (b.Pressed() || kit.TouchHover(c, b)) {
			b.Background(e.p.Hover)
		}
	}
	b.Children(func() {
		if row {
			e.text(c, e.tx.SchedTaskFieldSavedOn(), kit.FontHeading, kit.WeightRegular, e.secondary).Shrink(0)
			ui.Spacer(c)
			e.text(c, name, kit.FontHeading, kit.WeightMedium, e.p.Text).Shrink(1).MinWidth(0)
		} else {
			kit.WSDeviceIcon.DrawView(c, 13, e.secondary, sfsymbols.Medium, true).Shrink(0)
			e.text(c, name, kit.FontBody, kit.WeightMedium, e.secondary).Shrink(1).MinWidth(0)
		}
		if !fixed {
			kit.WSChevronDownIcon.DrawView(c, 8, e.tertiary, sfsymbols.Bold, true).Shrink(0)
		}
	})
	if !fixed {
		s.host.AttachMenuButtonLazy(c, e.p, b, "sched-ed-server-menu", e.tx.SchedTaskFieldSavedOn(), func() []ContextActionItem {
			items := make([]ContextActionItem, len(all))
			for i, id := range all {
				items[i] = ContextActionItem{Label: s.SettingsTargetLabel(e.tx, id), Checked: id == sid, Run: func() { s.keepScheduleOn(id) }}
			}
			return items
		})
	}
	return true
}

// keepScheduleOn has another computer keep the new task. What was picked of the
// one before is not there.
func (s *Controller) keepScheduleOn(serverID string) {
	ed := &s.SchedTasks.EditorUI
	d := &ed.Draft
	if d.ServerID == serverID {
		return
	}
	d.ServerID, d.ProjectID, d.SessionID = serverID, "", ""
	d.DevicePlacement.SelectHost(serverID)
	if projs := s.host.ProjectsOnServer(serverID); len(projs) > 0 {
		_, d.ProjectID = kit.SplitServerEntityID(projs[0].ID)
	}
	d.Model, d.Effort, d.ServiceTier = "", "", ""
	ed.Picker.Close()
	s.host.EnsureScheduledTaskModelCatalogsAsync(serverID)
}

// name is the box of the task's name.
func (e *editorPen) name(c *ui.Context) {
	d := e.draft
	hint, tone := e.tx.SchedTaskFieldNamePlaceholder(), e.tertiary
	if e.bad.part == draftTitle {
		hint, tone = e.bad.text, e.p.Danger
	}
	box := ui.TextAreaBase(c.Key("sched-ed-title"), &d.Title).Bind(&e.ed.title).FillWidth().Lines(1, 3).Shrink(0).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).
		TextColor(e.p.Text).Placeholder(hint).PlaceholderColor(tone).Label(e.tx.SchedTaskFieldName()).Disabled(e.off)
	box.OnTextKey(func(k ui.TextKey) bool {
		// A name is one line; Return goes on to the prompt.
		if k.Key == ui.KeyEnter && k.Mods == 0 {
			e.ed.prompt.Focus(c)
			return true
		}
		return false
	})
	d.Title = oneLine(d.Title)
	if d.EditingID == "" && !kit.UsesTouchControls(c) {
		box.AutoFocus()
	}
	e.here(draftTitle, box)
	if e.ed.goTo == draftTitle {
		e.ed.title.Focus(c)
	}
}

// prompt is what the agent is asked. It takes the room that is left, or as much
// as its text needs.
func (e *editorPen) prompt(c *ui.Context, grows bool) {
	part := ui.Column(c.Key("prompt")).FillWidth().Gap(6)
	if !grows {
		part.Grow(1).Basis(0).MinHeight(170)
	}
	part.Children(func() {
		e.caption(c, e.tx.SchedTaskFieldPrompt()).Shrink(0)
		if e.draft.ScheduleModeIdx == scheduleModeWebhook {
			ui.Text(c, e.tx.SchedTaskWebhookPlaceholderHint()).FontSize(kit.FontLabel).LineHeight(1.5).TextColor(e.tertiary).Shrink(0)
		}
		hint, tone := e.tx.SchedTaskFieldPromptPlaceholder(), e.tertiary
		if e.bad.part == draftPrompt {
			hint, tone = e.bad.text, e.p.Danger
		}
		box := ui.TextAreaBase(c.Key("sched-ed-prompt"), &e.draft.Prompt).Bind(&e.ed.prompt).FillWidth().FontSize(kit.FontReading).LineHeight(1.55).
			TextColor(e.p.Text).Placeholder(hint).PlaceholderColor(tone).Label(e.tx.SchedTaskFieldPrompt()).Disabled(e.off)
		if grows {
			box.Lines(5, 14)
		} else {
			box.Grow(1).Basis(0).MinHeight(0)
		}
		if !e.ed.begun {
			e.ed.begun = true
			box.SetTextSelection(0, 0) // a box shows where its caret is, which starts at the end
		}
		e.here(draftPrompt, box)
		if e.ed.goTo == draftPrompt {
			e.ed.prompt.Focus(c)
		}
	})
}

func (e *editorPen) field(c *ui.Context, label string, content func()) {
	e.s.schedEditorField(c, e.p, label, content)
}

// hint explains a field below it.
func (e *editorPen) hint(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(kit.FontCaption).LineHeight(1.45).TextColor(e.tertiary)
}

func (s *Controller) schedEditorField(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
		content()
	})
}

// scheduleModeNames are the kinds of schedules, in the order of the modes.
func scheduleModeNames(tx locales.Messages) []string {
	return []string{tx.SchedTaskModeFixed(), tx.SchedTaskModeOnce(), tx.SchedTaskModeInterval(), tx.SchedTaskModeWebhook()}
}
