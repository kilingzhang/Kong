package kongrpc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"kong/internal/kongproto"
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
	OfferZstd(req.Header)
	resp, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if !isZstd(resp.Header) {
		t.Fatalf("stream not compressed: %v", resp.Header)
	}
	frames, closeFrames, err := plainReader(resp)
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

// Pictures and archives travel as base64 in JSON. Compressed they must not be
// larger than the file itself, give or take a hundredth.
func TestBase64CompressesToTheFilesOwnSize(t *testing.T) {
	file := make([]byte, 256<<10)
	_, _ = rand.Read(file)
	body, _ := json.Marshal(map[string]any{"data": file, "eof": true})
	small, ok := compressBody(body)
	if !ok || len(small) > len(file)*101/100 {
		t.Fatalf("a %d byte file crosses the line as %d bytes", len(file), len(small))
	}
}

// Requests are compressed only on a link, and only while the server says that
// it takes them so.
func TestRequestsAreCompressedOnceTheServerTakesThem(t *testing.T) {
	want, _ := json.Marshal(bigReply())
	var takes atomic.Bool
	var encoding atomic.Value
	var got atomic.Value
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoding.Store(r.Header.Get("Content-Encoding"))
		raw, _ := io.ReadAll(r.Body)
		plain, err := DecodeRequest(r.Header, raw)
		if err != nil {
			t.Error(err)
		}
		got.Store(string(plain))
		if takes.Load() {
			OfferZstd(w.Header())
		}
		WriteReply(w, r, http.StatusOK, []byte(`{"ok":true}`))
	}), ClientOptions{})
	send := func(want, wantEncoding string) {
		t.Helper()
		if err := c.Call(context.Background(), guardSharedMethod, json.RawMessage(want), nil); err != nil {
			t.Fatal(err)
		}
		if encoding.Load() != wantEncoding || got.Load() != want {
			t.Fatalf("Content-Encoding %q, want %q; body %d bytes, want %d", encoding.Load(), wantEncoding, len(got.Load().(string)), len(want))
		}
	}
	send(string(want), "")
	takes.Store(true)
	send(string(want), "")
	// Not on a link: this client talks to its own computer.
	send(string(want), "")
	c.mu.Lock()
	c.endpoint = "p2p://peer"
	c.mu.Unlock()
	send(string(want), "zstd")
	send(`{"a":1}`, "")
	takes.Store(false)
	send(string(want), "zstd")
	send(string(want), "")
}

func TestACompressedRequestCannotExceedTheLimit(t *testing.T) {
	h := http.Header{"Content-Encoding": {"zstd"}}
	bomb, _ := compressBody(bytes.Repeat([]byte("a"), kongproto.MaxRequestBytes+1))
	_, err := DecodeRequest(h, bomb)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeTooLarge {
		t.Fatalf("%d bytes that unpack to more than the limit gave %v", len(bomb), err)
	}
	if _, err := DecodeRequest(h, []byte("not zstd")); err == nil {
		t.Fatal("a broken body was accepted")
	}
}

func TestTextFilesAreWrittenCompressed(t *testing.T) {
	text := bytes.Repeat([]byte("func main() {}\n"), 1000)
	noise := make([]byte, 5000)
	_, _ = rand.Read(noise)
	noise[3] = 0
	for name, c := range map[string]struct {
		data       []byte
		offer      bool
		rng        string
		compressed bool
	}{
		"text":             {text, true, "", true},
		"text, no offer":   {text, false, "", false},
		"part of a text":   {text, true, "bytes=0-9", false},
		"picture":          {noise, true, "", false},
		"very little text": {text[:100], true, "", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if c.offer {
			OfferZstd(r.Header)
		}
		if c.rng != "" {
			r.Header.Set("Range", c.rng)
		}
		rec := httptest.NewRecorder()
		file := bytes.NewReader(c.data)
		done, err := WriteTextFile(rec, r, file, int64(len(c.data)))
		if err != nil || done != c.compressed {
			t.Errorf("%s: written %v, %v", name, done, err)
			continue
		}
		if !done {
			if rest, _ := io.ReadAll(file); !bytes.Equal(rest, c.data) || rec.Body.Len() != 0 {
				t.Errorf("%s: the file or the reply was used up", name)
			}
			continue
		}
		body, closeBody, err := plainReader(rec.Result())
		if err != nil {
			t.Fatal(err)
		}
		back, err := io.ReadAll(body)
		closeBody()
		if err != nil || !bytes.Equal(back, c.data) || rec.Body.Len()*4 > len(c.data) {
			t.Errorf("%s: %d bytes back of %d, %v", name, len(back), len(c.data), err)
		}
	}
}
