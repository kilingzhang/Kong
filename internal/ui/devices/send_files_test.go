package devices

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testrpc"
	"kong/internal/ui/kit"
)

// newsHost hands what other goroutines report to the test's own, as the app
// hands it to its UI thread.
type newsHost struct {
	*fakeHost
	news chan func()
}

func (h *newsHost) RunHubUIUpdate(fn func()) { h.news <- fn }

type sendScene struct {
	t     *testing.T
	h     *newsHost
	d     *Controller
	tt    *ui.Tester
	saved atomic.Int32
	full  atomic.Bool
}

// newSendScene is a phone with three computers: one on, one asleep that another
// can wake, and one that nothing wakes.
func newSendScene(t *testing.T) *sendScene {
	t.Helper()
	s := &sendScene{t: t, h: &newsHost{fakeHost: newFakeHost(), news: make(chan func(), 64)}}
	s.h.desktop = false
	s.h.remoteHosts = []kongproto.HostRecord{
		{ID: "studio", HostID: "host:studio", Label: "Studio"},
		{ID: "attic", HostID: "host:attic", Label: "Attic"},
		{ID: "cellar", HostID: "host:cellar", Label: "Cellar"},
	}
	s.h.remoteConns = map[string]RemoteConnInfo{"studio": {Connected: true}, "attic": {}, "cellar": {}}
	s.h.wakeable = map[string]bool{"attic": true}
	s.h.client = s.computer()
	s.d = New(s.h)
	s.tt = ui.NewTesterWith(func(c *ui.Context) {
		s.d.RenderSendFilesSheet(c, kit.Colors(false))
	}, 402, 700, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	return s
}

// computer is a client of a computer that takes files.
func (s *sendScene) computer() *kongrpc.Client {
	s.t.Helper()
	srv := httptest.NewServer(&testrpc.Server{
		Other: testrpc.TakingUploads(http.NotFoundHandler()),
		Handle: func(req testrpc.Request) (any, *kongproto.APIError) {
			if req.Method != "remotehost.file.save_desktop" || s.full.Load() {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "no room")
			}
			s.saved.Add(1)
			return map[string]string{"path": "/Users/me/Desktop/x"}, nil
		},
	})
	s.t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:   "ws://" + addr,
		CustomDial: func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "tcp", addr) },
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { client.Close(context.Background()) })
	return client
}

// shared is a copy that iOS made of a file another app shares.
func (s *sendScene) shared(name string) string {
	s.t.Helper()
	path := filepath.Join(s.t.TempDir(), sharedInbox, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 2048)), 0o600); err != nil {
		s.t.Fatal(err)
	}
	return path
}

func (s *sendScene) until(what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		select {
		case fn := <-s.h.news:
			fn()
		case <-time.After(5 * time.Millisecond):
		}
		if s.tt.Frame(); ok() {
			return
		}
	}
	s.t.Fatalf("never happened: %s; on the screen: %v, told: %v", what, s.tt.Texts(), s.h.toasts)
}

func (s *sendScene) pick(name string) {
	s.t.Helper()
	s.tt.Frame()
	if err := s.tt.Click(name); err != nil {
		s.t.Fatalf("pick %s: %v; on the screen: %v", name, err, s.tt.Texts())
	}
}

