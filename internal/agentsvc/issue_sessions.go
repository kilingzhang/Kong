//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
	"kong/internal/agentsvc/turnfacts"
)

// Which task a session here works on, what its agent is told of it before a
// turn, and what the task learns from the turn (docs/specs/tasks.md 5). The
// session's own record says which task it is; the task's home, here or on
// another computer, holds the matching link.

// issueWhy is how it came that a session works on a task.
type issueWhy struct {
	by   agentproto.IssueAuthor
	from string // LinkFrom*
	why  string
	said *agentproto.IssueQuote
	// sinceMs is where its stretch of the chat begins, 0 for the whole chat.
	sinceMs int64
	// told is what the agent knows of the task already, by engine, as in a
	// copy of a chat that works on it.
	told map[string]int64
}

var issueByKong = agentproto.IssueAuthor{Kind: agentproto.IssueByKong}

// issueAuthor is how a session here signs what it writes to a task.
func (s *Service) issueAuthor(sess agentproto.Session) agentproto.IssueAuthor {
	by := agentproto.IssueAuthor{
		Kind: agentproto.IssueBySession, Device: s.thisComputer(), ID: sess.ID, Name: sess.Title, Agent: sess.EffectiveEngine(),
	}
	if sess.IsBotChat() {
		by.Kind, by.ID = agentproto.IssueByBot, sess.BotID
		if b, ok := s.Bot(sess.BotID); ok {
			by.Name = b.Name
		}
	}
	return by
}

// issueHolder is the session whose task a session works on: the parent of a
// side chat, and otherwise the session itself.
func (s *Service) issueHolder(sess agentproto.Session) agentproto.Session {
	for sess.IsSideChat() {
		parent, _, ok := s.store.FindSessionAny(sess.Lineage.ParentSessionID)
		if !ok {
			break
		}
		sess = parent
	}
	return sess
}

// WorkOnIssue has a session work on a task from now on, in place of the one it
// worked on. ref names a task that exists.
func (s *Service) WorkOnIssue(sessionID string, ref agentproto.IssueRef, how issueWhy) (agentproto.Session, error) {
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok {
		return agentproto.Session{}, ErrSessionNotFound
	}
	sess = s.issueHolder(sess)
	if !sess.MayWorkOnIssue() {
		return agentproto.Session{}, errors.New("this chat cannot work on a task by itself")
	}
	if ref.Device == "" {
		ref.Device = s.thisComputer()
	}
	s.issues.binding.Lock()
	defer s.issues.binding.Unlock()
	var was *agentproto.IssueBinding
	updated, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		was = st.Issue.Clone()
		if was != nil && was.Is(ref) {
			return false
		}
		if was != nil && how.sinceMs == 0 {
			how.sinceMs = s.issueNow(*st)
		}
		st.Issue = &agentproto.IssueBinding{IssueRef: ref, SinceMs: how.sinceMs, From: how.from, Why: how.why, Told: maps.Clone(how.told)}
		return true
	})
	if err != nil || !changed {
		return updated, err
	}
	s.notifyIndexChanged(snap)
	s.leftIssue(updated, was, how.sinceMs)
	s.leftHive(updated, was, false)
	s.linkIssue(updated, how)
	s.linkHive(updated)
	s.runsFollow(updated, how)
	s.claimWork(updated, agentproto.IssueClaim{Issue: ref, FromMs: how.sinceMs})
	return updated, nil
}

// BindIssue has a session here work on the task the user picked for it.
func (s *Service) BindIssue(ctx context.Context, in agentproto.IssueBindInput) (agentproto.Session, error) {
	ref, err := s.pickedIssue(ctx, in.Issue)
	if err != nil {
		return agentproto.Session{}, err
	}
	how := issueWhy{by: agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, from: agentproto.LinkFromRequest, why: "you linked it"}
	if in.By != nil {
		how.by, how.why = *in.By, cmp.Or(in.Why, "you asked for it in a chat")
	}
	return s.WorkOnIssue(in.SessionID, ref, how)
}

