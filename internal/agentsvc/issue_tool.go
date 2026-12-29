//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
	"kong/internal/kongproto"
)

// The task tool (docs/specs/tasks.md 5): what an agent does with tasks on any of
// the user's computers, and `kong task` for the user. Without a task in the
// call it is about the one the chat works on.

type issueToolInput struct {
	Action string `json:"action"`
	Task   string `json:"task"`

	Query     string `json:"query"`
	ProjectID string `json:"project_id"`
	Closed    bool   `json:"closed"`
	Limit     int    `json:"limit"`
	Before    int64  `json:"before"`

	Title       *string   `json:"title"`
	Description *string   `json:"description"`
	Stage       *string   `json:"stage"`
	Priority    *string   `json:"priority"`
	Labels      *[]string `json:"labels"`
	Computer    string    `json:"computer"`
	Done        []string  `json:"done"`
	NotDone     []string  `json:"not_done"`
	State       string    `json:"state"`
	DuplicateOf string    `json:"duplicate_of"`

	Text     string  `json:"text"`
	Comment  string  `json:"comment"`
	Decision bool    `json:"decision"`
	Said     string  `json:"said"`
	Why      string  `json:"why"`
	Resource string  `json:"resource"`
	Kind     string  `json:"kind"`
	Relation string  `json:"relation"`
	Undo     bool    `json:"undo"`
	OnMerge  *string `json:"on_merge"`
}

const (
	issuesFound    = 20
	maxIssuesFound = 50
	// issueToolPage is how much of a task one answer to an agent carries.
	issueToolPage = 32 << 10
)

// issueCall is one use of the tool.
type issueCall struct {
	*Service
	ctx context.Context
	in  issueToolInput
	raw json.RawMessage
	// caller is the chat, or nil for the user, and holder the one whose task it
	// is: a side chat's parent.
	caller *agentproto.Session
	holder *agentproto.Session
}

// HandleIssueToolMCP implements `task` and `kong task <action>`.
func (s *Service) HandleIssueToolMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	c := issueCall{Service: s, ctx: ctx, raw: rawArgs}
	if err := json.Unmarshal(rawArgs, &c.in); err != nil {
		return nil, fmt.Errorf("invalid task arguments: %w", err)
	}
	if p := c.in.Priority; p != nil && *p == "none" {
		*p = agentproto.IssuePriorityNone // Gemini refuses a tool that offers an empty choice.
	}
	var err error
	if c.caller, err = s.resolveCaller(ctx, callerSessionID); err != nil {
		return nil, err
	}
	if c.caller != nil {
		holder := s.issueHolder(*c.caller)
		c.holder = &holder
	}
	run := map[string]func() (any, error){
		"find": c.find, "read": c.read, "create": c.create, "update": c.update, "comment": c.comment,
		"link": c.link, "unlink": c.unlink, "delete": c.delete,
	}[c.in.Action]
	if run == nil {
		return nil, fmt.Errorf("unknown action %q", c.in.Action)
	}
	if c.caller != nil && c.in.Action != "find" && c.in.Action != "read" && !c.caller.MayWorkOnIssue() && !c.caller.IsBotChat() {
		return nil, fmt.Errorf("%w: this chat can find and read tasks. The chat it belongs to writes to them", ErrCapabilityDenied)
	}
	out, err := run()
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func (c issueCall) by() agentproto.IssueAuthor {
	if c.caller == nil {
		return agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	}
	return c.issueAuthor(*c.caller)
}

// own is the task the chat works on.
func (c issueCall) own() *agentproto.IssueBinding {
	if c.holder == nil {
		return nil
	}
	return c.holder.Issue
}

// meant is the task the call is about.
func (c issueCall) meant() (agentproto.IssueRef, error) {
	own := c.own()
	if strings.TrimSpace(c.in.Task) == "" {
		if own != nil {
			return own.IssueRef, nil
		}
		if c.caller == nil {
			return agentproto.IssueRef{}, errors.New("say which task, by its name such as T-128 dev-remote")
		}
		return agentproto.IssueRef{}, errors.New("this chat works on no task. Say which one is meant, by its name such as T-128 dev-remote")
	}
	return c.called(c.in.Task)
}

