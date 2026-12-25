//go:build !ios && !android

package issues

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
)

var (
	you     = agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	kong    = agentproto.IssueAuthor{Kind: agentproto.IssueByKong}
	chat    = agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "dev", ID: "s1", Name: "Fix the crash"}
	chat2   = agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "mini", ID: "s2"}
	said    = &agentproto.IssueQuote{SessionID: "s1", TurnID: "t1", Text: "close it please"}
	session = agentproto.Resource{Kind: agentproto.ResourceSession, Device: "dev", ID: "s1"}
	request = agentproto.Resource{Kind: agentproto.ResourceRequest, ID: "https://github.com/a/b/pull/1"}
)

type rec = agentproto.IssueRecord

func ptr[T any](v T) *T { return &v }

func openRec(title, description string) rec {
	return rec{Kind: agentproto.IssueRecordOpen, By: you, Open: &agentproto.IssueOpen{Number: 1, Title: title, Description: description}}
}

func linkRec(by agentproto.IssueAuthor, r agentproto.Resource, relation string) rec {
	return rec{Kind: agentproto.IssueRecordLink, By: by, Link: &agentproto.ResourceLink{Resource: r, Relation: relation}}
}

func stageRec(by agentproto.IssueAuthor, stage string) rec {
	return rec{Kind: agentproto.IssueRecordEdit, By: by, Edit: &agentproto.IssueEdit{Stage: &stage}}
}

func commentRec(by agentproto.IssueAuthor, text string) rec {
	return rec{Kind: agentproto.IssueRecordComment, By: by, Comment: &agentproto.IssueComment{Text: &text}}
}

func seenRec(link string, seen agentproto.ResourceSeen) rec {
	return rec{Kind: agentproto.IssueRecordSeen, By: kong, Seen: &agentproto.IssueSeen{LinkID: link, ResourceSeen: seen}}
}

func closeRec(by agentproto.IssueAuthor, as string) rec {
	return rec{Kind: agentproto.IssueRecordClose, By: by, Close: &agentproto.IssueClose{As: as}}
}

// apply adds records one by one, each a second after the last.
func apply(t *testing.T, s *State, records ...rec) *State {
	t.Helper()
	for _, r := range records {
		if err := tryApply(s, r); err != nil {
			t.Fatalf("%s: %v", r.Kind, err)
		}
	}
	return s
}

func tryApply(s *State, r rec) error {
	r.Seq, r.AtMs = s.LastSeq()+1, s.updateMs+1000
	next := s.Clone()
	if err := next.Apply(r); err != nil {
		return err
	}
	*s = *next
	return nil
}

func refused(t *testing.T, s *State, why string, r rec) {
	t.Helper()
	before := s.View()
	if err := tryApply(s, r); err == nil {
		t.Errorf("%s was not refused", why)
	}
	if !reflect.DeepEqual(before, s.View()) {
		t.Errorf("%s was refused but changed the task", why)
	}
}

