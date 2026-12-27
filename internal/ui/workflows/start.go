package workflows

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// beginState is the sheet that starts a run of a Workflow for something that
// has no message box: a task, or a Bot. A chat starts one with a message.
type beginState struct {
	open bool
	tpl  agentchat.FlowTemplateEntry
	// owner is what the run is started for, such as a task.
	owner agentproto.FlowOwner
	// server is the computer that will keep the run, project the project
	// there it works in, and folder whether it gets a folder of its own, as it
	// does where the project has Git.
	server, project, folder string
	wanted                  string
	// who is the agent that does the nodes that name none, and mode its
	// permission mode. given is the agent the sheet put there itself: while
	// who is still that one, it follows the project. had is the mode it put
	// there: that of the chat of a Bot.
	who, given agentproto.FlowAgent
	mode, had  string
	// on is the computer that agent works on, "" for the one of the run.
	on string
	// carried is the Workflow, when another computer than the run's keeps it.
	carried *carried
	// from is the chat of a Bot that the run starts from, and home the computer
	// the owner had the sheet begin with. placedAgent says that given
	// is the agent of that chat, which the project does not change.
	from, home  string
	placedAgent bool
	picker      kit.ModelPickerUI
	// change is the ID of this start, so that it happens once.
	change string
	busy   bool
	err    string
	text   ui.Ref
	focus  bool
}

// ofBot reports whether the run belongs to a Bot, which can work in the Bot's
// own folder in place of a project while it stays on the Bot's computer.
func (st *beginState) ofBot() bool { return st.owner.Kind == agentproto.FlowOwnerBot }
func (st *beginState) byBot() bool { return st.ofBot() && st.server == st.home }

// HandOver opens the sheet that starts a run for something, such as a task.
// The user picks the Workflow there; what the owner is called is what is
// wanted until they write it anew.
func (ctl *Controller) HandOver(a OwnerArgs) {
	st := &ctl.begin
	if st.busy {
		st.open = true
		return
	}
	if st.owner != a.Owner {
		*st = beginState{owner: a.Owner, server: a.ServerID, project: a.ProjectID, folder: agentproto.FlowFolderOwn, wanted: a.Wanted, from: a.From, home: a.ServerID}
	}
	if st.placedAgent = a.Who != (agentproto.FlowAgent{}); st.placedAgent && st.who == st.given {
		st.who, st.given = a.Who, a.Who
	}
	if st.mode == st.had {
		st.mode, st.had = a.Mode, a.Mode
	}
	st.open, st.err = true, ""
	// A sheet that has nothing to go by yet is written into at once.
	st.focus = strings.TrimSpace(st.wanted) == ""
	ctl.settleBegin()
	ctl.host.LoadAgents(st.server)
	if at := ctl.serverOf(st.on, st.server); at != st.server {
		ctl.host.LoadAgents(at)
	}
}

// offered are the Workflows a run on a computer can be started from: the
// user's own there, those of the user's other computers where others says so,
// and then those that come with Kong. A project's version of one is not among
// them: it runs where that one is started in its project.
func (ctl *Controller) offered(serverID string, others bool) []agentchat.FlowTemplateEntry {
	var own, away, builtIn []agentchat.FlowTemplateEntry
	for _, t := range ctl.flows().Templates() {
		switch {
		case t.Base != "":
		case t.ServerID != serverID:
			if others && !t.BuiltIn && ctl.flows().Connected(t.ServerID) {
				away = append(away, t)
			}
		case t.BuiltIn:
			builtIn = append(builtIn, t)
		default:
			own = append(own, t)
		}
	}
	return slices.Concat(own, away, builtIn)
}

// settleOwner keeps the sheet of an owner to a computer in reach and to a
// Workflow a run there can begin as: the one it has, the one an owner was handed to
// last, or the first that comes with Kong.
func (ctl *Controller) settleOwner(devices []Device) {
	st := &ctl.begin
	if !slices.ContainsFunc(devices, func(d Device) bool { return d.ServerID == st.server }) && len(devices) > 0 {
		st.server, st.project = devices[0].ServerID, ""
	}
	all := ctl.offered(st.server, true)
	for _, want := range []string{st.tpl.ID, ctl.handed} {
		if i := slices.IndexFunc(all, func(t agentchat.FlowTemplateEntry) bool { return t.ID == want }); i >= 0 {
			st.tpl = all[i]
			return
		}
	}
	st.tpl = agentchat.FlowTemplateEntry{}
	if i := slices.IndexFunc(all, func(t agentchat.FlowTemplateEntry) bool { return t.BuiltIn }); i >= 0 {
		st.tpl = all[i]
	} else if len(all) > 0 {
		st.tpl = all[0]
	}
}

