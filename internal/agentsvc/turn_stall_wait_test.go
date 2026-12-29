package agentsvc

import (
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A wait longer than the auto-stop time used to end in a stop at once, without
// the warning that asks again (docs/specs/resource-protection.md 3).
func TestAWaitEndsInAWarningBeforeAStop(t *testing.T) {
	const timeout = 60 * time.Minute
	start := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		wait time.Duration
		want time.Duration
	}{
		{"no wait", 0, timeout},
		{"a wait within the limit", 30 * time.Minute, timeout},
		{"two hours", 2 * time.Hour, 2*time.Hour + 20*time.Minute},
		{"the longest", agentproto.MaxStallWait, agentproto.MaxStallWait + 20*time.Minute},
	} {
		var until time.Time
		if c.wait > 0 {
			until = start.Add(c.wait)
		}
		if got := StallStopAt(start.Add(timeout), until, timeout).Sub(start); got != c.want {
			t.Errorf("%s: stops after %v, want %v", c.name, got, c.want)
		}
	}
}

func TestStallMonitorWarnsAgainAfterALongWait(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), Drivers: map[string]ProviderDriver{agentproto.DriverClaude: &stallTestDriver{name: agentproto.DriverClaude}}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	proj, _, err := svc.AddProject("Wait", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude, Title: "Wait"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.store.UpdateSessionAny(sess.ID, true, func(s *agentproto.Session) bool { s.Status = "running"; return true }); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	const wait = 2 * time.Hour
	at := func(after time.Duration) stallEvalOutcome {
		return svc.stallMonitor.evaluateSessionSnapshot(stallEvalSnapshot{
			sessionID: sess.ID, turnID: "t1", lastActivityAt: start, extendedUntil: start.Add(wait), hasOpenTools: true,
		}, start.Add(after))
	}
	if out := at(wait - time.Minute); out.nextStall != nil || out.timedOut {
		t.Fatalf("during the wait: %+v", out)
	}
	if out := at(wait + time.Minute); out.nextStall == nil || out.timedOut {
		t.Fatalf("after the wait it should warn, not stop: %+v", out)
	}
	if out := at(wait + 21*time.Minute); !out.timedOut {
		t.Fatalf("an unanswered warning should stop the turn: %+v", out)
	}
}
