//go:build !ios && !android

package room

import (
	"context"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// fakeGoals sets goals on the fake host's sessions and records the order.
type fakeGoals struct {
	h            *fakeHost
	startedEarly bool // a goal was set before anybody was woken
	paused       []string
}

func (g *fakeGoals) Prepare(text string) (string, func(context.Context, string) error, error) {
	return strings.TrimSpace(text), func(_ context.Context, sessionID string) error {
		g.h.mu.Lock()
		defer g.h.mu.Unlock()
		g.startedEarly = len(g.h.pending) == 0
		g.h.sessions[sessionID].Schedulers.Goal = &agentproto.GoalState{Status: "active", Objective: text}
		return nil
	}, nil
}

func (g *fakeGoals) Pause(_ context.Context, sessionID string) {
	g.paused = append(g.paused, sessionID)
}

// TestAHiveThatKeepsGoingSetsAGoalOnItsLead is docs/specs/hive.md 4.11: the
// lead has the goal from its first turn, cannot call it complete while the
// hive has work, and is woken for it when another member finishes the hive.
func TestAHiveThatKeepsGoingSetsAGoalOnItsLead(t *testing.T) {
	h := newFakeHost(t, "lead")
	h.sessions["lead"].ProjectID = "p1"
	m, _ := withStarter(t, h)
	goals := &fakeGoals{h: h}
	m.goals = goals
	ctx := context.Background()

	room, err := m.OpenByPerson(ctx, PersonOpen{ProjectID: "p1", SessionID: "lead", Goal: "Fix the login", With: []With{{Agent: "claude"}}, KeepGoing: true})
	if err != nil {
		t.Fatal(err)
	}
	if !goals.startedEarly || h.session("lead").Schedulers.Goal == nil {
		t.Fatal("the lead's goal must be set before it is woken")
	}
	if m.HoldsGoal("lead") {
		t.Fatal("a lead that split nothing may complete its goal")
	}
	other := room.Members[1]
	if _, err := m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Client", ChangesNothing: true}, {Title: "Server", ChangesNothing: true}, {Title: "Docs", ChangesNothing: true}}); err != nil {
		t.Fatal(err)
	}
	if !m.HoldsGoal("lead") || m.HoldsGoal(other.SessionID) {
		t.Fatal("unfinished tasks hold the lead's goal, and nobody else's")
	}
	// The lead does two tasks, so the other member checks the whole.
	for i, mid := range []string{"m1", "m1", other.ID} {
		task := []string{"t1", "t2", "t3"}[i]
		for _, action := range []string{agentproto.RoomTaskTake, agentproto.RoomTaskDone} {
			if err := m.ChangeTask(ctx, room.ID, mid, agentproto.RoomTaskChange{Task: task, Action: action, Result: "done"}); err != nil {
				t.Fatal(task, action, err)
			}
		}
	}
	m.organize(ctx, room.ID, "lead")
	for _, ok := h.next(); ok; _, ok = h.next() {
	}
	m.mu.Lock()
	clear(m.rooms[room.ID].queued)
	m.mu.Unlock()

	if _, err := m.FinishReview(ctx, room.ID, other.ID, "Login works"); err != nil {
		t.Fatal(err)
	}
	w, ok := h.next()
	if !ok || w.sessionID != "lead" || !strings.Contains(w.prompt, "goal_complete") || !strings.Contains(w.prompt, "Login works") {
		t.Fatalf("the finished hive did not wake the lead for its goal: %+v", w)
	}
	if m.HoldsGoal("lead") {
		t.Fatal("a finished hive holds no goal")
	}
	if err := m.End(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	if len(goals.paused) != 1 || goals.paused[0] != "lead" {
		t.Fatalf("ending the hive paused %v", goals.paused)
	}
}
