package browser

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
)

type fakeRemoteHost struct {
	ui      chan func()
	dialErr error
	dials   int
}

func newFakeRemoteHost(dialErr error) *fakeRemoteHost {
	return &fakeRemoteHost{ui: make(chan func(), 16), dialErr: dialErr}
}

func (h *fakeRemoteHost) PostUIUpdate(fn func()) { h.ui <- fn }
func (h *fakeRemoteHost) InvalidateAllWindows()  {}
func (h *fakeRemoteHost) IsDesktopPlatform() bool {
	return true
}
func (h *fakeRemoteHost) HostForServer(serverID string) (kongproto.HostRecord, string, bool) {
	if serverID != "host:mac" {
		return kongproto.HostRecord{}, "", false
	}
	return kongproto.HostRecord{ID: serverID}, "Studio", true
}
func (h *fakeRemoteHost) DialHost(context.Context, kongproto.HostRecord) (*kongrpc.Client, error) {
	h.dials++
	return nil, h.dialErr
}
func (h *fakeRemoteHost) NewService() (remoteview.Service, error) { return &fakeRemoteService{}, nil }
func (h *fakeRemoteHost) ReadClipboard() string                   { return "" }
func (h *fakeRemoteHost) WriteClipboard(string)                   {}

// runUI runs the next UI update a background step posted.
func (h *fakeRemoteHost) runUI(t *testing.T) {
	t.Helper()
	select {
	case fn := <-h.ui:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("no UI update posted")
	}
}

// fakeRemoteService is a surface that draws nothing; only what a page calls on
// it is implemented.
type fakeRemoteService struct {
	remoteview.Service
	input       func(remoteview.InputAction)
	interaction remoteview.InteractionState
	closed      bool
}

func (s *fakeRemoteService) Surface() (remoteview.Surface, error) { return nil, errors.ErrUnsupported }
func (s *fakeRemoteService) OnInput(fn func(remoteview.InputAction)) error {
	s.input = fn
	return nil
}
func (s *fakeRemoteService) SetInteraction(st remoteview.InteractionState) error {
	s.interaction = st
	return nil
}
func (s *fakeRemoteService) SetVisible(bool) error { return nil }
func (s *fakeRemoteService) Close() error {
	s.closed = true
	return nil
}

func TestPageNeedingPairingFailsWithoutRetrying(t *testing.T) {
	host := newFakeRemoteHost(fmt.Errorf("%w: pair first", ErrRemoteNeedsPairing))
	page := NewRemotePageManager(host).Open("host:mac", "https://claude.ai/", RemotePageHooks{})
	if page.Label() != "Studio" || page.Phase() != RemoteConnecting {
		t.Fatalf("new page: %q %v", page.Label(), page.Phase())
	}
	page.Rendered()
	page.ViewSized(900, 640)
	host.runUI(t)
	if f, _ := page.Failure(); page.Phase() != RemoteFailed || f != RemoteFailNeedsPairing || host.dials != 1 {
		t.Fatalf("phase %v failure %v dials %d", page.Phase(), f, host.dials)
	}
	page.Close()
}

func TestUnreachablePageKeepsTrying(t *testing.T) {
	host := newFakeRemoteHost(fmt.Errorf("%w: no route", ErrRemoteNoRoute))
	page := NewRemotePageManager(host).Open("host:mac", "https://claude.ai/", RemotePageHooks{})
	page.Rendered()
	page.ViewSized(900, 640)
	host.runUI(t)
	if page.Phase() != RemoteConnecting || page.retries != 1 {
		t.Fatalf("after a first miss: phase %v retries %d", page.Phase(), page.retries)
	}
	page.Close()
}

func TestNavigateBeforeThePageOpensChangesWhatOpens(t *testing.T) {
	host := newFakeRemoteHost(errors.New("offline"))
	page := NewRemotePageManager(host).Open("host:mac", "https://claude.ai/", RemotePageHooks{})
	page.Navigate("https://claude.ai/settings")
	if page.wantURL != "https://claude.ai/settings" || page.State().URL != "https://claude.ai/settings" {
		t.Fatalf("want %q state %q", page.wantURL, page.State().URL)
	}
	page.Close()
	page.Navigate("https://example.com/")
	if page.wantURL != "https://claude.ai/settings" {
		t.Fatal("a closed page took a new address")
	}
}

