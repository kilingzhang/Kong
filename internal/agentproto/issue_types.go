package agentproto

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Issues are what the app calls tasks (docs/specs/tasks.md): one thing to get
// done, with its discussion and links to everything that belongs to it. In
// code they are issues, because "task" already names scheduled tasks and the
// parts of a hive's job. An issue is its records, in order; everything else is
// worked out from them. The device it lives on, its home, is its only writer.

// Issue record kinds (docs/specs/tasks.md 9.1).
const (
	IssueRecordOpen     = "open"
	IssueRecordEdit     = "edit"
	IssueRecordComment  = "comment"
	IssueRecordBox      = "box"
	IssueRecordLink     = "link"
	IssueRecordUnlink   = "unlink"
	IssueRecordSeen     = "seen"
	IssueRecordCheck    = "check"
	IssueRecordProposal = "proposal"
	IssueRecordClose    = "close"
	IssueRecordReopen   = "reopen"
	IssueRecordDelete   = "delete"
	IssueRecordRestore  = "restore"
	IssueRecordMoved    = "moved"
)

// Issue states.
const (
	IssueOpenState   = "open"
	IssueClosedState = "closed"
)

// How an issue was closed.
const (
	IssueCompleted  = "completed"
	IssueNotPlanned = "not_planned"
	IssueDuplicate  = "duplicate"
)

// Priorities. An issue without one has "".
const (
	IssuePriorityNone   = ""
	IssuePriorityLow    = "low"
	IssuePriorityMedium = "medium"
	IssuePriorityHigh   = "high"
	IssuePriorityUrgent = "urgent"
)

// IssuePriorities lists the priorities, the most pressing first.
var IssuePriorities = []string{IssuePriorityUrgent, IssuePriorityHigh, IssuePriorityMedium, IssuePriorityLow, IssuePriorityNone}

// The stages of a project that sets none of its own, and of an issue without a
// project. A stage is stored by its name; these four are shown translated.
const (
	IssueStagePlan   = "plan"
	IssueStageBuild  = "build"
	IssueStageTest   = "test"
	IssueStageDeploy = "deploy"
)

// DefaultIssueStages are the stages of a project that sets none, in order.
var DefaultIssueStages = []string{IssueStagePlan, IssueStageBuild, IssueStageTest, IssueStageDeploy}

// Limits of what an issue takes.
const (
	MaxIssueTitle    = 300       // characters
	MaxIssueText     = 64 * 1024 // bytes of a description or a comment
	MaxIssueLabels   = 20
	MaxIssueLabel    = 40 // characters
	MaxIssueStage    = 40 // characters
	MaxIssueStages   = 12 // of a project
	MaxIssueQuote    = 2000
	MaxLinkFiles     = 200 // names of files a link carries
	IssueRestoreDays = 30
)

// Who did something to an issue.
const (
	IssueByPerson  = "you"
	IssueByKong    = "kong"
	IssueBySession = "session"
	IssueByBot     = "bot"
)

// IssueAuthor is who made a record. A session or a Bot carries its device, its
// ID, and the name it had then, so the author is known after it is gone.
type IssueAuthor struct {
	Kind   string `json:"kind"`
	Device string `json:"device,omitempty"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	// Agent is the engine of a session or Bot, for its mark.
	Agent string `json:"agent,omitempty"`
}

// IsAgent reports whether a is a session or a Bot.
func (a IssueAuthor) IsAgent() bool { return a.Kind == IssueBySession || a.Kind == IssueByBot }

// Same reports whether a and b are the same author, whatever name they had.
func (a IssueAuthor) Same(b IssueAuthor) bool {
	return a.Kind == b.Kind && a.Device == b.Device && a.ID == b.ID
}

// IssueQuote is what the user said in a chat, word for word, and where. An
// agent that acts for the user on an issue shows it.
type IssueQuote struct {
	Device    string `json:"device,omitempty"`
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id,omitempty"`
	Text      string `json:"text"`
}

// IssueProject is the project an issue belongs to, on any device.
type IssueProject struct {
	Device string `json:"device,omitempty"`
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	// Repo is the repository's address without credentials, by which the same
	// project is recognized on another device.
	Repo string `json:"repo,omitempty"`
}

// SameAs reports whether both name one project, on whichever devices: they are
// the same there, or have the same repository.
func (p *IssueProject) SameAs(o *IssueProject) bool {
	if p == nil || o == nil {
		return p == o
	}
	return p.Device == o.Device && p.ID == o.ID || p.Repo != "" && p.Repo == o.Repo
}

