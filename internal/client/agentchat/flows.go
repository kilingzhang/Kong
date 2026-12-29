package agentchat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// FlowsHost is what the store of Workflows needs from the app: the computers
// and a way to call them.
type FlowsHost interface {
	NormalizeServerID(serverID string) string
	HasControlBackendFor(serverID string) bool
	// ServerIDs are the computers in reach, and HasServer reports whether one
	// still belongs to the user, in reach or not.
	ServerIDs() []string
	HasServer(serverID string) bool
	// ServerIDForDevice is what the app calls the computer with an ID.
	ServerIDForDevice(deviceID string) string
	RunAgentRPC(fn func())
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error
	PostUIUpdate(fn func())
	InvalidateAllWindows()
}

// ErrFlowHomeAway says that the computer that keeps a run or a Workflow is not
// connected.
var ErrFlowHomeAway = errors.New("the computer that keeps this Workflow is not connected")

const (
	flowReadTimeout = 30 * time.Second
	// A start may make a worktree, which takes its time in a large project.
	flowWriteTimeout = 3 * time.Minute
)

// FlowEntry is a run as this app knows it.
type FlowEntry struct {
	agentproto.FlowSummary
	// ServerID is the computer that keeps it.
	ServerID string

	// read is the whole run as its home sent it, once something showed it.
	read    *agentproto.Flow
	sharing []agentproto.FlowSummary
	reading bool
	readErr error
	// errSeq is the run's last record when reading it failed; it is read
	// again once it has changed.
	errSeq int64
	// acting counts what the user did to it that its home has not answered.
	acting int
	// renew has it read again though no record was added: what it says of
	// its Workflow depends on that Workflow, which changed.
	renew bool
}

// Whole returns the run with its drawing and visits, once it was read.
func (e *FlowEntry) Whole() (*agentproto.Flow, error) { return e.read, e.readErr }

// Sharing lists the other runs that work in the same folder.
func (e *FlowEntry) Sharing() []agentproto.FlowSummary { return e.sharing }

// Acting reports whether something the user did to the run is on its way.
func (e *FlowEntry) Acting() bool { return e.acting > 0 }

// Over reports whether the run has ended.
func (e *FlowEntry) Over() bool { return e.State == agentproto.FlowOver }

// Unwatched reports whether the run is under way and no chat follows it, so
// that Kong tells the user when it needs them.
func (e *FlowEntry) Unwatched() bool { return !e.Over() && !e.Owner.HasChat() }

// FlowTemplateEntry is a Workflow and the computer that keeps it.
type FlowTemplateEntry struct {
	agentproto.FlowTemplate
	ServerID string
}

type flowServer struct {
	runs map[string]*FlowEntry
	flowShelf
	// loaded and shelved say that the runs and the Workflows were read.
	loaded, loading   bool
	shelved, shelving bool
	// connected says that the computer was in reach at the last look, and
	// gone that it no longer belonged to the user then.
	connected, gone bool
	again           unanswered
}

// flowShelf is what a computer has to start runs with.
type flowShelf struct {
	templates []agentproto.FlowTemplate
	kinds     []agentproto.FlowKind
	// chooses says that it has a model that tells what words mean.
	chooses bool
}

// FlowsController keeps the Workflows and their runs of every computer of the
// user (docs/specs/workflows.md).
type FlowsController struct {
	host    FlowsHost
	servers map[string]*flowServer
	rev     uint64
	look    flowLook

	// OnNotice tells the user that a run needs them, or takes that back.
	OnNotice func(agentproto.FlowNotice)
}

// flowLook is what is worked out from all runs and Workflows, at rev.
type flowLook struct {
	rev       uint64
	done      bool
	runs      []*FlowEntry
	templates []FlowTemplateEntry
}

// NewFlowsController creates the store of Workflows.
func NewFlowsController(host FlowsHost) *FlowsController {
	return &FlowsController{host: host, servers: map[string]*flowServer{}}
}

// Rev changes whenever a run or a Workflow changes.
func (c *FlowsController) Rev() uint64 {
	if c == nil {
		return 0
	}
	c.syncConnections()
	return c.rev
}

