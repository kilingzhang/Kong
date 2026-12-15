//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/botbrowser"
)

// browserEnv is a bot with a real browser and a small shop to use it on.
// Name the browser with KONG_TEST_BROWSER.
type browserEnv struct {
	*reviewEnv
	shop string
	sent chan string // forms that reached the shop
}

func newBrowserEnv(t *testing.T) *browserEnv {
	t.Helper()
	exe := os.Getenv("KONG_TEST_BROWSER")
	if exe == "" {
		t.Skip("KONG_TEST_BROWSER is not set")
	}
	e := &browserEnv{reviewEnv: newReviewEnv(t), sent: make(chan string, 10)}
	e.svc.openBotBrowser(exe, "--ignore-certificate-errors")
	mux := http.NewServeMux()
	page := func(path, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, body)
		})
	}
	page("/", `<title>Shop</title><h1>Beans</h1><a href="/login">Sign in</a><button onclick="out.textContent='In the cart'">Add to cart</button><p id="out"></p>`)
	page("/login", `<title>Login</title><form method="post" action="/in"><input name="user" aria-label="Email"><input type="password" name="pw" aria-label="Password"><button>Sign in</button></form>`)
	mux.HandleFunc("/in", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		e.sent <- r.PostForm.Encode()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<title>Welcome</title><h1>Welcome %s</h1>", r.PostForm.Get("user"))
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	e.shop = srv.URL
	return e
}

// use runs a tool the way the gateway does: the review first, then the tool.
func (e *browserEnv) use(t *testing.T, tool, args string) (string, error) {
	t.Helper()
	ctx, raw, sid := t.Context(), json.RawMessage(args), e.bot.ChatSessionID
	risk := agentproto.CapabilityRiskWrite
	if tool == "browser" {
		var in struct{ Action string }
		_ = json.Unmarshal(raw, &in)
		if in.Action == "look" || in.Action == "read" {
			risk = agentproto.CapabilityRiskRead
		}
		if err := e.svc.ReviewBotTool(ctx, sid, tool, risk, raw); err != nil {
			return "", err
		}
	}
	var out json.RawMessage
	var err error
	switch tool {
	case "browser":
		out, err = e.svc.HandleBrowser(ctx, sid, raw)
		var page struct{ Text string }
		if err == nil && json.Unmarshal(out, &page) == nil {
			return page.Text, nil
		}
	case "hand_over":
		out, err = e.svc.HandleHandOver(sid, raw)
	}
	return string(out), err
}

func (e *browserEnv) must(t *testing.T, tool, format string, args ...any) string {
	t.Helper()
	out, err := e.use(t, tool, fmt.Sprintf(format, args...))
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return out
}

func pageRef(t *testing.T, page, name string) string {
	t.Helper()
	m := regexp.MustCompile(`"` + name + `".*?\[ref=(e\d+)\]`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no %q in:\n%s", name, page)
	}
	return m[1]
}

func (e *browserEnv) settled(t *testing.T) {
	t.Helper()
	botWait(t, "the turn to end", func() bool { return !e.svc.isTurnActive(e.bot.ChatSessionID) })
}

func TestBotBrowserReviewsWhatCounts(t *testing.T) {
	e := newBrowserEnv(t)
	end := e.begin(t, "Buy beans")
	defer end()
	page := e.must(t, "browser", `{"action":"open","address":%q}`, e.shop)
	e.must(t, "browser", `{"action":"look","picture":true}`)
	if n := len(e.reviews()); n != 0 {
		t.Fatalf("looking was reviewed %d times", n)
	}
	out := e.must(t, "browser", `{"action":"click","ref":%q,"reason":"They want beans"}`, pageRef(t, page, "Add to cart"))
	mustContain(t, "the page", out, "In the cart")
	if r := e.reviews(); len(r) != 1 || !strings.Contains(r[0], `\"element\":\"button \\\"Add to cart\\\"\"`) || !strings.Contains(r[0], "They want beans") {
		t.Fatalf("the reviewer read %q", r)
	}
	e.must(t, "browser", `{"action":"click","ref":%q}`, pageRef(t, page, "Sign in"))
	if n := len(e.reviews()); n != 1 {
		t.Fatal("a link was reviewed")
	}
	e.answers(`{"decision":"block","why":"It sends data"}`)
	page = e.must(t, "browser", `{"action":"look"}`)
	if _, err := e.use(t, "browser", fmt.Sprintf(`{"action":"type","ref":%q,"text":"ann","submit":true}`, pageRef(t, page, "Email"))); err == nil || !strings.Contains(err.Error(), "It sends data") {
		t.Fatalf("a blocked step: %v", err)
	}
	if len(e.sent) != 0 {
		t.Fatal("the form was sent")
	}
	if row := e.lastRow(t); !strings.HasPrefix(row.Detail, agentproto.SiteName(e.shop)+"\n") || !strings.Contains(row.Detail, "ann") {
		t.Fatalf("the row names no website or text: %+v", row)
	}
	list := e.svc.BotScreens(e.bot.ID).Screens
	if len(list) != 1 || list[0].Title != "Login" || list[0].SessionID != e.bot.ChatSessionID {
		t.Fatalf("screens = %+v", list)
	}
}

