//go:build !ios && !android

package botbrowser

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// These tests drive a real browser. Name one with KONG_TEST_BROWSER, such as
// the Chrome for Testing that Kong installs.
func realBrowser(t *testing.T) (*Browser, Options) {
	t.Helper()
	exe := os.Getenv("KONG_TEST_BROWSER")
	if exe == "" {
		t.Skip("KONG_TEST_BROWSER is not set")
	}
	opts := Options{ProfileDir: filepath.Join(t.TempDir(), "profile"), FilesDir: filepath.Join(t.TempDir(), "files"), Exe: exe}
	b := New(opts)
	t.Cleanup(b.Close)
	return b, opts
}

// onBoth runs a test in a browser Kong starts and in Keel: a stand-in, and the
// real one when KONG_TEST_KEEL names its bridge file.
func onBoth(t *testing.T, run func(t *testing.T, b *Browser, opts Options)) {
	t.Helper()
	t.Run("chrome", func(t *testing.T) {
		b, opts := realBrowser(t)
		run(t, b, opts)
	})
	t.Run("keel", func(t *testing.T) {
		b, opts, _ := keelBrowser(t)
		run(t, b, opts)
	})
	t.Run("real keel", func(t *testing.T) {
		b, opts := realKeel(t)
		run(t, b, opts)
	})
}

const shopPage = `<!doctype html><title>Shop</title>
<header><nav aria-label="Main"><a href="/about">About</a> <a href="/second" target="_blank">New window</a></nav></header>
<main><h1>Welcome</h1><p>Plain <b>bold</b> text.</p>
<form action="/search"><label>Search <input name="q"></label><button>Go</button></form>
<label>Size <select id="size"><option>Small</option><option>Large</option></select></label>
<label><input type="checkbox" id="ok"> I agree</label>
<label>Day <input type="date" id="day"></label>
<button id="more" onclick="document.getElementById('out').textContent='More is here'">More</button>
<div id="card" style="cursor:pointer" onclick="document.getElementById('out').textContent='Card opened'">Blue shirt $20</div>
<button id="ask" onclick="document.getElementById('out').textContent=confirm('Delete it?')?'Deleted':'Kept'">Delete</button>
<button id="covered">Covered</button>
<div id="lid" aria-label="Cookies" style="position:absolute;width:75px;height:60px;overflow:hidden;background:#eee">We use cookies</div>
<a href="/file.csv" download>Report</a>
<input type="file" id="up" aria-label="Photo"><button id="pick" onclick="document.getElementById('up2').click()">Choose photo</button><input type="file" id="up2" hidden>
<p id="out" role="status"></p>
<iframe title="Same" src="/frame" width="400" height="90"></iframe>
<iframe title="Other" src="%s/frame" width="400" height="90"></iframe>
<div style="height:3000px"></div><button id="low" onclick="document.getElementById('out').textContent='Low pressed'">Low</button>
</main>
<script>
const lid=document.getElementById('lid'), c=document.getElementById('covered').getBoundingClientRect();
lid.style.left=(c.left+scrollX-5)+'px'; lid.style.top=(c.top+scrollY-5)+'px';
for (const id of ['up','up2']) document.getElementById(id).onchange=e=>{document.getElementById('out').textContent='Got '+e.target.files[0].name};
</script>`