// settleBegin keeps the computer and the project of the sheet to ones that
// are there.
func (ctl *Controller) settleBegin() {
	st := &ctl.begin
	devices := ctl.host.Devices()
	ctl.settleOwner(devices)
	projects := ctl.host.Projects(st.server)
	if !slices.ContainsFunc(projects, func(p Project) bool { return p.ID == st.project }) {
		st.project = ""
		if len(projects) > 0 && !st.byBot() {
			st.project = projects[0].ID
		}
	}
	st.carried = ctl.carry(ctl.runsAs(st.tpl, st.server, st.project), st.server)
	if st.who == st.given && !st.placedAgent {
		// Nobody picked another: what shows is what the project would get.
		st.who = ctl.host.ProjectAgent(st.server, st.project)
		st.given = st.who
	}
}

// needsProject reports whether a session does a node of the Workflow: a
// session works in a project.
func needsProject(d agentproto.FlowDrawing) bool {
	return slices.ContainsFunc(d.Nodes, func(n agentproto.FlowNode) bool { return !n.Off && agentproto.FlowWorks(n) })
}

// start starts the run. It shows where its owner does.
func (d *pen) start() {
	ctl, st := d.ctl, &d.ctl.begin
	if st.busy {
		return
	}
	wanted := strings.TrimSpace(st.wanted)
	switch {
	case st.tpl.ID == "":
		st.err = d.tx.FlowNewNoComputer()
		return
	case !ctl.flows().Connected(st.server):
		st.err = d.tx.FlowHomeAway(ctl.host.ServerLabel(st.server))
		return
	case st.carried != nil && st.carried.reading:
		return
	case st.carried != nil && st.carried.tpl == nil:
		delete(ctl.carries, st.carried.from) // once more
		ctl.settleBegin()
		return
	case wanted == "":
		st.err, st.focus = d.tx.FlowBeginNoWanted(), true
		return
	case st.project == "" && !st.byBot() && needsProject(st.tpl.Drawing):
		st.err = d.tx.FlowBeginNoProject()
		return
	}
	if st.change == "" {
		st.change = agentchat.NewIssueChange()
	}
	folder := ""
	if st.folder == agentproto.FlowFolderProject || st.project == "" {
		// Without a project there is only the Bots' folder to work in.
		folder = agentproto.FlowFolderProject
	}
	in := agentproto.FlowBegin{
		Change: st.change, Owner: st.owner, From: st.from, Template: st.tpl.ID,
		Name: agentproto.ShortText(firstLine(wanted), 60), Wanted: wanted, ProjectID: st.project, Folder: folder, Mode: st.mode,
		Who: st.who,
	}
	in.Who.Computer = st.on
	if st.ofBot() && !st.byBot() {
		// The Bot's chat works on nothing there, and is told by its computer.
		in.Owner.Device, in.From = ctl.deviceID(st.home), ""
	}
	if !st.ofBot() {
		// Its owner says what it is for: the run is called after its Workflow.
		// A Bot has many runs, each with a name of its own.
		in.Name = ""
	}
	if st.carried != nil {
		st.carried.into(&in, ctl.deviceID(st.carried.from.server))
	}
	st.busy, st.err = true, ""
	ctl.flows().Begin(st.server, in, func(_ *agentchat.FlowEntry, err error) {
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		ctl.handed = st.tpl.ID
		ctl.begin = beginState{}
	})
}

// RenderDialogs draws the dialogs of Workflows over the app: they open from
// the Workflow side and from what a Workflow was started for.
func (ctl *Controller) RenderDialogs(c *ui.Context, a Args) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	d.beginDialog(c)
	d.confirmDialog(c)
	d.dropDialog(c)
	d.ownDialog(c)
}

