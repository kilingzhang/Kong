// Package botvoice decides when a bot answers with its voice, takes a message
// apart for reading it aloud, and has the voice of the computer read it into a
// file. Modeled on Alma's spoken replies (docs/specs/bot-companion.md 4.8).
package botvoice

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"kong/internal/agentproto"
)

// Wants reports whether a message is spoken. ask is true when a model has to
// tell whether it fits.
func Wants(when string, answersVoice bool) (speak, ask bool) {
	switch {
	case when == agentproto.BotVoiceOff:
		return false, false
	case when == agentproto.BotVoiceAlways, answersVoice:
		return true, false
	}
	return false, when == agentproto.BotVoiceSmart
}

const (
	// maxSpoken is about a minute and a half. Longer ones are for reading.
	maxSpoken = 1_200
	// maxFits is how long a message may be to fit a voice message by itself.
	maxFits = 300
)

var (
	codeBlock  = regexp.MustCompile("(?m)^[ \\t]*(```|~~~)")
	listLine   = regexp.MustCompile(`(?m)^[ \t]*(?:[-*+•]|\d{1,3}[.)])[ \t]+\S`)
	headLine   = regexp.MustCompile(`(?m)^[ \t]{0,3}#{1,6}[ \t]+\S`)
	tableLine  = regexp.MustCompile(`(?m)^[ \t]*\|.*\|`)
	inlineCode = regexp.MustCompile("`([^`\\n]*)`")
	image      = regexp.MustCompile(`!\[[^\]\n]*\]\([^)\n]*\)`)
	link       = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\n]*\)`)
	bareURL    = regexp.MustCompile(`(?:https?://|www\.)\S+`)
	filePath   = regexp.MustCompile(`(?:^|\s)(?:~|[A-Za-z]:)?[\\/][^\s/\\]+[\\/]\S*`)
	commandish = regexp.MustCompile(`[{}<>|;=$\\]|\s--?[a-zA-Z]|\w\(|&&`)
	quoteMark  = regexp.MustCompile(`(?m)^[ \t]{0,3}>[ \t]?`)
	emphasis   = regexp.MustCompile(`\*\*|__|~~|\*`)
	htmlTag    = regexp.MustCompile(`</?[a-zA-Z][^>\n]*>`)
)

// Words is what to read aloud of a message. ok is false for one that is for the
// eyes: code, a list, a table, a heading, an address, or a long text.
func Words(message string) (words string, ok bool) {
	s := strings.ReplaceAll(message, "\r\n", "\n")
	s = image.ReplaceAllString(s, " ")
	for _, look := range []*regexp.Regexp{codeBlock, listLine, headLine, tableLine} {
		if look.MatchString(s) {
			return "", false
		}
	}
	for _, m := range inlineCode.FindAllStringSubmatch(s, -1) {
		if commandish.MatchString(m[1]) || strings.Count(strings.TrimSpace(m[1]), " ") > 2 {
			return "", false
		}
	}
	s = link.ReplaceAllString(s, "$1")
	if bareURL.MatchString(s) || filePath.MatchString(strings.ReplaceAll(s, "`", " ")) {
		return "", false
	}
	s = inlineCode.ReplaceAllString(s, "$1")
	s = emphasis.ReplaceAllString(htmlTag.ReplaceAllString(quoteMark.ReplaceAllString(s, ""), ""), "")
	s = strings.Map(func(r rune) rune {
		if unspeakable(r) {
			return -1
		}
		return r
	}, s)
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, l)
		}
	}
	s = strings.Join(lines, "\n")
	if utf8.RuneCountInString(s) > maxSpoken || !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return "", false
	}
	return s, true
}

// unspeakable reports an emoji or a part of one, which a voice would name.
func unspeakable(r rune) bool {
	return r >= 0x1F000 && r <= 0x1FAFF || r >= 0x2190 && r <= 0x2BFF || r >= 0xFE00 && r <= 0xFE0F || r == 0x200D || r == 0x20E3 || r >= 0xE0020 && r <= 0xE007F
}

// FitPrompt asks a small model whether a message fits a voice message, "" for
// one that is plainly too long.
func FitPrompt(name, words, before string) string {
	if utf8.RuneCountInString(words) > maxFits {
		return ""
	}
	if before != "" {
		before = "What was said before:\n" + before + "\n\n"
	}
	return `You decide whether a message in a private chat goes out as a VOICE message or as TEXT. Answer only VOICE or TEXT.

VOICE when:
- it is short and carries a feeling: a greeting, a reaction, an exclamation
- it is playful, funny, or warm
- it is one or two casual sentences
- it would feel more natural spoken than typed

TEXT when:
- it holds code, addresses, commands, numbers to keep, or technical matter
- it is longer than three sentences, or complex
- it is a formal or informative answer
- reading is more practical than listening

Between friends, lean towards VOICE for casual talk.

` + before + name + ` says: "` + words + `"

VOICE or TEXT?`
}

// Fits reads the answer to FitPrompt.
func Fits(answer string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimLeft(answer, " \t\n*\"'`")), "VOICE")
}

// HowTo is the part of the bot block about its voice. It stays the same as long
// as the setting does.
func HowTo(when string) string {
	how := map[string]string{
		agentproto.BotVoiceOff:     "They have switched your spoken replies off: only speak when they ask to hear you.",
		agentproto.BotVoiceInbound: "When they send you a voice message, Kong reads your reply out for them by itself.",
		agentproto.BotVoiceAlways:  "Kong reads every reply of yours out for them by itself.",
		agentproto.BotVoiceSmart:   "Kong reads your reply out by itself when they sent a voice message, or when it is short and warm.",
	}[when]
	return `Your voice:
You have one. ` + how + ` So never call bot_voice for a reply Kong reads out: they would hear it twice.
- Call bot_voice with action say when they ask to hear you, or to say one special thing aloud, like good night. Under 200 characters, the way people talk, no code and no lists. The chat shows your words with it, so do not write them again.
- When they ask you to talk more, or to stop talking, change it with action when.
- What they said in a voice message reaches you as text. It is what a computer heard, so guess kindly at odd words, and do not mention it.`
}