// IssueRecord is one record of an issue. Kind says which body is set; exactly
// one is. Seq is its position in the issue, from 1, with no gaps.
type IssueRecord struct {
	Seq  int64       `json:"seq"`
	AtMs int64       `json:"at_ms"`
	By   IssueAuthor `json:"by"`
	// Change is the ID its sender gave the change this record is part of. A
	// change that arrives twice counts once.
	Change string `json:"change,omitempty"`
	Kind   string `json:"kind"`

	Open     *IssueOpen     `json:"open,omitempty"`
	Edit     *IssueEdit     `json:"edit,omitempty"`
	Comment  *IssueComment  `json:"comment,omitempty"`
	Box      *IssueBox      `json:"box,omitempty"`
	Link     *ResourceLink  `json:"link,omitempty"`
	Unlink   *IssueUnlink   `json:"unlink,omitempty"`
	Seen     *IssueSeen     `json:"seen,omitempty"`
	Check    *IssueCheck    `json:"check,omitempty"`
	Proposal *IssueProposal `json:"proposal,omitempty"`
	Close    *IssueClose    `json:"close,omitempty"`
	Reopen   *IssueReopen   `json:"reopen,omitempty"`
	Delete   *IssueDelete   `json:"delete,omitempty"`
	Restore  *IssueRestore  `json:"restore,omitempty"`
	Moved    *IssueMoved    `json:"moved,omitempty"`
}

// IssueOpen is an issue's first record.
type IssueOpen struct {
	Number      int64         `json:"number"`
	Title       string        `json:"title"`
	Description string        `json:"description,omitempty"`
	Project     *IssueProject `json:"project,omitempty"`
	Labels      []string      `json:"labels,omitempty"`
	Priority    string        `json:"priority,omitempty"`
	Stage       string        `json:"stage,omitempty"`
}

// IssueEdit changes the properties that are set and leaves the others.
type IssueEdit struct {
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	// Read is the last record an agent had read when it wrote the title or the
	// description, 0 when that is not known. A text that others changed after it
	// is not written over.
	Read int64 `json:"read,omitempty"`
	// Project with an empty ID takes the project away.
	Project  *IssueProject `json:"project,omitempty"`
	Labels   *[]string     `json:"labels,omitempty"`
	Priority *string       `json:"priority,omitempty"`
	Stage    *string       `json:"stage,omitempty"`
}

// IssueFile is a file attached to an issue. Its bytes are on the home, in the
// issue's own folder; Path is the name it has there, so it holds on any home.
type IssueFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind,omitempty"`
	Size int64  `json:"size,omitempty"`
}

// IssueComment makes a comment, or changes the one ID names.
type IssueComment struct {
	// ID is empty for a new comment; Kong names it when it is stored.
	ID    string      `json:"id,omitempty"`
	Text  *string     `json:"text,omitempty"`
	Files []IssueFile `json:"files,omitempty"`
	// Decision marks what the user agreed to. An agent shows where they did.
	Decision *bool       `json:"decision,omitempty"`
	Said     *IssueQuote `json:"said,omitempty"`
	Removed  bool        `json:"removed,omitempty"`
}

// IssueBox ticks a check box of the description, or clears it. Text is the
// text the box had for whoever ticked it, so a box that moved is not mistaken.
type IssueBox struct {
	Index int    `json:"index"`
	Text  string `json:"text"`
	On    bool   `json:"on"`
}

// Kinds of resources an issue links (docs/specs/tasks.md 3.2).
const (
	ResourceSession   = "session"
	ResourceHive      = "hive"
	ResourceBot       = "bot"
	ResourceSchedule  = "schedule"
	ResourceProject   = "project"
	ResourceWorktree  = "worktree"
	ResourceBranch    = "branch"
	ResourceCommit    = "commit"
	ResourceRequest   = "request" // a pull or merge request
	ResourceCode      = "code"    // a place in code
	ResourceFile      = "file"
	ResourceWeb       = "web"
	ResourceHostIssue = "host_issue" // an issue on a code host
	ResourceIssue     = "issue"      // another task
	ResourceFlow      = "flow"       // a run of a Workflow
)

// ResourceKinds lists every kind an issue can link.
var ResourceKinds = []string{
	ResourceSession, ResourceHive, ResourceBot, ResourceSchedule, ResourceProject, ResourceWorktree,
	ResourceBranch, ResourceCommit, ResourceRequest, ResourceCode, ResourceFile, ResourceWeb,
	ResourceHostIssue, ResourceIssue, ResourceFlow,
}

