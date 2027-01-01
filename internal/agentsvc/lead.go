//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// A chat leads the chats it started, and those they started, on every computer
// (docs/specs/scheduling-and-sessions.md 7). When one of them stops for an
// approval or a question, the chat that leads it is told at once, in the turn
// it runs or in a new one, and settles it with session_send, as the user can
// on the card. The card stays open for the user: whoever answers first counts.

const (
	// leadGather is how long a request waits for others, so that chats that
	// stop together make one notice, and one settled right away makes none.
	leadGather = time.Second
	// maxLeadDepth ends the walk up a line of chats.
	maxLeadDepth = 64
	// leadNoticeRunes caps a request in a notice. session_read has more of it.
	leadNoticeRunes = 6000
	leadReadRunes   = 60000
	// settledByLead marks what the leading chat decided.
	settledByLead = "dispatcher"
	// statusWaiting is the status of a notice about a chat that waits.
	statusWaiting = agentproto.SubagentStatusWaiting
)

// leadNotices holds what the chats here are about to be told, by chat.
type leadNotices struct {
	mu   sync.Mutex
	held map[string][]agentproto.SessionWaits
}

// anySession finds a chat on any of the user's computers, and the ID of the
// one that holds it, empty for this one.
func (s *Service) anySession(id string) (sess agentproto.Session, device string, ok bool) {
	if id = strings.TrimSpace(id); id == "" {
		return agentproto.Session{}, "", false
	}
	if sess, _, ok = s.store.FindSessionAny(id); ok {
		return sess, "", true
	}
	for _, c := range s.otherComputers() {
		if at := slices.IndexFunc(c.Sessions, func(sess agentproto.Session) bool { return sess.ID == id }); at >= 0 {
			return c.Sessions[at], c.HostID, true
		}
	}
	return agentproto.Session{}, "", false
}

// leadOf finds who is told that a chat waits: the nearest chat above it that
// can act on it.
func (s *Service) leadOf(sess agentproto.Session) (agentproto.SessionRef, bool) {
	at := "" // the computer that holds sess
	for range maxLeadDepth {
		up := strings.TrimSpace(sess.Lineage.SpawnedBySessionID)
		if up == "" || up == sess.ID || sess.BotID != "" {
			return agentproto.SessionRef{}, false
		}
		lead, device, ok := s.anySession(up)
		if !ok {
			device = firstNonEmptyString(sess.Lineage.SpawnedByDevice, at)
			if device == "" || device == s.thisComputer() {
				return agentproto.SessionRef{}, false // deleted
			}
			return agentproto.SessionRef{Device: device, SessionID: up}, true // that computer knows it
		}
		if canLead(lead) {
			return agentproto.SessionRef{Device: device, SessionID: lead.ID}, true
		}
		sess, at = lead, device
	}
	return agentproto.SessionRef{}, false
}

// canLead reports whether a chat has the tools to act on another.
func canLead(sess agentproto.Session) bool {
	return sess.ArchivedAt == nil && sess.Status != "archived" && !sess.IsHiddenChild() &&
		strings.TrimSpace(sess.Lineage.ParentSessionID) == "" &&
		agentproto.RuntimeModeRank(sess.RuntimeMode) > agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly)
}

// leads reports whether target is a sub-session of the chat leadID, however
// many chats are between them.
func (s *Service) leads(leadID, targetID string) bool {
	if leadID == "" || leadID == targetID {
		return false
	}
	seen := map[string]bool{}
	next := []string{targetID}
	for len(next) > 0 && len(seen) < maxLeadDepth {
		id := next[0]
		next = next[1:]
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		sess, _, ok := s.anySession(id)
		if !ok {
			continue
		}
		for _, up := range []string{sess.Lineage.SpawnedBySessionID, sess.Lineage.ParentSessionID} {
			if up == leadID {
				return true
			}
			next = append(next, up)
		}
	}
	return false
}

// tellLead tells the chat that leads the one a request is from, and marks the
// request as passed on. The returned func takes the notice back once the
// request is settled.
func (s *Service) tellLead(req *agentproto.PendingRequest) (settled func()) {
	sess, _, ok := s.store.FindSession(req.SessionID)
	if !ok {
		return func() {}
	}
	lead, ok := s.leadOf(sess)
	if !ok {
		return func() {}
	}
	req.ForwardedToDispatcher = true
	note := agentproto.SessionWaits{
		Lead: lead.SessionID, SessionID: sess.ID, RequestID: req.ID,
		Title: firstNonEmptyString(strings.TrimSpace(sess.Title), sess.ID),
		Text:  requestText(*req, leadNoticeRunes),
	}
	s.passToLead(lead.Device, note)
	return func() {
		note.Settled, note.Text = true, ""
		s.passToLead(lead.Device, note)
	}
}

