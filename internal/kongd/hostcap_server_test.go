//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type denyConfirmer struct{}

func (denyConfirmer) ConfirmLocalAction(context.Context, string, string) (bool, error) {
	return false, nil
}

// TestHostCapPermissionConfirmCancelRunsNothing covers the local cancel path:
// a declined confirmation must not reach the system prompt or the drag card,
// and it must free the permission for a later attempt.
func TestHostCapPermissionConfirmCancelRunsNothing(t *testing.T) {
	stateDir := hostCapTempDir(t)
	sock := filepath.Join(stateDir, "s.sock")
	perms := &scriptedPermissions{state: HostCapPermissionDenied}
	srv, err := NewServer(Config{
		StateDir:        stateDir,
		SocketPath:      sock,
		Endpoint:        "unix://" + sock,
		ServerUI:        true,
		LocalUIVerifier: fakeLocalUIVerifier{},
		HostCapEnv: &HostCapEnvironment{
			Clock:        newFakeClock().Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Indicator:    &fakeIndicator{},
			Backend:      &fakeHostCapBackend{},
			Permissions:  perms,
			Confirmer:    denyConfirmer{},
		},
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown()

	uid, pid := 501, 4242
	principal := Principal{
		Kind: "peer", Admission: AdmissionPeerCredentials, Transport: "unix",
		Path: "unix", UID: &uid, PID: &pid,
	}
	if kind := srv.hostcap.Subject(principal).kind; kind != hostCapSubjectLocalUI {
		t.Fatalf("subject kind = %q, want local UI", kind)
	}
	_, apiErr := srv.hostCapPermissionAction(context.Background(), principal, json.RawMessage(`{"permission":"screen_recording"}`), "request")
	if apiErr == nil || apiErr.Code != ErrCodeLocalActionRequired {
		t.Fatalf("cancelled confirmation error = %+v, want local_action_required", apiErr)
	}
	if req, guide, opened := perms.counts(); req != 0 || guide != 0 || opened != 0 {
		t.Fatalf("requests=%d guides=%d opened=%d, want all zero after cancel", req, guide, opened)
	}
	if !srv.hostcap.BeginPermissionFlow(HostCapPermissionScreenRecording) {
		t.Fatal("a cancelled confirmation left the permission flow claimed")
	}
	srv.hostcap.EndPermissionFlow(HostCapPermissionScreenRecording)
}

type gateConfirmer struct {
	mu      sync.Mutex
	calls   int
	started chan struct{}
	gate    chan struct{}
}

func (c *gateConfirmer) ConfirmLocalAction(ctx context.Context, _, _ string) (bool, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	select {
	case c.started <- struct{}{}:
	default:
	}
	select {
	case <-c.gate:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	return true, nil
}

func (c *gateConfirmer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// TestHostCapPermissionTwoEntriesConfirmOnce keeps the local confirmation
// behind the same claim as the prompt: two entries for one permission cannot
// show two macOS dialogs.
func TestHostCapPermissionTwoEntriesConfirmOnce(t *testing.T) {
	stateDir := hostCapTempDir(t)
	sock := filepath.Join(stateDir, "s.sock")
	perms := &scriptedPermissions{state: HostCapPermissionDenied, requestGrants: true}
	confirmer := &gateConfirmer{started: make(chan struct{}, 2), gate: make(chan struct{})}
	srv, err := NewServer(Config{
		StateDir:        stateDir,
		SocketPath:      sock,
		Endpoint:        "unix://" + sock,
		ServerUI:        true,
		LocalUIVerifier: fakeLocalUIVerifier{},
		HostCapEnv: &HostCapEnvironment{
			Clock:        newFakeClock().Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Indicator:    &fakeIndicator{},
			Backend:      &fakeHostCapBackend{},
			Permissions:  perms,
			Confirmer:    confirmer,
		},
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown()

	uid, pid := 501, 4242
	principal := Principal{
		Kind: "peer", Admission: AdmissionPeerCredentials, Transport: "unix",
		Path: "unix", UID: &uid, PID: &pid,
	}
	payload := json.RawMessage(`{"permission":"screen_recording"}`)
	firstDone := make(chan struct{})
	go func() {
		_, _ = srv.hostCapPermissionAction(context.Background(), principal, payload, "request")
		close(firstDone)
	}()
	select {
	case <-confirmer.started:
	case <-time.After(time.Second):
		t.Fatal("the first entry never asked for local confirmation")
	}
	secondDone := make(chan struct{})
	go func() {
		_, _ = srv.hostCapPermissionAction(context.Background(), principal, payload, "settings")
		close(secondDone)
	}()
	select {
	case <-secondDone:
	case <-time.After(time.Second):
		t.Fatal("the second entry blocked on the local confirmation")
	}
	if got := confirmer.count(); got != 1 {
		t.Fatalf("local confirmation ran %d times, want 1", got)
	}
	close(confirmer.gate)
	<-firstDone
	waitHostCapCondition(t, "single request", func() bool {
		req, _, _ := perms.counts()
		return req == 1
	})
}

func TestHostCapRPCAndStreamOverLocalSocket(t *testing.T) {
	stateDir := hostCapTempDir(t)
	sock := filepath.Join(stateDir, "s.sock")
	clock := newFakeClock()
	indicator := &fakeIndicator{}
	srv, err := NewServer(Config{
		StateDir:   stateDir,
		SocketPath: sock,
		Endpoint:   "unix://" + sock,
		HostCapEnv: &HostCapEnvironment{
			Clock:        clock.Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Indicator:    indicator,
			Backend: &fakeHostCapBackend{
				displays: []HostCapDisplay{{ID: 1, Width: 100, Height: 50, IsMain: true}},
			},
			Permissions: fakePermissionChecker{granted: true},
		},
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()
	hostCapWaitSocket(t, sock)
	defer srv.Shutdown()

	cli, err := ConnectControl(ctx, ClientOptions{
		Config:   Config{StateDir: stateDir},
		Endpoint: "unix://" + sock,
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	var st HostCapStatus
	if _, err := cli.Call(ctx, "hostcap.status", map[string]any{}, &st); err != nil {
		t.Fatalf("hostcap.status: %v", err)
	}
	if !st.Available || st.ScreenRecording != HostCapPermissionGranted {
		t.Fatalf("unexpected status: %+v", st)
	}
	// An ordinary same-UID CLI has no proven host identity: summary only.
	if _, err := cli.CallRaw(ctx, "hostcap.displays", map[string]any{}); err == nil {
		t.Fatal("an unverified CLI must not enumerate displays")
	}

	hc, baseURL := cli.HTTPClient(5 * time.Second)
	resp, err := hc.Get(baseURL + "/api/host/stream?session_id=hcs_nope&ticket=nope")
	if err != nil {
		t.Fatalf("stream probe: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("media handshake without a valid identity/ticket must be 403, got %d", resp.StatusCode)
	}
}

func TestHostCapMethodsRegistered(t *testing.T) {
	stateDir := hostCapTempDir(t)
	sock := filepath.Join(stateDir, "s.sock")
	srv, err := NewServer(Config{StateDir: stateDir, SocketPath: sock, Endpoint: "unix://" + sock}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	for _, method := range []string{
		"hostcap.status", "hostcap.capture.start", "hostcap.control.acquire",
		"hostcap.input.send", "hostcap.audit.list",
	} {
		srv.mu.Lock()
		_, ok := srv.goMethods[method]
		srv.mu.Unlock()
		if !ok {
			t.Fatalf("method %s is not registered", method)
		}
	}
}

func featureSet(features []string) map[string]bool {
	out := make(map[string]bool, len(features))
	for _, f := range features {
		out[f] = true
	}
	return out
}

func TestWelcomeFeaturesWithoutNativeBackend(t *testing.T) {
	stateDir := hostCapTempDir(t)
	sock := filepath.Join(stateDir, "s.sock")
	srv, err := NewServer(Config{StateDir: stateDir, SocketPath: sock, Endpoint: "unix://" + sock}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()

	got := featureSet(srv.welcomeFeatures())
	for _, want := range []string{FeatureHostCapV1, FeatureHostCapPermissionsV1} {
		if !got[want] {
			t.Fatalf("welcome features missing %s: %v", want, srv.welcomeFeatures())
		}
	}
	for _, unwanted := range []string{FeatureHostCapStreamV1, FeatureHostCapInputV1} {
		if got[unwanted] {
			t.Fatalf("welcome features must not advertise %s without a native backend", unwanted)
		}
	}
	for _, stale := range []string{"hostcap_status_v1", "hostcap_screen_v1", "hostcap_h264_v1"} {
		if got[stale] {
			t.Fatalf("welcome features must not advertise stale capability %q", stale)
		}
	}
}

func TestWelcomeFeaturesAdvertiseFullSetWithNativeBackend(t *testing.T) {
	stateDir := hostCapTempDir(t)
	sock := filepath.Join(stateDir, "s.sock")
	srv, err := NewServer(Config{
		StateDir:   stateDir,
		SocketPath: sock,
		Endpoint:   "unix://" + sock,
		HostCapEnv: &HostCapEnvironment{
			Clock:       newFakeClock().Now,
			Indicator:   &fakeIndicator{},
			Backend:     &fakeHostCapBackend{},
			Permissions: fakePermissionChecker{granted: true},
		},
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()

	got := featureSet(srv.welcomeFeatures())
	for _, want := range HostCapFeatures() {
		if !got[want] {
			t.Fatalf("welcome features missing %s: %v", want, srv.welcomeFeatures())
		}
	}
}

func hostCapTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "khc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func hostCapWaitSocket(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := os.Stat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("socket %s did not appear", path)
}
