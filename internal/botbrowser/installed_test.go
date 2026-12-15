//go:build !ios && !android

package botbrowser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Where a browser is named for this system, each is looked for in its place.
func TestKnownBrowsers(t *testing.T) {
	names := map[string]bool{}
	for _, k := range known {
		if names[k.dir] || k.name == "" || k.mac == "" || !strings.HasSuffix(k.windows, ".exe") || len(k.linux) == 0 {
			t.Errorf("incomplete: %+v", k)
		}
		names[k.dir] = true
	}
}

// The name of the browser tells websites its real version, and not that it
// has no window.
func TestPlainAgent(t *testing.T) {
	got := plainAgent("HeadlessChrome/143.0.7499.40", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/142.0.0.0 Safari/537.36 HeadlessEdg/142.0.0.0")
	if want := "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/142.0.0.0"; got != want {
		t.Fatalf("agent = %s", got)
	}
}

// The browser people installed works for bots, with a profile of its own. Set
// KONG_TEST_INSTALLED in a virtual machine.
func TestInstalledBrowser(t *testing.T) {
	if os.Getenv("KONG_TEST_INSTALLED") == "" {
		t.Skip("KONG_TEST_INSTALLED is not set")
	}
	dir := t.TempDir()
	b := New(Options{ToolDir: filepath.Join(dir, "tools"), ProfileDir: filepath.Join(dir, "profile"), FilesDir: filepath.Join(dir, "files")})
	defer b.Close()
	site, _ := testSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for range 2 {
		r, err := b.Screen("chat").Open(ctx, site, false)
		if err != nil {
			t.Fatal(err)
		}
		has(t, r.Text, "Welcome")
		tab := b.Screen("chat").current()
		var agent string
		if err := tab.eval(ctx, "navigator.userAgent", &agent); err != nil || strings.Contains(agent, "Headless") {
			t.Fatalf("agent = %s, %v", agent, err)
		}
		t.Logf("%+v as %s", b.Status(), agent)
		b.Stop()
	}
}
