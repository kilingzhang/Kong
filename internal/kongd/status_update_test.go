package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"os"
	"testing"
	"time"
)

func TestStatusIncludesServerDomainAndActiveTurns(t *testing.T) {
	prev := ServerDomainHash
	ServerDomainHash = "domain-test-0123456789"
	t.Cleanup(func() { ServerDomainHash = prev })

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := srv.statusLocked(nil)
	if st.ServerDomain != "domain-test-0123456789" {
		t.Fatalf("server domain = %q, want the injected build domain", st.ServerDomain)
	}
	if st.ActiveTurns != 0 {
		t.Fatalf("active turns = %d, want 0 on a fresh server", st.ActiveTurns)
	}
}

func TestClientPerformRelaunchAppRequiresLocalUnixApp(t *testing.T) {
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}

	remoteConn := newTestConn("client:remote-app", kongproto.Principal{Transport: "p2p", Kind: "token"}, &kongproto.ClientSelfInfo{Label: "kong-dev", Kind: "app"})
	srv.clients["client:remote-app"] = remoteConn.cl

	uid := os.Getuid()
	caller := kongproto.Principal{Transport: "unix", Kind: "peer", Admission: "peer_credentials", UID: &uid}
	payload, _ := json.Marshal(kongproto.ClientPerformInput{Action: "relaunch_app"})
	_, apiErr := srv.handleClientPerform(context.Background(), nil, caller, payload)
	if apiErr == nil || apiErr.Status != 404 {
		t.Fatalf("expected 404 when only a remote app client is connected for relaunch_app, got %+v", apiErr)
	}
	if remoteConn.queued() != 0 {
		t.Fatalf("relaunch_app must never be sent to a remote client, got %d queued events", remoteConn.queued())
	}

	localConn := newTestConn("client:local-app", kongproto.Principal{Transport: "unix", Kind: "peer", UID: &uid}, &kongproto.ClientSelfInfo{Label: "Kong.app", Kind: "app"})
	srv.clients["client:local-app"] = localConn.cl

	go func() {
		raw, _ := localConn.recv(5 * time.Second)
		var env kongproto.EventMessage
		var ev kongproto.ClientPerformEvent
		if json.Unmarshal(raw, &env) == nil && json.Unmarshal(env.Payload.Payload, &ev) == nil && ev.RequestID != "" {
			replyRaw, _ := json.Marshal(kongproto.ClientReplyInput{
				RequestID: ev.RequestID,
				Result:    json.RawMessage(`{"relaunching":true}`),
			})
			_, _ = srv.handleClientReply(localConn.cl, replyRaw)
		}
	}()

	res, apiErr := srv.handleClientPerform(context.Background(), nil, caller, payload)
	if apiErr != nil {
		t.Fatalf("expected relaunch_app to target local unix app client, got %+v", apiErr)
	}
	if string(res) != `{"relaunching":true}` {
		t.Fatalf("unexpected relaunch_app result: %s", string(res))
	}
	if remoteConn.queued() != 0 {
		t.Fatalf("remote app client must not receive relaunch_app, got %d queued events", remoteConn.queued())
	}
}
