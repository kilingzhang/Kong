package kongrpc

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// eventsScript is a server whose events streams follow a script: the n-th open
// is answered by the n-th scene.
type eventsScript struct {
	scenes []func(*eventsScene)
	// state answers a server.bootstrap sent as a request of its own.
	state func(asked int) (any, *kongproto.APIError)

	mu    sync.Mutex
	opens []kongproto.EventsOpen
	asked []BootstrapInput
}

type eventsScene struct {
	w    http.ResponseWriter
	open kongproto.EventsOpen
	gone <-chan struct{}
}

func (s *eventsScript) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if method, isCall := strings.CutPrefix(r.URL.Path, kongproto.RPCPathPrefix); isCall {
		if method != "server.bootstrap" || s.state == nil {
			_, _ = io.WriteString(w, "{}")
			return
		}
		var in BootstrapInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.mu.Lock()
		s.asked = append(s.asked, in)
		n := len(s.asked)
		s.mu.Unlock()
		out, apiErr := s.state(n)
		if apiErr != nil {
			w.WriteHeader(apiErr.Status)
			out = apiErr
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	var open kongproto.EventsOpen
	_ = json.NewDecoder(r.Body).Decode(&open)
	s.mu.Lock()
	s.opens = append(s.opens, open)
	n := len(s.opens)
	s.mu.Unlock()
	if n > len(s.scenes) {
		<-r.Context().Done()
		return
	}
	s.scenes[n-1](&eventsScene{w: w, open: open, gone: r.Context().Done()})
}

func (s *eventsScript) seen() ([]kongproto.EventsOpen, []BootstrapInput) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.opens), slices.Clone(s.asked)
}

func (e *eventsScene) write(text string) {
	_, _ = io.WriteString(e.w, text)
	e.w.(http.Flusher).Flush()
}

func (e *eventsScene) send(frame any) {
	raw, _ := json.Marshal(frame)
	e.write(string(raw) + "\n")
}

func (e *eventsScene) welcome(epoch string, seq uint64, resumed, bootstrap bool) {
	e.send(kongproto.EventsWelcome{
		Type: kongproto.EventsFrameWelcome, ClientID: e.open.ClientID, Epoch: epoch, Seq: seq,
		Resumed: resumed, Bootstrap: bootstrap,
	})
}

func (e *eventsScene) event(seq uint64, name string) {
	e.send(kongproto.EventMessage{Type: kongproto.EventsFrameEvent, Seq: seq, Payload: kongproto.ControlEvent{Type: name}})
}

func (e *eventsScene) stay() { <-e.gone }

func stateOf(host string) BootstrapOutput {
	return BootstrapOutput{ServerStatus: kongproto.ServerStatus{HostID: host}}
}

func stateFrame(host string) string {
	reply, _ := json.Marshal(stateOf(host))
	frame, _ := json.Marshal(kongproto.EventsBootstrap{Type: kongproto.EventsFrameBootstrap, Reply: reply})
	return string(frame) + "\n"
}

// scriptedClient connects to script and notes everything the client reports,
// in order.
type scriptedClient struct {
	mu   sync.Mutex
	said []string
}

func (c *scriptedClient) note(what string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.said = append(c.said, what)
}

