package issues

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// makeState is the task being written down. It stays when the dialog is closed.
type makeState struct {
	open bool
	agentproto.IssueOpen
	// home is the host ID of the computer that will keep it.
	home string
	// chat is the chat that works on it once it is made, and block the pane of a
	// new one that will.
	chat, block string
	// more keeps the dialog open for the next one.
	more, busy bool
	err        string
	// change names the task for its home, so that trying again makes it once.
	change string
	title  titleField
	text   kit.MarkdownField
}

// titleField is the box of the title. focus takes the keys to it, and missing
// says that a button was pressed which needs the title first.
type titleField struct {
	focus, missing bool
}

// newTask opens the dialog with what a group or a chat gives a task. What was
// typed before is still there.
func (ctl *Controller) newTask(o agentproto.IssueOpen) { ctl.writeDown(o, "", "", "") }

// writeDown opens the dialog for a task that home keeps, and that a chat, or the
// new one in the pane block, works on from then on. All may be empty. A task of
// no chat starts with the project the list shows, or else with the one a new
// chat would go to, so that its own chat can begin at once.
func (ctl *Controller) writeDown(o agentproto.IssueOpen, home, chat, block string) {
	st := &ctl.make
	if st.busy {
		st.open = true
		return
	}
	if o.Title != "" {
		st.Title = o.Title
	}
	if o.Description != "" {
		st.Description = o.Description
	}
	st.Project, st.Stage, st.Priority, st.Labels = o.Project, o.Stage, o.Priority, slices.Clone(o.Labels)
	switch {
	case st.Project != nil && st.Project.ID == "":
		st.Project = nil // from the group of tasks without one
	case st.Project == nil && chat == "" && block == "":
		if st.Project = ctl.filteredProject(); st.Project == nil {
			st.Project = ctl.host.NewProject()
		}
	}
	st.home, st.chat, st.block, st.err, st.title.missing, st.title.focus, st.open = home, chat, block, "", false, true, true
	if !slices.ContainsFunc(ctl.host.Devices(), func(d Device) bool { return d.Host == st.home && d.Online }) {
		st.home = ctl.FirstHome()
	}
}

// filteredProject is the project the list shows alone, or nil.
func (ctl *Controller) filteredProject() *agentproto.IssueProject {
	only := ctl.prefs().Filters[propProject]
	if len(only) != 1 || only[0] == "" {
		return nil
	}
	for _, t := range ctl.look.all {
		if projectKey(t.Project) == only[0] {
			return t.Project
		}
	}
	return nil
}

// FirstHome is the computer offered first: the one the app runs on, or on a
// phone, which keeps no tasks, the one used last.
func (ctl *Controller) FirstHome() string {
	all := ctl.host.Devices()
	first := ""
	for _, d := range all {
		switch {
		case !d.Online:
		case d.Here, d.Host == ctl.prefs().Home && !slices.ContainsFunc(all, func(o Device) bool { return o.Here }):
			return d.Host
		case first == "":
			first = d.Host
		}
	}
	return first
}

func (ctl *Controller) device(host string) (Device, bool) {
	for _, d := range ctl.host.Devices() {
		if d.Host == host {
			return d, true
		}
	}
	return Device{}, false
}

// titled says whether there is a title. Without one it goes to the title, which
// then asks for it.
func (st *makeState) titled() bool {
	if strings.TrimSpace(st.Title) != "" {
		return true
	}
	st.Title, st.title.focus, st.title.missing = "", true, true
	return false
}

// create makes the task.
func (d *pen) create() { d.write(nil) }

// handOver makes the task and opens a chat for it with a Workflow on.
func (d *pen) handOver() {
	if st := &d.ctl.make; !st.busy {
		st.titleFromText()
		d.write(d.ctl.host.StartWorkflow)
	}
}

// titleFromText takes the first line of the description for a title when there
// is none.
func (st *makeState) titleFromText() {
	if text := strings.TrimSpace(st.Description); strings.TrimSpace(st.Title) == "" && text != "" {
		line, _, _ := strings.Cut(text, "\n")
		st.Title = agentproto.ShortText(line, 80)
	}
}

