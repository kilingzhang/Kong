//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// keelBrowser is a browser that works in a Keel that is open.
func keelBrowser(t *testing.T) (*Browser, Options, *fakeKeel) {
	t.Helper()
	k := startFakeKeel(t)
	if err := k.keel.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	opts := Options{ProfileDir: filepath.Join(t.TempDir(), "profile"), FilesDir: filepath.Join(t.TempDir(), "files"), Keel: k.keel, Name: func(string) string { return "Ada" }}
	b := New(opts)
	t.Cleanup(func() {
		b.Close()
		if len(k.moved) > 0 {
			t.Errorf("tabs were left to the user: %v", k.moved)
		}
	})
	return b, opts, k
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("waited in vain until " + what)
}

// Each chat has a Space of its own in the user's browser, and leaves none.
func TestKeelSpaces(t *testing.T) {
	b, _, k := keelBrowser(t)
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	k.answer("createTaskSpace", map[string]any{"name": "Ada"}) // another agent's
	for _, id := range []string{"one", "two"} {
		if _, err := b.Screen(id).Open(ctx, site+"/about", false); err != nil {
			t.Fatal(err)
		}
	}
	if got := k.names(); !slices.Equal(got, []string{"Ada", "Ada 2", "Ada 3"}) {
		t.Fatalf("Spaces: %v", got)
	}
	if st := b.Status(); st.Name != "Keel" || !st.Shared || !st.Running {
		t.Fatalf("status: %+v", st)
	}
	if err := b.Reset(); err == nil {
		t.Fatal("the user's own browser must not be reset")
	}
	b.Screen("one").CloseAll()
	if got := k.names(); !slices.Equal(got, []string{"Ada", "Ada 3"}) {
		t.Fatalf("after a chat ended: %v", got)
	}
	b.Stop()
	if got := k.names(); !slices.Equal(got, []string{"Ada"}) {
		t.Fatalf("after Kong was done: %v", got)
	}
	// The other chat goes on where it was.
	r, err := b.Screen("two").Look(ctx, Look{})
	if err != nil {
		t.Fatal(err)
	}
	has(t, r.Text, "About us")
}

// The user takes a Space over in Keel itself, and gives it back there or in Kong.
func TestUserTakesOverInKeel(t *testing.T) {
	b, _, k := keelBrowser(t)
	returned := make(chan string, 4)
	b.opts.Returned = func(id string) { returned <- id }
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := b.Screen("chat")
	if _, err := s.Open(ctx, site+"/about", false); err != nil {
		t.Fatal(err)
	}
	k.own(1, "agentDelegatedToUser")
	if _, err := s.Look(ctx, Look{}); !errors.Is(err, ErrUserHasIt) {
		t.Fatalf("the bot should wait: %v", err)
	}
	if st := s.State(); !st.User || !st.Away {
		t.Fatalf("state: %+v", st)
	}
	k.own(1, "agent")
	eventually(t, "the bot hears that the user is done", func() bool { return !s.State().User })
	if id := <-returned; id != "chat" {
		t.Fatalf("returned %q", id)
	}
	if _, err := s.Look(ctx, Look{}); err != nil {
		t.Fatal(err)
	}

	k.own(1, "agentDelegatedToUser")
	eventually(t, "Kong notices by itself", func() bool { return s.State().Away })
	if err := s.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	if st := s.State(); st.User || st.Away {
		t.Fatalf("after it was taken back: %+v", st)
	}
	if _, err := s.Look(ctx, Look{}); err != nil {
		t.Fatal(err)
	}

	// What the user took over stays theirs when Kong is done.
	k.own(1, "agentDelegatedToUser")
	eventually(t, "the user has it", func() bool { return s.State().Away })
	b.Stop()
	if got := k.names(); !slices.Equal(got, []string{"Ada"}) {
		t.Fatalf("Spaces: %v", got)
	}
}