// The user signs in themselves in the bot's browser. The bot never sees the
// password, and goes on where it is signed in.
func TestUserSignsInForTheBot(t *testing.T) {
	e := newBrowserEnv(t)
	end := e.begin(t, "Check my orders")
	e.must(t, "browser", `{"action":"open","address":%q}`, e.shop+"/login")
	e.must(t, "hand_over", `{"reason":"Sign in to Shop"}`)
	end()
	ctx, sid := t.Context(), e.bot.ChatSessionID
	if err := e.svc.TakeBotScreen(ctx, agentproto.BotScreenTakeInput{SessionID: sid, User: true}); err != nil {
		t.Fatal(err)
	}
	do := func(events ...agentproto.BotScreenEvent) {
		t.Helper()
		if _, err := e.svc.UseBotScreen(ctx, agentproto.BotScreenInput{SessionID: sid, Events: events}); err != nil {
			t.Fatal(err)
		}
	}
	key := func(k string) agentproto.BotScreenEvent { return agentproto.BotScreenEvent{Do: "key", Text: k} }
	do(key("Tab"), agentproto.BotScreenEvent{Do: "text", Text: "ann"}, key("Tab"), agentproto.BotScreenEvent{Do: "text", Text: "hunter22"})

	// Given back too early, the page still does not tell the bot the password.
	before := len(e.driver.allPrompts())
	if err := e.svc.TakeBotScreen(ctx, agentproto.BotScreenTakeInput{SessionID: sid}); err != nil {
		t.Fatal(err)
	}
	e.waitPrompts(t, before+1)
	e.settled(t)
	end = e.begin(t, "Go on")
	defer end()
	page := e.must(t, "browser", `{"action":"look"}`)
	if !strings.Contains(page, "ann") || strings.Contains(page, "hunter22") {
		t.Fatalf("the bot reads:\n%s", page)
	}
	mustContain(t, "the page", e.must(t, "browser", `{"action":"click","ref":%q}`, pageRef(t, page, "Sign in")), "Welcome ann")
	if got := <-e.sent; got != "pw=hunter22&user=ann" {
		t.Fatalf("the shop got %s", got)
	}
	for _, r := range e.reviews() {
		if strings.Contains(r, "hunter22") {
			t.Fatal("the reviewer reads the password")
		}
	}
}

// A page behind a sign-in is watched in the bot's browser, without a model
// until it changes.
func TestWatchReadsWhereTheBotIsSignedIn(t *testing.T) {
	e := newBrowserEnv(t)
	var order atomic.Value
	order.Store("arrives Friday")
	mux := http.NewServeMux()
	mux.HandleFunc("/in", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "who", Value: "ann", Path: "/"})
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
	})
	mux.HandleFunc("/orders", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if _, err := r.Cookie("who"); err != nil {
			fmt.Fprint(w, `<h1>Sign in</h1>`)
			return
		}
		fmt.Fprintf(w, `<h1>Orders</h1><p id="o"></p><script>o.textContent=%q</script>`, "Lamp "+order.Load().(string))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	end := e.begin(t, "Watch my order")
	e.must(t, "browser", `{"action":"open","address":%q}`, srv.URL+"/in")
	end()
	r := e.addRoutine(t, "Order", agentproto.BotTrigger{Type: agentproto.BotTriggerWatch, URL: srv.URL + "/orders", InBrowser: true})
	n := len(e.driver.allPrompts())
	order.Store("has arrived")
	e.later(15 * time.Minute)
	e.waitRuns(t, r.ID, 1)
	e.waitPrompts(t, n+1)
	mustContain(t, "the prompt", e.driver.lastPrompt(), "New:\n    Lamp has arrived", "Gone:\n    Lamp arrives Friday")
}

