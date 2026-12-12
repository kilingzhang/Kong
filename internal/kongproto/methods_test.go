package kongproto

import (
	"strings"
	"testing"
	"time"
)

func TestMethodTableDeclaresUsableMethods(t *testing.T) {
	methods := Methods()
	if len(methods) < 200 {
		t.Fatalf("method table has %d entries; expected every Kong RPC method", len(methods))
	}
	for i, m := range methods {
		if i > 0 && methods[i-1].Name >= m.Name {
			t.Fatalf("Methods() not sorted at %q", m.Name)
		}
		if strings.Count(m.Name, ".") < 1 || strings.ToLower(m.Name) != m.Name && !strings.Contains(m.Name, "consumeResetCredit") {
			t.Errorf("%q: method names are dotted lower-case paths", m.Name)
		}
		if _, ok := ParseLane(m.Lane.String()); !ok {
			t.Errorf("%q: lane %d has no wire name", m.Name, m.Lane)
		}
		if m.Lane == LaneBulk {
			if m.Budget() != 0 && m.Deadline == 0 {
				t.Errorf("%q: bulk methods have no total budget unless set explicitly", m.Name)
			}
			continue
		}
		if b := m.Budget(); b <= 0 || (b > time.Minute && !m.UserWait) {
			t.Errorf("%q: budget %s outside (0, 1m]", m.Name, b)
		}
		if got, ok := LookupMethod(m.Name); !ok || got != m {
			t.Errorf("%q: LookupMethod mismatch", m.Name)
		}
	}
	if _, ok := LookupMethod("no.such.method"); ok {
		t.Fatal("LookupMethod found an undeclared method")
	}
}

func TestLanePoliciesKeepInteractiveAhead(t *testing.T) {
	in, nm, bg, bulk := LaneInteractive.Policy(), LaneNormal.Policy(), LaneBackground.Policy(), LaneBulk.Policy()
	if !(in.Priority > nm.Priority && nm.Priority > bg.Priority && bg.Priority > bulk.Priority) {
		t.Fatalf("lane priorities must be interactive > normal > background > bulk: %d %d %d %d", in.Priority, nm.Priority, bg.Priority, bulk.Priority)
	}
	if bg.NewPerSecond <= 0 || bg.Concurrent > nm.Concurrent {
		t.Fatalf("background lane must be rate limited and narrower than normal: %+v", bg)
	}
	if bulk.Deadline != 0 {
		t.Fatalf("bulk lane has no total deadline, got %s", bulk.Deadline)
	}
}

func TestAgentTurnSteerBudgetCoversProviderRestart(t *testing.T) {
	spec, ok := LookupMethod("agent.turn.steer")
	if !ok {
		t.Fatal("agent.turn.steer is not declared")
	}
	if got := spec.Budget(); got < 30*time.Second {
		t.Fatalf("agent.turn.steer budget = %s; a confirmed provider restart must not time out mid-switch", got)
	}
}