// StartedFromIssue is the task of a session that the user starts from it.
func (s *Service) StartedFromIssue(ctx context.Context, ref *agentproto.IssueRef) (*agentproto.IssueBinding, error) {
	if ref == nil {
		return nil, nil
	}
	is, err := s.pickedIssue(ctx, *ref)
	if err != nil {
		return nil, err
	}
	return &agentproto.IssueBinding{IssueRef: is, From: agentproto.LinkFromRequest, Why: "you started it from the task"}, nil
}

// pickedIssue is the task the user picked, as it is at its home. One whose home
// is out of reach is taken as the user saw it.
func (s *Service) pickedIssue(ctx context.Context, ref agentproto.IssueRef) (agentproto.IssueRef, error) {
	is, err := s.readIssue(ctx, ref, 0)
	switch {
	case err != nil && !issueAnswered(err) && ref.ID != "" && ref.Number > 0:
		return ref, nil
	case err != nil:
		return agentproto.IssueRef{}, err
	case is.DeletedAtMs != 0:
		return agentproto.IssueRef{}, issues.ErrDeleted
	}
	return is.Ref(), nil
}

// issueNow is where a stretch of a chat begins or ends that changes hands now:
// a turn under way belongs whole to the new one.
func (s *Service) issueNow(sess agentproto.Session) int64 {
	if sess.TurnStartedAt != nil && s.isTurnActive(sess.ID) {
		return *sess.TurnStartedAt
	}
	return s.currentTime().UnixMilli()
}

// LeaveIssue ends a session's work on its task. With undo, what the session
// wrote to the task goes as well.
func (s *Service) LeaveIssue(sessionID string, undo bool) (agentproto.Session, error) {
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok {
		return agentproto.Session{}, ErrSessionNotFound
	}
	s.issues.binding.Lock()
	defer s.issues.binding.Unlock()
	var was *agentproto.IssueBinding
	updated, snap, changed, err := s.store.UpdateSessionAny(s.issueHolder(sess).ID, false, func(st *agentproto.Session) bool {
		was, st.Issue = st.Issue, nil
		return was != nil
	})
	if err != nil || !changed {
		return updated, err
	}
	s.notifyIndexChanged(snap)
	s.leftHive(updated, was, undo)
	s.runsLeave(updated, was, undo)
	if undo {
		s.tellIssue(was.IssueRef, s.unlinkedSession(updated, true))
		s.claimWork(updated, agentproto.IssueClaim{Issue: was.IssueRef, Undo: true})
	} else {
		s.leftIssue(updated, was, s.currentTime().UnixMilli())
	}
	return updated, nil
}

// linkIssue tells a session's task that the session works on it.
func (s *Service) linkIssue(sess agentproto.Session, how issueWhy) {
	if sess.Issue == nil {
		return
	}
	link := s.sessionLink(sess, *sess.Issue)
	link.Said = how.said
	by := how.by
	if by.Kind == "" {
		by = issueByKong
		if sess.Issue.From == agentproto.LinkFromRequest {
			by = agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
		}
	}
	s.sendIssueNews(sess.Issue.Device, agentproto.IssueNews{
		ID: sess.Issue.ID, Change: newID("change"), By: by,
		Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordLink, Link: &link}},
	})
}

// leftIssue ends the stretch of a chat that belongs to a task. A chat that
// never had a turn for the task leaves nothing there.
func (s *Service) leftIssue(sess agentproto.Session, was *agentproto.IssueBinding, atMs int64) {
	switch {
	case was == nil:
	case !was.Worked || atMs <= was.SinceMs:
		gone := s.unlinkedSession(sess, false)
		gone.Unlink.Spans = []agentproto.IssueSpan{{FromMs: was.SinceMs}} // an earlier stretch stays
		s.tellIssue(was.IssueRef, gone)
	default:
		link := s.sessionLink(sess, *was)
		link.Spans[0].ToMs = atMs
		s.tellIssue(was.IssueRef, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &link})
	}
}

func (s *Service) unlinkedSession(sess agentproto.Session, undo bool) agentproto.IssueRecord {
	return agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: s.sessionResource(sess), Undo: undo}}
}