// ForgetServers drops what is kept of every computer, once a phone goes
// through another computer (BotsController.ForgetServers).
func (c *FlowsController) ForgetServers() {
	clear(c.servers)
	c.rev++
}

func (c *FlowsController) server(sid string) *flowServer {
	st := c.servers[sid]
	if st == nil {
		st = &flowServer{runs: map[string]*FlowEntry{}}
		c.servers[sid] = st
	}
	return st
}

// syncConnections reads the runs and Workflows of newly connected computers.
func (c *FlowsController) syncConnections() {
	live := map[string]bool{}
	for _, sid := range c.host.ServerIDs() {
		sid = c.host.NormalizeServerID(sid)
		if !c.host.HasControlBackendFor(sid) {
			continue
		}
		live[sid] = true
		st := c.server(sid)
		if !st.connected {
			st.connected, st.loaded, st.shelved = true, false, false
			c.rev++
		}
		if !st.loaded && !st.loading {
			c.load(sid)
		}
		if !st.shelved && !st.shelving {
			c.shelve(sid)
		}
	}
	for sid, st := range c.servers {
		if st.connected && !live[sid] {
			st.connected = false
			c.rev++
		}
		if gone := !st.connected && !c.host.HasServer(sid); gone != st.gone {
			st.gone = gone
			c.rev++
		}
	}
}

// load reads the runs of a computer.
func (c *FlowsController) load(sid string) {
	st := c.server(sid)
	st.loading = true
	var out agentproto.FlowListOutput
	c.call(sid, "agent.flow.list", flowReadTimeout, nil, &out, func(err error) {
		st.loading = false
		if err != nil {
			// Loaded, so the next try does not come with the next frame.
			if st.loaded = !errors.Is(err, ErrFlowHomeAway); st.loaded {
				st.again.failed(c.host.PostUIUpdate, "flows", func() {
					if !st.loading {
						c.load(sid)
					}
				})
			}
			return
		}
		st.loaded = true
		st.again.answered()
		seen := map[string]bool{}
		for _, s := range out.Flows {
			seen[s.ID] = true
			c.apply(sid, s)
		}
		for id := range st.runs {
			if !seen[id] {
				delete(st.runs, id)
			}
		}
		c.rev++
	})
}

// shelve reads the Workflows of a computer and the user's own kinds of node.
func (c *FlowsController) shelve(sid string) {
	st := c.server(sid)
	st.shelving = true
	var out agentproto.FlowShelfOutput
	c.call(sid, "agent.flow.shelf", flowReadTimeout, nil, &out, func(err error) {
		st.shelving = false
		// Read, so the next try comes with the next change or connection.
		st.shelved = true
		if err == nil {
			st.templates, st.kinds, st.chooses = out.Templates, out.Kinds, out.Chooses
			c.rev++
		}
	})
}

// apply stores a run as its home sent it, unless more is known already.
func (c *FlowsController) apply(sid string, s agentproto.FlowSummary) *FlowEntry {
	st := c.server(sid)
	e := st.runs[s.ID]
	if e == nil {
		e = &FlowEntry{ServerID: sid}
		st.runs[s.ID] = e
	}
	if s.LastSeq >= e.LastSeq {
		e.FlowSummary = s
	}
	return e
}

// received takes a whole run its home sent.
func (c *FlowsController) received(sid string, out agentproto.FlowOutput) *FlowEntry {
	e := c.apply(sid, out.Flow.FlowSummary)
	if e.read == nil || out.Flow.LastSeq >= e.read.LastSeq {
		f := out.Flow
		e.read, e.sharing, e.readErr = &f, out.Sharing, nil
	}
	c.rev++
	return e
}

// Began takes in a run that a message to a chat started.
func (c *FlowsController) Began(serverID string, run agentproto.Flow) *FlowEntry {
	return c.received(c.host.NormalizeServerID(serverID), agentproto.FlowOutput{Flow: run})
}

