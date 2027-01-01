package agentproto

import (
	"cmp"
	"slices"
	"strings"
)

// Whom a chat belongs to, and which chats have a row in the user's list
// (docs/specs/session-list.md). The list holds what the user opened or wrote
// in. Every other chat has one owner and is found there. Everything that lists,
// counts or announces chats asks this file.

// What owns a chat.
const (
	OwnerUser     = "user"     // the chat is one of the user's own
	OwnerSession  = "session"  // another chat, which waits for its result
	OwnerFlow     = "flow"     // a run of a Workflow that no chat, schedule or Bot started
	OwnerSchedule = "schedule" // a scheduled task
	OwnerBot      = "bot"
)

// SessionOwner is what a chat belongs to.
type SessionOwner struct {
	Kind string
	// ID names the chat, the run, the schedule or the Bot.
	ID string
}

// OwnerOf returns what s belongs to, whether or not the user took it into
// their list.
func OwnerOf(s *Session) SessionOwner {
	if s.IsHiddenChild() {
		return SessionOwner{OwnerSession, strings.TrimSpace(s.Lineage.ParentSessionID)}
	}
	if s.BotID != "" {
		return SessionOwner{OwnerBot, s.BotID}
	}
	opener := strings.TrimSpace(s.Lineage.SpawnedBySessionID)
	if opener == s.ID {
		opener = ""
	}
	seat := s.Schedulers.Flow
	switch {
	case s.Lineage.Kind == LineageKindRoomMember && opener == "" && s.Schedulers.Room != nil && !s.LeadsHive():
		return SessionOwner{Kind: OwnerSession} // a hive from before Kong noted its chat
	case s.Lineage.Kind == LineageKindFlowNode && opener == "":
		if seat != nil && seat.Schedule != "" {
			return SessionOwner{OwnerSchedule, seat.Schedule}
		}
		if seat != nil {
			return SessionOwner{OwnerFlow, seat.Flow}
		}
		return SessionOwner{Kind: OwnerFlow}
	case opener != "" && (s.Lineage.ReportsBack || s.Lineage.Kind == LineageKindFlowNode ||
		s.Lineage.Kind == LineageKindRoomMember && !s.LeadsHive()):
		return SessionOwner{OwnerSession, opener}
	case strings.TrimSpace(s.ScheduledTaskID) != "":
		return SessionOwner{OwnerSchedule, strings.TrimSpace(s.ScheduledTaskID)}
	}
	return SessionOwner{Kind: OwnerUser}
}

// IsHelper reports whether a chat works for something else than the user and
// was not taken into their list: another chat, a run, a schedule or a Bot.
func (s Session) IsHelper() bool {
	return !InUserList(&s)
}

// InUserList reports whether a chat has a row of its own by what it is: the
// user opened it, wrote in it, pinned it, or asked for it. A side chat and an
// engine's own subagent never have one.
func InUserList(s *Session) bool {
	if s.IsHiddenChild() || s.IsBotChat() {
		return false
	}
	return s.ShowInSessions || s.PinnedAt != nil && s.BotID == "" || OwnerOf(s).Kind == OwnerUser
}

// MayShowInList reports whether the user can take a chat into their list, or
// out of it: one that something else owns.
func MayShowInList(s *Session) bool {
	return !s.IsHiddenChild() && !s.IsBotChat() && OwnerOf(s).Kind != OwnerUser
}

// TellsUser reports whether the end of a turn is something the user has to read.
// A helper tells what it works for, a run says itself when it is over, and work
// of a Bot is read on the Bot's page.
func TellsUser(s *Session) bool {
	switch {
	case s.IsHiddenChild():
		return false
	case InUserList(s) || s.BotID != "":
		return true
	}
	return OwnerOf(s).Kind == OwnerSchedule && s.Lineage.Kind != LineageKindFlowNode
}

// needsUser reports whether a chat waits for an answer of the user.
func needsUser(s *Session) bool {
	return s.PendingCount > 0 || s.FlowsWaiting > 0
}

