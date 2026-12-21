//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
)

// Canonical built-in control tool names exposed by the dynamically scoped gateway.
const (
	ToolGoalComplete     = agentproto.CtrlMCPToolGoalComplete
	ToolBotReport        = agentproto.CtrlMCPToolBotReport
	ToolBotOffer         = agentproto.CtrlMCPToolBotOffer
	ToolBotRoutine       = agentproto.CtrlMCPToolBotRoutine
	ToolBotApps          = agentproto.CtrlMCPToolBotApps
	ToolBotAppCall       = agentproto.CtrlMCPToolBotAppCall
	ToolSecretRequest    = agentproto.CtrlMCPToolSecretRequest
	ToolSecretRun        = agentproto.CtrlMCPToolSecretRun
	ToolPersonalApps     = agentproto.CtrlMCPToolPersonalApps
	ToolBrowser          = agentproto.CtrlMCPToolBrowser
	ToolHandOver         = agentproto.CtrlMCPToolHandOver
	ToolKongAPI          = agentproto.CtrlMCPToolKongAPI
	ToolPlanExit         = agentproto.CtrlMCPToolPlanExit
	ToolPlanEnter        = agentproto.CtrlMCPToolPlanEnter
	ToolSessionRead      = "session_read"
	ToolWorktreeStatus   = "worktree_status"
	ToolWorktreeHandoff  = agentproto.CtrlMCPToolWorktreeHandoff
	ToolDeviceList       = "device_list"
	ToolDeviceOpen       = "device_open"
	ToolDeviceScreenshot = "device_screenshot"
	ToolDeviceClose      = "device_close"
	ToolRemoteExec       = agentproto.CtrlMCPToolRemoteExec
	ToolScheduleList     = "schedule_list"
	ToolScheduleSave     = "schedule_save"
	ToolScheduleRun      = "schedule_run"
	ToolScheduleDelete   = "schedule_delete"
	ToolServiceStart     = agentproto.CtrlMCPToolServiceStart
	ToolServiceStop      = "service_stop"
	ToolServiceList      = "service_list"
	ToolServiceLogs      = "service_logs"
	ToolRenderHTML       = "render_html"
	ToolPreviewHTML      = "preview_html"
	ToolRenderUI         = "render_ui"
)

// ServerInstructions is returned in the MCP initialize response so every
// provider knows how to keep long-running processes alive.
const ServerInstructions = "Start long-running session processes (dev servers, watchers, databases, workers) with service_start instead of a raw background shell command. Keep the command in the foreground; do not daemonize or fork. Detached services survive provider idle reclamation and Kong restarts. Use service_list, service_logs, and service_stop to manage them."

// DirectToolNames returns the long-blocking / delegation tools exposed on the direct MCP entry
// with longer timeouts and omitted from deferred/code-mode buckets (#49422).
func DirectToolNames() []string {
	return agentproto.CtrlMCPDirectToolNames()
}

// Machine-readable gateway error codes.
const (
	ErrCodeCapabilityDenied     = "capability_denied"
	ErrCodeToolGated            = "tool_gated"
	ErrCodeToolNotFound         = "tool_not_found"
	ErrCodeHandlerNotRegistered = "handler_not_registered"
	ErrCodeUnauthorized         = "unauthorized"
)

var (
	// ErrCapabilityDenied is returned whenever a caller lacks permission for a tool or target.
	ErrCapabilityDenied = errors.New(ErrCodeCapabilityDenied)
	// ErrToolGated is returned synchronously when a GateToolsUntil soft gate blocks a tool call.
	ErrToolGated = errors.New(ErrCodeToolGated)
	// ErrToolNotFound is returned when a requested tool is not registered on the gateway.
	ErrToolNotFound = errors.New(ErrCodeToolNotFound)
	// ErrHandlerNotRegistered is returned when an authorized tool has no handler wired yet.
	ErrHandlerNotRegistered = errors.New(ErrCodeHandlerNotRegistered)
	// ErrUnauthorized is returned when Bearer authentication fails or a session token was revoked.
	ErrUnauthorized = errors.New(ErrCodeUnauthorized)
)

