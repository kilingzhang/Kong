package agentproto

import (
	"slices"
	"strings"
)

// Rooms: agents doing one job together from a shared task list
// (docs/specs/hive.md). A room is its records, in order; everything else is
// worked out from them.

// RoomBinding marks a session as a member of a room.
type RoomBinding struct {
	RoomID   string `json:"room_id"`
	MemberID string `json:"member_id"`
}

// Clone returns a copy of b.
func (b *RoomBinding) Clone() *RoomBinding {
	if b == nil {
		return nil
	}
	cp := *b
	return &cp
}

// RoomHomeMember is the member whose chat a room lives in.
const RoomHomeMember = "m1"

// Room record kinds (docs/specs/hive.md 8.1).
const (
	RoomRecordOpen       = "open"
	RoomRecordMember     = "member"
	RoomRecordMemberLeft = "member_left"
	RoomRecordSay        = "say"
	RoomRecordTaskAdd    = "task_add"
	RoomRecordTask       = "task"
	RoomRecordMerged     = "merged"
	RoomRecordConflict   = "conflict"
	RoomRecordCheck      = "check"
	RoomRecordPause      = "pause"
	RoomRecordTrouble    = "trouble"
	RoomRecordReview     = "review"
	RoomRecordFinished   = "finished"
	RoomRecordBrought    = "brought"
)

// Authors that are not members.
const (
	// RoomAuthorPerson is the user, a member of every room under this name.
	RoomAuthorPerson = "you"
	// RoomAuthorKong is the organizer.
	RoomAuthorKong = "kong"
)

// How a room does its job.
const (
	RoomModeSplit = "split"
	RoomModeEach  = "each"
)

// How a room's members share files (docs/specs/hive.md 4.5).
const (
	RoomFilesOwn    = "own"
	RoomFilesShared = "shared"
)

// Room states.
const (
	RoomStateWorking   = "working"
	RoomStatePaused    = "paused"
	RoomStateReviewing = "reviewing"
	RoomStateFinished  = "finished"
	RoomStateEnded     = "ended"
	// RoomStateDeleted is never a room's own state: agent_room_changed
	// carries it once, when the room is deleted, so clients drop the room.
	RoomStateDeleted = "deleted"
)

// Task states.
const (
	RoomTaskOpen   = "open"
	RoomTaskDoing  = "doing"
	RoomTaskAsking = "asking"
	RoomTaskDone   = "done"
)

// What a task record does to its task.
const (
	RoomTaskTake   = "take"   // a member takes a free task
	RoomTaskGive   = "give"   // the person or Kong gives a free task to a member
	RoomTaskStep   = "step"   // the holder reports a step or its steps
	RoomTaskFinish = "done"   // the holder finishes the task with a result
	RoomTaskDrop   = "drop"   // the task goes back to the list, with why
	RoomTaskAsk    = "ask"    // the holder asks the person
	RoomTaskAnswer = "answer" // the person answers; the holder goes on
	RoomTaskWait   = "wait"   // nobody can take it: it waits for the person
	RoomTaskNote   = "note"   // a note, such as a late result from a former holder
	// RoomTaskChanged records files Kong saw a task's member change in a
	// shared folder (docs/specs/hive.md 4.5).
	RoomTaskChanged = "changed"
)

// Step states.
const (
	RoomStepPending = "pending"
	RoomStepDoing   = "doing"
	RoomStepDone    = "done"
)

// RoomRecord is one record of a room. Kind says which body is set; exactly one is.
// Seq is the record's position in its room, from 1, with no gaps.
type RoomRecord struct {
	Seq    int64  `json:"seq"`
	AtMs   int64  `json:"at_ms"`
	Author string `json:"author"`
	Kind   string `json:"kind"`

	Open       *RoomOpen       `json:"open,omitempty"`
	Member     *RoomMember     `json:"member,omitempty"`
	MemberLeft *RoomMemberLeft `json:"member_left,omitempty"`
	Say        *RoomSay        `json:"say,omitempty"`
	TaskAdd    *RoomTaskAdd    `json:"task_add,omitempty"`
	Task       *RoomTaskChange `json:"task,omitempty"`
	Merged     *RoomMerged     `json:"merged,omitempty"`
	Conflict   *RoomConflict   `json:"conflict,omitempty"`
	Check      *RoomCheck      `json:"check,omitempty"`
	Pause      *RoomPause      `json:"pause,omitempty"`
	Trouble    *RoomTrouble    `json:"trouble,omitempty"`
	Review     *RoomReview     `json:"review,omitempty"`
	Finished   *RoomFinished   `json:"finished,omitempty"`
	Brought    *RoomBrought    `json:"brought,omitempty"`
}