// Closing a Space in Keel means stop, so the bot hears of it and does not
// open another one by itself.
func TestUserEndsTheWorkInKeel(t *testing.T) {
	b, _, k := keelBrowser(t)
	ended := make(chan string, 4)
	b.opts.Ended = func(id string) { ended <- id }
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := b.Screen("chat")
	open := func() {
		t.Helper()
		if _, err := s.Open(ctx, site+"/about", false); err != nil {
			t.Fatal(err)
		}
	}
	heard := func(what string) {
		t.Helper()
		select {
		case id := <-ended:
			if id != "chat" {
				t.Fatalf("ended %q", id)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("Kong did not notice " + what)
		}
	}
	open()
	k.end(k.last())
	heard("by itself")
	if st := s.State(); len(st.Tabs) != 0 || st.User {
		t.Fatalf("state: %+v", st)
	}
	open() // the user wrote again

	k.own(k.last(), "agentDelegatedToUser")
	eventually(t, "the user has it", func() bool { return s.State().Away })
	k.end(k.last())
	heard("after a take over")
	if st := s.State(); st.User || st.Away {
		t.Fatalf("state: %+v", st)
	}

	open()
	k.end(k.last())
	if _, err := s.Open(ctx, site+"/about", true); err == nil {
		t.Fatal("the bot went on in another Space")
	}
	heard("while the bot works")

	// What Kong closes itself is no word of the user.
	open()
	s.CloseAll()
	open()
	b.Stop()
	select {
	case <-ended:
		t.Fatal("the user ended nothing")
	case <-time.After(3 * time.Second):
	}
}

// A Kong that ended suddenly leaves Spaces, which the next one closes.
func TestKeelLeftovers(t *testing.T) {
	b, opts, k := keelBrowser(t)
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if _, err := b.Screen("chat").Open(ctx, site+"/about", false); err != nil {
		t.Fatal(err)
	}
	k.hangUp()
	eventually(t, "the link ends", func() bool { return !b.Status().Running })
	if got := k.names(); len(got) != 1 {
		t.Fatalf("Spaces: %v", got)
	}
	k.slow = true
	again := New(opts)
	defer again.Close()
	if _, err := again.Screen("new").Open(ctx, site+"/about", false); err != nil {
		t.Fatal(err)
	}
	if got := k.names(); !slices.Equal(got, []string{"Ada"}) {
		t.Fatalf("the old one should be gone: %v", got)
	}
}

// A closed Keel opens when a bot works, and not to glance at a page.
func TestKeelIsClosed(t *testing.T) {
	b, _, k := keelBrowser(t)
	site, _ := testSite(t)
	if err := os.Remove(k.keel.Bridge); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if _, err := b.Glance(ctx, site+"/about"); !errors.Is(err, errKeelClosed) {
		t.Fatalf("glance: %v", err)
	}
	if _, err := b.Screen("chat").Open(ctx, site+"/about", false); err != nil {
		t.Fatal(err)
	}
	if k.opened != 2 {
		t.Fatalf("Keel was opened %d times", k.opened)
	}
}

// PDF files are saved, though Keel shows them.
func TestKeelSavesPDFs(t *testing.T) {
	b, opts, _ := keelBrowser(t)
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if _, err := b.Screen("chat").Open(ctx, site+"/doc.pdf", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the file is there", func() bool {
		_, err := os.Stat(filepath.Join(opts.FilesDir, "doc.pdf"))
		return err == nil
	})
}

