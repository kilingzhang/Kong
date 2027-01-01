//go:build !ios && !android

package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
)

// A run stays on the computer of its project, and the session of a node lives
// on the computer that runs its agent (docs/specs/workflows.md 8.1). What a
// run does to a session goes through wakeChat and stopChat, and what it hears
// of one through turnStarts and turnOver, whichever computer the session is
// on. This file is the part in between when the two are not the same one.

// Link is the way to the user's other computers.
type Link interface {
	// Find is the ID of the computer a name or an ID means, "" for this one.
	Find(name string) (id string, err error)
	// Name is how the user knows a computer.
	Name(computer string) string
	// Reachable reports whether Kong's network reaches a computer now.
	Reachable(computer string) bool
	// Works tells whether a session there is in a turn, or a wake for it is
	// still on its way. known is false while this computer cannot tell.
	Works(computer, sessionID string) (works, known bool)
	// News and Report arrive also when the computer is off now, in order.
	News(computer string, news agentproto.FlowNews)
	Report(computer string, report agentproto.FlowReport)
	// Turn asks a run for its part of a turn of a session here, after it has
	// heard every report before. It is nil when the run has no work for it.
	Turn(ctx context.Context, computer string, sess agentproto.Session) (*agentproto.FlowTurn, error)
}

const (
	// awayFor is how long the computer of a session may be out of reach before
	// its node may be done elsewhere.
	awayFor = 30 * time.Minute
	// awayLook is how often Kong looks at a computer it waits for.
	awayLook = time.Minute
	// turnWait is how long the turn of a session waits for the computer of its
	// run, which its folder comes from too.
	turnWait = 30 * time.Second
)

var errNotStarted = errors.New("the Workflow runs are not open yet")

// seat is the run a session does a node of. device is the other computer the
// session lives on, "" for this one.
type seat struct{ flow, device string }

// chat is a session a node was given, with the agent it runs on.
type chat struct {
	agentproto.SessionRef
	agent string
}

// runElsewhere is the other computer that keeps the run a session here does a
// node of, or "".
func runElsewhere(s *agentproto.Session) string {
	if s == nil || s.Schedulers.Flow == nil {
		return ""
	}
	return s.Schedulers.Flow.Home
}

// sameChat reports whether ref is the session with that ID. Kong's session IDs
// are the same on no two computers.
func sameChat(ref *agentproto.SessionRef, sessionID string) bool {
	return ref != nil && ref.SessionID == sessionID
}

// computerOf is the other computer an agent runs on, or "" for this one.
func (m *Module) computerOf(who agentproto.FlowAgent) (string, error) {
	name := strings.TrimSpace(who.Computer)
	if name == "" {
		return "", nil
	}
	if m.link == nil {
		return "", errors.New("this Kong reaches no other computers")
	}
	return m.link.Find(name)
}

// away reports whether a computer is out of reach, and for how long Kong has
// seen it so.
func (m *Module) away(device string) (time.Duration, bool) {
	if device == "" || m.link == nil {
		return 0, false
	}
	reached := m.link.Reachable(device)
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if reached {
		delete(m.awaySince, device)
		return 0, false
	}
	since, ok := m.awaySince[device]
	if !ok {
		m.awaySince[device] = now
		return 0, true
	}
	return now.Sub(since), true
}

// tendAway looks after a visit whose computer is out of reach. The node waits;
// after a while the user is offered to have it done elsewhere, and Kong changes
// to another computer by itself only when the node names one for that
// (docs/specs/workflows.md 8.2). begun says that a session does it already.
func (m *Module) tendAway(ctx context.Context, st *flow.State, r *run, node agentproto.FlowNode, v agentproto.FlowVisit, device string, begun bool) (changed, away bool) {
	gone, away := m.away(device)
	if !away {
		return false, false
	}
	if gone >= awayFor {
		if head, ok := m.nextHead(st, node, v.Head); ok {
			m.changeHead(ctx, st, r, node, v, head, fmt.Sprintf("The computer of the session before, %s, has been out of reach for %d minutes.", m.link.Name(device), int(awayFor/time.Minute)))
			return true, true
		}
	}
	if begun && gone < awayFor {
		return false, true // it may be back in a moment
	}
	text := agentproto.FlowWhyComputer.Text(m.link.Name(device))
	if w := v.Wait; w != nil && w.For == agentproto.FlowWaitAway && w.Text == text {
		return false, true
	}
	return m.step(ctx, st, waitRec(v.ID, agentproto.FlowWaitAway, text, 0)), true
}