func (s *Service) passToLead(device string, note agentproto.SessionWaits) {
	if device == "" {
		_ = s.applySessionWaits(context.Background(), "", note)
		return
	}
	if err := s.sendPeerNote(device, agentproto.PeerNoteSessionWaits, note); err != nil {
		s.diagEvent("agent", "lead.not_told", map[string]any{"session_id": note.SessionID, "error": err.Error()})
	}
}

// applySessionWaits takes in that a chat led from here waits, or no longer does.
func (s *Service) applySessionWaits(_ context.Context, _ string, note agentproto.SessionWaits) error {
	if s.closed.Load() {
		return nil
	}
	l := &s.reqs.forLeads
	l.mu.Lock()
	held := slices.DeleteFunc(slices.Clone(l.held[note.Lead]), func(n agentproto.SessionWaits) bool { return n.RequestID == note.RequestID })
	first := len(held) == 0
	if !note.Settled {
		held = append(held, note)
	}
	if l.held == nil {
		l.held = map[string][]agentproto.SessionWaits{}
	}
	if len(held) == 0 {
		delete(l.held, note.Lead)
	} else {
		l.held[note.Lead] = held
	}
	l.mu.Unlock()
	switch {
	case note.Settled:
		s.dropLeadNotice(note.Lead, note.RequestID)
	case first:
		time.AfterFunc(leadGather, func() { s.wakeLead(note.Lead) })
	}
	return nil
}

// wakeLead tells a chat what its sub-sessions wait for.
func (s *Service) wakeLead(leadID string) {
	s.reqs.forLeads.mu.Lock()
	held := s.reqs.forLeads.held[leadID]
	delete(s.reqs.forLeads.held, leadID)
	s.reqs.forLeads.mu.Unlock()
	if len(held) == 0 || !s.canWake(leadID) {
		return
	}
	var evs []agentproto.SystemEventEnvelope
	for _, n := range held {
		evs = append(evs, agentproto.SystemEventEnvelope{
			Kind: agentproto.TurnItemSourceSessionWake, Status: statusWaiting, Title: n.Title,
			SourceSessionID: n.SessionID, Detail: firstLine(n.Text), Ref: n.RequestID,
			Body: fmt.Sprintf("Your sub-session %q has stopped until this is settled:\n\n%s\n\n"+
				"You lead it, so settle it now: session_send(session_id=%q, action=\"answer\", request_id=%q, ...). "+
				"Judge it by what the person asked you for. If only they can decide it, ask them here; the card is open for them as well.",
				n.Title, n.Text, n.SessionID, n.RequestID),
		})
	}
	s.deliverToChat(leadID, agentproto.FormatSystemEventPrompts(evs), true)
}

// dropLeadNotice takes a notice that still waits for its turn back once
// everything in it is settled.
func (s *Service) dropLeadNotice(leadID, requestID string) {
	s.queue.queueMu.Lock()
	cur := s.queue.pendingSysEvents[leadID]
	next := slices.Clone(cur)
	for i := range next {
		evs, ok := agentproto.ParseSystemEventPrompts(next[i].Prompt)
		if !ok {
			continue
		}
		left := slices.DeleteFunc(slices.Clone(evs), func(ev agentproto.SystemEventEnvelope) bool {
			return ev.Status == statusWaiting && ev.Ref == requestID
		})
		if len(left) == len(evs) {
			continue
		}
		if len(left) == 0 {
			next[i].Prompt = ""
			continue
		}
		event := next[i].Event
		next[i].Prompt = agentproto.FormatSystemEventPrompts(left)
		next[i].Event = parsePendingSystemEventSummary(event.ID, event.CreatedAtMs, next[i].Prompt)
		next[i].Event.CanSteer, next[i].Event.CanRemove = event.CanSteer, event.CanRemove
	}
	next = slices.DeleteFunc(next, func(rec pendingSystemEventRecord) bool { return rec.Prompt == "" })
	changed := !slices.EqualFunc(cur, next, func(a, b pendingSystemEventRecord) bool { return a.Prompt == b.Prompt })
	if changed && len(next) == 0 {
		delete(s.queue.pendingSysEvents, leadID)
	} else if changed {
		s.queue.pendingSysEvents[leadID] = next
	}
	s.queue.queueMu.Unlock()
	if changed {
		if sess, _, ok := s.store.FindSession(leadID); ok {
			s.emitSystemEventsUpdated(leadID, sess.ActiveNativeThreadID())
		}
	}
}