// HandleServerEvent applies agent_flow_changed, agent_flow_shelf_changed, and
// agent_flow_notice from a computer. It reports whether something on screen may
// have changed.
func (c *FlowsController) HandleServerEvent(serverID, event string, raw json.RawMessage) bool {
	sid := c.host.NormalizeServerID(serverID)
	if event == "agent_flow_shelf_changed" {
		st := c.server(sid)
		if st.shelved = false; !st.shelving && c.host.HasControlBackendFor(sid) {
			c.shelve(sid)
		}
		c.renewFitted(sid)
		return false
	}
	if event == "agent_flow_notice" {
		var n agentproto.FlowNotice
		if json.Unmarshal(raw, &n) == nil && n.Flow != "" && c.OnNotice != nil {
			c.OnNotice(n)
		}
		return false
	}
	var s agentproto.FlowSummary
	if event != "agent_flow_changed" || json.Unmarshal(raw, &s) != nil || s.ID == "" {
		return false
	}
	if s.EndedAtMs < 0 {
		// Its home removed it.
		delete(c.server(sid).runs, s.ID)
	} else {
		c.apply(sid, s)
	}
	c.rev++
	return true
}

func (c *FlowsController) looked() *flowLook {
	if rev := c.Rev(); c.look.done && c.look.rev == rev {
		return &c.look
	}
	l := flowLook{rev: c.rev, done: true}
	for sid, st := range c.servers {
		if st.gone {
			continue
		}
		for _, e := range st.runs {
			l.runs = append(l.runs, e)
		}
		for _, t := range st.templates {
			l.templates = append(l.templates, FlowTemplateEntry{FlowTemplate: t, ServerID: sid})
		}
	}
	slices.SortFunc(l.runs, func(a, b *FlowEntry) int {
		return cmp.Or(cmp.Compare(b.UpdatedAtMs, a.UpdatedAtMs), cmp.Compare(a.ID, b.ID))
	})
	slices.SortStableFunc(l.templates, func(a, b FlowTemplateEntry) int {
		// Own ones by name, then those that come with Kong in their own order.
		switch {
		case a.BuiltIn != b.BuiltIn:
			if a.BuiltIn {
				return 1
			}
			return -1
		case a.BuiltIn:
			return cmp.Compare(a.ServerID, b.ServerID)
		}
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ServerID, b.ServerID), cmp.Compare(a.ID, b.ID))
	})
	c.look = l
	return &c.look
}

// Runs lists the runs of every computer, the last changed first.
func (c *FlowsController) Runs() []*FlowEntry {
	if c == nil {
		return nil
	}
	return c.looked().runs
}

// Unwatched reports whether a computer keeps a run under way that no chat
// follows, so that it has to know where the user is.
func (c *FlowsController) Unwatched(serverID string) bool {
	st := c.servers[c.host.NormalizeServerID(serverID)]
	if st == nil {
		return false
	}
	for _, e := range st.runs {
		if e.Unwatched() {
			return true
		}
	}
	return false
}

// Of lists the runs of an owner, such as a task or a chat, the last changed
// first. Those of a task are also the ones that its chats started.
func (c *FlowsController) Of(kind, id string) []*FlowEntry {
	var out []*FlowEntry
	for _, e := range c.Runs() {
		o := e.Owner
		if ref, ok := o.ForTask(); ok && kind == agentproto.FlowOwnerTask {
			o.Kind, o.ID = kind, ref.ID
		}
		if o.Kind == kind && o.ID == id {
			out = append(out, e)
		}
	}
	return out
}

// Get finds a run by its ID, wherever its home is.
func (c *FlowsController) Get(id string) (*FlowEntry, bool) {
	if c == nil || id == "" {
		return nil, false
	}
	c.syncConnections()
	for _, st := range c.servers {
		if e := st.runs[id]; e != nil {
			return e, true
		}
	}
	return nil, false
}

// Templates lists the Workflows of every computer: the user's own by name,
// then those that come with Kong.
func (c *FlowsController) Templates() []FlowTemplateEntry {
	if c == nil {
		return nil
	}
	return c.looked().templates
}

// Template finds a Workflow on a computer.
func (c *FlowsController) Template(serverID, id string) (FlowTemplateEntry, bool) {
	sid := c.host.NormalizeServerID(serverID)
	for _, t := range c.Templates() {
		if t.ServerID == sid && t.ID == id {
			return t, true
		}
	}
	return FlowTemplateEntry{}, false
}

