package agentchat

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"kong/internal/agentproto"
)

// IssuesHost is what the store of tasks needs from the app: the computers, a
// way to call them, and what is known of the things tasks link.
type IssuesHost interface {
	NormalizeServerID(serverID string) string
	SplitServerEntityID(id string) (serverID, rawID string)
	// ServerIDForDevice is what the app calls the computer with a host ID.
	ServerIDForDevice(hostID string) string
	HasControlBackendFor(serverID string) bool
	// ServerIDs are the computers in reach, and HasServer reports whether one
	// still belongs to the user, in reach or not.
	ServerIDs() []string
	HasServer(serverID string) bool
	RunAgentRPC(fn func())
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error
	PostUIUpdate(fn func())
	InvalidateAllWindows()
	// IssueResource looks up a chat, a hive, or another thing the app itself
	// knows as it is right now.
	IssueResource(agentproto.Resource) (agentproto.ResourceSeen, bool)
	// SaveIssues keeps a copy of a computer's tasks on this device.
	SaveIssues(serverID string, all []agentproto.IssueSummary)
}

// ErrIssueHomeAway says that the computer that keeps a task is not connected.
var ErrIssueHomeAway = errors.New("the computer that keeps this task is not connected")

const (
	issueReadTimeout  = 30 * time.Second
	issueWriteTimeout = 60 * time.Second
	// issueMoves is how often a call follows a task to its next home.
	issueMoves = 4
)

// IssueEntry is a task as this app knows it: as its home sent it, with the
// changes made here that the home has not answered yet.
type IssueEntry struct {
	agentproto.IssueSummary
	// ServerID is the computer that keeps it.
	ServerID string

	sent agentproto.IssueSummary
	// waiting are the changes the home has not answered, in order; the first is
	// on its way while sending.
	waiting []issueChange
	sending bool
	// read is the whole task as its home sent it, once something showed it, and
	// whole the same with the changes that wait.
	read, whole *agentproto.Issue
	reading     bool
	readErr     error
	earlier     bool
}

// Whole returns the task with its description, comments, and timeline, once it
// was read.
func (e *IssueEntry) Whole() (*agentproto.Issue, error) { return e.whole, e.readErr }

// Open reports whether the task is neither closed nor deleted.
func (e *IssueEntry) Open() bool {
	return e.State == agentproto.IssueOpenState && e.DeletedAtMs == 0
}

type issueChange struct {
	id      string
	records []agentproto.IssueRecord
	done    IssueDone
}

type issueServer struct {
	issues  map[string]*IssueEntry
	loaded  bool
	loading bool
	// connected says that the computer was in reach at the last look.
	connected bool
	again     unanswered
}

// IssuesController keeps the tasks of every computer of the user.
type IssuesController struct {
	host    IssuesHost
	servers map[string]*issueServer
	rev     uint64
	look    issueLook
	// searches are the last ones, the newest first: the list of the Tasks page and
	// the quick palette can search for different words at the same time.
	searches []*issueSearch
	now      func() time.Time
}

// issueLook is what is worked out from all tasks, at rev.
type issueLook struct {
	rev      uint64
	done     bool
	all      []*IssueEntry
	byLink   map[string][]*IssueEntry
	blockers map[string][]agentproto.IssueSummary
}

// NewIssuesController creates the store of tasks.
func NewIssuesController(host IssuesHost) *IssuesController {
	return &IssuesController{host: host, servers: map[string]*issueServer{}, now: time.Now}
}

// Rev changes whenever a task changes.
func (c *IssuesController) Rev() uint64 {
	if c == nil {
		return 0
	}
	c.syncConnections()
	return c.rev
}

// ForgetServers drops the tasks of every computer, once a phone goes through
// another computer (BotsController.ForgetServers).
func (c *IssuesController) ForgetServers() {
	clear(c.servers)
	c.rev++
}

func (c *IssuesController) server(sid string) *issueServer {
	st := c.servers[sid]
	if st == nil {
		st = &issueServer{issues: map[string]*IssueEntry{}}
		c.servers[sid] = st
	}
	return st
}

