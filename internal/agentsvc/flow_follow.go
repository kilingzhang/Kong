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
	stands := strings.Join([]string{sum.State, strings.Join(sum.At, "\n"), sum.Asks, sum.Why, sum.EndedHow, sum.EndName, sum.Owner.Task.ID, sum.Steps}, "\x00")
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
	s.flowListedChanged(flowListed(was), flowListed(n.Flow))
	if n.Flow.State == agentproto.FlowOver {
		s.sweepHelpersSoon() // the chat may have waited for nothing else
	}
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
	s.flowListedChanged(flowListed(was), "")
	s.sweepHelpersSoon()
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

// chatFlows is what the list of chats shows of the runs started in a chat: how
// many wait for the user, and how far the one is that changed last.
type chatFlows struct {
	waiting int
	steps   string
	at      int64
}

func (f *chatFlows) add(sum agentproto.FlowSummary) {
	if flowAsksUser(sum) {
		f.waiting++
	}
	if sum.UpdatedAtMs >= f.at {
		f.steps, f.at = sum.Steps, sum.UpdatedAtMs
	}
}

// flowsUnderWay are the runs that are not over of each chat here, wherever they
// are. A run here that waits for the user and has no chat or Bot to tell them is
// shown on the newest of its own chats among sessions.
func (s *Service) flowsUnderWay(sessions []agentproto.Session) map[string]chatFlows {
	mod := s.Flows()
	if mod == nil {
		return nil
	}
	out := map[string]chatFlows{}
	alone := map[string]*agentproto.Session{}
	add := func(sum agentproto.FlowSummary) {
		if sum.Owner.Kind == agentproto.FlowOwnerChat && flowListed(sum) != "" {
			f := out[sum.Owner.ID]
			f.add(sum)
			out[sum.Owner.ID] = f
		}
	}
	for _, sum := range mod.Unfinished() {
		if s.otherDevice(sum.Owner.Device) == "" {
			add(sum)
		}
		if !sum.Owner.HasChat() && flowNeedsUser(sum) {
			alone[sum.ID] = nil
		}
	}
	if len(alone) > 0 {
		for i := range sessions {
			sess := &sessions[i]
			seat := sess.Schedulers.Flow
			if seat == nil || seat.Home != "" {
				continue
			}
			if last, ok := alone[seat.Flow]; ok && (last == nil || sess.CreatedAt >= last.CreatedAt) {
				alone[seat.Flow] = sess
			}
		}
		for _, sess := range alone {
			if sess != nil {
				f := out[sess.ID]
				f.waiting++
				out[sess.ID] = f
			}
		}
	}
	s.sched.flows.mu.Lock()
	defer s.sched.flows.mu.Unlock()
	for _, n := range s.sched.flows.followed {
		add(n.Flow)
	}
	return out
}

// flowListed is what the list of chats shows of a run: how far the run of a chat
// is, and of one without a chat or a Bot only that it waits for the user. It is
// "" for one that is over.
func flowListed(sum agentproto.FlowSummary) string {
	switch {
	case sum.State == agentproto.FlowOver || sum.EndedAtMs != 0:
		return ""
	case !sum.Owner.HasChat():
		if flowNeedsUser(sum) {
			return "waits"
		}
		return ""
	case sum.Owner.Kind != agentproto.FlowOwnerChat:
		return ""
	case flowAsksUser(sum):
		return "asks " + sum.Steps
	}
	return "runs " + sum.Steps
}

// flowListedChanged tells the apps when the list of chats shows a run
// differently.
func (s *Service) flowListedChanged(was, is string) {
	if was != is {
		s.issues.work.run(&s.sched.schedWG, "flows-listed", func() { s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot()) })
	}
}

// flowEnds hears of the records of a run here. Its chats can be put away once it
// is over.
func (s *Service) flowEnds(records []agentproto.FlowRecord) {
	if slices.ContainsFunc(records, func(r agentproto.FlowRecord) bool { return r.Kind == agentproto.FlowRecordEnd }) {
		s.sweepHelpersSoon()
	}
}

// hasUnfinishedFlow reports whether a chat follows a run that is not over.
func (s *Service) hasUnfinishedFlow(sessionID string) bool {
	return slices.ContainsFunc(s.flowsOf(agentproto.FlowOwnerChat, sessionID), func(sum agentproto.FlowSummary) bool { return sum.State != agentproto.FlowOver })
}
