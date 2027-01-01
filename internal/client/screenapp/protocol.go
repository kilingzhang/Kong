// Package screenapp links Kong to the apps that each show one computer's
// screen. A screen app is Kong started with Arg: it has its own window, Dock
// icon and name, so that Cmd+Tab moves between computers. The two talk over the
// app's stdin and stdout, one JSON message to a line, and the app ends itself
// when its stdin closes.
package screenapp

import (
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
)

// Arg is the launch argument that makes Kong a screen app.
const Arg = "--screen-app"

// Context is what a screen app takes from the main app, sent when it starts
// and again when it changes.
type Context struct {
	StateDir    string                 `json:"state_dir"`
	Preferences prefs.Preferences      `json:"preferences"`
	Hosts       []kongproto.HostRecord `json:"hosts"`
	// Links is where the main app's link to each computer stands, by record
	// ID, for the screen app's connection badge.
	Links map[string]HostLink `json:"links,omitempty"`
}

// HostLink is where the link to one computer stands.
type HostLink struct {
	// Path is the road the link takes: "lan", "direct", "tailnet", "relay",
	// or "ssh".
	Path       string `json:"path,omitempty"`
	Connected  bool   `json:"connected,omitempty"`
	Connecting bool   `json:"connecting,omitempty"`
	// LastSeenMs is when a computer that is out of reach was last there.
	LastSeenMs int64             `json:"last_seen_ms,omitempty"`
	Wake       gateway.WakeState `json:"wake,omitempty"`
}

// CommandKind names what the main app asks of a screen app.
type CommandKind string

const (
	// CommandOpen is the first message: the computer to show, and the context.
	CommandOpen        CommandKind = "open"
	CommandContext     CommandKind = "context"
	CommandShow        CommandKind = "show"
	CommandMiniMonitor CommandKind = "mini_monitor"
	CommandClose       CommandKind = "close"
)

// Command goes from the main app to a screen app.
type Command struct {
	Kind    CommandKind           `json:"kind"`
	Host    *kongproto.HostRecord `json:"host,omitempty"`
	Context *Context              `json:"context,omitempty"`
}

// EventKind names what a screen app tells the main app.
type EventKind string

const (
	// EventReady says the window is up and the app may be brought forward.
	EventReady     EventKind = "ready"
	EventReport    EventKind = "report"
	EventHostPrefs EventKind = "host_prefs"
	// EventWake asks the main app to wake Host.
	EventWake EventKind = "wake"
	// EventPrefs carries Remote Desktop options changed in the screen app.
	EventPrefs EventKind = "prefs"
	// EventDock asks the main app to take the screen into its side panel.
	EventDock       EventKind = "dock"
	EventSnapshot   EventKind = "snapshot"
	EventSettings   EventKind = "settings"
	EventDiagnostic EventKind = "diagnostic"
)

// Event goes from a screen app to the main app.
type Event struct {
	Kind       EventKind                       `json:"kind"`
	Report     *Report                         `json:"report,omitempty"`
	Host       *kongproto.HostRecord           `json:"host,omitempty"`
	Prefs      *prefs.RemoteDesktopPreferences `json:"prefs,omitempty"`
	Snapshot   *Snapshot                       `json:"snapshot,omitempty"`
	Section    string                          `json:"section,omitempty"`
	Diagnostic *Diagnostic                     `json:"diagnostic,omitempty"`
}

// Report is the state of a screen app's session, for the main app's session
// list and connections monitor.
type Report struct {
	Label            string  `json:"label"`
	Phase            string  `json:"phase"`
	Tier             string  `json:"tier"`
	Controlling      bool    `json:"controlling"`
	ReconnectAttempt int     `json:"reconnect_attempt"`
	MiniMonitor      bool    `json:"mini_monitor"`
	TransportKind    string  `json:"transport_kind"`
	PathKind         string  `json:"path_kind"`
	RTTMs            int64   `json:"rtt_ms"`
	BitrateBps       float64 `json:"bitrate_bps"`
	TxBytes          uint64  `json:"tx_bytes"`
	RxBytes          uint64  `json:"rx_bytes"`
	Codec            string  `json:"codec"`
	FPS              int     `json:"fps"`
	Width            int     `json:"width"`
	Height           int     `json:"height"`
	LossPct          float64 `json:"loss_pct"`
}

// Snapshot is a picture of the remote screen for the active chat.
type Snapshot struct {
	PNG   []byte `json:"png"`
	Title string `json:"title"`
}

// Diagnostic is one event for the main app's diagnostic log.
type Diagnostic struct {
	Category string         `json:"category"`
	Event    string         `json:"event"`
	Fields   map[string]any `json:"fields,omitempty"`
}
