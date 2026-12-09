package gateway

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testrpc"
)

// TestPhoneUploadsItsJournal checks that the phone uploads its whole
// journal when the session starts and again once a new entry settles, and
// that a failed upload is not journaled itself.
func TestPhoneUploadsItsJournal(t *testing.T) {
	settle, spacing := journalUploadSettle, journalUploadSpacing
	journalUploadSettle, journalUploadSpacing = 20*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { journalUploadSettle, journalUploadSpacing = settle, spacing })

	uploads := make(chan kongproto.MeshJournal, 8)
	hello := kongproto.NewHello("srv", kongproto.DeviceKindComputer, []string{"server.hello", journalUploadMethod})
	fake := &testrpc.Server{Hello: &hello, Handle: func(req testrpc.Request) (any, *kongproto.APIError) {
		if req.Method == journalUploadMethod {
			var in kongproto.MeshJournalUploadInput
			_ = json.Unmarshal(req.Params, &in)
			uploads <- in.Journal
		}
		return map[string]any{}, nil
	}}
	ts := httptest.NewServer(fake)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Endpoint: ts.URL})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	g := NewManager(ManagerConfig{})
	g.recordPhoneRequest("keystudio", kongrpc.RequestRecord{At: time.Now(), Method: "session.list", Took: 3 * time.Second, Outcome: "ok", Path: "tailnet"})
	g.recordPhoneRequest("keystudio", kongrpc.RequestRecord{At: time.Now(), Method: journalUploadMethod, Took: 15 * time.Second, Outcome: kongproto.ErrCodeDeadlineExceeded})

	sessCtx, endSession := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		g.uploadJournal(sessCtx, cli, func(context.Context) string { return "iPhone" })
		close(done)
	}()
	next := func() kongproto.MeshJournal {
		t.Helper()
		select {
		case j := <-uploads:
			return j
		case <-time.After(5 * time.Second):
			t.Fatal("no upload")
			return kongproto.MeshJournal{}
		}
	}
	first := next()
	if first.Label != "iPhone" || first.Kind != kongproto.DeviceKindPhone || len(first.Requests) != 1 || first.Requests[0].Method != "session.list" {
		t.Fatalf("first upload %+v, want the one stalled request and not the failed upload", first)
	}
	g.phoneJournal().AddLink(kongrpc.PauseRecord{At: time.Now(), Method: "fs.list", For: 5 * time.Second, Cause: kongproto.ErrCodeDeadlineExceeded}.Entry("keystudio"))
	second := next()
	if len(second.Links) != 1 || second.Links[0].Event != "paused" || second.Links[0].Device != "keystudio" || len(second.Requests) != 1 {
		t.Fatalf("second upload %+v, want the whole journal with the new pause", second)
	}
	endSession()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the uploader did not stop with the session")
	}
}