func (c *scriptedClient) waitFor(t *testing.T, want ...string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		said := slices.Clone(c.said)
		c.mu.Unlock()
		if slices.Equal(said, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the client reported\n%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func connectScripted(t *testing.T, script *eventsScript, change func(*ClientOptions)) (*Client, *scriptedClient, error) {
	t.Helper()
	ts := httptest.NewServer(script)
	t.Cleanup(ts.Close)
	c := &scriptedClient{}
	known := uint64(0)
	opts := ClientOptions{
		Endpoint: "unix:///nowhere",
		CustomDial: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", ts.Listener.Addr().String())
		},
		Bootstrap: func() BootstrapInput {
			known++
			return BootstrapInput{KnownIndexRevision: known}
		},
		OnBootstrap:   func(_ *Client, boot BootstrapOutput) { c.note("state " + boot.ServerStatus.HostID) },
		OnEvent:       func(ev SequencedEvent) { c.note("event " + ev.Type) },
		OnDisconnect:  func(error) { c.note("down") },
		OnReopenError: func(error) { c.note("reopen failed") },
		OnReconnect: func(reset bool) {
			if reset {
				c.note("up after a reset")
			} else {
				c.note("up")
			}
		},
	}
	if change != nil {
		change(&opts)
	}
	cli, err := ConnectControl(t.Context(), opts)
	if err == nil {
		t.Cleanup(cli.Abandon)
	}
	return cli, c, err
}

func TestStateArrivesBeforeTheEventsThatFollowIt(t *testing.T) {
	release := make(chan struct{})
	script := &eventsScript{scenes: []func(*eventsScene){
		func(e *eventsScene) {
			e.welcome("one", 4, true, true)
			e.write(stateFrame("first"))
			e.event(5, "five")
			<-release
			// The stream ends; the client missed nothing.
		},
		func(e *eventsScene) {
			e.welcome("one", 5, true, false)
			e.event(6, "six")
			<-release
		},
		func(e *eventsScene) {
			// The client was away for too long.
			e.welcome("two", 1, false, true)
			e.write(stateFrame("second"))
			e.event(2, "two")
			e.stay()
		},
	}}
	slow := make(chan struct{})
	cli, c, err := connectScripted(t, script, func(o *ClientOptions) {
		take := o.OnBootstrap
		o.OnBootstrap = func(cli *Client, boot BootstrapOutput) {
			// An event that is there already has to wait.
			select {
			case <-slow:
			case <-time.After(50 * time.Millisecond):
			}
			take(cli, boot)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	c.waitFor(t, "state first", "event five")
	if got := cli.ServerHostID(); got != "first" {
		t.Fatalf("the client takes its server for %q", got)
	}
	close(slow)
	release <- struct{}{}
	c.waitFor(t, "state first", "event five", "down", "up", "event six")
	release <- struct{}{}
	c.waitFor(t, "state first", "event five", "down", "up", "event six", "down", "state second", "event two")

	opens, asked := script.seen()
	if len(asked) != 0 {
		t.Fatalf("the client asked for the state %d times more", len(asked))
	}
	for i, open := range opens {
		var in BootstrapInput
		if err := json.Unmarshal(open.Bootstrap, &in); err != nil || in.KnownIndexRevision != uint64(i+1) {
			t.Errorf("open %d asks for the state with %s", i+1, open.Bootstrap)
		}
	}
	if opens[1].Epoch != "one" || opens[1].Cursor != 5 || opens[2].Cursor != 6 {
		t.Errorf("the client resumed from %s/%d and %s/%d", opens[1].Epoch, opens[1].Cursor, opens[2].Epoch, opens[2].Cursor)
	}
}

// A server of version 0.2.69-beta.6 or older does not know the request in the
// open.
func TestStateFromAServerThatWantsToBeAsked(t *testing.T) {
	drop := make(chan struct{})
	script := &eventsScript{
		state: func(asked int) (any, *kongproto.APIError) { return stateOf([]string{"first", "second"}[asked-1]), nil },
		scenes: []func(*eventsScene){
			func(e *eventsScene) {
				e.welcome("one", 4, true, false)
				e.event(5, "five")
				<-drop
			},
			func(e *eventsScene) {
				e.welcome("two", 0, true, false)
				e.event(1, "one")
				e.stay()
			},
		},
	}
	_, c, err := connectScripted(t, script, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.waitFor(t, "state first", "event five")
	close(drop)
	c.waitFor(t, "state first", "event five", "down", "state second", "event one")
}

func TestStreamWithoutItsStateStartsOver(t *testing.T) {
	drop := make(chan struct{})
	script := &eventsScript{scenes: []func(*eventsScene){
		func(e *eventsScene) {
			e.welcome("one", 4, true, true)
			e.write(stateFrame("first"))
			<-drop
		},
		func(e *eventsScene) {
			e.welcome("two", 9, false, true)
			e.write(stateFrame("cut")[:20])
		},
		func(e *eventsScene) {
			e.welcome("two", 11, false, true)
			e.write(stateFrame("second"))
			e.event(12, "twelve")
			e.stay()
		},
	}}
	_, c, err := connectScripted(t, script, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.waitFor(t, "state first")
	close(drop)
	c.waitFor(t, "state first", "down", "reopen failed", "state second", "event twelve")
	opens, _ := script.seen()
	if opens[2].Epoch != "one" || opens[2].Cursor != 4 {
		t.Fatalf("after a stream without its state the client resumed from %s/%d, whose state it never had", opens[2].Epoch, opens[2].Cursor)
	}
}

func TestConnectFailsWithoutTheState(t *testing.T) {
	script := &eventsScript{scenes: []func(*eventsScene){func(e *eventsScene) {
		e.welcome("one", 4, true, true)
		e.write(stateFrame("cut")[:20])
	}}}
	if _, c, err := connectScripted(t, script, nil); err == nil || len(c.said) != 0 {
		t.Fatalf("connected without the state: %v, reported %v", err, c.said)
	}
}

// The state takes as long as the road needs. It fails only when it stops
// arriving.
func TestSlowStateArrivesAndASilentOneFails(t *testing.T) {
	const stall = 150 * time.Millisecond
	connect := func(scene func(*eventsScene)) (*scriptedClient, error) {
		ts := httptest.NewServer(&eventsScript{scenes: []func(*eventsScene){scene}})
		defer ts.Close()
		c := &scriptedClient{}
		cli := &Client{endpoint: ts.URL, id: "client:test", testStall: stall, dataTickets: map[string]cachedDataTicket{}, opts: ClientOptions{
			Bootstrap:   func() BootstrapInput { return BootstrapInput{} },
			OnBootstrap: func(_ *Client, boot BootstrapOutput) { c.note("state " + boot.ServerStatus.HostID) },
			OnEvent:     func(ev SequencedEvent) { c.note("event " + ev.Type) },
		}}
		cli.life, cli.endLife = context.WithCancel(context.Background())
		defer cli.Abandon()
		err := cli.startEvents(t.Context())
		if err == nil {
			c.waitFor(t, "state far away", "event five")
		}
		return c, err
	}

	started := time.Now()
	_, err := connect(func(e *eventsScene) {
		e.welcome("one", 4, true, true)
		frame := stateFrame("far away")
		for len(frame) > 0 {
			n := min(len(frame), len(stateFrame("far away"))/12+1)
			e.write(frame[:n])
			frame = frame[n:]
			time.Sleep(stall / 3)
		}
		// Once the client has the state, the stream may be silent.
		time.Sleep(2 * stall)
		e.event(5, "five")
		e.stay()
	})
	if err != nil {
		t.Fatalf("a state that kept arriving for %v was given up: %v", time.Since(started), err)
	}
	if took := time.Since(started); took < 3*stall {
		t.Fatalf("the test's state arrived in %v, too fast to show anything", took)
	}

	_, err = connect(func(e *eventsScene) {
		e.welcome("one", 4, true, true)
		e.write(stateFrame("far away")[:20])
		e.stay()
	})
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeStalled {
		t.Fatalf("a state that stopped arriving: %v", err)
	}
}

func TestLostEventsBringTheStateAgain(t *testing.T) {
	script := &eventsScript{
		state: func(asked int) (any, *kongproto.APIError) {
			if asked == 2 {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, http.StatusInternalServerError, "no state")
			}
			return stateOf("by request"), nil
		},
		scenes: []func(*eventsScene){
			func(e *eventsScene) {
				e.welcome("one", 4, true, true)
				e.write(stateFrame("first"))
				e.event(5, "five")
				e.send(kongproto.EventsReset{Type: kongproto.EventsFrameReset})
				e.event(8, "eight")
				e.send(kongproto.EventsReset{Type: kongproto.EventsFrameReset})
				e.event(20, "twenty")
				e.stay()
			},
			func(e *eventsScene) {
				e.welcome("one", 30, false, true)
				e.write(stateFrame("again"))
				e.stay()
			},
		},
	}
	_, c, err := connectScripted(t, script, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The second time the state cannot be had: the stream starts over.
	c.waitFor(t, "state first", "event five", "state by request", "event eight", "down", "state again")
	opens, asked := script.seen()
	if len(asked) != 2 || opens[1].Epoch != "" {
		t.Fatalf("asked %d times, then opened with epoch %q", len(asked), opens[1].Epoch)
	}
}
