package kongd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

// streamFromModel asks a server to pass on the reply of the model at upstream,
// the way another computer does, with budget until the reply starts.
func streamFromModel(t *testing.T, upstream *httptest.Server, budgetMs string) (string, error) {
	t.Helper()
	_, dir, _ := startLinkedTestServer(t, daemonctl.Config{})
	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"provider_id":"local:` + u.Port() + `","path":"/v1/chat/completions","body":"e30="}`
	req, err := http.NewRequest(http.MethodPost, "http://localhost"+kongproto.AIProxyStreamPath, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(kongproto.HeaderBudgetMs, budgetMs)
	resp, err := unixHTTPClient(dir + "/s.sock").Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, got)
	}
	return string(got), err
}

// The budget of a request ends once its reply starts. A model that writes for
// longer than that is not cut off.
func TestModelReplyOutlastsTheRequestBudget(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for range 5 {
			_, _ = io.WriteString(w, "data: word\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	got, err := streamFromModel(t, upstream, "400")
	if err != nil || strings.Count(got, "data: word") != 5 || !strings.HasSuffix(got, "data: [DONE]\n\n") {
		t.Fatalf("got %q, %v; want the whole reply", got, err)
	}
}

// A model's reply that breaks off fails. It never ends as if it were whole.
func TestModelReplyThatBreaksOffFails(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "data: half\n\n")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	defer upstream.Close()
	if got, err := streamFromModel(t, upstream, "5000"); err == nil {
		t.Fatalf("a reply that broke off ended cleanly with %q", got)
	}
}
