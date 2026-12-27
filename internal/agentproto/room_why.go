package agentproto

import "strings"

// RoomWhy names a reason Kong itself gives in a hive's records: why it paused,
// why a member left or stopped, why a task waits. Members read the reason in
// English, as the record has it; the app says it in the person's language.
type RoomWhy int

// The reasons, with their arguments in order. One that has another in it
// comes before that one, as a text is taken for the first that fits.
const (
	RoomWhyOther         RoomWhy = iota
	RoomWhyTaskWaits             // a task waits for the person: its title, why
	RoomWhyAsks                  // a member asks the person: name, the question
	RoomWhyNobodyCould           // a task no member can take
	RoomWhyNobodyReviews         // nobody is left to review the whole
	RoomWhyReviewStopped         // the reviewer could not finish: why
	RoomWhyNoCopy                // a member has no copy of its own: why
	RoomWhyNoMerge               // Kong could not merge a task: its id, why
	RoomWhyRounds                // the hive went on long enough alone: rounds
	RoomWhyIdle                  // a member stopped twice with nothing done: name
	RoomWhyYouStopped            // the person stopped a member: name
	RoomWhySessionGone           // the member's session is gone
	RoomWhySessionGoneOf         // a member's session is gone: name
	RoomWhyTurnFailed            // the member's turn failed without a word
	RoomWhyRemoved               // the person removed the member
	RoomWhyRemovedOf             // the person removed a member: name
	RoomWhyCannotGoOn            // a member cannot go on: name, why
	RoomWhyComputerAway          // a member's computer is out of reach: name
	RoomWhyNoQuota               // the member's plan has nothing left for now: what its agent said
	RoomWhyRunPaused             // the Workflow run whose node the hive does was paused
	RoomWhyPaused                // the hive is paused, nobody said why
	RoomWhyAnswer                // a member waits for the person's answer: name
)

// roomWhys are the words of each reason around its arguments.
var roomWhys = [...][]string{
	RoomWhyOther:         nil,
	RoomWhyTaskWaits:     {"the task ", " waits: ", ""},
	RoomWhyAsks:          {"", " asks: ", ""},
	RoomWhyNobodyCould:   {"nobody in the room could do it"},
	RoomWhyNobodyReviews: {"nobody in the room can review the whole"},
	RoomWhyReviewStopped: {"the review stopped: ", ""},
	RoomWhyNoCopy:        {"its own copy could not be made: ", ""},
	RoomWhyNoMerge:       {"Kong could not merge ", ": ", ""},
	RoomWhyRounds:        {"", " rounds without you: say something to let the room go on"},
	RoomWhyIdle:          {"", " stopped twice without putting anything in the room: say what to do next"},
	RoomWhyYouStopped:    {"you stopped ", ""},
	RoomWhySessionGone:   {"its session is gone"},
	RoomWhySessionGoneOf: {"", "'s session is gone"},
	RoomWhyTurnFailed:    {"its turn failed"},
	RoomWhyRemoved:       {"the person removed it"},
	RoomWhyRemovedOf:     {"the person removed ", ""},
	RoomWhyCannotGoOn:    {"", " cannot go on: ", ""},
	RoomWhyComputerAway:  {"", "'s computer is out of reach"},
	RoomWhyNoQuota:       {"it is out of quota: ", ""},
	RoomWhyRunPaused:     {"the Workflow run it works for was paused"},
	RoomWhyPaused:        {"the hive is paused"},
	RoomWhyAnswer:        {"", " waits for your answer"},
}

// Text is the reason as a record has it.
func (w RoomWhy) Text(args ...string) string { return aroundWords(roomWhys[w], args) }

// aroundWords puts args between words.
func aroundWords(words, args []string) string {
	var b strings.Builder
	for i, w := range words {
		if i > 0 && i <= len(args) {
			b.WriteString(args[i-1])
		}
		b.WriteString(w)
	}
	return b.String()
}

// ParseRoomWhy finds which of Kong's reasons text is, and its arguments. A
// reason in anybody else's words is RoomWhyOther.
func ParseRoomWhy(text string) (RoomWhy, []string) {
	text = strings.TrimSpace(text)
	for w, words := range roomWhys {
		if args, ok := betweenWords(text, words); ok {
			return RoomWhy(w), args
		}
	}
	return RoomWhyOther, nil
}

// betweenWords cuts what stands between words out of text, when text is made
// of them.
func betweenWords(text string, words []string) ([]string, bool) {
	if len(words) == 0 {
		return nil, false
	}
	rest, ok := strings.CutPrefix(text, words[0])
	if !ok {
		return nil, false
	}
	var args []string
	for i, next := range words[1:] {
		arg, after := rest, ""
		if next != "" {
			if i == len(words)-2 {
				arg, ok = strings.CutSuffix(rest, next)
			} else {
				arg, after, ok = strings.Cut(rest, next)
			}
			if !ok {
				return nil, false
			}
		}
		if strings.TrimSpace(arg) == "" {
			return nil, false
		}
		args, rest = append(args, arg), after
	}
	return args, rest == ""
}
