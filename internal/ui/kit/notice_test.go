package kit

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestApplyNoticeSurfaceTouchWarningUsesNeutralCardSurface(t *testing.T) {
	renderDir := os.Getenv("KONG_RENDER_DIR")
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Colors(tc.dark)
			cardBg, cardBorder := PhoneCardSurface(tc.dark, p)
			var warnStyle, dangerStyle NoticeSurfaceStyle

			tt := ui.NewTester(func(c *ui.Context) {
				canvas := PhonePageCanvas(tc.dark, p)
				ui.Column(c).Fill().Background(canvas).Padding(16).Gap(12).Children(func() {
					warn := ui.Column(c.Key("warn")).FillWidth().Padding(8, 10, 8, 12).Gap(8)
					warnStyle = ApplyNoticeSurface(warn, c, NoticeSurfaceOpts{
						Palette: p,
						Tone:    NoticeToneWarning,
						Radius:  16,
					})
					warn.Children(func() {
						ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Warning).Shrink(0)
							ui.Text(c, "Sign in to Codex to continue").FontSize(12.5).FontWeight(500).TextColor(warnStyle.Text).Grow(1)
						})
						ui.Row(c).FillWidth().Gap(6).Justify(ui.End).Children(func() {
							NoticeActionButton(c, NoticeActionButtonOpts{
								Palette: p, Key: "signin", Label: "Sign In", Variant: NoticeActionAccentTint,
							})
							NoticeActionButton(c, NoticeActionButtonOpts{
								Palette: p, Key: "refresh", Label: "Refresh", Variant: NoticeActionNeutral,
							})
						})
					})

					errBox := ui.Row(c.Key("danger")).FillWidth().MinHeight(36).Padding(4, 8, 4, 12).Gap(7).AlignItems(ui.Center)
					dangerStyle = ApplyNoticeSurface(errBox, c, NoticeSurfaceOpts{
						Palette: p,
						Tone:    NoticeToneDanger,
						Radius:  18,
					})
					errBox.Children(func() {
						ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Danger).Shrink(0)
						ui.Text(c, "Turn failed: rate limit reached").FontSize(12.5).FontWeight(500).TextColor(dangerStyle.Text).Grow(1)
					})
				})
			}, 390, 210)
			tt.SetDark(tc.dark)
			tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
			tt.Frame()

			wantBg := cardBg
			wantBg.A = 255
			if warnStyle.Bg != wantBg {
				t.Fatalf("touch warning notice bg = %+v, want neutral opaque card %+v", warnStyle.Bg, wantBg)
			}
			if warnStyle.Border != cardBorder {
				t.Fatalf("touch warning notice border = %+v, want neutral border %+v", warnStyle.Border, cardBorder)
			}
			if warnStyle.Text != p.Text {
				t.Fatalf("touch warning notice text = %+v, want primary text %+v", warnStyle.Text, p.Text)
			}
			if dangerStyle.Text != p.DangerOnContainer {
				t.Fatalf("touch danger notice text = %+v, want DangerOnContainer %+v", dangerStyle.Text, p.DangerOnContainer)
			}

			if renderDir != "" {
				if err := os.MkdirAll(renderDir, 0o755); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(filepath.Join(renderDir, "touch_notice_"+tc.name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, tt.Image()); err != nil {
					_ = f.Close()
					t.Fatal(err)
				}
				_ = f.Close()
			}
		})
	}
}