// RoomOpen is a room's first record.
type RoomOpen struct {
	ProjectID string `json:"project_id"`
	Title     string `json:"title"`
	Goal      string `json:"goal"`
	Mode      string `json:"mode"`
	Files     string `json:"files"`
	// BaseBranch is where the room branch starts; Branch is the room branch.
	// Both are empty when members share one folder.
	BaseBranch string `json:"base_branch,omitempty"`
	Branch     string `json:"branch,omitempty"`
	// From is the checkout the room branch started from, which the room's
	// own chat works in again once the room is over. With one shared folder
	// it is that folder when it is not the project's own.
	From     string   `json:"from,omitempty"`
	Starters []string `json:"starters,omitempty"`
	// Bot is the bot that opened the room for the person. Such a room is
	// the bot's work: it shows only through the bot's chat (hive.md 7.6).
	Bot string `json:"bot,omitempty"`
	// BotHost is the computer the bot lives on, empty for the room's own.
	BotHost string `json:"bot_host,omitempty"`
	// NamesFrom is what the names and characters of the members are picked
	// from, empty for the room's own ID: the hives of a Workflow's node all
	// have the team that the node shows.
	NamesFrom string `json:"names_from,omitempty"`
}

// RoomMember is one agent session in a room. The record adds it; the room view
// lists it with what has happened to it since.
type RoomMember struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	SessionID string `json:"session_id"`
	Agent     string `json:"agent"`
	Model     string `json:"model,omitempty"`
	// Computer is the server id of the device the session runs on, and
	// ComputerName its name; both empty for the project's computer.
	Computer     string `json:"computer,omitempty"`
	ComputerName string `json:"computer_name,omitempty"`

	// ChatHost is the computer that has the member's chat when the room's own
	// has not. It is only in what a room is shown with, never in its records.
	ChatHost string `json:"chat_host,omitempty"`

	// Worked out from later records.
	Left    bool   `json:"left,omitempty"`
	LeftWhy string `json:"left_why,omitempty"`
	Trouble string `json:"trouble,omitempty"`
	// Stuck is why the member could not go on the last time it tried. Trouble
	// ends as soon as the person says anything, so everybody is tried again;
	// this stands until the member works again or the person turns to it.
	Stuck string `json:"stuck,omitempty"`
	Done  int    `json:"done,omitempty"`
}

// RoomMemberLeft records that a member left the room.
type RoomMemberLeft struct {
	Member string `json:"member"`
	Why    string `json:"why,omitempty"`
}

// RoomFile describes a file shared in the room. Its bytes are never in a record.
type RoomFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind,omitempty"`
	Size int64  `json:"size,omitempty"`
}

// RoomSay is something said in the room. A member's word goes to one member
// (To) or to the room, which wakes nobody. The person's word goes to one
// member (To), to every member (All), or else to the lead or its stand-in
// (docs/specs/hive.md 4.3).
type RoomSay struct {
	Text  string     `json:"text"`
	To    string     `json:"to,omitempty"`
	All   bool       `json:"all,omitempty"`
	Files []RoomFile `json:"files,omitempty"`
	// Task is the task the message is about.
	Task string `json:"task,omitempty"`
	// Opening marks the person's message the room was opened with.
	Opening bool `json:"opening,omitempty"`
}

// RoomTaskAdd puts a task on the list.
type RoomTaskAdd struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Details string   `json:"details,omitempty"`
	Steps   []string `json:"steps,omitempty"`
	Needs   []string `json:"needs,omitempty"`
	For     string   `json:"for,omitempty"`
	// Changes lists the files and folders the task changes, in a shared
	// folder only. Empty means it may change anything, unless ChangesNothing.
	Changes        []string `json:"changes,omitempty"`
	ChangesNothing bool     `json:"changes_nothing,omitempty"`
}

// RoomStep is one stage of a task.
type RoomStep struct {
	Text  string `json:"text"`
	State string `json:"state"`
}

// RoomTaskChange is something that happens to a task.
type RoomTaskChange struct {
	Task   string `json:"task"`
	Action string `json:"action"`
	// Member is who takes or is given the task.
	Member string `json:"member,omitempty"`
	// Steps, when set, replace the task's steps; Step is the step under way.
	Steps    []RoomStep `json:"steps,omitempty"`
	Step     string     `json:"step,omitempty"`
	Result   string     `json:"result,omitempty"`
	Question string     `json:"question,omitempty"`
	Options  []string   `json:"options,omitempty"`
	Answer   string     `json:"answer,omitempty"`
	Reason   string     `json:"reason,omitempty"`
	Note     string     `json:"note,omitempty"`
	// Files are the files a task changed, for changed.
	Files []string `json:"files,omitempty"`
}

