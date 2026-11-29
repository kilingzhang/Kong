//go:build !ios && !android

package kongd

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"kong/internal/agentproto"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/relay"
)

func TestKongdLiveActivityPusherEndToEndViaAPNSRelay(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	p8 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	type appleHit struct {
		path  string
		topic string
		aps   map[string]any
	}
	var (
		mu          sync.Mutex
		hits        []appleHit
		appleStatus = http.StatusOK
		appleBody   = ""
	)
	fakeApple := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		aps, _ := body["aps"].(map[string]any)
		mu.Lock()
		hits = append(hits, appleHit{
			path:  r.URL.Path,
			topic: r.Header.Get("apns-topic"),
			aps:   aps,
		})
		st := appleStatus
		rb := appleBody
		mu.Unlock()
		w.Header().Set("apns-id", "apns-e2e-1")
		w.WriteHeader(st)
		if rb != "" {
			_, _ = w.Write([]byte(rb))
		}
	}))
	defer fakeApple.Close()

	apnsRelay, err := relay.NewAPNSRelay(relay.APNSConfig{
		KeyID:          "E2EKEY1234",
		TeamID:         "SD58V5WA54",
		BundleID:       "app.kong",
		PrivateKeyPEM:  p8,
		AllowSandbox:   true,
		AuthToken:      "e2e-relay-tok",
		ProdBaseURL:    fakeApple.URL,
		SandboxBaseURL: fakeApple.URL,
		HTTPClient:     fakeApple.Client(),
	})
	if err != nil {
		t.Fatalf("NewAPNSRelay: %v", err)
	}
	relaySrv := relay.NewServer("ws", nil)
	relaySrv.SetAPNSRelay(apnsRelay)
	relayHTTP := httptest.NewServer(relaySrv.Handler())
	defer relayHTTP.Close()

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		cfg:    resolved,
		logger: log.New(io.Discard, "", 0),
		settings: kongproto.ServerSettings{
			APNSRelayURL:   relayHTTP.URL,
			APNSRelayToken: "e2e-relay-tok",
		},
	}
	pusher := newLiveActivityPusher(srv)
	defer pusher.Close()

	startTok := strings.Repeat("11", 32)
	updateTok := strings.Repeat("22", 32)

	// 1. Register iPhone push-to-start token (zh-Hans) before any session starts.
	if err := pusher.Register(kongrpc.LiveActivityRegisterInput{
		DeviceID:         "iphone-1",
		PushToStartToken: startTok,
		Environment:      "production",
		Locale:           "zh-Hans",
	}); err != nil {
		t.Fatalf("Register start token: %v", err)
	}

	// 2. Session starts running -> pusher sends remote APNs event="start" with localized zh-Hans ContentState!
	runningSnap := agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{
			ID:        "sess-a",
			ProjectID: "p1",
			Title:     "修复推送中继",
			Status:    "running",
			UpdatedAt: time.Now().UnixMilli(),
		}},
	}
	pusher.NotifyIndex(runningSnap)
	pusher.flush()

	mu.Lock()
	if len(hits) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 APNs start push, got %d", len(hits))
	}
	h0 := hits[0]
	mu.Unlock()
	if h0.path != "/3/device/"+startTok || h0.aps["event"] != "start" || h0.aps["attributes-type"] != "KongAgentActivityAttributes" {
		t.Fatalf("unexpected APNs start hit: %+v", h0)
	}
	cs0, _ := h0.aps["content-state"].(map[string]any)
	if cs0["headerTitle"] != "1 个活跃会话" {
		t.Fatalf("expected localized zh-Hans headerTitle, got %v", cs0["headerTitle"])
	}

	// 3. iPhone registers active activityPushToken and approval arrives -> sends event="update".
	if err := pusher.Register(kongrpc.LiveActivityRegisterInput{
		DeviceID:    "iphone-1",
		ActivityID:  "act-1",
		PushToken:   updateTok,
		Environment: "production",
		Locale:      "zh-Hans",
	}); err != nil {
		t.Fatalf("Register update token: %v", err)
	}
	approvalSnap := runningSnap
	approvalSnap.Sessions = []agentproto.Session{{
		ID:                   "sess-a",
		ProjectID:            "p1",
		Title:                "修复推送中继",
		Status:               "running",
		PendingApprovalCount: 1,
		PendingCount:         1,
		UpdatedAt:            time.Now().UnixMilli(),
	}}
	pusher.NotifyIndex(approvalSnap)
	pusher.flush()

	// Redundant flush with identical state must emit 0 additional APNs pushes (dirty check).
	pusher.flush()

	mu.Lock()
	if len(hits) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 total APNs pushes (start + 1 dirty-checked update), got %d", len(hits))
	}
	h1 := hits[1]
	mu.Unlock()
	if h1.path != "/3/device/"+updateTok || h1.aps["event"] != "update" {
		t.Fatalf("unexpected APNs update hit: %+v", h1)
	}

	// 4. Session finishes -> sends event="end" with dismissal-date and clears activity token (keeps start token).
	idleSnap := agentproto.IndexSnapshot{
		Projects: runningSnap.Projects,
		Sessions: []agentproto.Session{{
			ID:        "sess-a",
			ProjectID: "p1",
			Title:     "修复推送中继",
			Status:    "idle",
			UpdatedAt: time.Now().UnixMilli(),
		}},
	}
	pusher.NotifyIndex(idleSnap)
	pusher.flush()

	mu.Lock()
	if len(hits) != 3 {
		mu.Unlock()
		t.Fatalf("expected 3rd APNs end push, got %d", len(hits))
	}
	h2 := hits[2]
	mu.Unlock()
	if h2.path != "/3/device/"+updateTok || h2.aps["event"] != "end" || h2.aps["dismissal-date"] == nil {
		t.Fatalf("unexpected APNs end hit: %+v", h2)
	}
	st := pusher.Status()
	if st.ActiveActivityTokens != 0 || st.StartTokens != 1 || !st.RelayConfigured {
		t.Fatalf("expected activity token cleared & start token preserved, got %+v", st)
	}

	// 5. Apple 410 Unregistered automatically evicts dead start token.
	mu.Lock()
	appleStatus = http.StatusGone
	appleBody = `{"reason":"Unregistered"}`
	mu.Unlock()
	pusher.NotifyIndex(runningSnap)
	pusher.flush()

	st2 := pusher.Status()
	if st2.StartTokens != 0 || st2.RegisteredDevices != 0 {
		t.Fatalf("expected dead start token evicted on 410 Unregistered, got %+v", st2)
	}
}