// TestWhoMayDoWhat: the user does anything; an agent changes what is asked of
// it, and closes, deletes, or decides only with the user's own words; Kong
// writes down what it saw.
func TestWhoMayDoWhat(t *testing.T) {
	s := apply(t, NewState("i"), openRec("Fix the crash", ""), linkRec(kong, session, agentproto.RelationWorksOn))

	refused(t, s, "an agent closing by itself", closeRec(chat, agentproto.IssueCompleted))
	refused(t, s, "Kong closing by itself", closeRec(kong, agentproto.IssueCompleted))
	refused(t, s, "an agent's own decision", rec{Kind: agentproto.IssueRecordComment, By: chat, Comment: &agentproto.IssueComment{Text: ptr("Use A"), Decision: ptr(true)}})
	refused(t, s, "an agent deleting by itself", rec{Kind: agentproto.IssueRecordDelete, By: chat, Delete: &agentproto.IssueDelete{}})
	refused(t, s, "Kong moving the stage", stageRec(kong, agentproto.IssueStageTest))
	refused(t, s, "an agent recording what it saw", rec{Kind: agentproto.IssueRecordSeen, By: chat, Seen: &agentproto.IssueSeen{LinkID: "l2"}})
	refused(t, s, "an author without a name", stageRec(agentproto.IssueAuthor{Kind: agentproto.IssueBySession}, "x"))
	refused(t, s, "a second opening", openRec("Again", ""))
	refused(t, s, "an unknown priority", rec{Kind: agentproto.IssueRecordEdit, By: you, Edit: &agentproto.IssueEdit{Priority: ptr("huge")}})
	refused(t, s, "an edit that changes nothing", rec{Kind: agentproto.IssueRecordEdit, By: you, Edit: &agentproto.IssueEdit{Title: ptr("Fix  the crash ")}})
	refused(t, s, "a record with two bodies", rec{Kind: agentproto.IssueRecordReopen, By: you, Reopen: &agentproto.IssueReopen{}, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted}})

	apply(t, s, stageRec(chat, agentproto.IssueStageBuild), commentRec(chat, "The token was stale"))
	refused(t, s, "changing another chat's comment", rec{Kind: agentproto.IssueRecordComment, By: chat2, Comment: &agentproto.IssueComment{ID: "c4", Text: ptr("No")}})
	apply(t, s, rec{Kind: agentproto.IssueRecordComment, By: you, Comment: &agentproto.IssueComment{ID: "c4", Decision: ptr(true)}})
	if v := s.View(); !v.Comments[0].Decision || v.Comments[0].Text != "The token was stale" || v.Comments[0].EditedMs != 0 {
		t.Errorf("the user marked a comment as a decision, got %+v", v.Comments[0])
	}

	apply(t, s, rec{Kind: agentproto.IssueRecordClose, By: chat, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted, Said: said}})
	if v := s.View(); v.State != agentproto.IssueClosedState || v.Stage != agentproto.IssueStageBuild {
		t.Errorf("closed on the user's word: state %q, stage %q", v.State, v.Stage)
	}
	apply(t, s, rec{Kind: agentproto.IssueRecordReopen, By: you, Reopen: &agentproto.IssueReopen{}})
	if v := s.View(); v.State != agentproto.IssueOpenState || v.ClosedAs != "" || v.ClosedAtMs != 0 {
		t.Errorf("opened again: %+v", v.IssueSummary)
	}
}

// TestCloseWhenMerged: a merge closes the task only when the user set that on
// this request.
func TestCloseWhenMerged(t *testing.T) {
	s := apply(t, NewState("i"), openRec("Fix", ""), linkRec(kong, request, agentproto.RelationProduced),
		seenRec("l2", agentproto.ResourceSeen{State: agentproto.SeenMerged}))
	byKong := rec{Kind: agentproto.IssueRecordClose, By: kong, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted, LinkID: "l2"}}
	refused(t, s, "closing after a merge the user set nothing on", byKong)
	rule := linkRec(chat, request, agentproto.RelationProduced)
	rule.Link.CloseWhenMerged = true
	refused(t, s, "an agent setting the rule by itself", rule)
	rule.By = you
	apply(t, s, rule)
	again := linkRec(kong, request, agentproto.RelationProduced)
	again.Link.Why = "found by its branch"
	apply(t, s, again, byKong)
	if s.View().ClosedAs != agentproto.IssueCompleted {
		t.Error("the merge did not close the task")
	}
}

