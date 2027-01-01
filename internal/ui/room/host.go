// Package room draws a room (docs/specs/hive.md 7): the conversation of the
// person and the agents working together, what each is doing, the task list,
// what waits on the person, and the room's details.
package room

import (
	"maps"
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host supplies the rooms store, sessions, and the app's shared surfaces
// without importing the root or sibling UI packages.
type Host interface {
	Rooms() *agentchat.RoomsController
	FindSession(id string) (agentproto.Session, bool)
	FindProject(id string) (agentproto.Project, bool)
	// UserPicture is how the person looks.
	UserPicture() kit.UserPicture
	// ServerLabel names a connected computer by its server id.
	ServerLabel(serverID string) string
	// Computers lists the user's computers in reach that a member of a room
	// on roomServer could run on, roomServer first.
	Computers(tx locales.Messages, roomServer string) []Computer
	// SetUpFileAccess asks serverID to let Kong open another computer's
	// files there; done gets why nothing happened, or "".
	SetUpFileAccess(tx locales.Messages, serverID string, done func(problem string))
	RenderMarkdown(opts MarkdownOpts) ui.Element
	// AttachSelection gives the text the person selects in el, a selectable
	// container in the pane args describe, the app's bar of what to do with
	// it. RenderSelectionBar draws that bar over pane; quote, when there is a
	// message box, takes the selected text as a quote into it. Selecting
	// reports whether any text is selected in a block.
	AttachSelection(args Args, el ui.Element)
	RenderSelectionBar(args Args, pane ui.Element, quote func(text string))
	Selecting(blockID string) bool
	// OpenSession shows a member's session in the active pane.
	OpenSession(sessionID string)
	// OpenRoom shows a room in the active pane.
	OpenRoom(roomKey string)
	// ShowRoomIn shows a room the person starts in the block they started it
	// from. LeaveRoom takes the blocks that show it back to the chat, when it
	// could not start, and SettleRoom puts them on the room it became.
	ShowRoomIn(blockID, roomKey string)
	LeaveRoom(roomKey string)
	SettleRoom(startedKey, roomKey string)
	// MarkRead clears a session's unread marker.
	MarkRead(sessionID string)
	// NewChat turns a room's pane into a new chat in projectID.
	NewChat(projectID, blockID string)
	// ShowDiff shows what the room changed beside the room's block.
	ShowDiff(blockID, title string, diff agentproto.RoomDiff)
	QueueToast(kind, title, detail string)
	FormatError(err error) string
	AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	// DarkPalette is the app's dark palette, which the person's bubbles have
	// in both appearances.
	DarkPalette() kit.Palette
	Motion() int
	Material() int
	// AttachMenu gives btn a popup menu on desktop and an action sheet on the phone.
	AttachMenu(p kit.Palette, btn ui.Element, key, title string, build func() []kit.ActionSheetItem)
	// AttachContextMenu gives el a menu on a right click or a long press.
	AttachContextMenu(p kit.Palette, el ui.Element, key, title string, build func() []kit.ActionSheetItem)
	// LoadAgents gets the agents and models serverID has, for RenderAgentFields.
	LoadAgents(serverID string)
	RenderAgentFields(p kit.Palette, o kit.ModelRuntimeFieldsOpts)
	// DefaultEngine is the engine a new session on serverID starts with.
	DefaultEngine(serverID string) string
	// Installed reports whether serverID has engine; known is false until
	// that computer has said.
	Installed(serverID, engine string) (installed, known bool)
	// SignedOut reports an agent on serverID that is known to have no account.
	SignedOut(serverID, engine string) bool
	// HasModel reports whether engine lists model on serverID; known is
	// false until that computer has said.
	HasModel(serverID, engine, model string) (has, known bool)
	// RenderGoal draws the goal of the chat the room lives in, when the pane
	// is that chat's and it has one.
	RenderGoal(blockID, sessionID string)
	// RunGoalCommand runs text on that chat when it is a /goal command, and
	// reports whether it was.
	RunGoalCommand(blockID, sessionID, text string) bool
	// RenderChatTasks draws which of the person's tasks that chat works on.
	RenderChatTasks(args Args, sessionID string, width float32)
}

// Computer is a computer a member could run on.
type Computer struct {
	ServerID string
	Label    string
	// Ref names the computer to another one: its host id, or its name.
	Ref string
	// Why keeps a member off the computer, "" when nothing does; CanSetUp
	// says that Set Up can fix it there.
	Why      string
	CanSetUp bool
}

// MarkdownOpts selects how a message's Markdown is drawn.
type MarkdownOpts struct {
	BlockID  string
	Source   func() string
	Tone     style.Color
	FontSize float32
	MaxLines int
}

// Args describe one room pane, which is made anew when they change.
type Args struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tx      locales.Messages
	BlockID string
	RoomKey string
	// PaneW is the width of the pane.
	PaneW func() float32
	// Phone is a full-width phone page: the details open over the room.
	Phone bool
	// Back, when set, returns the pane to the chat it showed before: a
	// Bot's room opens in place of the Bot's chat (docs/specs/hive.md 7.6).
	Back func()
}

// Controller draws rooms and keeps each room pane's state.
type Controller struct {
	host  Host
	panes map[string]*paneState
	now   func() time.Time
	// starts are the hives being put together, by the chat whose message box
	// they are in.
	starts map[startKey]*starter
	// putAway holds those the person went back to one agent from.
	putAway map[startKey]*starter
	// askDelete and askEnd mark rooms whose pane asks to delete or end them
	// when it next shows, as Delete hive and End hive in the sidebar do.
	askDelete, askEnd map[string]bool
	// wakeOpen marks the wake rows in members' chats opened to their whole line.
	wakeOpen map[string]bool
	// jumps are the records panes are asked to go to, by room.
	jumps map[string]func(*agentchat.RoomEntry) int64
	// drafts are messages started outside a room, which go into its
	// composer when it next shows, by room.
	drafts map[string]string
}