// TemplateOf finds the Workflow a run began as, which another computer than
// that of the run may keep. serverID is the computer that keeps it.
func (c *FlowsController) TemplateOf(e *FlowEntry) (tpl FlowTemplateEntry, serverID string, ok bool) {
	if e == nil {
		return tpl, "", false
	}
	if serverID = e.ServerID; e.TemplateHome != "" {
		serverID = c.host.NormalizeServerID(c.host.ServerIDForDevice(e.TemplateHome))
	}
	if e.Template != "" {
		tpl, ok = c.Template(serverID, e.Template)
	}
	return tpl, serverID, ok
}

// ForProject finds the own version a project has of a Workflow, on the
// computer that keeps both.
func (c *FlowsController) ForProject(serverID, base string, project *agentproto.IssueProject) (FlowTemplateEntry, bool) {
	if project == nil || base == "" {
		return FlowTemplateEntry{}, false
	}
	sid := c.host.NormalizeServerID(serverID)
	for _, t := range c.Templates() {
		// A project of the computer itself is kept without a device.
		if p := t.Project; t.ServerID == sid && t.Base == base && p != nil && p.ID == project.ID && (p.Device == "" || project.Device == "" || p.Device == project.Device) {
			return t, true
		}
	}
	return FlowTemplateEntry{}, false
}

// Stands finds the version that runs where a Workflow is asked for in a
// project: the project's own, else the one for every project.
func (c *FlowsController) Stands(serverID, base, projectID string) (FlowTemplateEntry, bool) {
	if projectID != "" {
		if own, ok := c.ForProject(serverID, base, &agentproto.IssueProject{ID: projectID}); ok {
			return own, true
		}
	}
	sid := c.host.NormalizeServerID(serverID)
	for _, t := range c.Templates() {
		if base != "" && t.ServerID == sid && t.Base == base && t.Project == nil {
			return t, true
		}
	}
	return FlowTemplateEntry{}, false
}

// Goal finds the Workflow that takes what a run changed, from now on: the
// one the run began as where that is the user's own, and for one that comes
// with Kong the version that stands in for it in the run's project. there is
// false while there is none yet: the first change makes the project's own. ok is
// false where nothing takes a change: a run of one of Kong's without a
// project, of a Workflow that is gone, or of one another computer keeps.
func (c *FlowsController) Goal(e *FlowEntry) (tpl FlowTemplateEntry, there, ok bool) {
	tpl, _, ok = c.TemplateOf(e)
	switch {
	case !ok || e.TemplateHome != "":
		return tpl, false, false
	case !tpl.BuiltIn:
		return tpl, true, true
	case e.Project == nil:
		return tpl, false, false
	}
	if own, has := c.Stands(e.ServerID, tpl.ID, e.Project.ID); has {
		return own, true, true
	}
	return tpl, false, true
}

// Kinds lists the user's own kinds of node on a computer, by name.
func (c *FlowsController) Kinds(serverID string) []agentproto.FlowKind {
	c.syncConnections()
	return c.server(c.host.NormalizeServerID(serverID)).kinds
}

// SaveKind keeps a node of the user's own on a computer as its next version;
// one without an ID is new.
func (c *FlowsController) SaveKind(serverID string, k agentproto.FlowKind, done func(agentproto.FlowKind, error)) {
	sid := c.host.NormalizeServerID(serverID)
	var out agentproto.FlowKindOutput
	c.call(sid, "agent.flow.kind.save", flowWriteTimeout, agentproto.FlowKindInput{Kind: k}, &out, func(err error) {
		if err == nil {
			// Known at once; the computer's own word follows with
			// agent_flow_shelf_changed.
			st := c.server(sid)
			kinds := slices.DeleteFunc(slices.Clone(st.kinds), func(o agentproto.FlowKind) bool { return o.ID == out.Kind.ID })
			kinds = append(kinds, out.Kind)
			slices.SortFunc(kinds, func(a, b agentproto.FlowKind) int {
				return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
			})
			st.kinds = kinds
			c.rev++
		}
		done(out.Kind, err)
	})
}

