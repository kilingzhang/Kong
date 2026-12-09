package kongrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// bigReply is a JSON reply that compresses well, like a session's turns.
func bigReply() map[string]any {
	turns := make([]map[string]string, 2000)
	for i := range turns {
		turns[i] = map[string]string{"kind": "assistant", "text": "The build passed and the tests are green."}
	}
	return map[string]any{"turns": turns}
}

// A request to another device offers zstd, and its reply arrives
// compressed and reads back whole.
func TestRepliesToAnotherDeviceAreCompressed(t *testing.T) {
	want, _ := json.Marshal(bigReply())
	var offered, wire atomic.Int64
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if OffersZstd(r.Header) {
			offered.Add(1)
		}
		rec := httptest.NewRecorder()
		WriteReply(rec, r, http.StatusOK, want)
		wire.Store(int64(rec.Body.Len()))
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}), ClientOptions{})
	raw, err := c.CallNodeRaw(context.Background(), "dev1", guardSharedMethod, nil)
	if err != nil {
		t.Fatal(err)
	}
	if offered.Load() != 1 || string(raw) != string(want) {
		t.Fatalf("offered %d times, reply %d bytes, want one offer and the %d byte reply", offered.Load(), len(raw), len(want))
	}
	if wire.Load()*4 > int64(len(want)) {
		t.Fatalf("crossed the line as %d bytes of %d, want at most a quarter", wire.Load(), len(want))
	}
}

// A request to the server itself, over its local socket, does not offer
// zstd; a small reply goes as it is even when offered.
func TestLocalRequestsAndSmallRepliesStayPlain(t *testing.T) {
	var (
		mu     sync.Mutex
		offers []bool
	)
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		offers = append(offers, OffersZstd(r.Header))
		mu.Unlock()
		WriteReply(w, r, http.StatusOK, []byte(`{"ok":true}`))
		if w.Header().Get("Content-Encoding") != "" {
			t.Errorf("small reply compressed")
		}
	}), ClientOptions{})
	if err := c.Call(context.Background(), guardSharedMethod, nil, nil); err != nil {
		t.Fatal(err)
	}
	var out struct{ OK bool }
	if err := c.CallNode(context.Background(), "dev1", guardInteractiveMethod, nil, &out); err != nil || !out.OK {
		t.Fatalf("small reply: %v %+v", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(offers) != 2 || offers[0] || !offers[1] {
		t.Fatalf("offers %v, want none to the server itself and one to another device", offers)
	}
}

// A device from before compression ignores the offer; its plain reply
// still reads.
func TestPlainReplyFromAnOlderDevice(t *testing.T) {
	want, _ := json.Marshal(bigReply())
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(want)
	}), ClientOptions{})
	raw, err := c.CallNodeRaw(context.Background(), "dev1", guardSharedMethod, nil)
	if err != nil || string(raw) != string(want) {
		t.Fatalf("plain reply: %v, %d bytes", err, len(raw))
	}
}

// Each flush of a compressed events stream reaches the reader at once,
// before the next frame is written.
func TestCompressedFramesArriveAtEachFlush(t *testing.T) {
	next := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := NewFrameWriter(w, r)
		defer out.Close()
		w.WriteHeader(http.StatusOK)
		for i, line := range []string{"first", "second"} {
			if i > 0 {
				select {
				case <-next:
				case <-time.After(5 * time.Second):
					return
				}
			}
			_, _ = out.Write([]byte(strings.Repeat(line, 300) + "\n"))
			_ = out.Flush()
		}
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL, nil)
	offerZstd(req.Header)
	resp, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if !isZstd(resp.Header) {
		t.Fatalf("stream not compressed: %v", resp.Header)
	}
	frames, closeFrames, err := frameReader(resp)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFrames()
	rd := bufio.NewReader(frames)
	for i, want := range []string{"first", "second"} {
		got := make(chan string, 1)
		go func() {
			line, _ := rd.ReadString('\n')
			got <- line
		}()
		select {
		case line := <-got:
			if strings.TrimSpace(line) != strings.Repeat(want, 300) {
				t.Fatalf("frame %d: %q", i, line[:min(len(line), 40)])
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("frame %d did not arrive at its flush", i)
		}
		if i == 0 {
			close(next)
		}
	}
}
