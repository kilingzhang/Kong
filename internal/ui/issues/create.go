package issues

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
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
	ref            ui.Ref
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

// dialog is a window over the page: a panel in the middle on a computer, a
// sheet from the bottom on a phone.
func (d *pen) dialog(c *ui.Context, key string, open *bool, width float32, shut func(), body func(sheet bool, maxH float32)) {
	kit.DialogBase(c.Key(key), open, func(backdrop, panel ui.Element) {
		scrim := kit.AdaptiveDialogScrimAlpha(d.th.Dark)
		backdrop.Background(ui.Hex("#000000").Alpha(scrim))
		sheet, maxH := d.ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, width)
		panel.Column().Background(d.surf.PopoverBg).Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, .30)).Clip()
		d.ctl.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: d.surf.PopoverBorder, DesktopRadius: 14})
		if d.ctl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: key, Sheet: sheet, Open: open, OnDismiss: shut, BaseAlpha: scrim, BorderColor: d.surf.PopoverBorder,
		}) {
			return
		}
		if !sheet {
			_, winH := c.Size()
			maxH = max(220, winH-160)
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, shut)
			body(sheet, maxH)
		})
	})
}

// makeDialog is where a task is written down.
func (d *pen) makeDialog(c *ui.Context) {
	st := &d.ctl.make
	shut := func() { st.open = false }
	// Wide enough for the two ways to hand it over, "Make another one", and Create in
	// one line, in English too.
	d.dialog(c, "issues-new", &st.open, 690, shut, func(sheet bool, maxH float32) {
		c.OnShortcut(ui.Cmd, ui.KeyEnter, d.create)
		if sheet {
			d.makeSheet(c, shut, maxH)
			return
		}
		d.makePanel(c, shut, maxH)
	})
}

func (d *pen) makePanel(c *ui.Context, shut func(), maxH float32) {
	p, st := d.p, &d.ctl.make
	ui.Row(c.Key("head")).FillWidth().Padding(12, 12, 0, 16).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
		home := ui.ButtonBase(c.Key("home")).Height(d.reach(24)).Padding(0, 6, 0, 8).Radius(7).Gap(5).AlignItems(ui.Center).Shrink(0).
			KeepFocus().Label(d.tx.IssueHome()).Background(p.Text.Alpha(.06))
		if kit.TouchHover(c, home) {
			home.Background(p.Text.Alpha(.09))
		}
		home.Children(func() {
			computerIcon.DrawView(c, 13, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
			d.line(c, d.ctl.host.DeviceLabel(st.home), kit.FontLabel, kit.WeightMedium, p.Text)
			kit.WSChevronDownIcon.StandardView(c, d.tones.Tertiary).Shrink(0)
		})
		home.OnClick(func() { d.ctl.openMenu("new:home") })
		d.homePicker(c, home)
		forwardIcon.DrawView(c, 8, d.tones.Tertiary, sfsymbols.Bold, true).Shrink(0)
		d.line(c, d.tx.IssuesNew(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Grow(1)
		d.iconButton(c, "close", crossIcon, 24, 10, d.tx.IssueDialogClose(), d.tones.Secondary).OnClick(shut)
	})
	ui.Scroll(c.Key("text")).FillWidth().MaxHeight(max(160, maxH-150)).Shrink(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("col")).FillWidth().Padding(14, 18, 12, 18).Gap(8).Children(func() { d.makeFields(c, kit.FontTitle, kit.FontReading) })
	})
	ui.Row(c.Key("props")).FillWidth().Padding(0, 18, 14, 18).Gap(6).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() { d.makeChips(c, 22, kit.FontCaption) })
	d.makeError(c, 18)
	ui.Box(c.Key("line")).FillWidth().Height(0.5).Background(p.Text.Alpha(.10)).Shrink(0)
	ui.Row(c.Key("foot")).FillWidth().Padding(10, 12, 10, 14).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
		if st.alone() {
			d.talkButtons(c, 28, kit.FontLabel)
		}
		ui.Spacer(c)
		d.toggle(c, "more", d.tx.IssueMakeMore(), st.more).OnClick(func() { st.more = !st.more })
		d.line(c, d.tx.IssueMakeMore(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
		d.accent(c, "create", d.tx.IssueCreate(), "⌘↵", st.busy, strings.TrimSpace(st.Title) != "").Margin(0, 0, 0, 6).OnClick(d.create)
	})
}