// talk makes the task and opens a chat that works it out with the user: what
// they wrote so far is the first message, and one line of it is enough.
func (d *pen) talk() {
	st := &d.ctl.make
	if st.busy {
		return
	}
	first := strings.TrimSpace(strings.TrimSpace(st.Title)+"\n\n"+strings.TrimSpace(st.Description)) + "\n\n" + d.tx.IssueTalkFirst()
	st.titleFromText()
	d.write(func(e *entry) { d.ctl.host.StartChat(e, first) })
}

// write makes the task. then opens a chat for it, nil for none.
func (d *pen) write(then func(e *entry)) {
	ctl, tx, st := d.ctl, d.tx, &d.ctl.make
	if st.busy || !st.titled() {
		return
	}
	home, ok := ctl.device(st.home)
	if !ok || !home.Online {
		st.err = tx.IssueNoHome()
		return
	}
	if st.change == "" {
		st.change = agentchat.NewIssueChange()
	}
	st.busy, st.err = true, ""
	open := st.IssueOpen
	open.Title = strings.TrimSpace(open.Title)
	ctl.issues().Create(home.ServerID, st.change, open, nil, func(e *agentchat.IssueEntry, err error) {
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		ctl.choose(func(pr *prefs.TaskPreferences) { pr.Home = st.home })
		chat, block := st.chat, st.block
		st.change, st.chat, st.block = "", "", ""
		st.Title, st.Description = "", ""
		ref := e.Ref()
		switch {
		case chat != "":
			ctl.workOn(tx, chat, ref)
		case block != "":
			ctl.host.SetDraftTask(block, &ref)
		}
		if then != nil {
			st.open = false
			ctl.openTask(e.ID)
			then(e)
			return
		}
		if st.more {
			st.title.focus = true
			return
		}
		st.open = false
		// The keys go on from the new task.
		ctl.list.at, ctl.list.byKeys = e.ID, true
		if chat == "" && block == "" {
			// Next to its chat the new task shows by itself.
			ctl.madeNotice(e)
		}
	})
}

// opened is a dialog as its content finds it: a sheet on a phone or a panel
// elsewhere, and the most height there is for it.
type opened struct {
	panel ui.Element
	sheet bool
	room  func() float32
}

// dialog is a window over the page: a panel in the middle on a computer, a
// sheet from the bottom on a phone.
func (d *pen) dialog(key string, width float32, open *bool, body func(o opened)) {
	c := ui.Current()
	kit.Dialog(live.Field(func() *bool { return open }), kit.DialogOpts{
		Key: key, Width: width, Radius: 14, Ground: d.surf.PopoverBg, Edge: d.surf.PopoverBorder, Shadow: kit.DialogShadow(.30),
	}, func(panel ui.Element, room kit.DialogRoom) {
		o := opened{panel, room.Sheet, room.Height}
		if !o.sheet {
			o.room = func() float32 { return max(220, c.Size().Get().Height-160) }
		}
		body(o)
	})
}

// asks heads a dialog that asks one thing, and names it.
func (d *pen) asks(o opened, title, text string) {
	o.panel.Label(title)
	d.text(title, kit.FontHeading, kit.WeightStrong, d.p.Text)
	d.text(text, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.55))
}

// fault says what went wrong, while there is something.
func (d *pen) fault(text func() string, attrs ...s.Attr) {
	live.From(text, func(text string) {
		if text != "" {
			d.text(text, kit.FontLabel, kit.WeightRegular, d.p.Danger).Style(wide, s.LineHeight(1.5)).Style(attrs...).Selectable()
		}
	})
}

// foot has the buttons that answer a dialog, with the room at its left.
func (d *pen) foot(o opened, left float32, body func()) {
	ui.Box().Style(wide, s.Height(.5), s.Background(d.p.Text.Alpha(.10)), stays)
	foot := ui.Row().Style(wide, s.Padding(10, 12, 10, left), s.Gap(8), middle, s.Justify(s.End), stays)
	if o.sheet {
		foot.Style(s.Padding(12, 14, 20, left))
	}
	foot.Children(body)
}

// makeDialog is where a task is written down.
func (d *pen) makeDialog() {
	// Wide enough for the two ways to hand it over, "Make another one", and Create in
	// one line, in English too.
	d.dialog("issues-new", 690, &d.ctl.make.open, func(o opened) {
		o.panel.Label(d.tx.IssuesNew()).OverlayShortcut(ui.Cmd, ui.KeyEnter, d.create)
		if o.sheet {
			d.makeSheet(o)
			return
		}
		d.makePanel(o)
	})
}

