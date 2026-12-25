package kit

import "kong/internal/agentproto"

// EngineName is an agent's product name.
func EngineName(engine string) string {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineClaude:
		return "Claude"
	case agentproto.EngineCodex:
		return "Codex"
	case agentproto.EngineAntigravity:
		return "Antigravity"
	case agentproto.EngineOpenCode:
		return "OpenCode"
	case agentproto.EnginePi:
		return "Pi"
	case agentproto.EngineGrok:
		return "Grok"
	case agentproto.EngineKimi:
		return "Kimi"
	case agentproto.EngineCursor:
		return "Cursor"
	}
	return engine
}
