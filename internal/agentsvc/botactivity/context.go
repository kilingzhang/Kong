//go:build !ios && !android

package botactivity

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botmemory"
)

const (
	// RelevantFor is how far back a span may be to matter to a message.
	RelevantFor = 24 * time.Hour
	// GreetingFor is how far back a greeting may refer to.
	GreetingFor      = 48 * time.Hour
	maxRelevant      = 3
	maxRelevantRunes = 800
	leastMessage     = 4 // runes, for a message to be about something
	maxGreeting      = 30
	maxGreetingRunes = 900
	greetingSessions = 5
)

var greetings = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^(hi+|hello+|hey+|yo+|sup|hola|halo|howdy|aloha)[\s!.,~?]*$`),
	regexp.MustCompile(`(?i)^(good\s+(morning|afternoon|evening|night)|morning|afternoon|evening)[\s!.,~?]*$`),
	// Hello in Chinese, Japanese, and Korean.
	regexp.MustCompile(`^(\x{4f60}\x{597d}|\x{60a8}\x{597d}|\x{55e8}|\x{54c8}\x{55bd}|\x{54c8}\x{7f57}|\x{65e9}|\x{65e9}\x{554a}|\x{65e9}\x{5b89}|\x{65e9}\x{4e0a}\x{597d}|\x{4e2d}\x{5348}\x{597d}|\x{4e0b}\x{5348}\x{597d}|\x{665a}\x{4e0a}\x{597d}|\x{665a}\x{5b89}|\x{5582}|\x{55b5}|\x{5728}\x{5417}|\x{5728}\x{4e0d})[\s!?\x{3002}\x{ff0c}\x{ff01}\x{ff1f}~]*$`),
	regexp.MustCompile(`^(\x{304a}\x{306f}\x{3088}\x{3046}|\x{3053}\x{3093}\x{306b}\x{3061}\x{306f}|\x{3053}\x{3093}\x{3070}\x{3093}\x{306f}|\x{3084}\x{3042}|\x{3082}\x{3057}\x{3082}\x{3057}|\x{30cf}\x{30ed}\x{30fc})[\s!?\x{3002}\x{3001}~]*$`),
	regexp.MustCompile(`^(\x{c548}\x{b155}|\x{c548}\x{b155}\x{d558}\x{c138}\x{c694})[\s!?~]*$`),
}

// IsGreeting says that a message is a hello and nothing else.
func IsGreeting(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > maxGreeting {
		return false
	}
	return slices.ContainsFunc(greetings, func(re *regexp.Regexp) bool { return re.MatchString(text) })
}

// Relevant is what the user did in the last day that a message seems to be
// about, empty when nothing is.
func Relevant(message string, sessions []agentproto.ActivitySession, now time.Time) string {
	if len([]rune(strings.TrimSpace(message))) < leastMessage {
		return ""
	}
	about := make([]botmemory.Memory, 0, len(sessions))
	for _, s := range sessions {
		if s.Status == agentproto.ActivityAnalyzed && now.Sub(time.UnixMilli(s.EndMs)) <= RelevantFor {
			about = append(about, botmemory.Memory{ID: s.ID, Content: aboutWords(s)})
		}
	}
	found := botmemory.Rank(message, about)
	lines := []string{"What they did on screen lately that this may be about:"}
	for _, m := range found[:min(len(found), maxRelevant)] {
		s := sessions[slices.IndexFunc(sessions, func(s agentproto.ActivitySession) bool { return s.ID == m.ID })]
		project := ""
		if s.Project != "" {
			project = " [" + s.Project + "]"
		}
		lines = append(lines, fmt.Sprintf("- %s ago, for %s: %s%s. %s", rough(now.Sub(time.UnixMilli(s.StartMs))), rough(spanTime(s.ActivitySpan)), s.Title, project, agentproto.TruncateRunes(s.Description, 160)))
	}
	if len(lines) == 1 {
		return ""
	}
	return agentproto.TruncateRunes(strings.Join(lines, "\n"), maxRelevantRunes)
}

// aboutWords is what a span was about, to find it by.
func aboutWords(s agentproto.ActivitySession) string {
	e := s.Entities
	parts := slices.Concat([]string{s.Title, s.Description, s.Project}, s.Topics, s.Highlights, e.Identifiers, e.Repos, e.Versions, e.Events, e.Decisions)
	for _, r := range slices.Concat(e.PRs, e.Issues) {
		parts = append(parts, r.Label)
	}
	for _, p := range e.People {
		parts = append(parts, p.Handle, p.Name)
	}
	return strings.Join(parts, "\n")
}

func rough(d time.Duration) string {
	m := int(d.Round(time.Minute).Minutes())
	switch {
	case m < 1:
		return "a moment"
	case m < 60:
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh", int(d.Round(time.Hour).Hours()))
}

const greetingHint = `The user just said hello and nothing else. They are not asking for help. Make your reply feel like a friend who knows what they have been doing:
1. Refer to at least one specific thing from what they did above, by name: a project, an app, a topic, or what they just finished.
2. Never say "How can I help?", "What can I do for you?", or anything like it.
3. One or two sentences, warm and natural. No lists, and no asking what they need.
4. Do not recap what they did. Pick one thread and react to it: be curious, tease them, or ask whether they are still on it.`

// Greeting is what a reply to a hello can refer to, empty when the user did
// nothing lately.
func Greeting(sessions []agentproto.ActivitySession, now time.Time, zone *time.Location) string {
	text := digest(sessions, now, zone, GreetingFor, greetingSessions, false)
	if text == "" {
		return ""
	}
	return agentproto.TruncateRunes(text, maxGreetingRunes) + "\n" + greetingHint
}

// Digest is what the user did lately, session by session.
func Digest(sessions []agentproto.ActivitySession, now time.Time, zone *time.Location, back time.Duration, most int) string {
	if text := digest(sessions, now, zone, back, most, true); text != "" {
		return text
	}
	return "Nothing was recorded lately."
}

// digest reads sessions with the newest first.
func digest(sessions []agentproto.ActivitySession, now time.Time, zone *time.Location, back time.Duration, most int, full bool) string {
	y, m, d := now.In(zone).Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, zone).UnixMilli()
	var today time.Duration
	count := 0
	var apps []agentproto.ActivityApp
	var recent []string
	for _, s := range sessions {
		if s.StartMs >= midnight {
			today += spanTime(s.ActivitySpan)
			count++
			addApps(&apps, s.Apps)
		}
		start := time.UnixMilli(s.StartMs)
		if s.Status != agentproto.ActivityAnalyzed || len(recent) >= most || now.Sub(start) > back {
			continue
		}
		line := fmt.Sprintf("- %s ago, for %s: %s", rough(now.Sub(start)), rough(spanTime(s.ActivitySpan)), s.Title)
		desc := agentproto.TruncateRunes(s.Description, 140)
		if full {
			line, desc = fmt.Sprintf("- %s (%s, for %s, on %s) %s", s.ID, start.In(zone).Format("Mon 15:04"), rough(spanTime(s.ActivitySpan)), s.DeviceName, s.Title), s.Description
		}
		if desc != "" {
			line += ". " + desc
		}
		recent = append(recent, line)
	}
	if len(recent) == 0 && count == 0 {
		return ""
	}
	lines := []string{"What they did on screen lately:"}
	if count > 0 {
		lines = append(lines, fmt.Sprintf("- Today so far: %s in %d sessions, most in %s", rough(today), count, topApps(apps, 5)))
	}
	return strings.Join(append(lines, recent...), "\n")
}

func topApps(apps []agentproto.ActivityApp, most int) string {
	apps = slices.Clone(apps)
	slices.SortStableFunc(apps, func(a, b agentproto.ActivityApp) int { return int(b.Ms - a.Ms) })
	var out []string
	for _, a := range apps[:min(len(apps), most)] {
		out = append(out, fmt.Sprintf("%s (%s)", a.Name, rough(time.Duration(a.Ms)*time.Millisecond)))
	}
	return orNone(strings.Join(out, ", "))
}

// Found is a place where words were on the screen.
type Found struct {
	Session agentproto.ActivitySession
	Line    agentproto.ActivityLine
	Text    string // around the words
}

const foundAround = 160 // runes on each side

// Find looks for all the words of query in what the screen said, in the titles,
// and in the addresses of a span, and returns the first few places.
func Find(query string, s agentproto.ActivitySession, most int) []Found {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return nil
	}
	var out []Found
	for _, l := range slices.Concat(s.Words, s.Titles, s.Visits) {
		text := strings.TrimSpace(l.Text + "\n" + l.URL)
		low := strings.ToLower(text)
		if len(out) >= most || slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(low, w) }) {
			continue
		}
		at := len([]rune(low[:strings.Index(low, words[0])]))
		runes := []rune(text)
		from, to := min(max(at-foundAround, 0), len(runes)), min(at+foundAround, len(runes))
		around := strings.Join(strings.Fields(string(runes[from:to])), " ")
		if len(out) > 0 && out[len(out)-1].Text == around {
			continue
		}
		out = append(out, Found{Session: s, Line: l, Text: around})
	}
	return out
}
