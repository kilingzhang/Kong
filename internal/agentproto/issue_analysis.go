package agentproto

import "slices"

// Link automatically (docs/specs/tasks.md 3.4): the user has Kong work out
// which tasks a chat belongs to, edits what it proposes, and accepts it.

// IssueAnalyzeInput asks which tasks a chat belongs to.
type IssueAnalyzeInput struct {
	SessionID string `json:"session_id"`
}

// IssueAnalysis is what Kong proposes, and what it read for it. Nothing is
// linked by it.
type IssueAnalysis struct {
	SessionID string `json:"session_id"`
	// Turns are the turns of the chat, in order, for choosing a stretch.
	Turns []IssueTurnMark `json:"turns,omitempty"`
	// Files counts those the chat changed. Commits hold its changes, and
	// Started are the chats it started that work on no task yet.
	Files   int               `json:"files,omitempty"`
	Commits []IssueChatCommit `json:"commits,omitempty"`
	Started []ResourceLink    `json:"started,omitempty"`
	// Stretches is empty when nothing in the chat belongs to a task.
	Stretches []IssueStretch `json:"stretches,omitempty"`
	// Silent are the devices whose tasks were not looked at, since they did
	// not answer.
	Silent []string `json:"silent,omitempty"`
}

// Span is a run of turns, from the first to the last from 1, as times. The first
// one begins with the chat, and the last goes on.
func (a IssueAnalysis) Span(from, to int) IssueSpan {
	var out IssueSpan
	if from > 1 {
		out.FromMs = a.Turns[from-1].AtMs
	}
	if to < len(a.Turns) {
		out.ToMs = a.Turns[to].AtMs
	}
	return out
}

// LinksIn are the commits that hold what the chat changed in a stretch, and the
// chats it started in it.
func (a IssueAnalysis) LinksIn(span IssueSpan) []ResourceLink {
	var out []ResourceLink
	for _, c := range a.Commits {
		if slices.ContainsFunc(c.Changed, span.Holds) {
			out = append(out, c.Link)
		}
	}
	for _, l := range a.Started {
		if span.Holds(l.SeenAtMs) {
			out = append(out, l)
		}
	}
	return out
}

// Holds reports whether a moment lies in a stretch.
func (s IssueSpan) Holds(atMs int64) bool {
	return atMs >= s.FromMs && (s.ToMs == 0 || atMs < s.ToMs)
}

// IssueTurnMark is the beginning of a turn and of what the user wrote in it.
type IssueTurnMark struct {
	AtMs int64  `json:"at_ms"`
	Text string `json:"text,omitempty"`
}

// IssueStretch is a run of turns that belongs to one task.
type IssueStretch struct {
	// From and To are its first and its last turn, from 1, and Span the same
	// as times.
	From int       `json:"from"`
	To   int       `json:"to"`
	Span IssueSpan `json:"span"`
	// Name says in a few words what it is about.
	Name string `json:"name,omitempty"`
	// Issue is the task. Without an ID it is a new one with that title.
	Issue    IssueRef `json:"issue"`
	Relation string   `json:"relation"`
	Sure     bool     `json:"sure,omitempty"`
	Why      string   `json:"why,omitempty"`
	// Said are the user's own words that show it.
	Said *IssueQuote `json:"said,omitempty"`
	// Chats are the chats started in it that get its task as well, in what the
	// user accepts.
	Chats []Resource `json:"chats,omitempty"`
	// Linked says that the stretch belongs to the task already.
	Linked bool `json:"linked,omitempty"`
}

// IssueAcceptInput links what the user left of an analysis. What a stretch
// takes in belongs to its task and to no other afterwards; the rest of the chat
// stays as it is.
type IssueAcceptInput struct {
	SessionID string         `json:"session_id"`
	Stretches []IssueStretch `json:"stretches"`
	// Later is the stretch, from 1, whose task the turns to come are for; 0 for
	// no task.
	Later int `json:"later,omitempty"`
	// Except are the commits, by hash, that the user took out.
	Except []string `json:"except,omitempty"`
	// Home is the device that keeps the new tasks, the chat's own at first.
	Home string `json:"home,omitempty"`
}

// IssueAcceptOutput is the chat as it stands then, and what takes it back.
type IssueAcceptOutput struct {
	Session Session   `json:"session"`
	Undo    IssueUndo `json:"undo"`
}

// IssueStretchOwner is a stretch of a chat with the task it is for.
type IssueStretchOwner struct {
	Issue IssueRef  `json:"issue"`
	Span  IssueSpan `json:"span"`
}

// IssueUndo takes back one acceptance: the stretches of the chat as they were
// Before it, those it made (After), and all that came with them.
type IssueUndo struct {
	SessionID string              `json:"session_id"`
	Was       *IssueBinding       `json:"was,omitempty"`
	Before    []IssueStretchOwner `json:"before,omitempty"`
	After     []IssueStretchOwner `json:"after,omitempty"`
	// Mentions are the tasks linked without working on them, Made the new
	// tasks, and Chats the ones started from this that got its task.
	Mentions []IssueRef `json:"mentions,omitempty"`
	Made     []IssueRef `json:"made,omitempty"`
	Chats    []Resource `json:"chats,omitempty"`
}

// IssueWorkInput asks a device for the commits that hold what a chat changed
// there.
type IssueWorkInput struct {
	Device string `json:"device"`
	Chat   string `json:"chat"`
}

// IssueWorkOutput are those commits as links, with the files the chat changed.
type IssueWorkOutput struct {
	Commits []IssueChatCommit `json:"commits,omitempty"`
}

// IssueChatCommit is a commit and when the chat made the changes in it.
type IssueChatCommit struct {
	Link    ResourceLink `json:"link"`
	Changed []int64      `json:"changed_ms"`
}