// HelperState is what the row of a chat says of those that work for it.
type HelperState struct {
	// Working are at work, of All in this batch: those, and the ones that
	// finished since the first of them began.
	Working, All int
	// SinceMs is when the one that works longest began.
	SinceMs int64
	// Waiting counts the questions and approvals of helpers for the user,
	// Approvals the approvals among them, and WaitingID is the helper that
	// asked first.
	Waiting, Approvals int
	WaitingID          string
	// Unread says that an earlier run of the schedule has news from after the
	// user read the newest one.
	Unread bool

	waitingAt int64
	batch     []int64 // when the finished ones ended
}

// SessionRows says which chats have a row, and in whose row the others are.
type SessionRows struct {
	byID    map[string]*Session
	order   []string
	runs    map[string]string // schedule -> the chat of its newest run
	helpers map[string]*HelperState
	// alone are helpers with a row until the user answered them, because
	// nothing they belong to has one.
	alone map[string]bool
}

// maxOwners is how many owners up a chat is followed.
const maxOwners = 32

// RowsOf finds the rows of a list of chats that are not in the archive. It
// points at the sessions it is given and changes none.
func RowsOf(sessions []Session) *SessionRows {
	r := &SessionRows{
		byID:    make(map[string]*Session, len(sessions)),
		order:   make([]string, 0, len(sessions)),
		runs:    map[string]string{},
		helpers: map[string]*HelperState{},
		alone:   map[string]bool{},
	}
	for i := range sessions {
		s := &sessions[i]
		if s.ID == "" || s.ArchivedAt != nil {
			continue
		}
		r.byID[s.ID] = s
		r.order = append(r.order, s.ID)
		if o := OwnerOf(s); o.Kind == OwnerSchedule && !InUserList(s) && newerRun(s, r.byID[r.runs[o.ID]]) {
			r.runs[o.ID] = s.ID
		}
	}
	for _, id := range r.order {
		r.count(r.byID[id])
	}
	for _, h := range r.helpers {
		h.All = h.Working
		for _, ended := range h.batch {
			if h.Working > 0 && ended >= h.SinceMs {
				h.All++
			}
		}
		h.batch = nil
	}
	return r
}

// newerRun reports whether run a stands for its schedule rather than b: an open
// one before a settled one, then the newer one.
func newerRun(a, b *Session) bool {
	if b == nil || (a.SettledAt == nil) != (b.SettledAt == nil) {
		return b == nil || a.SettledAt == nil
	}
	return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), strings.Compare(a.ID, b.ID)) > 0
}

// top is the chat in whose row s is, nil when nothing it belongs to has one.
func (r *SessionRows) top(s *Session) *Session {
	for range maxOwners {
		if InUserList(s) {
			return s
		}
		o := OwnerOf(s)
		switch o.Kind {
		case OwnerSession:
			s = r.byID[o.ID]
		case OwnerSchedule:
			return r.byID[r.runs[o.ID]]
		default:
			return nil
		}
		if s == nil {
			return nil
		}
	}
	return nil
}

// count adds a chat to the row it is in.
func (r *SessionRows) count(s *Session) {
	if s.IsSideChat() || InUserList(s) {
		return
	}
	row := r.top(s)
	if waits := needsUser(s) && !s.IsHiddenChild(); waits && (row == nil || row != s && row.SettledAt != nil) && s.BotID == "" {
		r.alone[s.ID] = true
		return
	}
	if row == nil || row == s {
		return
	}
	h := r.helpers[row.ID]
	if h == nil {
		h = &HelperState{}
		r.helpers[row.ID] = h
	}
	if s.IsHiddenChild() && !worksFor(s, isChat(row.ID), r.up) {
		return // it belongs to the helper that started it
	}
	// A subagent's questions count for its chat already.
	if n := s.PendingCount + s.FlowsWaiting; n > 0 && !s.IsHiddenChild() {
		h.Waiting += n
		h.Approvals += s.PendingApprovalCount
		if at := max(s.UpdatedAt, s.CreatedAt); h.WaitingID == "" || at < h.waitingAt || at == h.waitingAt && s.ID < h.WaitingID {
			h.WaitingID, h.waitingAt = s.ID, at
		}
	}
	if OwnerOf(s).Kind == OwnerSchedule {
		// Another run of the schedule works for nobody here.
		h.Unread = h.Unread || s.HasUnread && (row.LastReadAt == nil || s.UpdatedAt > *row.LastReadAt)
		return
	}
	began, ended, works := helperWork(s)
	switch {
	case works:
		h.Working++
		if h.SinceMs == 0 || began < h.SinceMs {
			h.SinceMs = began
		}
	case ended > 0:
		h.batch = append(h.batch, ended)
	}
}