// nextHead is the next of the agents a node names, after the one at head, whose
// computer can be reached.
func (m *Module) nextHead(st *flow.State, node agentproto.FlowNode, head int) (next int, ok bool) {
	if node.Who == nil {
		return 0, false
	}
	for next = head + 1; next <= len(node.Who.Others); next++ {
		if at, err := m.computerOf(agentOf(st, node, next)); err == nil && (at == "" || m.link.Reachable(at)) {
			return next, true
		}
	}
	return 0, false
}

// watches says how soon a visit is looked at again because it waits for another
// computer, or a session there does it.
func (m *Module) watches(st *flow.State, r *run, v agentproto.FlowVisit) (time.Duration, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := v.Wait; w != nil && w.For == agentproto.FlowWaitAway && w.UntilMs == 0 {
		return awayLook, true
	}
	on := false
	for _, ref := range sessionsOf(st, v) {
		if ref.Device == "" {
			continue
		}
		if _, away := m.awaySince[ref.Device]; away || r.unsure[ref.SessionID] {
			return awayLook, true
		}
		on = true
	}
	return lookAgain, on
}

// sessionsOf are the sessions at work for a visit: its own, and those its
// script waits for.
func sessionsOf(st *flow.State, v agentproto.FlowVisit) []agentproto.SessionRef {
	var out []agentproto.SessionRef
	if v.Session != nil && v.Work == agentproto.FlowWorkStarted {
		out = append(out, *v.Session)
	}
	for _, step := range st.Steps(v.ID) {
		if step.Session != nil && step.Done == 0 {
			out = append(out, *step.Session)
		}
	}
	return out
}

// ComputerBack looks at the runs again when Kong reaches a computer it had
// lost: they may wait for it.
func (m *Module) ComputerBack(ctx context.Context) {
	for _, sum := range m.flows.Unfinished() {
		m.Look(ctx, sum.ID)
	}
}

// awayError says that a session cannot be started because its computer is out
// of reach. The node waits for it.
type awayError struct{ name string }

func (e awayError) Error() string { return agentproto.FlowWhyComputer.Text(e.name) }

// noChat is what a visit waits for when it could not be given a session.
func noChat(visit string, why agentproto.FlowWhy, err error) agentproto.FlowRecord {
	var away awayError
	if errors.As(err, &away) {
		return waitRec(visit, agentproto.FlowWaitAway, away.Error(), 0)
	}
	return waitRec(visit, agentproto.FlowWaitStuck, why.Text(err.Error()), 0)
}

// wakeChat starts a turn of a session of a run, wherever it lives. An error is
// one of a session here.
func (m *Module) wakeChat(ctx context.Context, ref agentproto.SessionRef, id, node, prompt string) error {
	if ref.Device != "" {
		if m.link == nil {
			return errors.New("this Kong reaches no other computers")
		}
		m.link.News(ref.Device, agentproto.FlowNews{SessionID: ref.SessionID, Flow: id, Node: node, Wake: prompt})
		return nil
	}
	if m.host == nil {
		return errors.New("this Kong starts no turns")
	}
	return m.host.WakeSession(context.WithoutCancel(ctx), ref.SessionID, prompt)
}

// stopChat ends the turn a session of a run is in.
func (m *Module) stopChat(ctx context.Context, ref agentproto.SessionRef, id string) {
	switch {
	case ref.Device != "" && m.link != nil:
		m.link.News(ref.Device, agentproto.FlowNews{SessionID: ref.SessionID, Flow: id, Stop: true})
	case ref.Device == "" && m.host != nil:
		_ = m.host.InterruptSession(ctx, ref.SessionID)
	}
}

// chatThere reports whether a session still exists. One on another computer is
// there until that computer says that it is not.
func (m *Module) chatThere(ref agentproto.SessionRef) bool {
	if ref.Device != "" {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.link != nil && !m.gone[ref.SessionID]
	}
	if m.host == nil {
		return false
	}
	sess, _, ok := m.host.FindSession(ref.SessionID)
	return ok && sess.ArchivedAt == nil
}

