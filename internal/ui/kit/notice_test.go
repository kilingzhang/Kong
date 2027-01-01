package kit

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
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

			tt := ui.NewTesterWith(func() {
				canvas := PhonePageCanvas(tc.dark, p)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(canvas), s.Padding(16), s.Gap(12)).Children(func() {
					warn := ui.Column().Key("warn").Style(s.Width(s.Fill), s.Padding(8, 10, 8, 12), s.Gap(8))
					warnStyle = ApplyNoticeSurface(warn, NoticeSurfaceOpts{
						Palette: p,
						Tone:    NoticeToneWarning,
						Radius:  16,
					})
					warn.Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.Background(p.Warning), s.NoShrink(true))
							ui.Text("Sign in to Codex to continue").Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(warnStyle.Text), s.Grow(1))
						})
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Justify(s.End)).Children(func() {
							NoticeActionButton(NoticeActionButtonOpts{
								Palette: p, Key: "signin", Label: "Sign In", Variant: NoticeActionAccentTint,
							})
							NoticeActionButton(NoticeActionButtonOpts{
								Palette: p, Key: "refresh", Label: "Refresh", Variant: NoticeActionNeutral,
							})
						})
					})

					errBox := ui.Row().Key("danger").Style(s.Width(s.Fill), s.MinHeight(36), s.Padding(4, 8, 4, 12), s.Gap(7), s.Align(s.Center))
					dangerStyle = ApplyNoticeSurface(errBox, NoticeSurfaceOpts{
						Palette: p,
						Tone:    NoticeToneDanger,
						Radius:  18,
					})
					errBox.Children(func() {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.Background(p.Danger), s.NoShrink(true))
						ui.Text("Turn failed: rate limit reached").Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(dangerStyle.Text), s.Grow(1))
					})
				})
			}, 390, 210, ui.TesterOptions{Dark: tc.dark, Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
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