// called is the task a text names.
func (c issueCall) called(text string) (agentproto.IssueRef, error) {
	text = strings.TrimSpace(text)
	if strings.IndexFunc(text, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		text = "T-" + text
	}
	names := issueNames(text, c.allComputers())
	if len(names) == 0 {
		return agentproto.IssueRef{}, fmt.Errorf("%q is not a task's name. Look for it with action find", text)
	}
	// The chat's own task is known also when its computer is out of reach.
	if own := c.own(); own != nil {
		n := names[0]
		if n.ref.ID == own.ID && own.ID != "" || n.number == own.Number && slices.Equal(n.devices, []string{own.Device}) {
			return own.IssueRef, nil
		}
	}
	sum, err := c.issueCalled(c.ctx, names[0], text)
	return sum.Ref(), err
}

// issueShown is a task as an agent reads it in a list.
type issueShown struct {
	Task     string   `json:"task"`
	Address  string   `json:"address"`
	Title    string   `json:"title"`
	State    string   `json:"state"`
	Stage    string   `json:"stage,omitempty"`
	Doing    string   `json:"doing,omitempty"`
	Priority string   `json:"priority,omitempty"`
	Labels   []string `json:"labels,omitempty"`
	Project  string   `json:"project,omitempty"`
	Changed  string   `json:"changed"`
	Holds    string   `json:"holds,omitempty"`
}

func (c issueCall) shown(sum agentproto.IssueSummary) issueShown {
	ref := sum.Ref()
	out := issueShown{
		Task: c.issueNameOf(ref), Address: agentproto.IssueURI(ref), Title: sum.Title, State: sum.State, Stage: sum.Stage,
		Priority: sum.Priority, Labels: sum.Labels, Changed: issueTime(sum.UpdatedAtMs),
	}
	if sum.Project != nil {
		out.Project = sum.Project.Name
	}
	if sum.State == agentproto.IssueOpenState {
		out.Doing = issueDoing(sum.Now(c.seenNow, nil))
	} else {
		out.State += ": " + strings.ReplaceAll(sum.ClosedAs, "_", " ")
	}
	return out
}

