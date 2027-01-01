package kit

import (
	"hash/fnv"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
)

// hiveColors are the members' colors in the order the members come. The first
// names of a hive are gems (Jade, Opal, Amber, Onyx, Pearl, Ruby, Topaz), and
// each wears a color that suits it.
var hiveColors = []string{"green", "violet", "amber", "slate", "pink", "red", "orange", "blue", "teal", "cyan"}

// HiveLooks are the characters of a hive's members, by their names in the
// order they came: the same ones on every device, and no two alike in a hive
// of up to ten. A character goes with its name, so it stays the same when
// somebody else is taken out before the hive starts.
func HiveLooks(seed string, names []string) []agentproto.BotAvatar {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	shapes := agentproto.BotAvatarShapes
	first := int(h.Sum32() % uint32(len(shapes)))
	given := agentproto.RoomMemberNames(seed)
	taken := make(map[int]bool, len(names))
	out := make([]agentproto.BotAvatar, 0, len(names))
	for _, name := range names {
		at := slices.IndexFunc(given, func(g string) bool { return strings.EqualFold(g, name) })
		if at < 0 || taken[at] {
			// A name of somebody's own, or a second one like it.
			for at = 0; taken[at]; at++ {
			}
		}
		taken[at] = true
		// Five has no factor in common with the number of shapes, so the steps
		// go through all of them before one comes again.
		out = append(out, agentproto.BotAvatar{Shape: shapes[(first+at*5)%len(shapes)], Color: hiveColors[at%len(hiveColors)]})
	}
	return out
}

// HiveInk is a member's color as text on the chat's page.
func HiveInk(look agentproto.BotAvatar, dark bool) s.Color {
	ink := pixelart.BotInk(look.Color, dark)
	if dark {
		return ink
	}
	// The character's own color is too pale for small text on white.
	return ink.Mix(Colors(false).Text, .28)
}

// RenderHiveFace draws a member of a hive: its character on a tile of its
// color, or the character by itself where a tile has no room.
func RenderHiveFace(f BotFace, size float32) ui.Element {
	if size >= 26 {
		return RenderBotPicture(f, size)
	}
	// A character has nine dots a side: it stays sharp at one and a half or
	// two points a dot.
	side := float32(13.5)
	if size >= 18 {
		side = 18
	}
	box := ui.Box().Style(s.Width(size), s.Height(size), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	box.Children(func() { RenderBotFace(f, side) })
	return box
}

// hiveFace is a member of a hive that is about to start, wherever it shows.
type hiveFace struct{ room, name string }

// HiveFaceFlight takes a member's character from the message box that starts
// the hive into the hive's picture, and back when it could not start.
func HiveFaceFlight(room, name string) *ui.Transition {
	return &ui.Transition{Position: true, Match: hiveFace{room, name}, Fly: true, ScaleContent: true, Animation: MotionSelectionGlideAnim(MotionContextMode())}
}

// hiveBox is the message box of a block, as a chat's and as a hive's.
type hiveBox struct{ block string }

// HiveBoxFlight takes the message box from where a chat has it to where the
// hive that starts in it does.
func HiveBoxFlight(block string) *ui.Transition {
	return &ui.Transition{Position: true, Size: true, Colors: true, Match: hiveBox{block}, Animation: MotionDisclosureAnimForMode(MotionContextMode())}
}

// HiveBoxSource marks a chat's message box as where HiveBoxFlight starts. The
// box itself follows its text as it is typed.
func HiveBoxSource(block string) *ui.Transition {
	return &ui.Transition{Colors: true, Match: hiveBox{block}, Animation: MotionDisclosureAnimForMode(MotionContextMode())}
}

// RenderHivePicture draws a hive as a group chat's picture: its first four
// members on one tile. The members of a hive that just started fly into it.
func RenderHivePicture(looks []agentproto.BotAvatar, side float32, flights ...*ui.Transition) ui.Element {
	p := Colors(IsDark())
	looks = looks[:min(len(looks), 4)]
	tile := ui.Box().Style(s.Width(side), s.Height(side), s.Radius(BotPictureRadius(side)), s.NoShrink(true), s.Background(p.Text.Alpha(.07)))
	face, gap := float32(9), float32(2)
	if side >= 34 {
		face, gap = 13.5, 1.5
	}
	if len(looks) == 0 {
		tile.Style(s.Align(s.Center), s.Justify(s.Center)).Children(func() { AgentCollabIcon.View(side*.55, p.Muted) })
		return tile
	}
	left, near := (side-2*face-gap)/2, (side-face)/2
	far := left + face + gap
	at := [][2]float32{{left, left}, {far, left}, {left, far}, {far, far}}
	switch len(looks) {
	case 1:
		at = [][2]float32{{near, near}}
	case 2:
		at = [][2]float32{{left, near}, {far, near}}
	case 3:
		at = [][2]float32{{near, left}, {left, far}, {far, far}}
	}
	tile.Children(func() {
		for i, look := range looks {
			box := ui.Box().Key(i).Style(s.Position(s.Absolute), s.Left(at[i][0]), s.Top(at[i][1]), s.Width(face), s.Height(face))
			if i < len(flights) {
				box.Style(ui.Animate(flights[i]))
			}
			box.Children(func() {
				RenderBotFace(BotFace{BotAvatar: look, Still: true}, face)
			})
		}
	})
	return tile
}