func testSite(t *testing.T) (site, other string) {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	site = srv.URL
	other = strings.Replace(site, "127.0.0.1", "localhost", 1)
	page := func(path, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, strings.ReplaceAll(body, "%s", other))
		})
	}
	page("/", shopPage)
	page("/about", `<title>About</title><h1>About us</h1>`)
	page("/second", `<title>Second</title><h1>Second window</h1>`)
	page("/frame", `<title>Inner</title><button onclick="this.textContent='Pressed'">Inner button</button><input aria-label="Inner field">`)
	page("/login", `<title>Login</title><form action="/in"><label>Email <input name="email"></label><label>Password <input type="password" name="pw" id="pw"></label><button type="button" onclick="pw.type='text'">Show</button><button>Sign in</button></form>`)
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<title>Results</title><h1>Results for %s</h1>", r.URL.Query().Get("q"))
	})
	mux.HandleFunc("/file.csv", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="report.csv"`)
		fmt.Fprint(w, "a,b\n")
	})
	mux.HandleFunc("/doc.pdf", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.4\n%%EOF\n"))
	})
	mux.HandleFunc("/cookie", func(w http.ResponseWriter, r *http.Request) {
		// Websites of one computer share cookies whatever their port is.
		_, name, _ := strings.Cut(r.Host, ":")
		c, err := r.Cookie("who" + name)
		http.SetCookie(w, &http.Cookie{Name: "who" + name, Value: "me"})
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<title>Cookie</title><h1>Known: %v</h1>", err == nil && c.Value == "me")
	})
	return site, other
}

func refOf(t *testing.T, page, text string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^.*` + regexp.QuoteMeta(text) + `.*?\[ref=(e\d+)\]`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no ref for %q in:\n%s", text, page)
	}
	return m[1]
}

func has(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Fatalf("%q is missing in:\n%s", w, text)
		}
	}
}

func TestBotUsesAPage(t *testing.T) { onBoth(t, testBotUsesAPage) }

