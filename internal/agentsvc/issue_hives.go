//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"slices"

	"kong/internal/agentproto"
)

// A hive works on the task of its chat (docs/specs/tasks.md 8). The computer of
// the chat links the two, as it does for the chat itself. The hive's own
// computer, which knows how the hive stands and which files its members change,
// tells the task the rest.

// hiveLedBy names the hive that a chat here leads.
func (s *Service) hiveLedBy(sess agentproto.Session) *agentproto.Resource {
	if !sess.LeadsHive() {
		return nil
	}
	return &agentproto.Resource{Kind: agentproto.ResourceHive, Device: cmp.Or(sess.ProjectHost, s.thisComputer()), ID: sess.Schedulers.Room.RoomID}
}

// ChatJoinedHive hears that a chat here is in a hive now.
func (s *Service) ChatJoinedHive(sessionID string) {
	s.issues.binding.Lock()
	defer s.issues.binding.Unlock()
	if sess, _, ok := s.store.FindSessionAny(sessionID); ok {
		s.linkHive(sess)
	}
}

// linkHive tells a chat's task that the hive the chat leads works on it.
func (s *Service) linkHive(sess agentproto.Session) {
	hive := s.hiveLedBy(sess)
	if hive == nil || sess.Issue == nil {
		return
	}
	seen, ok := s.seenNow(*hive)
	if !ok {
		seen = agentproto.SessionSeen(sess, s.nowMs())
		seen.Note = ""
	}
	s.tellIssue(sess.Issue.IssueRef, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
		Resource: *hive, Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromFact, Why: fmt.Sprintf("the chat %q leads it", sess.Title), ResourceSeen: seen,
	}})
}

// leftHive tells the task a chat worked on that its hive does not either any
// more. One that did nothing for the task leaves nothing there.
func (s *Service) leftHive(sess agentproto.Session, was *agentproto.IssueBinding, undo bool) {
	hive := s.hiveLedBy(sess)
	if hive == nil || was == nil {
		return
	}
	if undo || !was.Worked {
		s.tellIssue(was.IssueRef, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: hive}})
		return
	}
	seen, _ := s.seenNow(*hive)
	seen.Title = cmp.Or(seen.Title, sess.Title)
	s.tellIssue(was.IssueRef, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
		Resource: *hive, Relation: agentproto.RelationRelated, From: agentproto.LinkFromFact, Why: "it worked on the task before", ResourceSeen: seen,
	}})
}

// hiveChat is the chat a hive here lives in, and the computer that has it.
func (s *Service) hiveChat(room agentproto.Room) (chat agentproto.Session, device string, ok bool) {
	if room.Home == "" {
		return chat, "", false
	}
	if chat, _, ok = s.store.FindSessionAny(room.Home); ok {
		return chat, s.thisComputer(), true
	}
	at, chat, ok := s.chatElsewhere(s.serviceRunCtx(), room.Home)
	return chat, at.HostID, ok
}

// IssueOfHive is the task that a hive here works on, by its chat. It asks
// nobody.
func (s *Service) IssueOfHive(home string) *agentproto.IssueRef {
	chat, _, ok := s.hiveChat(agentproto.Room{Home: home})
	if !ok || chat.Issue == nil {
		return nil
	}
	return &chat.Issue.IssueRef
}

// hiveOf is the hive here that a chat, here or elsewhere, is in.
func (s *Service) hiveOf(sessionID string) (agentproto.Room, bool) {
	rooms := s.roomsHere()
	if rooms == nil {
		return agentproto.Room{}, false
	}
	id, _, ok := rooms.RoomOf(sessionID)
	if !ok {
		return agentproto.Room{}, false
	}
	return rooms.Room(id)
}

// HiveChanged hears that something happened in a hive here. It does not wait.
func (s *Service) HiveChanged(id string) {
	if s.issues.mod == nil {
		return
	}
	s.issues.mu.Lock()
	defer s.issues.mu.Unlock()
	if s.issues.hives == nil {
		s.issues.hives = map[string]*hiveTold{}
	}
	told := s.issues.hives[id]
	if told == nil {
		told = &hiveTold{}
		s.issues.hives[id] = told
	}
	if told.due {
		return
	}
	told.due = true
	s.issues.work.run(&s.sched.schedWG, "hive/"+id, func() {
		s.issues.mu.Lock()
		told.due = false
		s.issues.mu.Unlock()
		if rooms := s.roomsHere(); rooms != nil {
			if room, ok := rooms.Room(id); ok {
				s.tellOfHive(room, told)
			}
		}
	})
}

// HiveGone hears that a hive here was deleted.
func (s *Service) HiveGone(room agentproto.Room) {
	if s.issues.mod == nil {
		return
	}
	room.State = agentproto.RoomStateDeleted
	s.issues.work.run(&s.sched.schedWG, "hive/"+room.ID, func() {
		s.tellOfHive(room, &hiveTold{})
		s.issues.mu.Lock()
		delete(s.issues.hives, room.ID)
		s.issues.mu.Unlock()
	})
}

