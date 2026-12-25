package kongproto

import "encoding/json"

// A project can ask an agent to follow rules and to start programs: hooks and
// tool servers. When a chat works in the folder of another computer, that
// computer reads what its project asks for and runs the programs, and the
// chat's computer hands them to the agent (docs/specs/chat-home.md, section 6).

// ProjectSetupInput asks what the project of a lent folder sets up for an agent.
type ProjectSetupInput struct {
	WSFSAuth
	Engine      string `json:"engine"`
	MinWriteSeq uint64 `json:"min_write_seq,omitempty"`
	MountRoot   string `json:"mount_root,omitempty"`
}

// ProjectSetup is what the project asks of one kind of agent, apart from what
// the agent reads by itself in the folder. Paths in it are those of the mount.
type ProjectSetup struct {
	// Hooks run in the order they are listed.
	Hooks []ProjectHook `json:"hooks,omitempty"`
	// HooksOff tells that the project turns every hook off.
	HooksOff bool            `json:"hooks_off,omitempty"`
	Servers  []ProjectServer `json:"servers,omitempty"`
	// Env is set for the commands the agent runs.
	Env map[string]string `json:"env,omitempty"`
	// Settings are the project's other settings, as the project wrote them. The
	// order inside one can matter to the agent.
	Settings map[string]json.RawMessage `json:"settings,omitempty"`
	// Rules is the text of instruction files in folders above the lent one.
	Rules string `json:"rules,omitempty"`
	// Withheld are the files of the project that are not shown in the mount.
	Withheld []string `json:"withheld,omitempty"`
	// Trusted tells that the user lets Pi use what the project brings. Pi asks
	// for this once for each folder, and remembers it on that computer.
	Trusted bool `json:"trusted,omitempty"`
}

// ProjectHook is one thing to do at a moment in the agent's work.
type ProjectHook struct {
	// ID comes from what the hook says, so a changed hook is another hook.
	ID      string `json:"id"`
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitempty"`
	// Program tells that the hook starts a program or calls an address, which
	// only the project's computer does. The other kinds ask the model.
	Program bool `json:"program,omitempty"`
	// Handler is the hook as the project wrote it, without what it starts when
	// Program is set.
	Handler map[string]any `json:"handler,omitempty"`
	// Shows is the command or address of the hook, for the user to read before
	// they approve it. Nothing here runs it.
	Shows string `json:"shows,omitempty"`
}

// ProjectServer is a tool server of the project.
type ProjectServer struct {
	Name string `json:"name"`
	// URL is set for a server on the internet, which the agent reaches by
	// itself. Every other server runs on the project's computer.
	URL     string            `json:"url,omitempty"`
	SSE     bool              `json:"sse,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Options are the agent's own settings for the server, such as time limits.
	Options map[string]any `json:"options,omitempty"`
}

// ProjectHookInput runs one hook of the project on its computer.
type ProjectHookInput struct {
	WSFSAuth
	Engine      string `json:"engine"`
	ID          string `json:"id"`
	MinWriteSeq uint64 `json:"min_write_seq,omitempty"`
	MountRoot   string `json:"mount_root,omitempty"`
	// Input is what the agent wrote to the hook.
	Input string `json:"input,omitempty"`
}

// SessionHookInput runs a hook for an agent on this computer, whose project is
// on another one.
type SessionHookInput struct {
	SessionID string `json:"session_id"`
	ID        string `json:"id"`
	Input     string `json:"input,omitempty"`
}

// ProjectHookOutput is what the hook answered. The agent reads it as if it had
// started the hook itself.
type ProjectHookOutput struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
	// Before are shell lines the hook left for the commands that come later
	// (CLAUDE_ENV_FILE). They go into WorkspaceExecInput.Before.
	Before       string   `json:"before,omitempty"`
	ChangedPaths []string `json:"changed_paths,omitempty"`
	WorkspaceGen uint64   `json:"workspace_gen,omitempty"`
}

// ProjectServerPath is where the computer with the project connects a chat to
// one of the project's tool servers.
const ProjectServerPath = "/api/workspace/server"

// ProjectServerOpen is the first line on that connection. The answer is one
// line as well, a ProjectServerOpened. After it, each line is a message of the
// tool server protocol.
type ProjectServerOpen struct {
	WSFSAuth
	Engine    string `json:"engine"`
	Name      string `json:"name"`
	MountRoot string `json:"mount_root,omitempty"`
}

type ProjectServerOpened struct {
	Error *APIError `json:"error,omitempty"`
}

// SessionServerPath is where an agent's Kong command connects to a tool server
// of the project, on the agent's own computer. The first line is a
// SessionServerOpen, and each line after it a message of the protocol.
const SessionServerPath = "/api/session/server"

type SessionServerOpen struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
}