// RoomMerged records that Kong merged a finished task into the room branch.
// Commit is empty when the task changed nothing; Files are what the merge
// changed on the room branch.
type RoomMerged struct {
	Task   string   `json:"task"`
	Commit string   `json:"commit"`
	Files  []string `json:"files,omitempty"`
}

// RoomBrought records that the person brought the room's work into their
// checkout of the project. Commit is empty when there was nothing new; Files
// are what the merge changed there.
type RoomBrought struct {
	Commit string   `json:"commit"`
	Files  []string `json:"files,omitempty"`
	// First is the merge that first brought the room's work in, which Kong
	// fills in on a Room: what the room changed since it started is what its
	// branch has that the checkout did not have before it.
	First string `json:"first,omitempty"`
}

// RoomConflict records that a finished task did not merge; it goes back to its holder.
type RoomConflict struct {
	Task  string   `json:"task"`
	Files []string `json:"files"`
}

// RoomCheck is a check command Kong saw a member run on a task.
type RoomCheck struct {
	// Task is the task the check was for; empty, the whole room, run by its
	// reviewer during the final review.
	Task    string `json:"task"`
	Member  string `json:"member"`
	Command string `json:"command"`
	Passed  bool   `json:"passed"`
	// Outdated says that this command's last failure no longer stands: the
	// member ran the check again in another form, or in one that hides how
	// it came out.
	Outdated bool `json:"outdated,omitempty"`
	// Output is the end of a failing check's output.
	Output string `json:"output,omitempty"`
	AtMs   int64  `json:"at_ms,omitempty"`
}

// LatestChecks keeps each command's latest run, in the order the commands
// first ran, so a check run again after a fix shows once, as it ended.
// Failures that no longer stand are left out.
func LatestChecks(checks []RoomCheck) []RoomCheck {
	at := map[string]int{}
	var last []RoomCheck
	for _, c := range checks {
		k := strings.TrimSpace(c.Command)
		if i, ok := at[k]; ok {
			last[i] = c
			continue
		}
		at[k] = len(last)
		last = append(last, c)
	}
	return slices.DeleteFunc(last, func(c RoomCheck) bool { return c.Outdated })
}

// RoomPause pauses the room or lets it go on.
type RoomPause struct {
	On  bool   `json:"on"`
	By  string `json:"by"`
	Why string `json:"why,omitempty"`
}

// RoomTrouble records that a member cannot go on, or (Clear) that it can again.
type RoomTrouble struct {
	Member string `json:"member"`
	Why    string `json:"why,omitempty"`
	Clear  bool   `json:"clear,omitempty"`
}

// RoomReview hands the final review to one member.
type RoomReview struct {
	Reviewer string   `json:"reviewer"`
	Tasks    []string `json:"tasks"`
}

// RoomFinished closes the room: with the review's conclusion, or Ended when
// the person ended it.
type RoomFinished struct {
	Conclusion string `json:"conclusion,omitempty"`
	Ended      bool   `json:"ended,omitempty"`
}

