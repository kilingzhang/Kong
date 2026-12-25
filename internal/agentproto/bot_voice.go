package agentproto

import (
	"slices"
	"strings"
)

// When a bot answers with its voice.
const (
	BotVoiceOff     = "off"
	BotVoiceInbound = "inbound" // in answer to a voice message; the usual
	BotVoiceAlways  = "always"  // whenever a message can be read aloud
	BotVoiceSmart   = "smart"   // in answer to a voice message, and when it fits
)

// BotVoiceSettings lists the settings, in picker order.
var BotVoiceSettings = []string{BotVoiceOff, BotVoiceInbound, BotVoiceSmart, BotVoiceAlways}

// BotVoiceDir holds what a bot said aloud.
const BotVoiceDir = "voice"

// VoiceNotePrefix begins the file name of a voice message recorded in Kong.
const VoiceNotePrefix = "voice-"

// Speaks is when the bot answers with its voice.
func (b Bot) Speaks() string {
	if slices.Contains(BotVoiceSettings, b.Voice) {
		return b.Voice
	}
	return BotVoiceInbound
}

// BotSpoken is something a bot said aloud: the detail of a bot_voice event, and
// the answer of the tool. File is in the bot's folder and Path is where that is
// on its computer.
type BotSpoken struct {
	File       string `json:"file"`
	Path       string `json:"path"`
	DurationMs int64  `json:"duration_ms"`
	Levels     []int  `json:"levels,omitempty"` // how loud along the way, 0 to 100
	// Words is what it says, "" where the message it reads stands above it.
	Words string `json:"words,omitempty"`
}

// HasVoiceNote reports a message with a voice message recorded in Kong.
func HasVoiceNote(media []MediaInput) bool {
	return slices.ContainsFunc(media, IsVoiceNote)
}

// IsVoiceNote reports a voice message recorded in Kong, and no other audio file.
func IsVoiceNote(m MediaInput) bool {
	if m.Kind != MediaKindLocalAudio && m.Kind != MediaKindAudio {
		return false
	}
	name := m.Name
	if name == "" {
		name = m.Path[strings.LastIndexAny(m.Path, `/\\`)+1:]
	}
	return strings.HasPrefix(name, VoiceNotePrefix)
}