func issueTime(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02 15:04") }

// seenNow looks up a chat, or a hive or a run of a Workflow here, as it is
// now.
func (s *Service) seenNow(r agentproto.Resource) (agentproto.ResourceSeen, bool) {
	if rooms := s.roomsHere(); r.Kind == agentproto.ResourceHive && r.Device == s.thisComputer() && rooms != nil {
		room, ok := rooms.Room(r.ID)
		return agentproto.RoomSeen(room, s.nowMs()), ok
	}
	if flows := s.Flows(); r.Kind == agentproto.ResourceFlow && r.Device == s.thisComputer() && flows != nil {
		f, err := flows.Flow(r.ID)
		return agentproto.FlowSeen(f.FlowSummary, s.nowMs()), err == nil
	}
	if r.Kind != agentproto.ResourceSession {
		return agentproto.ResourceSeen{}, false
	}
	if r.Device == s.thisComputer() {
		sess, _, ok := s.store.FindSessionAny(r.ID)
		return agentproto.SessionSeen(sess, s.nowMs()), ok
	}
	for _, c := range s.otherComputers() {
		if c.HostID != r.Device || !c.Online {
			continue
		}
		if i := slices.IndexFunc(c.Sessions, func(sess agentproto.Session) bool { return sess.ID == r.ID }); i >= 0 {
			return agentproto.SessionSeen(c.Sessions[i], s.nowMs()), true
		}
	}
	return agentproto.ResourceSeen{}, false
}

// issueDoing says in words what a task is doing.
func issueDoing(now agentproto.IssueNow) string {
	word := map[string]string{
		agentproto.IssueWaiting: "waits for the person", agentproto.IssueWorking: "being worked on", agentproto.IssueBlocked: "blocked",
		agentproto.IssueInReview: "in review", agentproto.IssueStopped: "nothing is running", agentproto.IssueNotStarted: "not started",
	}[now.Activity]
	if now.Link != nil && now.Link.Title != "" && now.Activity != agentproto.IssueStopped {
		word += ": " + now.Link.Title
	}
	return word
}

func (c issueCall) find() (any, error) {
	limit := min(max(c.in.Limit, 0), maxIssuesFound)
	if limit == 0 {
		limit = issuesFound
	}
	var found []agentproto.IssueFound
	var silent []string
	names := issueNames(c.in.Query, c.allComputers())
	if len(names) == 1 && sameWords(names[0].text, c.in.Query) {
		var called []agentproto.IssueSummary
		called, silent = c.issuesCalled(c.ctx, names[0])
		for _, sum := range called {
			found = append(found, agentproto.IssueFound{IssueSummary: sum})
		}
	} else {
		found, silent = c.searchIssues(c.ctx, nil, agentproto.IssueSearchInput{Text: c.in.Query, OpenOnly: !c.in.Closed})
	}
	if id := strings.TrimSpace(c.in.ProjectID); id != "" {
		project, err := c.projectNamed(id)
		if err != nil {
			return nil, err
		}
		found = slices.DeleteFunc(found, func(f agentproto.IssueFound) bool { return !project.SameAs(f.Project) })
	}
	out := struct {
		Tasks       []issueShown `json:"tasks"`
		More        int          `json:"more,omitempty"`
		NotAnswered []string     `json:"computers_not_answered,omitempty"`
	}{Tasks: []issueShown{}, NotAnswered: silent}
	for i, f := range found {
		if i == limit {
			out.More = len(found) - limit
			break
		}
		one := c.shown(f.IssueSummary)
		one.Holds = f.Text
		out.Tasks = append(out.Tasks, one)
	}
	return out, nil
}

// projectNamed is a project as tasks name it: the chat's own for "this".
func (c issueCall) projectNamed(id string) (*agentproto.IssueProject, error) {
	if id == "this" {
		if p := c.project(); p != nil {
			return p, nil
		}
		return nil, errors.New("this chat has no project")
	}
	if p, ok := c.store.FindProject(id); ok {
		return c.issueProject(c.ctx, p), nil
	}
	for _, comp := range c.otherComputers() {
		if i := slices.IndexFunc(comp.Projects, func(p agentproto.Project) bool { return p.ID == id }); i >= 0 {
			return &agentproto.IssueProject{Device: comp.HostID, ID: id, Name: comp.Projects[i].Name}, nil
		}
	}
	return nil, fmt.Errorf("no project %q. session_list names the projects", id)
}

// project is the chat's project, or nil.
func (c issueCall) project() *agentproto.IssueProject {
	if c.caller == nil {
		return nil
	}
	_, proj, ok := c.store.FindSessionAny(c.caller.ID)
	if !ok || proj.ID == "" || proj.IsSystem() {
		return nil
	}
	return c.issueProject(c.ctx, proj)
}

func (c issueCall) read() (any, error) {
	ref, err := c.meant()
	if err != nil {
		return nil, err
	}
	is, err := c.readIssue(c.ctx, ref, c.in.Before)
	if err != nil {
		return nil, c.notReached(ref, err)
	}
	if c.in.Before == 0 {
		c.hasRead(is)
	}
	return c.whole(is.Page(c.in.Before, issueToolPage)), nil
}

// hasRead notes that the chat knows the whole text of its task now.
func (c issueCall) hasRead(is agentproto.Issue) {
	own := c.own()
	if own == nil || !own.Is(is.Ref()) || c.holder.ID != c.caller.ID {
		return
	}
	c.issues.mu.Lock()
	defer c.issues.mu.Unlock()
	if c.issues.read == nil {
		c.issues.read = map[string]issueTold{}
	}
	c.issues.read[c.holder.ID] = issueTold{ref: is.Ref(), seq: is.LastSeq}
}

// readTo is the last record of its task that the chat knows the text of, from
// its turns or from reading the task. A turn carries only the beginning of a
// long description, which is written anew only by a chat that read all of it.
func (c issueCall) readTo(own *agentproto.IssueBinding, whole bool) (int64, error) {
	c.issues.mu.Lock()
	read := c.issues.read[c.holder.ID]
	c.issues.mu.Unlock()
	seq := int64(0)
	if own.Is(read.ref) {
		seq = read.seq
	}
	if whole {
		if is, err := c.readIssue(c.ctx, own.IssueRef, 0); err == nil && len(strings.TrimSpace(is.Description)) > issues.BriefText {
			if seq == 0 {
				return 0, errors.New("this chat knows only the beginning of the description. Read the task first, and then write all of it")
			}
			return seq, nil
		}
	}
	for _, told := range own.Told {
		seq = max(seq, told)
	}
	return seq, nil
}

// notReached explains why a task could not be read or changed.
func (c issueCall) notReached(ref agentproto.IssueRef, err error) error {
	switch {
	case errors.Is(err, ErrPeerOffline):
		return fmt.Errorf("%s is on %s, which is not connected", c.issueNameOf(ref), c.computerName(ref.Device))
	case !issueAnswered(err):
		return fmt.Errorf("%s did not answer about %s: %w", c.computerName(ref.Device), c.issueNameOf(ref), err)
	}
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		return errors.New(apiErr.Message)
	}
	return err
}