func testBotUsesAPage(t *testing.T, b *Browser, opts Options) {
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	s := b.Screen("chat")
	must := func(r Result, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, r.Text)
		}
		return r.Text
	}
	page := must(s.Open(ctx, site, false))
	t.Log(page)
	has(t, page, `Page: "Shop"`, `heading "Welcome" [level=1]`, "Plain bold text.", `link "About"`, `clickable "Blue shirt $20"`, `frame "Same"`, `frame "Other"`)
	if strings.Count(page, `button "Inner button"`) != 2 {
		t.Fatalf("both frames should be read:\n%s", page)
	}

	got := must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, page, `button "More"`)}))
	has(t, got, "Changed on the page:", "More is here")
	if strings.Contains(got, "Welcome") {
		t.Fatalf("only what changed should come back:\n%s", got)
	}
	has(t, must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, page, "Blue shirt")})), "Card opened")
	has(t, must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, page, `button "Low"`)})), "Low pressed")
	has(t, must(s.Do(ctx, Step{Do: "select", Ref: refOf(t, page, "Size"), Pick: []string{"Large"}})), "Large")
	has(t, must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, page, "I agree")})), "[checked]")
	has(t, must(s.Do(ctx, Step{Do: "type", Ref: refOf(t, page, "Day"), Text: "2026-12-31"})), "2026")
	if _, err := s.Do(ctx, Step{Do: "click", Ref: refOf(t, page, `"Covered"`)}); err == nil || !strings.Contains(err.Error(), "Cookies") {
		t.Fatalf("a covered button should not be pressed: %v", err)
	}

	x, y := 40.0, 40.0
	if e, err := s.Element(ctx, Target{Ref: refOf(t, page, `button "Go"`)}); err != nil || !e.Search || !e.Submits || e.Role != "button" || e.Name != "Go" {
		t.Fatalf("search button: %+v %v", e, err)
	}
	if e, err := s.Element(ctx, Target{X: &x, Y: &y}); err != nil || e.Page == "" {
		t.Fatalf("element at a place: %+v %v", e, err)
	}

	// Frames of the same and of another website.
	frames := page[strings.Index(page, `frame "Same"`):]
	other := frames[strings.Index(frames, `frame "Other"`):]
	has(t, must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, frames, "Inner button")})), "Pressed")
	has(t, must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, other, "Inner button")})), "Pressed")
	has(t, must(s.Do(ctx, Step{Do: "type", Ref: refOf(t, other, "Inner field"), Text: "Hi there"})), `"Hi there"`)

	// Questions of the page.
	has(t, must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, page, `button "Delete"`)})), "The page asks", "Delete it?")
	if _, err := s.Look(ctx, Look{}); err == nil {
		t.Fatal("the question should be answered first")
	}
	has(t, must(s.Do(ctx, Step{Do: "dialog", Yes: true})), "Deleted")

	// Files.
	photo := filepath.Join(t.TempDir(), "me.png")
	if err := os.WriteFile(photo, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	has(t, must(s.Do(ctx, Step{Do: "upload", Ref: refOf(t, page, "Choose photo"), Files: []string{photo}})), "Got me.png")
	has(t, must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, page, "Report")})), "report.csv")
	file := filepath.Join(opts.FilesDir, "report.csv")
	for range 100 {
		if _, err := os.Stat(file); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "a,b\n" {
		t.Fatalf("download: %q %v", raw, err)
	}

	// Pictures, parts, search and links.
	r, err := s.Look(ctx, Look{Picture: true})
	if err != nil {
		t.Fatal(err)
	}
	if img, err := jpeg.Decode(bytes.NewReader(r.Picture)); err != nil || img.Bounds().Dx() != ScreenWidth || img.Bounds().Dy() != ScreenHeight {
		t.Fatalf("picture: %v", err)
	}
	got = must(s.Look(ctx, Look{Find: "agree"}))
	has(t, got, "I agree")
	if strings.Contains(got, "Blue shirt") {
		t.Fatalf("find should leave the rest out:\n%s", got)
	}
	has(t, must(s.Look(ctx, Look{Links: true})), "-> "+site+"/about")

	// Copying goes through a clipboard of the browser's own.
	must(s.Do(ctx, Step{Do: "type", Ref: refOf(t, page, "Search"), Text: "copied"}))
	must(s.Do(ctx, Step{Do: "key", Key: "Mod+A"}))
	must(s.Do(ctx, Step{Do: "key", Key: "Mod+C"}))
	has(t, must(s.Do(ctx, Step{Do: "key", Ref: refOf(t, other, "Inner field"), Key: "Mod+V"})), "copied")

	// Typing, sending and going back.
	page = must(s.Do(ctx, Step{Do: "type", Ref: refOf(t, page, "Search"), Text: "Red Shoes", Submit: true}))
	has(t, page, "Results for Red Shoes", "/search?q=Red+Shoes")
	// The browser counts elements anew on each page, so an old ref could
	// otherwise mean something else here.
	if _, err := s.Do(ctx, Step{Do: "click", Ref: "e4"}); err != errStale {
		t.Fatalf("a ref of the page before must not work: %v", err)
	}
	page = must(s.Do(ctx, Step{Do: "back"}))
	has(t, page, "Welcome")

	// A window the page opens is a tab in front.
	page = must(s.Do(ctx, Step{Do: "click", Ref: refOf(t, page, "New window")}))
	has(t, page, "Second window", "The page opened a new tab", "2. ")
	has(t, must(s.Do(ctx, Step{Do: "close"})), "Welcome")

	has(t, must(s.Read(ctx, 0)), "Plain bold text.")
	if _, err := s.Open(ctx, "file:///etc/hosts", false); err == nil {
		t.Fatal("files of the computer must not open")
	}
}

// What is in a password field never reaches the bot, whoever typed it.
func TestPasswordsStayHidden(t *testing.T) { onBoth(t, testPasswordsStayHidden) }

