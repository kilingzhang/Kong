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
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongd/relay"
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

	resolved, err := ResolveConfig(Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		cfg:    resolved,
		logger: log.New(io.Discard, "", 0),
		settings: ServerSettings{
			APNSRelayURL:   relayHTTP.URL,
			APNSRelayToken: "e2e-relay-tok",
		},
	}
	pusher := newLiveActivityPusher(srv)
	defer pusher.Close()

	startTok := strings.Repeat("11", 32)
	updateTok := strings.Repeat("22", 32)

	// 1. Register iPhone push-to-start token (zh-Hans) before any session starts.
	if err := pusher.Register(LiveActivityRegisterInput{
		DeviceID:         "iphone-1",
		PushToStartToken: startTok,
		Environment:      "production",
		Locale:           "zh-Hans",
	}); err != nil {
		t.Fatalf("Register start token: %v", err)
	}

	// 2. Session starts running -> pusher sends remote APNs event="start" with localized zh-Hans ContentState!
	runningSnap := agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentsvc.Session{{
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
	if err := pusher.Register(LiveActivityRegisterInput{
		DeviceID:    "iphone-1",
		ActivityID:  "act-1",
		PushToken:   updateTok,
		Environment: "production",
		Locale:      "zh-Hans",
	}); err != nil {
		t.Fatalf("Register update token: %v", err)
	}
	approvalSnap := runningSnap
	approvalSnap.Sessions = []agentsvc.Session{{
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
	idleSnap := agentsvc.IndexSnapshot{
		Projects: runningSnap.Projects,
		Sessions: []agentsvc.Session{{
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
