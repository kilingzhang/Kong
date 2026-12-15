package agentproto

import "testing"

func TestCreateSessionSelection(t *testing.T) {
	on := true
	asked := CreateSessionOptions{
		Engine: EngineClaude, Model: "opus", ReasoningEffort: "high", ServiceTier: "fast",
		ContextWindow: "1m", AlwaysThinking: &on, Ultracode: true,
	}
	with := func(sel ExecutionProfile) ExecutionProfile {
		opts := asked
		opts.UserSelection = &sel
		return opts.Selection()
	}

	plain := asked.Selection()
	device := with(ExecutionProfile{ServerID: "peer"})
	if device.ServerID != "peer" {
		t.Fatalf("lost the device: %+v", device)
	}
	device.ServerID = ""
	for name, got := range map[string]ExecutionProfile{"no selection": plain, "only a device": device} {
		if EngineForProfile(got) != EngineClaude || got.Model != "opus" || got.Effort != "high" || got.ServiceTier != "fast" ||
			got.ContextWindow != "1m" || got.AlwaysThinking == nil || !*got.AlwaysThinking || !got.Ultracode {
			t.Errorf("%s: %+v", name, got)
		}
	}

	if got := with(ExecutionProfile{ProviderInstanceID: "claude:work"}); got.Driver != DriverClaude || got.ProviderInstanceID != "claude:work" || got.Model != "opus" {
		t.Errorf("another account of the same agent: %+v", got)
	}
	if got := with(ExecutionProfile{Driver: DriverCodex}); got.Model != "" || got.Effort != "" || got.Ultracode {
		t.Errorf("another agent took over the model: %+v", got)
	}
	if got := with(ExecutionProfile{Driver: DriverClaude, Model: "haiku"}); got.Model != "haiku" || got.Effort != "" || got.ContextWindow != "" {
		t.Errorf("another model took over the settings: %+v", got)
	}
}
