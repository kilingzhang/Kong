package kongd

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// frame reads the stream's next frame of any type.
func (h *testEvents) frame(t *testing.T) (kind string, line []byte) {
	t.Helper()
	giveUp := time.AfterFunc(5*time.Second, h.drop)
	defer giveUp.Stop()
	line, err := h.lines.ReadBytes('\n')
	if err != nil {
		t.Fatalf("events stream ended: %v", err)
	}
	var head struct {
		Type    string `json:"type"`
		Payload struct {
			Type string `json:"type"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		t.Fatalf("bad frame %q: %v", line, err)
	}
	if head.Type == kongproto.EventsFrameEvent {
		return head.Payload.Type, line
	}
	return head.Type, line
}

// A client that comes for the first time, or that missed events, gets the
// server's state on the events stream itself, before every event that follows
// it. One that missed nothing gets only its events.
func TestEventsStreamBringsTheStateItsClientLacks(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	hc := unixHTTPClient(filepath.Join(dir, "s.sock"))
	ask, _ := json.Marshal(kongrpc.BootstrapInput{})
	tell := func(what string) {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		srv.broadcastAllLocked(what, map[string]any{})
	}
	open := func(epoch string, cursor uint64, bootstrap json.RawMessage) *testEvents {
		t.Helper()
		h, code := openTestEvents(t, hc, "http://kong", "", kongproto.EventsOpen{
			ClientID: "client:state", Epoch: epoch, Cursor: cursor, Bootstrap: bootstrap,
			Info: &kongproto.ClientSelfInfo{Label: "state", Kind: "cli"},
		})
		if code != http.StatusOK {
			t.Fatalf("open: %d", code)
		}
		return h
	}
	// The state is the first frame, and no event it covers follows it.
	wantState := func(h *testEvents) {
		t.Helper()
		kind, line := h.frame(t)
		if kind != kongproto.EventsFrameBootstrap {
			t.Fatalf("the first frame is %s, want the state", kind)
		}
		var frame kongproto.EventsBootstrap
		var boot kongrpc.BootstrapOutput
		if err := json.Unmarshal(line, &frame); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(frame.Reply, &boot); err != nil {
			t.Fatal(err)
		}
		if boot.ClientID != "client:state" || boot.ServerStatus.HostID != srv.hostID {
			t.Fatalf("the state is of client %q on %q", boot.ClientID, boot.ServerStatus.HostID)
		}
	}

	h := open("", 0, ask)
	if !h.welcome.Bootstrap {
		t.Fatalf("the welcome of a new client announces no state: %+v", h.welcome)
	}
	wantState(h)
	tell("first")
	ev := h.next(t, "first")
	epoch := h.welcome.Epoch
	h.drop()

	tell("missed")
	h = open(epoch, ev.Seq, ask)
	if !h.welcome.Resumed || h.welcome.Bootstrap {
		t.Fatalf("a client that missed nothing was welcomed with %+v", h.welcome)
	}
	for kind := ""; kind != "missed"; {
		if kind, _ = h.frame(t); kind == kongproto.EventsFrameBootstrap {
			t.Fatal("a client that missed nothing got the state")
		}
	}
	h.drop()

	h = open("another", ev.Seq, ask)
	if h.welcome.Resumed || !h.welcome.Bootstrap {
		t.Fatalf("a client that missed events was welcomed with %+v", h.welcome)
	}
	wantState(h)
	tell("after")
	h.next(t, "after")
	h.drop()

	// One that does not ask is told only that it missed events.
	h = open("another", ev.Seq, nil)
	if h.welcome.Resumed || h.welcome.Bootstrap {
		t.Fatalf("a client that does not ask was welcomed with %+v", h.welcome)
	}
	tell("unasked")
	if ev := h.next(t, "unasked"); ev.Seq <= h.welcome.Seq {
		t.Fatalf("event %d after a welcome at %d", ev.Seq, h.welcome.Seq)
	}
}