// DeleteKind takes a node of the user's own out of the menu of kinds. Nodes
// made from it keep working.
func (c *FlowsController) DeleteKind(serverID, id string, done func(error)) {
	sid := c.host.NormalizeServerID(serverID)
	c.call(sid, "agent.flow.kind.delete", flowWriteTimeout, agentproto.FlowGetInput{ID: id}, nil, func(err error) {
		if err == nil {
			st := c.server(sid)
			st.kinds = slices.DeleteFunc(slices.Clone(st.kinds), func(o agentproto.FlowKind) bool { return o.ID == id })
			c.rev++
		}
		done(err)
	})
}

// Loading reports whether a computer in reach has not told of its runs and
// Workflows yet.
func (c *FlowsController) Loading() bool {
	c.syncConnections()
	for _, st := range c.servers {
		if st.connected && (!st.loaded || !st.shelved) {
			return true
		}
	}
	return false
}

// Connected reports whether a computer can be asked now, as it has to be to
// keep a change to one of its Workflows.
func (c *FlowsController) Connected(serverID string) bool {
	return c != nil && c.host.HasControlBackendFor(c.host.NormalizeServerID(serverID))
}

// Reachable reports whether the home of a run can be asked now.
func (c *FlowsController) Reachable(e *FlowEntry) bool {
	return e != nil && c.host.HasControlBackendFor(e.ServerID)
}

// Watch has the whole run read and kept current; whatever shows it calls this
// in every frame.
func (c *FlowsController) Watch(id string) {
	e, ok := c.Get(id)
	if !ok || e.reading || !c.Reachable(e) {
		return
	}
	if !e.renew && (e.read != nil && e.read.LastSeq >= e.LastSeq || e.readErr != nil && e.errSeq >= e.LastSeq) {
		return
	}
	e.reading, e.readErr, e.renew = true, nil, false
	sid := e.ServerID
	var out agentproto.FlowOutput
	c.call(sid, "agent.flow.get", flowReadTimeout, agentproto.FlowGetInput{ID: id}, &out, func(err error) {
		e.reading = false
		if err != nil {
			e.readErr, e.errSeq = err, e.LastSeq
			c.rev++
			return
		}
		c.received(sid, out)
	})
}

// Reread reads a run again after an error.
func (c *FlowsController) Reread(id string) {
	if e, ok := c.Get(id); ok {
		e.readErr, e.errSeq = nil, 0
		c.Watch(id)
	}
}

// FlowDone hears how something the user did ended: with the run as it stands
// then, or with the reason why nothing happened.
type FlowDone func(e *FlowEntry, err error)

// Begin starts a run on a computer. The change ID in it is made up by the
// caller, who uses it again to try once more.
func (c *FlowsController) Begin(serverID string, in agentproto.FlowBegin, done FlowDone) {
	sid := c.host.NormalizeServerID(serverID)
	var out agentproto.FlowOutput
	c.call(sid, "agent.flow.begin", flowWriteTimeout, in, &out, func(err error) {
		var e *FlowEntry
		if err == nil {
			e = c.received(sid, out)
		}
		if done != nil {
			done(e, err)
		}
	})
}

// Act does something to a run by hand: pause, resume, end, send back, run a
// node again, count it as passed, skip it, answer it, or change the drawing.
func (c *FlowsController) Act(in agentproto.FlowAct, done FlowDone) {
	e, ok := c.Get(in.Flow)
	if !ok || !c.Reachable(e) {
		if done != nil {
			done(e, ErrFlowHomeAway)
		}
		return
	}
	if in.Change == "" {
		in.Change = NewIssueChange()
	}
	e.acting++
	c.rev++
	sid := e.ServerID
	var out agentproto.FlowOutput
	c.call(sid, "agent.flow.act", flowWriteTimeout, in, &out, func(err error) {
		e.acting--
		c.rev++
		if err == nil {
			e = c.received(sid, out)
		}
		if done != nil {
			done(e, err)
		}
	})
}

