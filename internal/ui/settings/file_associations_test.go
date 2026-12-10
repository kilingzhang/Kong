package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestDefaultOpenerSubpageInspectAndSet(t *testing.T) {
	host := newFakeHost()
	ctrl := New(host)
	ctrl.DefaultOpener.ExtInput = ".xxxx"
	p := kit.Colors(false)

	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Scroll(c.Key("default-opener-test")).Fill().Background(p.Canvas).Children(func() {
			ui.Column(c).FillWidth().Padding(20, 24).Children(func() {
				ctrl.generalDefaultOpenerSubpage(c, p, p.SurfaceRaised)
			})
		})
	}, 820, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	tx := host.Tx(nil)
	if err := tester.Click(tx.DefaultOpenerCheck()); err != nil {
		t.Fatalf("click check button: %v", err)
	}
	if !ctrl.DefaultOpener.HasCurrent || ctrl.DefaultOpener.Current.Extension != "xxxx" {
		t.Fatalf("expected inspected extension xxxx, got %+v", ctrl.DefaultOpener.Current)
	}
	if err := tester.Click(tx.DefaultOpenerSetDefault()); err != nil {
		t.Fatalf("click set default button: %v", err)
	}
	if !ctrl.DefaultOpener.Current.IsKongDefault {
		t.Fatalf("expected IsKongDefault true after SetKongDefaultForExtension")
	}
	if !tester.HasText(tx.DefaultOpenerAlreadyDefault()) {
		t.Fatalf("expected already-default label rendered, texts=%v", tester.Texts())
	}
}