// hiveTold is what the tasks of a hive know of it.
type hiveTold struct {
	// due says that somebody is about to tell them more.
	due  bool
	seen agentproto.ResourceSeen
	refs []agentproto.IssueRef
	// named is the task that the goal of a Bot's hive names, once looked for.
	named  *agentproto.IssueRef
	looked bool
}

// namedByBot is the task that the goal of a Bot's hive here names. Such a hive
// lives in no chat that could have a task. The first look links the two; a
// later one, after a restart, sends the same change again, which counts no
// more: a hive that the user took off a task stays off it.
func (s *Service) namedByBot(room agentproto.Room, told *hiveTold) *agentproto.IssueRef {
	s.issues.mu.Lock()
	named, looked := told.named, told.looked
	told.looked = true
	s.issues.mu.Unlock()
	if room.Bot == "" || looked {
		return named
	}
	ref, _, ok := s.issueNamedIn(s.serviceRunCtx(), room.Goal)
	if !ok {
		return nil
	}
	s.sendIssueNews(ref.Device, agentproto.IssueNews{
		ID: ref.ID, Change: "hive-" + room.ID + "-named", By: issueByKong,
		Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
			Resource: agentproto.Resource{Kind: agentproto.ResourceHive, Device: s.thisComputer(), ID: room.ID},
			Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromFact, Why: "a Bot opened it for the task", ResourceSeen: agentproto.RoomSeen(room, s.nowMs()),
		}}},
	})
	s.issues.mu.Lock()
	told.named = &ref
	s.issues.mu.Unlock()
	return &ref
}

// issueOfRoom is the task that a hive here works on: that of its chat, or the
// one a Bot opened it for, until the user takes it off that.
func (s *Service) issueOfRoom(room agentproto.Room) *agentproto.IssueRef {
	if room.Bot == "" {
		return s.IssueOfHive(room.Home)
	}
	s.issues.mu.Lock()
	var ref *agentproto.IssueRef
	if told := s.issues.hives[room.ID]; told != nil {
		ref = told.named
	}
	s.issues.mu.Unlock()
	if ref == nil {
		return nil
	}
	is, err := s.readIssue(s.serviceRunCtx(), *ref, 0)
	if err != nil {
		if issueAnswered(err) {
			return nil
		}
		return ref
	}
	hive := agentproto.Resource{Kind: agentproto.ResourceHive, Device: s.thisComputer(), ID: room.ID}
	if !slices.ContainsFunc(is.Links, func(l agentproto.ResourceLink) bool {
		return l.Relation == agentproto.RelationWorksOn && l.Key() == hive.Key()
	}) {
		return nil
	}
	return ref
}

// tellOfHive tells the tasks that a hive works on how it stands. Its conclusion
// stands there as a word of the chat that leads it.
func (s *Service) tellOfHive(room agentproto.Room, told *hiveTold) {
	hive := agentproto.Resource{Kind: agentproto.ResourceHive, Device: s.thisComputer(), ID: room.ID}
	chat, device, _ := s.hiveChat(room)
	var refs []agentproto.IssueRef
	if chat.Issue != nil {
		refs = append(refs, chat.Issue.IssueRef)
	}
	if named := s.namedByBot(room, told); named != nil {
		refs = append(refs, *named)
	}
	for _, l := range s.issues.mod.LinksTo(hive) {
		if ref := l.Issue.Ref(); !slices.ContainsFunc(refs, ref.Is) {
			refs = append(refs, ref)
		}
	}
	seen := agentproto.RoomSeen(room, s.nowMs())
	if len(refs) == 0 || seen.SameState(told.seen) && slices.EqualFunc(refs, told.refs, agentproto.IssueRef.Is) {
		return
	}
	told.seen, told.refs = seen, refs
	for _, ref := range refs {
		s.tellIssue(ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{Resource: &hive, ResourceSeen: seen}})
	}
	if room.State != agentproto.RoomStateFinished || room.Conclusion == "" {
		return
	}
	ref := s.issueOfRoom(room)
	if ref == nil {
		return
	}
	for _, c := range room.Checks {
		check := agentproto.IssueCheck{Device: hive.Device, Command: c.Command, Passed: c.Passed, Outdated: c.Outdated, Output: c.Output, AtMs: c.AtMs}
		if i := slices.IndexFunc(room.Members, func(m agentproto.RoomMember) bool { return m.ID == c.Member }); i >= 0 {
			check.SessionID, check.Device = room.Members[i].SessionID, cmp.Or(room.Members[i].Computer, hive.Device)
		}
		s.tellIssue(*ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordCheck, Check: &check})
	}
	by := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: device, ID: chat.ID, Name: chat.Title, Agent: chat.EffectiveEngine()}
	if room.Bot != "" && len(room.Members) > 0 { // its first member splits the job and says what came of it
		lead := room.Members[0]
		by.Device, by.ID, by.Name, by.Agent = cmp.Or(lead.Computer, hive.Device), lead.SessionID, lead.Name, lead.Agent
	}
	text := room.Conclusion
	sum := fnv.New64a()
	sum.Write([]byte(text))
	s.sendIssueNews(ref.Device, agentproto.IssueNews{
		ID: ref.ID, Change: fmt.Sprintf("hive-%s-%x", room.ID, sum.Sum64()),
		By:      by,
		Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text}}},
	})
}