// syncConnections loads the tasks of newly connected computers.
func (c *IssuesController) syncConnections() {
	live := map[string]bool{}
	for _, sid := range c.host.ServerIDs() {
		sid = c.host.NormalizeServerID(sid)
		if !c.host.HasControlBackendFor(sid) {
			continue
		}
		live[sid] = true
		st := c.server(sid)
		if !st.connected {
			st.connected, st.loaded = true, false
			c.rev++
		}
		if !st.loaded && !st.loading {
			st.loading = true
			c.load(sid, "", nil)
		}
	}
	for sid, st := range c.servers {
		if st.connected && !live[sid] {
			st.connected = false
			c.rev++
		}
	}
}

// load reads the tasks of a computer page by page.
func (c *IssuesController) load(sid, after string, got []agentproto.IssueSummary) {
	st := c.server(sid)
	var out agentproto.IssueListOutput
	c.call(sid, "agent.issue.list", issueReadTimeout, agentproto.IssueListInput{After: after}, &out, func(err error) {
		if err != nil {
			st.loading = false
			// Loaded, so the next try does not come with the next frame.
			if st.loaded = !errors.Is(err, ErrIssueHomeAway); st.loaded {
				st.again.failed(c.host.PostUIUpdate, "issues", func() {
					if !st.loading {
						st.loading = true
						c.load(sid, "", nil)
					}
				})
			}
			return
		}
		got = append(got, out.Issues...)
		if out.More && len(out.Issues) > 0 {
			c.load(sid, out.Issues[len(out.Issues)-1].ID, got)
			return
		}
		st.loading, st.loaded = false, true
		st.again.answered()
		seen := map[string]bool{}
		for _, s := range got {
			seen[s.ID] = true
			c.apply(sid, s)
		}
		for id := range st.issues {
			if !seen[id] {
				delete(st.issues, id)
			}
		}
		c.rev++
		c.save(sid)
	})
}

// ApplyCached shows a computer's tasks as they were last seen, until the
// computer itself answers.
func (c *IssuesController) ApplyCached(serverID string, all []agentproto.IssueSummary) {
	sid := c.host.NormalizeServerID(serverID)
	if c.server(sid).loaded {
		return
	}
	for _, s := range all {
		c.apply(sid, s)
	}
	c.rev++
}

func (c *IssuesController) save(sid string) {
	var all []agentproto.IssueSummary
	for _, e := range c.server(sid).issues {
		all = append(all, e.sent)
	}
	c.host.SaveIssues(sid, all)
}

// apply stores a task as its home sent it, unless more is known already.
func (c *IssuesController) apply(sid string, s agentproto.IssueSummary) *IssueEntry {
	st := c.server(sid)
	e := st.issues[s.ID]
	if e == nil {
		e = &IssueEntry{ServerID: sid}
		st.issues[s.ID] = e
	}
	if s.LastSeq >= e.sent.LastSeq {
		e.sent = s
	}
	e.compose()
	return e
}

// compose works out what shows: what the home sent, and the changes that wait.
func (e *IssueEntry) compose() {
	e.IssueSummary, e.whole = e.sent, e.read
	if len(e.waiting) == 0 {
		return
	}
	is := agentproto.Issue{IssueSummary: e.sent}
	if e.read != nil {
		is = *e.read
		is.IssueSummary = e.sent
	}
	for _, ch := range e.waiting {
		for _, r := range ch.records {
			is = issueWith(is, r)
		}
	}
	e.IssueSummary = is.IssueSummary
	if e.read != nil {
		e.whole = &is
	}
}

// HandleServerEvent applies agent_issue_changed from a computer. It reports
// whether something on screen may have changed.
func (c *IssuesController) HandleServerEvent(serverID string, raw json.RawMessage) bool {
	var s agentproto.IssueSummary
	if json.Unmarshal(raw, &s) != nil || s.ID == "" {
		return false
	}
	sid := c.host.NormalizeServerID(serverID)
	c.apply(sid, s)
	c.rev++
	c.save(sid)
	return true
}

