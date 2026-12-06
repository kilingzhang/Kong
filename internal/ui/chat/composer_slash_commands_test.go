package chat

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

type slashPopupTestHost struct {
	*fakeChatHost
	claudeSlash []string
	agySlash    []string
}

func (h *slashPopupTestHost) BlockWorkspaceServerID(*kit.UIBlock) string {
	return gateway.LocalServerID
}

func (h *slashPopupTestHost) EngineInstalledStatusForServer(string, string) (bool, bool) {
	return true, true
}

func (h *slashPopupTestHost) SupportsManualCompactionForServer(string, string) bool {
	return true
}

func (h *slashPopupTestHost) SupportsNativeReviewForServer(string, string) bool {
	return true
}

func (h *slashPopupTestHost) ProviderCapabilitiesForServer(string, string) agentproto.ProviderCapabilities {
	return agentproto.ProviderCapabilities{SupportsFastMode: true}
}

func (h *slashPopupTestHost) ClaudeStatusForServer(string) (agentproto.ClaudeStatus, bool) {
	return agentproto.ClaudeStatus{}, false
}

func (h *slashPopupTestHost) ClaudeSlashCommandsForServer(string) []string {
	return h.claudeSlash
}

func (h *slashPopupTestHost) AntigravitySlashCommandsForServer(string) []string {
	return h.agySlash
}

func TestBuildAgentComposerSlashItemsExcludesComposerControls(t *testing.T) {
	host := &slashPopupTestHost{
		fakeChatHost: newFakeChatHost(),
		claudeSlash:  []string{"/model", "/effort", "/sandbox", "/fast", "/claude-custom"},
		agySlash:     []string{"model", "effort", "sandbox", "fast", "agy-custom"},
	}
	ctrl, _ := newTestChatController(host.fakeChatHost)
	ctrl.Host = host
	ctrl.State.ProviderStat.Catalog.ApplyStatusSnapshot(gateway.LocalServerID, agentproto.ProviderStatusSnapshot{
		Driver:          agentproto.EngineCodex,
		HasCapabilities: true,
		Capabilities:    agentproto.ProviderCapabilities{SupportsFastMode: true},
		SlashCommands: []agentproto.ProviderSlashCommand{
			{Name: "model"},
			{Name: "/effort"},
			{Name: "sandbox"},
			{Name: "fast"},
			{Name: "custom-cmd", Description: "Custom provider command"},
		},
	})

	tx := locales.In("zh-Hans")
	retired := map[string]bool{
		"/model":   true,
		"/effort":  true,
		"/sandbox": true,
		"/fast":    true,
	}

	for _, tc := range []struct {
		engine     string
		wantCustom string
	}{
		{engine: agentproto.EngineCodex, wantCustom: "/custom-cmd"},
		{engine: agentproto.EngineClaude, wantCustom: "/claude-custom"},
		{engine: agentproto.EngineAntigravity, wantCustom: "/agy-custom"},
	} {
		pv := &PaneView{
			PickerUI: PaneModelPickerState{
				EngineOverride: tc.engine,
			},
		}
		items := ctrl.BuildAgentComposerPopupItems(AgentComposerTriggerArgs{
			Blk:  &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat},
			Pv:   pv,
			Tx:   tx,
			Trig: AgentComposerTrigger{Kind: "/"},
		})

		seen := make(map[string]bool, len(items))
		for _, it := range items {
			seen[it.Title] = true
			if retired[it.Title] {
				t.Fatalf("engine %s: unexpected retired slash command %q in popup items: %+v", tc.engine, it.Title, items)
			}
		}
		for _, want := range []string{"/new", "/clear", "/btw", tc.wantCustom} {
			if !seen[want] {
				t.Fatalf("engine %s: expected slash command %q in popup items; got=%v", tc.engine, want, seen)
			}
		}
	}
}