// MakeTasks makes tasks of what a run found.
func (c *FlowsController) MakeTasks(in agentproto.FlowFileInput, done func(error)) {
	e, ok := c.Get(in.Flow)
	if !ok || !c.Reachable(e) {
		done(ErrFlowHomeAway)
		return
	}
	sid := e.ServerID
	var out agentproto.FlowFileOutput
	c.call(sid, "agent.flow.make_tasks", flowWriteTimeout, in, &out, func(err error) {
		if err == nil {
			c.received(sid, agentproto.FlowOutput{Flow: out.Flow, Sharing: e.sharing})
		}
		done(err)
	})
}

// Remove removes a run that is over.
func (c *FlowsController) Remove(id string, done func(error)) {
	e, ok := c.Get(id)
	if !ok || !c.Reachable(e) {
		done(ErrFlowHomeAway)
		return
	}
	sid := e.ServerID
	c.call(sid, "agent.flow.remove", flowWriteTimeout, agentproto.FlowGetInput{ID: id}, nil, func(err error) {
		if err == nil {
			delete(c.server(sid).runs, id)
			c.rev++
		}
		done(err)
	})
}

// Records reads the records of a run after a sequence number, for its
// history.
func (c *FlowsController) Records(id string, after int64, done func([]agentproto.FlowRecord, error)) {
	e, ok := c.Get(id)
	if !ok || !c.Reachable(e) {
		done(nil, ErrFlowHomeAway)
		return
	}
	var out agentproto.FlowRecordsOutput
	c.call(e.ServerID, "agent.flow.records", flowReadTimeout, agentproto.FlowRecordsInput{ID: id, After: after}, &out, func(err error) { done(out.Records, err) })
}

// ReadTemplate reads a Workflow in one version (0 is the newest) with what
// does not add up in its drawing, and its earlier versions when asked.
func (c *FlowsController) ReadTemplate(serverID, id string, version int, versions bool, done func(agentproto.FlowTemplateOutput, error)) {
	var out agentproto.FlowTemplateOutput
	in := agentproto.FlowTemplateGetInput{ID: id, Version: version, Versions: versions}
	c.call(serverID, "agent.flow.template.get", flowReadTimeout, in, &out, func(err error) { done(out, err) })
}

// WholeTemplate reads a Workflow with all it needs from its computer, the
// user's own nodes and Workflows inside it, so that a run on another one can
// begin as it.
func (c *FlowsController) WholeTemplate(serverID, id string, done func(agentproto.FlowTemplate, error)) {
	var out agentproto.FlowTemplateOutput
	c.call(serverID, "agent.flow.template.get", flowReadTimeout, agentproto.FlowTemplateGetInput{ID: id, Whole: true}, &out, func(err error) { done(out.Template, err) })
}

// SaveTemplate keeps a Workflow on a computer as its next version; one without
// an ID is new. changed says what this version changed.
func (c *FlowsController) SaveTemplate(serverID string, tpl agentproto.FlowTemplate, changed string, done func(agentproto.FlowTemplateOutput, error)) {
	c.saveTemplate(serverID, agentproto.FlowTemplateSaveInput{Template: tpl, Changed: changed}, done)
}

// PlaceTemplate keeps a Workflow too, and has it count for the project it
// names from now on, or for every project where it names none.
func (c *FlowsController) PlaceTemplate(serverID string, tpl agentproto.FlowTemplate, changed string, done func(agentproto.FlowTemplateOutput, error)) {
	c.saveTemplate(serverID, agentproto.FlowTemplateSaveInput{Template: tpl, Changed: changed, Place: true}, done)
}

func (c *FlowsController) saveTemplate(serverID string, in agentproto.FlowTemplateSaveInput, done func(agentproto.FlowTemplateOutput, error)) {
	sid := c.host.NormalizeServerID(serverID)
	var out agentproto.FlowTemplateOutput
	c.call(sid, "agent.flow.template.save", flowWriteTimeout, in, &out, func(err error) {
		if err == nil {
			c.shelved(sid, out.Template)
		}
		done(out, err)
	})
}

