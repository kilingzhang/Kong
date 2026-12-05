package agentproto

// Codex auth phases describe an interactive ChatGPT device-code sign-in started from Kong.
const (
	CodexAuthPhaseIdle      = "idle"
	CodexAuthPhaseStarting  = "starting"
	CodexAuthPhaseWaiting   = "waiting"
	CodexAuthPhaseFailed    = "failed"
	CodexAuthPhaseCancelled = "cancelled"
)

// CodexAuthState tracks an in-flight Codex sign-in flow.
type CodexAuthState struct {
	Phase           string `json:"phase"`
	FlowID          string `json:"flow_id,omitempty"`
	VerificationURL string `json:"verification_url,omitempty"`
	UserCode        string `json:"user_code,omitempty"`
	Message         string `json:"message,omitempty"`
}