// TestDuplicate: a duplicate names the other task, and opening it again leaves
// the two related.
func TestDuplicate(t *testing.T) {
	s := apply(t, NewState("i"), openRec("Fix", ""))
	refused(t, s, "a duplicate of nothing", closeRec(you, agentproto.IssueDuplicate))
	other := agentproto.Resource{Kind: agentproto.ResourceIssue, Device: "mini", ID: "j"}
	refused(t, s, "a session as the original", linkRec(you, session, agentproto.RelationDuplicateOf))
	refused(t, s, "a link to itself", linkRec(you, agentproto.Resource{Kind: agentproto.ResourceIssue, Device: "dev", ID: "i"}, agentproto.RelationRelated))
	apply(t, s, linkRec(you, other, agentproto.RelationDuplicateOf), closeRec(you, agentproto.IssueDuplicate),
		rec{Kind: agentproto.IssueRecordReopen, By: you, Reopen: &agentproto.IssueReopen{}})
	if got := s.View().Links[0].Relation; got != agentproto.RelationRelated {
		t.Errorf("after opening again the other task is %q", got)
	}
}

const list = "Steps\n\n- [ ] find it\n- [x] fix it\n\n```\n- [ ] not a box\n```\n1. [ ] test it\n"

// TestBoxes: ticking a box changes only its mark, and a box that moved is
// still found by its text.
func TestBoxes(t *testing.T) {
	s := apply(t, NewState("i"), openRec("Fix", list))
	if v := s.View(); v.Boxes != 3 || v.Ticked != 1 {
		t.Fatalf("%d of %d boxes ticked", v.Ticked, v.Boxes)
	}
	tick := func(by agentproto.IssueAuthor, index int, text string, on bool) rec {
		return rec{Kind: agentproto.IssueRecordBox, By: by, Box: &agentproto.IssueBox{Index: index, Text: text, On: on}}
	}
	apply(t, s, tick(chat, 0, "test it", true))
	if got, want := s.View().Description, strings.Replace(list, "1. [ ]", "1. [x]", 1); got != want {
		t.Errorf("description = %q, want %q", got, want)
	}
	refused(t, s, "a box that is not there", tick(you, 0, "not a box", true))
	refused(t, s, "ticking a ticked box", tick(you, 1, "fix it", true))
}

// TestAChatWritesItsOwnTask: an agent writes the title and the description of the
// task its chat works on, and of no other.
func TestAChatWritesItsOwnTask(t *testing.T) {
	write := func(by agentproto.IssueAuthor, title string) rec {
		return rec{Kind: agentproto.IssueRecordEdit, By: by, Edit: &agentproto.IssueEdit{Title: ptr(title), Description: ptr("What we agreed")}}
	}
	s := apply(t, NewState("i"), openRec("Fix", ""))
	refused(t, s, "writing a task the chat does not work on", write(chat, "Fix the crash"))
	apply(t, s, linkRec(chat, agentproto.Resource{Kind: agentproto.ResourceSession, Device: chat.Device, ID: chat.ID}, agentproto.RelationWorksOn), write(chat, "Fix the crash"))
	if v := s.View(); v.Title != "Fix the crash" || v.Description != "What we agreed" {
		t.Errorf("the chat wrote %q, %q", v.Title, v.Description)
	}
	other := chat
	other.ID = "s9"
	refused(t, s, "another chat writing", write(other, "Mine"))
}

// TestProposal: the user accepts what an agent proposed as it is, or edited;
// one that is older than the text it changes is accepted only edited.
func TestProposal(t *testing.T) {
	propose := rec{Kind: agentproto.IssueRecordProposal, By: chat, Proposal: &agentproto.IssueProposal{Action: agentproto.ProposalMake, Title: ptr("Fix the crash at sign-in")}}
	answer := func(by agentproto.IssueAuthor, id, action string, title *string) rec {
		return rec{Kind: agentproto.IssueRecordProposal, By: by, Proposal: &agentproto.IssueProposal{ID: id, Action: action, Title: title}}
	}
	s := apply(t, NewState("i"), openRec("Fix", ""), propose)
	if v := s.View(); v.Title != "Fix" || v.ProposalCount != 1 {
		t.Fatalf("a proposal changed the task: %+v", v.IssueSummary)
	}
	refused(t, s, "an agent accepting", answer(chat, "p2", agentproto.ProposalAccept, nil))
	apply(t, s, answer(you, "p2", agentproto.ProposalAccept, nil))
	if v := s.View(); v.Title != "Fix the crash at sign-in" || v.ProposalCount != 0 {
		t.Errorf("accepted: %+v", v.IssueSummary)
	}
	apply(t, s, propose, rec{Kind: agentproto.IssueRecordEdit, By: you, Edit: &agentproto.IssueEdit{Title: ptr("Mine")}})
	if !s.View().Proposals[0].Outdated {
		t.Error("the proposal is older than the title")
	}
	refused(t, s, "accepting an outdated proposal", answer(you, "p4", agentproto.ProposalAccept, nil))
	apply(t, s, answer(you, "p4", agentproto.ProposalAccept, ptr("Both")))
	if got := s.View().Title; got != "Both" {
		t.Errorf("title = %q", got)
	}
}