// TakeFit puts what a run did to one node into the Workflow the run began
// as, as that Workflow's next version.
func (c *FlowsController) TakeFit(serverID, flowID, node string, done func(agentproto.FlowTemplateOutput, error)) {
	sid := c.host.NormalizeServerID(serverID)
	var out agentproto.FlowTemplateOutput
	c.call(sid, "agent.flow.template.take", flowWriteTimeout, agentproto.FlowTakeInput{Flow: flowID, Node: node}, &out, func(err error) {
		if err == nil {
			c.shelved(sid, out.Template)
			c.renewFitted(sid)
		}
		done(out, err)
	})
}

// DeclineFit says that what a run did to one node is not wanted in its
// Workflow: the computer offers it no more, to this run and to the others
// that did the same.
func (c *FlowsController) DeclineFit(serverID, flowID, node string, done FlowDone) {
	sid := c.host.NormalizeServerID(serverID)
	var out agentproto.FlowOutput
	c.call(sid, "agent.flow.template.decline", flowWriteTimeout, agentproto.FlowTakeInput{Flow: flowID, Node: node}, &out, func(err error) {
		var e *FlowEntry
		if err == nil {
			e = c.received(sid, out)
			c.renewFitted(sid)
		}
		if done != nil {
			done(e, err)
		}
	})
}

// renewFitted has the runs of a computer that differ from their Workflow
// read again: whether the Workflow has a difference too is said with the
// run, and the Workflows of that computer changed.
func (c *FlowsController) renewFitted(sid string) {
	for _, e := range c.server(sid).runs {
		if e.read != nil && len(e.read.Fits) > 0 {
			e.renew = true
			c.rev++
		}
	}
}

// shelved puts a saved Workflow among those known of its computer at once;
// the computer's own word follows with agent_flow_shelf_changed.
func (c *FlowsController) shelved(sid string, tpl agentproto.FlowTemplate) {
	st := c.server(sid)
	if i := slices.IndexFunc(st.templates, func(t agentproto.FlowTemplate) bool { return t.ID == tpl.ID }); i >= 0 {
		st.templates[i] = tpl
	} else {
		st.templates = append(st.templates, tpl)
	}
	c.rev++
}

// DeleteTemplate removes a Workflow of the user's own. Runs of it go on.
func (c *FlowsController) DeleteTemplate(serverID, id string, done func(error)) {
	sid := c.host.NormalizeServerID(serverID)
	c.call(sid, "agent.flow.template.delete", flowWriteTimeout, agentproto.FlowGetInput{ID: id}, nil, func(err error) {
		if err == nil {
			st := c.server(sid)
			st.templates = slices.DeleteFunc(st.templates, func(t agentproto.FlowTemplate) bool { return t.ID == id })
			c.rev++
		}
		done(err)
	})
}

// Try has a computer say what a rule or a script of a Workflow would do. No
// run changes by it. A script runs as long as it runs: there is no limit on
// it here, and what comes back calls it off.
func (c *FlowsController) Try(serverID string, in agentproto.FlowTry, done func(agentproto.FlowTried, error)) (stop func()) {
	sid := c.host.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		done(agentproto.FlowTried{}, ErrFlowHomeAway)
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.host.RunAgentRPC(func() {
		defer cancel()
		var out agentproto.FlowTryOutput
		err := c.host.CallServerNode(ctx, sid, "agent.flow.try", in, &out)
		c.host.PostUIUpdate(func() {
			done(out.Tried, err)
			c.host.InvalidateAllWindows()
		})
	})
	return cancel
}

// Write has the AI provider of a computer write the code of a rule or a
// script from the words it stands under. Nothing is kept by it.
func (c *FlowsController) Write(serverID string, in agentproto.FlowWrite, done func(agentproto.FlowWritten, error)) {
	var out agentproto.FlowWriteOutput
	c.call(serverID, "agent.flow.write", flowChooseTimeout, in, &out, func(err error) { done(out.Written, err) })
}

// call asks a computer and delivers the answer on the app's own thread.
func (c *FlowsController) call(serverID, method string, timeout time.Duration, in, out any, deliver func(error)) {
	sid := c.host.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		deliver(ErrFlowHomeAway)
		return
	}
	c.host.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		err := c.host.CallServerNode(ctx, sid, method, in, out)
		c.host.PostUIUpdate(func() {
			deliver(err)
			c.host.InvalidateAllWindows()
		})
	})
}
