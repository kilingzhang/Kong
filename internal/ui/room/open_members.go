package room

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// memberDraft is one member the sheet asks for: an agent and model of a
// computer (docs/specs/hive.md 4.1).
type memberDraft struct {
	engine, model, effort, tier string
	picker                      kit.ModelPickerUI
	// computer is a server id; "" runs the member on the room's computer.
	computer string
	// moved marks a member whose computer changed and has not yet said
	// whether it has the member's agent and model.
	moved bool
	// settingUp runs from Set Up until the computer answered, setUpShown says
	// its system now asks the person there, and setUpErr why nothing happened.
	settingUp, setUpShown bool
	setUpErr              string
}

// firstMembers is how many members Work together starts with at most.
const firstMembers = 3

// roomServer is the computer the sheet's room lives on.
func (ctrl *Controller) roomServer() string {
	s := &ctrl.sheet
	if s.invite != "" {
		if e, ok := ctrl.host.Rooms().Room(s.invite); ok {
			return e.ServerID
		}
	}
	return ctrl.serverOf(kit.FirstNonEmptyString(s.sessionID, s.projectID))
}

// serverOfDraft is the computer a member of the sheet runs on.
func (ctrl *Controller) serverOfDraft(d *memberDraft) string {
	return kit.FirstNonEmptyString(d.computer, ctrl.roomServer())
}

// firstEngines are the agents of the rows filled in at first, all on the
// project's computer (docs/specs/hive.md 7.1): beside a chat's agent, or
// for one more member, an agent nobody there runs yet; for Work together the
// default agent and others, and never fewer than two members.
func (ctrl *Controller) firstEngines() []string {
	s, server := &ctrl.sheet, ctrl.roomServer()
	def := ctrl.host.DefaultEngine(server)
	var used []string
	switch {
	case s.invite != "":
		if e, ok := ctrl.host.Rooms().Room(s.invite); ok {
			for _, m := range e.Members {
				if !m.Left {
					used = append(used, agentproto.NormalizeEngine(m.Agent))
				}
			}
		}
	case s.sessionID != "":
		if sess, ok := ctrl.host.FindSession(s.sessionID); ok {
			def = sess.EffectiveUserSelectionEngine()
			used = append(used, def)
		}
	default:
		used = append(used, def)
	}
	var others []string
	for _, eng := range agentproto.AgentEngines {
		if has, _ := ctrl.host.Installed(server, eng); has && !slices.Contains(used, eng) && !ctrl.host.SignedOut(server, eng) {
			others = append(others, eng)
		}
	}
	if s.invite == "" && s.sessionID == "" {
		out := append([]string{def}, others[:min(len(others), firstMembers-1)]...)
		if len(out) < 2 {
			out = append(out, def)
		}
		return out
	}
	if len(others) > 0 {
		return others[:1]
	}
	return []string{def}
}

// fillMembers puts the first rows in, or in their place what the computer
// turned out to have.
func (ctrl *Controller) fillMembers() {
	s := &ctrl.sheet
	engines := ctrl.firstEngines()
	if slices.EqualFunc(s.members, engines, func(d *memberDraft, eng string) bool { return d.engine == eng }) {
		return
	}
	s.members = nil
	for _, eng := range engines {
		s.members = append(s.members, &memberDraft{engine: eng})
	}
}

// settleMembers keeps every row to an agent its computer has, as that becomes
// known. A member moved to another computer keeps its agent and model when
// that one has them.
func (ctrl *Controller) settleMembers() {
	s := &ctrl.sheet
	if s.busy {
		return
	}
	if s.filled {
		if slices.ContainsFunc(s.members, func(d *memberDraft) bool { return d.picker.Open }) {
			s.filled = false
		} else {
			ctrl.fillMembers()
		}
	}
	for _, d := range s.members {
		server := ctrl.serverOfDraft(d)
		has, known := ctrl.host.Installed(server, d.engine)
		if !known {
			continue
		}
		if !has {
			// Nobody can pick an agent that is not there: the row was filled
			// in before the computer said what it has.
			if def := ctrl.host.DefaultEngine(server); def != d.engine {
				d.engine = def
				d.model, d.effort, d.tier = "", "", ""
				d.picker.Reset(d.engine)
			}
			d.moved = false
			continue
		}
		if !d.moved {
			continue
		}
		if d.model == "" {
			d.moved = false
			continue
		}
		if has, known := ctrl.host.HasModel(server, d.engine, d.model); known {
			d.moved = false
			if !has {
				d.model, d.effort, d.tier = "", "", ""
			}
		}
	}
}