// How a resource relates to an issue (docs/specs/tasks.md 3.1).
const (
	RelationWorksOn     = "works_on"
	RelationProduced    = "produced"
	RelationMentions    = "mentions"
	RelationBlocks      = "blocks"
	RelationBlockedBy   = "blocked_by"
	RelationDuplicateOf = "duplicate_of"
	RelationSplitFrom   = "split_from"
	RelationRelated     = "related"
)

// Where a link comes from.
const (
	LinkFromFact     = "fact"     // something Kong saw
	LinkFromRequest  = "request"  // the user did it, or asked their agent to
	LinkFromProposal = "proposal" // an analysis the user accepted
)

// IssueSpan is a stretch of a chat that belongs to an issue: the turns that
// began from FromMs on, and before ToMs. FromMs is 0 for the whole chat until
// ToMs, and ToMs is 0 while the chat goes on for the issue.
type IssueSpan struct {
	FromMs int64 `json:"from_ms,omitempty"`
	ToMs   int64 `json:"to_ms,omitempty"`
}

// Current reports whether a session's link still goes on: its last stretch is
// not over.
func (l ResourceLink) Current() bool {
	return len(l.Spans) == 0 || l.Spans[len(l.Spans)-1].ToMs == 0
}

// Resource names one thing an issue can link: its kind, the device that has it
// (none for what is on a code host or the web), and its ID there. For a
// request, a host issue, or a web page the ID is its address; for a branch or a
// commit it is the name or the hash, in Repo.
type Resource struct {
	Kind   string `json:"kind"`
	Device string `json:"device,omitempty"`
	ID     string `json:"id"`
	Repo   string `json:"repo,omitempty"`
}

// ResourceLink ties a resource to an issue. The last seen part outlives the
// resource.
type ResourceLink struct {
	Resource
	// LinkID names the link in its issue. Kong gives it when it is stored.
	LinkID   string `json:"link_id,omitempty"`
	Relation string `json:"relation"`
	From     string `json:"from,omitempty"`
	// Why says in one line how the link was found.
	Why  string      `json:"why,omitempty"`
	Said *IssueQuote `json:"said,omitempty"`
	// Spans are the stretches of a session that belong to the issue; none means
	// the whole chat. A record changes the stretches it names, by their
	// beginning, and leaves the others.
	Spans []IssueSpan `json:"spans,omitempty"`
	// Via are the sessions whose work brought this link, as "device/id". When
	// the last of them is undone, this link goes along.
	Via []string `json:"via,omitempty"`
	// Files are the files of a commit that belong to the issue; ChangedSince
	// those of them edited by hand before the commit.
	Files        []string `json:"files,omitempty"`
	ChangedSince []string `json:"changed_since,omitempty"`
	// CloseWhenMerged is the user's rule for one request: its merge closes
	// the issue as completed.
	CloseWhenMerged bool `json:"close_when_merged,omitempty"`
	// KeptOpen says that the user saw this request's merge and left the issue
	// open, so they are not asked about it again.
	KeptOpen bool `json:"kept_open,omitempty"`

	ResourceSeen

	// Worked out from the record.
	By     IssueAuthor `json:"by,omitzero"`
	AtMs   int64       `json:"at_ms,omitempty"`
	Change string      `json:"change,omitempty"`
}

// Key is the same for two names of one resource. A commit is known by its hash
// wherever it is, and a branch or a place in code by its repository, when that
// has an address.
func (r Resource) Key() string {
	place := r.Device
	switch r.Kind {
	case ResourceCommit:
		place = ""
	case ResourceBranch, ResourceCode:
		if r.Repo != "" {
			place = r.Repo
		}
	}
	return strings.Join([]string{r.Kind, place, r.ID}, "\x00")
}

// States a resource was last seen in.
const (
	SeenRunning = "running" // a session or hive is busy
	SeenWaiting = "waiting" // it waits for the user
	SeenIdle    = "idle"    // it has ended its turn
	SeenFailed  = "failed"
	SeenGone    = "gone"
	SeenOpen    = "open" // a request, an issue
	SeenDraft   = "draft"
	SeenMerged  = "merged"
	SeenClosed  = "closed"
	// SeenUncommitted is a working folder with changes of the issue's chats
	// that are in no commit yet.
	SeenUncommitted = "uncommitted"
)