// helperWork says whether a helper is at work, since when, or when it ended.
func helperWork(s *Session) (began, ended int64, works bool) {
	if m := s.ProviderSubagent; m != nil {
		began, ended = s.CreatedAt, s.UpdatedAt
		if m.StartedAt != nil {
			began = *m.StartedAt
		}
		if m.CompletedAt != nil {
			ended = *m.CompletedAt
		}
		return began, ended, IsSubagentActiveStatus(m.Status)
	}
	began, ended = s.CreatedAt, s.UpdatedAt
	if s.TurnStartedAt != nil {
		began = *s.TurnStartedAt
	}
	if s.MessageCount == 0 && s.Status == "idle" {
		ended = 0 // it was opened and has not begun
	}
	return began, ended, s.HasActiveWork()
}

// HelperStatus is how a helper stands, in the words for an engine's subagents:
// it waits for the user, works, or is over in one way or another.
func HelperStatus(s *Session) string {
	if m := s.ProviderSubagent; m != nil && s.IsSubagent() {
		if s.PendingCount > 0 {
			return SubagentStatusWaiting
		}
		return cmp.Or(strings.TrimSpace(m.Status), SubagentStatusCompleted)
	}
	switch {
	case needsUser(s):
		return SubagentStatusWaiting
	case s.HasActiveWork():
		return SubagentStatusRunning
	case s.Status == "error" || s.Status == "failed":
		return SubagentStatusFailed
	case s.Status == "interrupted":
		return SubagentStatusInterrupted
	}
	return SubagentStatusCompleted
}

// WorksForChat reports whether a chat belongs to another chat, so that it opens
// beside that one.
func WorksForChat(s *Session) bool { return OwnerOf(s).Kind == OwnerSession }

// Row is the chat in whose row a chat is found: itself when it has one, and ""
// when nothing has.
func (r *SessionRows) Row(id string) string {
	s := r.byID[id]
	if s == nil {
		return ""
	}
	if r.alone[id] {
		return id
	}
	if row := r.top(s); row != nil {
		return row.ID
	}
	return ""
}

// Has reports whether a chat has a row of its own.
func (r *SessionRows) Has(s *Session) bool {
	return InUserList(s) || r.alone[s.ID] || r.runs[OwnerOf(s).ID] == s.ID && OwnerOf(s).Kind == OwnerSchedule
}

// Helpers says how those stand that work for the chat of a row.
func (r *SessionRows) Helpers(id string) HelperState {
	if h := r.helpers[id]; h != nil {
		return *h
	}
	return HelperState{}
}

// InRow returns the chats without a row of their own that are in the row of a
// chat, in the order of the list: what works for it, and for the newest run of a
// schedule the other runs.
func (r *SessionRows) InRow(id string) []*Session {
	return r.pick(func(s *Session) bool {
		if s.ID == id || r.alone[s.ID] || InUserList(s) {
			return false
		}
		row := r.top(s)
		return row != nil && row.ID == id
	})
}

// OwnedBy returns the chats that belong to an owner, directly or through
// another chat, in the order of the list. One that the user took into their list
// is among them, and what works for that one is not. An engine's own subagents
// belong only to the chat they run in.
func (r *SessionRows) OwnedBy(owner SessionOwner) []*Session {
	return r.pick(func(s *Session) bool {
		return !s.IsBotChat() && worksFor(s, func(_ *Session, o SessionOwner) bool { return o == owner }, r.up)
	})
}

