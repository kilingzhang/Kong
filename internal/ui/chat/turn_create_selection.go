package chat

import "kong/internal/agentproto"

func applyCreateTurnSelectionFields(dst map[string]any, req AgentTurnSubmitRequest, ctxWindow string, alwaysThinking *bool, ultracode bool) {
	if req.Model != "" {
		dst["model"] = req.Model
	}
	if req.Effort != "" {
		dst["reasoning_effort"] = req.Effort
	}
	if req.SandboxMode != "" {
		dst["runtime_mode"] = agentproto.NormalizeRuntimeMode(req.SandboxMode)
	}
	if req.ServiceTier != "" {
		dst["service_tier"] = req.ServiceTier
	}
	if ctxWindow != "" {
		dst["context_window"] = ctxWindow
	}
	if alwaysThinking != nil {
		dst["always_thinking"] = *alwaysThinking
	}
	if ultracode {
		dst["ultracode"] = true
	}
}