// AskDelete has the pane that shows roomKey ask whether to delete it.
func (ctrl *Controller) AskDelete(roomKey string) {
	if ctrl.askDelete == nil {
		ctrl.askDelete = map[string]bool{}
	}
	ctrl.askDelete[roomKey] = true
}

// AskEnd has the pane that shows roomKey ask whether to end it.
func (ctrl *Controller) AskEnd(roomKey string) {
	if ctrl.askEnd == nil {
		ctrl.askEnd = map[string]bool{}
	}
	ctrl.askEnd[roomKey] = true
}

// New returns a room Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host, panes: map[string]*paneState{}, wakeOpen: map[string]bool{}, now: time.Now}
}

// paneState is what one room pane keeps between frames.
type paneState struct {
	feed     feedState
	composer composerState
	shown    shownState
	// shows counts the panes that show it, two while one takes over from
	// another.
	shows int
	// e is the room as it is, or as it was last once it is gone.
	e *agentchat.RoomEntry
	// detailsScroll is the place in the details, which a member's work goes
	// back to.
	detailsScroll ui.ScrollState
	// bring are the people about to join, nil when nobody is.
	bring *starter
	// bringConflict says why the last merge into the base branch did not go in.
	bringConflict string
	// confirmEnd, confirmDelete and confirmBring ask before ending the
	// room, before deleting it, and before bringing its work into the
	// person's branch.
	confirmEnd    bool
	confirmDelete bool
	confirmBring  bool
	confirmRemove removing
	taskDraft     string
	// openTask is the task of the list that shows everything about it.
	openTask string
	// timeline is the details' timeline as of timelineRev.
	timeline    []feedRow
	timelineRev uint64
	// busy marks the actions on their way, so each runs once at a time.
	busy map[string]bool
}

// removing is the question whether to take a member out, and what went wrong
// with the answer.
type removing struct {
	open            bool
	member, problem string
	// asked is what was asked last, which a dialog that goes away goes on to show.
	asked confirmSpec
}

// feedState is the conversation: where it is scrolled, whether it follows
// its end, and what is in it.
type feedState struct {
	// list draws the messages in view alone, and stays at the end while it shows
	// the end; scroll is its offset, which outlives it.
	list   *ui.ListElement[int64, int64]
	scroll ui.ScrollState
	// rows are the room's rows, and lines those of the list with what stands
	// around them, as of what from says. more names the rows whose speaker
	// has a bubble right under them too.
	rows  []feedRow
	lines []line
	more  map[int64]bool
	from  feedFrom
	// expanded marks the long messages the person opened.
	expanded map[int64]bool
	// lastSeq is the last record the pane showed, 0 until it showed any.
	// Those after freshSeq came at freshAt, and appear softly, once: came marks
	// the lines that did.
	lastSeq  int64
	freshSeq int64
	freshAt  time.Time
	came     map[int64]bool
	// landedAt is when the pane showed a hive that started here: what is in
	// it comes up line by line under the message box on its way down.
	landedAt time.Time
	// seen is the last record that came while the person was at the end.
	seen ui.Signal[int64]
	// reveal is the row the person was taken to, since revealAt.
	reveal   int64
	revealAt time.Time
}

// feedFrom is what the rows of a conversation were made from: the state of the
// rooms, the language, and whether the hive grew out of a chat.
type feedFrom struct {
	rev      uint64
	tx       locales.Messages
	fromChat bool
}

// composerState is the person's message being written.
type composerState struct {
	draft   string
	sending bool
	// sent is what the person said last, until the conversation has it, and
	// landed its record then.
	sent   *sentWords
	landed int64
	// box is the text area. edit is a change to the message from elsewhere in the
	// room, made once the box shows, with the caret after it. focus puts the caret
	// in the box then.
	box   *ui.TextAreaElement
	edit  *textEdit
	focus bool
	// card says the @ card is open for word, the @ word at the caret, and pick
	// is its line the keys are on. seen and caret are the message and the
	// caret it was opened or closed for.
	card  bool
	word  atWord
	pick  int
	seen  string
	caret int
	// ink shows the message formatted as it is typed.
	ink kit.MarkdownInk
}

// textEdit puts text in place of the runes of the message in from..to.
type textEdit struct {
	from, to int
	text     string
}

// write puts text in place of the whole message.
func (s *composerState) write(text string) { s.edit = &textEdit{to: math.MaxInt, text: text} }

// shownState says which of the pane's parts are open.
type shownState struct {
	details bool
	// tasks is the panel under the ring.
	tasks bool
	// member is the member whose work the panel shows instead of the
	// details.
	member string
}

func (ctrl *Controller) pane(blockID, roomKey string) *paneState {
	key := blockID + "\x00" + roomKey
	st := ctrl.panes[key]
	if st == nil {
		if len(ctrl.panes) > 32 {
			// Panes come and go with the layout: keep the state of the ones
			// that show, not of every room ever opened.
			maps.DeleteFunc(ctrl.panes, func(_ string, st *paneState) bool { return st.shows == 0 })
		}
		st = &paneState{feed: feedState{expanded: map[int64]bool{}}, busy: map[string]bool{}}
		ctrl.panes[key] = st
	}
	return st
}

// fail reports a failed action next to where the person acted.
func (ctrl *Controller) fail(tx locales.Messages, err error) {
	if err != nil {
		ctrl.host.QueueToast("error", tx.RoomActionFailed(), ctrl.host.FormatError(err))
	}
}
