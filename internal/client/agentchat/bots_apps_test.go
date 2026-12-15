package agentchat

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentproto"
)

// appsTestHost is a computer whose bots have Linear, with a sign-in that ends
// the way the test says.
type appsTestHost struct {
	botsTestHost
	mu       sync.Mutex
	redirect string
	page     string // the sign-in page; empty when a token is enough
	finished []agentproto.BotAppSignInResult
	finish   error
}

func (h *appsTestHost) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch in := params.(type) {
	case agentproto.BotAppSignInInput:
		h.redirect = in.RedirectURL
		*out.(*agentproto.BotAppSignIn) = agentproto.BotAppSignIn{ID: "s1", URL: h.page}
		return nil
	case agentproto.BotAppSignInResult:
		h.finished = append(h.finished, in)
		*out.(*agentproto.BotApp) = agentproto.BotApp{ID: "a1", Name: "Linear", Accounts: []agentproto.BotAppAccount{{ID: "acc", State: agentproto.BotAppReady}}}
		return h.finish
	}
	return h.botsTestHost.CallServerNode(ctx, sid, method, params, out)
}

func (h *appsTestHost) ends() []agentproto.BotAppSignInResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]agentproto.BotAppSignInResult(nil), h.finished...)
}

// browse acts as the browser: it opens what the app sent back and returns the page.
func (h *appsTestHost) browse(t *testing.T, query string) (int, string) {
	t.Helper()
	h.mu.Lock()
	u := h.redirect + "?" + query
	h.mu.Unlock()
	resp, err := http.Get(u)
	if err != nil {
		t.Errorf("the browser got %v", err)
		return 0, ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestAppSignInComesBackToThisDevice(t *testing.T) {
	h := &appsTestHost{botsTestHost: botsTestHost{t: t, hosts: []string{"studio"}, lists: map[string]agentproto.BotListResult{}}, page: "https://linear.example/authorize?state=st4te"}
	c := NewBotsController(h)
	c.ApplyList("studio", agentproto.BotListResult{Apps: []agentproto.BotApp{{ID: "b", Name: "Sentry"}, {ID: "a1", Name: "Linear", Accounts: []agentproto.BotAppAccount{{ID: "acc", State: agentproto.BotAppNeedsAuth}}}}})
	if got := c.Apps("studio"); len(got) != 2 || got[0].Name != "Linear" {
		t.Fatalf("apps = %+v", got)
	}
	words := SignInWords{Done: "Linear <connected>", Failed: "It did not work", Close: "Go back to Kong"}
	in := agentproto.BotAppSignInInput{AppID: "a1", AccountID: "acc"}
	var wg sync.WaitGroup
	body, opened, back := "", 0, 0
	c.OnSignInPage = func(page string, _ func()) {
		opened++
		if s, ok := c.AppSignIn("studio", "a1", "acc"); !ok || s.URL != page || s.Finishing {
			t.Errorf("under way = %+v %v", s, ok)
		}
		if code, _ := h.browse(t, "code=evil&state=other"); code != http.StatusNotFound {
			t.Errorf("a page with another state got %d", code)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, body = h.browse(t, "code=c0de&state=st4te&iss=https%3A%2F%2Flinear.example")
		}()
	}
	c.OnSignInDone = func() { back++ }
	var got error
	c.SignInAppAsync("studio", in, words, func(err error) { got = err })
	wg.Wait()
	if got != nil || opened != 1 || back != 1 {
		t.Fatalf("sign-in = %v, opened %d times, back %d times", got, opened, back)
	}
	if f := h.ends(); len(f) != 1 || f[0] != (agentproto.BotAppSignInResult{ID: "s1", Code: "c0de", State: "st4te", Iss: "https://linear.example"}) {
		t.Fatalf("the home computer got %+v", f)
	}
	if !strings.Contains(body, "Linear &lt;connected&gt;") || !strings.Contains(body, "Go back to Kong") {
		t.Fatalf("the browser shows %q", body)
	}
	if a, _ := c.App("studio", "a1"); a.State() != agentproto.BotAppReady {
		t.Fatalf("app = %+v", a)
	}
	if _, ok := c.AppSignIn("studio", "a1", "acc"); ok {
		t.Fatal("still under way")
	}

	// The user says no, and the home computer passes it on.
	h.finish = errors.New("access denied")
	c.OnSignInPage = func(string, func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, body = h.browse(t, "error=access_denied&state=st4te")
		}()
	}
	c.SignInAppAsync("studio", in, words, func(err error) { got = err })
	wg.Wait()
	if got == nil || h.ends()[1].Error != "access_denied" || !strings.Contains(body, "It did not work") {
		t.Fatalf("after a no: %v, %+v, %q", got, h.ends()[1], body)
	}

	// Giving up stops the listener, and a page without https never opens.
	c.OnSignInPage = func(string, func()) { c.CancelAppSignIn("studio", "a1", "acc") }
	c.SignInAppAsync("studio", in, words, func(err error) { got = err })
	if !errors.Is(got, ErrAppSignInCancelled) {
		t.Fatalf("after giving up: %v", got)
	}
	c.OnSignInPage = func(_ string, closed func()) { closed() }
	c.SignInAppAsync("studio", in, words, func(err error) { got = err })
	if !errors.Is(got, ErrAppSignInCancelled) {
		t.Fatalf("after closing the page: %v", got)
	}
	c.OnSignInPage = func(page string, _ func()) { t.Errorf("opened %s", page) }
	for _, page := range []string{"http://linear.example/authorize?state=x", "file:///etc/passwd?state=x", "javascript:alert(1)"} {
		h.page = page
		if c.SignInAppAsync("studio", in, words, func(err error) { got = err }); got == nil || errors.Is(got, ErrAppSignInCancelled) {
			t.Fatalf("%s: %v", page, got)
		}
	}
	// A token needs no page and no listener.
	h.page = ""
	in.Token = "t"
	if c.SignInAppAsync("studio", in, words, func(err error) { got = err }); got != nil || h.redirect != "" {
		t.Fatalf("with a token: %v, redirect %q", got, h.redirect)
	}
}

func TestSignInListenerTakesAnotherPort(t *testing.T) {
	first, err := listenForSignIn(SignInWords{})
	if err != nil {
		t.Fatal(err)
	}
	defer first.close(false)
	second, err := listenForSignIn(SignInWords{})
	if err != nil {
		t.Fatal(err)
	}
	defer second.close(false)
	a, _ := url.Parse(first.url)
	b, _ := url.Parse(second.url)
	if a.Host == b.Host || b.Hostname() != "127.0.0.1" || b.Path != "/callback" {
		t.Fatalf("%s and %s", first.url, second.url)
	}
}