// Results of a request's checks and its review.
const (
	SeenPassed   = "passed"
	SeenPending  = "pending"
	SeenBroken   = "broken"
	SeenApproved = "approved"
	SeenChanges  = "changes_requested"
)

// ResourceSeen is what a resource looked like when it was last seen.
type ResourceSeen struct {
	Title string `json:"title,omitempty"`
	State string `json:"state,omitempty"`
	// Note is one line on where it stands, such as the question a session asks.
	Note string `json:"note,omitempty"`
	// Number, Checks, Review, and Branch are a request's.
	Number int64  `json:"number,omitempty"`
	Checks string `json:"checks,omitempty"`
	Review string `json:"review,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Agent is a session's engine.
	Agent    string `json:"agent,omitempty"`
	SeenAtMs int64  `json:"seen_at_ms,omitempty"`
}

// SameState reports whether a and b say the same, whenever they were seen.
func (a ResourceSeen) SameState(b ResourceSeen) bool {
	a.SeenAtMs, b.SeenAtMs = 0, 0
	return a == b
}

// IssueUnlink takes a link away. Who knows only the resource names that in
// place of the link.
type IssueUnlink struct {
	LinkID   string    `json:"link_id,omitempty"`
	Resource *Resource `json:"resource,omitempty"`
	// Spans takes only these stretches of a session away. The link goes with
	// the last of them.
	Spans []IssueSpan `json:"spans,omitempty"`
	// Undo also takes back what the linked session wrote to the issue, and
	// the links its work brought (docs/specs/tasks.md 3.4).
	Undo bool `json:"undo,omitempty"`
}

// IssueSeen is a link's new state. The link is named as in IssueUnlink.
type IssueSeen struct {
	LinkID   string    `json:"link_id,omitempty"`
	Resource *Resource `json:"resource,omitempty"`
	ResourceSeen
}

// IssueCheck is a check command Kong saw a session run for the issue.
type IssueCheck struct {
	Device    string `json:"device,omitempty"`
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id,omitempty"`
	Command   string `json:"command"`
	Passed    bool   `json:"passed"`
	Outdated  bool   `json:"outdated,omitempty"`
	Output    string `json:"output,omitempty"`

	AtMs int64 `json:"at_ms,omitempty"`
}

// What a proposal record does.
const (
	ProposalMake   = "make"
	ProposalAccept = "accept"
	ProposalReject = "reject"
)

// IssueProposal is an agent's change to the title or the description, which
// the user accepts, edited or not, or rejects.
type IssueProposal struct {
	// ID is empty for a new proposal; Kong names it when it is stored.
	ID          string  `json:"id,omitempty"`
	Action      string  `json:"action"`
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	Why         string  `json:"why,omitempty"`

	// Worked out from the records. Outdated says that the user changed the
	// same text after the proposal was made.
	By       IssueAuthor `json:"by,omitzero"`
	AtMs     int64       `json:"at_ms,omitempty"`
	Outdated bool        `json:"outdated,omitempty"`
}

// IssueClose closes an issue. The user does it; an agent shows the words with
// which they asked for it; Kong names the request whose merge closes it.
type IssueClose struct {
	As     string      `json:"as"`
	Said   *IssueQuote `json:"said,omitempty"`
	LinkID string      `json:"link_id,omitempty"`
}

// IssueReopen opens a closed issue again.
type IssueReopen struct {
	Said *IssueQuote `json:"said,omitempty"`
}

// IssueDelete puts an issue away for IssueRestoreDays, after which it is gone.
type IssueDelete struct {
	Said *IssueQuote `json:"said,omitempty"`
}

// IssueRestore brings a deleted issue back.
type IssueRestore struct{}

// IssueMoved gives an issue another home. Both homes store the same record:
// on the old one it leaves a pointer, on the new one it follows the copied
// history. Number is the issue's number on the new home.
type IssueMoved struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Number int64  `json:"number"`
}

// IssueName is the number an issue has, or had, on a device.
type IssueName struct {
	Device string `json:"device"`
	Number int64  `json:"number"`
}

// IssueRef names an issue on any device, with what it is called there, so it
// can be shown when that device is out of reach.
type IssueRef struct {
	Device string `json:"device"`
	ID     string `json:"id"`
	Number int64  `json:"number,omitempty"`
	Title  string `json:"title,omitempty"`
}

// Is reports whether r and o name the same issue.
func (r IssueRef) Is(o IssueRef) bool { return r.ID != "" && r.ID == o.ID }

