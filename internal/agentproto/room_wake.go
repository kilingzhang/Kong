package agentproto

import "strings"

// RoomWakeFromKong is the sender of a wake Kong's own organizer sends.
const RoomWakeFromKong = "kong"

// Why Kong woke a member. The app words each reason in the person's language
// (docs/specs/hive.md 7.4); the member reads the full instruction instead.
const (
	RoomWakeOpenSplit      = "open_split"      // the room opened and the member splits the job
	RoomWakeOpenJoin       = "open_join"       // the room opened; read up and take a part
	RoomWakeOpenEach       = "open_each"       // the room opened; work the question out alone
	RoomWakeToolsReady     = "tools_ready"     // the member opened the room; its tools are there now
	RoomWakeTaskGiven      = "task_given"      // the person gave the member a task (Arg: its title)
	RoomWakeTaskFree       = "task_free"       // a task is free for the member (Arg: its title)
	RoomWakeTaskYours      = "task_yours"      // nobody took a task, so it is the member's (Arg: its title)
	RoomWakeTaskHeld       = "task_held"       // the member still holds a task (Arg: its title)
	RoomWakeTaskStopped    = "task_stopped"    // the member stopped while holding a task
	RoomWakeCutOff         = "cut_off"         // the member's last turn was lost when a computer was cut off
	RoomWakeSplitNow       = "split_now"       // the opener cannot go on (Arg: its name)
	RoomWakeConflict       = "conflict"        // the member's work did not merge (Arg: the task title)
	RoomWakeReview         = "review"          // every task is done; review the whole
	RoomWakeReviewEach     = "review_each"     // every answer is in; write the one conclusion
	RoomWakeReviewTakeover = "review_takeover" // a reviewer could not finish (Arg: its name)
	RoomWakeReviewReminder = "review_reminder" // the reviewer stopped without finishing
	RoomWakeFreshLook      = "fresh_look"      // a member failed a check twice (Arg: its name)
	RoomWakeStandStill     = "stand_still"     // the room stands still
	RoomWakeRoomNews       = "room_news"       // a Bot's room has news to pass on to the person
	RoomWakeFinished       = "finished"        // the room finished and the lead's Goal goes on
)

const roomWakeKongPrefix = RoomWakeFromKong + "/"

// RoomWakeNote is what a room wake shows the person in the member's chat:
// who woke the member and what they said, or for Kong why.
type RoomWakeNote struct {
	// From is the person (RoomAuthorPerson), a member's name, or RoomWakeFromKong.
	From string
	// Text is what the person or the member said; for Kong a RoomWake* reason.
	Text string
	// Arg is, for Kong, the task title or the member's name the reason names.
	Arg string
}

// KongWake is a note for a wake of Kong's own.
func KongWake(reason, arg string) RoomWakeNote {
	return RoomWakeNote{From: RoomWakeFromKong, Text: reason, Arg: arg}
}

// Detail encodes the note as a system event's detail.
func (n RoomWakeNote) Detail() string {
	if n.From == RoomWakeFromKong {
		if n.Arg == "" {
			return roomWakeKongPrefix + n.Text
		}
		return roomWakeKongPrefix + n.Text + ": " + n.Arg
	}
	return n.From + ": " + n.Text
}

// ParseRoomWakeDetail reads a room wake's detail. A detail it cannot read,
// such as a free-form reason, reports false.
func ParseRoomWakeDetail(detail string) (RoomWakeNote, bool) {
	detail = strings.TrimSpace(detail)
	if rest, ok := strings.CutPrefix(detail, roomWakeKongPrefix); ok {
		reason, arg, _ := strings.Cut(rest, ": ")
		return KongWake(strings.TrimSpace(reason), strings.TrimSpace(arg)), true
	}
	from, text, ok := strings.Cut(detail, ": ")
	if !ok || from == "" || strings.ContainsAny(from, " \t") {
		return RoomWakeNote{}, false
	}
	return RoomWakeNote{From: from, Text: strings.TrimSpace(text)}, true
}