// makeSheet is the same on a phone, which keeps no tasks and so says first which
// computer will.
func (d *pen) makeSheet(c *ui.Context, shut func(), maxH float32) {
	p, st := d.p, &d.ctl.make
	ready := strings.TrimSpace(st.Title) != "" && !st.busy
	ui.Column(c.Key("sheet")).FillWidth().Padding(4, 14, 20, 14).Gap(8).MinHeight(0).Shrink(1).Children(func() {
		ui.Row(c.Key("head")).FillWidth().Height(34).Padding(0, 4).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.ButtonBase(c.Key("cancel")).Width(64).FillHeight().AlignItems(ui.Center).Justify(ui.Start).KeepFocus().Label(d.tx.IssueCancel()).
				Children(func() { d.line(c, d.tx.IssueCancel(), kit.FontHeading, kit.WeightRegular, d.tones.Secondary) }).OnClick(shut)
			ui.Row(c.Key("title")).Grow(1).Justify(ui.Center).Children(func() {
				d.line(c, d.tx.IssuesNew(), kit.FontHeading, kit.WeightStrong, p.Text)
			})
			ui.Box(c.Key("even")).Width(64).Shrink(0) // keeps the title in the middle
		})
		home := ui.ButtonBase(c.Key("home")).FillWidth().Height(46).Padding(0, 12, 0, 14).Radius(14).Gap(10).AlignItems(ui.Center).Shrink(0).
			KeepFocus().Label(d.tx.IssueHome()).Background(p.Text.Alpha(.04))
		home.Children(func() {
			d.line(c, d.tx.IssueHome(), kit.FontHeading, kit.WeightRegular, d.tones.Secondary).Shrink(0)
			ui.Spacer(c)
			computerIcon.DrawView(c, 15, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
			d.line(c, d.ctl.host.DeviceLabel(st.home), kit.FontHeading, kit.WeightMedium, p.Text).MinWidth(0)
			if st.home != "" && st.home == d.ctl.prefs().Home {
				d.line(c, d.tx.IssueHomeLast(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
			}
			kit.WSChevronDownIcon.StandardView(c, d.tones.Tertiary).Shrink(0)
		})
		home.OnClick(func() { d.ctl.openMenu("new:home") })
		d.homePicker(c, home)
		ui.Scroll(c.Key("text")).FillWidth().MinHeight(72).MaxHeight(max(120, maxH-230)).Shrink(1).Children(func() {
			ui.Column(c.Key("col")).FillWidth().MinHeight(168).Padding(8, 4, 0, 4).Gap(8).Children(func() { d.makeFields(c, kit.FontTitle, kit.FontHeading) })
		})
		ui.Row(c.Key("props")).FillWidth().Padding(0, 2).Gap(6).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() { d.makeChips(c, 30, kit.FontLabel) })
		d.makeError(c, 4)
		ui.Box(c.Key("line")).FillWidth().Height(0.5).Margin(4, 0, 0, 0).Background(p.Text.Alpha(.10)).Shrink(0)
		// Create stands over the keyboard, where the thumb is, and the other two
		// beside it where their names leave the room.
		label := d.tx.IssueCreateShort()
		winW, _ := c.Size()
		words, _ := c.MeasureText(0, ui.Span{Text: d.tx.IssueTalk() + d.tx.FlowHandOver(), Size: kit.FontHeading, Weight: kit.WeightMedium})
		own, _ := c.MeasureText(0, ui.Span{Text: label, Size: kit.FontHeading, Weight: kit.WeightStrong})
		beside := words+2*40+own+48+12 <= winW-28
		if st.alone() && !beside {
			ui.Row(c.Key("talks")).FillWidth().Wrap().AlignItems(ui.Center).Shrink(0).Children(func() { d.talkButtons(c, 36, kit.FontBody) })
		}
		ui.Row(c.Key("foot")).FillWidth().Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			if st.alone() && beside {
				d.talkButtons(c, 40, kit.FontHeading)
			}
			ui.Spacer(c)
			create := ui.ButtonBase(c.Key("create")).Height(44).Padding(0, 24).Radius(22).Center().Shrink(0).KeepFocus().
				Label(label).Background(p.Accent).Disabled(!ready)
			if !ready {
				create.Opacity(.45)
			}
			kit.ApplyTouchPressScale(c, create, .96, d.still)
			create.Children(func() { d.line(c, label, kit.FontHeading, kit.WeightStrong, p.AccentOnSolid) }).OnClick(d.create)
		})

	})
}

// homePicker chooses the computer that keeps the new task.
func (d *pen) homePicker(c *ui.Context, anchor ui.Element) {
	st := &d.ctl.make
	d.picker(c, anchor, picker{key: "new:home", title: d.tx.IssueHome(), width: 240, items: func(string) []item {
		return d.homeItems(c, st.home, func(host string) { st.home, st.change = host, "" })
	}})
}

