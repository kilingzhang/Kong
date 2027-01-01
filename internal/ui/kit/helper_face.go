package kit

import (
	"cmp"
	"hash/fnv"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/live"
)

// A helper is what works for a chat. It has a character, picked from its seed,
// so it is the same one in the chat, in the list of helpers and on its own
// page, on every device (DESIGN.md 5.2).

// HelperSeed is the seed of a helper by its session.
func HelperSeed(s *agentproto.Session) string {
	_, own := SplitServerEntityID(s.ID)
	if !s.IsSubagent() {
		return own
	}
	id := ""
	if m := s.ProviderSubagent; m != nil {
		id = ownHelperID(m.SubagentID)
	}
	return cmp.Or(id, strings.TrimSpace(s.ActiveNativeThreadID()), own)
}

// SubagentSeed is the seed of an engine's subagent whose session is not known
// here, the same as the one by its session.
func SubagentSeed(m agentproto.SubagentStateMeta) string {
	_, own := SplitServerEntityID(m.SessionID)
	return cmp.Or(ownHelperID(m.SubagentID), strings.TrimSpace(m.ThreadID), own)
}

// ownHelperID leaves out the engine in front of a subagent's ID, which its
// thread's ID does not have.
func ownHelperID(id string) string {
	id = strings.TrimSpace(id)
	if _, own, ok := strings.Cut(id, ":"); ok {
		return own
	}
	return id
}

// HelperLook is the character of a helper. None is red, which says that
// something failed.
func HelperLook(seed string) agentproto.BotAvatar {
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed))
	n := h.Sum64()
	// The low bits of neighboring IDs are too much alike.
	n ^= n >> 32
	shapes := agentproto.BotAvatarShapes
	colors := slices.DeleteFunc(slices.Clone(agentproto.BotAvatarColors), func(color string) bool { return color == "red" })
	return agentproto.BotAvatar{
		Shape: shapes[n%uint64(len(shapes))],
		Color: colors[n/uint64(len(shapes))%uint64(len(colors))],
	}
}

// RenderHelperFace draws a helper by how it stands: dots over its head while it
// works, an exclamation mark while it waits for the user, at rest otherwise. It
// moves only while it works or waits.
func RenderHelperFace(seed string, status func() string, size float32) ui.Element {
	return ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true)).Children(func() {
		live.From(func() pixelart.BotMood {
			switch now := status(); {
			case now == agentproto.SubagentStatusWaiting:
				return pixelart.BotNeedsYou
			case agentproto.IsSubagentActiveStatus(now):
				return pixelart.BotThinking
			}
			return pixelart.BotAtRest
		}, func(mood pixelart.BotMood) {
			RenderHiveFace(BotFace{BotAvatar: HelperLook(seed), Mood: mood, ID: seed, Still: mood == pixelart.BotAtRest}, size)
		})
	})
}