// working says whether a session is in a turn that the engine did not see
// start, or has work that goes on. Of a session on another computer it hears
// every turn; only after a restart it has to ask, once.
func (m *Module) working(r *run, ref agentproto.SessionRef) bool {
	if ref.Device == "" {
		sess, _, ok := m.host.FindSession(ref.SessionID)
		if !ok {
			return false
		}
		wh, has := m.host.(agentsvc.SessionWorkHost)
		return sess.Status == "running" || has && wh.SessionHasActiveWork(ref.SessionID)
	}
	m.mu.Lock()
	unsure := r.unsure[ref.SessionID]
	m.mu.Unlock()
	if !unsure {
		return false
	}
	works, known := m.link.Works(ref.Device, ref.SessionID)
	if !known {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(r.unsure, ref.SessionID)
	// How that turn ends is reported.
	r.inTurn[ref.SessionID] = works
	return works
}

// mayRun reports whether a session is in a turn or about to be, as far as the
// engine knows.
func (m *Module) mayRun(r *run, ref agentproto.SessionRef) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return r.inTurn[ref.SessionID] || r.woken[ref.SessionID] || r.unsure[ref.SessionID]
}

// NodeTurn is a run's part of a turn that starts on the computer from, or nil
// when the run has no work for the session. It names the files of this computer;
// the session's own has its agent see them by its own names.
func (m *Module) NodeTurn(ctx context.Context, from string, s *agentproto.Session) (*agentproto.FlowTurn, error) {
	if s == nil {
		return nil, nil
	}
	started, mine := m.spokenFor(from, s.ID)
	if !started {
		return nil, errNotStarted
	}
	if !mine {
		return nil, nil
	}
	text := m.turnStarts(context.WithoutCancel(ctx), s)
	if text == "" {
		return nil, nil
	}
	return &agentproto.FlowTurn{Brief: text}, nil
}

// spokenFor reports whether a session of the computer from has a seat here.
// Nobody speaks for a session of another computer.
func (m *Module) spokenFor(from, sessionID string) (started, mine bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at, ok := m.seats[sessionID]
	return m.started, ok && strings.EqualFold(at.device, from)
}

