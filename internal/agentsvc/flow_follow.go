//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// A run lives with its project, and the chat or the Bot it belongs to may be on
// another computer (docs/specs/workflows.md 8.1). That one is told of every
// change in how the run stands and keeps the last word of it, so the chat and
// the Bot know their runs also while the run's computer is off. What they do to
// a run is done there.

// flowStands is how a run here stands, for the chat or the Bot it belongs to.
// news says that they are to hear of it now.
func (s *Service) flowStands(sum agentproto.FlowSummary, news bool) agentproto.FlowStands {
	out := agentproto.FlowStands{Flow: sum, News: news}
	if sum.EndedAtMs < 0 {
		return out
	}
	f, err := s.Flows().Flow(sum.ID)
	if err != nil {
		return out
	}
	out.Branch, out.InWords = f.Branch, flowInWords(f)
	if f.State == sum.State {
		// It may have gone on by now, and asks nothing any more.
		out.Node, out.Answers = flowAsks(f)
	}
	if news && sum.Owner.Kind == agentproto.FlowOwnerBot {
		out.Digest = flowDigest(f)
	}
	return out
}

// tellFollower tells the computer of the chat or the Bot a run here belongs to
// how the run stands, when that changed. It does not wait.
func (s *Service) tellFollower(home string, sum agentproto.FlowSummary, news bool) {
	stands := strings.Join([]string{sum.State, strings.Join(sum.At, "\n"), sum.Asks, sum.Why, sum.EndedHow, sum.EndName, sum.Owner.Task.ID}, "\x00")
	flows := &s.sched.flows
	flows.mu.Lock()
	same := flows.stood[sum.ID] == stands
	if flows.stood == nil {
		flows.stood = map[string]string{}
	}
	flows.stood[sum.ID] = stands
	if sum.EndedAtMs < 0 {
		same = false
		delete(flows.stood, sum.ID)
	}
	flows.mu.Unlock()
	if same && !news {
		return
	}
	s.issues.work.run(&s.sched.schedWG, "flow-chat/"+sum.ID, func() {
		s.noteOwner(home, agentproto.PeerNoteFlowStands, s.flowStands(sum, news))
	})
}

// applyFlowStands hears from another computer how a run there stands that
// belongs to a chat or a Bot here.
func (s *Service) applyFlowStands(ctx context.Context, from string, n agentproto.FlowStands) error {
	n.Flow.Home, n.Flow.Owner.Device = from, ""
	if n.Flow.EndedAtMs < 0 {
		return s.forgetFollowedFlow(n.Flow)
	}
	if n.Said != nil {
		return s.passFlowSaid(ctx, n)
	}
	if !s.hasFlowOwner(n.Flow.Owner) {
		return nil
	}
	flows := &s.sched.flows
	news := flowNews(n.Flow)
	flows.mu.Lock()
	// A note can come twice.
	told := flows.told[n.Flow.ID] == news
	switch {
	case news == "":
		delete(flows.told, n.Flow.ID)
	case n.News:
		if flows.told == nil {
			flows.told = map[string]string{}
		}
		flows.told[n.Flow.ID] = news
	}
	flows.mu.Unlock()
	if err := s.keepFollowedFlow(n); err != nil {
		return err
	}
	if n.News && !told {
		s.issues.work.run(&s.sched.schedWG, "flow-chat/"+n.Flow.ID, func() { s.hearOfFlow(n) })
	}
	return nil
}

// hasFlowOwner reports whether the chat or the Bot of a run is here.
func (s *Service) hasFlowOwner(o agentproto.FlowOwner) bool {
	switch o.Kind {
	case agentproto.FlowOwnerChat:
		_, _, ok := s.store.FindSessionAny(o.ID)
		return ok
	case agentproto.FlowOwnerBot:
		_, ok := s.Bot(o.ID)
		return ok
	}
	return false
}

func (s *Service) keepFollowedFlow(n agentproto.FlowStands) error {
	n.News, n.Digest, n.InWords = false, "", ""
	body, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if err := s.db.SaveFlowFollowed(kongdb.FlowFollowedRow{FlowID: n.Flow.ID, BodyJSON: string(body), AtMs: n.Flow.UpdatedAtMs}); err != nil {
		return err
	}
	s.sched.flows.mu.Lock()
	if s.sched.flows.followed == nil {
		s.sched.flows.followed = map[string]agentproto.FlowStands{}
	}
	was := s.sched.flows.followed[n.Flow.ID].Flow
	s.sched.flows.followed[n.Flow.ID] = n
	s.sched.flows.mu.Unlock()
	s.flowWaitChanged(flowAsksUser(was), flowAsksUser(n.Flow))
	return nil
}