// GatewayError carries a structured error code suitable for both Go callers and MCP CallToolResult.
type GatewayError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Tool    string `json:"tool,omitempty"`
}

func (e *GatewayError) Error() string {
	if e == nil {
		return ""
	}
	if e.Tool != "" {
		return fmt.Sprintf("%s (%s): %s", e.Code, e.Tool, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *GatewayError) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target {
	case ErrCapabilityDenied:
		return e.Code == ErrCodeCapabilityDenied
	case ErrToolGated:
		return e.Code == ErrCodeToolGated
	case ErrToolNotFound:
		return e.Code == ErrCodeToolNotFound
	case ErrHandlerNotRegistered:
		return e.Code == ErrCodeHandlerNotRegistered
	case ErrUnauthorized:
		return e.Code == ErrCodeUnauthorized
	case ErrConfirmationRequired:
		return e.Code == ErrCodeConfirmationRequired
	default:
		return false
	}
}

// IsCapabilityDenied reports whether err represents a capability_denied refusal.
func IsCapabilityDenied(err error) bool {
	return errors.Is(err, ErrCapabilityDenied)
}

// IsToolGatedError reports whether err represents a GateToolsUntil soft-gate refusal.
func IsToolGatedError(err error) bool {
	return errors.Is(err, ErrToolGated)
}

func capabilityDenied(toolName, msg string) error {
	return &GatewayError{
		Code:    ErrCodeCapabilityDenied,
		Message: msg,
		Tool:    toolName,
	}
}

// TargetCheck defines the authorization scope checked under lock before executing a control tool.
type TargetCheck int

const (
	// TargetCallerSelf allows modifying only the caller's own state
	// (e.g. plan_exit, plan_enter, goal_complete).
	TargetCallerSelf TargetCheck = iota
	// TargetLineageRead allows read-only access to the caller's own session or sessions within its
	// fork/sidechat lineage (enforced by the tool handler under store lookup).
	TargetLineageRead
	// TargetSessionCapability enforces unified session-domain read/write/confirm policy against liveSess.
	TargetSessionCapability
)

// CallerIdentity is resolved strictly from the authenticated Bearer Token SHA-256 hash
// (HTTP /mcp) or trusted in-process session binding (Codex fast path), NEVER from JSON tool args.
type CallerIdentity struct {
	SessionID string
}

// ToolHandler executes an authorized control tool invocation.
type ToolHandler func(ctx context.Context, caller CallerIdentity, args json.RawMessage) (json.RawMessage, error)

// ToolDecl describes a dynamically scoped control tool registered on the gateway.
type ToolDecl struct {
	Name          string
	Domain        string
	Action        string
	Description   string
	Risk          agentproto.CapabilityRisk
	CLIExposed    bool
	InputSchema   json.RawMessage
	ExposeToModel func(sess *agentproto.Session) bool
	TargetCheck   TargetCheck
	// NoEnginePrompt marks a write tool whose only effect is on the caller's
	// own Kong turn, so engines run it without their own approval prompt.
	NoEnginePrompt bool
	// NoReview marks a write tool Auto Review leaves alone in a bot's
	// session: it only keeps the bot's own notes, or is itself a question to
	// the user.
	NoReview bool

	// ResolveRisk optionally refines Risk from live session state and arguments (for example,
	// session_update escalating to confirm when raising runtime_mode).
	ResolveRisk func(sess *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk
}

var (
	schemaGoalComplete = json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string","description":"Concise summary of what was accomplished."},"evidence":{"type":"string","description":"Concrete verification evidence (tests, commands, diffs)."}},"required":["summary","evidence"],"additionalProperties":false}`)

	schemaOrcExitPlanMode = json.RawMessage(`{"type":"object","properties":{"plan":{"type":"string","description":"Approved implementation plan handed off to executor."},"handoff":{"type":"string","description":"Optional concise 10-20 line cross-agent handoff brief (goal, key decisions/constraints, target files & symbols, verification commands, risks) when the executor runs on a different agent runtime."}},"required":["plan"],"additionalProperties":false}`)

	schemaOrcEnterPlanMode = json.RawMessage(`{"type":"object","properties":{"reason":{"type":"string","description":"Why execution is returning to planner review."},"handoff":{"type":"string","description":"Optional concise 10-20 line cross-agent handoff brief (goal, completed work, modified files & functions, verification results, remaining blockers & next step) when the planner runs on a different agent runtime."}},"required":["reason"],"additionalProperties":false}`)

	schemaSessionRead = json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string","description":"Target session ID to read (defaults to \"self\")."},"item_id":{"type":"string","description":"Specific omitted item ID to read in full (supports text_offset paging)."},"text_offset":{"type":"integer","minimum":0,"description":"Unicode character offset for continuing long item text."},"view":{"type":"string","enum":["summary","messages","activity","export"],"description":"summary (metadata and token usage), messages (default), activity (all historical items), or export (complete transcript)."},"format":{"type":"string","enum":["markdown","json"],"description":"Export format when view is \"export\" (default \"markdown\")."},"include_limits":{"type":"boolean","description":"When view is \"summary\", also include cached account usage limits."},"after_position":{"type":"integer","minimum":-1,"description":"Read forward after this position (-1 starts from the beginning)."},"before_position":{"type":"integer","minimum":0,"description":"Read older items before this position (newest-first)."},"limit":{"type":"integer","minimum":1,"maximum":100,"description":"Max items per page (default 20, max 100)."},"max_chars_per_item":{"type":"integer","minimum":1,"maximum":20000,"description":"Max characters per item (default 4000, max 20000)."}}}`)

	schemaWorktreeStatus = json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string","description":"Target session ID (defaults to \"self\")."}},"additionalProperties":false}`)

	schemaWorktreeHandoff = json.RawMessage(`{"type":"object","properties":{"branch":{"type":"string","description":"Optional target branch name for the new worktree."},"base_ref":{"type":"string","description":"Optional base branch or ref to branch from."},"start_from_origin":{"type":"boolean","description":"Fetch and base on origin before creating the worktree."},"run_setup_script":{"type":"boolean","description":"Run the project's configured worktree setup script after creating the worktree (default true)."},"continuation_prompt":{"type":"string","description":"Optional follow-up prompt to automatically start a continuation turn in the new worktree. Leave empty when the user only asked to create or switch to a worktree; only set when the user explicitly requested continuing a specific task immediately after switching."},"repositories":{"type":"array","items":{"type":"string"},"description":"Optional subset of tracked repository relative paths for multi-repo task folders."}},"additionalProperties":false}`)

	schemaDeviceList = json.RawMessage(`{"type":"object","properties":{"host_id":{"type":"string","description":"Limit to one device host. Defaults to all hosts."}},"additionalProperties":false}`)

	schemaDeviceOpen = json.RawMessage(`{"type":"object","properties":{"device_id":{"type":"string","description":"Device id from device_list. Default: the booted or last used device."},"platform":{"type":"string","enum":["ios","android"],"description":"Needed with no device_id when both platforms exist."},"host_id":{"type":"string","description":"Host from device_list. Default local."}},"additionalProperties":false}`)

	schemaDeviceTarget = json.RawMessage(`{"type":"object","properties":{"device_id":{"type":"string","description":"Device. Default: the last one opened here."},"host_id":{"type":"string","description":"Optional device host id."}},"additionalProperties":false}`)

	schemaDeviceClose = json.RawMessage(`{"type":"object","properties":{"device_id":{"type":"string","description":"Device to close. None: close all here."},"host_id":{"type":"string","description":"Optional device host id."},"shutdown":{"type":"boolean","description":"Also turn it off. Default false."}},"additionalProperties":false}`)

	schemaRemoteExec = json.RawMessage(`{"type":"object","properties":{"command":{"type":"array","items":{"type":"string"},"minItems":1,"description":"Program and arguments to run without a TTY, for example [\"git\",\"status\"]. With shell set, pass exactly one element holding the script text."},"host":{"type":"string","description":"Target Kong device ID, host ID or label. Defaults to this device."},"shell":{"type":"string","description":"Run the single command element as a script through this shell, for example /bin/zsh or powershell. Use \"default\" for the login shell of the target device."},"cwd":{"type":"string","description":"Absolute working directory on the target device. Defaults to the user home directory."},"env":{"type":"object","additionalProperties":{"type":"string"},"description":"Extra environment variables for the command."},"stdin":{"type":"string","description":"Text piped to the command (at most 65536 bytes)."},"timeout_ms":{"type":"integer","minimum":1000,"maximum":600000,"description":"Overall time limit in milliseconds (default 120000)."},"max_output_bytes":{"type":"integer","minimum":1024,"maximum":8388608,"description":"Per-stream output cap in bytes (default 65536 for sessions)."}},"required":["command"],"additionalProperties":false}`)

	schemaServiceStart = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Short human-readable service name. Defaults to the command basename."},"command":{"type":"string","description":"Shell command to start the service in the foreground, for example \"npm run dev\". Do not daemonize or fork; the started process must stay in the foreground."},"cwd":{"type":"string","description":"Optional working directory inside the session workspace. Defaults to the session cwd."},"port":{"type":"integer","minimum":1,"maximum":65535,"description":"Expected TCP port. When omitted, Kong tries to detect the first listening port owned by the service."},"wait_ms":{"type":"integer","minimum":0,"maximum":10000,"description":"How long to wait for the process to survive startup (default 1200ms)."},"env":{"type":"object","additionalProperties":{"type":"string"},"description":"Extra environment variables for the service."}},"required":["command"],"additionalProperties":false}`)

	schemaServiceTarget = json.RawMessage(`{"type":"object","properties":{"service":{"type":"string","description":"Service id or name from service_list."}},"required":["service"],"additionalProperties":false}`)

	schemaServiceLogs = json.RawMessage(`{"type":"object","properties":{"service":{"type":"string","description":"Service id or name from service_list."},"tail":{"type":"integer","minimum":1,"maximum":1000,"description":"Number of log lines to return (default 200)."}},"required":["service"],"additionalProperties":false}`)

	schemaRenderHTML = json.RawMessage(`{"type":"object","properties":{"html":{"type":"string","description":"HTML fragment to show as a card: markup only, without a doctype, <html>, <head> or <body>, at most 1048576 bytes. Inline CSS and JavaScript are allowed."},"title":{"type":"string","description":"Short title naming the card."}},"required":["html"],"additionalProperties":false}`)

	schemaPreviewHTML = json.RawMessage(`{"type":"object","properties":{"html":{"type":"string","description":"HTML fragment to render off-screen before render_html, without doctype, <html>, <head> or <body>."},"title":{"type":"string","description":"Optional title for the preview card."},"width":{"type":"integer","minimum":240,"maximum":1440,"description":"Viewport width in CSS pixels: 760 (default) is a desktop answer, 360 a phone."},"appearance":{"type":"string","enum":["light","dark"],"description":"Color scheme to preview (default light)."}},"required":["html"],"additionalProperties":false}`)

	schemaRenderUI = json.RawMessage(`{"type":"object","properties":{"title":{"type":"string","description":"Short title for the native card."},"subtitle":{"type":"string","description":"Optional short subtitle."},"blocks":{"type":"array","minItems":1,"maxItems":64,"description":"Ordered native UI blocks: metrics, chart (bar/line/progress), table, list (kv/timeline/checklist), comparison, tabs, callout, actions, text, divider.","items":{"type":"object","properties":{"type":{"type":"string","enum":["metrics","chart","table","list","comparison","tabs","callout","actions","text","divider"]},"title":{"type":"string"},"subtitle":{"type":"string"},"body":{"type":"string"},"text":{"type":"string"},"muted":{"type":"boolean"},"tone":{"type":"string","enum":["neutral","positive","negative","warn","accent","info","success","danger"]},"kind":{"type":"string","enum":["bar","line","progress"]},"variant":{"type":"string","enum":["kv","timeline","checklist"]},"unit":{"type":"string"},"stacked":{"type":"boolean"},"sortable":{"type":"boolean"},"labels":{"type":"array","items":{"type":"string"}},"series":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"tone":{"type":"string"},"values":{"type":"array","items":{"type":"number"}}},"required":["name","values"]}},"columns":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string"},"align":{"type":"string","enum":["start","center","end"]}},"required":["label"]}},"rows":{"type":"array","items":{"type":"array","items":{"type":"string"}}},"items":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string"},"value":{"type":"string"},"delta":{"type":"string"},"tone":{"type":"string"},"title":{"type":"string"},"subtitle":{"type":"string"},"badge":{"type":"string"},"status":{"type":"string"},"checked":{"type":"boolean"},"style":{"type":"string","enum":["primary","secondary"]},"prompt":{"type":"string"},"copy_text":{"type":"string"}}}},"compare":{"type":"array","items":{"type":"object","properties":{"title":{"type":"string"},"badge":{"type":"string"},"recommended":{"type":"boolean"},"rows":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string"},"value":{"type":"string"}},"required":["label","value"]}}},"required":["title","rows"]}},"tabs":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string"},"blocks":{"type":"array","items":{"type":"object"}}},"required":["label","blocks"]}}},"required":["type"]}}},"required":["blocks"],"additionalProperties":false}`)
)

// BuiltInToolDecls returns the canonical built-in control tool declarations.
func BuiltInToolDecls() []ToolDecl {
	return allBuiltInToolDecls()
}

func builtInCoreToolDecls() []ToolDecl {
	return []ToolDecl{
		{
			Name:          ToolGoalComplete,
			Domain:        "goal",
			Action:        "complete",
			Description:   "Mark the active root session Goal complete after verifying all criteria with concrete evidence.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaGoalComplete,
			ExposeToModel: exposeGoalComplete,
			TargetCheck:   TargetCallerSelf,
			NoReview:      true,
		},
		{
			Name:          ToolPlanExit,
			Domain:        "plan",
			Action:        "exit",
			Description:   "Finalize the current plan and transition the Orchestrator from planning to execution.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaOrcExitPlanMode,
			ExposeToModel: exposeOrcExitPlanMode,
			TargetCheck:   TargetCallerSelf,
			NoReview:      true,
		},
		{
			Name:          ToolPlanEnter,
			Domain:        "plan",
			Action:        "enter",
			Description:   "Hand control from executor back to planner review with a concise reason.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaOrcEnterPlanMode,
			ExposeToModel: exposeOrcEnterPlanMode,
			TargetCheck:   TargetCallerSelf,
			NoReview:      true,
		},
		{
			Name:          ToolWorktreeStatus,
			Domain:        "worktree",
			Action:        "status",
			Description:   "Inspect whether the current session is in a local Git checkout or an isolated worktree, its branch, dirty files, and whether it can hand off into a worktree.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   schemaWorktreeStatus,
			ExposeToModel: func(*agentproto.Session) bool { return false },
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolWorktreeHandoff,
			Domain:        "worktree",
			Action:        "handoff",
			Description:   "Move the current local Git session into a newly created isolated Git worktree. Leave continuation_prompt empty when the user only asks to open or switch to a worktree; pass continuation_prompt only when the user explicitly asked to continue a specific task inside the new worktree right away.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaWorktreeHandoff,
			ExposeToModel: func(*agentproto.Session) bool { return false },
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolDeviceList,
			Domain:        "device",
			Action:        "list",
			Description:   "List iOS Simulators and Android Emulators on every device host, what each host can run, and what is open in this session's Device panel. Call before device_open when you do not know a device id.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   schemaDeviceList,
			ExposeToModel: func(*agentproto.Session) bool { return false },
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolDeviceOpen,
			Domain:        "device",
			Action:        "open",
			Description:   "Open a simulator or emulator for this session. Pass device_id and host_id from device_list. Boots it if needed and shows it in the user's Device panel. Returns the agent-device CLI call pinned to that device. Drive the device with that CLI.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaDeviceOpen,
			ExposeToModel: func(*agentproto.Session) bool { return false },
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolDeviceScreenshot,
			Domain:        "device",
			Action:        "screenshot",
			Description:   "Get a PNG of an open device's screen. For taps and text, use the agent-device CLI.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   schemaDeviceTarget,
			ExposeToModel: func(*agentproto.Session) bool { return false },
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolDeviceClose,
			Domain:        "device",
			Action:        "close",
			Description:   "Remove a device from this session's Device panel. shutdown=true also turns it off.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaDeviceClose,
			ExposeToModel: func(*agentproto.Session) bool { return false },
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolRemoteExec,
			Domain:        "remote",
			Action:        "exec",
			Description:   "Run a non-interactive command on this device or on another connected Kong device (host ID or label) and return its stdout, stderr and exit code. Output is capped, so prefer commands with compact output.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaRemoteExec,
			ExposeToModel: exposeRootSessionCapability,
			TargetCheck:   TargetSessionCapability,
		},
	}
}

func allBuiltInToolDecls() []ToolDecl {
	base := builtInCoreToolDecls()
	base = append(base, builtInBotToolDecls()...)
	base = append(base, browserToolDecls()...)
	base = append(base, roomToolDecls()...)
	base = append(base, builtInSessionToolDecls()...)
	base = append(base, builtInServiceToolDecls()...)
	base = append(base, builtInUIToolDecls()...)
	return append(base, builtInWorkspaceToolDecls()...)
}

// exposeRenderHTML offers the card renderer to root sessions, which are the
// conversations with a timeline of their own; child sessions keep the
// narrower tool set they already have. The same predicate gates the visual
// guidance in SessionBaseInstructions.
func exposeRenderHTML(sess *agentproto.Session) bool {
	return sess != nil && agentsvc.SessionExposesRenderHTML(*sess)
}

func builtInUIToolDecls() []ToolDecl {
	return []ToolDecl{
		{
			Name:          ToolRenderUI,
			Domain:        "ui",
			Action:        "render_native",
			Description:   "Show a native Kong UI card inline in the conversation. Prefer this over render_html for structured dashboards, KPIs, bar/line/progress charts, sortable tables, timelines, checklists, side-by-side comparisons, tabbed breakdowns, and follow-up action buttons. Native cards match Kong's theme, zoom, and touch, fit phone and desktop widths, and open full screen. Keep labels, metric values, and table cells short; wide tables scroll sideways on phones.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    false,
			InputSchema:   schemaRenderUI,
			ExposeToModel: exposeRenderHTML,
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolPreviewHTML,
			Domain:        "ui",
			Action:        "preview",
			Description:   "Render an HTML fragment off-screen before calling render_html and return its measured contentHeight, overflowX flag, consoleMessages, missingImages, layoutWarnings (text touching the card's edge, text under 11px, text cut off, an outer block that pads itself), and a PNG screenshot so layout, font wrapping, and script errors can be verified and fixed first. The screenshot shows the card's content area: Kong draws the title above it.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    false,
			InputSchema:   schemaPreviewHTML,
			ExposeToModel: exposeRenderHTML,
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolRenderHTML,
			Domain:        "ui",
			Action:        "render",
			Description:   "Show a custom interactive HTML card inline in the conversation when a visual needs freeform Canvas/SVG diagrams, simulations, maps, or custom HTML/JS beyond render_ui blocks. Pass a complete HTML fragment with inline CSS and JavaScript, without a doctype, <html>, <head> or <body>. Common CDN scripts and fonts are allowed. Kong frames the card: it draws the title and gives the content even inner spacing, so add no outer padding, border, background or heading repeating the title, and put a map, canvas, image or band meant to reach the card's edges in a top-level .bleed element. Plain elements already look like Kong (headings and paragraphs, button, input, select, textarea, table, lists, code, kbd, blockquote, details), so write CSS only for layout and what should differ, and build from the base styles so the card matches Kong in light and dark: the tokens (var(--primary), --foreground, --muted-foreground, --border, --card, --accent, --green, --red), the components (.btn, .btn-primary, .nav-pills tabs, .card, .card-outline, .stack, .viz-grid, .viz-stat, .viz-badge, .table, .progress) and the inherited text size, sized in em. The card is read on phones (about 340px wide) as well as desktops, and opens full screen at any width: use fluid layouts such as the base viz-grid, size SVG and canvas to their container, wrap wide tables in .table-responsive, and avoid fixed widths over 320px and vh units. SVG text shrinks with its viewBox, so put axis labels and legends in HTML beside the SVG, or size them to stay at least 11px at 340px wide. Call preview_html first for complex layouts, at width 360 as well as 760, avoid pasting HTML into the answer, and keep the answer text brief.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    false,
			InputSchema:   schemaRenderHTML,
			ExposeToModel: exposeRenderHTML,
			TargetCheck:   TargetCallerSelf,
		},
	}
}

func builtInServiceToolDecls() []ToolDecl {
	expose := func(sess *agentproto.Session) bool {
		return sess != nil && !sess.IsHiddenChild() && strings.TrimSpace(sess.Lineage.ParentSessionID) == ""
	}
	return []ToolDecl{
		{
			Name:          ToolServiceStart,
			Domain:        "service",
			Action:        "start",
			Description:   "Start a long-running process (dev server, watcher, database, worker) that must survive the agent going idle. Detached services are owned by the session and are not killed when the provider process is reclaimed. Use this instead of a raw background shell command for anything that should keep running across turns. A bot also starts a long command that ends by itself this way: Kong wakes it when the command ends.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaServiceStart,
			ExposeToModel: expose,
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolServiceStop,
			Domain:        "service",
			Action:        "stop",
			Description:   "Stop a detached session service by id or name. This terminates the service process tree, not the agent.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaServiceTarget,
			ExposeToModel: expose,
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolServiceList,
			Domain:        "service",
			Action:        "list",
			Description:   "List detached services owned by this session with state, pid, port, and log path.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   json.RawMessage(`{"type":"object","additionalProperties":false}`),
			ExposeToModel: expose,
			TargetCheck:   TargetCallerSelf,
		},
		{
			Name:          ToolServiceLogs,
			Domain:        "service",
			Action:        "logs",
			Description:   "Read the last log lines of a detached session service.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   schemaServiceLogs,
			ExposeToModel: expose,
			TargetCheck:   TargetCallerSelf,
		},
	}
}

func builtInDeclByName(name string) (ToolDecl, bool) {
	for _, decl := range BuiltInToolDecls() {
		if decl.Name == name {
			return decl, true
		}
	}
	return ToolDecl{}, false
}

func allSchedulersNil(sess *agentproto.Session) bool {
	return sess == nil || (sess.Schedulers.Goal == nil && sess.Schedulers.Orchestrator == nil)
}

func hasControlOrHistoryTools(sess *agentproto.Session) bool {
	if sess == nil {
		return false
	}
	return !allSchedulersNil(sess) || sess.NeedsThreadReadTool()
}

func exposeThreadRead(sess *agentproto.Session) bool {
	return sess != nil && sess.NeedsThreadReadTool()
}

func isGoalActive(sess *agentproto.Session) bool {
	return sess != nil &&
		sess.Schedulers.Goal != nil &&
		strings.EqualFold(strings.TrimSpace(sess.Schedulers.Goal.Status), "active")
}

func isOrchestratorActive(sess *agentproto.Session) bool {
	return sess != nil &&
		sess.Schedulers.Orchestrator != nil &&
		sess.Schedulers.Orchestrator.Enabled
}

func normalizedOrchestratorPhase(sess *agentproto.Session) string {
	if !isOrchestratorActive(sess) {
		return ""
	}
	phase := strings.ToLower(strings.TrimSpace(sess.Schedulers.Orchestrator.Phase))
	if phase == "" {
		return "plan"
	}
	return phase
}

func buildCallerIdentity(sessionID string) CallerIdentity {
	return CallerIdentity{SessionID: strings.TrimSpace(sessionID)}
}

func isNonRootChild(sess *agentproto.Session) bool {
	if sess == nil {
		return true
	}
	if sess.IsHiddenChild() {
		return true
	}
	return strings.TrimSpace(sess.Lineage.ParentSessionID) != ""
}

// exposeGoalComplete implements:
// - Root sessions ONLY (sidechats, subagents and room members started as children NEVER see goal_complete)
// - Goal solo -> exposed
// - Goal + Orchestrator -> exposed in plan/plan_review ONLY; HIDDEN in execute so Executor cannot bypass Planner sign-off
func exposeGoalComplete(sess *agentproto.Session) bool {
	if !isGoalActive(sess) {
		return false
	}
	if isNonRootChild(sess) {
		return false
	}
	if isOrchestratorActive(sess) {
		phase := normalizedOrchestratorPhase(sess)
		return phase == "plan" || phase == "plan_review"
	}
	return true
}

// exposeOrcExitPlanMode exposes plan_exit during Orchestrator plan/plan_review.
func exposeOrcExitPlanMode(sess *agentproto.Session) bool {
	if !isOrchestratorActive(sess) {
		return false
	}
	phase := normalizedOrchestratorPhase(sess)
	return phase == "plan" || phase == "plan_review"
}

// exposeOrcEnterPlanMode exposes plan_enter during Orchestrator execute.
func exposeOrcEnterPlanMode(sess *agentproto.Session) bool {
	if !isOrchestratorActive(sess) {
		return false
	}
	return normalizedOrchestratorPhase(sess) == "execute"
}

type parsedToolArgs struct {
	SessionID       string `json:"session_id"`
	TargetSessionID string `json:"target_session_id"`
}

func parseArgsForPolicy(raw json.RawMessage) parsedToolArgs {
	var parsed parsedToolArgs
	if len(raw) == 0 {
		return parsed
	}
	_ = json.Unmarshal(raw, &parsed)
	parsed.SessionID = strings.TrimSpace(parsed.SessionID)
	parsed.TargetSessionID = strings.TrimSpace(parsed.TargetSessionID)
	return parsed
}

func checkTargetAccess(
	targetCheck TargetCheck,
	toolName string,
	risk agentproto.CapabilityRisk,
	caller CallerIdentity,
	liveSess *agentproto.Session,
	rawArgs json.RawMessage,
) error {
	args := parseArgsForPolicy(rawArgs)

	switch targetCheck {
	case TargetCallerSelf:
		if args.SessionID != "" && !strings.EqualFold(args.SessionID, "self") && args.SessionID != caller.SessionID {
			return capabilityDenied(toolName, "cannot target another session from a caller-self tool")
		}
		if args.TargetSessionID != "" && !strings.EqualFold(args.TargetSessionID, "self") && args.TargetSessionID != caller.SessionID {
			return capabilityDenied(toolName, "cannot target another session from a caller-self tool")
		}
		if toolName == ToolGoalComplete {
			if !exposeGoalComplete(liveSess) {
				return capabilityDenied(toolName, "goal_complete is not permitted in the current session role or phase")
			}
		}
		return nil

	case TargetLineageRead:
		if !exposeThreadRead(liveSess) {
			return capabilityDenied(toolName, "thread history reading is not exposed for this session")
		}
		return nil

	case TargetSessionCapability:
		return checkSessionCapabilityAccess(toolName, risk, liveSess, rawArgs)

	default:
		return capabilityDenied(toolName, "unknown target authorization policy")
	}
}
