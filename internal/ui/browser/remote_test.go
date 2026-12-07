package browser

import (
	"context"
	"errors"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
)

// fakeRemotePages stands for the app's paired Macs: sessions on "host:mac"
// run on a Mac called "Studio".
type fakeRemotePages struct{ dials int }

func (f *fakeRemotePages) PostUIUpdate(fn func()) { fn() }
func (f *fakeRemotePages) InvalidateAllWindows()  {}
func (f *fakeRemotePages) IsDesktopPlatform() bool {
	return true
}
func (f *fakeRemotePages) HostForServer(serverID string) (kongproto.HostRecord, string, bool) {
	if serverID != "host:mac" {
		return kongproto.HostRecord{}, "", false
	}
	return kongproto.HostRecord{ID: "host:mac", Label: "Studio"}, "Studio", true
}
func (f *fakeRemotePages) DialHost(context.Context, kongproto.HostRecord) (*kongrpc.Client, error) {
	f.dials++
	return nil, errors.New("offline")
}
func (f *fakeRemotePages) NewService() (remoteview.Service, error) { return nil, errors.ErrUnsupported }
func (f *fakeRemotePages) ReadClipboard() string                   { return "" }
func (f *fakeRemotePages) WriteClipboard(string)                   {}

func newRemoteController() (*Controller, *fakeHost) {
	host := newFakeHost()
	host.hasActiveKongd = true
	host.blockServer["blk-1"] = "host:mac"
	host.remotePages = NewRemotePageManager(&fakeRemotePages{})
	return New(host), host
}

func TestPagesOfSessionsOnAnotherMacRunThere(t *testing.T) {
	c, host := newRemoteController()
	if !c.Open("blk-1", "", "http://localhost:3000/app") {
		t.Fatal("Open failed")
	}
	page := host.openedBrowserPages[0].page
	if page.Remote == nil || page.RemoteHost != "Studio" {
		t.Fatalf("page not streamed from the session's Mac: remote=%v host=%q", page.Remote != nil, page.RemoteHost)
	}
	if page.BrowserView != nil || len(host.bridgedPorts) != 0 {
		t.Fatalf("page also opened here: view=%v bridges=%v", page.BrowserView != nil, host.bridgedPorts)
	}
	if page.BrowserURL != "http://localhost:3000/app" || page.Title != "localhost:3000" {
		t.Fatalf("address bar = %q, title %q", page.BrowserURL, page.Title)
	}
	if got := page.Remote.State().URL; got != "http://localhost:3000/app" {
		t.Fatalf("remote page wants %q", got)
	}
}

func TestPagesOfLocalSessionsStayHere(t *testing.T) {
	c, host := newRemoteController()
	if !c.Open("", "local", "https://claude.ai/") {
		t.Fatal("Open failed")
	}
	if page := host.openedBrowserPages[0].page; page.Remote != nil {
		t.Fatal("a local session's page was sent to another Mac")
	}
}

func TestRemotePageFollowsAddressBarAndCloses(t *testing.T) {
	c, host := newRemoteController()
	c.Open("blk-1", "", "https://claude.ai/")
	page := host.openedBrowserPages[0].page
	rp := page.Remote

	c.Navigate(page, "claude.ai/settings")
	if page.Remote != rp || rp.State().URL != "https://claude.ai/settings" || page.BrowserURL != "https://claude.ai/settings" {
		t.Fatalf("typed address not sent to the same remote page: %q / %q", rp.State().URL, page.BrowserURL)
	}

	c.Destroy(page)
	if page.Remote != nil {
		t.Fatal("closing the tab kept the remote page")
	}
}

func TestOpenHereMovesPageToThisDevice(t *testing.T) {
	c, host := newRemoteController()
	c.Open("blk-1", "", "https://claude.ai/")
	page := host.openedBrowserPages[0].page

	c.OpenHere(page)
	if page.Remote != nil || !page.LocalOnly || page.RemoteHost != "" {
		t.Fatalf("OpenHere: remote=%v local=%v host=%q", page.Remote != nil, page.LocalOnly, page.RemoteHost)
	}
	c.Navigate(page, "https://claude.ai/new")
	if page.Remote != nil {
		t.Fatal("a page the user moved here went back to the other Mac")
	}
}

func TestRemotePageStateKeepsTypedAddress(t *testing.T) {
	c, host := newRemoteController()
	c.Open("blk-1", "", "https://claude.ai/")
	page := host.openedBrowserPages[0].page

	page.BrowserDraft = "https://exam"
	page.Remote.Navigate("https://claude.ai/recents")
	c.syncRemotePage(page)
	if page.BrowserURL != "https://claude.ai/recents" || page.BrowserDraft != "https://exam" {
		t.Fatalf("url %q draft %q", page.BrowserURL, page.BrowserDraft)
	}

	page.BrowserDraft = page.BrowserURL
	page.Remote.Navigate("https://claude.ai/project")
	c.syncRemotePage(page)
	if page.BrowserDraft != "https://claude.ai/project" {
		t.Fatalf("untouched draft not updated: %q", page.BrowserDraft)
	}
}
