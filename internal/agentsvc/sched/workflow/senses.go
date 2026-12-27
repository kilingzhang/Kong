//go:build !ios && !android

package workflow

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/http"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// Waiting for something to happen (docs/specs/workflows.md 3.4). A call to a
// run's address is a record of the run at once, so that none is lost: not
// while no node listens yet, and not when Kong restarts. Everything else is
// noticed outside and told here.

// listen judges a condition that waits for something to happen, when its
// node is entered and now and then later.
func (m *Module) listen(ctx context.Context, st *flow.State, v agentproto.FlowVisit, cond int, c agentproto.FlowCondition) outcome {
	sense, err := c.Listens()
	if err != nil {
		return outcome{text: "It cannot be waited for: " + err.Error()}
	}
	if sense.Type == agentproto.BotTriggerWebhook {
		for _, call := range st.Untaken() {
			if sense.Holds(call.Text) {
				return outcome{ok: true, text: agentproto.FlowWhyCalled.Text(), value: call.Text, call: call.ID}
			}
		}
		return outcome{pending: true}
	}
	if m.world == nil {
		return outcome{text: "This Kong has no senses to wait with."}
	}
	got, err := m.world.Sensed(ctx, flow.Listen{Flow: st.ID(), Visit: v.ID, Cond: cond, Sense: sense})
	if err != nil {
		return outcome{text: "It cannot be waited for: " + err.Error()}
	}
	return outcome{ok: got.OK, pending: !got.OK, text: got.Text, value: got.Heard}
}

// Sensed takes what happened for a condition that waits for it, or why Kong
// cannot tell now. It counts for a run that is paused too.
func (m *Module) Sensed(ctx context.Context, l flow.Listen, got agentproto.FlowSensed) {
	ctx = context.WithoutCancel(ctx)
	_, wrote, err := m.write(ctx, l.Flow, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		v, ok := cur.Visit(l.Visit)
		if !ok || v.LeftMs != 0 || cur.Phase() == agentproto.FlowOver {
			return nil, nil
		}
		known, waits := factOf(v, l.Cond)
		if !waits || !known.Pending || !got.OK && known.Output == got.Text {
			return nil, nil
		}
		node, _ := cur.Graph().Node(v.Node)
		c, ok := flow.ConditionAt(node, l.Cond)
		if !ok || c.Kind != agentproto.FlowFactEvent {
			return nil, nil
		}
		t := flow.Todo{Kind: flow.TodoFact, Visit: v.ID, Node: node, Cond: l.Cond, Condition: c}
		if l.Cond == agentproto.FlowCondRule {
			t.Kind = flow.TodoRule
		}
		f, problem := settle(t, outcome{ok: got.OK, pending: !got.OK, text: got.Text, value: got.Heard})
		if problem != "" {
			return []agentproto.FlowRecord{waitRec(v.ID, agentproto.FlowWaitStuck, problem, 0)}, nil
		}
		if f.Pending {
			return []agentproto.FlowRecord{factRec(f), waitRec(v.ID, agentproto.FlowWaitFact, orText(got.Text, c.Words), 0)}, nil
		}
		return []agentproto.FlowRecord{factRec(f)}, nil
	})
	if err == nil && wrote {
		m.Look(ctx, l.Flow)
	}
}

// Call takes a request that came to the address of a run. status is the HTTP
// status to answer with; found is false when there is no such address.
func (m *Module) Call(ctx context.Context, id, key, text string) (status int, found bool) {
	st, err := m.flows.State(id)
	if err != nil || st.Start().Hook == "" || !st.Drawing().Calls() {
		return 0, false
	}
	if subtle.ConstantTimeCompare([]byte(key), []byte(st.Start().Hook)) != 1 {
		return http.StatusUnauthorized, true
	}
	if st.Phase() == agentproto.FlowOver {
		return http.StatusGone, true
	}
	ctx = context.WithoutCancel(ctx)
	call := agentproto.FlowCall{ID: rand.Text(), Text: agentproto.TruncateUTF8Bytes(text, agentproto.MaxFlowHeard)}
	_, _, err = m.write(ctx, id, "", kong, func(*flow.State) ([]agentproto.FlowRecord, error) {
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordCall, Call: &call}}, nil
	})
	switch {
	case errors.Is(err, flow.ErrTooManyCalls):
		return http.StatusTooManyRequests, true
	case err != nil && m.isOver(id): // it ended while the call came in
		return http.StatusGone, true
	case err != nil:
		return http.StatusInternalServerError, true
	}
	go m.Look(ctx, id)
	return http.StatusAccepted, true
}

func (m *Module) isOver(id string) bool {
	st, err := m.flows.State(id)
	return err == nil && st.Phase() == agentproto.FlowOver
}
