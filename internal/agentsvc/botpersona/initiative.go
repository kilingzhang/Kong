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
const ownTurnEnds = "Nobody asked for this turn. End it with say: nothing, now, or later at a better moment. What you say now is texted to them: one or two short sentences, in the language you two use."

// CheckIn is the hidden turn in which a Bot looks after its user. list says
// that its HEARTBEAT.md lists something, and asked that the user tapped its
// face to have it look now.
func CheckIn(list, asked bool) string {
	lines := []string{
		"Check in on the user the way a close friend who also handles things for them would. The conversation above holds what you promised to follow up on, the plans and deadlines they mentioned, and what worried them. What is new since your last look stands below, with what they did about it themselves.",
	}
	if list {
		lines = append(lines, "Your HEARTBEAT.md lists things to look at: see to what is safe to do without asking.")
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