// dialog is a window over the page: a panel in the middle on a computer, a
// sheet from the bottom on a phone.
func (d *pen) dialog(c *ui.Context, key string, open *bool, width float32, shut func(), body func(maxH float32)) {
	ui.DialogBase(c.Key(key), open, func(backdrop, panel ui.Element) {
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
			body(maxH)
		})
	})
}

// field is a line of the sheet: its name at the left, what it is at the right.
func (d *pen) field(c *ui.Context, key, label string, body func()) {
	ui.Row(c.Key(key)).FillWidth().MinHeight(30).Gap(12).AlignItems(ui.Center).Children(func() {
		d.line(c, label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Width(92).Shrink(0)
		ui.Row(c.Key("value")).Grow(1).Basis(0).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(body)
	})
}

// choice is a button that shows what is picked and opens what it can be.
func (d *pen) choice(c *ui.Context, key, title, word string, items func() []kit.ActionSheetItem) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(kit.TouchReach(c, 28)).MaxWidth(320).Padding(0, 7, 0, 10).Radius(8).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).
		KeepFocus().Label(title).Background(d.p.Text.Alpha(.06))
	if kit.TouchHover(c, b) {
		b.Background(d.p.Text.Alpha(.09))
	}
	b.Children(func() {
		d.line(c, word, kit.FontLabel, kit.WeightMedium, d.p.Text).Shrink(1).MinWidth(0)
		pickIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	})
	d.ctl.host.AttachMenu(c, d.p, b, "flows-"+key, title, items)
	return b
}

// beginDialog is the sheet that starts a run: what is wanted, where it
// works, and who does it.
func (d *pen) beginDialog(c *ui.Context) {
	ctl, st := d.ctl, &d.ctl.begin
	shut := func() {
		if !st.busy {
			st.open = false
			st.picker.Close()
		}
	}
	d.dialog(c, "flows-begin", &st.open, 560, shut, func(maxH float32) {
		c.OnShortcut(ui.Cmd, ui.KeyEnter, d.start)
		ctl.settleBegin()
		ui.Row(c.Key("head")).FillWidth().Padding(14, 12, 4, 18).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			kit.WorkflowIcon.DrawView(c, 15, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
			d.line(c, d.tx.FlowHandOver(), kit.FontHeading, kit.WeightStrong, d.p.Text).Grow(1).Basis(0).MinWidth(0)
			d.iconButton(c, "close", crossIcon, 24, 10, d.tx.FlowCancel(), d.tones.Secondary).OnClick(shut)
		})
		ui.Scroll(c.Key("body")).FillWidth().MaxHeight(max(200, maxH-110)).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c.Key("col")).FillWidth().Padding(8, 18, 14, 18).Gap(12).Children(func() { d.beginFields(c) })
		})
		if st.err != "" {
			d.text(c, st.err, kit.FontLabel, kit.WeightRegular, d.p.Danger).Margin(0, 18, 10, 18).LineHeight(1.4)
		}
		ui.Box(c.Key("line")).FillWidth().Height(0.5).Background(d.p.Text.Alpha(.10)).Shrink(0)
		ui.Row(c.Key("foot")).FillWidth().Padding(10, 12, 10, 18).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			d.line(c, d.tx.FlowBeginNote(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
			kit.PageGhostButton(c, "cancel", d.p, d.tx.FlowCancel(), func() {
				d.line(c, d.tx.FlowCancel(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
			}).Disabled(st.busy).OnClick(shut)
			kit.PageSolidButton(c, "start", d.p, d.tx.FlowStart(), 28, kit.FontLabel, false).Disabled(st.busy || st.carried != nil && st.carried.reading).OnClick(d.start)
		})
	})
}

