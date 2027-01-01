package agentproto

import (
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"
	"unicode"
)

// roomNames name a room's members; a room takes one list, picked from its seed.
var roomNames = [][]string{
	{"Jade", "Opal", "Amber", "Onyx", "Pearl", "Ruby", "Topaz", "Garnet", "Beryl", "Coral"},
	{"Oak", "Pine", "Cedar", "Birch", "Maple", "Willow", "Aspen", "Elm", "Rowan", "Hazel"},
	{"Wren", "Finch", "Robin", "Heron", "Lark", "Swift", "Kite", "Crane", "Plover", "Tern"},
	{"Vega", "Lyra", "Orion", "Altair", "Deneb", "Rigel", "Sirius", "Mira", "Castor", "Spica"},
}

// RoomMemberNames are the names a room gives its members, in the order they
// come. The app shows them before the room is open, so both sides pick them
// from seed alone, which Room.NameSeed says. The list is shared: do not change
// it.
func RoomMemberNames(seed string) []string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	return roomNames[int(h.Sum32()%uint32(len(roomNames)))]
}

// NextRoomName is the first name of a room that none of taken has, or "" when
// they are all given.
func NextRoomName(seed string, taken []string) string {
	for _, name := range RoomMemberNames(seed) {
		if !hasName(taken, name) {
			return name
		}
	}
	return ""
}

func hasName(list []string, name string) bool {
	for _, have := range list {
		if strings.EqualFold(have, name) {
			return true
		}
	}
	return false
}

// NewRoomID makes a room's id from when it opens and a number that tells
// apart those of the same moment.
func NewRoomID(ms int64, n uint64) string { return fmt.Sprintf("room-%d-%d", ms, n) }

var roomIDForm = regexp.MustCompile(`^room-[0-9]{1,16}-[0-9]{1,20}$`)

// ValidRoomID reports an id made by NewRoomID: it names a branch and folders.
func ValidRoomID(id string) bool { return roomIDForm.MatchString(id) }

// RoomTitle names a room after its goal when the person gave no title: the
// goal's first phrase, cut on a word at about 32 characters. Kong calls no
// model for it.
func RoomTitle(goal string) string {
	t, _, _ := strings.Cut(strings.TrimSpace(goal), "\n")
	t = strings.TrimSpace(t)
	// A phrase ends at a full-width mark, or at an ASCII one followed by a
	// space: greet.py and 3.5 stay whole.
	for i, r := range t {
		end := strings.ContainsRune("。：；！？，", r)
		if !end && strings.ContainsRune(".:;!?,", r) {
			end = i+1 == len(t) || t[i+1] == ' '
		}
		if end && i > 0 {
			t = t[:i]
			break
		}
	}
	t = strings.TrimSpace(strings.TrimRight(t, " -–—"))
	const most = 32
	if r := []rune(t); len(r) > most {
		cut := string(r[:most])
		if i := strings.LastIndexByte(cut, ' '); i >= most/2 {
			cut = cut[:i]
		}
		t = strings.TrimSpace(cut) + "…"
	}
	// A sentence starts with a capital, but a name such as todo.json or
	// iPhone keeps its own case, and so does a word in a Chinese sentence,
	// which has no capitals ("done 命令…" names the command).
	hanzi := strings.IndexFunc(t, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
	if first, _, _ := strings.Cut(t, " "); !hanzi && !strings.ContainsAny(first, "./_-0123456789") && strings.ToLower(first) == first {
		if r := []rune(t); len(r) > 0 {
			t = strings.ToUpper(string(r[0])) + string(r[1:])
		}
	}
	return t
}