// TestUndoTakesBackWhatTheSessionWrote: undoing a link takes back what the chat
// wrote after it, and nothing of anybody else's.
func TestUndoTakesBackWhatTheSessionWrote(t *testing.T) {
	commit := agentproto.Resource{Kind: agentproto.ResourceCommit, Device: "dev", ID: "abc"}
	shared := agentproto.Resource{Kind: agentproto.ResourceCommit, Device: "dev", ID: "def"}
	found := func(r agentproto.Resource, via ...string) rec {
		l := linkRec(kong, r, agentproto.RelationProduced)
		l.Link.Via = via
		return l
	}
	tick := func(by agentproto.IssueAuthor, text string) rec {
		return rec{Kind: agentproto.IssueRecordBox, By: by, Box: &agentproto.IssueBox{Text: text, On: true}}
	}
	s := apply(t, NewState("i"), openRec("Fix", list), stageRec(you, agentproto.IssueStagePlan), commentRec(you, "mine"))
	want := s.View()
	apply(t, s, linkRec(you, session, agentproto.RelationWorksOn))
	link := s.View().Links[0].LinkID
	apply(t, s,
		stageRec(chat, agentproto.IssueStageBuild), stageRec(chat, agentproto.IssueStageTest),
		commentRec(chat, "I did it"), tick(chat, "find it"), tick(you, "test it"),
		found(commit, SessionVia("dev", "s1")),
		found(shared, SessionVia("dev", "s1")), found(shared, SessionVia("mini", "s2")),
		rec{Kind: agentproto.IssueRecordCheck, By: kong, Check: &agentproto.IssueCheck{Device: "dev", SessionID: "s1", Command: "go test"}},
		rec{Kind: agentproto.IssueRecordUnlink, By: you, Unlink: &agentproto.IssueUnlink{LinkID: link, Undo: true}},
	)
	got := s.View()
	if got.Stage != agentproto.IssueStagePlan || len(got.Comments) != 1 || len(got.Checks) != 0 {
		t.Errorf("stage %q, %d comments, %d checks", got.Stage, len(got.Comments), len(got.Checks))
	}
	if want := strings.Replace(want.Description, "1. [ ]", "1. [x]", 1); got.Description != want {
		t.Errorf("description = %q, want %q", got.Description, want)
	}
	if len(got.Links) != 1 || got.Links[0].ID != "def" || !reflect.DeepEqual(got.Links[0].Via, []string{"mini/s2"}) {
		t.Errorf("links = %+v", got.Links)
	}
}