// requestText tells an agent what a request asks and how it can be answered.
func requestText(req agentproto.PendingRequest, limit int) string {
	var b strings.Builder
	line := func(name, text string) {
		if text = strings.TrimSpace(text); text != "" {
			fmt.Fprintf(&b, "%s: %s\n", name, text)
		}
	}
	list := func(name string, items []string) { line(name, strings.Join(items, ", ")) }
	switch {
	case agentproto.PendingRequestIsUserInput(req):
		b.WriteString("It asks a question.\n")
	case req.Kind == agentproto.PendingRequestCommandExecution:
		b.WriteString("It wants to run a command.\n")
	case req.Kind == agentproto.PendingRequestFileChange:
		b.WriteString("It wants to change files.\n")
	case req.Kind == agentproto.PendingRequestPermissions:
		b.WriteString("It asks for more permissions.\n")
	default:
		b.WriteString("It wants to use a tool.\n")
	}
	line("Asked by its subagent", req.SubagentTitle)
	line("Reason", req.Reason)
	line("Folder", req.Cwd)
	line("Command", req.Command)
	line("Server", req.ServerName)
	line("Tool", req.ToolName)
	line("Arguments", req.ToolArguments)
	line("Address to open", req.ElicitationURL)
	line("Wants to write under", req.GrantRoot)
	line("Network host", req.NetworkHost)
	list("Runs these push hooks", req.PushHooks)
	if p := req.Permissions; p != nil {
		list("Read", p.ReadRoots)
		list("Write", p.WriteRoots)
		list("Network", p.NetworkHosts)
		list("macOS", p.MacOSSummary)
	}
	for _, c := range req.Changes {
		fmt.Fprintf(&b, "File: %s (%s, +%d -%d)\n%s\n", c.Path, c.Kind, c.Additions, c.Deletions, strings.TrimSpace(c.Diff))
	}
	for _, q := range req.Questions {
		fmt.Fprintf(&b, "Question %q: %s\n", q.ID, strings.TrimSpace(q.Question))
		for _, o := range q.Options {
			fmt.Fprintf(&b, "  - %s", o.Label)
			if d := strings.TrimSpace(o.Description); d != "" {
				b.WriteString(": " + d)
			}
			b.WriteByte('\n')
		}
		if q.IsMultiSelect {
			b.WriteString("  Several may be picked.\n")
		}
		if len(q.Options) > 0 && !q.AllowsTypedAnswer() {
			b.WriteString("  Only these options.\n")
		}
	}
	for _, f := range req.ElicitationFields {
		fmt.Fprintf(&b, "Field %q (%s, required: %t): %s\n", f.Name, f.Type, f.Required, firstNonEmptyString(f.Description, f.Title))
		for _, o := range f.Options {
			fmt.Fprintf(&b, "  - %s\n", o.Value)
		}
	}
	text := strings.TrimSpace(b.String())
	if cut := agentproto.TruncateRunes(text, limit); cut != text {
		text = cut + "\n[cut; session_read with view=\"summary\" has more under waiting_for]"
	}
	return text + "\nDecisions: " + strings.Join(decisionsFor(req), ", ")
}

// What a chat decides about a request.
const (
	decideAllow        = "allow"
	decideAllowSession = "allow_for_session"
	decideAllowAlways  = "allow_always"
	decideAnswer       = "answer"
	decideDecline      = "decline"
)

// decisionsFor lists the buttons the card of a request has.
func decisionsFor(req agentproto.PendingRequest) []string {
	if agentproto.PendingRequestIsUserInput(req) {
		return []string{decideAnswer + " (with answers)", decideDecline}
	}
	out := []string{decideAllow}
	if req.AllowSessionScope || req.Kind == agentproto.PendingRequestPermissions && req.ServerName == "" {
		out = append(out, decideAllowSession)
	}
	if len(req.ExecpolicyAmendment) > 0 || req.NetworkPolicyAmendment != nil {
		out = append(out, decideAllowAlways)
	}
	return append(out, decideDecline)
}

// waitingRequest is an open request as session_read shows it.
type waitingRequest struct {
	RequestID string `json:"request_id"`
	Kind      string `json:"kind"` // "approval" | "question"
	Text      string `json:"text"`
}