func TestKongdLiveActivityPriorityRetryMultiHostAndRequestOpened(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	p8 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	type appleHit struct {
		path       string
		priority   string
		expiration string
		aps        map[string]any
	}
	var (
		mu          sync.Mutex
		hits        []appleHit
		appleStatus = http.StatusBadGateway
		appleBody   = `{"reason":"ServiceUnavailable"}`
	)
	fakeApple := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		aps, _ := body["aps"].(map[string]any)
		mu.Lock()
		hits = append(hits, appleHit{
			path:       r.URL.Path,
			priority:   r.Header.Get("apns-priority"),
			expiration: r.Header.Get("apns-expiration"),
			aps:        aps,
		})
		st := appleStatus
		rb := appleBody
		mu.Unlock()
		w.Header().Set("apns-id", "apns-retry-1")
		w.WriteHeader(st)
		if rb != "" {
			_, _ = w.Write([]byte(rb))
		}
	}))
	defer fakeApple.Close()

	apnsRelay, err := relay.NewAPNSRelay(relay.APNSConfig{
		KeyID:          "RETRYKEY12",
		TeamID:         "SD58V5WA54",
		BundleID:       "app.kong",
		PrivateKeyPEM:  p8,
		AllowSandbox:   true,
		ProdBaseURL:    fakeApple.URL,
		SandboxBaseURL: fakeApple.URL,
		HTTPClient:     fakeApple.Client(),
	})
	if err != nil {
		t.Fatalf("NewAPNSRelay: %v", err)
	}
	relaySrv := relay.NewServer("ws", nil)
	relaySrv.SetAPNSRelay(apnsRelay)
	relayHTTP := httptest.NewServer(relaySrv.Handler())
	defer relayHTTP.Close()

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		cfg:    resolved,
		logger: log.New(io.Discard, "", 0),
		settings: kongproto.ServerSettings{
			APNSRelayURL: relayHTTP.URL,
		},
	}
	pusher := newLiveActivityPusher(srv)
	pusher.retryBackoffs = []time.Duration{25 * time.Millisecond, 50 * time.Millisecond}
	defer pusher.Close()

	updateTok := strings.Repeat("33", 32)
	if err := pusher.Register(kongrpc.LiveActivityRegisterInput{
		DeviceID:    "iphone-multi",
		ActivityID:  "act-multi",
		PushToken:   updateTok,
		Environment: "production",
		Locale:      "zh-Hans",
		ServerID:    "host:mac-b",
		HostLabel:   "Mac-B",
		MultiHost:   true,
	}); err != nil {
		t.Fatalf("Register multi-host device: %v", err)
	}

	runningSnap := agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "sampledata"}},
		Sessions: []agentproto.Session{{
			ID:        "sess-r1",
			ProjectID: "p1",
			Title:     "示例模板迁到新仓库",
			Status:    "running",
			UpdatedAt: time.Now().UnixMilli(),
		}},
	}

	// 1. Initial push fails transiently (502) -> hash rolled back and retry timer fires.
	pusher.NotifyIndex(runningSnap)
	pusher.flush()

	mu.Lock()
	if len(hits) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 initial failed attempt, got %d", len(hits))
	}
	// Now upstream recovers; the scheduled backoff retry should automatically push and succeed.
	appleStatus = http.StatusOK
	appleBody = ""
	mu.Unlock()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(hits)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	if len(hits) < 2 {
		mu.Unlock()
		t.Fatalf("expected automatic retry after transient failure, got %d hits", len(hits))
	}
	recovered := hits[1]
	mu.Unlock()

	if recovered.priority != "10" {
		t.Fatalf("expected running Live Activity update to use apns-priority=10, got %q", recovered.priority)
	}
	if recovered.expiration == "" || recovered.expiration == "0" {
		t.Fatalf("expected non-zero apns-expiration, got %q", recovered.expiration)
	}
	cs, _ := recovered.aps["content-state"].(map[string]any)
	if cs["headerTitle"] != "1 个活跃会话 · Mac-B" {
		t.Fatalf("expected multi-host headerTitle with host label, got %v", cs["headerTitle"])
	}
	if cs["deepLink"] != "kong://session/@host:mac-b%2Fsess-r1" {
		t.Fatalf("expected server-qualified deep link, got %v", cs["deepLink"])
	}

	// 2. Multi-host going idle must NOT send event="end" and must preserve PushToken.
	idleSnap := agentproto.IndexSnapshot{
		Projects: runningSnap.Projects,
		Sessions: []agentproto.Session{{
			ID:        "sess-r1",
			ProjectID: "p1",
			Title:     "示例模板迁到新仓库",
			Status:    "idle",
			UpdatedAt: time.Now().UnixMilli(),
		}},
	}
	pusher.NotifyIndex(idleSnap)
	pusher.flush()

	mu.Lock()
	last := hits[len(hits)-1]
	mu.Unlock()
	if last.aps["event"] != "update" {
		t.Fatalf("expected multi-host idle to send event=update (not destructive end), got %v", last.aps["event"])
	}
	idleCS, _ := last.aps["content-state"].(map[string]any)
	if idleCS["phase"] != "completed" || idleCS["headerTitle"] != "已完成 · Mac-B" {
		t.Fatalf("unexpected multi-host completed content-state: %+v", idleCS)
	}
	if st := pusher.Status(); st.ActiveActivityTokens != 1 {
		t.Fatalf("expected multi-host idle to preserve PushToken, got %+v", st)
	}

	// 3. NotifySessionEvent reacts immediately to "request_opened" (real agentsvc event name).
	before := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(hits)
	}()
	approvalSnap := runningSnap
	approvalSnap.Sessions = []agentproto.Session{{
		ID:                   "sess-r1",
		ProjectID:            "p1",
		Title:                "示例模板迁到新仓库",
		Status:               "running",
		PendingApprovalCount: 1,
		PendingCount:         1,
		UpdatedAt:            time.Now().UnixMilli(),
	}}
	pusher.mu.Lock()
	pusher.lastSnap = approvalSnap
	pusher.hasSnap = true
	pusher.mu.Unlock()
	pusher.NotifySessionEvent(agentproto.SessionEvent{Type: "request_opened", SessionID: "sess-r1"})

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(hits)
		mu.Unlock()
		if n > before {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	after := len(hits)
	mu.Unlock()
	if after <= before {
		t.Fatalf("expected request_opened to trigger immediate APNs push, hits stayed at %d", before)
	}
}