func (c *IssuesController) looked() *issueLook {
	if rev := c.Rev(); c.look.done && c.look.rev == rev {
		return &c.look
	}
	l := issueLook{rev: c.rev, done: true, byLink: map[string][]*IssueEntry{}}
	byID := map[string]*IssueEntry{}
	for sid, st := range c.servers {
		if !st.connected && !c.host.HasServer(sid) {
			continue
		}
		for id, e := range st.issues {
			// A task that just moved shows once, where it is now.
			if o := byID[id]; e.MovedTo == "" && (o == nil || e.LastSeq > o.LastSeq) {
				byID[id] = e
			}
		}
	}
	open := make([]agentproto.IssueSummary, 0, len(byID))
	for _, e := range byID {
		l.all = append(l.all, e)
		open = append(open, e.IssueSummary)
	}
	slices.SortFunc(l.all, func(a, b *IssueEntry) int {
		return cmp.Or(cmp.Compare(b.UpdatedAtMs, a.UpdatedAtMs), cmp.Compare(a.ID, b.ID))
	})
	for _, e := range l.all {
		if e.DeletedAtMs != 0 {
			continue
		}
		for _, link := range e.Links {
			key := link.Key()
			if !slices.Contains(l.byLink[key], e) {
				l.byLink[key] = append(l.byLink[key], e)
			}
		}
	}
	l.blockers = agentproto.IssueBlockers(open)
	c.look = l
	return &c.look
}

// All lists every task of every computer, the last changed first, with those
// closed and those deleted in the last days.
func (c *IssuesController) All() []*IssueEntry {
	if c == nil {
		return nil
	}
	return c.looked().all
}

// Get finds a task by its ID, wherever its home is.
func (c *IssuesController) Get(id string) (*IssueEntry, bool) {
	if c == nil || id == "" {
		return nil, false
	}
	c.syncConnections()
	var best *IssueEntry
	for _, st := range c.servers {
		e := st.issues[id]
		if e == nil {
			continue
		}
		if best == nil || best.MovedTo != "" && e.MovedTo == "" || (best.MovedTo == "") == (e.MovedTo == "") && e.LastSeq > best.LastSeq {
			best = e
		}
	}
	return best, best != nil
}

// Loading reports whether a computer in reach has not told of its tasks yet.
func (c *IssuesController) Loading() bool {
	c.syncConnections()
	for _, st := range c.servers {
		if st.connected && !st.loaded {
			return true
		}
	}
	return false
}

// Reachable reports whether the home of a task can be asked now.
func (c *IssuesController) Reachable(e *IssueEntry) bool {
	return e != nil && c.host.HasControlBackendFor(e.ServerID)
}

// Linking lists the tasks that link a resource, the last changed first.
func (c *IssuesController) Linking(r agentproto.Resource) []*IssueEntry {
	if c == nil {
		return nil
	}
	return c.looked().byLink[r.Key()]
}

// Now works out what an open task is doing.
func (c *IssuesController) Now(e *IssueEntry) agentproto.IssueNow {
	return e.IssueSummary.Now(c.Live, c.looked().blockers[e.ID])
}

// Live looks up what a task links as it is right now.
func (c *IssuesController) Live(r agentproto.Resource) (agentproto.ResourceSeen, bool) {
	if r.Kind != agentproto.ResourceIssue {
		return c.host.IssueResource(r)
	}
	e, ok := c.Get(r.ID)
	if !ok || !c.Reachable(e) {
		return agentproto.ResourceSeen{}, false
	}
	return e.Seen(c.now().UnixMilli()), true
}

// Watch has the whole task read and kept current; whatever shows it calls this
// in every frame.
func (c *IssuesController) Watch(id string) {
	e, ok := c.Get(id)
	// While a change waits, its answer brings the whole task.
	if !ok || e.reading || len(e.waiting) > 0 || !c.Reachable(e) {
		return
	}
	if e.read != nil && e.read.LastSeq >= e.sent.LastSeq || e.readErr != nil && !c.retry(e) {
		return
	}
	e.reading, e.readErr = true, nil
	var out agentproto.IssueOutput
	c.call(e.ServerID, "agent.issue.get", issueReadTimeout, agentproto.IssueGetInput{ID: id}, &out, func(err error) {
		e.reading = false
		switch {
		case err != nil:
			e.readErr = err
		case len(e.waiting) == 0:
			// With a change on its way nobody knows whether this has it.
			c.received(e, out.Issue)
		}
		c.rev++
	})
}