// TestUndoTakesBackTheText: with the link, the title, description, priority, and
// labels that the chat wrote go too. What the user did in them stays.
func TestUndoTakesBackTheText(t *testing.T) {
	edit := func(by agentproto.IssueAuthor, e agentproto.IssueEdit) rec {
		return rec{Kind: agentproto.IssueRecordEdit, By: by, Edit: &e}
	}
	s := apply(t, NewState("i"), openRec("Fix", "It crashes.\n- [ ] find it"),
		edit(you, agentproto.IssueEdit{Labels: &[]string{"bug", "web"}}), linkRec(you, session, agentproto.RelationWorksOn))
	link := s.View().Links[0].LinkID
	apply(t, s,
		edit(chat, agentproto.IssueEdit{Title: ptr("Other"), Description: ptr("Other work.\n- [ ] find it"), Priority: ptr("low"), Labels: &[]string{"docs"}}),
		edit(chat, agentproto.IssueEdit{Title: ptr("Other again"), Description: ptr("More of it.\n- [ ] find it")}),
		rec{Kind: agentproto.IssueRecordBox, By: you, Box: &agentproto.IssueBox{Text: "find it", On: true}},
		edit(you, agentproto.IssueEdit{Priority: ptr("high")}),
		rec{Kind: agentproto.IssueRecordUnlink, By: you, Unlink: &agentproto.IssueUnlink{LinkID: link, Undo: true}},
	)
	got := s.View()
	if got.Title != "Fix" || got.Description != "It crashes.\n- [x] find it" || got.Priority != "high" || !reflect.DeepEqual(got.Labels, []string{"bug", "web"}) {
		t.Errorf("after the undo: %q, %q, %q, %q", got.Title, got.Description, got.Priority, got.Labels)
	}
}

// TestLinkOutlivesItsResource: what a resource last looked like stays when it
// is gone, and older news does not undo newer.
func TestLinkOutlivesItsResource(t *testing.T) {
	s := apply(t, NewState("i"), openRec("Fix", ""), linkRec(kong, session, agentproto.RelationWorksOn),
		seenRec("l2", agentproto.ResourceSeen{Title: "Fix the crash", State: agentproto.SeenWaiting, Note: "Which one?", SeenAtMs: 5000}))
	refused(t, s, "older news", seenRec("l2", agentproto.ResourceSeen{Title: "Old", SeenAtMs: 4000}))
	refused(t, s, "the same news", seenRec("l2", agentproto.ResourceSeen{Title: "Fix the crash", State: agentproto.SeenWaiting, Note: "Which one?", SeenAtMs: 6000}))
	apply(t, s, seenRec("l2", agentproto.ResourceSeen{State: agentproto.SeenGone, SeenAtMs: 7000}))
	if l := s.View().Links[0]; l.State != agentproto.SeenGone || l.Title != "Fix the crash" || l.SeenAtMs != 7000 {
		t.Errorf("a gone chat: %+v", l.ResourceSeen)
	}
	if n := len(s.View().Timeline); n != 2 {
		t.Errorf("%d lines in the timeline; a chat's state is not one", n)
	}
}

// TestResourceKey: a commit is the same wherever it is seen, and a branch in
// every copy of its repository.
func TestResourceKey(t *testing.T) {
	r := func(kind, device, repo, id string) string {
		return agentproto.Resource{Kind: kind, Device: device, Repo: repo, ID: id}.Key()
	}
	if r(agentproto.ResourceCommit, "a", "", "x") != r(agentproto.ResourceCommit, "b", "github.com/o/r", "x") {
		t.Error("one commit has two keys")
	}
	if r(agentproto.ResourceBranch, "a", "github.com/o/r", "main") != r(agentproto.ResourceBranch, "", "github.com/o/r", "main") {
		t.Error("one branch has two keys")
	}
	if r(agentproto.ResourceBranch, "a", "", "main") == r(agentproto.ResourceBranch, "b", "", "main") ||
		r(agentproto.ResourceSession, "a", "", "x") == r(agentproto.ResourceSession, "b", "", "x") {
		t.Error("two resources share a key")
	}
}