// TakeReport hears what the session of a node on the computer from did.
func (m *Module) TakeReport(ctx context.Context, from string, rep agentproto.FlowReport) error {
	started, mine := m.spokenFor(from, rep.SessionID)
	if !started {
		return errNotStarted // it comes again
	}
	if !mine {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	if t := rep.Turn; t != nil {
		out := agentsvc.TurnOutcome{TurnID: t.TurnID, Status: t.Status, ErrorText: t.Error, IsRateLimited: t.Limited, AssistantText: t.Said, Use: t.Use, DurationMs: t.WorkMs}
		if t.Changed {
			out.TouchedFiles = []string{"changed"}
		}
		m.turnOver(ctx, &agentproto.Session{ID: rep.SessionID}, out)
		return nil
	}
	m.mu.Lock()
	id := m.seats[rep.SessionID].flow
	r := m.runLocked(id)
	m.restLocked(r, rep.SessionID)
	if rep.Gone {
		m.gone[rep.SessionID] = true
	}
	m.mu.Unlock()
	m.Look(ctx, id)
	return nil
}

// ChatGone hears that a session of the computer from was archived or deleted.
func (m *Module) ChatGone(ctx context.Context, from, sessionID string) {
	_ = m.TakeReport(ctx, from, agentproto.FlowReport{SessionID: sessionID, Gone: true})
}

// restLocked forgets the turn, and the wake, of a session.
func (m *Module) restLocked(r *run, sessionID string) {
	r.inTurn[sessionID], r.woken[sessionID] = false, false
	delete(r.asked, sessionID)
	delete(r.unsure, sessionID)
}

// The part of a session here whose run is elsewhere.

// TakeNews does what a run on the computer from has for a session here.
func (m *Module) TakeNews(ctx context.Context, from string, n agentproto.FlowNews) error {
	if m.host == nil || m.link == nil {
		return errNotStarted
	}
	sess, _, ok := m.host.FindSession(n.SessionID)
	if !ok || sess.ArchivedAt != nil {
		if n.Over {
			return nil // it is away already
		}
		m.link.Report(from, agentproto.FlowReport{SessionID: n.SessionID, Flow: n.Flow, Gone: true})
		return nil
	}
	if !strings.EqualFold(sess.ProjectHost, from) {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	if n.Stop {
		m.mu.Lock()
		m.dropped[n.SessionID]++ // a wake that has started no turn yet starts none
		m.mu.Unlock()
		busy := m.busyHere(sess)
		_ = m.host.InterruptSession(ctx, n.SessionID) // also a turn that is about to begin
		if !busy {
			// Nothing ends, so nothing would be reported.
			m.link.Report(from, agentproto.FlowReport{SessionID: n.SessionID, Flow: n.Flow, Lost: true})
		}
		return nil
	}
	seat := agentproto.FlowSeat{Home: from, Flow: n.Flow, Node: n.Node, Over: n.Over}
	if at := sess.Schedulers.Flow; at != nil && at.Flow == n.Flow {
		seat.Schedule = at.Schedule
		if n.Over {
			seat.Node = at.Node
		}
	}
	if at := sess.Schedulers.Flow; at == nil || *at != seat {
		if _, err := m.host.UpdateSession(n.SessionID, func(s *agentproto.Session) { s.Schedulers.Flow = &seat }); err != nil {
			return err
		}
	}
	if n.Wake == "" {
		return nil
	}
	m.mu.Lock()
	dropped := m.dropped[n.SessionID]
	m.mu.Unlock()
	// A turn that starts asks the run's computer for its folder and its brief,
	// which waits for the answer to this very call.
	go m.wakeHere(ctx, from, sess, n, dropped)
	return nil
}

// wakeHere starts the turn a run elsewhere wants of a session here, unless the
// run stopped the session since. dropped counts its stops before.
func (m *Module) wakeHere(ctx context.Context, from string, sess agentproto.Session, n agentproto.FlowNews, dropped int) {
	m.mu.Lock()
	off := m.dropped[n.SessionID] != dropped
	m.mu.Unlock()
	if off || m.busyHere(sess) {
		return // the run hears how the turn under way ends
	}
	if err := m.host.WakeSession(ctx, n.SessionID, n.Wake); err != nil && !agentsvc.OwnerKnowsNotStarted(err) {
		m.link.Report(from, agentproto.FlowReport{SessionID: n.SessionID, Flow: n.Flow, Turn: &agentproto.FlowTurnEnd{Status: "failed", Error: err.Error()}})
	}
}

// busyHere says whether a session here is in a turn or about to be.
func (m *Module) busyHere(sess agentproto.Session) bool {
	if cur, _, ok := m.host.FindSession(sess.ID); ok {
		sess = cur
	}
	wh, has := m.host.(agentsvc.SessionWorkHost)
	return sess.Status == "running" || has && wh.SessionHasActiveWork(sess.ID)
}

// joinTurn gives a turn of a session here what its run on another computer has
// for it. Without the run the session would not know what to do, so the turn
// waits a while and then does not start.
func (m *Module) joinTurn(ctx context.Context, home string, s *agentproto.Session, plan *agentsvc.TurnPlan) error {
	if m.link == nil {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, turnWait)
	defer cancel()
	for {
		turn, err := m.link.Turn(wait, home, agentproto.CloneSession(*s))
		if err == nil {
			if turn != nil && turn.Brief != "" && plan != nil {
				plan.UserTurnContext = append(plan.UserTurnContext, turn.Brief)
			}
			return nil
		}
		if !errors.Is(err, agentsvc.ErrPeerOffline) {
			return fmt.Errorf("the Workflow run on %s did not answer: %w", m.link.Name(home), err)
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("the Workflow run is on %s: %w", m.link.Name(home), agentsvc.ErrPeerOffline)
		case <-time.After(time.Second):
		}
	}
}

// reportTurn tells the run of a session here, on another computer, how a turn
// of the session ended, or that none could start.
func (m *Module) reportTurn(home string, s *agentproto.Session, outcome agentsvc.TurnOutcome) {
	if m.link == nil {
		return
	}
	rep := agentproto.FlowReport{SessionID: s.ID, Flow: s.Schedulers.Flow.Flow}
	if outcome.ProjectAway() {
		rep.Lost = true
	} else {
		rep.Turn = &agentproto.FlowTurnEnd{
			TurnID: outcome.TurnID, Status: outcome.Status, Error: cut(outcome.ErrorText, 1000), Limited: outcome.IsRateLimited,
			Said: cut(orText(outcome.AssistantItemText, outcome.AssistantText), 1000), Changed: len(outcome.TouchedFiles) > 0,
			Use: outcome.Use, WorkMs: outcome.DurationMs,
		}
	}
	m.link.Report(home, rep)
}

// notStarted reports whether an outcome is that of a turn that never began.
func notStarted(outcome agentsvc.TurnOutcome) bool {
	return outcome.TurnID == "" && strings.EqualFold(strings.TrimSpace(outcome.Status), "failed")
}

// ReportRestart tells the runs on other computers that whatever turn or wake
// their sessions here had is gone: this computer restarted.
func (m *Module) ReportRestart(chats []agentproto.Session) {
	if m.link == nil {
		return
	}
	for i := range chats {
		if home := runElsewhere(&chats[i]); home != "" {
			m.link.Report(home, agentproto.FlowReport{SessionID: chats[i].ID, Flow: chats[i].Schedulers.Flow.Flow, Lost: true})
		}
	}
}
