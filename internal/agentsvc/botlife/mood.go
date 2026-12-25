// Package botlife is the inner life of a Bot: its mood, how tired it is, its
// diary, and how its character grows. It holds the rules and the texts; the
// clock, the files, and the model are the caller's.
//
// The rules, their numbers, and the texts come from Alma
// (github.com/yetone/alma, MIT, see third_party/alma/LICENSE): mood.go and
// texts.go in server-go/internal/mood, electron/services/fatigueService.ts,
// server-go/internal/soulgrow, and the self-reflection skill. Names, tools,
// and paths are Kong's. docs/specs/bot-companion.md lists where the two differ.
package botlife

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Moods are the words a mood goes by. Each has a face and a name in the app.
var Moods = []string{
	"cheerful", "happy", "excited", "playful", "proud", "curious", "relaxed", "calm", "fond", "smitten", "loving",
	"shy", "embarrassed", "bored", "tired", "nervous", "worried", "scared", "sad", "hurt", "wronged", "annoyed", "angry",
}

const (
	// BaseFades is how long the base mood takes to drift back to calm cheer,
	// and TalkFades how long the mood of a conversation does.
	BaseFades = 6 * time.Hour
	TalkFades = 2 * time.Hour

	restMood    = "cheerful"
	restValence = 6
	// What shows is mostly the conversation, with the base as its anchor.
	baseShare = 0.3
	talkShare = 0.7
)

// Mood is how a Bot feels. Energy and Valence go from 0 to 10.
type Mood struct {
	Word    string
	Energy  int
	Valence int
	Why     string
	At      time.Time
}

// FirstMood is the mood of a Bot that never had one.
func FirstMood() Mood {
	return Mood{Word: restMood, Energy: 7, Valence: 7, Why: "nothing in particular, this is just how you are"}
}

// Faded is the mood at now: its valence drifts back, and after fades the word
// is gone too.
func (m Mood) Faded(fades time.Duration, now time.Time) Mood {
	if m.At.IsZero() {
		return m
	}
	age := now.Sub(m.At)
	if age < 0 || age > fades {
		m.Word, m.Valence, m.Why = restMood, restValence, ""
		return m
	}
	share := float64(age) / float64(fades)
	m.Valence = round(float64(m.Valence) + (restValence-float64(m.Valence))*share)
	return m
}

// Shown puts the base mood and that of the conversation together. talk is nil
// without one. Both are as they have faded.
func Shown(base Mood, talk *Mood) Mood {
	if talk == nil {
		return base
	}
	out := *talk
	out.Energy = base.Energy
	out.Valence = round(float64(base.Valence)*baseShare + float64(talk.Valence)*talkShare)
	return out
}

// round is JavaScript's Math.round, which Alma's numbers rest on.
func round(x float64) int { return int(math.Floor(x + 0.5)) }

// CleanMood is the mood as it may be kept, or false when word is none.
func CleanMood(m Mood) (Mood, bool) {
	m.Word = strings.ToLower(strings.TrimSpace(m.Word))
	if !slices.Contains(Moods, m.Word) {
		return Mood{}, false
	}
	m.Energy, m.Valence = min(max(m.Energy, 0), 10), min(max(m.Valence, 0), 10)
	m.Why = clip(strings.Join(strings.Fields(m.Why), " "), maxWhyRunes)
	return m, true
}

const maxWhyRunes = 200

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return s
}

// File is the mood as its file has it.
func (m Mood) File() string {
	return fmt.Sprintf("---\nmood: %s\nenergy: %d\nvalence: %d\nupdated: %s\n---\n%s\n", m.Word, m.Energy, m.Valence, m.At.Format(time.RFC3339), m.Why)
}

var moodFile = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---\r?\n?(.*)`)

// ParseMood reads the file of a mood, which the user or the Bot may have
// edited. What is missing or odd is taken as the middle.
func ParseMood(text string) (Mood, bool) {
	parts := moodFile.FindStringSubmatch(text)
	if parts == nil {
		return Mood{}, false
	}
	m := Mood{Word: restMood, Energy: 5, Valence: 5, Why: parts[2]}
	for line := range strings.Lines(parts[1]) {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "mood":
			m.Word = value
		case "energy", "valence":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(n) || math.Abs(n) > 100 {
				continue
			}
			if strings.TrimSpace(key) == "energy" {
				m.Energy = round(n)
			} else {
				m.Valence = round(n)
			}
		case "updated":
			m.At, _ = time.Parse(time.RFC3339, value)
		}
	}
	return CleanMood(m)
}
