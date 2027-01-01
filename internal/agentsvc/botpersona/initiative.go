package botpersona

import (
	"regexp"
	"slices"
	"strings"
)

// What a Bot does on its own: looking after its user a few times a day, and
// seeing to what happens in their sessions. Kong gathers what is new and
// what the user did about it; these texts only say what the turn is for.

// ownTurnEnds says how a turn nobody asked for ends: with the tool that
// decides what the user hears, so that saying nothing is a decision and not a
// sentence about having nothing to say.
const ownTurnEnds = "Nobody asked for this turn. What you may do on your own, do it and bring the result instead of asking whether you should: an offer is only for what you may not. Looking after sessions, notes, and routines is upkeep and no news. End it with say: nothing, now, or later at a better moment. What you say now is texted to them: one or two short sentences, in the language you two use."

// Undecided is, with the text in place of %s, the hidden turn after one that
// nobody asked for ended with a text and without say.
const Undecided = `This is Kong, not the user. Your last turn, which nobody asked for, ended with this and without say, so they have not seen it:

%s

Decide now with say: nothing, now, or later. What you say now is texted to them as you write it: only what they need, without a word about this. Without say nothing is sent. Do nothing else in this turn.`

// UndecidedHelper is the same for a helper that answers nobody. What it ended
// with is its own last message.
const UndecidedHelper = `This is Kong, not the user. You ended without deciding what the user hears of this work, so they have not seen your last message.

Decide now with say: nothing, now, or later. What you say now is texted to them as you write it: the result, in their language, without a word about how you worked or about this. Without say nothing is sent. The work itself is done: do no more of it.`

// TooLong is, with the length and the limit in place of %d, what a helper
// hears whose answer to its Bot is longer than the Bot reads.
const TooLong = `This is Kong, not the user. Your answer has %d characters, and whoever gave you this work reads at most %d. The long version is kept. Write the answer again within that limit, complete in itself: the result, what follows from it, and what is open. Leave out how you worked. Do no more of the work.`

// ListCut follows a HEARTBEAT.md that is longer than a check-in is given.
const ListCut = "(Cut here: these are the first %d of its %d characters, and what comes after is looked at by nobody. It is your own list, so have a helper shorten it now, as upkeep: one line for each thing that is worth a look several times a day. What you learned belongs into your memory, work with a time of its own into a routine, and what is done goes. This is nothing to tell the user.)"

// OldBranches begins the list of the branches with work of the Bot's own that
// the user left where they are. A Bot is given each of them once.
const OldBranches = "Work you did for them of your own accord waits on these branches since two weeks, and they have not taken it. Unless something matters more today, say so in one message, once: what it was, and whether they want it merged or deleted. Kong does not remind you again."

// CheckIn is the hidden turn in which a Bot looks after its user. list says
// that its HEARTBEAT.md lists something, and asked that the user tapped its
// face to have it look now.
func CheckIn(list, asked bool) string {
	lines := []string{
		"Check in on the user the way a close friend who also handles things for them would. Ask yourself two things: what can you take further for them, and is there something to say? The conversation above holds what you promised to follow up on, the plans and deadlines they mentioned, and what worried them. What is new since your last look stands below, with what they did about it themselves.",
	}
	if list {
		lines = append(lines, "Your HEARTBEAT.md lists things to look at: see to what you may do on your own.")
	}
	if asked {
		return strings.Join(append(lines, "They gave you a pat on the head, which means both \"hey you\" and \"anything up?\", so always answer. React to the pat like yourself first. When something is worth saying, say it. When there is nothing, say something small and personal instead; one short sentence is plenty."), "\n")
	}
	return strings.Join(append(lines, ownTurnEnds), "\n")
}

// News is, with what happened in place of %s, the hidden turn for something
// that happened in the user's sessions and waits for them or failed.
const News = `This happened in the user's sessions. What they did about each since stands with it:
%s

It is yours to judge: leave it, give a helper work that takes it further, or tell them. ` + ownTurnEnds

// What an agent writes when it has nothing to say, in the languages Alma knows
// it from: alone, in brackets at the end of its thoughts, or in brackets with a
// stray token.
const quietWords = `(?:no output|nothing to report|heartbeat_ok|无输出|無輸出|没有输出|沒有輸出|无内容|出力なし)`

var quietReplies = []*regexp.Regexp{
	regexp.MustCompile("(?i)^[\\s\"'`*_“”「」『』(\\[（【]*" + quietWords + "[\\s\"'`*_“”「」『』)\\]）】.!。]*$"),
	regexp.MustCompile("(?i)[(（]\\s*" + quietWords + "\\s*[)）][\\s\"'`*_“”「」『』。.]*$"),
	regexp.MustCompile("(?i)^[\\s\"'`*_“”「」『』]*[(（]\\s*" + quietWords + "[^()（）\\n]{0,16}[)）][\\s\"'`*_“”「」『』。.]*$"),
	regexp.MustCompile(`(?i)^\s*HEARTBEAT_OK|HEARTBEAT_OK\s*$`),
}

// IsQuietReply reports a reply that only says there is nothing to say.
func IsQuietReply(text string) bool {
	return strings.TrimSpace(text) == "" || slices.ContainsFunc(quietReplies, func(re *regexp.Regexp) bool { return re.MatchString(text) })
}