func gone(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

func TestSharedFilesGoToTheComputerPicked(t *testing.T) {
	s := newSendScene(t)
	tx := s.h.Msg()
	one := s.shared("IMG_1.jpg")
	s.d.OfferFile(one)
	s.tt.Frame()
	if want := "IMG_1.jpg · " + kit.FormatBytesIEC(2048); !s.tt.HasText(want) {
		t.Fatalf("sheet = %v, want %q", s.tt.Texts(), want)
	}
	two := s.shared("IMG_2.jpg")
	s.d.OfferFile(two)
	s.tt.Frame()
	if want := tx.SendFilesCount(2) + " · " + kit.FormatBytesIEC(4096); !s.tt.HasText(want) {
		t.Fatalf("sheet = %v, want %q", s.tt.Texts(), want)
	}

	s.pick("Studio")
	s.until("the files are there", func() bool { return !s.d.SendFiles.Open })
	if want := []string{tx.RemoteDesktopFilesOnDesktop(2, "Studio")}; s.saved.Load() != 2 || !slices.Equal(s.h.toasts, want) {
		t.Fatalf("saved %d and told %v, want %v", s.saved.Load(), s.h.toasts, want)
	}
	if !gone(one) || !gone(two) {
		t.Fatal("the phone keeps its copies")
	}
	if len(s.h.woken) != 0 {
		t.Fatalf("woke %v, which was on", s.h.woken)
	}
}

func TestSharedFilesWaitForAComputerThatWakes(t *testing.T) {
	s := newSendScene(t)
	client := s.h.client
	s.h.client = nil
	file := s.shared("IMG_1.jpg")
	s.d.OfferFile(file)

	s.pick("Cellar")
	if s.d.SendFiles.to != "" {
		t.Fatal("a computer that nothing can wake was picked")
	}
	s.pick("Attic")
	if !slices.Equal(s.h.woken, []string{"attic"}) {
		t.Fatalf("woke %v, want attic", s.h.woken)
	}
	s.h.wakeState = gateway.WakeTrying
	s.until("it wakes", func() bool { return s.tt.HasText(s.h.Msg().DevicesStatusWaking()) })
	if s.saved.Load() != 0 {
		t.Fatal("files went before the computer was there")
	}

	s.h.client = client
	s.until("the file is there", func() bool { return !s.d.SendFiles.Open })
	if s.saved.Load() != 1 || !gone(file) {
		t.Fatalf("saved %d, copy gone: %v", s.saved.Load(), gone(file))
	}
}

func TestSharedFilesThatDoNotArriveCanGoAgain(t *testing.T) {
	for name, c := range map[string]struct {
		breaks func(*sendScene)
		want   func(*sendScene) string
	}{
		"no room":        {func(s *sendScene) { s.full.Store(true) }, func(s *sendScene) string { return s.h.Msg().RemoteDesktopFilesFailed() }},
		"it never wakes": {func(s *sendScene) { s.h.client, s.h.wakeState = nil, gateway.WakeFailed }, func(s *sendScene) string { return s.h.Msg().DevicesWakeFailedSentence() }},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSendScene(t)
			client := s.h.client
			file := s.shared("IMG_1.jpg")
			s.d.OfferFile(file)
			c.breaks(s)
			s.pick("Attic")
			s.until("it says so", func() bool { return s.tt.HasText(c.want(s)) })
			if !s.d.SendFiles.Open || gone(file) || len(s.h.toasts) != 0 {
				t.Fatalf("open %v, copy gone %v, told %v", s.d.SendFiles.Open, gone(file), s.h.toasts)
			}
			s.full.Store(false)
			s.h.client, s.h.wakeState = client, gateway.WakeIdle
			s.pick("Studio")
			s.until("the file is there", func() bool { return !s.d.SendFiles.Open })
			if s.saved.Load() != 1 || !gone(file) {
				t.Fatalf("saved %d, copy gone: %v", s.saved.Load(), gone(file))
			}
		})
	}
}

func TestSharedFilesNobodySendsLeaveThePhone(t *testing.T) {
	s := newSendScene(t)
	copied, own := s.shared("IMG_1.jpg"), filepath.Join(t.TempDir(), "mine.txt")
	if err := os.WriteFile(own, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.d.OfferFile(copied)
	s.d.OfferFile(own)
	s.tt.Frame()
	s.d.closeSendFiles()
	if s.d.SendFiles.Open || !gone(copied) || gone(own) {
		t.Fatalf("open %v, copy gone %v, own file gone %v", s.d.SendFiles.Open, gone(copied), gone(own))
	}
}