func (c issueCall) create() (any, error) {
	if c.in.Title == nil || strings.TrimSpace(*c.in.Title) == "" {
		return nil, errors.New("a task needs a title")
	}
	home := c.thisComputer()
	if name := strings.TrimSpace(c.in.Computer); name != "" {
		at := slices.IndexFunc(c.allComputers(), func(o SessionComputer) bool { return o.HostID == name || strings.EqualFold(o.name(), name) })
		if at < 0 {
			return nil, fmt.Errorf("no computer is called %q", name)
		}
		home = c.allComputers()[at].HostID
	}
	open := agentproto.IssueOpen{Title: *c.in.Title, Description: deref(c.in.Description), Priority: deref(c.in.Priority), Stage: deref(c.in.Stage)}
	if c.in.Labels != nil {
		open.Labels = *c.in.Labels
	}
	switch id := strings.TrimSpace(c.in.ProjectID); id {
	case "":
		open.Project = c.project()
	case "none":
	default:
		p, err := c.projectNamed(id)
		if err != nil {
			return nil, err
		}
		open.Project = p
	}
	var err error
	if open.Stage, err = c.stage(open.Stage, open.Project, ""); err != nil {
		return nil, err
	}
	var records []agentproto.IssueRecord
	works := c.in.Relation == agentproto.RelationWorksOn
	if works && c.caller != nil && !c.caller.MayWorkOnIssue() {
		return nil, errors.New("this chat cannot work on a task by itself. Start a chat for it")
	}
	if c.caller != nil && !works {
		link := c.chatLink(agentproto.RelationMentions)
		link.Why = "the task was made here"
		records = append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &link})
	}
	is, err := c.makeIssue(c.ctx, home, c.by(), open, records)
	if err != nil {
		return nil, c.notReached(agentproto.IssueRef{Device: home}, err)
	}
	if works && c.caller != nil {
		if _, err := c.WorkOnIssue(c.caller.ID, is.Ref(), issueWhy{by: c.by(), from: agentproto.LinkFromRequest, why: "you had this chat make the task"}); err != nil {
			return nil, err
		}
	}
	out := c.did(is.Ref(), is.Title, "made", "")
	if works {
		return c.linkedChat(out), nil
	}
	return out, nil
}

// makeIssue makes a task on a device.
func (s *Service) makeIssue(ctx context.Context, home string, by agentproto.IssueAuthor, open agentproto.IssueOpen, records []agentproto.IssueRecord) (agentproto.Issue, error) {
	return s.makeIssueOnce(ctx, newID("change"), home, by, open, records)
}