func TestKongdLiveActivityFailedSessionClearsOnReadAndSettle(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	p8 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	type appleHit struct {
		path string
		aps  map[string]any
	}
	var (
		mu   sync.Mutex
		hits []appleHit
	)
	fakeApple := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		aps, _ := body["aps"].(map[string]any)
		mu.Lock()
		hits = append(hits, appleHit{path: r.URL.Path, aps: aps})
		mu.Unlock()
		w.Header().Set("apns-id", "apns-fail-clear")
		w.WriteHeader(http.StatusOK)
	}))
	defer fakeApple.Close()

	apnsRelay, err := relay.NewAPNSRelay(relay.APNSConfig{
		KeyID:          "FAILKEY123",
		TeamID:         "SD58V5WA54",
		BundleID:       "app.kong",
		PrivateKeyPEM:  p8,
		AllowSandbox:   true,
		ProdBaseURL:    fakeApple.URL,
		SandboxBaseURL: fakeApple.URL,
		HTTPClient:     fakeApple.Client(),
	})
	if err != nil {
		t.Fatalf("NewAPNSRelay: %v", err)
	}
	relaySrv := relay.NewServer("ws", nil)
	relaySrv.SetAPNSRelay(apnsRelay)
	relayHTTP := httptest.NewServer(relaySrv.Handler())
	defer relayHTTP.Close()

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		cfg:    resolved,
		logger: log.New(io.Discard, "", 0),
		settings: kongproto.ServerSettings{
			APNSRelayURL: relayHTTP.URL,
		},
	}
	pusher := newLiveActivityPusher(srv)
	fixedNow := time.Unix(1795692000, 0)
	pusher.nowFn = func() time.Time { return fixedNow }
	defer pusher.Close()

	updateTok := strings.Repeat("44", 32)
	if err := pusher.Register(kongrpc.LiveActivityRegisterInput{
		DeviceID:    "iphone-single",
		ActivityID:  "act-single",
		PushToken:   updateTok,
		Environment: "production",
		Locale:      "zh-Hans",
		MultiHost:   false,
	}); err != nil {
		t.Fatalf("Register device: %v", err)
	}

	settledAt := fixedNow.Add(-time.Hour).UnixMilli()
	// 1. Read or settled error sessions produce 0 active candidates and 0 pushes.
	pusher.NotifyIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "ComfyUI-aki"}},
		Sessions: []agentproto.Session{{
			ID:        "sess-read-err",
			ProjectID: "p1",
			Title:     "Reply with ONLY: WIN_OK",
			Status:    "error",
			HasUnread: false,
			SettledAt: &settledAt,
			UpdatedAt: fixedNow.UnixMilli(),
		}},
	})
	pusher.flush()

	mu.Lock()
	if len(hits) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 pushes for already-read/settled error session, got %d (%+v)", len(hits), hits)
	}
	mu.Unlock()

	// 2. Unread, unsettled error session pushes phase="failed" with attentionCount=1.
	pusher.NotifyIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "ComfyUI-aki"}},
		Sessions: []agentproto.Session{{
			ID:        "sess-unread-err",
			ProjectID: "p1",
			Title:     "Reply with ONLY: WIN_OK",
			Status:    "error",
			HasUnread: true,
			UpdatedAt: fixedNow.UnixMilli(),
		}},
	})
	pusher.flush()

	mu.Lock()
	if len(hits) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 push for unread failed session, got %d", len(hits))
	}
	cs0, _ := hits[0].aps["content-state"].(map[string]any)
	mu.Unlock()
	if cs0["phase"] != "failed" || cs0["attentionCount"] != float64(1) {
		t.Fatalf("expected phase=failed and attentionCount=1, got %+v", cs0)
	}

	// 3. Marking the failed session read (HasUnread=false) pushes event="end" with immediate dismissal-date.
	pusher.NotifyIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "ComfyUI-aki"}},
		Sessions: []agentproto.Session{{
			ID:        "sess-unread-err",
			ProjectID: "p1",
			Title:     "Reply with ONLY: WIN_OK",
			Status:    "error",
			HasUnread: false,
			UpdatedAt: fixedNow.UnixMilli(),
		}},
	})
	pusher.flush()

	mu.Lock()
	if len(hits) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2nd push (event=end) when failed session becomes read, got %d", len(hits))
	}
	endHit := hits[1]
	mu.Unlock()
	if endHit.aps["event"] != "end" {
		t.Fatalf("expected event=end when failed session cleared, got %v", endHit.aps["event"])
	}
	dismissAt, ok := endHit.aps["dismissal-date"].(float64)
	if !ok || int64(dismissAt) > fixedNow.Unix() {
		t.Fatalf("expected immediate dismissal-date <= %d for cleared failed activity, got %v", fixedNow.Unix(), endHit.aps["dismissal-date"])
	}
}
