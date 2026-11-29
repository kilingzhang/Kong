package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"os"
	"testing"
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

	remoteConn := &controlConn{outCh: make(chan []byte, 4)}
	srv.clients["client:remote-app"] = &clientState{
		ID:         "client:remote-app",
		Info:       &kongproto.ClientSelfInfo{Label: "kong-dev", Kind: "app"},
		Principal:  kongproto.Principal{Transport: "p2p", Kind: "token"},
		ActiveConn: remoteConn,
	}

	uid := os.Getuid()
	caller := kongproto.Principal{Transport: "unix", Kind: "peer", Admission: "peer_credentials", UID: &uid}
	payload, _ := json.Marshal(kongproto.ClientPerformInput{Action: "relaunch_app"})
	_, apiErr := srv.handleClientPerform(context.Background(), nil, caller, payload)
	if apiErr == nil || apiErr.Status != 404 {
		t.Fatalf("expected 404 when only a remote app client is connected for relaunch_app, got %+v", apiErr)
	}
	if len(remoteConn.outCh) != 0 {
		t.Fatalf("relaunch_app must never be sent to a remote client, got %d queued events", len(remoteConn.outCh))
	}

	localConn := &controlConn{outCh: make(chan []byte, 4)}
	srv.clients["client:local-app"] = &clientState{
		ID:         "client:local-app",
		Info:       &kongproto.ClientSelfInfo{Label: "Kong.app", Kind: "app"},
		Principal:  kongproto.Principal{Transport: "unix", Kind: "peer", UID: &uid},
		ActiveConn: localConn,
	}

	go func() {
		raw := <-localConn.outCh
		var env kongproto.EventMessage
		var ev kongproto.ClientPerformEvent
		if json.Unmarshal(raw, &env) == nil && json.Unmarshal(env.Payload.Payload, &ev) == nil && ev.RequestID != "" {
			replyRaw, _ := json.Marshal(kongproto.ClientReplyInput{
				RequestID: ev.RequestID,
				Result:    json.RawMessage(`{"relaunching":true}`),
			})
			_, _ = srv.handleClientReply(localConn, replyRaw)
		}
	}()

	res, apiErr := srv.handleClientPerform(context.Background(), nil, caller, payload)
	if apiErr != nil {
		t.Fatalf("expected relaunch_app to target local unix app client, got %+v", apiErr)
	}
	if string(res) != `{"relaunching":true}` {
		t.Fatalf("unexpected relaunch_app result: %s", string(res))
	}
	if len(remoteConn.outCh) != 0 {
		t.Fatalf("remote app client must not receive relaunch_app, got %d queued events", len(remoteConn.outCh))
	}
}