// genRecord draws a record that may or may not be allowed.
func genRecord(t *rapid.T) rec {
	text := func(name string) string {
		return rapid.SampledFrom([]string{"", "one", "two\n- [ ] a\n- [x] b", "- [ ] a\n- [ ] a"}).Draw(t, name)
	}
	opt := func(name, v string) *string {
		if rapid.Bool().Draw(t, "has "+name) {
			return &v
		}
		return nil
	}
	quote := func() *agentproto.IssueQuote {
		if rapid.Bool().Draw(t, "said") {
			return said
		}
		return nil
	}
	ref := func(prefix string) string {
		return prefix + rapid.SampledFrom([]string{"2", "3", "4", "5", "6"}).Draw(t, "ref")
	}
	r := rec{
		By:     rapid.SampledFrom([]agentproto.IssueAuthor{you, you, chat, chat2, kong}).Draw(t, "by"),
		Change: rapid.SampledFrom([]string{"", "x", "y"}).Draw(t, "change"),
		Kind: rapid.SampledFrom([]string{
			agentproto.IssueRecordOpen, agentproto.IssueRecordEdit, agentproto.IssueRecordComment, agentproto.IssueRecordBox,
			agentproto.IssueRecordLink, agentproto.IssueRecordLink, agentproto.IssueRecordUnlink, agentproto.IssueRecordSeen,
			agentproto.IssueRecordCheck, agentproto.IssueRecordProposal, agentproto.IssueRecordClose, agentproto.IssueRecordReopen,
			agentproto.IssueRecordDelete, agentproto.IssueRecordRestore, agentproto.IssueRecordMoved,
		}).Draw(t, "kind"),
	}
	switch r.Kind {
	case agentproto.IssueRecordOpen:
		r.Open = &agentproto.IssueOpen{Number: 1, Title: text("title")}
	case agentproto.IssueRecordEdit:
		r.Edit = &agentproto.IssueEdit{
			Title: opt("title", text("title")), Description: opt("description", text("description")),
			Stage: opt("stage", text("stage")), Priority: opt("priority", agentproto.IssuePriorityHigh),
		}
	case agentproto.IssueRecordComment:
		r.Comment = &agentproto.IssueComment{Text: opt("text", text("text")), Said: quote(), Removed: rapid.Bool().Draw(t, "removed")}
		if rapid.Bool().Draw(t, "old") {
			r.Comment.ID = ref("c")
		}
		if rapid.Bool().Draw(t, "decides") {
			r.Comment.Decision = ptr(rapid.Bool().Draw(t, "decision"))
		}
	case agentproto.IssueRecordBox:
		r.Box = &agentproto.IssueBox{Index: rapid.IntRange(-1, 3).Draw(t, "index"), Text: rapid.SampledFrom([]string{"a", "b", "c"}).Draw(t, "box"), On: rapid.Bool().Draw(t, "on")}
	case agentproto.IssueRecordLink:
		r.Link = &agentproto.ResourceLink{
			Resource: rapid.SampledFrom([]agentproto.Resource{
				session, request, {Kind: agentproto.ResourceIssue, Device: "dev", ID: "j"}, {Kind: agentproto.ResourceCommit, Device: "dev", ID: "abc"}, {Kind: "ship", ID: "x"},
			}).Draw(t, "resource"),
			Relation:        rapid.SampledFrom([]string{agentproto.RelationWorksOn, agentproto.RelationProduced, agentproto.RelationDuplicateOf, agentproto.RelationRelated}).Draw(t, "relation"),
			CloseWhenMerged: rapid.Bool().Draw(t, "rule"),
			Said:            quote(),
		}
		if rapid.Bool().Draw(t, "via") {
			r.Link.Via = []string{SessionVia("dev", "s1")}
		}
	case agentproto.IssueRecordUnlink:
		r.Unlink = &agentproto.IssueUnlink{LinkID: ref("l"), Undo: rapid.Bool().Draw(t, "undo")}
	case agentproto.IssueRecordSeen:
		r.Seen = &agentproto.IssueSeen{LinkID: ref("l"), ResourceSeen: agentproto.ResourceSeen{
			Title: text("title"), State: rapid.SampledFrom([]string{agentproto.SeenRunning, agentproto.SeenMerged, agentproto.SeenGone}).Draw(t, "state"),
		}}
	case agentproto.IssueRecordCheck:
		r.Check = &agentproto.IssueCheck{Device: "dev", SessionID: "s1", Command: text("command")}
	case agentproto.IssueRecordProposal:
		r.Proposal = &agentproto.IssueProposal{
			Action: rapid.SampledFrom([]string{agentproto.ProposalMake, agentproto.ProposalAccept, agentproto.ProposalReject, "eat"}).Draw(t, "action"),
			ID:     ref("p"), Title: opt("title", text("title")), Description: opt("description", text("description")),
		}
	case agentproto.IssueRecordClose:
		r.Close = &agentproto.IssueClose{
			As:   rapid.SampledFrom([]string{agentproto.IssueCompleted, agentproto.IssueNotPlanned, agentproto.IssueDuplicate, "lost"}).Draw(t, "as"),
			Said: quote(), LinkID: ref("l"),
		}
	case agentproto.IssueRecordReopen:
		r.Reopen = &agentproto.IssueReopen{Said: quote()}
	case agentproto.IssueRecordDelete:
		r.Delete = &agentproto.IssueDelete{Said: quote()}
	case agentproto.IssueRecordRestore:
		r.Restore = &agentproto.IssueRestore{}
	case agentproto.IssueRecordMoved:
		r.Moved = &agentproto.IssueMoved{
			From: "dev", To: rapid.SampledFrom([]string{"dev", "mini"}).Draw(t, "to"), Number: rapid.Int64Range(0, 9).Draw(t, "number"),
		}
	}
	return r
}