// noAgents reports a computer that said it has no agent at all.
func (ctrl *Controller) noAgents(serverID string) bool {
	return !slices.ContainsFunc(agentproto.AgentEngines, func(eng string) bool {
		has, known := ctrl.host.Installed(serverID, eng)
		return has || !known
	})
}

// computerOf is the computer d runs on, among those in reach.
func (ctrl *Controller) computerOf(tx locales.Messages, d *memberDraft) (Computer, bool) {
	server := ctrl.serverOfDraft(d)
	for _, pc := range ctrl.host.Computers(tx, ctrl.roomServer()) {
		if pc.ServerID == server {
			return pc, true
		}
	}
	return Computer{}, false
}

// cannotStart says why d cannot start as it stands, "" when nothing is known
// against it.
func (ctrl *Controller) cannotStart(tx locales.Messages, d *memberDraft) string {
	pc, ok := ctrl.computerOf(tx, d)
	if !ok {
		if d.computer == "" {
			return ""
		}
		return tx.RoomComputerAwayFmt(ctrl.host.ServerLabel(d.computer))
	}
	if pc.Why != "" {
		return pc.Label + " · " + pc.Why
	}
	if ctrl.noAgents(pc.ServerID) {
		return tx.RoomNoAgentsFmt(pc.Label)
	}
	return ""
}

func (ctrl *Controller) membersCanStart(tx locales.Messages) bool {
	return !slices.ContainsFunc(ctrl.sheet.members, func(d *memberDraft) bool { return ctrl.cannotStart(tx, d) != "" })
}

// with is what the sheet asks the room's computer for: each row as it reads.
func (ctrl *Controller) with(tx locales.Messages) []agentchat.RoomWith {
	room := ctrl.roomServer()
	var out []agentchat.RoomWith
	for _, d := range ctrl.sheet.members {
		w := agentchat.RoomWith{
			Agent: agentproto.NormalizeEngine(d.engine), Model: strings.TrimSpace(d.model),
			ReasoningEffort: strings.TrimSpace(d.effort), ServiceTier: strings.TrimSpace(d.tier),
		}
		if d.computer != "" && d.computer != room {
			w.Computer = ctrl.host.ServerLabel(d.computer)
			if pc, ok := ctrl.computerOf(tx, d); ok {
				w.Computer = pc.Ref
			}
		}
		out = append(out, w)
	}
	return out
}

func (ctrl *Controller) sheetMembers(c *ui.Context, p kit.Palette, tx locales.Messages) {
	s := &ctrl.sheet
	formField(c, p, tx.RoomMembers(), func() {
		if s.sessionID != "" {
			ui.Text(c, tx.RoomOpenerJoins()).FontSize(12).TextColor(p.Muted)
		}
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			for i, d := range s.members {
				ctrl.memberDraftRow(c, p, tx, i, d)
			}
		})
		if len(s.members) < 8 {
			kit.SettingsButton(c, "room-open-add-member", p, tx.RoomAddMember()).AlignSelf(ui.Start).Disabled(s.busy).OnClick(func() {
				s.filled = false
				s.members = append(s.members, &memberDraft{engine: ctrl.host.DefaultEngine(ctrl.roomServer())})
			})
		}
	})
}

// memberDraftRow is one member: its agent and model, and the computer it
// runs on, with what keeps it from starting there.
func (ctrl *Controller) memberDraftRow(c *ui.Context, p kit.Palette, tx locales.Messages, i int, d *memberDraft) {
	s := &ctrl.sheet
	key := "room-draft-" + strconv.Itoa(i)
	computers := ctrl.host.Computers(tx, ctrl.roomServer())
	removable := len(s.members) > 1 || s.sessionID != ""
	ui.Column(c.Key(key)).FillWidth().Padding(10, 10, 10, 12).Gap(8).Radius(10).Background(p.Text.Alpha(.035)).Border(1, p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ctrl.host.RenderAgentFields(c, p, kit.ModelRuntimeFieldsOpts{
					Key: key + "-agent", ServerID: ctrl.serverOfDraft(d), Engine: &d.engine, Model: &d.model, Effort: &d.effort, ServiceTier: &d.tier,
					Picker: &d.picker, Disabled: s.busy, NameAgent: true,
				})
			})
			if removable {
				ctrl.removeDraft(c, p, tx, key, i, d)
			}
		})
		if len(computers) > 1 || d.computer != "" {
			ctrl.draftComputer(c, p, tx, key, computers, d)
		}
		ctrl.draftProblem(c, p, tx, key, d)
	})
}

