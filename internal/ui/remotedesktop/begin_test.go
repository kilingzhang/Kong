package remotedesktop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testrpc"
)

// openingHost is a computer that notes in which order it is asked for things.
type openingHost struct {
	mu       sync.Mutex
	displays []kongproto.RemoteHostDisplay
	// answers, if set, is closed to let the host tell what it is.
	answers chan struct{}
	// refuse, if set, says why a stream cannot begin.
	refuse func(kongproto.RemoteHostCaptureOptions) *kongproto.APIError
	starts []kongproto.RemoteHostCaptureOptions
	stops  []string
	live   map[string]*kongrpc.WSConn
}

func startOpeningHost(t *testing.T, displays ...uint32) (*openingHost, *kongrpc.Client) {
	h := &openingHost{live: map[string]*kongrpc.WSConn{}}
	h.show(displays...)
	srv := httptest.NewServer(&testrpc.Server{
		Features: []string{kongproto.FeatureRemoteHostV1},
		Handle:   h.handle,
		Other:    http.HandlerFunc(h.stream),
	})
	t.Cleanup(srv.Close)
	return h, dialAppModeTestControlClient(t, strings.TrimPrefix(srv.URL, "http://"))
}

// show gives the host the displays with these IDs, the first being its main one.
func (h *openingHost) show(ids ...uint32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.displays = nil
	for i, id := range ids {
		h.displays = append(h.displays, kongproto.RemoteHostDisplay{ID: id, Name: "Display", Width: 1920, Height: 1080, IsMain: i == 0})
	}
}

func (h *openingHost) handle(req testrpc.Request) (any, *kongproto.APIError) {
	switch req.Method {
	case "remotehost.status", "remotehost.displays":
		if h.answers != nil {
			<-h.answers
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch req.Method {
	case "remotehost.status":
		return kongproto.RemoteHostStatus{RemoteDesktopControl: true, ScreenRecording: kongproto.RemoteHostPermissionGranted}, nil
	case "remotehost.displays":
		return map[string]any{"displays": h.displays}, nil
	case "remotehost.capture.stop":
		var in struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(req.Params, &in)
		h.stops = append(h.stops, in.SessionID)
	}
	return map[string]any{}, nil
}

func (h *openingHost) stream(w http.ResponseWriter, r *http.Request) {
	var opts kongproto.RemoteHostCaptureOptions
	if r.URL.Path != "/api/host/stream" || json.Unmarshal([]byte(r.URL.Query().Get("start")), &opts) != nil {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	h.starts = append(h.starts, opts)
	id := "rhs_" + string(rune('0'+len(h.starts)))
	shown := opts.Target.DisplayID
	if shown == 0 {
		shown = h.displays[0].ID
	}
	refuse := h.refuse
	h.mu.Unlock()
	if refuse != nil {
		if err := refuse(opts); err != nil {
			w.WriteHeader(err.Status)
			_ = json.NewEncoder(w).Encode(err)
			return
		}
	}
	ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{AllowedSubprotocols: []string{kongproto.RemoteHostProtocol}})
	if err != nil {
		return
	}
	defer ws.ForceClose()
	h.mu.Lock()
	h.live[id] = ws
	h.mu.Unlock()
	cfg, _ := json.Marshal(map[string]any{
		"type": "stream.config", "session_id": id, "display_id": shown, "codec": kongproto.RemoteHostCodecJPEG, "fps": 30,
	})
	if ws.WriteText(cfg) != nil {
		return
	}
	for {
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
	}
}

func (h *openingHost) asked() (starts []kongproto.RemoteHostCaptureOptions, stops []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.starts), slices.Clone(h.stops)
}

func (h *openingHost) cut(id string) {
	h.mu.Lock()
	ws := h.live[id]
	h.mu.Unlock()
	ws.ForceClose()
}

// openTestSession makes the session of a computer that is being connected.
func openTestSession(t *testing.T, r *Controller, ah *asyncFakeHost, change func(*remoteDesktopState)) (st *remoteDesktopState, wish *captureWish) {
	ah.syncUI(t, func() {
		st = r.remoteDesktopState()
		st.open = true
		st.gen = 1
		st.appLib.viewMode = rdViewModeDesktop
		st.phase = remoteDesktopConnecting
		if change != nil {
			change(st)
		}
		wish = r.earlyWish(st)
	})
	return st, wish
}

func TestTheStreamIsAskedForBeforeTheHostHasAnswered(t *testing.T) {
	h, cli := startOpeningHost(t, 7, 8)
	h.answers = make(chan struct{})
	r, ah := newAsyncTestController(t)
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })
	st, wish := openTestSession(t, r, ah, nil)

	go r.openSession(1, cli, wish)
	waitUntilOnAsyncUI(t, ah, func() bool {
		starts, _ := h.asked()
		return len(starts) == 1
	})
	close(h.answers)
	waitUntilOnAsyncUI(t, ah, func() bool { return st.phase == remoteDesktopStreaming })
	ah.syncUI(t, func() {
		if st.sessionID != "rhs_1" || st.target.DisplayID != 7 {
			t.Fatalf("shows %q of display %d", st.sessionID, st.target.DisplayID)
		}
	})
	if starts, stops := h.asked(); len(starts) != 1 || starts[0].Target.DisplayID != 0 || len(stops) != 0 {
		t.Fatalf("starts %+v, stops %v", starts, stops)
	}
}