// homeItems lists the computers that can keep a task.
func (d *pen) homeItems(c *ui.Context, now string, pick func(host string)) []item {
	var out []item
	for _, dev := range d.ctl.host.Devices() {
		it := item{
			mark: func() { computerIcon.StandardView(c, d.tones.Secondary) }, label: dev.Label, check: dev.Host == now,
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

func (d *pen) makeFields(c *ui.Context, titleSize, textSize float32) {
	p, st := d.p, &d.ctl.make
	hint, tone := d.tx.IssueTitleHint(), d.tones.Tertiary
	if st.title.missing = st.title.missing && st.Title == ""; st.title.missing {
		hint, tone = d.tx.IssueTitleFirst(), p.Danger
	}
	title := ui.TextAreaBase(c.Key("title"), &st.Title).Bind(&st.title.ref).FillWidth().Lines(1, 4).FontSize(titleSize).FontWeight(kit.WeightStrong).
		TextColor(p.Text).Placeholder(hint).PlaceholderColor(tone).Label(d.tx.IssueTitle()).Disabled(st.busy)
	title.OnTextKey(func(k ui.TextKey) bool {
		// A title is one line; Return goes on to the description.
		if k.Key == ui.KeyEnter && k.Mods == 0 {
			st.text.Focus()
			return true
		}
		return false
	})
	if strings.Contains(st.Title, "\n") {
		st.Title = strings.Join(strings.Fields(st.Title), " ")
	}
	if st.title.focus {
		st.title.focus = false
		st.title.ref.Focus(c)
	}
	ui.Column(c.Key("description")).FillWidth().Children(func() {
		st.text.Render(c, &st.Description, kit.MarkdownFieldOpts{
			Theme: kit.MarkdownThemeOf(d.ctl.host, c, kit.MarkdownNotes, textSize),
			Label: d.tx.IssueText(), Hint: d.tx.IssueTextHint(), HintColor: d.tones.Tertiary, Disabled: st.busy, MinLines: 4,
		})
	})
}

// chip is a small button that shows a property and opens what it can be.
func (d *pen) chip(c *ui.Context, key string, h float32, label string, body func()) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(max(h, d.reach(h)-6)).Padding(0, h/2.6).Radius(h/2).Gap(5).AlignItems(ui.Center).Shrink(0).KeepFocus().Label(label).
		Border(.5, d.p.Text.Alpha(.16))
	if b.Pressed() || kit.TouchHover(c, b) {
		b.Background(d.p.Text.Alpha(.05))
	}
	return b.Children(body)
}

// makeChips are the properties of the new task.
func (d *pen) makeChips(c *ui.Context, h, font float32) {
	p, ctl, tx, st := d.p, d.ctl, d.tx, &d.ctl.make
	tag := func(s string, set bool) {
		col := d.tones.Secondary
		if set {
			col = p.Text
		}
		d.line(c, s, font, kit.WeightMedium, col).MaxWidth(180)
	}
	project := d.chip(c, "project", h, tx.IssueProject(), func() {
		if st.Project == nil {
			kit.AgentFolderIcon.DrawView(c, 12, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
			tag(tx.IssueProject(), false)
			return
		}
		d.monogram(c, st.Project.Name, 13)
		tag(st.Project.Name, true)
	})
	project.OnClick(func() { ctl.openMenu("new:project") })
	d.picker(c, project, picker{key: "new:project", title: tx.IssueProject(), width: 260, field: tx.IssueProjectHint(), items: func(find string) []item {
		return d.projectItems(c, find, st.Project, func(pr *agentproto.IssueProject) {
			st.Project = pr
			if st.Stage != "" && !slices.Contains(ctl.stagesOf(pr), st.Stage) {
				st.Stage = ""
			}
		})
	}})
	stages := ctl.stagesOf(st.Project)
	stage := d.chip(c, "stage", h, tx.IssueStage(), func() {
		word := tx.IssueStage()
		if st.Stage != "" {
			word = stageLabel(tx, st.Stage)
		}
		stageMarkOf(st.Stage, stages).draw(c, markSide, p.Text.Alpha(.5))
		tag(word, st.Stage != "")
	})
	stage.OnClick(func() { ctl.openMenu("new:stage") })
	d.picker(c, stage, picker{key: "new:stage", title: tx.IssueStage(), width: 188, items: func(string) []item {
		return append(d.stageItems(c, stages, st.Stage, true, func(s string) { st.Stage = s }), d.editStagesItem(c, st.Project)...)
	}})
	prio := d.chip(c, "priority", h, tx.IssuePriority(), func() {
		d.bars(c, "bars", st.Priority)
		if st.Priority == "" {
			tag(tx.IssuePriority(), false)
			return
		}
		tag(priorityLabel(tx, st.Priority), true)
	})
	prio.OnClick(func() { ctl.openMenu("new:priority") })
	d.picker(c, prio, picker{key: "new:priority", title: tx.IssuePriority(), width: 188, items: func(string) []item {
		return d.priorityItems(c, st.Priority, true, func(v string) { st.Priority = v })
	}})
	labels := d.chip(c, "labels", h, tx.IssueLabels(), func() {
		labelIcon.DrawView(c, 11, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
		if len(st.Labels) == 0 {
			tag(tx.IssueLabels(), false)
			return
		}
		tag(strings.Join(st.Labels, tx.IssueListComma()), true)
	})
	labels.OnClick(func() { ctl.openMenu("new:labels") })
	d.picker(c, labels, picker{key: "new:labels", title: tx.IssueLabels(), width: 216, field: tx.IssueLabelsHint(), items: func(find string) []item {
		is := func(l string) func(string) bool { return func(o string) bool { return strings.EqualFold(o, l) } }
		return d.labelItems(c, find, func(l string) bool { return slices.ContainsFunc(st.Labels, is(l)) }, func(l string, on bool) {
			st.Labels = slices.DeleteFunc(slices.Clone(st.Labels), is(l))
			if on {
				st.Labels = append(st.Labels, l)
			}
		})
	}})
}

func (d *pen) makeError(c *ui.Context, side float32) {
	if st := &d.ctl.make; st.err != "" {
		ui.Box(c.Key("error")).FillWidth().Padding(0, side, 12, side).Shrink(0).Children(func() {
			d.text(c, st.err, kit.FontLabel, kit.WeightRegular, d.p.Danger).LineHeight(1.5).Selectable()
		})
	}
}

// alone says that no chat waits for the task yet, so that one can be opened.
func (st *makeState) alone() bool { return st.chat == "" && st.block == "" }

// talkButtons make the task and go on with it in a chat: to work it out with
// the user first, or with a Workflow on.
func (d *pen) talkButtons(c *ui.Context, h, font float32) {
	p, st := d.p, &d.ctl.make
	button := func(key string, icon kit.IconRef, label, hint string, do func()) {
		b := ui.ButtonBase(c.Key(key)).Height(h).Padding(0, 10, 0, 8).Radius(8).Gap(6).AlignItems(ui.Center).Shrink(0).KeepFocus().
			Label(label).Tooltip(hint).Disabled(st.busy)
		if strings.TrimSpace(st.Title+st.Description) == "" {
			b.Opacity(.45)
		} else if kit.TouchHover(c, b) {
			b.Background(p.Hover)
		}
		b.Children(func() {
			ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { icon.DrawView(c, 13, p.Accent, sfsymbols.Medium, true) })
			d.line(c, label, font, kit.WeightMedium, p.Text)
		})
		b.OnClick(do)
	}
	button("talk", kit.MessageIcon, d.tx.IssueTalk(), d.tx.IssueTalkHint(), d.talk)
	button("hand-over", kit.WorkflowIcon, d.tx.FlowHandOver(), d.tx.IssueHandOverHint(), d.handOver)
}

// accent is the button that does what a dialog is for.
func (d *pen) accent(c *ui.Context, key any, label, hint string, busy, ready bool) ui.Element {
	p := d.p
	b := ui.ButtonBase(c.Key(key)).Height(d.reach(30)).Padding(0, 12).Radius(9).Gap(8).Center().Shrink(0).KeepFocus().Label(label).
		Background(p.Accent).Disabled(busy || !ready)
	if !ready {
		b.Opacity(.45)
	} else if kit.TouchHover(c, b) {
		b.Opacity(.9)
	}
	kit.ApplyTouchPressScale(c, b, .97, d.still)
	return b.Children(func() {
		word := d.line(c, label, kit.FontBody, kit.WeightStrong, p.AccentOnSolid)
		if busy {
			kit.SpinnerOverLabel(c, word, 14, p, d.still)
		}
		if hint != "" && !d.touch && !busy {
			d.line(c, hint, kit.FontCaption, kit.WeightMedium, p.AccentOnSolid.Alpha(.7))
		}
	})
}

// quiet is a button beside it.
func (d *pen) quiet(c *ui.Context, key any, label string) ui.Element {
	p := d.p
	b := ui.ButtonBase(c.Key(key)).Height(d.reach(30)).Padding(0, 12).Radius(9).Center().Shrink(0).KeepFocus().Label(label).Background(p.Text.Alpha(.06))
	if b.Pressed() || kit.TouchHover(c, b) {
		b.Background(p.Text.Alpha(.10))
	}
	return b.Children(func() { d.line(c, label, kit.FontBody, kit.WeightMedium, p.Text) })
}
