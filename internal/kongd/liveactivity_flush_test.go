//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongrpc"
	"kong/internal/transport/relay"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLiveActivityContentStateCleansMarkdownTitles(t *testing.T) {
	p := &liveActivityPusher{server: &Server{}}
	rec := &liveActivityDeviceRecord{Locale: "en"}
	now := time.Unix(100, 0)

	state, active := p.computeContentState(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{
			ID:        "s1",
			ProjectID: "p1",
			Title:     "**Ship** `v2`\n# Notes",
			Status:    "running",
			UpdatedAt: 90_000,
		}},
	}, rec, now)
	if !active {
		t.Fatal("expected active content state")
	}
	if got, want := state.Headline, "Ship v2 Notes"; got != want {
		t.Fatalf("headline = %q, want %q", got, want)
	}
	if len(state.Rows) != 1 || state.Rows[0].Title != "Ship v2 Notes" {
		t.Fatalf("rows = %#v, want cleaned title", state.Rows)
	}

	rec.lastHeadline = "**Ship** `v2`"
	rec.lastSessionID = "s1"
	completed, active := p.computeContentState(agentproto.IndexSnapshot{}, rec, now)
	if active {
		t.Fatal("expected completed content state")
	}
	if got, want := completed.Headline, "Ship v2"; got != want {
		t.Fatalf("completed headline = %q, want %q", got, want)
	}
}

func TestLiveActivityContentStateShowsReferencedTitleNotWirePayload(t *testing.T) {
	p := &liveActivityPusher{server: &Server{}}
	rec := &liveActivityDeviceRecord{Locale: "en"}
	now := time.Unix(100, 0)

	state, active := p.computeContentState(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{
			ID:        "s1",
			ProjectID: "p1",
			Title:     `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference> 看看你导致的这个问题`,
			Status:    "running",
			UpdatedAt: 90_000,
		}},
	}, rec, now)
	if !active {
		t.Fatal("expected active content state")
	}
	const want = "排查设备卡死 看看你导致的这个问题"
	if state.Headline != want || len(state.Rows) != 1 || state.Rows[0].Title != want {
		t.Fatalf("headline = %q, rows = %#v, want %q", state.Headline, state.Rows, want)
	}
}

func newTestAPNSRelayCapture(t *testing.T) (*httptest.Server, *[]relay.APNSLiveActivityRequest, *sync.Mutex) {
	t.Helper()
	var (
		mu   sync.Mutex
		reqs []relay.APNSLiveActivityRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req relay.APNSLiveActivityRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(relay.APNSResponse{OK: true, APNSID: "apns-1", APNSStatus: 200})
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs, &mu
}

func TestLiveActivityRemoteStartPersistedAndDeduplicated(t *testing.T) {
	t.Setenv("KONG_APNS_RELAY_URL", "")
	t.Setenv("KONG_APNS_RELAY_TOKEN", "")
	stateDir := t.TempDir()
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	relaySrv, reqs, mu := newTestAPNSRelayCapture(t)
	now := time.Unix(1_700_000_000, 0)

	newPusher := func() *liveActivityPusher {
		p := newLiveActivityPusher(&Server{
			cfg: daemonctl.Config{StateDir: stateDir},
			db:  db,
		})
		p.nowFn = func() time.Time { return now }
		return p
	}

	p := newPusher()
	defer p.Close()

	startTok := strings.Repeat("aa", 32)
	if err := p.Register(kongrpc.LiveActivityRegisterInput{
		DeviceID:         "ios-1",
		PushToStartToken: startTok,
		Environment:      "production",
		RelayURL:         relaySrv.URL,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	activeSnap := agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{ID: "s1", ProjectID: "p1", Title: "Turn 1", Status: "running", UpdatedAt: 1000}},
	}
	p.mu.Lock()
	p.rememberIndexLocked(activeSnap)
	p.mu.Unlock()
	p.flush()

	mu.Lock()
	if len(*reqs) != 1 || (*reqs)[0].Event != "start" {
		mu.Unlock()
		t.Fatalf("expected 1 start push, got %+v", *reqs)
	}
	mu.Unlock()

	// Going idle without PushToken and starting another turn must NOT spawn a duplicate start card.
	p.mu.Lock()
	p.rememberIndexLocked(agentproto.IndexSnapshot{Revision: 2})
	p.mu.Unlock()
	p.flush()

	now = now.Add(5 * time.Minute)
	p.mu.Lock()
	p.rememberIndexLocked(agentproto.IndexSnapshot{
		Revision: 3,
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{ID: "s2", ProjectID: "p1", Title: "Turn 2", Status: "running", UpdatedAt: 2000}},
	})
	p.mu.Unlock()
	p.flush()

	mu.Lock()
	if len(*reqs) != 1 {
		mu.Unlock()
		t.Fatalf("expected no duplicate push-to-start while PushToken is empty, got %+v", *reqs)
	}
	mu.Unlock()

	// Restarting kongd loads persisted RemoteStartSentAtUnix and still avoids duplicate start.
	p.Close()
	p2 := newPusher()
	defer p2.Close()
	p2.mu.Lock()
	p2.rememberIndexLocked(agentproto.IndexSnapshot{
		Revision: 4,
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{ID: "s2", ProjectID: "p1", Title: "Turn 2", Status: "running", UpdatedAt: 2000}},
	})
	p2.mu.Unlock()
	p2.flush()

	mu.Lock()
	if len(*reqs) != 1 {
		mu.Unlock()
		t.Fatalf("expected persisted RemoteStartSentAtUnix to suppress duplicate start across restart, got %+v", *reqs)
	}
	mu.Unlock()

	// Unregister (or 8h expiry) allows a fresh push-to-start.
	p2.Unregister(kongrpc.LiveActivityUnregisterInput{DeviceID: "ios-1"})
	p2.flush()
	mu.Lock()
	if len(*reqs) != 2 || (*reqs)[1].Event != "start" {
		mu.Unlock()
		t.Fatalf("expected fresh start after Unregister, got %+v", *reqs)
	}
	mu.Unlock()

	// Advancing past 8h TTL also allows a fresh push-to-start.
	now = now.Add(9 * time.Hour)
	p2.flush()
	mu.Lock()
	if len(*reqs) != 3 || (*reqs)[2].Event != "start" {
		mu.Unlock()
		t.Fatalf("expected fresh start after 8h TTL, got %+v", *reqs)
	}
	mu.Unlock()
}

