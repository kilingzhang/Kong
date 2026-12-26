package kit

import (
	"math"
	"sync"
	"time"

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

func (f BotFace) character(c *ui.Context, size float32) pixelart.BotCharacter {
	t := c.Theme()
	// A bot at rest moves only in the window the user looks at, so an idle
	// Kong draws nothing.
	still := f.Still || MotionContextDisabled(c) || c.WindowHidden() ||
		(f.Mood == pixelart.BotAtRest || !f.RestAt.IsZero()) && !c.WindowActive()
	return pixelart.BotCharacter{
		Shape: f.Shape, Color: f.Color, Picture: f.picture(), Size: size, Mood: f.Mood, Since: f.Since,
		Seed: f.ID, Signal: Colors(t.Dark).Accent, Dark: t.Dark, Still: still, RestAt: f.RestAt,
	}
}

// RenderBotFace draws a bot's character by itself in a size x size box.
func RenderBotFace(c *ui.Context, f BotFace, size float32) ui.Element {
	return pixelart.RenderBotCharacter(c, f.character(c, size))
}

// RenderBotPicture draws a bot's picture: its character on a tile of its
// color, or the uploaded picture over the whole tile.
func RenderBotPicture(c *ui.Context, f BotFace, side float32) ui.Element {
	dark := c.Theme().Dark
	tint := float32(.12)
	if dark {
		tint = .15
	}
	tile := ui.Box(c).Size(side, side).Radius(BotPictureRadius(side)).Center().Shrink(0)
	ch := f.character(c, float32(math.Round(float64(side)*.64/9))*9)
	if ch.Picture == nil {
		tile.Background(pixelart.BotInk(f.Color, dark).Alpha(tint))
	}
	tile.Children(func() {
		if ch.Picture != nil {
			img := ui.Image(c, ch.Picture).Absolute().Left(0).Top(0).Size(side, side).Radius(BotPictureRadius(side)).Fit(ui.Cover)
			if f.Mood == pixelart.BotAsleep {
				img.Opacity(.42)
			}
			ch.MarksOnly = true
		}
		pixelart.RenderBotCharacter(c, ch)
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
func RenderUserPicture(c *ui.Context, u UserPicture, side float32) ui.Element {
	p := Colors(c.Theme().Dark)
	tile := ui.Box(c).Size(side, side).Radius(BotPictureRadius(side)).Center().Shrink(0).Background(p.Text.Alpha(.08))
	tile.Children(func() {
		if img := decodedPicture(u.Hash, u.Data); img != nil {
			ui.Image(c, img).Absolute().Left(0).Top(0).Size(side, side).Radius(BotPictureRadius(side)).Fit(ui.Cover)
			// A pale picture keeps its edge on a pale page.
			tile.DrawOver(func(pt *ui.Painter, r ui.Rect) { pt.Stroke(r, p.Text.Alpha(.1), BotPictureRadius(side), .75) })
		} else if !u.Loading {
			PersonIcon.DrawView(c, side*.56, p.Muted, 0, true)
		}
	})
	return tile
}

// BotPictureRadius is the corner of a bot's picture.
func BotPictureRadius(side float32) float32 { return float32(math.Round(float64(side) * .31)) }
