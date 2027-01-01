package kit

import "github.com/egoist/mygo/ui"

// Kong's text comes in these sizes and weights only. A view picks the name that
// says what the text is, never a number: a loose number is how one screen ended
// up with 12, 12.5 and 13 side by side. script/archlint holds views to it.
const (
	// FontMicro is a count in a badge, a keycap, a unit on a chart, the word
	// under a tab of the phone.
	FontMicro float32 = 10
	// FontCaption is the smallest text to read: times, hints, section labels.
	FontCaption float32 = 11
	// FontLabel is secondary text: descriptions, chips, small buttons, code.
	FontLabel float32 = 12
	// FontBody is the app's text: rows, menus, buttons, fields.
	FontBody float32 = 13
	// FontReading is text to read at length: messages, documents. In a chat it
	// follows the person's own size (ScaledDocFont).
	FontReading float32 = 14
	// FontHeading is the title of a card, a dialog, a group.
	FontHeading float32 = 15
	// FontTitle is the title of a page.
	FontTitle float32 = 17
	// FontDisplay is a greeting, a figure, the title of an empty screen.
	FontDisplay float32 = 22
	// FontFigure is the one number a screen is about: a pairing code, a total.
	FontFigure float32 = 30
)

const (
	WeightRegular = 400
	// WeightMedium marks what can be pressed or stands out in a line.
	WeightMedium = 500
	// WeightStrong is a title.
	WeightStrong = 600
)

// Smaller is the size one step under a size, for the lesser half of a pair: a
// card's hint under its text, whatever size that text has.
func Smaller(size float32) float32 { return max(FontMicro, size-1) }

// Larger is the size one step over a size.
func Larger(size float32) float32 { return size + 1 }

// Size is how wide and high a text laid out is (ui.ShapeText).
func Size(l *ui.TextLayout) (w, h float32) { return l.Width, l.Height }