func (s *Service) sessionResource(sess agentproto.Session) *agentproto.Resource {
	return &agentproto.Resource{Kind: agentproto.ResourceSession, Device: s.thisComputer(), ID: sess.ID}
}

func (s *Service) sessionLink(sess agentproto.Session, b agentproto.IssueBinding) agentproto.ResourceLink {
	return agentproto.ResourceLink{
		Resource: *s.sessionResource(sess), Relation: agentproto.RelationWorksOn, From: b.From, Why: b.Why,
		Spans:        []agentproto.IssueSpan{{FromMs: b.SinceMs}},
		ResourceSeen: agentproto.SessionSeen(sess, s.currentTime().UnixMilli()),
	}
}

// passIssueOn has a session that another one started, or that is a copy of it,
// work on the same task.
func (s *Service) passIssueOn(sess agentproto.Session, from *agentproto.IssueBinding, why string, copied bool) agentproto.Session {
	if from == nil || !sess.MayWorkOnIssue() {
		return sess
	}
	how := issueWhy{by: issueByKong, from: agentproto.LinkFromFact, why: why}
	if copied { // its first turns are the other chat's
		how.sinceMs, how.told = s.currentTime().UnixMilli(), from.Told
	}
	updated, err := s.WorkOnIssue(sess.ID, from.IssueRef, how)
	if err != nil {
		s.diagEvent("issues", "not_passed_on", map[string]any{"session_id": sess.ID, "error": err.Error()})
		return sess
	}
	return updated
}

// issueOfStarted is the task that a session works on which caller starts.
func (s *Service) issueOfStarted(ctx context.Context, caller *agentproto.Session, prompt string) *agentproto.IssueBinding {
	if caller == nil {
		return nil
	}
	if ref, name, ok := s.issueNamedIn(ctx, prompt); ok {
		return &agentproto.IssueBinding{IssueRef: ref, From: agentproto.LinkFromFact, Why: fmt.Sprintf("the chat %q started it for %s", caller.Title, name)}
	}
	b := s.issueHolder(*caller).Issue
	if b == nil {
		return nil
	}
	return &agentproto.IssueBinding{IssueRef: b.IssueRef, From: agentproto.LinkFromFact, Why: fmt.Sprintf("started by the chat %q", caller.Title)}
}

// tellIssue sends a task records of Kong's own.
func (s *Service) tellIssue(ref agentproto.IssueRef, records ...agentproto.IssueRecord) {
	if len(records) > 0 {
		s.sendIssueNews(ref.Device, agentproto.IssueNews{ID: ref.ID, Change: newID("change"), By: issueByKong, Records: records})
	}
}

// sendIssueNews brings a change to the home of a task: at once when that is
// this computer, and as a note otherwise.
func (s *Service) sendIssueNews(home string, news agentproto.IssueNews) {
	if home == "" || home == s.thisComputer() {
		if err := s.applyIssueNews(s.serviceRunCtx(), s.thisComputer(), news); err != nil {
			s.diagEvent("issues", "change_failed", map[string]any{"issue": news.ID, "error": err.Error()})
		}
		return
	}
	s.noteOwner(home, agentproto.PeerNoteIssueChange, news)
}

// applyIssueNews takes in what a session or Kong recorded about a task here.
// What Kong saw counts one by one: some of it may be known already.
func (s *Service) applyIssueNews(_ context.Context, _ string, news agentproto.IssueNews) error {
	mod := s.issues.mod
	if mod == nil {
		return errors.New("tasks are not running yet")
	}
	parts := [][]agentproto.IssueRecord{news.Records}
	if news.By.Kind == agentproto.IssueByKong {
		parts = nil
		for _, rec := range news.Records {
			if rec.Edit != nil && rec.Edit.Stage != nil {
				at, ok := s.stageOfRun(news.ID, *rec.Edit.Stage)
				if !ok {
					continue
				}
				rec = at
			}
			parts = append(parts, []agentproto.IssueRecord{rec})
		}
	}
	for i, records := range parts {
		change := news.Change
		if i > 0 {
			change = fmt.Sprintf("%s.%d", news.Change, i)
		}
		var is agentproto.Issue
		var err error
		if news.By.Kind == agentproto.IssueByKong {
			is, err = mod.Change(news.ID, change, news.By, records...)
		} else {
			is, err = s.ChangeIssue(news.ID, change, news.By, records)
		}
		switch {
		case err == nil:
		case errors.Is(err, issues.ErrMoved):
			return s.sendPeerNote(is.MovedTo, agentproto.PeerNoteIssueChange, news)
		case errors.Is(err, issues.ErrRefused), errors.Is(err, issues.ErrDeleted), errors.Is(err, issues.ErrNoIssue):
			s.refuseIssueNews(news, err)
		default:
			return err
		}
	}
	return nil
}

