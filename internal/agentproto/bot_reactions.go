package agentproto

import (
	"errors"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
)

// The emoji a user puts on messages of a Bot's chat, theirs or the Bot's. As
// in Alma (messageReactions.ts), a message carries up to twelve, and taking one
// back or putting it there twice changes nothing more.

// QuickReactions are the ones to pick from.
var QuickReactions = []string{"👍", "❤️", "😂", "🎉", "🔥", "👀"}

const (
	maxReactionsOnMessage = 12
	maxReactedMessages    = 200 // the oldest go first
)

// BotReaction is what the user put on one message.
type BotReaction struct {
	Message string   `json:"message"` // a ReactionKey
	Emoji   []string `json:"emoji"`
}

// BotReactInput puts an emoji on a message, or takes it back.
type BotReactInput struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	Emoji   string `json:"emoji"`
	Remove  bool   `json:"remove,omitempty"`
}

// ReactionKey names a message by its turn, who wrote it, and what it says: the
// IDs of messages are not the same on every device.
func ReactionKey(turnID string, byUser bool, text string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(strings.Fields(text), " ")))
	who := "b"
	if byUser {
		who = "u"
	}
	return turnID + ":" + who + ":" + strconv.FormatUint(h.Sum64(), 36)
}

// ReactionsOn are the emoji on a message.
func ReactionsOn(all []BotReaction, message string) []string {
	if i := slices.IndexFunc(all, func(r BotReaction) bool { return r.Message == message }); i >= 0 {
		return all[i].Emoji
	}
	return nil
}

// ApplyReaction is all with one emoji put on a message or taken back.
func ApplyReaction(all []BotReaction, in BotReactInput) ([]BotReaction, error) {
	if in.Message == "" || len(in.Message) > 200 {
		return all, errors.New("name a message")
	}
	if !IsReactionEmoji(in.Emoji) {
		return all, errors.New("give one emoji and nothing else")
	}
	on := ReactionsOn(all, in.Message)
	if slices.Contains(on, in.Emoji) != in.Remove {
		return all, nil
	}
	if in.Remove {
		on = slices.DeleteFunc(slices.Clone(on), func(e string) bool { return e == in.Emoji })
	} else if len(on) >= maxReactionsOnMessage {
		return all, errors.New("this message has as many reactions as it can carry")
	} else {
		on = append(slices.Clone(on), in.Emoji)
	}
	out := slices.Clone(all)
	i := slices.IndexFunc(out, func(r BotReaction) bool { return r.Message == in.Message })
	switch {
	case i < 0:
		out = append(out, BotReaction{Message: in.Message, Emoji: on})
	case len(on) == 0:
		out = slices.Delete(out, i, i+1)
	default:
		out[i].Emoji = on
	}
	return out[max(0, len(out)-maxReactedMessages):], nil
}