func (d *pen) beginFields(c *ui.Context) {
	ctl, st := d.ctl, &d.ctl.begin
	area := ui.TextAreaBase(c.Key("wanted"), &st.wanted).Bind(&st.text).FillWidth().Lines(3, 12).Padding(9, 11).Radius(10).FontSize(kit.FontReading).LineHeight(1.55).
		TextColor(d.p.Text).Background(d.p.Text.Alpha(.045)).Placeholder(d.tx.FlowBeginWanted()).PlaceholderColor(d.tones.Tertiary).Label(d.tx.FlowBeginWanted()).Disabled(st.busy)
	_ = area
	if st.focus {
		st.focus = false
		st.text.Focus(c)
	}
	devices := ctl.host.Devices()
	// What an owner is handed to is picked here, among the Workflows of the
	// computer the run goes to and the user's own on the others.
	d.field(c, "workflow", d.tx.FlowTitle(), func() {
		word := d.tx.FlowNewNoComputer()
		if st.tpl.ID != "" {
			word = say(d.tx, st.tpl.Name)
		}
		d.choice(c, "workflow", d.tx.FlowTitle(), word, func() []kit.ActionSheetItem {
			var items []kit.ActionSheetItem
			for _, t := range ctl.offered(st.server, true) {
				if !countsIn(t, st.server, st.project) && t.ID != st.tpl.ID {
					continue
				}
				about := say(d.tx, t.About)
				if t.ServerID != st.server {
					about = strings.TrimSuffix(ctl.host.ServerLabel(t.ServerID)+" · "+about, " · ")
				}
				items = append(items, kit.ActionSheetItem{Label: say(d.tx, t.Name), Subtitle: about, Checked: t.ID == st.tpl.ID && (t.BuiltIn || t.ServerID == st.tpl.ServerID), Run: func() { st.tpl = t }})
			}
			return items
		})
	})
	if len(devices) > 1 {
		d.field(c, "computer", d.tx.FlowBeginComputer(), func() {
			d.choice(c, "computer", d.tx.FlowBeginComputer(), ctl.host.ServerLabel(st.server), func() []kit.ActionSheetItem {
				var items []kit.ActionSheetItem
				for _, dev := range devices {
					sid := dev.ServerID
					items = append(items, kit.ActionSheetItem{Label: dev.Label, Checked: sid == st.server, Run: func() {
						st.server, st.project = sid, ""
						ctl.host.LoadAgents(sid)
						st.who = ctl.agentOn(st.who, ctl.serverOf(st.on, sid))
					}})
				}
				return items
			})
		})
	}
	d.projectField(c, st.server, st.project, "", st.byBot(), st.busy, func(p Project) { st.project = p.ID })
	d.carryField(c, st.carried, st.server)
	// The project's own version runs in place of the Workflow that was picked.
	if own, has := ctl.flows().Stands(st.server, st.tpl.ID, st.project); has && own.Project != nil {
		whose := d.projectName(st.server, &agentproto.IssueProject{ID: st.project})
		d.text(c, d.tx.FlowBeginProjectVersion(whose), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.4)
	}
	if st.project != "" {
		d.folderField(c)
	}
	ui.Column(c.Key("agent")).FillWidth().Gap(6).Children(func() {
		ui.Row(c.Key("head")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			d.line(c, d.tx.FlowBeginAgent(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Grow(1).Basis(0).MinWidth(0)
			if len(devices) < 2 && st.on == "" {
				return
			}
			// It can work from another computer than the one the run is on.
			word, away := d.onWord(st.on)
			if away {
				d.line(c, d.tx.FlowOnAway(), kit.FontCaption, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .3)).Shrink(0)
			}
			d.choice(c, "agent-on", d.tx.FlowOnTitle(), word, func() []kit.ActionSheetItem {
				return d.onItems(st.on, func(on string) {
					st.on = on
					st.who = ctl.agentOn(st.who, ctl.serverOf(on, st.server))
				})
			})
		})
		ctl.host.RenderAgentFields(c, d.p, kit.ModelRuntimeFieldsOpts{
			Key: "flows-begin", ServerID: ctl.serverOf(st.on, st.server), Engine: &st.who.Agent, Model: &st.who.Model, Effort: &st.who.Effort, ServiceTier: &st.who.ServiceTier, RuntimeMode: &st.mode,
			Picker: &st.picker, Disabled: st.busy, NameAgent: true,
		})
	})
}