// refuseIssueNews lets the session know that made a change nobody waited for.
func (s *Service) refuseIssueNews(news agentproto.IssueNews, why error) {
	if news.Session == "" {
		return
	}
	refused := agentproto.IssueRefused{ID: news.ID, Session: news.Session, What: news.What, Why: why.Error()}
	if news.Device == "" || news.Device == s.thisComputer() {
		_ = s.applyIssueRefused(s.serviceRunCtx(), "", refused)
		return
	}
	s.noteOwner(news.Device, agentproto.PeerNoteIssueRefused, refused)
}

func (s *Service) applyIssueRefused(_ context.Context, _ string, in agentproto.IssueRefused) error {
	_, _, _, err := s.store.UpdateSessionAny(in.Session, false, func(st *agentproto.Session) bool {
		if st.Issue == nil || st.Issue.ID != in.ID {
			return false
		}
		st.Issue.Refused = append(st.Issue.Refused, in.What+": "+in.Why)
		return true
	})
	if errors.Is(err, ErrSessionNotFound) {
		return nil
	}
	return err
}

// issueTold is what the turn that starts now tells an agent of its task. It
// counts once the turn runs.
type issueTold struct {
	ref    agentproto.IssueRef
	engine string
	seq    int64
	atMs   int64
}

// issueForTurn is what a turn carries of its session's task. A message of the
// user that names a task has the session take it up first.
func (s *Service) issueForTurn(ctx context.Context, sess agentproto.Session, prompt, engine string, opts agentproto.TurnOptions) []string {
	if turnOriginForPrompt(prompt, opts.IsSchedulerTurn) == TurnOriginUser {
		sess, _ = s.takeUpNamedIssue(ctx, sess, prompt)
	}
	return s.issueNotes(ctx, sess, engine, opts.FreshContext)
}

// issueForSteer is what a message sent into a running turn carries: the task it
// names, when the session did not work on that one yet.
func (s *Service) issueForSteer(ctx context.Context, sess agentproto.Session, prompt, engine string) []string {
	if turnOriginForPrompt(prompt, false) != TurnOriginUser {
		return nil
	}
	sess, taken := s.takeUpNamedIssue(ctx, sess, prompt)
	if !taken {
		return nil
	}
	return s.issueNotes(ctx, sess, engine, false)
}

// takeUpNamedIssue has a session work on the task that a message of the user
// names.
func (s *Service) takeUpNamedIssue(ctx context.Context, sess agentproto.Session, text string) (agentproto.Session, bool) {
	if !sess.MayWorkOnIssue() {
		return sess, false
	}
	ref, name, ok := s.issueNamedIn(ctx, text)
	if !ok {
		return sess, false
	}
	return s.takeUpIssue(sess, ref, name)
}

// takeUpIssue has a session work on a task that the user named in a message.
func (s *Service) takeUpIssue(sess agentproto.Session, ref agentproto.IssueRef, name string) (agentproto.Session, bool) {
	if !sess.MayWorkOnIssue() || sess.Issue != nil && sess.Issue.Is(ref) {
		return sess, false
	}
	updated, err := s.WorkOnIssue(sess.ID, ref, issueWhy{
		by: agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, from: agentproto.LinkFromFact,
		why: "you named it in a message: " + name, sinceMs: s.currentTime().UnixMilli(),
	})
	if err != nil {
		return sess, false
	}
	return updated, true
}