func (s *Service) waitingRequests(sessionID string) []waitingRequest {
	out := []waitingRequest{}
	for _, req := range s.PendingRequests(sessionID) {
		out = append(out, waitingRequest{RequestID: req.ID, Kind: requestKindWord(agentproto.PendingRequestIsUserInput(req)), Text: requestText(req, leadReadRunes)})
	}
	return out
}

func requestKindWord(question bool) string {
	if question {
		return "question"
	}
	return "approval"
}

// waitsForWord says what a chat in a list waits for, or "".
func waitsForWord(sess agentproto.Session) string {
	if sess.PendingCount == 0 {
		return ""
	}
	return requestKindWord(sess.PendingApprovalCount == 0)
}

// sessionAnswer is what session_send with action "answer" says.
type sessionAnswer struct {
	requestID string
	decision  string
	answers   map[string]answerValues
	prompt    string // with decline: what to do instead
}

// answerValues reads one answer or a list of them.
type answerValues []string

func (v *answerValues) UnmarshalJSON(raw []byte) error {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		*v = answerValues{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return errors.New("an answer is text or a list of texts")
	}
	*v = many
	return nil
}

// answerSession settles what a sub-session waits for, as the user can on its
// card. A chat without full access asks the user before it allows something:
// it may not do that itself either.
func (s *Service) answerSession(ctx context.Context, caller *agentproto.Session, callerSessionID, targetID string, in sessionAnswer, rawArgs json.RawMessage) (json.RawMessage, error) {
	at, target, elsewhere := s.chatElsewhere(ctx, targetID)
	if !elsewhere {
		var ok bool
		if target, _, ok = s.store.FindSession(targetID); !ok {
			return nil, ErrSessionNotFound
		}
	}
	if caller != nil && (caller.BotID != "" || target.BotID != "") {
		return nil, fmt.Errorf("%w: only the user answers what a Bot asks", ErrCapabilityDenied)
	}
	if caller != nil && !s.leads(caller.ID, targetID) {
		return nil, fmt.Errorf("%w: you can only answer for sessions you started, or that those started", ErrCapabilityDenied)
	}
	if elsewhere && !at.Online {
		return nil, errChatOffline(at)
	}
	in.decision = strings.ToLower(strings.TrimSpace(in.decision))
	if in.decision == "" && len(in.answers) > 0 {
		in.decision = decideAnswer
	}
	allows := strings.HasPrefix(in.decision, decideAllow)
	asked := false
	if allows && caller != nil && agentproto.NormalizeRuntimeMode(caller.RuntimeMode) != agentproto.RuntimeModeFullAccess {
		what := ""
		if req, err := s.waitingRequest(targetID, in.requestID); err == nil {
			what = requestText(req, leadNoticeRunes)
		} else if !elsewhere {
			return nil, err
		} else if top := target.TopPending; top != nil && (in.requestID == "" || in.requestID == top.ID) {
			what = firstNonEmptyString(top.Command, top.Reason, top.TargetPath, top.ToolName)
			in.requestID = top.ID
		}
		if what == "" {
			what = "request " + in.requestID
		}
		yes, err := s.RequestCapabilityConfirmation(ctx, callerSessionID, agentproto.CtrlMCPToolSessionSend,
			fmt.Sprintf("Allow this in %q:\n%s", target.Title, what), string(rawArgs))
		if err != nil {
			return nil, err
		}
		if !yes {
			return nil, fmt.Errorf("%w: the user declined this", ErrCapabilityDenied)
		}
		asked = true
	}
	if elsewhere {
		return s.askComputerTo(ctx, at, agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolSessionSend, Args: rawArgs, Caller: s.asCaller(caller), Approved: asked})
	}
	req, err := s.waitingRequest(targetID, in.requestID)
	if err != nil {
		return nil, err
	}
	decision, err := decisionOn(req, in)
	if err != nil {
		return nil, err
	}
	if caller != nil && req.OnlyUser {
		return nil, errOnlyUserAnswers
	}
	if caller != nil {
		decision.HandlerAttribution = settledByLead
	} else {
		decision.HandlerAttribution = "user"
	}
	if err := s.RespondRequest(ctx, targetID, req.ID, decision); errors.Is(err, agentproto.ErrRequestNotFound) {
		return nil, errRequestSettled
	} else if err != nil {
		return nil, err
	}
	out := map[string]any{"session_id": targetID, "action": "answer", "request_id": req.ID, "decision": in.decision, "ok": true}
	if left := s.waitingRequests(targetID); len(left) > 0 {
		out["waiting_for"] = left
	}
	if in.decision == decideDecline && strings.TrimSpace(in.prompt) != "" {
		sent, err := s.deliverSessionSendMessage(ctx, caller, targetID, sessionSend{prompt: in.prompt, steer: true})
		if err != nil {
			out["message_error"] = err.Error() // the decline itself is done
		} else {
			out["message"] = sent
		}
	}
	return json.Marshal(out)
}