// retry reports whether a task that could not be read is tried again: once it
// changed. The user can also ask with Reread.
func (c *IssuesController) retry(e *IssueEntry) bool {
	return e.read != nil && e.read.LastSeq < e.sent.LastSeq
}

// Reread reads a task again after an error.
func (c *IssuesController) Reread(id string) {
	if e, ok := c.Get(id); ok {
		e.readErr = nil
		c.Watch(id)
	}
}

// received takes a whole task its home sent.
func (c *IssuesController) received(e *IssueEntry, is agentproto.Issue) {
	if e.read != nil && is.LastSeq < e.read.LastSeq {
		return
	}
	if e.read != nil && is.Earlier != 0 && len(e.read.Timeline) > 0 && e.read.Timeline[0].Seq < is.Earlier {
		is = withEarlier(is, *e.read)
	}
	e.read, e.readErr = &is, nil
	if is.LastSeq >= e.sent.LastSeq {
		e.sent = is.IssueSummary
	}
	e.compose()
}

// Earlier reads the part of a task's timeline before what is shown.
func (c *IssuesController) Earlier(id string) {
	e, ok := c.Get(id)
	if !ok || e.read == nil || e.read.Earlier == 0 || e.earlier || !c.Reachable(e) {
		return
	}
	e.earlier = true
	var out agentproto.IssueOutput
	c.call(e.ServerID, "agent.issue.get", issueReadTimeout, agentproto.IssueGetInput{ID: id, Before: e.read.Earlier}, &out, func(err error) {
		e.earlier = false
		if err == nil && e.read != nil {
			is := withEarlier(*e.read, out.Issue)
			e.read = &is
			e.compose()
			c.rev++
		}
	})
}

// LoadingEarlier reports whether Earlier is at work.
func (e *IssueEntry) LoadingEarlier() bool { return e.earlier }

// NewIssueChange makes up the ID of a change, under which its home applies it
// once however often it arrives.
func NewIssueChange() string { return "change-" + rand.Text() }

// IssueDone hears how a change ended: with the task as it stands then, or with
// the reason why nothing changed.
type IssueDone func(e *IssueEntry, err error)

// Change adds records to a task. They show at once and go again if its home
// refuses them.
func (c *IssuesController) Change(id string, done IssueDone, records ...agentproto.IssueRecord) {
	e, ok := c.Get(id)
	if !ok || !c.Reachable(e) {
		if done != nil {
			done(e, ErrIssueHomeAway)
		}
		return
	}
	at := c.now().UnixMilli()
	for i := range records {
		records[i].AtMs, records[i].By = at, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	}
	e.waiting = append(e.waiting, issueChange{id: NewIssueChange(), records: records, done: done})
	e.compose()
	c.rev++
	c.sendNext(e)
}

// sendNext sends the first change that waits. The next one goes once the home
// has answered, so changes arrive in the order in which they were made.
func (c *IssuesController) sendNext(e *IssueEntry) {
	if e.sending || len(e.waiting) == 0 {
		return
	}
	e.sending = true
	ch := e.waiting[0]
	in := agentproto.IssueChangeInput{ID: e.ID, Change: ch.id, Records: ch.records}
	c.send(e.ServerID, "agent.issue.change", in, 0, func(sid string, is agentproto.Issue, err error) {
		e.waiting, e.sending = e.waiting[1:], false
		e := c.answered(e, sid, is, err)
		if ch.done != nil {
			ch.done(e, err)
		}
		c.sendNext(e)
	})
}

// answered takes the answer to a change of e and returns the task where it is
// now.
func (c *IssuesController) answered(e *IssueEntry, sid string, is agentproto.Issue, err error) *IssueEntry {
	c.rev++
	if err != nil {
		e.compose()
		return e
	}
	if sid != e.ServerID {
		// It has another home now; what is left here is its pointer.
		rest := e.waiting
		e.waiting, e.sent.MovedTo = nil, is.Home
		e.compose()
		e = c.apply(sid, is.IssueSummary)
		e.waiting = append(e.waiting, rest...)
	}
	c.received(e, is)
	e.compose()
	return e
}