// issueNotes is what the agent has not been told yet of its session's task.
func (s *Service) issueNotes(ctx context.Context, sess agentproto.Session, engine string, fresh bool) []string {
	b := sess.Issue
	if b == nil || sess.IsSubagent() || sess.IsSideChat() {
		return nil
	}
	told := b.Told[engine]
	if sess.ContextClearedAtMs > b.ToldAtMs || sess.Rollback != nil || fresh {
		told = 0 // the agent may not remember it
		s.issues.mu.Lock()
		delete(s.issues.read, sess.ID)
		s.issues.mu.Unlock()
	}
	var out []string
	turn, err := s.askIssue(ctx, sess, b.IssueRef, told)
	switch {
	case turn != nil && turn.Unlinked:
		s.forgetIssue(sess.ID, turn.Ref)
		return nil
	case turn != nil:
		if turn.Text != "" {
			out = append(out, turn.Text)
		}
		if told != 0 && turn.Told != 0 && !turn.Closed && sess.Schedulers.Flow == nil {
			// The rules came with the first turn, which may be long ago.
			out = append(out, fmt.Sprintf("<kong_task>\nThis chat works on %s. Keep the task up to date with the task tool as you go.\n</kong_task>",
				agentproto.TaskName(turn.Ref.Number, s.computerName(turn.Ref.Device))))
		}
		s.issues.mu.Lock()
		if s.issues.told == nil {
			s.issues.told = map[string]issueTold{}
		}
		s.issues.told[sess.ID] = issueTold{ref: turn.Ref, engine: engine, seq: turn.Told, atMs: s.currentTime().UnixMilli()}
		s.issues.mu.Unlock()
	case err != nil && told == 0 && !b.Worked:
		out = append(out, fmt.Sprintf("<kong_task>\nThis chat works on the task %s, %q. Its computer cannot be reached now, so nothing else about it is known yet. What you write to it with the task tool arrives later.\n</kong_task>",
			agentproto.TaskName(b.Number, s.computerName(b.Device)), b.Title))
	}
	if len(b.Refused) > 0 {
		out = append(out, "<kong_task>\nThese changes of yours were not taken by the task:\n- "+strings.Join(b.Refused, "\n- ")+"\n</kong_task>")
	}
	return out
}

// askIssue asks the home of a task what a session is told of it, and follows it
// to where it moved. It returns nil without an error for a task that is
// deleted.
func (s *Service) askIssue(ctx context.Context, sess agentproto.Session, ref agentproto.IssueRef, told int64) (*agentproto.IssueTurn, error) {
	in := agentproto.OwnerTurnInput{Session: &agentproto.Session{ID: sess.ID, Schedulers: agentproto.SessionSchedulers{Flow: sess.Schedulers.Flow}}, Issue: ref.ID, IssueTold: told, Device: s.thisComputer()}
	var last *agentproto.IssueTurn
	for range 3 {
		var out agentproto.OwnerTurnOutput
		var err error
		if ref.Device == "" || ref.Device == s.thisComputer() {
			out, err = s.OwnerTurn(ctx, in)
		} else {
			askCtx, cancel := context.WithTimeout(ctx, ownerTurnTimeout)
			// The link may be on its way. The task has to know of it first.
			s.notesSent(askCtx, ref.Device)
			out, err = s.askOwner(askCtx, ref.Device, in)
			cancel()
		}
		if err != nil {
			return nil, err
		}
		if out.Issue == nil || out.Issue.Ref.Device == ref.Device || ref.Device == "" {
			return out.Issue, nil
		}
		last, ref = out.Issue, out.Issue.Ref
	}
	return last, nil
}

// forgetIssue ends a session's work on a task that the user took it off at the
// task's own home.
func (s *Service) forgetIssue(sessionID string, ref agentproto.IssueRef) {
	_, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if st.Issue == nil || !st.Issue.Is(ref) {
			return false
		}
		st.Issue = nil
		return true
	})
	if err == nil && changed {
		s.notifyIndexChanged(snap)
	}
}