// Ref names the issue s is the summary of, on the device that has it now.
func (s IssueSummary) Ref() IssueRef {
	device := s.Home
	if s.MovedTo != "" {
		device = s.MovedTo
	}
	return IssueRef{Device: device, ID: s.ID, Number: s.Number, Title: s.Title}
}

// IssueSummary is an issue as a list shows it.
type IssueSummary struct {
	ID string `json:"id"`
	// Home is the device that keeps the issue, and MovedTo its new one when
	// this is only the pointer the old home kept.
	Home    string `json:"home,omitempty"`
	MovedTo string `json:"moved_to,omitempty"`

	Number int64 `json:"number"`
	// Names are the ones it had on the homes before this one.
	Names    []IssueName   `json:"names,omitempty"`
	Title    string        `json:"title"`
	Project  *IssueProject `json:"project,omitempty"`
	Labels   []string      `json:"labels,omitempty"`
	Priority string        `json:"priority,omitempty"`
	Stage    string        `json:"stage,omitempty"`

	State       string `json:"state"`
	ClosedAs    string `json:"closed_as,omitempty"`
	ClosedAtMs  int64  `json:"closed_at_ms,omitempty"`
	DeletedAtMs int64  `json:"deleted_at_ms,omitempty"`

	// Links are all of the issue's links, without their reasons.
	Links []ResourceLink `json:"links,omitempty"`
	// Boxes counts the check boxes of the description, Ticked the ticked ones.
	Boxes        int `json:"boxes,omitempty"`
	Ticked       int `json:"ticked,omitempty"`
	CommentCount int `json:"comment_count,omitempty"`
	// ProposalCount counts the ones that wait for the user.
	ProposalCount int `json:"proposal_count,omitempty"`

	By          IssueAuthor `json:"by"`
	CreatedAtMs int64       `json:"created_at_ms"`
	UpdatedAtMs int64       `json:"updated_at_ms"`
	LastSeq     int64       `json:"last_seq"`
}

// IssueCommentView is a comment as it stands now.
type IssueCommentView struct {
	ID       string      `json:"id"`
	By       IssueAuthor `json:"by"`
	AtMs     int64       `json:"at_ms"`
	EditedMs int64       `json:"edited_ms,omitempty"`
	Text     string      `json:"text"`
	Files    []IssueFile `json:"files,omitempty"`
	Decision bool        `json:"decision,omitempty"`
	Said     *IssueQuote `json:"said,omitempty"`
}

// IssueEvent is one line of an issue's timeline: a change with its old and its
// new value, or the place of a comment.
type IssueEvent struct {
	Seq  int64       `json:"seq"`
	AtMs int64       `json:"at_ms"`
	By   IssueAuthor `json:"by"`
	Kind string      `json:"kind"`
	// Field is the property an edit changed.
	Field string `json:"field,omitempty"`
	Was   string `json:"was,omitempty"`
	// Now is empty for a description, whose next text is the Was of the
	// next change or the description itself.
	Now string `json:"now,omitempty"`
	// Comment, Link, and Check are what the line is about.
	Comment string        `json:"comment,omitempty"`
	Link    *ResourceLink `json:"link,omitempty"`
	Check   *IssueCheck   `json:"check,omitempty"`
}

// Properties an edit can change, as a timeline names them.
const (
	IssueFieldTitle       = "title"
	IssueFieldDescription = "description"
	IssueFieldProject     = "project"
	IssueFieldLabels      = "labels"
	IssueFieldPriority    = "priority"
	IssueFieldStage       = "stage"
)

// Issue is a whole issue, worked out from its records.
type Issue struct {
	IssueSummary
	Description string             `json:"description,omitempty"`
	Comments    []IssueCommentView `json:"comments,omitempty"`
	Proposals   []IssueProposal    `json:"proposals,omitempty"`
	Checks      []IssueCheck       `json:"checks,omitempty"`
	Timeline    []IssueEvent       `json:"timeline,omitempty"`
	// Earlier is set when the timeline goes further back than this answer:
	// the record to ask for more from.
	Earlier int64 `json:"earlier_from,omitempty"`
}

// CleanLabels trims labels, drops empty ones and repeats, whatever their case,
// and keeps the order.
func CleanLabels(labels []string) []string {
	var out []string
	for _, l := range labels {
		l = strings.Join(strings.Fields(l), " ")
		if l == "" || slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, l) }) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// ShortText cuts s to at most n characters, on a character.
func ShortText(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
