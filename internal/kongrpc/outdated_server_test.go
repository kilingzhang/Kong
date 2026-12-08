//go:build !ios && !android

package kongrpc

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

// A server from before this protocol answers its status page but has no
// events stream; connecting to it must say so, so the app can replace it.
func TestConnectToAnOutdatedServerReportsIt(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kong-old-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"running":true,"version":"0.2.58-beta.1"}`))
	})
	mux.HandleFunc("/", http.NotFound)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = ConnectControl(ctx, ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
		ClientLabel: "test",
	})
	if !errors.Is(err, kongproto.ErrOutdatedServer) {
		t.Fatalf("ConnectControl = %v, want ErrOutdatedServer", err)
	}
}
