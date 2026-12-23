package remotedesktop

import (
	"bytes"
	"hash/fnv"
	"image/png"
	"strings"
	"unicode"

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

	img := ui.Render(func(c *ui.Context) {
		c.Root().Background(ui.Transparent)
		white := ui.Hex("#FFFFFF")
		// The tile keeps Apple's icon grid: 824 of 1024 pixels.
		ui.Column(c).Absolute().Left(50).Top(50).Size(412, 412).Radius(94).
			Gradient(ui.Hex(tint[0]), ui.Hex(tint[1]), 180).
			Shadow(0, 8, 18, 0, ui.RGBA(0, 0, 0, 0.28)).
			AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Box(c).Size(304, 206).Radius(30).Border(14, white).Background(ui.RGBA(0, 0, 0, 0.20)).Center().Children(func() {
				size := float32(112)
				if len([]rune(initials)) < 2 {
					size = 124
				}
				ui.Text(c, initials).FontSize(size).FontWeight(kit.WeightStrong).TextColor(white).SingleLine()
			})
			ui.Box(c).Size(44, 34).Background(white)
			ui.Box(c).Size(148, 18).Radius(9).Background(white)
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
