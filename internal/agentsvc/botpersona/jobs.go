package botpersona

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What a job is told that a Bot gave to a session of its own, and what of its
// last message the user gets. Alma's texts (personal/texts.go, policy.go).

const doneMeans = `Done means done the way the user counts it, not the way the chat says it. For code: the change is committed and merged into the main branch (a PR it opened is merged by it, not left open; a branch is not the end), and, when the user ships their work or the task said so, released and the release checked to have worked. Follow any rule the user gave in the conversation about what finishing means. Don't stop at a plan, a branch or an open PR when finishing is yours to do.`

// Job is what every turn of a job is told. talk is the file with the
// conversation it came from, "" without one.
func Job(name, talk string) string {
	lines := []string{
		name + " started this session from the conversation with the user. Work on your own until it is done; nobody is watching this session.",
		doneMeans,
		fmt.Sprintf("%s wrote the messages here, not the user: only words they quote as the user's are the user's. A choice in them the user did not make is %s's judgement, not the user's rule; never save it as the user's preference, rule or memory.", name, name),
		"Your last message is your conclusion, and it is texted to the user exactly as you write it. So write it to them, in their language, the way a friend would: the result first, then what they have to know or decide, and nothing about how you worked. When there is nothing they would want to know, reply exactly \"(no output)\".",
		"Only if it runs long and you reach a real milestone the user would want to hear about (found the options, hit a blocker), call bot_progress with one short line. It is texted to them as is, so write it like your last message. At most once or twice; never for routine steps.",
	}
	if talk != "" {
		lines = append(lines, "The conversation this came from is saved at "+talk+" (Markdown, oldest first, latest at the end). It is context only: when the request refers back to something, read what you need of it yourself, e.g. `tail -n 80 '"+talk+"'` or grep it. Other work and topics in it are not part of this task.")
	}
	return strings.Join(lines, "\n")
}

var (
	blankLines  = regexp.MustCompile(`\n\s*\n`)
	headingOnly = regexp.MustCompile(`^(#{1,6}\s[^\n]*|[-*_]{3,})$`)
	sentenceEnd = regexp.MustCompile(`[.!?](?:["'”’)\]]*)\s|[。！？](?:["'”’」』）]*)`)
)

// ReportOf is what the user gets of a job's last message: all of it, without
// headings at the top. One over limit is cut after a paragraph, or else after
// a sentence.
func ReportOf(text string, limit int) string {
	var parts []string
	for _, p := range blankLines.Split(strings.TrimSpace(strings.ReplaceAll(text, "\r", "")), -1) {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	first := 0
	for first < len(parts) && headingOnly.MatchString(parts[first]) {
		first++
	}
	if first == len(parts) {
		first = 0
	}
	body := strings.Join(parts[first:], "\n\n")
	if utf8.RuneCountInString(body) <= limit {
		return body
	}
	room := string([]rune(body)[:max(0, limit-3)])
	if i := strings.LastIndex(room, "\n\n"); i > len(room)/2 {
		return strings.TrimRightFunc(room[:i], unicode.IsSpace) + "\n\n…"
	}
	if ends := sentenceEnd.FindAllStringIndex(room, -1); len(ends) > 0 && ends[len(ends)-1][1] > len(room)/2 {
		return strings.TrimRightFunc(room[:ends[len(ends)-1][1]], unicode.IsSpace) + " …"
	}
	return strings.TrimRightFunc(room, unicode.IsSpace) + "…"
}
