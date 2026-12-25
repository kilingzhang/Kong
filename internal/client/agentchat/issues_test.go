package agentchat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"

	"pgregory.net/rapid"
)

// issuesTestHost keeps tasks on several computers and answers calls when the
// test says so. A computer "x" has the host ID "id-x".
type issuesTestHost struct {
	hosts  map[string]bool // in reach or not
	issues map[string]map[string]agentproto.Issue
	made   map[string]string // the task of a change that was applied
	saved  map[string][]agentproto.IssueSummary
	calls  []string
	refuse error
	// held are the calls and the answers on their way, when holding.
	holding bool
	held    []func()
}

func newIssuesTestHost(sids ...string) *issuesTestHost {
	h := &issuesTestHost{hosts: map[string]bool{}, issues: map[string]map[string]agentproto.Issue{}, made: map[string]string{}, saved: map[string][]agentproto.IssueSummary{}}
	for _, sid := range sids {
		h.hosts[sid], h.issues[sid] = true, map[string]agentproto.Issue{}
	}
	return h
}

func (h *issuesTestHost) NormalizeServerID(id string) string { return cmp.Or(id, localServerID) }
func (h *issuesTestHost) SplitServerEntityID(id string) (string, string) {
	if sid, raw, ok := strings.Cut(strings.TrimPrefix(id, "@"), "/"); ok {
		return sid, raw
	}
	return localServerID, id
}
func (h *issuesTestHost) ServerIDForDevice(id string) string   { return strings.TrimPrefix(id, "id-") }
func (h *issuesTestHost) HasControlBackendFor(sid string) bool { return h.hosts[sid] }
func (h *issuesTestHost) HasServer(sid string) bool            { _, ok := h.hosts[sid]; return ok }
func (h *issuesTestHost) RunAgentRPC(fn func())                { h.PostUIUpdate(fn) }
func (h *issuesTestHost) InvalidateAllWindows()                {}
func (h *issuesTestHost) ServerIDs() (out []string) {
	for _, sid := range slices.Sorted(maps.Keys(h.hosts)) {
		if h.hosts[sid] {
			out = append(out, sid)
		}
	}
	return out
}
func (h *issuesTestHost) PostUIUpdate(fn func()) {
	if h.holding {
		h.held = append(h.held, fn)
		return
	}
	fn()
}
func (h *issuesTestHost) IssueResource(r agentproto.Resource) (agentproto.ResourceSeen, bool) {
	return agentproto.ResourceSeen{}, false
}
func (h *issuesTestHost) SaveIssues(sid string, all []agentproto.IssueSummary) { h.saved[sid] = all }

func (h *issuesTestHost) put(sid string, is agentproto.Issue) {
	is.Home, is.State = "id-"+sid, cmp.Or(is.State, agentproto.IssueOpenState)
	is.LastSeq = max(is.LastSeq, 1)
	h.issues[sid][is.ID] = is
}

func (h *issuesTestHost) CallServerNode(_ context.Context, sid, method string, params, out any) error {
	raw, _ := json.Marshal(params)
	h.calls = append(h.calls, sid+" "+method)
	mine := h.issues[sid]
	switch in := params.(type) {
	case agentproto.IssueListInput:
		o := out.(*agentproto.IssueListOutput)
		for _, id := range slices.Sorted(maps.Keys(mine)) {
			if id > in.After {
				// One a page, as the last one of a large answer.
				o.Issues, o.More = []agentproto.IssueSummary{mine[id].IssueSummary}, true
				return nil
			}
		}
	case agentproto.IssueGetInput:
		is, ok := mine[in.ID]
		if !ok {
			return errors.New("not found")
		}
		is.Timeline = slices.Clone(is.Timeline)
		out.(*agentproto.IssueOutput).Issue = is
	case agentproto.IssueChangeInput:
		if h.refuse != nil {
			return h.refuse
		}
		is, ok := mine[in.ID]
		if !ok {
			return errors.New("not found")
		}
		if is.MovedTo == "" && h.made[in.Change] == "" {
			h.made[in.Change] = in.ID
			for _, r := range in.Records {
				is = issueWith(is, r)
				is.LastSeq++
			}
			mine[in.ID] = is
		}
		out.(*agentproto.IssueOutput).Issue = is
	case agentproto.IssueSearchInput:
		for _, is := range mine {
			if strings.Contains(is.Description, in.Text) {
				o := out.(*agentproto.IssueSearchOutput)
				o.Found = append(o.Found, agentproto.IssueFound{IssueSummary: is.IssueSummary, Text: is.Description})
			}
		}
	default:
		return fmt.Errorf("no answer to %s %s", method, raw)
	}
	return nil
}

// move gives a task another home, as its old home does it.
func (h *issuesTestHost) move(id, from, to string) {
	is := h.issues[from][id]
	is.LastSeq++
	there := is
	there.Home, there.Number = "id-"+to, 100+is.Number
	h.issues[to][id] = there
	is.MovedTo = "id-" + to
	h.issues[from][id] = is
}

