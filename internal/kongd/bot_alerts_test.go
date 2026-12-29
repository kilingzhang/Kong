//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/relay"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBotAlertReachesThePhone(t *testing.T) {
	status := http.StatusOK
	var got []relay.APNSAlertRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apns/alert" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("relay got %s with authorization %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var req relay.APNSAlertRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		got = append(got, req)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(relay.APNSResponse{OK: status == http.StatusOK})
	}))
	defer srv.Close()
	t.Setenv("KONG_APNS_RELAY_URL", "")
	p := newLiveActivityPusher(&Server{})
	defer p.Close()
	token := strings.Repeat("ab", 32)
	// An iPad that only follows Live Activities gets no alerts.
	phone := kongrpc.LiveActivityRegisterInput{DeviceID: "iphone", AlertToken: token, Environment: "sandbox", Locale: "zh-Hans", RelayURL: srv.URL, RelayToken: "secret", ServerID: "host-1"}
	for _, in := range []kongrpc.LiveActivityRegisterInput{
		phone, {DeviceID: "ipad", PushToStartToken: strings.Repeat("cd", 32), RelayURL: srv.URL, RelayToken: "secret"},
	} {
		if err := registerWithoutFlush(p, in); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}

	n := agentproto.BotNotice{BotID: "bot_1", ChatSessionID: "sess-1", Title: "Watcher", Text: "The release is out."}
	if retry, err := p.sendBotAlert(context.Background(), n); retry || err != nil {
		t.Fatalf("sendBotAlert = %v, %v", retry, err)
	}
	want := relay.APNSAlertRequest{Token: token, Environment: "sandbox", Title: "Watcher", Body: "The release is out.", Link: "kong://session/@host-1%2Fsess-1", CollapseID: "bot_1"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("alerts = %+v, want %+v", got, want)
	}

	// Alerts off on the phone forgets its token until it is on again.
	if err := p.Register(kongrpc.LiveActivityRegisterInput{DeviceID: "iphone", AlertsOff: true}); err != nil || p.devices["iphone"] != nil {
		t.Fatalf("the phone is still registered: %+v, %v", p.devices["iphone"], err)
	}
	if err := p.Register(phone); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// A request that names nothing still says something.
	if _, err := p.sendBotAlert(context.Background(), agentproto.BotNotice{BotID: "bot_1", ChatSessionID: "sess-1", Title: "Watcher", NeedsYou: true}); err != nil || got[1].Body != "等待批准" {
		t.Fatalf("an approval without a text: %+v, %v", got[1], err)
	}

	// A run that needs the user says so in the phone's language. It has no link
	// to a chat: its ID leads the tap to it.
	s := &Server{}
	s.transports.liveActivity = p
	for _, tc := range []struct {
		n    agentproto.FlowNotice
		says string
	}{
		{agentproto.FlowNotice{Says: "行距改成 1.6"}, "等你决定：行距改成 1.6"}, {agentproto.FlowNotice{}, "等你决定"}, {agentproto.FlowNotice{Paused: true}, "停下来了，需要你看一下"},
	} {
		tc.n.Flow, tc.n.Title = "flow_1a2b", "手机上的行距"
		if retry, err := s.sendFlowAlert(context.Background(), tc.n); retry || err != nil {
			t.Fatalf("sendFlowAlert = %v, %v", retry, err)
		}
		want := relay.APNSAlertRequest{Token: token, Environment: "sandbox", Title: "手机上的行距", Body: tc.says, CollapseID: "flow_1a2b"}
		if last := got[len(got)-1]; last != want {
			t.Fatalf("alert = %+v, want %+v", last, want)
		}
	}

	for _, tc := range []struct {
		status int
		retry  bool
	}{{http.StatusBadGateway, true}, {http.StatusTooManyRequests, true}, {http.StatusNotFound, false}, {http.StatusGone, false}} {
		status = tc.status
		if retry, err := p.sendBotAlert(context.Background(), n); retry != tc.retry || err == nil {
			t.Fatalf("after %d: retry %v, err %v", tc.status, retry, err)
		}
	}
	// Apple said the app is gone, so its token is too.
	sent := len(got)
	if retry, err := p.sendBotAlert(context.Background(), n); retry || err != nil || len(got) != sent {
		t.Fatalf("a dead token was used again: %v, %v, %d alerts", retry, err, len(got)-sent)
	}
}

// registerWithoutFlush registers a device on a pusher with no agent behind it.
func registerWithoutFlush(p *liveActivityPusher, in kongrpc.LiveActivityRegisterInput) error {
	p.mu.Lock()
	p.hasSnap = true
	p.mu.Unlock()
	return p.Register(in)
}