// TestProp_SameRecordsSameTask: whatever comes in, the records that were
// allowed give the same task again, also after they were written down and read
// back; a refused one changes nothing; and a deleted task comes back whole.
func TestProp_SameRecordsSameTask(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		s := NewState("i")
		var kept []rec
		at := int64(1000)
		add := func(r rec) error {
			at += rapid.Int64Range(0, 5000).Draw(rt, "wait")
			r.Seq, r.AtMs = s.LastSeq()+1, at
			next := s.Clone()
			if err := next.Apply(r); err != nil {
				return err
			}
			s = next
			row, err := EncodeRecord(r)
			if err != nil {
				rt.Fatal(err)
			}
			back, err := DecodeRecord(row)
			if err != nil {
				rt.Fatal(err)
			}
			kept = append(kept, back)
			return nil
		}
		if err := add(openRec("Fix", list)); err != nil {
			rt.Fatal(err)
		}
		for range rapid.IntRange(1, 40).Draw(rt, "records") {
			before, _ := json.Marshal(s.View())
			err := add(genRecord(rt))
			after, _ := json.Marshal(s.View())
			if err != nil && string(before) != string(after) {
				rt.Fatalf("a refused record (%v) changed the task:\n%s\n%s", err, before, after)
			}
		}
		again, err := Replay("i", kept)
		if err != nil {
			rt.Fatal(err)
		}
		want, _ := json.Marshal(s.View())
		got, _ := json.Marshal(again.View())
		if string(want) != string(got) {
			rt.Fatalf("the same records give\n%s\nand\n%s", want, got)
		}

		if s.deletedMs != 0 {
			return
		}
		whole := s.View()
		if err := add(rec{Kind: agentproto.IssueRecordDelete, By: you, Delete: &agentproto.IssueDelete{}}); err != nil {
			rt.Fatal(err)
		}
		if err := add(stageRec(you, "late")); !errors.Is(err, ErrDeleted) {
			rt.Fatalf("a deleted task took a change: %v", err)
		}
		if err := add(rec{Kind: agentproto.IssueRecordRestore, By: you, Restore: &agentproto.IssueRestore{}}); err != nil {
			rt.Fatal(err)
		}
		back := s.View()
		back.LastSeq, back.UpdatedAtMs, back.Timeline = whole.LastSeq, whole.UpdatedAtMs, whole.Timeline
		if !reflect.DeepEqual(whole, back) {
			rt.Fatalf("restored:\n%+v\nwant\n%+v", back, whole)
		}
	})
}
