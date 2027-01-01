package browser

import (
	"kong/internal/ui/live"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

func TestPhoneSessionLinkStaysOnItsMac(t *testing.T) {
	c, host := newRenderedRemoteController()
	host.desktop = false
	const link = "https://docs.example.com/document"
	if !c.Open("blk-1", "", link) {
		t.Fatal("link not handled")
	}
	page := c.MobilePreview
	if page == nil || page.Remote == nil || page.Remote.State().URL != link || page.BrowserView != nil || page.route != nil {
		t.Fatal("expected the session Mac to own the page")
	}
	defer c.Destroy(page)
	tester := ui.NewTesterWith(func() {
		uc := ui.Current()
		c.RenderMobilePreview(uc.Theme(), kit.Colors(false), live.Just(kit.ViewportProfile{SafeTop: 44}))
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tester.Frame()
	saveRender(t, tester, "phone-remote-opening.png")
	if !tester.HasText("Studio") || !tester.HasText("Opening on Studio…") {
		t.Fatal(tester.Texts())
	}
	page.Remote.phase, page.Remote.failure = RemoteFailed, RemoteFailUnreachable
	tester.Frame()
	saveRender(t, tester, "phone-remote-failure.png")
	if !tester.HasText("Try again") || page.BrowserView != nil {
		t.Fatal(tester.Texts())
	}
	if err := tester.Click("Try again"); err != nil {
		t.Fatal(err)
	}
	if page.Remote == nil || page.Remote.Phase() != RemoteConnecting {
		t.Fatal("retry left the remote page")
	}
	page.Remote.hooks.OnPopup("https://docs.example.com/next")
	if next := c.MobilePreview; next == page || next.Remote == nil || next.RemoteHost != "Studio" {
		t.Fatal("popup left the session Mac")
	}
	c.CloseMobilePreview()
	if c.MobilePreview != page {
		t.Fatal("lost original page")
	}
	c.CloseMobilePreview()
	if page.Remote != nil || c.MobilePreview != nil {
		t.Fatal("remote page left open")
	}
}
