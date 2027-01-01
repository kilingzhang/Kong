package browser

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// pageColor stands for the page, so that a page that moves or shrinks shows.
var pageColor = s.RGB(255, 0, 0)

// livePageSurface is a native view with nothing of its own to draw.
type livePageSurface struct{}

func (livePageSurface) NativeView() uintptr { return 0 }

// renderPanelOverRed draws the panel of a streamed page, or just the page and
// its notices for one of this device, which a test window cannot load.
func renderPanelOverRed(c *Controller, page *PageSurface, dark bool) *ui.Tester {
	tx := locales.In("en")
	return ui.NewTesterWith(func() {
		uc := ui.Current()
		p := kit.Colors(uc.Theme().Dark)
		p.Canvas = pageColor
		opts := PanelOpts{
			Theme: uc.Theme(), Palette: p, SecondaryTone: p.Muted, TertiaryTone: p.Muted,
			PopoverBorder: p.Border, HeaderHairline: p.Border, SegmentTrackBg: p.SurfaceSubtle,
			Tx: tx, SurfaceID: "rp-page", ServerID: "host:mac", AnchorBlockID: "blk-1",
		}
		if page.Remote == nil {
			c.renderPanelPage(page, opts)
			return
		}
		c.RenderPanel(page, opts)
	}, 640, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: dark})
}

// changedArea is the smallest rectangle around every pixel that differs.
func changedArea(a, b *image.RGBA) image.Rectangle {
	var area image.Rectangle
	for y := a.Rect.Min.Y; y < a.Rect.Max.Y; y++ {
		for x := a.Rect.Min.X; x < a.Rect.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				area = area.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return area
}

// pageArea is where the page shows.
func pageArea(img *image.RGBA) image.Rectangle {
	var area image.Rectangle
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			if c := img.RGBAAt(x, y); c.R == 255 && c.G == 0 && c.B == 0 {
				area = area.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return area
}

func newLiveRemotePage(t *testing.T) (*Controller, *PageSurface) {
	t.Helper()
	c, host := newRenderedRemoteController()
	c.Open("blk-1", "", "https://claude.ai/new")
	page := host.openedBrowserPages[0].page
	rp := page.Remote
	rp.surface, rp.streamed, rp.phase, rp.gen = livePageSurface{}, true, RemoteStreaming, 1
	t.Cleanup(rp.Close)
	return c, page
}

// TestReconnectingLiesOverTheLivePage checks that a streamed page that lost
// its connection keeps its place and its size: a smaller view would even make
// the page on the other computer lay itself out again.
func TestReconnectingLiesOverTheLivePage(t *testing.T) {
	for _, dark := range []bool{false, true} {
		c, page := newLiveRemotePage(t)
		rp := page.Remote
		tt := renderPanelOverRed(c, page, dark)
		tt.Frame()
		tt.Frame()
		live := tt.Image()
		w, h := rp.viewW, rp.viewH
		if w == 0 || h == 0 {
			t.Fatal("the live page has no size")
		}

		rp.phase = RemoteConnecting
		tt.Frame()
		tt.Advance(time.Second)
		waiting := tt.Image()
		saveRemoteRender(t, tt, map[bool]string{false: "remote-reconnecting.png", true: "remote-reconnecting-dark.png"}[dark])
		notice, ok := tt.Find("Reconnecting to Studio…")
		if !ok {
			t.Fatalf("a page reconnecting says nothing: %v", tt.Texts())
		}
		if rp.viewW != w || rp.viewH != h {
			t.Fatalf("the page went from %vx%v to %vx%v", w, h, rp.viewW, rp.viewH)
		}
		at := pageArea(live)
		if changed := changedArea(live, waiting); changed.Dy() > 40 || changed.Dx() > 320 {
			t.Fatalf("more than the notice changed: %v of page %v", changed, at)
		}
		if mid := float32(at.Min.Y+at.Max.Y) / 2; notice.Y > mid || notice.Y+notice.H < mid {
			t.Fatalf("notice at %v, want the middle of page %v", notice, at)
		}
	}
}

// TestPageProblemLiesOverThePage checks that what went wrong with a page that
// still shows is said over it, streamed or not, and can be taken away.
func TestPageProblemLiesOverThePage(t *testing.T) {
	const problem = "The server stopped answering."
	for name, open := range map[string]func(t *testing.T) (*Controller, *PageSurface){
		"streamed": newLiveRemotePage,
		"here": func(*testing.T) (*Controller, *PageSurface) {
			c := New(newFakeHost())
			return c, &PageSurface{BrowserURL: "https://example.com/", BrowserDraft: "https://example.com/", BrowserView: &mygo.WebView{}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, page := open(t)
			tt := renderPanelOverRed(c, page, false)
			tt.Frame()
			tt.Frame()
			fine := tt.Image()
			at := pageArea(fine)
			if page.Remote == nil {
				at = fine.Rect.Inset(8) // an empty web view draws nothing
			}

			page.BrowserErr = problem
			tt.Frame()
			saveRemoteRender(t, tt, "page-problem-"+name+".png")
			notice, ok := tt.Find(problem)
			if !ok {
				t.Fatalf("the problem is not told: %v", tt.Texts())
			}
			if changed := changedArea(fine, tt.Image()); !changed.In(at) || changed.Dy() > 80 {
				t.Fatalf("more than the notice changed: %v of page %v", changed, at)
			}
			if gap := float32(at.Max.Y) - (notice.Y + notice.H); gap < 12 || gap > 40 {
				t.Fatalf("notice at %v, want it at the bottom of page %v", notice, at)
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, "Retry"); !ok {
				t.Fatalf("no way to try again: %v", tt.Texts())
			}

			close, ok := tt.AccessByRole(ui.RoleButton, "Dismiss")
			if !ok {
				t.Fatal("no way to take the notice away")
			}
			tt.ClickAt(ui.Point{X: close.Bounds.X + close.Bounds.W/2, Y: close.Bounds.Y + close.Bounds.H/2})
			tt.Frame()
			if tt.HasText(problem) {
				t.Fatal("a dismissed problem still shows")
			}
			page.BrowserErr = ""
			tt.Frame()
			page.BrowserErr = problem
			tt.Frame()
			if !tt.HasText(problem) {
				t.Fatal("the problem does not show when it happens again")
			}
		})
	}
}