func setStage(stage string) agentproto.IssueRecord {
	return agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: &stage}}
}

func say(text string) agentproto.IssueRecord {
	return agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text}}
}

func TestTasksOfAllComputersInOneList(t *testing.T) {
	h := newIssuesTestHost(localServerID, "mini")
	h.put(localServerID, agentproto.Issue{IssueSummary: agentproto.IssueSummary{ID: "a", Number: 1, Title: "Here", UpdatedAtMs: 10}})
	h.put(localServerID, agentproto.Issue{IssueSummary: agentproto.IssueSummary{ID: "b", Number: 2, Title: "Moved away", UpdatedAtMs: 40}})
	h.put("mini", agentproto.Issue{IssueSummary: agentproto.IssueSummary{ID: "c", Number: 1, Title: "There", UpdatedAtMs: 20}})
	h.move("b", localServerID, "mini")
	c := NewIssuesController(h)
	names := func() (out []string) {
		for _, e := range c.All() {
			out = append(out, e.ServerID+" "+IssueNumber(e.Number))
		}
		return out
	}
	want := []string{"mini T-102", "mini T-1", localServerID + " T-1"}
	if got := names(); !slices.Equal(got, want) {
		t.Fatalf("tasks = %v, want %v", got, want)
	}

	// A computer that is only away keeps its tasks; one that is gone does not.
	h.hosts["mini"] = false
	if got := names(); !slices.Equal(got, want) {
		t.Errorf("with mini away the tasks are %v, want %v", got, want)
	}
	if e, _ := c.Get("c"); c.Reachable(e) {
		t.Error("a task of a computer that is away can be reached")
	}
	delete(h.hosts, "mini")
	c.rev++
	if got := names(); !slices.Equal(got, want[2:]) {
		t.Errorf("without mini the tasks are %v, want %v", got, want[2:])
	}
	if len(h.saved["mini"]) != 2 || len(h.saved[localServerID]) != 2 {
		t.Errorf("copies kept: %d of mini, %d here", len(h.saved["mini"]), len(h.saved[localServerID]))
	}
}

func TestAChangeShowsAtOnceAndGoesWhenRefused(t *testing.T) {
	h := newIssuesTestHost(localServerID)
	h.put(localServerID, agentproto.Issue{IssueSummary: agentproto.IssueSummary{ID: "a", Title: "One"}, Description: "- [ ] first\n- [ ] second"})
	c := NewIssuesController(h)
	c.Watch("a")
	e, _ := c.Get("a")

	h.holding = true
	c.Change("a", nil, setStage("build"))
	c.Change("a", nil, agentproto.IssueRecord{Kind: agentproto.IssueRecordBox, Box: &agentproto.IssueBox{Index: 1, Text: "second", On: true}}, say("Done with it"))
	whole, _ := e.Whole()
	if e.Stage != "build" || whole.Description != "- [ ] first\n- [x] second" || len(whole.Comments) != 1 || whole.Comments[0].Text != "Done with it" {
		t.Fatalf("before the answer: stage %q, %q, %d comments", e.Stage, whole.Description, len(whole.Comments))
	}
	h.holding = false
	for len(h.held) > 0 {
		next := h.held[0]
		h.held = h.held[1:]
		next()
	}
	whole, _ = e.Whole()
	if e.Stage != "build" || len(e.waiting) != 0 || len(whole.Comments) != 1 || whole.LastSeq != 4 {
		t.Fatalf("after the answer: stage %q, %d waiting, %d comments, record %d", e.Stage, len(e.waiting), len(whole.Comments), whole.LastSeq)
	}

	h.refuse = errors.New("refused")
	var got error
	c.Change("a", func(_ *IssueEntry, err error) { got = err }, setStage("test"))
	if got == nil || e.Stage != "build" {
		t.Errorf("a refused change left the stage at %q (%v)", e.Stage, got)
	}
	h.hosts[localServerID], h.refuse = false, nil
	c.Change("a", func(_ *IssueEntry, err error) { got = err }, setStage("test"))
	if !errors.Is(got, ErrIssueHomeAway) || e.Stage != "build" {
		t.Errorf("a change without its home: %v, stage %q", got, e.Stage)
	}
}

func TestSearchLooksIntoTasksOnTheirComputers(t *testing.T) {
	h := newIssuesTestHost(localServerID, "mini")
	h.put(localServerID, agentproto.Issue{IssueSummary: agentproto.IssueSummary{ID: "a", Number: 12, Title: "Login crashes"}})
	h.put("mini", agentproto.Issue{IssueSummary: agentproto.IssueSummary{ID: "b", Number: 3, Title: "Slow start"}, Description: "slow since the last login"})
	c := NewIssuesController(h)
	for text, want := range map[string]map[string]string{
		"login":     {"a": "", "b": "slow since the last login"},
		"t-12":      {"a": ""},
		"crashes  ": {"a": ""},
		"nothing":   {},
		"":          nil,
	} {
		if got, asking := c.Search(text); !maps.Equal(got, want) || asking {
			t.Errorf("search for %q finds %v (still asking: %v), want %v", text, got, asking, want)
		}
	}
}

