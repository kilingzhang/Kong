package browser

import (
	"image/png"
	"os"
	"path/filepath"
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
	return ui.NewTesterWith(func() {
		uc := ui.Current()
		p := kit.Colors(uc.Theme().Dark)
		c.RenderPanel(page, PanelOpts{
			Theme: uc.Theme(), Palette: p, SecondaryTone: p.Muted, TertiaryTone: p.Muted,
			PopoverBorder: p.Border, HeaderHairline: p.Border, SegmentTrackBg: p.SurfaceSubtle,
			Tx: tx, SurfaceID: "rp-remote", ServerID: "host:mac", AnchorBlockID: "blk-1",
		})
	}, 640, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: dark})
}

func saveRemoteRender(t *testing.T, tester *ui.Tester, name string) {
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
	saveRemoteRender(t, tester, "remote-tab-opening.png")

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
		saveRemoteRender(t, tester, name)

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
