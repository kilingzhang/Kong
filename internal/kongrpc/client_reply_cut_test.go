package kongrpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"kong/internal/kongproto"
)

// A reply that ends before its JSON does was cut on the way. The caller
// gets a lost link, not a JSON error, and a request that can be repeated is
// repeated once.
func TestCutReplyIsRepeatedOnceAndComesWhole(t *testing.T) {
	whole := `{"turns":[{"id":"a"},{"id":"b"}],"last_seq":7}`
	var requests atomic.Int32
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			_, _ = w.Write([]byte(whole[:len(whole)/2]))
			return
		}
		_, _ = w.Write([]byte(whole))
	}), ClientOptions{})

	var got struct {
		LastSeq int `json:"last_seq"`
	}
	if err := c.CallNode(context.Background(), "dev1", guardBackgroundMethod, nil, &got); err != nil {
		t.Fatalf("a cut reply that comes whole on the retry: %v", err)
	}
	if got.LastSeq != 7 {
		t.Fatalf("decoded %+v, want last_seq 7", got)
	}
	if n := requests.Load(); n != 2 {
		t.Fatalf("requests = %d, want the first and one retry", n)
	}
}

func TestCutReplyThatKeepsBeingCutEndsAsALostLink(t *testing.T) {
	var requests atomic.Int32
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"turns":[{"id":"a"},{"id`))
	}), ClientOptions{})

	err := c.CallNode(context.Background(), "dev1", guardBackgroundMethod, nil, nil)
	apiErr, ok := kongproto.AsAPIError(err)
	if !ok || apiErr.Code != kongproto.ErrCodeLinkLost {
		t.Fatalf("a reply that is always cut: %v, want link_lost", err)
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		t.Fatalf("the caller got a JSON syntax error: %v", err)
	}
	if n := requests.Load(); n != 2 {
		t.Fatalf("requests = %d, want exactly one retry", n)
	}
}

// The raw call, which the gateway decodes itself, gets the same check: it
// never receives half a document.
func TestCutReplyIsCaughtOnTheRawCallToo(t *testing.T) {
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("\n"))
	}), ClientOptions{})

	raw, err := c.CallNodeRaw(context.Background(), "dev1", guardBackgroundMethod, nil)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeLinkLost {
		t.Fatalf("raw call of a reply with no JSON in it: %q, %v, want link_lost", raw, err)
	}
}

// A whole reply, and one with no body, pass untouched.
func TestWholeAndEmptyRepliesPassUntouched(t *testing.T) {
	var empty atomic.Bool
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if empty.Load() {
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
	}), ClientOptions{})

	raw, err := c.CallNodeRaw(context.Background(), "dev1", guardBackgroundMethod, nil)
	if err != nil || string(raw) != `{"ok":true}`+"\n" {
		t.Fatalf("whole reply: %q, %v", raw, err)
	}
	empty.Store(true)
	if raw, err = c.CallNodeRaw(context.Background(), "dev1", guardBackgroundMethod, nil); err != nil || len(raw) != 0 {
		t.Fatalf("empty reply: %q, %v", raw, err)
	}
}
