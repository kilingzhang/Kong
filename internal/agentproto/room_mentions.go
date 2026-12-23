package agentproto

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// RoomMention is a member a message names with an @, and where in the message
// the "@name" stands.
type RoomMention struct {
	Member     string
	Start, End int
}

// RoomMentions finds the members text names with an @ by name or id, in order.
// A name ends where a Latin name could not go on, so "@Jade看看" names Jade and
// "jade@example.com" nobody.
func RoomMentions(text string, members []RoomMember) []RoomMention {
	var out []RoomMention
	for at := 0; at < len(text); at++ {
		if text[at] != '@' || !MentionStarts(text, at) {
			continue
		}
		best := RoomMention{}
		for _, m := range members {
			if m.Left {
				continue
			}
			for _, name := range []string{m.Name, m.ID} {
				if end := at + 1 + len(name); end > best.End && namedAt(text, at+1, name) {
					best = RoomMention{Member: m.ID, Start: at, End: end}
				}
			}
		}
		if best.End > 0 {
			out = append(out, best)
			at = best.End - 1
		}
	}
	return out
}

// MentionedMembers are the members text names with an @, each once.
func MentionedMembers(text string, members []RoomMember) []string {
	var out []string
	for _, m := range RoomMentions(text, members) {
		if !slices.Contains(out, m.Member) {
			out = append(out, m.Member)
		}
	}
	return out
}

// MentionStarts reports whether the @ at text[at] can begin a mention: it does
// not stand inside a Latin word, as in an email address.
func MentionStarts(text string, at int) bool {
	return at == 0 || !latinNameByte(text[at-1])
}

// namedAt reports whether name stands in text at from, and ends there.
func namedAt(text string, from int, name string) bool {
	end := from + len(name)
	if name == "" || end > len(text) || !utf8.RuneStart(text[from]) || !strings.EqualFold(text[from:end], name) {
		return false
	}
	return end == len(text) || !latinNameByte(text[end])
}

func latinNameByte(b byte) bool {
	return b == '_' || b == '-' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}
