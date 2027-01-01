package remotedesktop

import (
	"bytes"
	"hash/fnv"
	"image/png"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// Each computer's screen app has a Dock icon of its own: a display carrying the
// computer's initials, on a colour that stays with that computer.

// rdScreenIconSize is the icon's canvas in points, drawn at twice that.
const rdScreenIconSize = 512

var rdScreenIconTints = [...][2]string{
	{"#4C8DFF", "#1E4FD8"}, // blue
	{"#9B6BFF", "#5B28C4"}, // violet
	{"#1FC7B0", "#0B7A70"}, // teal
	{"#FF8A3D", "#C94A0C"}, // orange
	{"#FF5C7A", "#BE1741"}, // rose
	{"#35CC6A", "#14793C"}, // green
	{"#F0569E", "#A31860"}, // pink
	{"#17BDDB", "#0C6F8F"}, // cyan
}

// ScreenAppIcon draws the Dock icon of the screen app for one computer, as PNG.
// key picks the colour and label the initials.
func ScreenAppIcon(key, label string) ([]byte, error) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(key))))
	tint := rdScreenIconTints[h.Sum32()%uint32(len(rdScreenIconTints))]
	initials := rdScreenInitials(label)

	img := ui.Render(func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))
		white := s.Hex("#FFFFFF")
		// The tile keeps Apple's icon grid: 824 of 1024 pixels.
		ui.Column().Style(s.Position(s.Absolute), s.Left(50), s.Top(50), rdSize(412, 412), s.Radius(94), ui.GradientFill(ui.LinearGradient{From: s.Hex(tint[0]), To: s.Hex(tint[1]), Angle: 180}),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 18, Color: s.RGBA(0, 0, 0, 0.28)}), rdCenter()).Children(func() {
			ui.Box().Style(s.Width(304), s.Height(206), s.Radius(30), s.BorderWidth(14), s.BorderColor(white), s.Background(s.RGBA(0, 0, 0, 0.20)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				size := float32(112)
				if len([]rune(initials)) < 2 {
					size = 124
				}
				ui.Text(initials).Style(s.FontSize(size), s.FontWeight(kit.WeightStrong), s.TextColor(white), s.SingleLine(true))
			})
			ui.Box().Style(s.Width(44), s.Height(34), s.Background(white))
			ui.Box().Style(s.Width(148), s.Height(18), s.Radius(9), s.Background(white))
		})
	}, rdScreenIconSize, rdScreenIconSize, 2)

	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// rdScreenInitials shortens a computer's name to what reads at Dock size: the
// first letters of its first two words, its first two letters when it is one
// word, a short leading number as it is, or its first character in a script
// written without spaces.
func rdScreenInitials(label string) string {
	words := strings.FieldsFunc(label, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) == 0 {
		return "?"
	}
	first := []rune(words[0])
	if unicode.In(first[0], unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
		return string(first[:1])
	}
	if len(words) > 1 && !(len(first) == 2 && unicode.IsDigit(first[0]) && unicode.IsDigit(first[1])) {
		return strings.ToUpper(string(first[:1]) + string([]rune(words[1])[:1]))
	}
	return strings.ToUpper(string(first[:min(2, len(first))]))
}
