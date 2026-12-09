package protocol

import (
	"crypto/rand"
	"fmt"
	"strings"
	"time"
)

const (
	// DefaultIdleTimeout is how long an idle persistent process stays alive before exit.
	// It matches the ACP and Pi defaults so provider reclaim behavior is consistent.
	DefaultIdleTimeout = 30 * time.Minute
	// DefaultMaxIdlePinDuration caps how long background tasks can pin an idle session.
	DefaultMaxIdlePinDuration = 4 * time.Hour
	// DefaultRetryBudgetTimeout bounds gateway/transient retry attempts per turn.
	DefaultRetryBudgetTimeout = 10 * time.Minute
	// DefaultMCPToolTimeoutMs sets MCP tool call timeout (65 minutes).
	DefaultMCPToolTimeoutMs = 65 * 60 * 1000
	// DefaultBootTimeout bounds CLI startup and initialize handshake.
	DefaultBootTimeout = 5 * time.Minute
	// DefaultMCPRegistrationTimeout bounds initialize when slow MCP servers are configured.
	DefaultMCPRegistrationTimeout = 90 * time.Second
	// DefaultControlTimeout bounds normal control_request/control_response round-trips.
	DefaultControlTimeout = 30 * time.Second
	// DefaultInterruptGrace waits for a clean abort result frame after sending interrupt.
	DefaultInterruptGrace = 2 * time.Second
	// MaxStreamJSONLineBytes bounds individual incoming NDJSON lines at 16 MiB.
	MaxStreamJSONLineBytes = 16 * 1024 * 1024
	// DefaultProcessGroupKillWait is how long SIGTERM waits before escalating to SIGKILL.
	DefaultProcessGroupKillWait = 250 * time.Millisecond

	ControlSubtypeInitialize          = "initialize"
	ControlSubtypeMCPSetServers       = "mcp_set_servers"
	ControlSubtypeSetMCPServers       = "set_mcp_servers"
	ControlSubtypeSetModel            = "set_model"
	ControlSubtypeApplyFlagSettings   = "apply_flag_settings"
	ControlSubtypeSetPermissionMode   = "set_permission_mode"
	ControlSubtypeGetSettings         = "get_settings"
	ControlSubtypeGetUsage            = "get_usage"
	ControlSubtypeInterrupt           = "interrupt"
	ControlSubtypeCanUseTool          = "can_use_tool"
	ControlSubtypeStopTask            = "stop_task"
	ControlSubtypeBackgroundTasks     = "background_tasks"
	ControlSubtypeRenameSession       = "rename_session"
	ControlSubtypeMCPElicitation      = "elicitation"
	ControlSubtypeUserDialog          = "request_user_dialog"
	ControlSubtypeMCPServerStatus     = "mcp_status"
	ControlSubtypeMCPAuthenticate     = "mcp_authenticate"
	ControlSubtypeMCPOAuthCallbackURL = "mcp_oauth_callback_url"
	ControlSubtypeReconnectMCPServer  = "mcp_reconnect"
	ControlSubtypeMCPReadResource     = "mcp_read_resource"
	ControlSubtypeMCPCall             = "mcp_call"
	ControlSubtypeHookCallback        = "hook_callback"

	// RootRefusalMarker matches Claude CLI's refusal when running bypass under root/sudo.
	RootRefusalMarker = "--dangerously-skip-permissions cannot be used with root/sudo privileges for security reasons"
	// ConversationMissingError matches Claude CLI's missing --resume conversation error.
	ConversationMissingError = "No conversation found with session ID:"
)

// GenerateUUIDv4 returns a random RFC 4122 version 4 UUID string.
func GenerateUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// IsUnsupportedControlSubtypeError reports whether an error indicates the CLI binary
// does not recognize a newer control request subtype.
func IsUnsupportedControlSubtypeError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "unsupported control request subtype") ||
		strings.Contains(lower, "unknown control request") ||
		strings.Contains(lower, "method not found")
}

// FormatBearerHeader ensures a non-empty auth token carries a "Bearer " prefix.
func FormatBearerHeader(token string) string {
	t := strings.TrimSpace(token)
	if t == "" {
		return ""
	}
	if len(t) >= 7 && strings.EqualFold(t[:7], "Bearer ") {
		return t
	}
	return "Bearer " + t
}