func TestAnEarlyStreamOfTheWrongDisplayIsEnded(t *testing.T) {
	h, cli := startOpeningHost(t, 7)
	r, ah := newAsyncTestController(t)
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })
	st, wish := openTestSession(t, r, ah, func(st *remoteDesktopState) {
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 5} // unplugged since
	})
	r.openSession(1, cli, wish)
	waitUntilOnAsyncUI(t, ah, func() bool { return st.phase == remoteDesktopStreaming })
	waitUntilOnAsyncUI(t, ah, func() bool {
		_, stops := h.asked()
		return len(stops) == 1
	})
	starts, stops := h.asked()
	if len(starts) != 2 {
		t.Fatalf("starts %+v", starts)
	}
	ah.syncUI(t, func() {
		if st.target.DisplayID != 7 || st.sessionID == stops[0] {
			t.Fatalf("shows %q of display %d after ending %v", st.sessionID, st.target.DisplayID, stops)
		}
	})
}

func TestAnOlderHostIsAskedAgainWithADisplay(t *testing.T) {
	h, cli := startOpeningHost(t, 7)
	h.refuse = func(opts kongproto.RemoteHostCaptureOptions) *kongproto.APIError {
		if opts.Target.DisplayID == 0 {
			return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "target.display_id is required")
		}
		return nil
	}
	r, ah := newAsyncTestController(t)
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })
	st, wish := openTestSession(t, r, ah, nil)
	r.openSession(1, cli, wish)
	waitUntilOnAsyncUI(t, ah, func() bool { return st.phase == remoteDesktopStreaming })
	if starts, _ := h.asked(); len(starts) != 2 || starts[1].Target.DisplayID != 7 {
		t.Fatalf("starts %+v", starts)
	}
}

func TestASessionThatWasClosedMeanwhileLeavesNoStream(t *testing.T) {
	h, cli := startOpeningHost(t, 7)
	h.answers = make(chan struct{})
	r, ah := newAsyncTestController(t)
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })
	st, wish := openTestSession(t, r, ah, nil)
	go r.openSession(1, cli, wish)
	waitUntilOnAsyncUI(t, ah, func() bool {
		starts, _ := h.asked()
		return len(starts) == 1
	})
	ah.syncUI(t, func() { st.open = false })
	close(h.answers)
	waitUntilOnAsyncUI(t, ah, func() bool {
		_, stops := h.asked()
		return slices.Equal(stops, []string{"rhs_1"})
	})
}

func TestALostStreamComesBackWithOneRequest(t *testing.T) {
	h, cli := startOpeningHost(t, 7, 8)
	r, ah := newAsyncTestController(t)
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })
	st, wish := openTestSession(t, r, ah, func(st *remoteDesktopState) {
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 8}
	})
	r.openSession(1, cli, wish)
	waitUntilOnAsyncUI(t, ah, func() bool { return st.phase == remoteDesktopStreaming })
	ah.syncUI(t, func() { st.residency.attachedAt = time.Now().Add(-rdSteadyStream) })

	h.cut("rhs_1")
	waitUntilOnAsyncUI(t, ah, func() bool { return st.sessionID == "rhs_2" })
	ah.syncUI(t, func() {
		if st.target.DisplayID != 8 || st.residency.reconnecting || st.client != cli {
			t.Fatalf("came back with display %d, reconnecting %v", st.target.DisplayID, st.residency.reconnecting)
		}
	})
	starts, stops := h.asked()
	if len(starts) != 2 || starts[1].Replaces != "rhs_1" || starts[1].Target.DisplayID != 8 || len(stops) != 0 {
		t.Fatalf("starts %+v, stops %v", starts, stops)
	}

	// One that breaks at once is not asked for again right away.
	h.cut("rhs_2")
	waitUntilOnAsyncUI(t, ah, func() bool { return st.residency.reconnecting })
	ah.syncUI(t, func() {
		if st.residency.reconnectAttempt != 2 || time.Until(st.residency.reconnectNextAt) <= 0 {
			t.Fatalf("attempt %d, next in %v", st.residency.reconnectAttempt, time.Until(st.residency.reconnectNextAt))
		}
	})
}
