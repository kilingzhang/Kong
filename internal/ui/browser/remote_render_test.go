package browser

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/remoteview"
	"kong/internal/ui/kit"
	"kong/locales"
)

// queuedRemotePages holds background results until the test runs them, so
// they land between frames as they would on the UI thread.
type queuedRemotePages struct {
	fakeRemotePages
	ui chan func()
}

func (q *queuedRemotePages) PostUIUpdate(fn func()) {
	select {
	case q.ui <- fn:
	default:
	}
}

// NewService stands in for the native video view the test window lacks, so
// pages get as far as dialing the other Mac.
func (q *queuedRemotePages) NewService() (remoteview.Service, error) {
	return &fakeRemoteService{}, nil
}

func newRenderedRemoteController() (*Controller, *fakeHost) {
	host := newFakeHost()
	host.hasActiveKongd = true
	host.blockServer["blk-1"] = "host:mac"
	host.remotePages = NewRemotePageManager(&queuedRemotePages{ui: make(chan func(), 64)})
	return New(host), host
}

func renderRemotePanel(c *Controller, page *PageSurface, dark bool) *ui.Tester {
	tx := locales.In("en")
	return ui.NewTesterWith(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		c.RenderPanel(uc, page, PanelOpts{
			Theme: uc.Theme(), Palette: p, SecondaryTone: p.Muted, TertiaryTone: p.Muted,
			PopoverBorder: p.Border, HeaderHairline: p.Border, SegmentTrackBg: p.SurfaceSubtle,
			Tx: tx, SurfaceID: "rp-remote", ServerID: "host:mac", AnchorBlockID: "blk-1",
		})
	}, 640, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: dark})
}

func saveRender(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteTabShowsWhereThePageRuns(t *testing.T) {
	c, host := newRenderedRemoteController()
	c.Open("blk-1", "", "https://claude.ai/new")
	page := host.openedBrowserPages[0].page
	tester := renderRemotePanel(c, page, false)
	tester.Frame()
	saveRender(t, tester, "remote-tab-opening.png")

	if _, ok := tester.AccessByRole(ui.RoleButton, "Back"); !ok {
		t.Fatalf("address bar missing; texts=%v", tester.Texts())
	}
	if !tester.HasText("Studio") {
		t.Fatalf("no chip naming the Mac; texts=%v", tester.Texts())
	}
	if !tester.HasText("Opening on Studio…") {
		t.Fatalf("no opening status; texts=%v", tester.Texts())
	}
	page.Remote.Close()
}

func TestRemoteTabFailureOffersRetryAndOpeningHere(t *testing.T) {
	for _, dark := range []bool{false, true} {
		c, host := newRenderedRemoteController()
		c.Open("blk-1", "", "https://claude.ai/new")
		page := host.openedBrowserPages[0].page
		page.Remote.phase, page.Remote.failure = RemoteFailed, RemoteFailNeedsPairing
		tester := renderRemotePanel(c, page, dark)
		tester.Frame()
		name := "remote-tab-failed-light.png"
		if dark {
			name = "remote-tab-failed-dark.png"
		}
		saveRender(t, tester, name)

		for _, want := range []string{"Can't show this page from Studio", "Try again", "Open on this device"} {
			if !tester.HasText(want) {
				t.Fatalf("missing %q; texts=%v", want, tester.Texts())
			}
		}
		if err := tester.Click("Open on this device"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if page.Remote != nil || !page.LocalOnly {
			t.Fatalf("Open on this device: remote=%v local=%v", page.Remote != nil, page.LocalOnly)
		}
		if tester.HasText("Studio") {
			t.Fatal("the chip still names the other Mac")
		}
	}
}

func TestHTMLFilesOfAnotherMacStreamFromIt(t *testing.T) {
	c, _ := newRenderedRemoteController()
	if c.UsesRemoteFilePage("fp-remote-1", "local") {
		t.Fatal("a local file would be streamed")
	}
	if !c.UsesRemoteFilePage("fp-remote-1", "host:mac") {
		t.Fatal("another Mac's HTML file would be drawn here")
	}
	path := "/Users/dev/site/index.html"
	tx := locales.In("en")
	tester := ui.NewTesterWith(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		ui.Column(uc).Fill().Children(func() {
			c.RenderRemoteFilePage(uc, p, tx, "fp-1", "fp-remote-1", "host:mac", path)
		})
	}, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tester.Frame()
	saveRender(t, tester, "remote-file-opening.png")

	fp := c.filePages["fp-remote-1"]
	if fp == nil || fp.page.Remote == nil || fp.page.Remote.State().URL != "file:///Users/dev/site/index.html" {
		t.Fatalf("file page = %+v", fp)
	}
	if !tester.HasText("Opening on Studio…") {
		t.Fatalf("texts=%v", tester.Texts())
	}

	path = "/Users/dev/site/about.html"
	first := fp.page.Remote
	tester.Frame()
	if next := c.filePages["fp-remote-1"]; next == nil || next.page.Remote == first || !strings.HasSuffix(next.page.Remote.State().URL, "/about.html") || !first.closed {
		t.Fatal("showing another file did not replace the streamed page")
	}

	c.filePages["fp-remote-1"].page.Remote.phase = RemoteFailed
	tester.Frame()
	if err := tester.Click("Open on this device"); err != nil {
		t.Fatal(err)
	}
	if c.UsesRemoteFilePage("fp-remote-1", "host:mac") {
		t.Fatal("the file went back to the other Mac after the user opened it here")
	}

	c.CloseRemoteFilePage("fp-remote-1")
	if len(c.filePages) != 0 {
		t.Fatal("closing the tab kept its page")
	}
}