// issueTurn is the part of a task here in a turn of a session on device.
func (s *Service) issueTurn(device string, in agentproto.OwnerTurnInput) (*agentproto.IssueTurn, error) {
	mod := s.issues.mod
	if mod == nil {
		return nil, ErrPeerOffline
	}
	reader := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: device, ID: in.Session.ID}
	run := ""
	if seat := in.Session.Schedulers.Flow; seat != nil {
		run = seat.Flow
	}
	turn, err := mod.Brief(in.Issue, reader, in.IssueTold, s.thisComputerName(), run)
	if errors.Is(err, issues.ErrNoIssue) || errors.Is(err, issues.ErrDeleted) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &turn, nil
}

// issueTurnBegan hears whether the turn runs that issueForTurn wrote for.
func (s *Service) issueTurnBegan(sessionID string, started bool) {
	s.issues.mu.Lock()
	told, ok := s.issues.told[sessionID]
	delete(s.issues.told, sessionID)
	s.issues.mu.Unlock()
	if !started {
		return
	}
	_, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		b := st.Issue
		if b == nil {
			return false
		}
		changed := !b.Worked || len(b.Refused) > 0
		b.Worked, b.Refused = true, nil
		if !ok || !b.Is(told.ref) {
			return changed
		}
		if b.IssueRef != told.ref || b.Told[told.engine] != told.seq {
			changed = true
		}
		b.IssueRef, b.ToldAtMs = told.ref, told.atMs
		if b.Told == nil {
			b.Told = map[string]int64{}
		}
		b.Told[told.engine] = told.seq
		return changed
	})
	if err == nil && changed {
		s.notifyIndexChanged(snap)
	}
}

// issueTurnSettled tells the task of a session what a turn did: the checks it
// ran, and how the chat stands now.
func (s *Service) issueTurnSettled(sessionID string, outcome TurnOutcome, more bool) {
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok || sess.IsSubagent() {
		return
	}
	holder := s.issueHolder(sess)
	if holder.Issue == nil {
		return
	}
	var records []agentproto.IssueRecord
	for _, c := range issueChecks(outcome.TurnItems) {
		c.Device, c.SessionID, c.TurnID = s.thisComputer(), holder.ID, outcome.TurnID
		records = append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordCheck, Check: &c})
	}
	if holder.ID == sess.ID && !more {
		s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))
		seen := agentproto.SessionSeen(settledAs(sess, outcome), s.currentTime().UnixMilli())
		records = append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{Resource: s.sessionResource(sess), ResourceSeen: seen}})
	}
	s.tellIssue(holder.Issue.IssueRef, records...)
}

// settledAs is a session as its turn left it. The session itself still counts
// as running while Kong settles the turn.
func settledAs(sess agentproto.Session, outcome TurnOutcome) agentproto.Session {
	sess.Status, sess.TurnStartPending = "idle", false
	if outcome.Status == "failed" {
		sess.Status, sess.LastError = "error", outcome.ErrorText
	}
	return sess
}

// issueChecks are the checks of a turn, the last run of each. One that ran
// before a later edit says nothing about the files as they are now.
func issueChecks(items []agentproto.TurnItem) []agentproto.IssueCheck {
	edited := turnfacts.LastEdit(items)
	var out []agentproto.IssueCheck
	for _, run := range turnfacts.Checks(items) {
		out = slices.DeleteFunc(out, func(c agentproto.IssueCheck) bool { return c.Command == run.Command })
		if !run.Unclear {
			out = append(out, agentproto.IssueCheck{Command: run.Command, Passed: run.Passed, Output: run.Output, Outdated: run.AtMs != 0 && run.AtMs < edited})
		}
	}
	return out
}

// issueSessionGone tells the task of a session that the session is deleted.
func (s *Service) issueSessionGone(sess agentproto.Session) {
	if sess.Issue == nil {
		return
	}
	s.leftIssue(sess, sess.Issue, s.currentTime().UnixMilli())
	if sess.Issue.Worked {
		s.tellIssue(sess.Issue.IssueRef, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{
			Resource: s.sessionResource(sess), ResourceSeen: agentproto.ResourceSeen{State: agentproto.SeenGone, SeenAtMs: s.currentTime().UnixMilli() + 1},
		}})
	}
}
