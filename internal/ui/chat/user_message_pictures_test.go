package chat

import (
	"testing"

	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/locales"
)

func pictureInText(name, comment string) string {
	cit := citpkg.Citation{
		Version: citpkg.Version, Path: "/project/" + name, MediaKind: agentproto.MediaKindLocalImage, Name: name,
	}
	if comment != "" {
		cit.Comment = &comment
	}
	return citpkg.Serialize(cit)
}

func TestMessagePicturesLeaveTheTextTheyAreNotNeededIn(t *testing.T) {
	a, b := pictureInText("a.png", ""), pictureInText("b.png", "")
	log := citpkg.Serialize(citpkg.Citation{Version: citpkg.Version, Path: "/project/trace.log"})
	noted := pictureInText("a.png", "the button is cut off")
	beside := []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: "/project/c.png"}}

	for _, tc := range []struct {
		name, text string
		attached   []agentproto.MediaInput
		words      string
		pictures   int
		marked     bool
		first      bool
		comment    string
	}{
		{name: "before the words", text: a + " no preview here", words: "no preview here", pictures: 1, first: true},
		{name: "after the words", text: "no preview here " + a, words: "no preview here", pictures: 1},
		{name: "on lines of their own", text: a + "\n" + b + "\nfirst\n\n  second", words: "first\n\n  second", pictures: 2, first: true},
		{name: "alone", text: a + " " + b, words: "", pictures: 2, first: true},
		{name: "beside a file", text: log + " " + a + " check this", words: log + " check this", pictures: 1, first: true},
		{name: "with one attached", text: a + " and more", attached: beside, words: "and more", pictures: 2, first: true},
		{name: "with its note", text: noted + " fix it", words: "fix it", pictures: 1, first: true, comment: "the button is cut off"},
		{name: "none", text: "just words", words: "just words"},

		{name: "in a sentence", text: "compare " + a + " with " + b, words: "compare " + a + " with " + b, pictures: 2, marked: true},
		{name: "one in a sentence", text: "in " + a + " it is fine", words: "in " + a + " it is fine", pictures: 1, marked: true},
		{name: "at both ends", text: a + " is wrong, this is right " + b, words: a + " is wrong, this is right " + b, pictures: 2, marked: true},
		{name: "twice", text: a + " or rather " + a, words: a + " or rather " + a, pictures: 1, marked: true},
		{name: "a note on one of two", text: noted + " " + b + " fix it", words: noted + " " + b + " fix it", pictures: 2, marked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pics := collectMessagePictures(tc.text, tc.attached)
			if pics.words != tc.words {
				t.Errorf("words = %q, want %q", pics.words, tc.words)
			}
			if len(pics.items) != tc.pictures || pics.marked != tc.marked || pics.first != tc.first || pics.comment != tc.comment {
				t.Errorf("got %d pictures, marked %v, first %v, comment %q", len(pics.items), pics.marked, pics.first, pics.comment)
			}
		})
	}
}

func TestPictureTilesFitTheirBubble(t *testing.T) {
	for _, width := range []float32{180, 244, 330, 428} {
		for n := 2; n <= 12; n++ {
			w, h, columns := pictureTiles(n, width)
			if row := float32(columns)*w + float32(columns-1)*pictureGap; row > width || w < 48 || h < 36 {
				t.Errorf("%d pictures in %.0f: %d tiles of %.0f x %.0f take %.0f", n, width, columns, w, h, row)
			}
		}
		for _, size := range [][2]int{{1034, 250}, {3000, 2000}, {390, 844}, {4000, 60}, {16, 16}, {0, 0}} {
			if w, h := singlePictureTile(size[0], size[1], width); w > width || h > 220 || w < 72 || h < 56 {
				t.Errorf("a picture of %v in %.0f takes %.0f x %.0f", size, width, w, h)
			}
		}
	}
}

func TestPastedPictureKeepsItsNameAfterUpload(t *testing.T) {
	tx := locales.In("en")
	uploaded := agentproto.MediaInput{
		Kind: agentproto.MediaKindLocalImage, Name: "paste-1798654925069126000.png",
		Path: "/state/uploads/20261230/202612305e68a62f-paste-1798654925069126000.png",
	}
	if got := AgentMediaDisplayName(tx, uploaded); got != tx.AgentPastedImageLabel() {
		t.Errorf("an uploaded pasted picture is called %q", got)
	}
	uploaded.Name, uploaded.Path = "shot.png", "/state/uploads/20261230/202612305e68a62f-shot.png"
	if got := AgentMediaDisplayName(tx, uploaded); got != "shot.png" {
		t.Errorf("an uploaded file is called %q", got)
	}
}
