package settings

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// question asks the user something in a small dialog before Settings go on.
type question struct {
	key string
	// width is 360 unless set.
	width float32
	open  *ui.Signal[bool]
	// shut puts it away without an answer.
	shut func()
	// words are what is asked, and what it means. more goes below them.
	words func() (title, detail string)
	more  func()
	// answers makes the buttons, each with size.
	answers func(size style.Attr)
}

func (q question) show(p kit.Palette) {
	if q.width == 0 {
		q.width = 360
	}
	kit.Dialog(q.open, kit.DialogOpts{Key: q.key, Width: q.width, Radius: 10, Top: 18, Side: 18, Bottom: 18, Gap: 16, Shut: q.shut}, func(ui.Element, kit.DialogRoom) {
		ui.Column().Style(style.Gap(6)).Children(func() {
			title, detail := q.words()
			ui.Text(title).Style(style.FontSize(kit.FontReading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text))
			ui.Text(detail).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted))
			if q.more != nil {
				q.more()
			}
		})
		ui.Row().Style(style.Gap(8), style.Width(style.Fill)).Children(func() {
			q.answers(style.Of(style.Grow(1), style.MinHeight(kit.WorkspaceControlSize(30))))
		})
	})
}

// commandBox shows a command that Kong runs, on a darker ground.
func (s *Controller) commandBox(p kit.Palette, command string) {
	if strings.TrimSpace(command) == "" {
		return
	}
	_, _, _, _, _, track, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	ui.Box().Style(style.Width(style.Fill), style.Padding(10, 8), style.Radius(8), style.Background(track), style.BorderWidth(1), style.BorderColor(style.Palette.Text.Alpha(.08))).Children(func() {
		ui.Text(command).Style(style.Font(s.host.MonoFontFamily()), style.FontSize(kit.FontLabel), style.TextColor(p.Text), style.Width(style.Fill))
	})
}
