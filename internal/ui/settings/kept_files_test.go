package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestKeptFilesSetting(t *testing.T) {
	for _, phone := range []bool{false, true} {
		name, w, h := "desktop", 1000, 1500
		if phone {
			name, w, h = "phone", 390, 1700
		}
		t.Run(name, func(t *testing.T) {
			host := newFakeHost()
			host.desktop, host.keptFiles = !phone, 1_300_000_000
			host.prefs.Files.KeepGB = prefs.DefaultKeepGB
			host.viewport = kit.ViewportProfile{WindowW: float32(w), WindowH: float32(h), UsableW: float32(w), UsableH: float32(h), SinglePane: phone, PhoneLayout: phone}
			s := New(host)
			s.OpenInWindow()
			s.Navigate(CategoryIndex("general"))
			s.Nav.ShowCategories = false
			tt := ui.NewTesterWith(func(c *ui.Context) {
				s.RenderInWindow(c, kit.Colors(c.Theme().Dark))
			}, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			tt.Frame()
			tx := locales.In("en")
			shoot := func(state string) {
				dir := os.Getenv("KONG_RENDER_DIR")
				if dir == "" {
					return
				}
				f, err := os.Create(filepath.Join(dir, "kept-files-"+name+"-"+state+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
			}
			if !tt.HasText(tx.KeptFilesHeading()) || !tt.HasText("1.21 GB") {
				t.Fatal("the setting or the amount in use is missing")
			}
			shoot("page")
			if err := tt.Click(tx.KeptFilesSizeFmt(2)); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			shoot("choices")
			if err := tt.Click(tx.KeptFilesSizeFmt(10)); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if got := host.prefs.Files.KeepGB; got != 10 {
				t.Fatalf("10 GB was picked, and %d GB is set", got)
			}
			if err := tt.Click(tx.KeptFilesClear()); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if host.keptFiles != 0 || !tt.HasText("0 B") {
				t.Fatal("Clear left something")
			}
		})
	}
}