// makeIssueOnce makes a task on a device. The same change makes it once.
func (s *Service) makeIssueOnce(ctx context.Context, change, home string, by agentproto.IssueAuthor, open agentproto.IssueOpen, records []agentproto.IssueRecord) (agentproto.Issue, error) {
	if s.otherDevice(home) == "" {
		return s.CreateIssue(ctx, change, by, open, records)
	}
	in := agentproto.IssueCreateInput{Change: change, Open: open, Records: records}
	if by.IsAgent() {
		in.By = &by
	}
	var out agentproto.IssueOutput
	ctx, cancel := context.WithTimeout(ctx, issueAskWait)
	defer cancel()
	err := s.callAgentAPI(ctx, home, "agent.issue.create", in, &out)
	return out.Issue, err
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// chatLink links the calling chat, or the Bot whose chat it is.
func (c issueCall) chatLink(relation string) agentproto.ResourceLink {
	l := agentproto.ResourceLink{Relation: relation, From: agentproto.LinkFromRequest}
	if c.caller.IsBotChat() {
		by := c.by()
		l.Resource = agentproto.Resource{Kind: agentproto.ResourceBot, Device: by.Device, ID: by.ID}
		l.ResourceSeen = agentproto.ResourceSeen{Title: by.Name, SeenAtMs: c.nowMs()}
		return l
	}
	l.Resource, l.ResourceSeen = *c.sessionResource(*c.holder), agentproto.SessionSeen(*c.holder, c.nowMs())
	return l
}

// issueDone is the answer to a change. The chat's card of the call undoes a
// link with it.
type issueDone struct {
	Task    string `json:"task"`
	Address string `json:"address"`
	Title   string `json:"title,omitempty"`
	Done    string `json:"done"`
	Note    string `json:"note,omitempty"`
	// Link is the ID of a link that was made. Self says that the calling chat
	// works on the task from then on, and Before is the address of the one it
	// worked on until then.
	Link   string `json:"link,omitempty"`
	Self   bool   `json:"self,omitempty"`
	Before string `json:"before,omitempty"`
}

func (c issueCall) did(ref agentproto.IssueRef, title, what, note string) *issueDone {
	return &issueDone{Task: c.issueNameOf(ref), Address: agentproto.IssueURI(ref), Title: title, Done: what, Note: note}
}

// linkID is the link a task has to a resource, or "".
func linkID(is agentproto.Issue, r agentproto.Resource) string {
	for _, l := range is.Links {
		if l.Key() == r.Key() {
			return l.LinkID
		}
	}
	return ""
}

// linkedChat adds what undoes the link of the calling chat.
func (c issueCall) linkedChat(d *issueDone) *issueDone {
	d.Self = true
	if own := c.own(); own != nil && agentproto.IssueURI(own.IssueRef) != d.Address {
		d.Before = agentproto.IssueURI(own.IssueRef)
	}
	return d
}

// write makes a change to a task. While its home is out of reach, what a chat
// writes to its own task waits here, and arrives later.
func (c issueCall) write(ref agentproto.IssueRef, by agentproto.IssueAuthor, what string, records ...agentproto.IssueRecord) (*issueDone, error) {
	change := newID("change")
	is, err := c.changeIssue(c.ctx, ref, change, by, records)
	if err == nil {
		if slices.ContainsFunc(records, func(r agentproto.IssueRecord) bool { return r.Edit != nil && r.Edit.Description != nil }) {
			c.hasRead(is)
		}
		out := c.did(is.Ref(), is.Title, what, "")
		if len(records) == 1 && records[0].Link != nil {
			r := records[0].Link.Resource
			if r.Device == "" {
				r.Device = ref.Device // as the home fills it in
			}
			out.Link = firstNonEmptyString(linkID(is, records[0].Link.Resource), linkID(is, r))
		}
		return out, nil
	}
	own := c.own()
	if issueAnswered(err) || own == nil || !own.Is(ref) || !by.IsAgent() {
		return nil, c.notReached(ref, err)
	}
	c.noteOwner(ref.Device, agentproto.PeerNoteIssueChange, agentproto.IssueNews{
		ID: ref.ID, Change: change, By: by, Records: records, Device: c.thisComputer(), Session: c.holder.ID, What: what,
	})
	return c.did(ref, ref.Title, "kept until "+c.computerName(ref.Device)+" is connected: "+what, "The task's computer cannot be reached now. The change arrives by itself later; do not make it again."), nil
}

// changeIssue changes a task at its home, wherever it moved.
func (s *Service) changeIssue(ctx context.Context, ref agentproto.IssueRef, change string, by agentproto.IssueAuthor, records []agentproto.IssueRecord) (agentproto.Issue, error) {
	return s.atIssueHome(ref, func(home string) (agentproto.Issue, error) {
		if home == s.thisComputer() {
			is, err := s.ChangeIssue(ref.ID, change, by, records)
			if errors.Is(err, issues.ErrMoved) {
				err = nil // is names the new home
			}
			return is, err
		}
		in := agentproto.IssueChangeInput{ID: ref.ID, Change: change, Records: records}
		if by.IsAgent() {
			in.By = &by
		}
		var out agentproto.IssueOutput
		ctx, cancel := context.WithTimeout(ctx, issueAskWait)
		defer cancel()
		err := s.callAgentAPI(ctx, home, "agent.issue.change", in, &out)
		return out.Issue, err
	})
}

func (c issueCall) update() (any, error) {
	ref, err := c.meant()
	if err != nil {
		return nil, err
	}
	var records []agentproto.IssueRecord
	var did []string
	edit := agentproto.IssueEdit{Stage: c.in.Stage, Priority: c.in.Priority, Labels: c.in.Labels}
	if c.in.Title != nil || c.in.Description != nil {
		// A chat writes the text of the task it works on itself, and proposes one
		// for another task.
		if own := c.own(); c.caller == nil || own != nil && own.Is(ref) {
			edit.Title, edit.Description = c.in.Title, c.in.Description
			if own != nil {
				if edit.Read, err = c.readTo(own, c.in.Description != nil); err != nil {
					return nil, err
				}
			}
		} else {
			records = append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordProposal, Proposal: &agentproto.IssueProposal{
				Action: agentproto.ProposalMake, Title: c.in.Title, Description: c.in.Description, Why: c.in.Why,
			}})
			did = append(did, "proposed the text, which the person accepts or not")
		}
	}
	if c.in.Stage != nil {
		is, err := c.readIssue(c.ctx, ref, 0)
		switch {
		case err == nil:
			stage, err := c.stage(*c.in.Stage, is.Project, is.Stage)
			if err != nil {
				return nil, err
			}
			edit.Stage = &stage
		case issueAnswered(err) && !errors.Is(err, ErrPeerOffline):
			return nil, c.notReached(ref, err)
		}
	}
	if id := strings.TrimSpace(c.in.ProjectID); id == "none" {
		edit.Project = &agentproto.IssueProject{}
	} else if id != "" {
		if edit.Project, err = c.projectNamed(id); err != nil {
			return nil, err
		}
	}
	changes := len(did)
	for what, set := range map[string]bool{
		"title": edit.Title != nil, "description": edit.Description != nil, "project": edit.Project != nil,
		"stage": edit.Stage != nil, "priority": edit.Priority != nil, "labels": edit.Labels != nil,
	} {
		if set {
			did = append(did, "set the "+what)
		}
	}
	if len(did) > changes {
		records = append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &edit})
		slices.Sort(did)
	}
	tick := func(boxes []string, on bool, word string) {
		for _, text := range boxes {
			records = append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordBox, Box: &agentproto.IssueBox{Text: strings.TrimSpace(text), On: on}})
			did = append(did, word+" "+agentproto.ShortText(text, 80))
		}
	}
	tick(c.in.Done, true, "ticked")
	tick(c.in.NotDone, false, "cleared")
	if c.in.State != "" {
		more, err := c.setState(ref)
		if err != nil {
			return nil, err
		}
		// A closed task takes no changes, so it opens first and closes last.
		if c.in.State == agentproto.IssueOpenState {
			records, did = append(more, records...), append([]string{"opened it again"}, did...)
		} else {
			records, did = append(records, more...), append(did, "closed it")
		}
	}
	if len(records) == 0 {
		return nil, errors.New("nothing to change is given")
	}
	return c.write(ref, c.by(), strings.Join(did, ", "), records...)
}

