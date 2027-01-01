package room

import (
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A hive starts in the message box of a chat (docs/specs/hive.md 7.1): the box
// shows who will work on it, and sending the message starts it. The same row
// of people brings somebody new into a hive that runs.

const (
	// firstMembers is how many members a fresh hive starts with at most, and
	// mostMembers how many the person can put in it.
	firstMembers = 3
	mostMembers  = 8
)

// startKey is a chat in a block: each keeps the hive being put together in its
// message box while the person looks elsewhere.
type startKey struct{ block, session string }

// starter is a hive being put together in a message box, or the people about
// to join one that runs.
type starter struct {
	at kit.HivePlace
	// roomID is the id the hive gets, and seed what its members' names and
	// characters come from.
	roomID, seed string
	// invite is the hive the people join; "" starts a new one.
	invite string
	team   []*memberDraft
	joined int
	// filled marks a team Kong filled in: it follows what the computer says it
	// has until the person changes something.
	filled bool
	// each has every member answer alone; files is 0 for Kong's choice, 1 for
	// own copies, 2 for one shared folder.
	each  bool
	files int
	// keepGoing also sets the message as a goal, so the hive goes on until it
	// is done.
	keepGoing bool
	busy      bool
	err       string
	// back is the person's message when the hive could not start, until the
	// message box took it back.
	back string
	// adding and how say which card shows, besides those of the members.
	adding, how bool
	// since is when the row of people came up.
	since time.Time
	// strip is how far the row is scrolled on a phone, where it is one line,
	// and newest who the person just added, until the row shows it.
	strip  ui.ScrollState
	newest *memberDraft
}

// memberDraft is one member before the hive starts.
type memberDraft struct {
	kit.HiveAgent
	name string
	// id tells it from the others in the row, also from one taken out before.
	id int
	// own marks the agent of the chat the hive grows out of: it stays.
	own    bool
	picker kit.ModelPickerUI
	// card says its card shows.
	card bool
	// moved marks a member whose computer changed and has not yet said
	// whether it has the member's agent and model.
	moved bool
	// settingUp runs from Set Up until the computer answered, setUpShown says
	// its system now asks the person there, and setUpErr why nothing happened.
	settingUp, setUpShown bool
	setUpErr              string
	// since is when it was put in the team.
	since time.Time
}

// serverOf is the computer a project or session id lives on.
func (ctrl *Controller) serverOf(id string) string {
	sid, _ := kit.SplitServerEntityID(id)
	return kit.NormalizeServerID(sid)
}

// HiveStarts reports whether the message box of a chat is about to start a
// hive.
func (ctrl *Controller) HiveStarts(at kit.HivePlace) bool { return ctrl.startAt(at) != nil }

// StartHive sets the message box of a chat up for a hive, and reports whether
// it did: a chat that is a hive already goes back to it, with what the person
// wrote in its composer.
func (ctrl *Controller) StartHive(at kit.HivePlace, draft string, keepGoing bool) bool {
	if e, ok := ctrl.host.Rooms().ForHome(at.SessionID); ok {
		if draft = strings.TrimSpace(draft); keepGoing {
			draft = strings.TrimSpace("/goal " + draft)
		}
		if draft != "" {
			if ctrl.drafts == nil {
				ctrl.drafts = map[string]string{}
			}
			ctrl.drafts[e.Key] = draft
		}
		ctrl.host.OpenRoom(e.Key)
		return false
	}
	s := ctrl.startAt(at)
	if s == nil {
		key, now := startKey{at.BlockID, at.SessionID}, ctrl.now()
		if s = ctrl.putAway[key]; s != nil {
			// The people the person had put together come back as they were.
			delete(ctrl.putAway, key)
			for _, d := range s.team {
				d.since = now
			}
			s.since = now
		} else {
			id := ctrl.freshRoomID(now)
			s = &starter{at: at, roomID: id, seed: id, filled: true, since: now}
		}
		if ctrl.starts == nil {
			ctrl.starts = map[startKey]*starter{}
		}
		ctrl.starts[key] = s
		s = ctrl.startAt(at)
		ctrl.host.LoadAgents(ctrl.starterServer(s))
	}
	s.keepGoing = s.keepGoing || keepGoing
	return true
}

// freshRoomID is the id of a new hive. Its names come from the id, so it takes
// one whose names no hive that still goes on has, as long as there are any.
func (ctrl *Controller) freshRoomID(now time.Time) string {
	used := map[string]bool{}
	for _, e := range ctrl.host.Rooms().Shown() {
		if e.State != agentproto.RoomStateEnded {
			used[agentproto.RoomMemberNames(e.NameSeed())[0]] = true
		}
	}
	id := ""
	for range 24 {
		id = agentproto.NewRoomID(now.UnixMilli(), rand.Uint64())
		if !used[agentproto.RoomMemberNames(id)[0]] {
			break
		}
	}
	return id
}

// LeaveHiveStart gives the message box back to the chat's one agent. The hive
// is put away as it stands, for when the person changes their mind again.
func (ctrl *Controller) LeaveHiveStart(at kit.HivePlace) {
	s := ctrl.startAt(at)
	if s == nil || s.busy {
		return
	}
	s.err = ""
	s.closeCards()
	key := startKey{at.BlockID, at.SessionID}
	delete(ctrl.starts, key)
	if ctrl.putAway == nil {
		ctrl.putAway = map[startKey]*starter{}
	}
	ctrl.putAway[key] = s
}

// startAt is the hive being put together in the message box at at. In another
// project the person's choices are for other computers, so it starts over.
func (ctrl *Controller) startAt(at kit.HivePlace) *starter {
	s := ctrl.starts[startKey{at.BlockID, at.SessionID}]
	if s == nil {
		return nil
	}
	moved := s.at.ProjectID != at.ProjectID
	s.at = at
	if moved && !s.busy {
		s.team, s.filled, s.err = nil, true, ""
		ctrl.host.LoadAgents(ctrl.starterServer(s))
	}
	return s
}

// starterServer is the computer the hive lives on.
func (ctrl *Controller) starterServer(s *starter) string {
	if s.invite != "" {
		if e, ok := ctrl.host.Rooms().Room(s.invite); ok {
			return e.ServerID
		}
	}
	return ctrl.serverOf(kit.FirstNonEmptyString(s.at.ProjectID, s.at.SessionID))
}

// serverOfDraft is the computer a member runs on.
func (ctrl *Controller) serverOfDraft(s *starter, d *memberDraft) string {
	return kit.FirstNonEmptyString(d.Computer, ctrl.starterServer(s))
}

// ---- The team Kong fills in ----

// firstTeam is who the hive starts with until the person says otherwise: the
// chat's own agent, or for a new chat what it is set to run on, and beside it
// whoever was in the project's last hive, or else other agents of that
// computer. Somebody new for a running hive is an agent nobody there runs yet.
func (ctrl *Controller) firstTeam(tx locales.Messages, s *starter) []kit.HiveAgent {
	server := ctrl.starterServer(s)
	def := ctrl.host.DefaultEngine(server)
	var used []string
	var team []kit.HiveAgent
	most := firstMembers
	switch {
	case s.invite != "":
		most = 1
		if e, ok := ctrl.host.Rooms().Room(s.invite); ok {
			for _, m := range e.Members {
				if !m.Left {
					used = append(used, agentproto.NormalizeEngine(m.Agent))
				}
			}
		}
	default:
		first := s.at.First
		if first.Engine = agentproto.NormalizeEngine(kit.FirstNonEmptyString(first.Engine, def)); s.at.SessionID != "" {
			most = 2
			if sess, ok := ctrl.host.FindSession(s.at.SessionID); ok {
				first = agentOf(sess)
			}
			if at := ctrl.serverOf(s.at.SessionID); at != server {
				first.Computer = at
			}
		}
		used = append(used, first.Engine)
		team = append(team, first)
		if last := ctrl.lastTeam(tx, s, server); len(last) > 0 {
			return append(team, last...)
		}
	}
	for _, eng := range agentproto.AgentEngines {
		if len(team) == most {
			break
		}
		if has, _ := ctrl.host.Installed(server, eng); has && !slices.Contains(used, eng) && !ctrl.host.SignedOut(server, eng) {
			team = append(team, kit.HiveAgent{Engine: eng})
		}
	}
	if len(team) == 0 || s.invite == "" && len(team) == 1 {
		team = append(team, kit.HiveAgent{Engine: def})
	}
	return team
}

// agentOf is what a session runs on.
func agentOf(sess agentproto.Session) kit.HiveAgent {
	sel := sess.EffectiveUserSelection()
	return kit.HiveAgent{Engine: sess.EffectiveUserSelectionEngine(), Model: sel.Model, Effort: sel.Effort, Tier: sel.ServiceTier}
}

// lastTeam is who was in the project's last hive beside its first member, as
// far as they can work on this one.
func (ctrl *Controller) lastTeam(tx locales.Messages, s *starter, server string) []kit.HiveAgent {
	var last *agentchat.RoomEntry
	for _, e := range ctrl.host.Rooms().Rooms() {
		if e.ProjectID == s.at.ProjectID && e.Bot == "" && (last == nil || e.OpenedAtMs > last.OpenedAtMs) {
			last = e
		}
	}
	if last == nil {
		return nil
	}
	var team []kit.HiveAgent
	for _, m := range last.Members {
		if m.Left || m.ID == last.Opener || len(team) == mostMembers-1 {
			continue
		}
		a := kit.HiveAgent{Engine: agentproto.NormalizeEngine(m.Agent), Model: m.Model}
		if sess, ok := ctrl.host.FindSession(m.SessionID); ok {
			a = agentOf(sess)
		}
		on := server
		if m.ComputerName != "" {
			at := slices.IndexFunc(ctrl.host.Computers(tx, server), func(pc Computer) bool { return pc.Label == m.ComputerName && pc.Why == "" })
			if at < 0 {
				continue
			}
			on = ctrl.host.Computers(tx, server)[at].ServerID
			a.Computer = on
		}
		if has, known := ctrl.host.Installed(on, a.Engine); known && !has || ctrl.host.SignedOut(on, a.Engine) {
			continue
		}
		if has, known := ctrl.host.HasModel(on, a.Engine, a.Model); a.Model != "" && known && !has {
			a.Model, a.Effort, a.Tier = "", "", ""
		}
		team = append(team, a)
	}
	return team
}

// fill puts the first team in, or in its place what the computer turned out to
// have.
func (ctrl *Controller) fill(tx locales.Messages, s *starter) {
	first := ctrl.firstTeam(tx, s)
	if slices.EqualFunc(s.team, first, func(d *memberDraft, a kit.HiveAgent) bool { return d.HiveAgent == a }) {
		return
	}
	came := s.since
	if len(s.team) > 0 {
		came = s.team[0].since
	}
	s.team = nil
	for i, a := range first {
		d := ctrl.join(s, a)
		d.own, d.since = i == 0 && s.invite == "" && s.at.SessionID != "", came
	}
}

// join puts one more member into the team, under the next name.
func (ctrl *Controller) join(s *starter, a kit.HiveAgent) *memberDraft {
	var taken []string
	if e, ok := ctrl.host.Rooms().Room(s.invite); ok {
		for _, m := range e.Members {
			taken = append(taken, m.Name)
		}
	}
	for _, d := range s.team {
		taken = append(taken, d.name)
	}
	s.joined++
	d := &memberDraft{HiveAgent: a, name: agentproto.NextRoomName(s.seed, taken), id: s.joined, since: ctrl.now()}
	s.team = append(s.team, d)
	return d
}

// looksOf are the characters of the team, beside those who are there already.
func (ctrl *Controller) looksOf(s *starter) []agentproto.BotAvatar {
	var names []string
	if e, ok := ctrl.host.Rooms().Room(s.invite); ok {
		for _, m := range e.Members {
			names = append(names, m.Name)
		}
	}
	there := len(names)
	for _, d := range s.team {
		names = append(names, d.name)
	}
	return kit.HiveLooks(s.seed, names)[there:]
}

// settle keeps every member to an agent its computer has, as that becomes
// known. One moved to another computer keeps its agent and model when that one
// has them.
func (ctrl *Controller) settle(tx locales.Messages, s *starter) {
	if s.busy {
		return
	}
	if s.filled && slices.ContainsFunc(s.team, func(d *memberDraft) bool { return d.picker.Open }) {
		s.filled = false
	}
	// Nobody changes under the card the person looks at.
	if s.filled && !slices.ContainsFunc(s.team, func(d *memberDraft) bool { return d.card }) {
		ctrl.fill(tx, s)
	}
	for _, d := range s.team {
		if d.own {
			continue
		}
		server := ctrl.serverOfDraft(s, d)
		has, known := ctrl.host.Installed(server, d.Engine)
		if !known {
			continue
		}
		if !has {
			// Nobody can pick an agent that is not there: it was filled in
			// before the computer said what it has.
			if def := ctrl.host.DefaultEngine(server); def != d.Engine {
				d.Engine = def
				d.Model, d.Effort, d.Tier = "", "", ""
				d.picker.Reset(d.Engine)
			}
			d.moved = false
			continue
		}
		if !d.moved {
			continue
		}
		if d.Model == "" {
			d.moved = false
			continue
		}
		if has, known := ctrl.host.HasModel(server, d.Engine, d.Model); known {
			d.moved = false
			if !has {
				d.Model, d.Effort, d.Tier = "", "", ""
			}
		}
	}
}

// ---- What the person changes ----

// leave takes d out of the team.
func (s *starter) leave(d *memberDraft) {
	d.picker.Close()
	s.filled = false
	s.team = slices.DeleteFunc(s.team, func(o *memberDraft) bool { return o == d })
}

// leads puts d first: the first member answers what is for nobody by name.
func (s *starter) leads(d *memberDraft) {
	s.filled = false
	s.team = append([]*memberDraft{d}, slices.DeleteFunc(s.team, func(o *memberDraft) bool { return o == d })...)
}

// runOn runs d on another agent.
func (s *starter) runOn(d *memberDraft, engine string) {
	if d.Engine == engine {
		return
	}
	s.filled = false
	d.Engine, d.Model, d.Effort, d.Tier = engine, "", "", ""
	d.picker.Reset(engine)
}

// move runs d on another computer.
func (ctrl *Controller) move(s *starter, d *memberDraft, computer string) {
	if d.Computer == computer {
		return
	}
	s.filled = false
	d.picker.Close()
	d.Computer, d.moved, d.settingUp, d.setUpShown, d.setUpErr = computer, true, false, false, ""
	ctrl.host.LoadAgents(ctrl.serverOfDraft(s, d))
}

// ---- What keeps it from starting ----

// noAgents reports a computer that said it has no agent at all.
func (ctrl *Controller) noAgents(serverID string) bool {
	return !slices.ContainsFunc(agentproto.AgentEngines, func(eng string) bool {
		has, known := ctrl.host.Installed(serverID, eng)
		return has || !known
	})
}

// computerOf is the computer d runs on, among those in reach.
func (ctrl *Controller) computerOf(tx locales.Messages, s *starter, d *memberDraft) (Computer, bool) {
	server := ctrl.serverOfDraft(s, d)
	for _, pc := range ctrl.host.Computers(tx, ctrl.starterServer(s)) {
		if pc.ServerID == server {
			return pc, true
		}
	}
	return Computer{}, false
}

// cannotStart says why d cannot start as it stands, "" when nothing is known
// against it.
func (ctrl *Controller) cannotStart(tx locales.Messages, s *starter, d *memberDraft) string {
	if d.own {
		return ""
	}
	pc, ok := ctrl.computerOf(tx, s, d)
	if !ok {
		if d.Computer == "" {
			return ""
		}
		return tx.RoomComputerAwayFmt(ctrl.host.ServerLabel(d.Computer))
	}
	if pc.Why != "" {
		return pc.Label + " · " + pc.Why
	}
	if ctrl.noAgents(pc.ServerID) {
		return tx.RoomNoAgentsFmt(pc.Label)
	}
	return ""
}

// HiveCanStart reports whether everybody in the team of a message box can
// start.
func (ctrl *Controller) HiveCanStart(tx locales.Messages, at kit.HivePlace) bool {
	s := ctrl.startAt(at)
	return s != nil && ctrl.teamCanStart(tx, s)
}

func (ctrl *Controller) teamCanStart(tx locales.Messages, s *starter) bool {
	return !s.busy && len(s.team) > 0 && !slices.ContainsFunc(s.team, func(d *memberDraft) bool { return ctrl.cannotStart(tx, s, d) != "" })
}

// with is what the hive's computer is asked for: each member as it shows.
func (ctrl *Controller) with(tx locales.Messages, s *starter) []agentchat.RoomWith {
	room := ctrl.starterServer(s)
	var out []agentchat.RoomWith
	for _, d := range s.team {
		if d.own {
			continue
		}
		w := d.asked()
		if d.Computer != "" && d.Computer != room {
			w.Computer = ctrl.host.ServerLabel(d.Computer)
			if pc, ok := ctrl.computerOf(tx, s, d); ok {
				w.Computer = pc.Ref
			}
		}
		out = append(out, w)
	}
	return out
}

func (d *memberDraft) asked() agentchat.RoomWith {
	return agentchat.RoomWith{
		Name: d.name, Agent: agentproto.NormalizeEngine(d.Engine), Model: strings.TrimSpace(d.Model),
		ReasoningEffort: strings.TrimSpace(d.Effort), ServiceTier: strings.TrimSpace(d.Tier),
	}
}

// closeCard closes the card that shows, and reports whether one did.
func (s *starter) closeCard() bool {
	if !s.adding && !s.how && !slices.ContainsFunc(s.team, func(d *memberDraft) bool { return d.card }) {
		return false
	}
	s.closeCards()
	return true
}

func (s *starter) closeCards() {
	s.adding, s.how = false, false
	for _, d := range s.team {
		d.card = false
		d.picker.Close()
	}
}

// ---- Starting ----

// OpenHive starts the hive with goal as the person's message, and reports
// whether it is on its way. The block shows it at once, while its members come.
// When it cannot start, the chat comes back with the reason and the message.
func (ctrl *Controller) OpenHive(tx locales.Messages, at kit.HivePlace, goal string) bool {
	goal = strings.TrimSpace(goal)
	s := ctrl.startAt(at)
	if s == nil || goal == "" || !ctrl.teamCanStart(tx, s) {
		return false
	}
	s.closeCards()
	s.busy, s.err = true, ""
	req := agentchat.RoomOpenRequest{
		ID: s.roomID, ProjectID: s.at.ProjectID, SessionID: s.at.SessionID, Goal: goal,
		With: ctrl.with(tx, s), KeepGoing: s.keepGoing,
	}
	if s.at.SessionID == "" {
		req.RuntimeMode, req.Issue = s.at.RuntimeMode, s.at.Issue
	} else {
		req.Opener = s.team[0].asked()
		if sess, ok := ctrl.host.FindSession(s.at.SessionID); ok {
			req.Title = strings.TrimSpace(sess.Title)
		}
	}
	switch {
	case s.each:
		req.Mode = agentproto.RoomModeEach
	case s.files == 1:
		req.Files = agentproto.RoomFilesOwn
	case s.files == 2:
		req.Files = agentproto.RoomFilesShared
	}
	rooms := ctrl.host.Rooms()
	key := rooms.Expect(req, ctrl.now().UnixMilli()).Key
	ctrl.host.ShowRoomIn(at.BlockID, key)
	rooms.Open(req, func(e *agentchat.RoomEntry, err error) {
		s.busy = false
		if err != nil {
			s.err, s.back = ctrl.host.FormatError(err), goal
			ctrl.host.LeaveRoom(key)
			return
		}
		delete(ctrl.starts, startKey{at.BlockID, at.SessionID})
		ctrl.host.SettleRoom(key, e.Key)
	})
	return true
}

// TakeHiveDraft gives the message of a hive that could not start back to the
// message box, once.
func (ctrl *Controller) TakeHiveDraft(at kit.HivePlace) string {
	s := ctrl.startAt(at)
	if s == nil {
		return ""
	}
	back := s.back
	s.back = ""
	return back
}

// invite brings the team into the hive that runs.
func (ctrl *Controller) invite(tx locales.Messages, s *starter, done func()) {
	if !ctrl.teamCanStart(tx, s) {
		return
	}
	s.closeCards()
	s.busy, s.err = true, ""
	ctrl.host.Rooms().Invite(s.invite, ctrl.with(tx, s), func(err error) {
		s.busy = false
		if err != nil {
			s.err = ctrl.host.FormatError(err)
			return
		}
		done()
	})
}

// bringIn is a team about to join e from a block, with somebody in it already.
func (ctrl *Controller) bringIn(e *agentchat.RoomEntry, blockID string) *starter {
	ctrl.host.LoadAgents(e.ServerID)
	return &starter{at: kit.HivePlace{BlockID: blockID, ProjectID: e.ProjectID}, roomID: e.ID, seed: e.NameSeed(), invite: e.Key, filled: true, since: ctrl.now()}
}