func (ctrl *Controller) removeDraft(c *ui.Context, p kit.Palette, tx locales.Messages, key string, i int, d *memberDraft) {
	s := &ctrl.sheet
	side := ctrl.host.TouchControlSize(c, 24)
	rm := ui.ButtonBase(c.Key(key+"-rm")).Size(side, side).Radius(6).Center().Shrink(0).Label(tx.RoomRemoveMember()).Tooltip(tx.RoomRemoveMember()).Disabled(s.busy)
	tone := p.Muted
	if kit.TouchHover(c, rm) {
		rm.Background(p.Hover)
		tone = p.Text
	}
	rm.Children(func() { kit.CloseIcon.View(c, 12, tone) })
	rm.OnClick(func() {
		d.picker.Close()
		s.filled = false
		s.members = append(s.members[:i:i], s.members[i+1:]...)
	})
}

// draftComputer is the computer a member runs on, and the others it could.
// One that cannot open the project's files stays in the list with the
// reason: Set Up can fix some, and the rest cannot be picked.
func (ctrl *Controller) draftComputer(c *ui.Context, p kit.Palette, tx locales.Messages, key string, computers []Computer, d *memberDraft) {
	s, room := &ctrl.sheet, ctrl.roomServer()
	place := tx.RoomOnProjectComputer()
	if d.computer != "" && d.computer != room {
		place = tx.RoomOnComputerFmt(ctrl.host.ServerLabel(d.computer))
	}
	btn := kit.SettingsButton(c, key+"-where", p, place+" ▾").Disabled(s.busy).AlignSelf(ui.Start).MaxWidth(420)
	ctrl.host.AttachMenu(c, p, btn, key+"-where-menu", tx.RoomMemberWhere(), func() []kit.ActionSheetItem {
		var items []kit.ActionSheetItem
		for _, pc := range computers {
			sid, label := pc.ServerID, pc.Label
			if sid == room {
				sid, label = "", tx.RoomOnProjectComputer()
			} else {
				if pc.Why != "" {
					label += " · " + pc.Why
				}
				ctrl.host.LoadAgents(sid)
			}
			items = append(items, kit.ActionSheetItem{
				Label: label, Checked: d.computer == sid, Disabled: pc.Why != "" && !pc.CanSetUp,
				Run: func() { ctrl.moveDraft(d, sid) },
			})
		}
		return items
	})
}

// moveDraft runs d on another computer.
func (ctrl *Controller) moveDraft(d *memberDraft, computer string) {
	if d.computer == computer {
		return
	}
	ctrl.sheet.filled = false
	d.picker.Close()
	d.computer, d.moved, d.settingUp, d.setUpShown, d.setUpErr = computer, true, false, false, ""
	ctrl.host.LoadAgents(ctrl.serverOfDraft(d))
}

// draftProblem says what keeps d from starting, with Set Up where that can
// fix it.
func (ctrl *Controller) draftProblem(c *ui.Context, p kit.Palette, tx locales.Messages, key string, d *memberDraft) {
	why := ctrl.cannotStart(tx, d)
	if why == "" {
		return
	}
	pc, _ := ctrl.computerOf(tx, d)
	ui.Row(c.Key(key + "-problem")).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
		text, tone := why, p.Warning
		switch {
		case d.settingUp || d.setUpShown:
			text = tx.DevicePlacementSetupWaitingFmt(pc.Label)
		case d.setUpErr != "":
			text, tone = d.setUpErr, p.Danger
		}
		ui.Text(c, text).FontSize(12).LineHeight(1.4).TextColor(tone).Shrink(1).MinWidth(0)
		if pc.CanSetUp {
			kit.SettingsButton(c, key+"-set-up", p, tx.RunElsewhereSetUp()).Shrink(0).Disabled(d.settingUp || ctrl.sheet.busy).OnClick(func() {
				d.settingUp, d.setUpShown, d.setUpErr = true, false, ""
				ctrl.host.SetUpFileAccess(tx, pc.ServerID, func(problem string) {
					d.settingUp, d.setUpShown, d.setUpErr = false, problem == "", problem
				})
			})
		}
	})
}
