package agentproto

import (
	"maps"
	"net/url"
	"slices"
	"strings"
)

// What a task and the sessions that work on it tell each other
// (docs/specs/tasks.md 5).

// IssueBinding is the task a session works on. It is on the session's own
// record, so the start of a turn asks nobody which one it is; the task's home
// holds the matching link.
type IssueBinding struct {
	IssueRef
	// SinceMs is where the stretch of the chat that belongs to it begins, 0 for
	// the whole chat.
	SinceMs int64 `json:"since_ms,omitempty"`
	// From and Why say how it was found, as on a link.
	From string `json:"from,omitempty"`
	Why  string `json:"why,omitempty"`
	// Told is the last record of the task that each engine of the chat was told
	// of, and ToldAtMs when that was.
	Told     map[string]int64 `json:"told,omitempty"`
	ToldAtMs int64            `json:"told_at_ms,omitempty"`
	// Worked says that a turn began since the session took the task up.
	Worked bool `json:"worked,omitempty"`
	// Refused are changes the agent made while the task's home was out of reach
	// and that were not taken there. It is told in its next turn.
	Refused []string `json:"refused,omitempty"`
}

// Clone returns a copy that can be changed on its own.
func (b *IssueBinding) Clone() *IssueBinding {
	if b == nil {
		return nil
	}
	cp := *b
	cp.Told = maps.Clone(b.Told)
	cp.Refused = slices.Clone(b.Refused)
	return &cp
}

// MayWorkOnIssue reports whether a session can work on a task by itself. A side
// chat is part of its parent, a hive's member is reached through the hive, whose
// chat has its task, and a Bot works through the sessions it starts.
func (s Session) MayWorkOnIssue() bool {
	return !s.IsSubagent() && !s.IsSideChat() && !s.IsBotChat() && !s.IsCreation() && (s.Lineage.Kind != LineageKindRoomMember || s.LeadsHive())
}

// LeadsHive reports whether a hive lives in this chat: the chat is its first
// member then. A Bot's hive lives in no chat.
func (s Session) LeadsHive() bool {
	return s.Schedulers.Room != nil && s.Schedulers.Room.MemberID == RoomHomeMember && s.BotID == ""
}

// IssueTurn is what a session's agent is told of its task before a turn.
type IssueTurn struct {
	// Ref names the task as it is now. On a device it moved away from, it
	// names the new one, and the call belongs there.
	Ref IssueRef `json:"ref"`
	// Text is empty when nothing changed.
	Text string `json:"text,omitempty"`
	// Told is the last record of the task that Text covers.
	Told int64 `json:"told,omitempty"`
	// Closed says that the task is closed.
	Closed bool `json:"closed,omitempty"`
	// Unlinked says that the user took the session off the task.
	Unlinked bool `json:"unlinked,omitempty"`
}

// Kinds of notes about tasks.
const (
	// PeerNoteIssueArrives tells a computer that a task has its home there now.
	PeerNoteIssueArrives = "issue_arrives"
	// PeerNoteIssueChange brings what a session or Kong records about a task
	// to its home.
	PeerNoteIssueChange = "issue_change"
	// PeerNoteIssueRefused tells the computer of a session that such a change
	// was not taken.
	PeerNoteIssueRefused = "issue_refused"
	// PeerNoteIssueWork tells the computer of a project what a chat changed
	// there, and PeerNoteIssueClaim which task a stretch of the chat was for.
	PeerNoteIssueWork  = "issue_work"
	PeerNoteIssueClaim = "issue_claim"
)

// FileEdit is a file that an agent changed with its own tools.
type FileEdit struct {
	Path string `json:"path"`
	AtMs int64  `json:"at_ms"`
}

// IssueWork is what a turn of a chat changed, for the computer that has the
// files. Paths are written as that computer writes them, whole or from the
// chat's folder.
type IssueWork struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
	// Chat is the one it counts for: a side chat and a subagent work for the
	// chat they belong to.
	Chat string `json:"chat"`
	// Issue is the task that chat works on, if any.
	Issue IssueRef   `json:"issue,omitzero"`
	Edits []FileEdit `json:"edits,omitempty"`
}

// IssueClaim says which task a stretch of a chat was for, none when Issue is
// empty, or with Undo that nothing in the chat was for it.
type IssueClaim struct {
	Chat   string   `json:"chat"`
	Issue  IssueRef `json:"issue"`
	FromMs int64    `json:"from_ms,omitempty"`
	ToMs   int64    `json:"to_ms,omitempty"`
	// Except are commits that are for no task.
	Except []string `json:"except,omitempty"`
	Undo   bool     `json:"undo,omitempty"`
}

// IssueNews is a change to a task that its sender does not wait for.
type IssueNews struct {
	ID      string        `json:"id"`
	Change  string        `json:"change"`
	By      IssueAuthor   `json:"by"`
	Records []IssueRecord `json:"records"`
	// Session is the one to tell when the change is refused, on the computer
	// Device, and What the change in a few words.
	Device  string `json:"device,omitempty"`
	Session string `json:"session,omitempty"`
	What    string `json:"what,omitempty"`
}

// IssueRefused tells a session that a change it made was not taken.
type IssueRefused struct {
	ID      string `json:"id"`
	Session string `json:"session"`
	What    string `json:"what"`
	Why     string `json:"why"`
}

// IssueBindInput has a session work on a task from now on.
type IssueBindInput struct {
	SessionID string   `json:"session_id"`
	Issue     IssueRef `json:"issue"`
	// By is the agent on another device that the user asked for it, and Why
	// what it says about it; none is the user.
	By  *IssueAuthor `json:"by,omitempty"`
	Why string       `json:"why,omitempty"`
}

// IssueBindOutput is the session as it stands then.
type IssueBindOutput struct {
	Session Session `json:"session"`
}

// IssueUnbindInput ends a session's work on its task. Undo also takes back what
// the session wrote to the task, and the links its work brought.
type IssueUnbindInput struct {
	SessionID string `json:"session_id"`
	Undo      bool   `json:"undo,omitempty"`
}

// IssueURI is the address of a task in a message: it keeps both IDs, so it
// still finds the task after a rename.
func IssueURI(r IssueRef) string {
	return issueScheme + url.PathEscape(r.Device) + "/" + url.PathEscape(r.ID)
}

// ParseIssueURI reads such an address.
func ParseIssueURI(s string) (IssueRef, bool) {
	rest, ok := strings.CutPrefix(s, issueScheme)
	rawDevice, rawID, both := strings.Cut(rest, "/")
	device, err := url.PathUnescape(rawDevice)
	id, idErr := url.PathUnescape(rawID)
	if !ok || !both || err != nil || idErr != nil || device == "" || id == "" {
		return IssueRef{}, false
	}
	return IssueRef{Device: device, ID: id}, true
}

const issueScheme = "kong://task/"