// Whatever computers drop out, answer late, refuse, or give a task away, the
// store ends with what the homes have, and every change is told as taken or not.
func TestProp_TasksFollowTheirHomes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sids := []string{localServerID, "mini", "mac"}
		h := newIssuesTestHost(sids...)
		for i := range 4 {
			sid := rapid.SampledFrom(sids).Draw(t, "home")
			h.put(sid, agentproto.Issue{IssueSummary: agentproto.IssueSummary{ID: fmt.Sprint("i", i), Number: int64(i)}})
		}
		c := NewIssuesController(h)
		c.All()
		h.holding = true
		asked, told, taken := 0, 0, 0
		known := map[string]int64{}
		homeOf := func(id string) string {
			for sid, all := range h.issues {
				if is, ok := all[id]; ok && is.MovedTo == "" {
					return sid
				}
			}
			t.Fatalf("%s has no home", id)
			return ""
		}
		for range rapid.IntRange(1, 40).Draw(t, "steps") {
			id := fmt.Sprint("i", rapid.IntRange(0, 3).Draw(t, "task"))
			switch rapid.IntRange(0, 9).Draw(t, "step") {
			case 0:
				sid := rapid.SampledFrom(sids).Draw(t, "computer")
				h.hosts[sid] = !h.hosts[sid]
			case 1:
				if from, to := homeOf(id), rapid.SampledFrom(sids).Draw(t, "to"); from != to {
					h.move(id, from, to)
				}
			case 2:
				is := h.issues[homeOf(id)][id]
				raw, _ := json.Marshal(is.IssueSummary)
				if h.hosts[homeOf(id)] {
					c.HandleServerEvent(homeOf(id), raw)
				}
			case 3, 4:
				if _, ok := c.Get(id); !ok {
					continue
				}
				asked++
				c.Change(id, func(_ *IssueEntry, err error) {
					if told++; err == nil {
						taken++
					}
				}, setStage(rapid.SampledFrom([]string{"plan", "build", "test"}).Draw(t, "stage")), say(fmt.Sprint("comment ", asked)))
			case 5:
				c.Watch(id)
			default:
				if n := len(h.held); n > 0 {
					i := rapid.IntRange(0, n-1).Draw(t, "answer")
					next := h.held[i]
					h.held = slices.Delete(h.held, i, i+1)
					if h.refuse = nil; rapid.IntRange(0, 3).Draw(t, "refused") == 0 {
						h.refuse = errors.New("refused")
					}
					next()
					h.refuse = nil
				}
			}
			c.All()
			for sid, st := range c.servers {
				for id, e := range st.issues {
					if key := sid + id; e.sent.LastSeq < known[key] {
						t.Fatalf("%s went back from record %d to %d", key, known[key], e.sent.LastSeq)
					} else {
						known[key] = e.sent.LastSeq
					}
					whole, _ := e.Whole()
					if whole == nil {
						continue
					}
					if key := "read " + sid + id; e.read.LastSeq < known[key] {
						t.Fatalf("%s went back from record %d to %d", key, known[key], e.read.LastSeq)
					} else {
						known[key] = e.read.LastSeq
					}
					said := map[string]bool{}
					for _, cm := range whole.Comments {
						if said[cm.Text] {
							t.Fatalf("%q shows twice on %s", cm.Text, id)
						}
						said[cm.Text] = true
					}
				}
			}
		}
		// Everything is in reach again and every answer arrives.
		h.holding = false
		for _, sid := range sids {
			h.hosts[sid] = true
		}
		settleIssues(c, h)
		for id := range map[string]bool{"i0": true, "i1": true, "i2": true, "i3": true} {
			want := h.issues[homeOf(id)][id]
			c.Watch(id)
			e, ok := c.Get(id)
			if !ok || e.ServerID != homeOf(id) || e.Stage != want.Stage || e.LastSeq != want.LastSeq || len(e.waiting) != 0 {
				t.Fatalf("%s is %+v, want %+v", id, e, want.IssueSummary)
			}
			if whole, err := e.Whole(); err != nil || whole == nil || len(whole.Comments) != len(want.Comments) {
				t.Fatalf("%s reads as %+v (%v), want %d comments", id, whole, err, len(want.Comments))
			}
		}
		if told != asked || taken != len(h.made) {
			t.Fatalf("%d changes were made, %d told how they ended, %d as taken; the homes took %d", asked, told, taken, len(h.made))
		}
	})
}

// settleIssues delivers what is held and has every computer asked again, as
// after a reconnect.
func settleIssues(c *IssuesController, h *issuesTestHost) {
	for len(h.held) > 0 {
		answer := h.held[0]
		h.held = h.held[1:]
		answer()
	}
	for _, st := range c.servers {
		st.connected = false
	}
	c.All()
}