func TestDisplaySizeFollowsPanelWithinLimits(t *testing.T) {
	for _, tc := range []struct {
		w, h         float64
		wantW, wantH int
	}{
		{0, 0, 1024, 768},
		{901.4, 640.6, 902, 642},
		{320, 200, minDisplaySide, minDisplaySide},
		{5000, 4000, maxDisplaySide, maxDisplaySide},
	} {
		p := &RemotePage{viewW: tc.w, viewH: tc.h}
		if w, h := p.displaySize(); w != tc.wantW || h != tc.wantH {
			t.Errorf("%vx%v -> %dx%d, want %dx%d", tc.w, tc.h, w, h, tc.wantW, tc.wantH)
		}
	}
}

func TestInputEventsTargetThePagesDisplay(t *testing.T) {
	ev, ok := inputEvent(remoteview.InputAction{Kind: "mouse_down", X: 0.25, Y: 0.5, Button: "left", Clicks: 2, Modifiers: []string{"cmd"}}, 9)
	if !ok || ev.DisplayID != 9 || ev.X != 0.25 || ev.Y != 0.5 || ev.Clicks != 2 || ev.Button != "left" || len(ev.Modifiers) != 1 {
		t.Fatalf("mouse = %+v", ev)
	}
	ev, ok = inputEvent(remoteview.InputAction{Kind: "text", Text: "你好", Modifiers: []string{"shift"}}, 9)
	if !ok || ev.Text != "你好" || ev.Modifiers != nil {
		t.Fatalf("text = %+v", ev)
	}
	if _, ok := inputEvent(remoteview.InputAction{Kind: "text"}, 9); ok {
		t.Fatal("empty text sent")
	}
	if _, ok := inputEvent(remoteview.InputAction{Kind: "zoom"}, 9); ok {
		t.Fatal("zoom sent to the Mac")
	}
}

func TestInputWaitsForControlAndDropsMoves(t *testing.T) {
	host := newFakeRemoteHost(errors.New("offline"))
	page := NewRemotePageManager(host).Open("host:mac", "https://claude.ai/", RemotePageHooks{})
	page.displayID = 9
	page.handleInput(remoteview.InputAction{Kind: "mouse_move", X: 0.1, Y: 0.1})
	page.handleInput(remoteview.InputAction{Kind: "mouse_down", X: 0.1, Y: 0.1, Button: "left"})
	if len(page.pendingInput) != 1 || page.pendingInput[0].Kind != "mouse_down" {
		t.Fatalf("pending = %+v", page.pendingInput)
	}
	page.Close()
}

func TestCallFailures(t *testing.T) {
	for code, want := range map[string]RemoteFailure{
		kongproto.ErrCodeBrowserHostAppUnavailable: RemoteFailAppClosed,
		kongproto.ErrCodeBrowserHostAppOutdated:    RemoteFailOutdated,
		kongproto.ErrCodeUnsupportedByPeer:         RemoteFailOutdated,
		kongproto.ErrCodePermissionDenied:          RemoteFailControl,
		kongproto.ErrCodeInternal:                  RemoteFailOther,
	} {
		if got, _, retry := callFailure(kongproto.NewAPIError(code, 409, "x")); got != want || retry {
			t.Errorf("%s -> %v retry=%v, want %v", code, got, retry, want)
		}
	}
	if got, _, retry := callFailure(errors.New("connection reset")); got != RemoteFailOther || !retry {
		t.Errorf("transport error -> %v retry=%v", got, retry)
	}
}

func TestTabBackInViewRaisesItsPage(t *testing.T) {
	now := time.Now()
	page := &RemotePage{phase: RemoteStreaming, displayID: 9, renderedAt: now.Add(-16 * time.Millisecond)}
	if page.needsRaise(now) {
		t.Fatal("a tab drawn last frame raised its page")
	}
	page.renderedAt = now.Add(-time.Second)
	if !page.needsRaise(now) {
		t.Fatal("a tab back in view did not raise its page")
	}
	page.phase = RemoteConnecting
	if page.needsRaise(now) {
		t.Fatal("a page with no window yet was raised")
	}
}
