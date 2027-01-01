//go:build !ios && !android

package workflow

import (
	"context"
	"errors"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/agentsvc/flow/script"
)

// Chats starts the chat that does a node. It starts no turn: the engine
// wakes the chat, and the node's brief is put together when the turn starts.
type Chats interface {
	Start(ctx context.Context, c NodeChat) (agentproto.Session, error)
	// Place has a chat, here or on another computer, work in a folder of the
	// run again. The lead of a hive worked in a copy of its own.
	Place(ctx context.Context, sessionID, folder, branch string) error
}

// NodeChat is the chat a node needs.
type NodeChat struct {
	FlowID string
	Node   agentproto.FlowNode
	Title  string
	// ProjectID is the run's project on this computer, or "".
	ProjectID string
	// Folder is where the run works.
	Folder string
	Branch string
	// Mode is the permission mode of the run.
	Mode string
	// Who is the agent it runs on; an empty one is the project's last choice.
	// At is the other computer that runs it, "" for this one.
	Who agentproto.FlowAgent
	At  string
	// Under is the chat the run was started from, wherever it lives, and Bot
	// the Bot the run belongs to, which lives on BotHost, "" for here.
	Under        agentproto.SessionRef
	Bot, BotHost string
	// Schedule is the scheduled task that started the run, if one did.
	Schedule string
	// Issue is the task the run belongs to.
	Issue *agentproto.IssueRef
}

// Shell runs the commands Kong judges by.
type Shell interface {
	// Run runs a command line in dir until it ends or ctx is done.
	Run(ctx context.Context, dir, command string) ShellResult
}

// ShellResult is how a command ended.
type ShellResult struct {
	// OK says it ended well.
	OK bool
	// Output is the end of what it printed.
	Output string
	// Err says why it could not run at all.
	Err        string
	DurationMs int64
	// Stopped says Kong stopped it; it says nothing about the work.
	Stopped bool
}

// Change is a file of a run's folder that differs from how the run found it: how
// many lines came and went, and whether the file is new.
type Change struct {
	Path           string
	Added, Removed int
	New            bool
}

// Folders keeps the folder a run works in.
type Folders interface {
	// Own gives a run a folder of its own: a worktree on its own branch. It
	// fails with why when the project cannot have one, with ErrNoGit where
	// there is no Git to make it with.
	Own(ctx context.Context, want OwnFolder) (Folder, error)
	// Ready makes sure a run's own folder is there. Kong takes clean
	// worktrees away while nobody works in them; this brings one back from
	// its branch. It fails with why when it cannot.
	Ready(ctx context.Context, projectID string, f Folder) error
	// Root is the folder of a project on this computer, or of the chat from.
	Root(projectID, from string) (string, error)
	// Snapshot keeps dir as it is now, files that are not committed
	// included, under a name, and returns the commit that holds it.
	Snapshot(ctx context.Context, dir, name string) (string, error)
	// Restore puts dir back to how a snapshot holds it.
	Restore(ctx context.Context, dir, ref string) error
	// Changed lists the files of dir that differ from a commit or a branch,
	// new files included.
	Changed(ctx context.Context, dir, since string) ([]Change, error)
	// Copy is the folder that a node of a run works in beside other nodes: a
	// copy of the run's folder as it is now, on a branch named after the
	// run's and name. One that is there already is brought up to the run's
	// folder with all that was done in it. without are merges that a new one
	// starts without.
	Copy(ctx context.Context, projectID string, run Folder, name string, without []string) (Folder, error)
	// BringIn merges what was done in such a copy into the run's folder, and
	// names the merge, or the files that conflict. It fails with
	// ErrFolderBusy while a chat is in a turn in the run's folder.
	BringIn(ctx context.Context, projectID string, run, from Folder, message string) (merge string, conflicts []string, err error)
	// Drop forgets the snapshots kept under a name, and takes a run's own
	// folder (one with a branch) and the copies made of it away where no chat
	// uses them and nothing in them is uncommitted. The branches stay.
	Drop(ctx context.Context, projectID string, f Folder, keeps string) error
}

// OwnFolder is the folder of its own that a run asks for.
type OwnFolder struct {
	ProjectID string
	// Name is that of its branch.
	Name string
	// Base is what it starts from. Without one that is what the chat From
	// works on, else the project's folder.
	Base *agentproto.FlowBase
	From string
}

// Folder is where a run works.
type Folder struct {
	Path   string
	Branch string
	// Base is what the branch was made from.
	Base string
}

