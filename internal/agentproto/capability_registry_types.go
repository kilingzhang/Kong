package agentproto

import (
	"encoding/json"
	"strings"
)

// CapabilityRisk classifies the side-effect level of a unified Kong MCP/CLI capability.
type CapabilityRisk string

const (
	CapabilityRiskRead    CapabilityRisk = "read"
	CapabilityRiskWrite   CapabilityRisk = "write"
	CapabilityRiskConfirm CapabilityRisk = "confirm"
)

// NormalizeCapabilityRisk returns a valid CapabilityRisk, defaulting to write for unknown values.
func NormalizeCapabilityRisk(raw CapabilityRisk) CapabilityRisk {
	switch CapabilityRisk(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case CapabilityRiskRead:
		return CapabilityRiskRead
	case CapabilityRiskWrite:
		return CapabilityRiskWrite
	case CapabilityRiskConfirm:
		return CapabilityRiskConfirm
	default:
		return CapabilityRiskWrite
	}
}

// IsValid reports whether r is one of the canonical capability risk levels.
func (r CapabilityRisk) IsValid() bool {
	switch r {
	case CapabilityRiskRead, CapabilityRiskWrite, CapabilityRiskConfirm:
		return true
	default:
		return false
	}
}

// CapabilityDescriptor describes a single capability registered in Kong's unified registry.
// Both MCP tool schemas (kong-ctrlmcp) and CLI subcommands (kong <domain> <action>) derive from it.
type CapabilityDescriptor struct {
	Name        string          `json:"name"`
	Domain      string          `json:"domain"`
	Action      string          `json:"action"`
	Description string          `json:"description"`
	Risk        CapabilityRisk  `json:"risk"`
	CLIExposed  bool            `json:"cli_exposed"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

// CapabilityListRequest filters the unified capability catalog returned by capability.list.
type CapabilityListRequest struct {
	Domain  string `json:"domain,omitempty"`
	CLIOnly bool   `json:"cli_only,omitempty"`
}

// CapabilityListResult returns registered capability descriptors in deterministic registration order.
type CapabilityListResult struct {
	Capabilities []CapabilityDescriptor `json:"capabilities"`
}

// CapabilityInvokeRequest invokes a registered capability over RPC (used by the kong CLI thin shell).
type CapabilityInvokeRequest struct {
	Name      string          `json:"name,omitempty"`
	Domain    string          `json:"domain,omitempty"`
	Action    string          `json:"action,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Confirmed bool            `json:"confirmed,omitempty"`
	Args      json.RawMessage `json:"args,omitempty"`
}

// CapabilityInvokeResult returns the structured JSON payload produced by capability.invoke.
type CapabilityInvokeResult struct {
	Name   string          `json:"name"`
	Domain string          `json:"domain"`
	Action string          `json:"action"`
	Risk   CapabilityRisk  `json:"risk"`
	Result json.RawMessage `json:"result,omitempty"`
}
