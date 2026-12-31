package settings

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// openerHost answers the default app request only when the test says so.
type openerHost struct {
	*fakeHost
	answer chan FileAssociationStatus
	posts  chan func()
}

func (h *openerHost) InspectFileExtensionDefault(ext string) (FileAssociationStatus, error) {
	info, err := h.fakeHost.InspectFileExtensionDefault(ext)
	info.DefaultAppName = "Other Editor"
	return info, err
}

func (h *openerHost) SetKongDefaultForExtension(string) (FileAssociationStatus, error) {
	return <-h.answer, nil
}

func (h *openerHost) PostHubUIUpdate(fn func()) { h.posts <- fn }

func (h *openerHost) finish(t *testing.T, info FileAssociationStatus) {
	t.Helper()
	h.answer <- info
	select {
	case fn := <-h.posts:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("the answer never reached the page")
	}
}

func newOpenerPage(t *testing.T) (*openerHost, *Controller, *ui.Tester) {
	t.Helper()
	host := &openerHost{fakeHost: newFakeHost(), answer: make(chan FileAssociationStatus), posts: make(chan func(), 1)}
	s := New(host)
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		c.Root().Background(content)
		ui.Column(c).FillWidth().Padding(18, 22).Children(func() {
			s.generalDefaultOpenerSubpage(c, p, card)
		})
	}, 720, 900, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	s.DefaultOpener.ExtInput = ".MD"
	tt.Frame()
	return host, s, tt
}

func TestDefaultOpenerWaitsForMacOSAndThenShowsKong(t *testing.T) {
	host, s, tt := newOpenerPage(t)
	tx := host.Tx(nil)
	s.setDefaultOpenerFromInput()
	tt.Frame()
	if !tt.HasText(tx.DefaultOpenerWaiting()) {
		t.Fatalf("no waiting text while macOS has not answered: %v", tt.Texts())
	}
	host.finish(t, FileAssociationStatus{Extension: "md", IsKongDefault: true, CanSetDefault: true})
	tt.Frame()
	if tt.HasText(tx.DefaultOpenerWaiting()) || !tt.HasText(tx.DefaultOpenerAlreadyDefault()) || s.DefaultOpener.Notice != defaultOpenerNoticeNone {
		t.Fatalf("Kong is not shown as the default: %+v %v", s.DefaultOpener, tt.Texts())
	}
	if !s.DefaultOpener.Presets["md"].IsKongDefault {
		t.Fatal("the row for md was not updated")
	}
}

func TestDefaultOpenerSaysWhichAppStayed(t *testing.T) {
	host, s, tt := newOpenerPage(t)
	tx := host.Tx(nil)
	s.setDefaultOpenerFromInput()
	host.finish(t, FileAssociationStatus{Extension: "md", DefaultAppName: "Other Editor", CanSetDefault: true})
	tt.Frame()
	if !tt.HasText(tx.DefaultOpenerKeptFmt("Other Editor", "md")) {
		t.Fatalf("the page does not say that the other app stayed: %v", tt.Texts())
	}
}

func TestDefaultOpenerAnswerLeavesAnotherLookupAlone(t *testing.T) {
	host, s, tt := newOpenerPage(t)
	s.setDefaultOpenerFromInput()
	s.DefaultOpener.ExtInput = "json"
	s.inspectDefaultOpenerInput()
	host.finish(t, FileAssociationStatus{Extension: "md", DefaultAppName: "Other Editor", CanSetDefault: true})
	tt.Frame()
	if s.DefaultOpener.Current.Extension != "json" || s.DefaultOpener.Notice != defaultOpenerNoticeNone {
		t.Fatalf("the late answer replaced the newer lookup: %+v", s.DefaultOpener)
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), host.Tx(nil).DefaultOpenerWaiting()) {
		t.Fatal("still waiting after the answer")
	}
}

func TestDefaultOpenerSubpageInspectAndSet(t *testing.T) {
	host, s, tt := newOpenerPage(t)
	tx := host.Tx(nil)
	s.DefaultOpener.ExtInput = ".xxxx"
	tt.Frame()
	if err := tt.Click(tx.DefaultOpenerCheck()); err != nil {
		t.Fatalf("click check button: %v", err)
	}
	if !s.DefaultOpener.HasCurrent || s.DefaultOpener.Current.Extension != "xxxx" {
		t.Fatalf("expected inspected extension xxxx, got %+v", s.DefaultOpener.Current)
	}
	if err := tt.Click(tx.DefaultOpenerSetDefault()); err != nil {
		t.Fatalf("click set default button: %v", err)
	}
	host.finish(t, FileAssociationStatus{Extension: "xxxx", IsKongDefault: true, CanSetDefault: true})
	tt.Frame()
	if !s.DefaultOpener.Current.IsKongDefault {
		t.Fatal("expected IsKongDefault after macOS agreed")
	}
	if !tt.HasText(tx.DefaultOpenerAlreadyDefault()) {
		t.Fatalf("expected already-default label rendered, texts=%v", tt.Texts())
	}
}