// setState closes the task or opens it again, which the user has to have said.
func (c issueCall) setState(ref agentproto.IssueRef) ([]agentproto.IssueRecord, error) {
	said, err := c.quote(map[bool]string{true: "open a task again", false: "close a task"}[c.in.State == agentproto.IssueOpenState])
	if err != nil {
		return nil, err
	}
	switch c.in.State {
	case agentproto.IssueOpenState:
		return []agentproto.IssueRecord{{Kind: agentproto.IssueRecordReopen, Reopen: &agentproto.IssueReopen{Said: said}}}, nil
	case agentproto.IssueCompleted, agentproto.IssueNotPlanned, agentproto.IssueDuplicate:
	default:
		return nil, fmt.Errorf("unknown state %q", c.in.State)
	}
	var records []agentproto.IssueRecord
	if c.in.State == agentproto.IssueDuplicate && c.in.DuplicateOf != "" {
		other, err := c.called(c.in.DuplicateOf)
		if err != nil {
			return nil, err
		}
		if other.Is(ref) {
			return nil, errors.New("a task cannot repeat itself")
		}
		records = append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
			Resource: agentproto.Resource{Kind: agentproto.ResourceIssue, Device: other.Device, ID: other.ID}, Relation: agentproto.RelationDuplicateOf,
			From: agentproto.LinkFromRequest, Said: said,
			ResourceSeen: agentproto.ResourceSeen{Title: other.Title, Number: other.Number, State: agentproto.SeenOpen, SeenAtMs: c.nowMs()},
		}})
	}
	return append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: c.in.State, Said: said}}), nil
}

