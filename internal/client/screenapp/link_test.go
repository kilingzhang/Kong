package screenapp

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"kong/internal/kongproto"
)

const helperEnv = "KONG_SCREENAPP_TEST_HELPER"

// TestMain doubles as a screen app: it answers the first command and stays
// until the link closes.
func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) != "1" {
		os.Exit(m.Run())
	}
	link := Connect()
	first := <-link.Commands()
	// Stray output must not break the link.
	_, _ = os.Stdout.WriteString("native noise\n")
	link.Send(Event{Kind: EventReady, Section: first.Host.Label})
	for c := range link.Commands() {
		if c.Kind == CommandClose {
			break
		}
	}
	link.Send(Event{Kind: EventSettings, Section: "closing"})
	link.Close()
	os.Exit(0)
}

func startHelper(t *testing.T) (*Process, <-chan Event, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	events, exited := make(chan Event, 8), make(chan struct{})
	p, err := Start(StartOptions{
		Command: cmd,
		OnEvent: func(e Event) { events <- e },
		OnExit:  func() { close(exited) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	p.Send(Command{Kind: CommandOpen, Host: &kongproto.HostRecord{Label: "Studio"}})
	return p, events, exited
}

func next[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func TestLinkCarriesCommandsAndEvents(t *testing.T) {
	p, events, exited := startHelper(t)
	if e := next(t, events); e.Kind != EventReady || e.Section != "Studio" {
		t.Fatalf("first event: %+v", e)
	}
	p.Close()
	if e := next(t, events); e.Section != "closing" {
		t.Fatalf("an event sent while closing was lost: %+v", e)
	}
	next(t, exited)
	next(t, p.Done())
	p.Send(Command{Kind: CommandShow})
}
