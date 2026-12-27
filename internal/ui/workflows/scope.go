package workflows

import (
	"cmp"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Where a Workflow counts (docs/specs/workflows.md 4.2): in every project, or
// in one. One of Kong's that the user changed is a version of it for one
// project or for all of them, and runs there in its place.

// projectName is what a project of a computer is called.
func (d *pen) projectName(serverID string, p *agentproto.IssueProject) string {
	if p == nil {
		return d.tx.FlowThisProject()
	}
	for _, known := range d.ctl.host.Projects(serverID) {
		if known.ID == p.ID {
			return known.Name
		}
	}
	return cmp.Or(p.Name, d.tx.FlowThisProject())
}

// forAll is what the user made of one of Kong's Workflows for every project,
// on whichever computer in reach keeps it.
func (ctl *Controller) forAll(base string) (agentchat.FlowTemplateEntry, bool) {
	for _, t := range ctl.flows().Templates() {
		if base != "" && t.Base == base && t.Project == nil && ctl.flows().Connected(t.ServerID) {
			return t, true
		}
	}
	return agentchat.FlowTemplateEntry{}, false
}

// scopeMenu is the menu of the chip that says where a Workflow counts.
const scopeMenu = "flow-scope"

// scope is that chip, in the strip of a Workflow. A tight strip has no room
// for more than the name of the project.
func (d *pen) scope(c *ui.Context, t agentchat.FlowTemplateEntry, tight bool) {
	word, whose := d.tx.FlowListAll(), ""
	if t.Project != nil {
		whose = d.projectName(t.ServerID, t.Project)
		if word = d.tx.FlowPlaceOnly(whose); tight {
			word = whose
		}
	}
	chip := ui.ButtonBase(c.Key("scope")).Height(kit.TouchReach(c, 24)).Padding(0, 7).Radius(7).Gap(5).AlignItems(ui.Center).Shrink(0).MaxWidth(220).FocusRing(false).
		Label(d.tx.FlowScopeTitle() + ": " + word).Tooltip(d.tx.FlowScopeTitle()).Background(d.p.Text.Alpha(.05))
	if chip.Pressed() || kit.TouchHover(c, chip) {
		chip.Background(d.p.Text.Alpha(.09))
	}
	chip.Children(func() {
		if whose != "" {
			d.monogram(c, whose, 13)
		} else {
			kit.AgentFolderIcon.DrawView(c, 12, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
		}
		d.line(c, word, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Shrink(1).MinWidth(0)
		kit.RenderDisclosureChevron(c, 11, .7, 90, d.tones.Tertiary)
	})
	if !d.ctl.flows().Connected(t.ServerID) {
		chip.Disabled(true)
		return
	}
	d.menu(c, chip, scopeMenu, d.tx.FlowScopeTitle(), func() []menuItem { return d.scopeItems(t) })
}

// scopeItems are the places a Workflow can count in. For one of Kong's, a
// project gets its own version, which the page goes on with; one of the user's
// own moves.
func (d *pen) scopeItems(t agentchat.FlowTemplateEntry) []menuItem {
	ctl, tx := d.ctl, d.tx
	base, versioned := ctl.flows().Template(t.ServerID, t.Base)
	move := func(p *agentproto.IssueProject, changed string) func() {
		return func() {
			tpl := t.FlowTemplate
			tpl.Project = p
			ctl.flows().PlaceTemplate(t.ServerID, tpl, changed, ctl.kept(tx, t.ServerID))
		}
	}
	var items []menuItem
	if t.Project == nil || t.Base == "" || versioned && base.BuiltIn {
		all := menuItem{icon: &kit.AgentFolderIcon, label: tx.FlowListAll(), on: t.Project == nil}
		if t.Project != nil {
			all.run = move(nil, agentproto.FlowChangedForAll)
			if _, taken := ctl.forAll(t.Base); taken {
				all.off, all.end = true, tx.FlowScopeHas()
			}
		}
		items = append(items, all, menuItem{line: true})
	}
	add := func(serverID, host string) {
		for _, p := range ctl.host.Projects(serverID) {
			at := &agentproto.IssueProject{ID: p.ID, Name: p.Name}
			it := menuItem{mono: p.Name, label: p.Name, end: host}
			switch own, has := ctl.flows().ForProject(serverID, cmp.Or(t.Base, t.ID), at); {
			case t.Project != nil && t.Project.ID == p.ID:
				it.on = true
			case has && t.BuiltIn:
				it.end, it.run = tx.FlowScopeHas(), func() { ctl.ShowWorkflow(serverID, own.ID) }
			case has:
				it.end, it.off = tx.FlowScopeHas(), true
			case t.BuiltIn:
				it.run = func() { ctl.versionFor(tx, serverID, t.FlowTemplate, at) }
			default:
				it.run = move(at, agentproto.FlowChangedForProject)
			}
			items = append(items, it)
		}
	}
	add(t.ServerID, "")
	if t.BuiltIn {
		// Kong's are on every computer, and so is what they can be made for.
		for _, dev := range ctl.host.Devices() {
			if dev.ServerID != t.ServerID && ctl.flows().Connected(dev.ServerID) {
				add(dev.ServerID, dev.Label)
			}
		}
	}
	return items
}

// versionFor gives a project its own version of one of Kong's Workflows, as it
// stands, and shows it.
func (ctl *Controller) versionFor(tx locales.Messages, serverID string, tpl agentproto.FlowTemplate, p *agentproto.IssueProject) {
	tpl.ID, tpl.Base, tpl.Drawing, tpl.Project = "", tpl.ID, tpl.Drawing.Clone(), p
	ctl.flows().SaveTemplate(serverID, tpl, agentproto.FlowChangedForProject, ctl.kept(tx, serverID))
}

// flowItems are what can be done with a Workflow, in the strip over its canvas
// and in the list.
func (d *pen) flowItems(t agentchat.FlowTemplateEntry) []menuItem {
	ctl, tx := d.ctl, d.tx
	if !ctl.flows().Connected(t.ServerID) {
		return nil
	}
	at := shown{server: t.ServerID, template: t.ID}
	// here has the page show the Workflow, where what is asked for happens.
	here := func(do func(b *board)) func() {
		return func() {
			ctl.ShowWorkflow(at.server, at.template)
			do(ctl.turn(at))
		}
	}
	items := []menuItem{
		{icon: &penIcon, label: tx.FlowMenuRename(), run: here(func(*board) { ctl.naming = true })},
		{icon: &copyIcon, label: tx.FlowCopy(), run: func() { ctl.copyWorkflow(tx, t) }},
	}
	if !t.BuiltIn {
		// Every change to one of the user's own is a version of it.
		items = append(items, menuItem{icon: &clockIcon, label: tx.FlowVersions(), end: tx.FlowVersionsCount(t.Version), run: here(ctl.openPast)})
	}
	where := tx.FlowListAll()
	if t.Project != nil {
		where = d.projectName(t.ServerID, t.Project)
	}
	items = append(items, menuItem{line: true},
		menuItem{icon: &kit.AgentFolderIcon, label: tx.FlowScopeTitle(), end: where, run: here(func(*board) { ctl.openMenu, ctl.menuAt = scopeMenu, -1 })},
		menuItem{icon: &kit.TdAutomateIcon, label: tx.FlowMenuSchedule(), run: func() { ctl.schedule(t) }},
		menuItem{icon: &kit.WorkflowIcon, label: tx.FlowMenuRuns(), run: func() { ctl.showRunsOf(at) }})
	if t.BuiltIn {
		return items
	}
	last := menuItem{icon: &trashIcon, label: tx.FlowEditDelete(), danger: true, run: func() { ctl.dropping = at }}
	if ctl.ofKongs(t) {
		last.icon, last.label, last.danger = &backIcon, tx.FlowMenuRestore(), false
	}
	return append(items, menuItem{line: true}, last)
}

// ofKongs reports whether a Workflow is what the user made of one that comes
// with Kong.
func (ctl *Controller) ofKongs(t agentchat.FlowTemplateEntry) bool {
	base, ok := ctl.flows().Template(t.ServerID, t.Base)
	return ok && base.BuiltIn
}

// schedule opens a new schedule whose runs start a Workflow. A version stands
// in for what it is one of, so that one is named.
func (ctl *Controller) schedule(t agentchat.FlowTemplateEntry) {
	named, project := t.FlowTemplate, ""
	if base, ok := ctl.flows().Template(t.ServerID, t.Base); ok {
		named = base.FlowTemplate
	}
	if t.Project != nil {
		project = t.Project.ID
	} else if server, p := ctl.host.StartsIn(); server == t.ServerID {
		project = p.ID
	}
	ctl.host.ScheduleWorkflow(t.ServerID, project, agentproto.ScheduledFlow{Template: named.ID, Name: named.Name})
}

// showRunsOf has the list show the runs of one Workflow.
func (ctl *Controller) showRunsOf(at shown) {
	st := &ctl.list
	st.flows, st.turned, st.of, st.in, st.find = false, true, at, place{}, ""
	if ctl.screen && ctl.phone {
		ctl.screen = false // the list is the screen before this one
		return
	}
	if ctl.alone {
		ctl.openMenu, ctl.menuOf = switchMenu, ctl.at
	}
}