var errRequestSettled = errors.New("this was settled already, by the user or because the session went on; nothing is left to do")

// waitingRequest finds an open request, or the only one when id is empty.
func (s *Service) waitingRequest(sessionID, id string) (agentproto.PendingRequest, error) {
	id = strings.TrimSpace(id)
	open := s.PendingRequests(sessionID)
	if id != "" {
		at := slices.IndexFunc(open, func(r agentproto.PendingRequest) bool { return r.ID == id })
		if at < 0 {
			return agentproto.PendingRequest{}, errRequestSettled
		}
		return open[at], nil
	}
	switch len(open) {
	case 0:
		return agentproto.PendingRequest{}, errors.New("this session waits for nothing")
	case 1:
		return open[0], nil
	}
	ids := make([]string, len(open))
	for i, r := range open {
		ids[i] = r.ID
	}
	return agentproto.PendingRequest{}, fmt.Errorf("it waits for several things, so request_id is needed: %s", strings.Join(ids, ", "))
}

// decisionOn turns what a chat decided into what the card would send.
func decisionOn(req agentproto.PendingRequest, in sessionAnswer) (agentproto.RequestDecision, error) {
	var d agentproto.RequestDecision
	question := agentproto.PendingRequestIsUserInput(req)
	if in.decision == decideDecline {
		d.Action = "decline"
		if question {
			d.Action = "cancel" // what Skip sends
		} else if why := strings.TrimSpace(in.prompt); why != "" {
			d.Answers = map[string][]string{"reason": {why}}
		}
		return d, nil
	}
	offered := decisionsFor(req)
	if !slices.ContainsFunc(offered, func(o string) bool { return o == in.decision || question && in.decision == decideAnswer }) {
		return d, fmt.Errorf("decision %q does not fit this request; it takes: %s", in.decision, strings.Join(offered, ", "))
	}
	d.Action = "accept"
	switch in.decision {
	case decideAnswer:
		answers, err := checkedAnswers(req, in.answers)
		d.Answers = answers
		return d, err
	case decideAllow:
		if req.Kind == agentproto.PendingRequestPermissions {
			d.GrantScope = "turn"
		}
	case decideAllowSession:
		d.GrantScope = "session"
		if req.Kind != agentproto.PendingRequestPermissions {
			d.Action = "acceptForSession"
		}
	case decideAllowAlways:
		d.GrantScope = "session"
		d.Action = "acceptWithExecpolicyAmendment"
		if len(req.ExecpolicyAmendment) == 0 {
			d.Action = "applyNetworkPolicyAmendment"
		}
	}
	return d, nil
}

// checkedAnswers makes sure every question has an answer it can take.
func checkedAnswers(req agentproto.PendingRequest, given map[string]answerValues) (map[string][]string, error) {
	out := map[string][]string{}
	for _, q := range req.Questions {
		values := given[q.ID]
		if len(values) == 0 && len(req.Questions) == 1 && len(given) == 1 {
			for _, only := range given { // there is no other question it could be for
				values = only
			}
		}
		if len(values) == 0 {
			if q.Optional {
				continue
			}
			return nil, fmt.Errorf("answers has nothing for %q: %s", q.ID, q.Question)
		}
		if len(values) > 1 && !q.IsMultiSelect {
			return nil, fmt.Errorf("%q takes one answer", q.ID)
		}
		for _, v := range values {
			if !q.AllowsTypedAnswer() && !slices.ContainsFunc(q.Options, func(o agentproto.PendingQuestionOption) bool { return o.Label == v }) {
				return nil, fmt.Errorf("%q takes only its own options, not %q", q.ID, v)
			}
		}
		out[q.ID] = values
	}
	for _, f := range req.ElicitationFields {
		if values := given[f.Name]; len(values) > 0 {
			out[f.Name] = values
		} else if f.Required {
			return nil, fmt.Errorf("answers has nothing for the field %q", f.Name)
		}
	}
	return out, nil
}
