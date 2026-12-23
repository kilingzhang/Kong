package kongd

import (
	"bytes"
	"context"
	"crypto/rand"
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

	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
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
	makeTestDevices(t, srvA, srvB)
	sockA := filepath.Join(dirA, "s.sock")
	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dirA, SocketPath: sockA, Endpoint: "unix://" + sockA}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })
	const peerID = "host:node-b"
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: peerID, Label: "Peer B", Endpoints: []string{deviceEndpoint(cardB)}, Card: &cardB,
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

	// A request with much text crosses compressed as well, once B has said
	// that it takes that, and B's handler reads it as it was sent.
	var got json.RawMessage
	srvB.RegisterMethod("remotehost.status", func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		got = bytes.Clone(payload)
		return map[string]any{"ok": true}, nil
	})
	if _, err := cliA.CallNodeRaw(ctx, peerID, "remotehost.status", json.RawMessage(want)); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("B's handler got %d bytes of %d: %v", len(got), len(want), err)
	}

	// The direct routes: a text file, a picture and an empty file go there
	// and come back whole.
	peer, ok := srvA.transports.peerHub.PeerClient(peerID)
	if !ok {
		t.Fatal("B is not connected")
	}
	noise := make([]byte, 300_000)
	_, _ = rand.Read(noise)
	for name, data := range map[string][]byte{"notes.txt": want, "photo.png": noise, "empty.log": {}} {
		path, err := peer.UploadAttachmentBytes(ctx, name, "", data)
		if err != nil {
			t.Fatalf("upload %s: %v", name, err)
		}
		back, err := peer.DownloadFileBytes(ctx, path, 1<<20)
		if err != nil || !bytes.Equal(back, data) {
			t.Fatalf("download %s: %d bytes of %d, %v", name, len(back), len(data), err)
		}
		if len(data) > 1000 {
			if _, err := peer.DownloadFileBytes(ctx, path, 1000); err == nil {
				t.Fatalf("download %s passed its limit", name)
			}
		}
	}
	if _, err := peer.DownloadFileBytes(ctx, "/no/such/file.txt", 1<<20); err == nil {
		t.Fatal("a missing file was downloaded")
	}
}