func (r *SessionRows) up(s *Session) *Session { return r.byID[OwnerOf(s).ID] }

func isChat(id string) func(*Session, SessionOwner) bool {
	return func(_ *Session, o SessionOwner) bool { return o.Kind == OwnerSession && o.ID == id }
}

// worksFor reports whether s belongs to an owner that is accepts, directly or
// through chats. up finds the chat that owns another one.
func worksFor(s *Session, is func(*Session, SessionOwner) bool, up func(*Session) *Session) bool {
	for range maxOwners {
		o := OwnerOf(s)
		if is(s, o) {
			return true
		}
		if o.Kind != OwnerSession || o.ID == "" || s.IsHiddenChild() {
			return false
		}
		next := up(s)
		if next == nil || InUserList(next) {
			return false
		}
		s = next
	}
	return false
}

// ArchiveRows tells which chats have a row in the archive, given the chats
// outside it and those in it: the user's own, a schedule's newest run when it has
// none outside, and one whose owner is gone. The others are found at their owner.
func ArchiveRows(sessions, archived []Session) func(*Session) bool {
	known := make(map[string]bool, len(sessions)+len(archived))
	runs := map[string]*Session{}
	for i := range sessions {
		s := &sessions[i]
		known[s.ID] = true
		if o := OwnerOf(s); o.Kind == OwnerSchedule {
			runs[o.ID] = s
		}
	}
	for i := range archived {
		s := &archived[i]
		known[s.ID] = true
		o := OwnerOf(s)
		if run := runs[o.ID]; o.Kind == OwnerSchedule && !InUserList(s) && (run == nil || run.ArchivedAt != nil) && newerRun(s, run) {
			runs[o.ID] = s
		}
	}
	return func(s *Session) bool {
		o := OwnerOf(s)
		switch {
		case s.IsHiddenChild():
			return false
		case InUserList(s):
			return true
		case o.Kind == OwnerSession:
			return !known[o.ID]
		case o.Kind == OwnerSchedule:
			run := runs[o.ID]
			return run != nil && run.ID == s.ID
		}
		return false
	}
}

// OwnedChats are the chats that belong to an owner, as far as a client has them.
type OwnedChats struct {
	// Open are those outside the archive, in the order of the list.
	Open []*Session
	// Archived are those in it, archived last first, out of ArchivedTotal.
	Archived      []Session
	ArchivedTotal int
}

// ArchivedOf returns the chats in the archive of a computer that belong to an
// owner, those archived last first. chatHome is the computer of an owner that is
// a chat, empty for the computer itself.
func ArchivedOf(owner SessionOwner, chatHome string, sessions, archived []Session) []*Session {
	byID := make(map[string]*Session, len(sessions)+len(archived))
	for _, list := range [][]Session{sessions, archived} {
		for i := range list {
			byID[list[i].ID] = &list[i]
		}
	}
	home := func(s *Session) string {
		if s.IsHiddenChild() {
			return ""
		}
		return s.Lineage.SpawnedByDevice
	}
	is := func(s *Session, o SessionOwner) bool {
		return o == owner && (o.Kind != OwnerSession || home(s) == chatHome)
	}
	up := func(s *Session) *Session {
		if home(s) != "" {
			return nil // that chat is on another computer
		}
		return byID[OwnerOf(s).ID]
	}
	var out []*Session
	for i := range archived {
		if s := &archived[i]; !s.IsSideChat() && !s.IsBotChat() && worksFor(s, is, up) {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b *Session) int { return cmp.Compare(archivedMs(b), archivedMs(a)) })
	return out
}

func archivedMs(s *Session) int64 {
	if s.ArchivedAt == nil {
		return 0
	}
	return *s.ArchivedAt
}

func (r *SessionRows) pick(want func(*Session) bool) []*Session {
	var out []*Session
	for _, id := range r.order {
		if s := r.byID[id]; !s.IsSideChat() && want(s) {
			out = append(out, s)
		}
	}
	return out
}