// empty says that nothing is written yet.
func (st *makeState) empty() bool { return strings.TrimSpace(st.Title+st.Description) == "" }

func (st *makeState) hasTitle() bool { return strings.TrimSpace(st.Title) != "" }

func (d *pen) makePanel(o opened) {
	p, tx, st := d.p, d.tx, &d.ctl.make
	shut := func() { st.open = false }
	ui.Row().Style(wide, s.Padding(12, 12, 0, 16), s.Gap(7), middle, stays).Children(func() {
		home := ui.ButtonBase().Key("home").Style(s.Height(kit.TouchReach(24)), s.Padding(0, 6, 0, 8), s.Radius(7), s.Gap(5), middle, stays, s.Background(p.Text.Alpha(.06)), kit.Hovered(s.Background(p.Text.Alpha(.09)))).
			KeepFocus().Label(tx.IssueHome())
		home.Children(func() {
			computerIcon.DrawView(13, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
			d.line(d.madeAt(), kit.FontLabel, kit.WeightMedium, p.Text)
			kit.WSChevronDownIcon.StandardView(d.tones.Tertiary).Style(stays)
		})
		d.homePicker(home)
		forwardIcon.DrawView(8, d.tones.Tertiary, sfsymbols.Bold, true).Style(stays)
		d.line(tx.IssuesNew(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Style(s.Grow(1))
		d.iconButton("close", crossIcon, 24, 10, tx.IssueDialogClose(), d.tones.Secondary).OnClick(shut)
	})
	ui.ScrollView().Key("text").Style(wide, s.MaxHeight(func() float32 { return max(160, o.room()-150) }), s.Shrink(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(wide, s.Padding(14, 18, 12, 18), s.Gap(8)).Children(func() { d.makeFields(kit.FontTitle, kit.FontReading) })
	})
	ui.Row().Style(wide, s.Padding(0, 18, 14, 18), s.Gap(6), s.Wrap(true), middle, stays).Children(func() { d.makeChips(22, kit.FontCaption) })
	d.fault(func() string { return st.err }, s.Padding(0, 18, 12, 18), stays)
	ui.Box().Style(wide, s.Height(.5), s.Background(p.Text.Alpha(.10)), stays)
	ui.Row().Style(wide, s.Padding(10, 12, 10, 14), s.Gap(10), middle, stays).Children(func() {
		live.Show(st.alone, func() { d.talkButtons(28, kit.FontLabel) })
		ui.Spacer()
		d.toggle("more", tx.IssueMakeMore(), func() bool { return st.more }).OnClick(func() { st.more = !st.more })
		d.line(tx.IssueMakeMore(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
		d.accent("create", tx.IssueCreate(), "⌘↵", func() bool { return st.busy }, st.hasTitle).Style(s.MarginLeft(6)).OnClick(d.create)
	})
}

// madeAt names the computer that will keep the new task.
func (d *pen) madeAt() func() string {
	return live.Of(func() string { return d.ctl.host.DeviceLabel(d.ctl.make.home) })
}

// makeSheet is the same on a phone, which keeps no tasks and so says first which
// computer will.
func (d *pen) makeSheet(o opened) {
	p, tx, st, c := d.p, d.tx, &d.ctl.make, ui.Current()
	ui.Column().Style(wide, s.Padding(4, 14, 20, 14), s.Gap(8), s.MinHeight(0), s.Shrink(1)).Children(func() {
		ui.Row().Style(wide, s.Height(34), s.Padding(0, 4), middle, stays).Children(func() {
			ui.ButtonBase().Key("cancel").Style(s.Width(64), s.Height(s.Fill), middle, s.Justify(s.Start)).KeepFocus().Label(tx.IssueCancel()).
				Children(func() { d.line(tx.IssueCancel(), kit.FontHeading, kit.WeightRegular, d.tones.Secondary) }).OnClick(func() { st.open = false })
			ui.Row().Style(s.Grow(1), s.Justify(s.Center)).Children(func() {
				d.line(tx.IssuesNew(), kit.FontHeading, kit.WeightStrong, p.Text)
			})
			ui.Box().Style(s.Width(64), stays) // keeps the title in the middle
		})
		home := ui.ButtonBase().Key("home").Style(wide, s.Height(46), s.Padding(0, 12, 0, 14), s.Radius(14), s.Gap(10), middle, stays, s.Background(p.Text.Alpha(.04))).KeepFocus().Label(tx.IssueHome())
		home.Children(func() {
			d.line(tx.IssueHome(), kit.FontHeading, kit.WeightRegular, d.tones.Secondary).Style(stays)
			ui.Spacer()
			computerIcon.DrawView(15, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
			d.line(d.madeAt(), kit.FontHeading, kit.WeightMedium, p.Text).Style(s.MinWidth(0))
			live.Show(func() bool { return st.home != "" && st.home == d.ctl.prefs().Home }, func() {
				d.line(tx.IssueHomeLast(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(stays)
			})
			kit.WSChevronDownIcon.StandardView(d.tones.Tertiary).Style(stays)
		})
		d.homePicker(home)
		ui.ScrollView().Key("text").Style(wide, s.MinHeight(72), s.MaxHeight(func() float32 { return max(120, o.room()-230) }), s.Shrink(1)).Children(func() {
			ui.Column().Style(wide, s.MinHeight(168), s.Padding(8, 4, 0, 4), s.Gap(8)).Children(func() { d.makeFields(kit.FontTitle, kit.FontHeading) })
		})
		ui.Row().Style(wide, s.Padding(0, 2), s.Gap(6), s.Wrap(true), middle, stays).Children(func() { d.makeChips(30, kit.FontLabel) })
		d.fault(func() string { return st.err }, s.Padding(0, 4, 12, 4), stays)
		ui.Box().Style(wide, s.Height(.5), s.MarginTop(4), s.Background(p.Text.Alpha(.10)), stays)
		// Create stands over the keyboard, where the thumb is, and the other two
		// beside it where their names leave the room.
		label := tx.IssueCreateShort()
		words := ui.ShapeText(tx.IssueTalk()+tx.FlowHandOver(), s.Of(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightMedium)), 0).Width
		own := ui.ShapeText(label, s.Of(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong)), 0).Width
		beside := func() bool { return words+2*40+own+48+12 <= c.Size().Get().Width-28 }
		live.Show(func() bool { return st.alone() && !beside() }, func() {
			ui.Row().Style(wide, s.Wrap(true), middle, stays).Children(func() { d.talkButtons(36, kit.FontBody) })
		})
		ui.Row().Style(wide, s.Gap(4), middle, stays).Children(func() {
			live.Show(func() bool { return st.alone() && beside() }, func() { d.talkButtons(40, kit.FontHeading) })
			ui.Spacer()
			create := ui.ButtonBase().Key("create").Style(s.Height(44), s.Padding(0, 24), s.Radius(22), centre, stays, s.Background(p.Accent), s.Disabled(s.Opacity(.225))).KeepFocus().
				Label(label).Disabled(live.Of(func() bool { return st.busy || !st.hasTitle() }))
			kit.ApplyTouchPressScale(create, .96, d.still)
			create.Children(func() { d.line(label, kit.FontHeading, kit.WeightStrong, p.AccentOnSolid) }).OnClick(d.create)
		})
	})
}

// homePicker chooses the computer that keeps the new task.
func (d *pen) homePicker(anchor ui.Element) {
	st := &d.ctl.make
	d.opener(anchor, picker{key: "new:home", title: d.tx.IssueHome(), width: 240, items: func(string) []item {
		return d.homeItems(st.home, func(host string) { st.home, st.change = host, "" })
	}})
}

// homeItems lists the computers that can keep a task.
func (d *pen) homeItems(now string, pick func(host string)) []item {
	var out []item
	for _, dev := range d.ctl.host.Devices() {
		it := item{
			mark: func() { computerIcon.StandardView(d.tones.Secondary) }, label: dev.Label, check: dev.Host == now,
			off: !dev.Online, do: func() { pick(dev.Host) },
		}
		if !dev.Online {
			it.hint = d.tx.IssueDeviceAway()
		}
		out = append(out, it)
	}
	if len(out) == 0 {
		out = append(out, item{head: d.tx.IssueNoHome()})
	}
	return out
}

func (d *pen) makeFields(titleSize, textSize float32) {
	p, tx, st := d.p, d.tx, &d.ctl.make
	busy := live.Of(func() bool { return st.busy })
	missing := live.Of(func() bool { return st.title.missing })
	title := ui.TextAreaBase(live.Field(func() *string { return &st.Title })).Lines(1, 4).Placeholder(func() string {
		if missing() {
			return tx.IssueTitleFirst()
		}
		return tx.IssueTitleHint()
	})
	title.OnTextKey(func(k ui.TextKey) bool {
		// A title is one line; Return goes on to the description.
		if k.Key == ui.KeyEnter && k.Mods == 0 {
			st.text.Focus()
			return true
		}
		return false
	})
	title.Key("title").Style(wide, s.FontSize(titleSize), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.PlaceholderColor(func() s.Color {
		if missing() {
			return p.Danger
		}
		return d.tones.Tertiary
	})).Label(tx.IssueTitle()).Disabled(busy)
	live.Sync(func() {
		if strings.Contains(st.Title, "\n") {
			st.Title = strings.Join(strings.Fields(st.Title), " ")
		}
		st.title.missing = st.title.missing && st.Title == ""
		if st.title.focus && !st.busy {
			st.title.focus = false
			title.Focus()
		}
	})
	ui.Column().Style(wide).Children(func() {
		st.text.Render(live.Field(func() *string { return &st.Description }), kit.MarkdownFieldOpts{
			Theme: kit.MarkdownThemeOf(d.ctl.host, kit.MarkdownNotes, textSize),
			Label: tx.IssueText(), Hint: tx.IssueTextHint(), HintColor: d.tones.Tertiary, Disabled: busy, MinLines: 4,
		})
	})
}

// chip is a small button that shows a property and opens what it can be.
func (d *pen) chip(key string, h float32, label string, body func()) ui.Element {
	return ui.ButtonBase().Key(key).Style(s.Height(max(h, kit.TouchReach(h)-6)), s.Padding(0, h/2.6), s.Radius(h/2), s.Gap(5), middle, stays, s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.16)), lit(s.Background(d.p.Text.Alpha(.05)))).
		KeepFocus().Label(label).Children(body)
}

// makeChips are the properties of the new task.
func (d *pen) makeChips(h, font float32) {
	p, ctl, tx, st := d.p, d.ctl, d.tx, &d.ctl.make
	// tag is the value of a property, or its name in quiet words while it has
	// none.
	tag := func(name, value string) {
		word, col := value, p.Text
		if value == "" {
			word, col = name, d.tones.Secondary
		}
		d.line(word, font, kit.WeightMedium, col).Style(s.MaxWidth(180))
	}
	d.opener(d.chip("project", h, tx.IssueProject(), func() {
		live.From(func() string {
			if st.Project == nil {
				return ""
			}
			return st.Project.Name
		}, func(name string) {
			if name == "" {
				kit.AgentFolderIcon.DrawView(12, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
			} else {
				d.monogram(name, 13)
			}
			tag(tx.IssueProject(), name)
		})
	}), picker{key: "new:project", title: tx.IssueProject(), width: 260, field: tx.IssueProjectHint(), items: func(find string) []item {
		return d.projectItems(find, st.Project, func(pr *agentproto.IssueProject) {
			st.Project = pr
			if st.Stage != "" && !slices.Contains(ctl.stagesOf(pr), st.Stage) {
				st.Stage = ""
			}
		})
	}})
	d.opener(d.chip("stage", h, tx.IssueStage(), func() {
		type stage struct {
			mark
			name string
		}
		live.From(func() stage { return stage{stageMarkOf(st.Stage, ctl.stagesOf(st.Project)), st.Stage} }, func(now stage) {
			now.draw(markSide, p.Text.Alpha(.5))
			if now.name != "" {
				tag("", stageLabel(tx, now.name))
			} else {
				tag(tx.IssueStage(), "")
			}
		})
	}), picker{key: "new:stage", title: tx.IssueStage(), width: 188, items: func(string) []item {
		return append(d.stageItems(ctl.stagesOf(st.Project), st.Stage, true, func(stage string) { st.Stage = stage }), d.editStagesItem(st.Project)...)
	}})
	d.opener(d.chip("priority", h, tx.IssuePriority(), func() {
		live.From(func() string { return st.Priority }, func(now string) {
			d.bars(now)
			if now != "" {
				now = priorityLabel(tx, now)
			}
			tag(tx.IssuePriority(), now)
		})
	}), picker{key: "new:priority", title: tx.IssuePriority(), width: 188, items: func(string) []item {
		return d.priorityItems(st.Priority, true, func(v string) { st.Priority = v })
	}})
	d.opener(d.chip("labels", h, tx.IssueLabels(), func() {
		labelIcon.DrawView(11, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
		live.From(func() string { return strings.Join(st.Labels, tx.IssueListComma()) }, func(all string) { tag(tx.IssueLabels(), all) })
	}), picker{key: "new:labels", title: tx.IssueLabels(), width: 216, field: tx.IssueLabelsHint(), items: func(find string) []item {
		is := func(l string) func(string) bool { return func(o string) bool { return strings.EqualFold(o, l) } }
		return d.labelItems(find, func(l string) bool { return slices.ContainsFunc(st.Labels, is(l)) }, func(l string, on bool) {
			st.Labels = slices.DeleteFunc(slices.Clone(st.Labels), is(l))
			if on {
				st.Labels = append(st.Labels, l)
			}
		})
	}})
}

// alone says that no chat waits for the task yet, so that one can be opened.
func (st *makeState) alone() bool { return st.chat == "" && st.block == "" }

// talkButtons make the task and go on with it in a chat: to work it out with
// the user first, or with a Workflow on.
func (d *pen) talkButtons(h, font float32) {
	p, tx, st := d.p, d.tx, &d.ctl.make
	empty := live.Of(st.empty)
	button := func(key string, icon kit.IconRef, label, hint string, do func()) {
		ui.ButtonBase().Key(key).Style(s.Height(h), s.Padding(0, 10, 0, 8), s.Radius(8), s.Gap(6), middle, stays,
			s.When(empty, s.Opacity(.45)), s.When(func() bool { return !empty() }, kit.Hovered(s.Background(p.Hover)))).
			KeepFocus().Label(label).Tooltip(hint).Disabled(live.Of(func() bool { return st.busy })).Children(func() {
			ui.Box().Style(square(16)).Children(func() { icon.DrawView(13, p.Accent, sfsymbols.Medium, true) })
			d.line(label, font, kit.WeightMedium, p.Text)
		}).OnClick(do)
	}
	button("talk", kit.MessageIcon, tx.IssueTalk(), tx.IssueTalkHint(), d.talk)
	button("hand-over", kit.WorkflowIcon, tx.FlowHandOver(), tx.IssueHandOverHint(), d.handOver)
}

// accent is the button that does what a dialog is for. busy turns a wheel over
// it, and it waits until ready; both may be nil.
func (d *pen) accent(key, label, hint string, busy, ready func() bool) ui.Element {
	p := d.p
	live.Else(&busy, false)
	live.Else(&ready, true)
	b := ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(30)), s.Padding(0, 12), s.Radius(9), s.Gap(8), centre, stays, s.Background(p.Accent), kit.Hovered(s.Opacity(.9)),
		s.When(live.Of(func() bool { return !ready() }), s.Disabled(s.Opacity(.225)))).
		KeepFocus().Label(label).Disabled(live.Of(func() bool { return busy() || !ready() }))
	kit.ApplyTouchPressScale(b, .97, d.still)
	return b.Children(func() {
		kit.SpinnerOverLabel(d.line(label, kit.FontBody, kit.WeightStrong, p.AccentOnSolid), 14, p, busy)
		if hint != "" && !d.touch {
			live.Show(func() bool { return !busy() }, func() {
				d.line(hint, kit.FontCaption, kit.WeightMedium, p.AccentOnSolid.Alpha(.7))
			})
		}
	})
}

// quiet is a button beside it.
func (d *pen) quiet(key, label string) ui.Element {
	return ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(30)), s.Padding(0, 12), s.Radius(9), centre, stays, s.Background(d.p.Text.Alpha(.06)), lit(s.Background(d.p.Text.Alpha(.10)))).
		KeepFocus().Label(label).Children(func() { d.line(label, kit.FontBody, kit.WeightMedium, d.p.Text) })
}
