//go:build darwin && !ios

package termsvc

import (
	"os"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/resourcediag"
)

func TestTerminalIncidentRestoresOnlyUnrevokedOriginalRoot(t *testing.T) {
	id, err := resourcediag.ProcessIdentity(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var restored []resourcediag.Event
	service := NewServiceWithResourceEvents(nil, nil, func(e resourcediag.Event) { restored = append(restored, e) })
	root := resourcediag.Event{Kind: "root_start", Group: "terminal", SessionID: "A", PID: id.PID, Started: id.Started}
	service.sessions["term"] = &session{svc: service, id: "term", agentSessionID: "A", resourceProcess: root}
	event := resourcediag.Exceedance{SessionID: "A", Processes: []resourcediag.Identity{id}}
	dir := t.TempDir()
	if err := service.RememberResourceTerminals(event, dir, "previous"); err != nil {
		t.Fatal(err)
	}
	check := func(e resourcediag.Exceedance, instance string, count int) {
		t.Helper()
		restored = nil
		fresh := NewServiceWithResourceEvents(nil, nil, func(e resourcediag.Event) { restored = append(restored, e) })
		if err := fresh.RestoreResourceTerminals(e, dir, instance); err != nil {
			t.Fatal(err)
		}
		if len(restored) != count || count > 0 && restored[0] != root {
			t.Fatalf("restored %+v", restored)
		}
	}
	check(event, "previous", 0)
	check(event, "new", 1)
	event.SessionID = "B"
	check(event, "new", 0)
	event.SessionID = "A"
	if _, err := service.BindAgentSession(kongproto.BindSessionParams{TerminalID: "term", AgentSessionID: "B"}); err != nil {
		t.Fatal(err)
	}
	check(event, "new", 0)
}