func (c issueCall) comment() (any, error) {
	ref, err := c.meant()
	if err != nil {
		return nil, err
	}
	body := agentproto.IssueComment{ID: strings.TrimSpace(c.in.Comment)}
	did := "commented"
	switch {
	case strings.TrimSpace(c.in.Text) != "":
		body.Text = &c.in.Text
	case body.ID != "" && !c.in.Decision:
		body.Removed, did = true, "removed the comment"
	case body.ID == "":
		return nil, errors.New("the comment has no text")
	}
	if c.in.Decision {
		if body.Said, err = c.quote("record a decision"); err != nil {
			return nil, err
		}
		body.Decision, did = &c.in.Decision, "recorded the decision"
	}
	return c.write(ref, c.by(), did, agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &body})
}

// isSelf reports whether a text names the calling chat.
func (c issueCall) isSelf(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "self", "this chat":
		return true
	}
	return c.caller != nil && text == c.caller.ID
}

func (c issueCall) link() (any, error) {
	ref, err := c.meant()
	if err != nil {
		return nil, err
	}
	relation := strings.TrimSpace(c.in.Relation)
	var link agentproto.ResourceLink
	note := ""
	if c.isSelf(c.in.Resource) {
		if c.caller == nil {
			return nil, errors.New("say what to link: an address, a chat's ID, a commit, or a path")
		}
		if relation == "" && c.caller.MayWorkOnIssue() {
			relation = agentproto.RelationWorksOn
		}
		if relation == agentproto.RelationWorksOn && c.caller.MayWorkOnIssue() {
			return c.workOn(c.thisComputer(), c.caller.ID, ref)
		}
		link = c.chatLink(relation)
	} else {
		out, err := c.resolve(c.in.Resource, c.in.Kind)
		if err != nil {
			return nil, err
		}
		link, note = out.Link, out.Note
		if relation == agentproto.RelationWorksOn && link.Kind == agentproto.ResourceSession {
			return c.workOn(link.Device, link.ID, ref)
		}
		if relation == agentproto.RelationWorksOn && link.Kind == agentproto.ResourceSchedule {
			return nil, errors.New("a schedule works on a task when schedule_save sets it as its task")
		}
		link.Relation, link.From = relation, agentproto.LinkFromRequest
	}
	if link.Relation == "" {
		link.Relation = agentproto.RelationRelated
	}
	link.Why = c.in.Why
	if own := c.own(); own != nil && own.Is(ref) && !c.isSelf(c.in.Resource) {
		link.Via = []string{issues.SessionVia(c.thisComputer(), c.holder.ID)}
	}
	if c.in.OnMerge != nil {
		link.CloseWhenMerged = *c.in.OnMerge == "close"
		if c.caller != nil {
			if link.Said, err = c.quote("let a merge close the task"); err != nil {
				return nil, err
			}
		}
	}
	out, err := c.write(ref, c.by(), fmt.Sprintf("linked %s as %s", linkName(link), strings.ReplaceAll(link.Relation, "_", " ")), agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &link})
	if err == nil && note != "" {
		out.Note = strings.TrimSpace(out.Note + " Its state is not known. " + note)
	}
	return out, err
}

func linkName(l agentproto.ResourceLink) string {
	if l.Title != "" {
		return agentproto.ShortText(l.Title, 80)
	}
	return l.ID
}

