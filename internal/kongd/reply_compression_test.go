package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A reply from another device crosses the link compressed when the caller
// offers it, the forwarding server passes the compressed bytes through,
// and a caller that does not offer gets it plain.
func TestForwardedReplyPassesThroughCompressed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, dirA, _ := startLinkedTestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	turns := make([]string, 4000)
	for i := range turns {
		turns[i] = "The build passed and every test is green."
	}
	srvB.RegisterMethod("remotehost.status", func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return map[string]any{"turns": turns}, nil
	})
	want, _ := json.Marshal(map[string]any{"turns": turns})

	sockB := filepath.Join(dirB, "s.sock")
	cliB, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dirB, SocketPath: sockB, Endpoint: "unix://" + sockB}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })
	tok, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatal(err)
	}
	sockA := filepath.Join(dirA, "s.sock")
	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dirA, SocketPath: sockA, Endpoint: "unix://" + sockA}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })
	const peerID = "host:node-b"
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: peerID, Label: "Peer B", Endpoints: []string{deviceEndpoint(cardB)}, Card: &cardB, Token: tok,
	}}); err != nil {
		t.Fatal(err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, peerID)

	// The app's own client offers it and reads the reply whole.
	raw, err := cliA.CallNodeRaw(ctx, peerID, "remotehost.status", nil)
	if err != nil || !bytes.Equal(raw, want) {
		t.Fatalf("app call through A: %v, %d bytes, want %d", err, len(raw), len(want))
	}

	post := func(offer bool) (*http.Response, []byte) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+kongproto.RPCPathPrefix+"remotehost.status", strings.NewReader("{}"))
		req.Header.Set(kongproto.HeaderNode, peerID)
		if offer {
			req.Header.Set("Accept-Encoding", "zstd")
		}
		resp, err := unixHTTPClient(sockA).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("reply %d: %v %s", resp.StatusCode, err, body[:min(len(body), 200)])
		}
		return resp, body
	}
	resp, body := post(true)
	if resp.Header.Get("Content-Encoding") != "zstd" || len(body)*4 > len(want) {
		t.Fatalf("offered: Content-Encoding %q, %d bytes of %d", resp.Header.Get("Content-Encoding"), len(body), len(want))
	}
	dec, _ := zstd.NewReader(nil)
	defer dec.Close()
	if plain, err := dec.DecodeAll(body, nil); err != nil || !bytes.Equal(plain, want) {
		t.Fatalf("passed-through reply does not decode to B's reply: %v", err)
	}
	resp, body = post(false)
	if resp.Header.Get("Content-Encoding") != "" || !bytes.Equal(body, want) {
		t.Fatalf("not offered: Content-Encoding %q, %d bytes", resp.Header.Get("Content-Encoding"), len(body))
	}
}