func (s *Service) forgetFollowedFlow(sum agentproto.FlowSummary) error {
	if err := s.db.ForgetFlowFollowed(sum.ID); err != nil {
		return err
	}
	s.sched.flows.mu.Lock()
	was := s.sched.flows.followed[sum.ID].Flow
	delete(s.sched.flows.followed, sum.ID)
	delete(s.sched.flows.told, sum.ID)
	s.sched.flows.mu.Unlock()
	s.flowWaitChanged(flowAsksUser(was), false)
	return nil
}

// readFollowedFlows reads the last word of the runs on other computers.
func (s *Service) readFollowedFlows() error {
	rows, err := s.db.ListFlowsFollowed()
	if err != nil {
		return err
	}
	followed := make(map[string]agentproto.FlowStands, len(rows))
	for _, r := range rows {
		var n agentproto.FlowStands
		if json.Unmarshal([]byte(r.BodyJSON), &n) == nil {
			followed[r.FlowID] = n
		}
	}
	s.sched.flows.mu.Lock()
	s.sched.flows.followed = followed
	s.sched.flows.mu.Unlock()
	return nil
}

// followedFlow is the last word of a run on another computer.
func (s *Service) followedFlow(id string) (agentproto.FlowStands, bool) {
	s.sched.flows.mu.Lock()
	defer s.sched.flows.mu.Unlock()
	n, ok := s.sched.flows.followed[id]
	return n, ok
}

// stands is how a run of a chat or a Bot here stands, wherever it is.
func (s *Service) stands(sum agentproto.FlowSummary) agentproto.FlowStands {
	if s.otherDevice(sum.Home) == "" {
		return s.flowStands(sum, false)
	}
	n, ok := s.followedFlow(sum.ID)
	if !ok {
		n.Flow = sum
	}
	return n
}

// flowsOf are the runs of a chat or a Bot here, wherever they are, the last
// changed first.
func (s *Service) flowsOf(kind, id string) []agentproto.FlowSummary {
	mod := s.Flows()
	if mod == nil || id == "" {
		return nil
	}
	out := mod.OfOwner(kind, "", id)
	s.sched.flows.mu.Lock()
	for _, n := range s.sched.flows.followed {
		if n.Flow.Owner.Kind == kind && n.Flow.Owner.ID == id {
			out = append(out, n.Flow)
		}
	}
	s.sched.flows.mu.Unlock()
	slices.SortFunc(out, func(a, b agentproto.FlowSummary) int {
		return cmp.Or(cmp.Compare(b.UpdatedAtMs, a.UpdatedAtMs), strings.Compare(a.ID, b.ID))
	})
	return out
}

// flowPlace says where a run is when that is not here, to go behind its name.
func (s *Service) flowPlace(sum agentproto.FlowSummary) string {
	if at := s.otherDevice(sum.Home); at != "" {
		return " on " + s.computerName(at)
	}
	return ""
}

// flowAsksUser reports whether a run of a chat waits for the user.
func flowAsksUser(sum agentproto.FlowSummary) bool {
	return sum.Owner.Kind == agentproto.FlowOwnerChat && sum.State == agentproto.FlowWaiting && sum.EndedAtMs == 0
}

// flowsWaiting counts, for each chat here, the runs it started that wait for
// the user, wherever they are. The list of chats shows them.
func (s *Service) flowsWaiting() map[string]int {
	mod := s.Flows()
	if mod == nil {
		return nil
	}
	out := map[string]int{}
	for _, sum := range mod.Flows() {
		if flowAsksUser(sum) && s.otherDevice(sum.Owner.Device) == "" {
			out[sum.Owner.ID]++
		}
	}
	s.sched.flows.mu.Lock()
	defer s.sched.flows.mu.Unlock()
	for _, n := range s.sched.flows.followed {
		if flowAsksUser(n.Flow) {
			out[n.Flow.Owner.ID]++
		}
	}
	return out
}

// flowWaitChanged tells the apps when a run of a chat here began or stopped to
// wait for the user.
func (s *Service) flowWaitChanged(was, is bool) {
	if was != is {
		s.issues.work.run(&s.sched.schedWG, "flows-waiting", func() { s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot()) })
	}
}

// hasUnfinishedFlow reports whether a chat follows a run that is not over.
func (s *Service) hasUnfinishedFlow(sessionID string) bool {
	return slices.ContainsFunc(s.flowsOf(agentproto.FlowOwnerChat, sessionID), func(sum agentproto.FlowSummary) bool { return sum.State != agentproto.FlowOver })
}
