//go:build !ios && !android

package botbrowser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A glance reads a page with the bots' sign-ins, shows nowhere, and leaves no
// browser running that nobody else uses.
func TestGlance(t *testing.T) { onBoth(t, testGlance) }

func testGlance(t *testing.T, b *Browser, _ Options) {
	site, _ := testSite(t)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "down", http.StatusBadGateway) }))
	defer down.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	glance := func(want string) {
		t.Helper()
		text, err := b.Glance(ctx, site+"/cookie")
		if err != nil || text != want {
			t.Fatalf("glance = %q, %v; want %q", text, err, want)
		}
	}
	glance("Known: false")
	if b.Status().Running {
		t.Fatal("the browser still runs after a glance")
	}
	glance("Known: true")
	if _, err := b.Glance(ctx, down.URL); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("a page that fails: %v", err)
	}

	// A bot that uses the browser keeps it, and sees nothing of the glance.
	s := b.Screen("chat")
	if _, err := s.Open(ctx, site+"/about", false); err != nil {
		t.Fatal(err)
	}
	glance("Known: true")
	if st := s.State(); !b.Status().Running || len(st.Tabs) != 1 || st.Title != "About" || len(b.ScreenIDs()) != 1 {
		t.Fatalf("after a glance the bot has %+v of %v", st, b.ScreenIDs())
	}
}
