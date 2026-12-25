package kongd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// priorityStream notes the send priorities a request's stream is given.
type priorityStream struct {
	meshconn.Stream
	set []int
}

func (s *priorityStream) SetPriority(p int) error {
	s.set = append(s.set, p)
	return nil
}

// A large piece of a file is sent back behind every smaller message, by the
// computer that has the file and by the one in between.
func TestLargeFileReplyIsSentBehindEverythingElse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, _, cardB := startLinkedTestServer(t, daemonctl.Config{})
	makeTestDevices(t, srvA, srvB)
	sock := filepath.Join(dirA, "s.sock")
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dirA, SocketPath: sock, Endpoint: "unix://" + sock}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	const peer = "host:node-b"
	if _, err := cli.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: peer, Label: "Peer B", Endpoints: []string{deviceEndpoint(cardB)}, Card: &cardB,
	}}); err != nil {
		t.Fatal(err)
	}
	waitForMeshNodeOnline(t, ctx, cli, peer)

	dir := t.TempDir()
	file := func(name string, size int) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(strings.Repeat("x", size)), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	small, large := file("small", 1<<10), file("large", 300<<10)
	normal, bulk := kongproto.LaneNormal.Policy().Priority, kongproto.LaneBulk.Policy().Priority
	for _, tc := range []struct {
		name, node, path string
		want             []int
	}{
		{"small", "", small, []int{normal}},
		{"large", "", large, []int{normal, bulk}},
		{"small through another server", peer, small, []int{normal}},
		{"large through another server", peer, large, []int{normal, bulk}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(kongrpc.FSReadInput{Path: tc.path, Limit: 512 << 10})
			stream := &priorityStream{}
			rctx := context.WithValue(ctx, ctxKeyPrincipal{}, kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionDevice})
			rctx = meshconn.WithLinkConn(rctx, &meshconn.LinkConn{Stream: stream})
			r := httptest.NewRequestWithContext(rctx, http.MethodPost, kongproto.RPCPathPrefix+"fs.read", strings.NewReader(string(body)))
			r.Header.Set(kongproto.HeaderNode, tc.node)
			w := httptest.NewRecorder()
			srvA.handleRPC(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if !slices.Equal(stream.set, tc.want) {
				t.Fatalf("sent at priorities %v, want %v", stream.set, tc.want)
			}
		})
	}
}