// send calls the home of a task, and its next home when it has moved.
func (c *IssuesController) send(sid, method string, in any, moves int, deliver func(sid string, is agentproto.Issue, err error)) {
	var out agentproto.IssueOutput
	c.call(sid, method, issueWriteTimeout, in, &out, func(err error) {
		if err == nil && out.Issue.MovedTo != "" && moves < issueMoves {
			c.send(c.host.NormalizeServerID(c.host.ServerIDForDevice(out.Issue.MovedTo)), method, in, moves+1, deliver)
			return
		}
		deliver(sid, out.Issue, err)
	})
}

// Create makes a task on a computer. The change ID is made up by the caller,
// who uses it again to try once more.
func (c *IssuesController) Create(serverID, change string, open agentproto.IssueOpen, records []agentproto.IssueRecord, done IssueDone) {
	sid := c.host.NormalizeServerID(serverID)
	in := agentproto.IssueCreateInput{Change: change, Open: open, Records: records}
	c.send(sid, "agent.issue.create", in, 0, func(sid string, is agentproto.Issue, err error) {
		var e *IssueEntry
		if err == nil {
			e = c.apply(sid, is.IssueSummary)
			c.received(e, is)
			c.rev++
			c.save(sid)
		}
		if done != nil {
			done(e, err)
		}
	})
}

// Move gives a task another home, the device with that host ID.
func (c *IssuesController) Move(id, device string, done IssueDone) {
	e, ok := c.Get(id)
	if !ok || !c.Reachable(e) {
		done(e, ErrIssueHomeAway)
		return
	}
	var out agentproto.IssueOutput
	in := agentproto.IssueMoveInput{ID: id, Change: NewIssueChange(), To: device}
	c.call(e.ServerID, "agent.issue.move", 5*time.Minute, in, &out, func(err error) {
		if err == nil {
			e = c.answered(e, c.host.NormalizeServerID(c.host.ServerIDForDevice(device)), out.Issue, nil)
		}
		done(e, err)
	})
}

// NumberOn asks for the number a task would get on another computer.
func (c *IssuesController) NumberOn(serverID, id string, done func(int64, error)) {
	var out agentproto.IssueNumberOutput
	c.call(serverID, "agent.issue.number", issueReadTimeout, agentproto.IssueNumberInput{ID: id}, &out, func(err error) { done(out.Number, err) })
}

// Resolve asks a computer what a text names that a task can link.
func (c *IssuesController) Resolve(serverID string, in agentproto.IssueResolveInput, done func(agentproto.IssueResolveOutput, error)) {
	var out agentproto.IssueResolveOutput
	c.call(serverID, "agent.issue.resolve", issueWriteTimeout, in, &out, func(err error) { done(out, err) })
}

// Offers asks the computer of a project for its last commits or its files, for
// linking one.
func (c *IssuesController) Offers(serverID string, in agentproto.IssueOffersInput, done func([]agentproto.ResourceLink, error)) {
	var out agentproto.IssueOffersOutput
	c.call(serverID, "agent.issue.offers", issueReadTimeout, in, &out, func(err error) { done(out.Links, err) })
}

// ReadFile reads a file of a task whole.
func (c *IssuesController) ReadFile(e *IssueEntry, path string, done func([]byte, error)) {
	var data []byte
	var next func()
	next = func() {
		var out agentproto.IssueFileOutput
		in := agentproto.IssueFileInput{ID: e.ID, Path: path, Offset: int64(len(data))}
		c.call(e.ServerID, "agent.issue.file.read", issueReadTimeout, in, &out, func(err error) {
			data = append(data, out.Data...)
			if err == nil && len(out.Data) > 0 && int64(len(data)) < out.Size {
				next()
				return
			}
			done(data, err)
		})
	}
	next()
}

// call asks a computer and delivers the answer on the app's own thread.
func (c *IssuesController) call(serverID, method string, timeout time.Duration, in, out any, deliver func(error)) {
	sid := c.host.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		deliver(ErrIssueHomeAway)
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