// resolve finds what a text names, from the chat's project.
func (c issueCall) resolve(text, kind string) (agentproto.IssueResolveOutput, error) {
	in := agentproto.IssueResolveInput{Text: text, Kind: kind, Project: c.project()}
	if c.caller != nil && in.Project != nil && in.Project.Device == c.thisComputer() {
		if sess, proj, ok := c.store.FindSessionAny(c.caller.ID); ok {
			in.Dir = c.resolveSessionCwd(sess, proj)
		}
	} else if c.caller != nil {
		in.Dir = c.caller.WorktreePath
	}
	out, err := c.ResolveForIssue(c.ctx, in)
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		err = errors.New(apiErr.Message)
	}
	return out, err
}

// workOn has a chat, here or elsewhere, work on the task from now on.
func (c issueCall) workOn(device, sessionID string, ref agentproto.IssueRef) (any, error) {
	by := c.by()
	in := agentproto.IssueBindInput{SessionID: sessionID, Issue: ref, Why: c.in.Why}
	if by.IsAgent() {
		in.By = &by
	}
	var err error
	if device == c.thisComputer() {
		_, err = c.BindIssue(c.ctx, in)
	} else {
		var out agentproto.IssueBindOutput
		err = c.callAgentAPI(c.ctx, device, "agent.issue.bind", in, &out)
	}
	if err != nil {
		return nil, c.notReached(ref, err)
	}
	note := ""
	if c.caller != nil && sessionID == c.caller.ID {
		note = "This chat works on the task from now on."
		if is, err := c.readIssue(c.ctx, ref, 0); err == nil {
			ref = is.Ref()
			if is.State == agentproto.IssueClosedState {
				note += " The task is closed. Ask the person whether to open it again before you change files for it."
			}
		}
	}
	out := c.did(ref, ref.Title, "works on it now", note)
	if c.caller != nil && sessionID == c.caller.ID {
		return c.linkedChat(out), nil
	}
	return out, nil
}

func (c issueCall) unlink() (any, error) {
	own := c.own()
	if c.isSelf(c.in.Resource) && own != nil {
		if ref, err := c.meant(); err != nil {
			return nil, err
		} else if own.Is(ref) {
			if _, err := c.LeaveIssue(c.holder.ID, c.in.Undo); err != nil {
				return nil, err
			}
			return c.did(ref, ref.Title, "this chat does not work on it any more", ""), nil
		}
	}
	ref, err := c.meant()
	if err != nil {
		return nil, err
	}
	gone := agentproto.IssueUnlink{Undo: c.in.Undo}
	switch {
	case !c.isSelf(c.in.Resource) && issueLinkID.MatchString(c.in.Resource):
		gone.LinkID = c.in.Resource
	case !c.isSelf(c.in.Resource):
		out, err := c.resolve(c.in.Resource, c.in.Kind)
		if err != nil {
			return nil, err
		}
		gone.Resource = &out.Link.Resource
	case c.caller == nil:
		return nil, errors.New("say which link, by its id from action read")
	default:
		link := c.chatLink("")
		gone.Resource = &link.Resource
	}
	return c.write(ref, c.by(), "took the link away", agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &gone})
}

func (c issueCall) delete() (any, error) {
	ref, err := c.meant()
	if err != nil {
		return nil, err
	}
	is, err := c.readIssue(c.ctx, ref, 0)
	if err != nil {
		return nil, c.notReached(ref, err)
	}
	callerID := ""
	if c.caller != nil {
		callerID = c.caller.ID
	}
	ref = is.Ref()
	approved, err := c.RequestCapabilityConfirmation(c.ctx, callerID, agentproto.CtrlMCPToolTask, fmt.Sprintf("Delete the task %s, %q. It can be restored for %d days", c.issueNameOf(ref), is.Title, agentproto.IssueRestoreDays), string(c.raw))
	if err != nil {
		return nil, err
	}
	if !approved {
		return nil, fmt.Errorf("%w: the person does not want it deleted", ErrCapabilityDenied)
	}
	// The user agreed to it themselves.
	return c.write(ref, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, "deleted", agentproto.IssueRecord{Kind: agentproto.IssueRecordDelete, Delete: &agentproto.IssueDelete{}})
}