// A file Keel did not keep for the bot is where the user's own go, and the bot
// hears so.
func TestKeelSavesElsewhere(t *testing.T) {
	b, _, k := keelBrowser(t)
	k.deaf = true
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := b.Screen("chat")
	r, err := s.Open(ctx, site, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Do(ctx, Step{Do: "click", Ref: refOf(t, r.Text, "Report")}); err != nil {
		t.Fatal(err)
	}
	var notes string
	eventually(t, "the bot hears where the file is", func() bool {
		notes += strings.Join(s.takeNotes(), "\n")
		return strings.Contains(notes, `"report.csv" was saved in the user's Downloads folder.`)
	})
}

// realKeel works in the Keel whose bridge file KONG_TEST_KEEL names. Use one
// in a virtual machine, never the one somebody works in.
func realKeel(t *testing.T) (*Browser, Options) {
	t.Helper()
	bridge := os.Getenv("KONG_TEST_KEEL")
	if bridge == "" {
		t.Skip("KONG_TEST_KEEL is not set")
	}
	opts := Options{
		ProfileDir: filepath.Join(t.TempDir(), "profile"), FilesDir: filepath.Join(t.TempDir(), "files"), Name: func(string) string { return "Ada" },
		Keel: &Keel{Bridge: bridge, Installed: func() bool { return true }, Open: func(context.Context) error { return errKeelClosed }},
	}
	b := New(opts)
	t.Cleanup(b.Close)
	return b, opts
}

// The real Keel: the user takes a Space and gives it back, a page at rest
// goes back to its own size, and nothing stays behind.
func TestRealKeel(t *testing.T) {
	b, opts := realKeel(t)
	site, _ := testSite(t)
	returned := make(chan string, 4)
	b.opts.Returned = func(id string) { returned <- id }
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	s := b.Screen("chat")
	if _, err := s.Open(ctx, site+"/doc.pdf", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the PDF is saved", func() bool {
		_, err := os.Stat(filepath.Join(opts.FilesDir, "doc.pdf"))
		return err == nil
	})
	if _, err := s.Open(ctx, site+"/about", false); err != nil {
		t.Fatal(err)
	}
	k := b.run.link.(*keelLink)
	sp := k.spaces[s]
	at := map[string]any{"spaceId": sp.id}
	width := func() (w int) {
		pg := k.pagesOf(sp)[0]
		var got struct {
			Result struct{ Value int } `json:"result"`
		}
		if err := k.cdp(pg, "", "Runtime.evaluate", map[string]any{"expression": "innerWidth", "returnByValue": true})(ctx, &got); err != nil {
			t.Fatal(err)
		}
		return got.Result.Value
	}
	if w := width(); w != ScreenWidth {
		t.Fatalf("the page is %d wide", w)
	}
	k.undress(ctx, k.pagesOf(sp)[0])
	t.Logf("at rest the page is %d wide", width())
	if r, err := s.Look(ctx, Look{}); err != nil || width() != ScreenWidth {
		t.Fatalf("used again: %v, %d wide\n%s", err, width(), r.Text)
	}
	for range 2 {
		if err := k.c.call(ctx, "handOffTaskSpace", at, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Look(ctx, Look{}); !errors.Is(err, ErrUserHasIt) {
			t.Fatalf("the bot should wait: %v", err)
		}
		if !s.State().Away {
			t.Fatal("Kong does not see that the user has it")
		}
		if err := k.c.call(ctx, "takeOverTaskSpace", at, nil); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the bot goes on", func() bool { return !s.State().User })
		<-returned
		if r, err := s.Look(ctx, Look{}); err != nil {
			t.Fatal(err)
		} else {
			has(t, r.Text, "About us")
		}
	}
	// A tab a page opens goes with the rest.
	r, err := s.Open(ctx, site, false)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = s.Do(ctx, Step{Do: "click", Ref: refOf(t, r.Text, "New window")}); err != nil {
		t.Fatal(err)
	}
	has(t, r.Text, "Second window")
	open, err := k.list(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b.Stop()
	c, _, err := opts.Keel.dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	after := &keelLink{c: newKeelConn(c, func(string, json.RawMessage) {})}
	defer after.kill()
	left, err := after.list(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(left, func(o keelOpen) bool { return o.ID == sp.id && o.Ownership != "inactive" }) || len(left) > len(open) {
		t.Fatalf("left behind: %+v", left)
	}
	for _, o := range left {
		if o.Ownership == "user" && slices.Contains(o.Titles, "Second") {
			t.Fatalf("the user has a tab of the bot: %+v", o)
		}
	}
}