// folderField is the line that says where in its project a run works. Without
// Git there is only the project's own folder.
func (d *pen) folderField(c *ui.Context) {
	st := &d.ctl.begin
	d.field(c, "folder", d.tx.FlowBeginFolder(), func() {
		if d.ctl.host.LacksGit(st.server, st.project) {
			d.line(c, d.tx.FlowBeginFolderNoGit(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Shrink(1).MinWidth(0)
			return
		}
		word := d.tx.FlowBeginFolderOwn()
		if st.folder == agentproto.FlowFolderProject {
			word = d.tx.FlowBeginFolderProject()
		}
		d.choice(c, "folder", d.tx.FlowBeginFolder(), word, func() []kit.ActionSheetItem {
			return []kit.ActionSheetItem{
				{Label: d.tx.FlowBeginFolderOwn(), Subtitle: d.tx.FlowBeginFolderOwnHint(), Checked: st.folder != agentproto.FlowFolderProject, Run: func() { st.folder = agentproto.FlowFolderOwn }},
				{Label: d.tx.FlowBeginFolderProject(), Subtitle: d.tx.FlowBeginFolderProjectHint(), Checked: st.folder == agentproto.FlowFolderProject, Run: func() { st.folder = agentproto.FlowFolderProject }},
			}
		})
	})
}

// confirmDialog asks before a run that is over is removed.
func (d *pen) confirmDialog(c *ui.Context) {
	ctl := d.ctl
	open := ctl.asked != ""
	shut := func() { ctl.asked = "" }
	d.dialog(c, "flows-remove", &open, 400, shut, func(float32) {
		e, ok := ctl.flows().Get(ctl.asked)
		if !ok {
			shut()
			return
		}
		ui.Column(c.Key("col")).FillWidth().Padding(18, 18, 14, 18).Gap(8).Children(func() {
			d.text(c, d.tx.FlowRemoveTitle(d.runName(e)), kit.FontHeading, kit.WeightStrong, d.p.Text).LineHeight(1.35)
			d.text(c, d.tx.FlowRemoveText(), kit.FontBody, kit.WeightRegular, d.tones.Secondary).LineHeight(1.5)
			ui.Row(c.Key("foot")).FillWidth().Margin(8, 0, 0, 0).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.PageGhostButton(c, "cancel", d.p, d.tx.FlowCancel(), func() {
					d.line(c, d.tx.FlowCancel(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
				}).OnClick(shut)
				id := e.ID
				kit.PageSolidButton(c, "remove", d.p, d.tx.FlowRemove(), 28, kit.FontLabel, false).OnClick(func() {
					shut()
					ctl.flows().Remove(id, func(err error) {
						if err != nil {
							ctl.host.QueueToast("error", d.tx.FlowActFailed(), ctl.host.FormatError(err))
						}
					})
				})
			})
		})
	})
	if !open {
		ctl.asked = ""
	}
}

// dropDialog asks before a Workflow of the user's own is taken away.
func (d *pen) dropDialog(c *ui.Context) {
	ctl := d.ctl
	open := ctl.dropping != (shown{})
	shut := func() { ctl.dropping = shown{} }
	d.dialog(c, "flows-drop", &open, 400, shut, func(float32) {
		t, ok := ctl.flows().Template(ctl.dropping.server, ctl.dropping.template)
		if !ok {
			shut()
			return
		}
		ui.Column(c.Key("col")).FillWidth().Padding(18, 18, 14, 18).Gap(8).Children(func() {
			// Taking away what the user made of one of Kong's brings Kong's back.
			title, text, do := d.tx.FlowDeleteTitle(say(d.tx, t.Name)), d.tx.FlowDeleteText(), d.tx.FlowEditDelete()
			if ctl.ofKongs(t) {
				title, text, do = d.tx.FlowRestoreTitle(say(d.tx, t.Name)), d.tx.FlowRestoreText(), d.tx.FlowRestoreDo()
			}
			d.text(c, title, kit.FontHeading, kit.WeightStrong, d.p.Text).LineHeight(1.35)
			d.text(c, text, kit.FontBody, kit.WeightRegular, d.tones.Secondary).LineHeight(1.5)
			ui.Row(c.Key("foot")).FillWidth().Margin(8, 0, 0, 0).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.PageGhostButton(c, "cancel", d.p, d.tx.FlowCancel(), func() {
					d.line(c, d.tx.FlowCancel(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
				}).OnClick(shut)
				at := ctl.dropping
				kit.PageSolidButton(c, "drop", d.p, do, 28, kit.FontLabel, false).OnClick(func() {
					shut()
					ctl.dropWorkflow(d.tx, at)
				})
			})
		})
	})
	if !open {
		ctl.dropping = shown{}
	}
}