func testPasswordsStayHidden(t *testing.T, b *Browser, _ Options) {
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := b.Screen("chat")
	r, err := s.Open(ctx, site+"/login", false)
	if err != nil {
		t.Fatal(err)
	}
	typed, err := s.Do(ctx, Step{Do: "type", Ref: refOf(t, r.Text, "Password"), Text: "hunter2"})
	if err != nil {
		t.Fatal(err)
	}
	if e, err := s.Element(ctx, Target{}); err != nil || !e.Field || e.Type != "password" || e.Search {
		t.Fatalf("the password field has the keyboard: %+v %v", e, err)
	}
	e, err := s.Element(ctx, Target{Ref: refOf(t, r.Text, "Sign in")})
	if err != nil || !e.Submits || e.Sends != site+"/in" || e.Site != site || strings.Contains(e.Form, "hunter2") || !strings.Contains(e.Form, "Password: (hidden)") {
		t.Fatalf("element: %+v %v", e, err)
	}
	look, err := s.Look(ctx, Look{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(typed.Text+look.Text, "hunter2") {
		t.Fatalf("a password shows:\n%s\n%s", typed.Text, look.Text)
	}
	has(t, look.Text, "(filled in, hidden)")
}

func TestUserTakesOverAndWatches(t *testing.T) { onBoth(t, testUserTakesOverAndWatches) }

func testUserTakesOverAndWatches(t *testing.T, b *Browser, _ Options) {
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := b.Screen("chat")
	if _, err := s.Open(ctx, site+"/login", false); err != nil {
		t.Fatal(err)
	}
	raw, seq, err := s.Frame(ctx, 0, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	if err := s.User(ctx, Input{Do: "text", Text: "x"}); err == nil {
		t.Fatal("the user has not taken over yet")
	}
	if err := s.Take(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Look(ctx, Look{}); err != ErrUserHasIt {
		t.Fatalf("the bot should wait: %v", err)
	}
	s.mu.Lock()
	tab := s.active
	s.mu.Unlock()
	var at struct{ X, Y float64 }
	if err := tab.eval(ctx, `(() => { const r = document.querySelector('input').getBoundingClientRect(); return {x: r.x + 9, y: r.y + 9} })()`, &at); err != nil {
		t.Fatal(err)
	}
	for _, in := range []Input{{Do: "down", X: at.X, Y: at.Y}, {Do: "up", X: at.X, Y: at.Y}, {Do: "text", Text: "me"}, {Do: "key", Text: "@"}, {Do: "key", Text: "Backspace"}, {Do: "key", Text: "3"}} {
		if err := s.User(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, next, err := s.Frame(ctx, seq, 5*time.Second); err != nil || next <= seq {
		t.Fatalf("the picture should move on: %d after %d, %v", next, seq, err)
	}
	if err := s.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	r, err := s.Look(ctx, Look{})
	if err != nil {
		t.Fatal(err)
	}
	has(t, r.Text, `"me3"`)

	// Watchers see where the bot clicks, even when the page stays as it is.
	if s.Pointer().On {
		t.Fatal("the bot pointed at nothing yet")
	}
	_, seq, err = s.Frame(ctx, 0, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	x, y := 900.0, 700.0
	if _, err := s.Do(ctx, Step{Do: "click", X: &x, Y: &y}); err != nil {
		t.Fatal(err)
	}
	if p := s.Pointer(); p != (Pointer{X: x, Y: y, Clicks: 1, On: true}) {
		t.Fatalf("pointer: %+v", p)
	}
}

func TestSignInsOutliveTheBrowser(t *testing.T) {
	b, opts := realBrowser(t)
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := b.Screen("chat")
	r, err := s.Open(ctx, site+"/cookie", false)
	if err != nil {
		t.Fatal(err)
	}
	has(t, r.Text, "Known: false")
	b.Stop()
	// The screen opens its page again when the bot comes back.
	if r, err = s.Look(ctx, Look{}); err != nil {
		t.Fatal(err)
	}
	has(t, r.Text, "Known: true")
	if r, err = b.Screen("other").Open(ctx, site+"/cookie", false); err != nil {
		t.Fatal(err)
	}
	has(t, r.Text, "Known: true")
	if _, err := s.Open(ctx, site+"/doc.pdf", false); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if _, err := os.Stat(filepath.Join(opts.FilesDir, "doc.pdf")); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(opts.FilesDir, "doc.pdf")); err != nil {
		t.Fatal("a PDF file should be downloaded")
	}
	if err := b.Reset(); err != nil {
		t.Fatal(err)
	}
	if r, err = b.Screen("chat").Open(ctx, site+"/cookie", false); err != nil {
		t.Fatal(err)
	}
	has(t, r.Text, "Known: false")
}