func TestHandOverAndBack(t *testing.T) {
	e := newBrowserEnv(t)
	end := e.begin(t, "Sign in")
	if _, err := e.use(t, "hand_over", `{"reason":"Confirm it on your phone"}`); err == nil {
		t.Fatal("there is nothing to take over yet")
	}
	page := e.must(t, "browser", `{"action":"open","address":%q}`, e.shop+"/login")
	e.must(t, "hand_over", `{"reason":"Confirm it on your phone"}`)
	end()
	ctx, sid := t.Context(), e.bot.ChatSessionID
	if list := e.svc.BotScreens(e.bot.ID).Screens; len(list) != 1 || list[0].Ask == "" {
		t.Fatalf("the screen should say what the bot asks: %+v", list)
	}
	if err := e.svc.TakeBotScreen(ctx, agentproto.BotScreenTakeInput{SessionID: sid, User: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.use(t, "browser", fmt.Sprintf(`{"action":"click","ref":%q}`, pageRef(t, page, "Sign in"))); err == nil || !strings.Contains(err.Error(), "taken over") {
		t.Fatalf("while the user has it: %v", err)
	}
	if _, err := e.svc.UseBotScreen(ctx, agentproto.BotScreenInput{SessionID: sid, Events: []agentproto.BotScreenEvent{{Do: "open", Text: e.shop}}}); err != nil {
		t.Fatal(err)
	}
	var frame agentproto.BotScreenFrame
	botWait(t, "a picture", func() bool {
		f, err := e.svc.BotScreenFrame(ctx, agentproto.BotScreenFrameInput{SessionID: sid, WaitMs: 500})
		frame = f
		return err == nil && len(f.JPEG) > 0 && f.Screen.Title == "Shop"
	})
	if !frame.Screen.User || frame.Width != botbrowser.ScreenWidth {
		t.Fatalf("frame = %+v", frame.Screen)
	}
	before := len(e.driver.allPrompts())
	if err := e.svc.TakeBotScreen(ctx, agentproto.BotScreenTakeInput{SessionID: sid}); err != nil {
		t.Fatal(err)
	}
	e.waitPrompts(t, before+1)
	mustContain(t, "the prompt", e.driver.lastPrompt(), "I am done in your browser")
	if evs := e.events(agentproto.BotEventHandover); len(evs) != 2 || evs[1].Bot.Handover.State != agentproto.BotAskDone {
		t.Fatalf("events = %+v", evs)
	}
	e.settled(t)
}

// "Not now" closes the card. The bot waits for a message and keeps its page.
func TestUserDeclinesTheHandOver(t *testing.T) {
	e := newBrowserEnv(t)
	sid := e.bot.ChatSessionID
	end := e.begin(t, "Sign in")
	e.must(t, "browser", `{"action":"open","address":%q}`, e.shop+"/login")
	e.must(t, "hand_over", `{"reason":"Sign in"}`)
	end()
	e.settled(t)
	if v := e.view(t, e.bot.ID); v.State != agentproto.BotStateNeedsYou || v.AttentionCount != 0 {
		t.Fatalf("an open card waits for the user, also once the chat is read: %q, attention %d", v.State, v.AttentionCount)
	}
	before := len(e.driver.allPrompts())
	if err := e.svc.TakeBotScreen(t.Context(), agentproto.BotScreenTakeInput{SessionID: sid, Decline: true}); err != nil {
		t.Fatal(err)
	}
	if v := e.view(t, e.bot.ID); v.State != agentproto.BotStateQuiet {
		t.Fatalf("after Not now the bot is %q", v.State)
	}
	if evs := e.events(agentproto.BotEventHandover); len(evs) != 2 || evs[1].Bot.Handover.State != agentproto.BotAskClosed {
		t.Fatalf("events = %+v", evs)
	}
	if list := e.svc.BotScreens(e.bot.ID).Screens; len(list) != 1 || list[0].Ask != "" || list[0].User {
		t.Fatalf("screens = %+v", list)
	}
	e.settled(t)
	if n := len(e.driver.allPrompts()); n != before {
		t.Fatalf("the bot went on by itself, %d new prompts", n-before)
	}
}

// A card stays when the user writes about something else, and the bot no
// longer waits for it.
func TestUserWritesInsteadOfTakingOver(t *testing.T) {
	e := newBrowserEnv(t)
	end := e.begin(t, "Sign in")
	e.must(t, "browser", `{"action":"open","address":%q}`, e.shop+"/login")
	e.must(t, "hand_over", `{"reason":"Sign in"}`)
	end()
	e.settled(t)
	e.later(time.Minute)
	e.begin(t, "Leave it. What time is it?")()
	e.settled(t)
	if v := e.view(t, e.bot.ID); v.State != agentproto.BotStateQuiet {
		t.Fatalf("the bot is %q", v.State)
	}
	if list := e.svc.BotScreens(e.bot.ID).Screens; len(list) != 1 || list[0].Ask == "" {
		t.Fatalf("the card should still work: %+v", list)
	}
}

// The user ends the bot's work in the browser itself: the bot stops, and the
// card that waited for them is closed without a new turn.
func TestUserEndsTheWork(t *testing.T) {
	e := newBrowserEnv(t)
	sid := e.bot.ChatSessionID
	end := e.begin(t, "Sign in")
	e.must(t, "browser", `{"action":"open","address":%q}`, e.shop+"/login")
	e.must(t, "hand_over", `{"reason":"Sign in"}`)
	before := len(e.driver.allPrompts())
	e.svc.botScreenEnded(sid)
	botWait(t, "the turn to be stopped", func() bool {
		e.driver.mu.Lock()
		defer e.driver.mu.Unlock()
		return e.driver.stops == 1
	})
	end()
	e.settled(t)
	if evs := e.events(agentproto.BotEventHandover); len(evs) != 2 || evs[1].Bot.Handover.State != agentproto.BotAskClosed {
		t.Fatalf("events = %+v", evs)
	}
	e.noPrompts(t, before, "the user ended it")
}

func TestHarmlessSteps(t *testing.T) {
	for _, tc := range []struct {
		name string
		e    botbrowser.Element
		want bool
	}{
		{"a link", botbrowser.Element{Role: "link", Name: "About us", Link: "https://a.example/about"}, true},
		{"a link that ends something", botbrowser.Element{Role: "link", Name: "Unsubscribe", Link: "https://a.example/u"}, false},
		{"a link that carries data", botbrowser.Element{Role: "link", Name: "Next", Link: "https://a.example/?d=" + strings.Repeat("x", 500)}, false},
		{"a link that runs code", botbrowser.Element{Role: "link", Name: "Go", Link: "javascript:pay()"}, false},
		{"a tab", botbrowser.Element{Role: "tab", Name: "Reviews"}, true},
		{"a menu", botbrowser.Element{Role: "button", Name: "Account", Opens: true}, true},
		{"a cookie notice", botbrowser.Element{Role: "button", Name: " Accept  all "}, true},
		{"a search", botbrowser.Element{Role: "button", Name: "Go", Submits: true, Search: true}, true},
		{"a form", botbrowser.Element{Role: "button", Name: "Close", Submits: true}, false},
		{"a button", botbrowser.Element{Role: "button", Name: "Publish"}, false},
		{"a switch", botbrowser.Element{Role: "switch", Name: "Public"}, false},
		{"something without a name", botbrowser.Element{Role: "div"}, false},
	} {
		if got := harmlessClick(tc.e); got != tc.want {
			t.Errorf("%s: harmless = %v", tc.name, got)
		}
	}
	field := botbrowser.Element{Role: "textbox", Field: true}
	for key, want := range map[string]bool{"a": true, "Backspace": true, "Enter": false, "Mod+Enter": false, "Shift+Enter": false} {
		if got := harmlessKey(key, field); got != want {
			t.Errorf("%s: harmless = %v", key, got)
		}
	}
	if harmlessKey("e", botbrowser.Element{Role: "button"}) || !harmlessKey("Enter", botbrowser.Element{Field: true, Search: true}) {
		t.Error("a shortcut runs unseen, or a search is held up")
	}
}
