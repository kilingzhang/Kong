package kit

import (
	"math"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
)

// BotFace is a bot's character: its built-in shape or the picture the user
// uploaded, and what it acts out.
type BotFace struct {
	agentproto.BotAvatar
	// Picture is the uploaded picture, nil until it has loaded.
	Picture []byte
	Mood    pixelart.BotMood
	// Since is when the mood BotDone began.
	Since time.Time
	// ID keeps several characters from blinking in step.
	ID string
	// Still draws the character without motion.
	Still bool
	// RestAt is when it stops moving, zero for never.
	RestAt time.Time
}

// BotMoodOf is the mood of a bot by its state.
func BotMoodOf(v agentproto.BotView, offline bool) pixelart.BotMood {
	switch {
	case offline:
		return pixelart.BotAsleep
	case v.NeedsUser():
		return pixelart.BotNeedsYou
	case v.State == agentproto.BotStateWorking:
		return pixelart.BotWorking
	}
	return pixelart.BotAtRest
}

// botPictures keeps decoded pictures by content hash, nil for one that does not decode.
var botPictures sync.Map

func (f BotFace) picture() ui.ImageSource { return decodedPicture(f.Image, f.Picture) }

// decodedPicture is nil for a picture that has not loaded or does not decode.
func decodedPicture(hash string, data []byte) ui.ImageSource {
	if hash == "" || len(data) == 0 {
		return nil
	}
	if img, ok := botPictures.Load(hash); ok {
		src, _ := img.(ui.ImageSource)
		return src
	}
	src, err := ui.DecodeImage(data)
	if err != nil {
		botPictures.Store(hash, nil)
		return nil
	}
	botPictures.Store(hash, src)
	return src
}

// shown is a picture for ui.Image.
func shown(src ui.ImageSource) func() ui.ImageSource {
	return func() ui.ImageSource { return src }
}

func (f BotFace) character(size float32) pixelart.BotCharacter {
	c := ui.Current()
	t := Theme()
	// A bot at rest moves only in the window the user looks at, so an idle
	// Kong draws nothing.
	resting := f.Still || MotionContextDisabled()
	still := func() bool {
		return resting || c.WindowHidden().Get() || (f.Mood == pixelart.BotAtRest || !f.RestAt.IsZero()) && !c.WindowActive().Get()
	}
	return pixelart.BotCharacter{
		Shape: f.Shape, Color: f.Color, Picture: f.picture(), Size: size, Mood: f.Mood, Since: f.Since,
		Seed: f.ID, Signal: WaitingColor(t.Dark), Dark: t.Dark, Still: still, RestAt: f.RestAt,
	}
}

// RenderBotFace draws a bot's character by itself in a size x size box.
func RenderBotFace(f BotFace, size float32) ui.Element {
	return pixelart.RenderBotCharacter(f.character(size))
}

// RenderBotPicture draws a bot's picture: its character on a tile of its
// color, or the uploaded picture over the whole tile.
func RenderBotPicture(f BotFace, side float32) ui.Element {
	dark := IsDark()
	tint := float32(.12)
	if dark {
		tint = .15
	}
	tile := ui.Box().Style(s.Width(side), s.Height(side), s.Radius(BotPictureRadius(side)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	ch := f.character(float32(math.Round(float64(side)*.64/9)) * 9)
	if ch.Picture == nil {
		tile.Style(s.Background(pixelart.BotInk(f.Color, dark).Alpha(tint)))
	}
	tile.Children(func() {
		if ch.Picture != nil {
			img := ui.Image(shown(ch.Picture)).Fit(ui.Cover).Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(side), s.Height(side), s.Radius(BotPictureRadius(side)))
			if f.Mood == pixelart.BotAsleep {
				img.Style(s.Opacity(.42))
			}
			ch.MarksOnly = true
		}
		pixelart.RenderBotCharacter(ch)
	})
	return tile
}

// UserPicture is how the user looks, wherever Kong shows who said or did
// something.
type UserPicture struct {
	agentproto.BotAvatarImage
	// Loading leaves the tile empty until it is known what to show.
	Loading bool
}

// RenderUserPicture draws the user's picture on a tile like a bot's, or a
// person when their account has none.
func RenderUserPicture(u UserPicture, side float32) ui.Element {
	p := Colors(IsDark())
	tile := ui.Box().Style(s.Width(side), s.Height(side), s.Radius(BotPictureRadius(side)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Text.Alpha(.08)))
	tile.Children(func() {
		if img := decodedPicture(u.Hash, u.Data); img != nil {
			ui.Image(shown(img)).Fit(ui.Cover).Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(side), s.Height(side), s.Radius(BotPictureRadius(side)))
			// A pale picture keeps its edge on a pale page.
			tile.DrawOver(func(pt *ui.Painter, r ui.Rect) { pt.Border(r, p.Text.Alpha(.1), .75, BotPictureRadius(side)) })
		} else if !u.Loading {
			PersonIcon.DrawView(side*.56, p.Muted, 0, true)
		}
	})
	return tile
}

// BotPictureRadius is the corner of a bot's picture.
func BotPictureRadius(side float32) float32 { return float32(math.Round(float64(side) * .31)) }
