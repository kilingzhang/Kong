//go:build !ios && !android

package room

import (
	"context"
	"fmt"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestALaterRunCoversAnEarlierCheck(t *testing.T) {
	for _, tc := range []struct {
		later, earlier string
		want           bool
	}{
		{"python3 -m unittest", "python3 -m unittest -v", true},
		{"python3 -m unittest 2>&1", "python3 -m unittest test_todo.OldDataTest -v", true},
		{"pytest", "pytest tests/test_a.py", true},
		{"go test ./...", "go test ./a", true},
		{"go test ./a", "go test -run TestX ./a", true},
		{"go vet ./a && go test ./a", "go test ./a", true},
		{"go test ./b", "go test ./a", false},
		{"go test ./a", "go test ./...", false},
		{"go vet ./...", "go test ./...", false},
		{"make", "make test", false},
		{"cd web && pytest", "pytest", false},
		{"pytest", "cd web && pytest", false},
	} {
		if got := coversCheck(tc.later, tc.earlier); got != tc.want {
			t.Errorf("coversCheck(%q, %q) = %v", tc.later, tc.earlier, got)
		}
	}
}

func TestAFixedCheckNoLongerCountsAsFailed(t *testing.T) {
	first := command("python3 -m unittest -v", 1, "FAILED (errors=16)")
	for name, tc := range map[string]struct {
		second agentproto.TurnItem
		left   int
	}{
		"passed in another form": {command("python3 -m unittest", 0, "OK"), 1},
		"hidden by a pipe":       {command("git status --short && python3 -m unittest 2>&1 | tail -3", 0, "OK"), 0},
		"the same, piped":        {command("python3 -m unittest -v | tail -3", 0, "OK"), 0},
	} {
		for _, sameTurn := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, same turn %v", name, sameTurn), func(t *testing.T) {
				h := newFakeHost(t, "s1")
				m := newModule(t, h)
				room := openTestRoom(t, h, m, "s1")
				mustNext(t, h, "s1")
				ran := func(items ...agentproto.TurnItem) agentsvc.TurnOutcome {
					return agentsvc.TurnOutcome{Status: "completed", TurnItems: items}
				}
				take := func(string) {
					_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Add tests", Changes: []string{"test_todo.py"}}})
					mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
				}
				if sameTurn {
					turnOutcome(t, h, m, "s1", take, ran(first, tc.second))
				} else {
					turnOutcome(t, h, m, "s1", take, ran(first))
					if got := agentproto.LatestChecks(taskNow(t, m, room.ID, "t1").Checks); len(got) != 1 || got[0].Passed {
						t.Fatalf("the failure shows until it is fixed: %+v", got)
					}
					drain(h)
					turnOutcome(t, h, m, "s1", nil, ran(tc.second))
				}
				got := agentproto.LatestChecks(taskNow(t, m, room.ID, "t1").Checks)
				if len(got) != tc.left {
					t.Fatalf("checks left = %+v, want %d", got, tc.left)
				}
				for _, c := range got {
					if !c.Passed {
						t.Fatalf("a fixed check still shows as failed: %+v", c)
					}
				}
			})
		}
	}
}