// RoomTask is one task as the room view shows it.
type RoomTask struct {
	ID             string      `json:"id"`
	Title          string      `json:"title"`
	Details        string      `json:"details,omitempty"`
	Steps          []RoomStep  `json:"steps,omitempty"`
	Step           string      `json:"step,omitempty"`
	Needs          []string    `json:"needs,omitempty"`
	For            string      `json:"for,omitempty"`
	Changes        []string    `json:"changes,omitempty"`
	ChangesNothing bool        `json:"changes_nothing,omitempty"`
	State          string      `json:"state"`
	Holder         string      `json:"holder,omitempty"`
	Result         string      `json:"result,omitempty"`
	Question       string      `json:"question,omitempty"`
	Options        []string    `json:"options,omitempty"`
	Answer         string      `json:"answer,omitempty"`
	Reason         string      `json:"reason,omitempty"`
	Notes          []string    `json:"notes,omitempty"`
	Checks         []RoomCheck `json:"checks,omitempty"`
	// Merged says Kong merged the task's work into the room branch; Commit is
	// empty when it changed nothing.
	Merged bool `json:"merged,omitempty"`
	// Changed are the files the task really changed: its merge on the room
	// branch, or what Kong saw its member change in a shared folder.
	Changed   []string `json:"changed,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
	// Waiting marks a free task nobody could take: the room stopped at it.
	Waiting bool   `json:"waiting,omitempty"`
	AddedBy string `json:"added_by"`
	// AddedSeq and ChangedSeq are the records that added and last changed it.
	AddedSeq   int64 `json:"added_seq"`
	ChangedSeq int64 `json:"changed_seq"`
}

// Room is a room as worked out from its records.
type Room struct {
	ID         string   `json:"id"`
	ProjectID  string   `json:"project_id"`
	Title      string   `json:"title"`
	Goal       string   `json:"goal"`
	Mode       string   `json:"mode"`
	Files      string   `json:"files"`
	BaseBranch string   `json:"base_branch,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	Starters   []string `json:"starters,omitempty"`
	Bot        string   `json:"bot,omitempty"`
	BotHost    string   `json:"bot_host,omitempty"`
	NamesFrom  string   `json:"names_from,omitempty"`
	Opener     string   `json:"opener,omitempty"`
	// Lead is the member that leads the room and hears the person's plain
	// messages: the chat the room lives in, while it is in the room
	// (docs/specs/hive.md 3).
	Lead string `json:"lead,omitempty"`
	// StandIn is the member the person's plain messages go to instead while
	// the lead is stuck.
	StandIn string `json:"stand_in,omitempty"`
	// Home is the session of the chat the room lives in: its first member's.
	// A Bot's room has none; it shows only through the Bot's chat.
	Home      string `json:"home,omitempty"`
	State     string `json:"state"`
	PausedBy  string `json:"paused_by,omitempty"`
	PausedWhy string `json:"paused_why,omitempty"`
	// AskedBy is the member whose word to the person, or to everybody, is
	// the room's last word while it goes: the room waits on the person's
	// answer.
	AskedBy string `json:"asked_by,omitempty"`
	// Brought is the room's work last brought into the person's checkout, at
	// record BroughtSeq; BroughtAll says whether there is more to bring.
	Brought    *RoomBrought `json:"brought,omitempty"`
	BroughtSeq int64        `json:"brought_seq,omitempty"`
	Members    []RoomMember `json:"members,omitempty"`
	Tasks      []RoomTask   `json:"tasks,omitempty"`
	Reviewer   string       `json:"reviewer,omitempty"`
	Conclusion string       `json:"conclusion,omitempty"`
	// Checks are the checks the final review ran on the whole.
	Checks     []RoomCheck `json:"checks,omitempty"`
	Said       int         `json:"said,omitempty"`
	LastSeq    int64       `json:"last_seq"`
	OpenedAtMs int64       `json:"opened_at_ms"`
	ChangedMs  int64       `json:"changed_ms"`
}

// NameSeed is what the names and characters of the members are picked from.
func (r *Room) NameSeed() string {
	if r.NamesFrom != "" {
		return r.NamesFrom
	}
	return r.ID
}

// BroughtAll says the person's checkout has all the work the room finished: no
// task was merged into the room's branch after it was last brought in.
func (r *Room) BroughtAll() bool {
	return r.Brought != nil && !slices.ContainsFunc(r.Tasks, r.stillToBring)
}

// stillToBring says that t's work is in the room's branch alone.
func (r *Room) stillToBring(t RoomTask) bool {
	return t.Commit != "" && (r.Brought == nil || t.ChangedSeq > r.BroughtSeq)
}

// FilesToBring are the files of the finished work that the person's checkout
// does not have yet.
func (r *Room) FilesToBring() []string {
	var files []string
	for _, t := range r.Tasks {
		if !r.stillToBring(t) {
			continue
		}
		for _, f := range t.Changed {
			if !slices.Contains(files, f) {
				files = append(files, f)
			}
		}
	}
	return files
}

// RoomDelta carries a room's records after a position, at most 512 KiB per frame.
type RoomDelta struct {
	RoomID   string       `json:"room_id"`
	AfterSeq int64        `json:"after_seq"`
	Records  []RoomRecord `json:"records,omitempty"`
	// Room is the room as it is now, on the last frame only (More false).
	Room *Room `json:"room,omitempty"`
	More bool  `json:"more,omitempty"`
}

// RoomDiff is what a room with own copies changed since it started: its
// branch against where it left the person's branch.
type RoomDiff struct {
	RoomID string   `json:"room_id"`
	Base   string   `json:"base"`
	Branch string   `json:"branch"`
	Files  []string `json:"files,omitempty"`
	Patch  string   `json:"patch,omitempty"`
	// Cut says the patch was cut at its size limit.
	Cut bool `json:"cut,omitempty"`
}

// GoalPausedHiveEnded is why a Goal pauses when the person ends the hive its
// session leads; the app says it in the person's language.
const GoalPausedHiveEnded = "the hive ended"