func TestLiveActivityMultiHostCompletedOmitsStaleDateAndRefreshesActive(t *testing.T) {
	t.Setenv("KONG_APNS_RELAY_URL", "")
	t.Setenv("KONG_APNS_RELAY_TOKEN", "")
	relaySrv, reqs, mu := newTestAPNSRelayCapture(t)
	now := time.Unix(1_700_000_000, 0)

	p := newLiveActivityPusher(&Server{})
	p.nowFn = func() time.Time { return now }
	defer p.Close()

	if err := p.Register(kongrpc.LiveActivityRegisterInput{
		DeviceID:    "ios-2",
		ActivityID:  "act-1",
		PushToken:   strings.Repeat("bb", 32),
		Environment: "production",
		RelayURL:    relaySrv.URL,
		HostLabel:   "game",
		MultiHost:   true,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	activeSnap := agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{ID: "s1", ProjectID: "p1", Title: "Long turn", Status: "running", UpdatedAt: 1000}},
	}
	p.mu.Lock()
	p.rememberIndexLocked(activeSnap)
	p.mu.Unlock()
	p.flush()

	// Within 15m, identical active snapshot is deduped.
	now = now.Add(5 * time.Minute)
	p.flush()
	mu.Lock()
	if len(*reqs) != 1 || (*reqs)[0].Event != "update" || (*reqs)[0].StaleDate == 0 {
		mu.Unlock()
		t.Fatalf("expected 1 active update with StaleDate set, got %+v", *reqs)
	}
	mu.Unlock()

	// After 15m, active snapshot refreshes StaleDate so the Live Activity does not turn stale.
	now = now.Add(11 * time.Minute)
	p.flush()
	mu.Lock()
	if len(*reqs) != 2 || (*reqs)[1].Event != "update" || (*reqs)[1].StaleDate <= (*reqs)[0].StaleDate {
		mu.Unlock()
		t.Fatalf("expected refreshed StaleDate after 15m, got %+v", *reqs)
	}
	mu.Unlock()

	// When host goes idle in MultiHost mode, completed update must omit StaleDate so it does not turn "Out of date".
	p.mu.Lock()
	p.rememberIndexLocked(agentproto.IndexSnapshot{Revision: 2})
	p.mu.Unlock()
	p.flush()
	mu.Lock()
	if len(*reqs) != 3 {
		mu.Unlock()
		t.Fatalf("expected 3rd push for multi-host completion, got %+v", *reqs)
	}
	comp := (*reqs)[2]
	mu.Unlock()
	if comp.Event != "update" || comp.ContentState.Phase != "completed" || comp.StaleDate != 0 {
		t.Fatalf("expected multi-host completed update with StaleDate=0, got %+v", comp)
	}
}
