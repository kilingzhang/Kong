package chat

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// messagePictures are the pictures of one sent message. They stand together
// above its words, wherever in the text they were put.
type messagePictures struct {
	items []agentproto.MediaInput
	// places finds a picture in items by its AgentMediaDedupKey.
	places map[string]int
	// marked reports that the words are about pictures at their place, as in
	// "compare A with B". The text then keeps a small mark for each of them.
	marked bool
	// cut reports that the text has none of its pictures left.
	cut bool
	// words is the text without the pictures that need no mark in it.
	words string
	// comment is the note on a picture that has no mark.
	comment string
	// first reports that a picture was cut from before the words.
	first bool
}

func isPictureMedia(m agentproto.MediaInput) bool {
	return m.Kind == agentproto.MediaKindLocalImage || m.Kind == agentproto.MediaKindImage
}

// collectMessagePictures takes the pictures out of text, and adds those
// attached beside it.
func collectMessagePictures(text string, attached []agentproto.MediaInput) *messagePictures {
	pics := &messagePictures{places: make(map[string]int), words: text}
	add := func(m agentproto.MediaInput) {
		key, ok := AgentMediaDedupKey(m)
		if !ok {
			return
		}
		if _, dup := pics.places[key]; dup {
			return
		}
		pics.places[key] = len(pics.items)
		pics.items = append(pics.items, m)
	}

	var before, between, after int
	commented := false
	matches := citpkg.Collect(text)
	for i, match := range matches {
		m, ok := AgentCitationToMedia(match.Citation)
		if !ok || !isPictureMedia(m) {
			continue
		}
		add(m)
		if comment := strings.TrimSpace(citpkg.Comment(match.Citation)); comment != "" {
			commented = true
			pics.comment = comment
		}
		switch {
		case !wordsAround(text, matches[:i], 0, match.Start):
			before++
		case !wordsAround(text, matches[i+1:], match.End, len(text)):
			after++
		default:
			between++
		}
	}
	for _, m := range attached {
		add(m)
	}
	if before+between+after == 0 {
		return pics
	}
	pics.marked = between > 0 || before > 0 && after > 0 || commented && len(pics.items) > 1
	if pics.marked {
		pics.comment = ""
		return pics
	}
	pics.cut, pics.first = true, before > 0
	pics.words = withoutPictures(text)
	return pics
}

// wordsAround reports whether text[from:to] says anything besides the files
// and pictures among matches.
func wordsAround(text string, matches []citpkg.Match, from, to int) bool {
	for _, match := range matches {
		if strings.TrimSpace(text[from:match.Start]) != "" || !match.Citation.IsFile() {
			return true
		}
		from = match.End
	}
	return strings.TrimSpace(text[from:to]) != ""
}

// withoutPictures cuts the pictures out of text, with the space that set them
// off.
func withoutPictures(text string) string {
	matches := citpkg.Collect(text)
	for i := len(matches) - 1; i >= 0; i-- {
		if m, ok := AgentCitationToMedia(matches[i].Citation); !ok || !isPictureMedia(m) {
			continue
		}
		head := strings.TrimRight(text[:matches[i].Start], " \t")
		tail := strings.TrimLeft(text[matches[i].End:], " \t")
		if head != "" && tail != "" && !strings.HasSuffix(head, "\n") && !strings.HasPrefix(tail, "\n") {
			head += " "
		}
		text = head + tail
	}
	return strings.TrimSpace(text)
}

// place finds the picture that a citation in the text stands for.
func (pics *messagePictures) place(m agentproto.MediaInput) (int, bool) {
	if pics == nil || !isPictureMedia(m) {
		return 0, false
	}
	key, ok := AgentMediaDedupKey(m)
	if !ok {
		return 0, false
	}
	i, ok := pics.places[key]
	return i, ok
}

// numbered reports that the pictures carry numbers, which the marks in the
// text repeat.
func (pics *messagePictures) numbered() bool {
	return pics != nil && pics.marked && len(pics.items) > 1
}

// label names picture i, with its number when it has one.
func (pics *messagePictures) label(tx locales.Messages, i int) string {
	name := AgentMediaDisplayName(tx, pics.items[i])
	if pics.numbered() {
		return name + " " + strconv.Itoa(i+1)
	}
	return name
}

// pictureServer returns the computer that has a picture of the message at
// location. It can be the agent's, with the project on another one.
func (a *Controller) pictureServer(location UserMessageLocation, m agentproto.MediaInput) string {
	if m.Path == "" || location.BlockID == "" {
		return location.ServerID
	}
	return a.FileServerID(location.BlockID, m.Path)
}

// openMessagePicture previews picture i, the others a scroll away.
func (a *Controller) openMessagePicture(location UserMessageLocation, pics *messagePictures, tx locales.Messages, i int) {
	location.ServerID = a.pictureServer(location, pics.items[i])
	labels := make([]string, len(pics.items))
	for j := range pics.items {
		labels[j] = pics.label(tx, j)
	}
	a.Host.PreviewImagesAt(location, pics.items, labels, i)
}

const pictureGap = float32(6)

// pictureTiles returns the size of a tile and how many stand in a row, for n
// pictures in a bubble with room for width.
func pictureTiles(n int, width float32) (w, h float32, columns int) {
	largest := float32(156)
	switch {
	case n == 2 || n == 4:
		columns = 2
	case n <= 6 || n == 9 || width < 400:
		columns, largest = 3, 132
	default:
		columns, largest = 4, 108
	}
	w = (width - pictureGap*float32(columns-1)) / float32(columns)
	w = float32(int(max(56, min(largest, w))))
	return w, float32(int(w * 3 / 4)), columns
}

// singlePictureTile returns the size of the only picture of a message: its own
// shape, as long as that is neither a sliver nor taller than a few lines.
func singlePictureTile(pictureW, pictureH int, width float32) (w, h float32) {
	maxW, maxH := min(float32(320), width), float32(220)
	if pictureW <= 0 || pictureH <= 0 {
		return min(200, maxW), 140
	}
	w, h = float32(pictureW), float32(pictureH)
	scale := min(1, maxW/w, maxH/h)
	return float32(int(max(72, w*scale))), float32(int(max(56, h*scale)))
}

// messagePictureRoom is how wide the pictures of a message can be: what its
// bubble has inside, of the column that the pane's messages stand in.
func messagePictureRoom(c *ui.Context, pv *PaneView) float32 {
	const widest, bubble, padding = 428, 0.8, 34 // and its border
	if pv == nil {
		return widest
	}
	column := pv.MdLayout.ChatColHandle.Bounds(c).W
	if column <= 1 { // before the first frame
		column = pv.MdLayout.ChatViewportBounds.W - 40
	}
	if column <= 0 {
		return widest
	}
	return max(180, min(widest, column*bubble-padding))
}

// renderUserFileComment shows the note on a file or picture of a message.
func (a *Controller) renderUserFileComment(c *ui.Context, p kit.Palette, tones kit.AgentTones, key, comment string) {
	ui.Row(c.Key("user-file-comment-"+key)).FillWidth().MinWidth(0).
		Gap(7).AlignItems(ui.Stretch).Padding(0, 3, 2, 3).Children(func() {
		ui.Box(c).Width(2).Radius(1).Background(p.Accent.Alpha(0.38)).Shrink(0)
		ui.Text(c, comment).FontSize(a.Host.ContentFontSize()).
			LineHeight(a.Host.ProseLineHeight()).TextColor(tones.Secondary).
			FillWidth().MinWidth(0)
	})
}
