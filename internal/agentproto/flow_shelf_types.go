package agentproto

// What is kept under a name (docs/specs/workflows.md 4): a Workflow, in every
// version it had, and a node of the user's own kind.

// FlowTemplate is a Workflow kept under a name. Every version stays.
type FlowTemplate struct {
	ID string `json:"id"`
	// Home is the device it is kept on.
	Home string `json:"home,omitempty"`
	// Project is the project it is kept for, on the device that keeps it.
	// With Base it is that project's own version of the Workflow Base names:
	// where Base is asked for in the project, this one runs instead.
	Project *IssueProject `json:"project,omitempty"`
	Base    string        `json:"base,omitempty"`
	Name    string        `json:"name"`
	// About says in a line what it is for.
	About   string      `json:"about,omitempty"`
	Version int         `json:"version"`
	Drawing FlowDrawing `json:"drawing"`
	// BuiltIn marks one that comes with Kong; what the user changes in it is
	// kept as a version of it.
	BuiltIn bool `json:"built_in,omitempty"`
	// Changed says what the last version changed.
	Changed     string `json:"changed,omitempty"`
	ChangedAtMs int64  `json:"changed_at_ms,omitempty"`
	// By is the chat whose agent made the last version, nil where the user
	// did, and News the nodes that agent added or changed, by ID, each with how
	// as in FlowFit.
	By          *IssueAuthor      `json:"by,omitempty"`
	News        map[string]string `json:"news,omitempty"`
	DeletedAtMs int64             `json:"deleted_at_ms,omitempty"`
}

// FlowChangedForProject is what the first version of a project's own
// version of a Workflow says it changed.
const FlowChangedForProject = "Made the project's own version."

// FlowChangedForAll is what a version says it changed when a Workflow was
// given to every project.
const FlowChangedForAll = "For every project from now on."

// FlowChangedBack is what a version of a Workflow says it changed when it
// brought an earlier version back, with that version's number. The app reads
// it back to say so in the reader's language.
const FlowChangedBack = "Brought back version %d."

// What a field of a node of the user's own kind takes. A field that names
// none takes a line of text. A switch holds "true" or nothing.
const (
	FlowFieldText   = "text"
	FlowFieldLines  = "lines"
	FlowFieldChoice = "choice"
	FlowFieldSwitch = "switch"
)

// FlowFieldOn is what a switch holds when it is on.
const FlowFieldOn = "true"

// FlowField is one field of a node of the user's own kind.
type FlowField struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind,omitempty"`
	Options []string `json:"options,omitempty"`
	Default string   `json:"default,omitempty"`
}

// FlowKindMarks are the marks a node of the user's own kind can show on the
// canvas and in the menu of kinds. One that names none, or another, shows
// the mark of a script.
var FlowKindMarks = []string{"code", "bolt", "tag", "box", "doc", "globe", "link", "key", "bell", "clock", "flask", "send"}

// FlowKind is a node of the user's own: a Script node kept under a name.
type FlowKind struct {
	ID          string      `json:"id"`
	Home        string      `json:"home,omitempty"`
	Name        string      `json:"name"`
	About       string      `json:"about,omitempty"`
	Mark        string      `json:"mark,omitempty"`
	Version     int         `json:"version"`
	Fields      []FlowField `json:"fields,omitempty"`
	Script      FlowScript  `json:"script"`
	Exits       []FlowExit  `json:"exits,omitempty"`
	ChangedAtMs int64       `json:"changed_at_ms,omitempty"`
	DeletedAtMs int64       `json:"deleted_at_ms,omitempty"`
}
