package remotedesktop

import (
	"net"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/remoteview"
)

// The running app only queues UI updates. The video view is made in one, so
// frames must wait for it or the screen stays black.
func TestAppleShareFramesReachTheViewWhenUIUpdatesAreQueued(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", make(chan byte, 64), "")

	r, h := newAsyncTestController(t)
	svc := newTestAppleRemoteViewSvc()
	h.syncUI(t, func() {
		h.hosts = []kongproto.HostRecord{{ID: "rec-apple-1", HostID: "host-apple-1", Label: "Remote Mac"}}
		st := r.remoteDesktopState()
		st.open = true
		st.gen = r.allocateGen()
		st.recordID, st.hostID = "rec-apple-1", "host-apple-1"
		st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
		as := st.ensureApple()
		as.addr, as.user, as.password = ln.Addr().String(), "dev", "s3cr3t"
		r.startAppleShareConnect(st, false)
	})
	t.Cleanup(func() { h.syncUI(t, func() { r.remoteDesktopState().teardownLocal() }) })

	select {
	case <-svc.presentCh:
	case <-time.After(4 * time.Second):
		t.Fatal("no frame reached the video view")
	}
}
