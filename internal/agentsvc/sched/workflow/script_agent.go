//go:build !ios && !android

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
	"kong/internal/agentsvc/flow/script"
)

// agentAsk is what a script asks of a session with kong.agent.
type agentAsk struct {
	// Work is what the session is told.
	Work string `json:"work"`
	// Name names the session beside the run's name.
	Name     string `json:"name"`
	Agent    string `json:"agent"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	Computer string `json:"computer"`
	// Judge has the session judge what is there and change nothing.
	Judge bool `json:"judge"`
	// Same names a session the script started before in this visit: it goes
	// on there instead of starting another.
	Same string `json:"same"`
}

// agentAskOf reads the arguments of kong.agent: the work in words, with
// options after it, or everything as one object.
func agentAskOf(args []json.RawMessage) (agentAsk, error) {
	var ask agentAsk
	bad := errors.New(`kong.agent takes the work in words, or { work, name, agent, model, effort, judge, same }.`)
	if len(args) == 0 {
		return ask, bad
	}
	if json.Unmarshal(args[0], &ask.Work) != nil {
		if json.Unmarshal(args[0], &ask) != nil {
			return ask, bad
		}
	} else if arg(args, 1, &ask) != nil {
		return ask, bad
	}
	if ask.Work = strings.TrimSpace(ask.Work); ask.Work == "" {
		return ask, bad
	}
	ask.Name, ask.Same, ask.Computer = strings.TrimSpace(ask.Name), strings.TrimSpace(ask.Same), strings.TrimSpace(ask.Computer)
	return ask, nil
}

// askOfStep reads what a step asked of its session.
func askOfStep(step agentproto.FlowStep) agentAsk {
	var args []json.RawMessage
	_ = json.Unmarshal([]byte(step.Args), &args)
	ask, _ := agentAskOf(args)
	return ask
}

// seatStep is the call of a script, in a visit under way, that a session
// does the work of and the script has not heard back from.
func seatStep(st *flow.State, sessionID string) (agentproto.FlowVisit, agentproto.FlowStep, bool) {
	for _, v := range st.Active() {
		steps := st.Steps(v.ID)
		for i := len(steps) - 1; i >= 0; i-- {
			if s := steps[i]; sameChat(s.Session, sessionID) && s.Done == 0 {
				return v, s, true
			}
		}
	}
	return agentproto.FlowVisit{}, agentproto.FlowStep{}, false
}

// sessionsGranted reports whether a node may start sessions on a computer,
// "" for the one of its run: it was granted by the computer's name or ID, by
// "this" for the run's own, or by "*".
func (h *scriptHost) sessionsGranted(ctx context.Context, computer string) bool {
	names := []string{computer}
	if computer == "" {
		names = []string{"this"}
		if h.m.desk != nil {
			for _, d := range h.m.desk.Devices(ctx) {
				if d.This {
					names = append(names, d.ID, d.Name)
				}
			}
		}
	}
	for _, g := range h.grants.Sessions {
		g = strings.TrimSpace(g)
		if g == "*" {
			return true
		}
		for _, name := range names {
			if name != "" && strings.EqualFold(g, name) {
				return true
			}
		}
	}
	return false
}

// gave is what a call for a session comes to when the session did not say
// that it is finished.
func gave(why, text string) map[string]any {
	return map[string]any{"done": false, "why": why, "text": text}
}

// sessionOf reads what kong.agent was given, when its node may start
// sessions on that computer.
func (h *scriptHost) sessionOf(ctx context.Context, args []json.RawMessage) (agentAsk, error) {
	ask, err := agentAskOf(args)
	if err != nil {
		return ask, err
	}
	if !h.sessionsGranted(ctx, ask.Computer) {
		if ask.Computer != "" {
			return ask, fmt.Errorf("This node may not start sessions on %s: grant that computer to it.", ask.Computer)
		}
		return ask, errors.New("This node may not start sessions: grant sessions to it.")
	}
	return ask, nil
}

// agent has a session do a piece of work and waits until it says that it is
// finished, however long. The session is kept at the step, so a restart
// goes on with it.
func (h *scriptHost) agent(ctx context.Context, n int, args []json.RawMessage) (any, error) {
	ask, err := h.sessionOf(ctx, args)
	if err != nil {
		return nil, err
	}
	m := h.m
	for {
		news := m.newsOf(h.r)
		st, err := m.flows.State(h.id)
		if err != nil {
			return nil, err
		}
		step, ok := st.Step(h.visit, n)
		if !ok || !h.under(st) {
			return nil, errLeft
		}
		if step.Got != "" {
			return json.RawMessage(step.Got), nil
		}
		if step.Session == nil {
			ref, err := h.same(st, n, ask)
			if err != nil {
				return nil, err
			}
			if ref == nil {
				c, err := m.stepChat(ctx, st, h.node, ask)
				var away awayError
				switch {
				case errors.As(err, &away):
					return gave("away", away.Error()), nil
				case err != nil:
					return nil, fmt.Errorf("No session could be started: %v", err)
				}
				ref = &c.SessionRef
			}
			if err := h.put(ctx, agentproto.FlowStep{N: n, Session: ref}, nil); err != nil {
				return nil, err
			}
			m.seat(h.id, st, h.visit, *ref)
			continue
		}
		ref := *step.Session
		if !m.chatThere(ref) {
			return gave("gone", "Its session is gone."), nil
		}
		m.mu.Lock()
		busy := h.r.inTurn[ref.SessionID] || h.r.woken[ref.SessionID] || h.r.asked[ref.SessionID]
		m.mu.Unlock()
		if gone, away := m.away(ref.Device); away {
			if gone >= awayFor {
				m.stopChat(ctx, ref, h.id)
				return gave("away", agentproto.FlowWhyComputer.Text(m.link.Name(ref.Device))), nil
			}
		} else if !busy && !m.working(h.r, ref) {
			if err := m.wakeStep(ctx, st, h.r, ref, ask, step); err != nil {
				return gave("away", "Its session could not start a turn: "+err.Error()), nil
			}
		}
		select {
		case <-news:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// same is the session an earlier call of the visit's script started under
// the same name, when it is still there and free.
func (h *scriptHost) same(st *flow.State, n int, ask agentAsk) (*agentproto.SessionRef, error) {
	if ask.Same == "" {
		return nil, nil
	}
	steps := st.Steps(h.visit)
	for i := min(n-2, len(steps)-1); i >= 0; i-- {
		s := steps[i]
		if s.Call != script.CallAgent || s.Session == nil || askOfStep(s).Same != ask.Same {
			continue
		}
		if s.Done == 0 {
			return nil, fmt.Errorf("The session %q still does another call of this script: wait for that one first.", ask.Same)
		}
		if h.m.chatThere(*s.Session) {
			ref := *s.Session
			return &ref, nil
		}
		return nil, nil
	}
	return nil, nil
}

// stepChat starts the session a script asks for: a chat like that of a node,
// on the agent the script names, else the run's.
func (m *Module) stepChat(ctx context.Context, st *flow.State, node agentproto.FlowNode, ask agentAsk) (chat, error) {
	who := st.Start().Who
	if ask.Agent != "" {
		who.Agent, who.Model, who.Effort, who.ServiceTier = ask.Agent, ask.Model, ask.Effort, ""
	} else {
		if ask.Model != "" {
			who.Model = ask.Model
		}
		if ask.Effort != "" {
			who.Effort = ask.Effort
		}
	}
	who.Computer = ask.Computer
	as := agentproto.FlowNode{ID: node.ID, Kind: agentproto.FlowNodeAgent, Name: orText(ask.Name, node.Name)}
	if ask.Judge {
		as.Kind = agentproto.FlowNodeReview
	}
	return m.newChat(ctx, st, as, agentproto.FlowVisit{}, who)
}

// sayHowStep tells a session a script started how it says that it is over.
func sayHowStep(judge bool) string {
	if judge {
		return `When you have judged it, call the flow tool with action "verdict": holds true, or findings.` + whichTool + ` If you wait for the user, they write to you here.`
	}
	return `When it is finished, call the flow tool with action "done" and a few lines on what you did and where it is. When it cannot be done this way, call it with action "stuck" and the reason.` + whichTool + ` If you wait for the user, they write to you here.`
}

// wakeStep starts a turn of a session a script waits for.
func (m *Module) wakeStep(ctx context.Context, st *flow.State, r *run, ref agentproto.SessionRef, ask agentAsk, step agentproto.FlowStep) error {
	m.mu.Lock()
	r.woken[ref.SessionID], r.asked[ref.SessionID] = true, true
	m.seats[ref.SessionID] = seat{st.ID(), ref.Device}
	m.mu.Unlock()
	node, _ := st.Graph().Node(mustVisitNode(st, step.Visit))
	name := orText(ask.Name, node.Name)
	body := fmt.Sprintf("Your work for the Workflow run is ready: %s.", name)
	if step.Nudges > 0 {
		body = "You ended your turn without saying that your work is finished. " + sayHowStep(ask.Judge)
	}
	prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceFlowWake,
		Status: agentproto.SubagentStatusCompleted,
		Title:  st.Start().Name,
		Detail: name,
		Ref:    st.ID(),
		Body:   strings.ReplaceAll(body, "</kong_system_event>", ""),
	})
	err := m.wakeChat(ctx, ref, st.ID(), node.ID, prompt)
	if err != nil {
		m.mu.Lock()
		r.woken[ref.SessionID], r.asked[ref.SessionID] = false, false
		m.mu.Unlock()
	}
	return err
}

func mustVisitNode(st *flow.State, visit string) string {
	v, _ := st.Visit(visit)
	return v.Node
}

// stepBrief is what a session a script started is given when its turn
// starts: what the script asks of it, and how it says that it is finished.
func stepBrief(st *flow.State, v agentproto.FlowVisit, step agentproto.FlowStep, whole bool) string {
	start := st.Start()
	node, _ := st.Graph().Node(v.Node)
	ask := askOfStep(step)
	var parts []part
	add := func(least int, format string, args ...any) {
		parts = append(parts, part{text: fmt.Sprintf(format, args...), least: least})
	}
	fixed := func(format string, args ...any) {
		parts = append(parts, part{text: fmt.Sprintf(format, args...), fixed: true})
	}
	fixed("You do a piece of work for the Workflow run %q, asked for by its node %q. Kong passes what you leave on to that node.", start.Name, node.Name)
	add(400, "%s", ask.Work)
	if ask.Judge {
		fixed(`You change nothing. Judge what is asked, then call the flow tool with action "verdict": holds true, or findings. Each finding says what is wrong, where, and what happens because of it. A matter of taste is a remark.`)
	} else {
		fixed(`When it is finished, call the flow tool with action "done" and a few lines on what you did and where it is. When it cannot be done this way, call it with action "stuck" and the reason. Ending your turn without either is not taken as finished.`)
	}
	if !whole {
		return fit(parts)
	}
	if start.Wanted != "" {
		add(200, "The run is for:\n%s", start.Wanted)
	}
	if start.Worktree && start.Folder != "" && !ask.Judge {
		fixed("The run works in its own copy of the project, on the branch %s. Others work in the same folder.", start.Branch)
	}
	add(0, "The rest can be read with your tools: the run with the flow tool (action read), the task, earlier sessions, and the changes in the folder.")
	return fit(parts)
}

// sayStep takes what a session a script started says about its work, and
// keeps it at the call until the script hears it.
func sayStep(v agentproto.FlowVisit, step agentproto.FlowStep, sessionID string, in agentproto.FlowSay, text string) ([]agentproto.FlowRecord, error) {
	if step.Got != "" {
		return nil, fmt.Errorf("%w: you said what your work came to already; the run has it", flow.ErrRefused)
	}
	judge := askOfStep(step).Judge
	var got map[string]any
	switch in.Say {
	case agentproto.FlowSayDone:
		if judge {
			return nil, fmt.Errorf(`%w: you judge here: say what you found with action "verdict"`, flow.ErrRefused)
		}
		got = map[string]any{"done": true, "text": text}
		if len(in.Results) > 0 {
			got["results"] = in.Results
		}
	case agentproto.FlowSayStuck:
		if text == "" {
			return nil, fmt.Errorf("%w: say why it cannot be done this way", flow.ErrRefused)
		}
		got = gave("stuck", text)
	case agentproto.FlowSayVerdict:
		if !judge {
			return nil, fmt.Errorf(`%w: you do this work and do not judge it: say "done" or "stuck"`, flow.ErrRefused)
		}
		findings := []map[string]any{}
		open := false
		for _, f := range in.Findings {
			if f.Text = strings.TrimSpace(f.Text); f.Text == "" {
				continue
			}
			open = open || !f.Remark
			findings = append(findings, map[string]any{"text": f.Text, "where": f.Where, "remark": f.Remark, "unsure": f.Unsure})
		}
		if !in.Holds && !open {
			return nil, fmt.Errorf("%w: a verdict that does not hold names at least one finding that is no remark", flow.ErrRefused)
		}
		got = map[string]any{"done": true, "holds": in.Holds, "findings": findings, "text": text}
	default:
		return nil, fmt.Errorf("%w: you say done, stuck, or verdict", flow.ErrRefused)
	}
	got["session"] = sessionID
	raw, err := json.Marshal(got)
	if err != nil {
		return nil, err
	}
	return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordStep, Step: &agentproto.FlowStep{Visit: v.ID, N: step.N, Got: string(raw), Nudges: step.Nudges}}}, nil
}

// restedStep looks at how the turn of a session a script started ended. One
// that ended without saying that the work is finished is asked once more;
// after two such turns in a row that changed nothing, and when its agent or
// its computer cannot go on, the script hears so and decides
// (docs/specs/workflows.md 9).
func (m *Module) restedStep(ctx context.Context, st *flow.State, sessionID string, outcome agentsvc.TurnOutcome) {
	v, step, ok := seatStep(st, sessionID)
	if !ok || step.Got != "" {
		return
	}
	next := agentproto.FlowStep{Visit: v.ID, N: step.N}
	give := func(why, text string) {
		raw, _ := json.Marshal(gave(why, text))
		next.Got, next.Nudges = string(raw), step.Nudges
	}
	switch status := strings.ToLower(strings.TrimSpace(outcome.Status)); {
	case notStarted(outcome):
		give("away", "Its session could not start a turn: "+orText(strings.TrimSpace(outcome.ErrorText), "it said no reason"))
	case outcome.ProjectAway():
		give("away", "The computer of its project is out of reach.")
	case outcome.IsRateLimited:
		give("limit", orText(outcome.ErrorText, "Its agent reached its usage limit."))
	case status == "interrupted":
		give("stopped", "Its turn was stopped.")
	case len(outcome.TouchedFiles) > 0:
		next.Nudges = 1 // it got somewhere: it is asked to go on
	case step.Nudges+1 >= 2:
		give("silent", "It ended two turns without saying that it is finished. It said last: "+cut(orText(outcome.AssistantItemText, outcome.AssistantText), 400))
	default:
		next.Nudges = step.Nudges + 1
	}
	_, _, _ = m.write(ctx, st.ID(), "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		if cv, cs, ok := seatStep(cur, sessionID); !ok || cv.ID != v.ID || cs.N != step.N || cs.Got != "" || cur.Phase() != agentproto.FlowRunning {
			return nil, nil
		}
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordStep, Step: &next}}, nil
	})
}