// World tells the facts that lie outside a run.
type World interface {
	// Items are the items of what the run belongs to that are still open,
	// and how many there are in all. What cannot be read now, here and in
	// Request, is an error: the node waits and Kong looks again.
	Items(ctx context.Context, f agentproto.Flow) (open []string, total int, err error)
	// Request says whether the run's pull or merge request is as far as
	// what names: its checks green, approved, or merged. pending says it
	// can still get there.
	Request(ctx context.Context, f agentproto.Flow, what string) (ok, pending bool, text string, err error)
	// Sensed says how a condition that waits for something to happen stands
	// now: whether it holds as things are, or why Kong cannot tell. What
	// happens later comes in by Module.Sensed.
	Sensed(ctx context.Context, l flow.Listen) (agentproto.FlowSensed, error)
	// Address is where calls to a run come in, for whoever is to call it, or
	// "" while this computer's Kong server has none.
	Address(path string) string
}

// Rules works out the rules and runs the scripts of a drawing
// (docs/specs/workflows.md 3.6).
type Rules interface {
	// Rule gives what an expression comes to over what the run knows.
	Rule(ctx context.Context, code string, knows map[string]any) (any, error)
	// Check says what is wrong with the code of a script, without running it,
	// and CheckRule with the code of a rule that reads names.
	Check(code string) error
	// CheckNames says which name a script reads that there is none of. handed
	// are the names of what it is handed.
	CheckNames(code string, handed []string) error
	CheckRule(code string, names []string) error
	// Run runs a script until it ends, it fails, or ctx is done. A
	// *script.Failure says why the script did not hold up; any other error
	// says it was stopped.
	Run(ctx context.Context, job script.Job) (script.Outcome, error)
}

// Desk is what a script reaches of Kong outside its run's folder.
type Desk interface {
	// Devices lists the user's computers, this one first.
	Devices(ctx context.Context) []Device
	// Task reads the task a run belongs to. A comment that is not empty is
	// written on it first, once for a change.
	Task(ctx context.Context, f agentproto.Flow, comment, change string) (map[string]any, error)
	// Tell passes what the script of a node says on to the user, where they
	// follow the run: in its chat, or on its task. It is told once for a
	// change.
	Tell(ctx context.Context, f agentproto.Flow, node, text, change string) error
}

// Hives has hives do nodes (docs/specs/hive.md). A hive lives in the chat that
// leads it, which is the chat of the node.
type Hives interface {
	// Open makes the chat of a node the lead of a hive and wakes it.
	Open(ctx context.Context, h NodeHive) (id string, err error)
	// Hive tells how a hive stands, over or not.
	Hive(id string) (Hive, bool)
	// Led is the hive a chat leads now.
	Led(sessionID string) (Hive, bool)
	// BringIn merges what a hive finished in copies of its own into the
	// folder it started from, and names the files that conflict. It fails
	// with ErrFolderBusy while a chat is in a turn there.
	BringIn(ctx context.Context, id string) (conflicts []string, err error)
	// Add puts a task on a hive's list; one that had finished goes on.
	Add(ctx context.Context, id, title, details string) error
	// Pause stops the turns of a hive's members, and Resume lets it go on.
	Pause(ctx context.Context, id string) error
	Resume(ctx context.Context, id string) error
	// End ends a hive. Its chats stay, and the lead's works in the folder it
	// started from again.
	End(ctx context.Context, id string) error
}

// ErrNoGit says that a project has no Git repository with a commit.
var ErrNoGit = errors.New("the project is no Git repository with a commit")

// ErrFolderBusy says that a chat is in a turn in the folder of a run, or a
// command runs there.
var ErrFolderBusy = errors.New("the folder of the run is in use")

// NodeHive is the hive a node needs.
type NodeHive struct {
	// Lead is the chat of the node.
	Lead        agentproto.SessionRef
	Title, Goal string
	// With are the agents beside the lead's.
	With []agentproto.FlowAgent
	// Names are what they are called, the lead first, and NamesFrom what they
	// and the characters are picked from.
	Names     []string
	NamesFrom string
	// Shared has them work in the run's folder itself; else each gets a copy
	// where the project can have them.
	Shared bool
	// After is the hive that did the node in the round before. Its chats
	// come again where they still fit.
	After string
}

// Hive is how a hive stands.
type Hive struct {
	ID string
	// Over says it was ended; Finished, that it finished its work and its
	// review, with Conclusion.
	Over, Finished bool
	Conclusion     string
	// Busy says a member is in a turn or about to be.
	Busy bool
	// Waits says what it waits for the user for, "" when it goes on.
	Waits string
	// Branch holds what its members finished in copies of their own, "" when
	// they share a folder. Left says some of that is on this branch alone.
	Branch string
	Left   bool
}

// Device is one of the user's computers, as a script sees it.
type Device struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
	// This marks the computer the run is on.
	This bool `json:"this,omitempty"`
}
