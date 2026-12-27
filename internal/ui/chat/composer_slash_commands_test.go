package chat

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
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

func (h *slashPopupTestHost) SupportsHooksForServer(string, string) bool {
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

func TestBuildAgentComposerSlashHidesClaudeSkillDuplicatesAndNonUserInvocable(t *testing.T) {
	host := &slashPopupTestHost{
		fakeChatHost: newFakeChatHost(),
		claudeSlash:  []string{"/deploy", "/native-only"},
	}
	ctrl, _ := newTestChatController(host.fakeChatHost)
	ctrl.Host = host
	falseBool := false
	trueBool := true
	ctrl.State.StatCaches.SkillsByProject["proj-1\x00claude"] = []agentproto.SkillMeta{
		{Name: "deploy", Enabled: true, UserInvocable: &trueBool, Scope: "project"},
		{Name: "agent-secret", Enabled: true, UserInvocable: &falseBool, Scope: "project"},
	}
	pv := &PaneView{
		PickerUI: PaneModelPickerState{EngineOverride: agentproto.EngineClaude},
	}
	proj := agentproto.Project{ID: "proj-1", RootPath: t.TempDir()}

	slashItems := ctrl.BuildAgentComposerPopupItems(AgentComposerTriggerArgs{
		Blk:     &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat},
		Pv:      pv,
		Proj:    proj,
		HasProj: true,
		Tx:      locales.In("en"),
		Trig:    AgentComposerTrigger{Kind: "/"},
	})
	for _, it := range slashItems {
		if it.Title == "/deploy" {
			t.Fatalf("expected duplicate Claude slash command /deploy hidden when deploy skill is user-invocable: %+v", slashItems)
		}
	}
	foundNative := false
	for _, it := range slashItems {
		if it.Title == "/native-only" {
			foundNative = true
			break
		}
	}
	if !foundNative {
		t.Fatalf("expected /native-only preserved in Claude slash popup: %+v", slashItems)
	}

	skillItems := ctrl.BuildAgentComposerPopupItems(AgentComposerTriggerArgs{
		Blk:     &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat},
		Pv:      pv,
		Proj:    proj,
		HasProj: true,
		Tx:      locales.In("en"),
		Trig:    AgentComposerTrigger{Kind: "$"},
	})
	for _, it := range skillItems {
		if it.Title == "agent-secret" {
			t.Fatalf("expected non-user-invocable skill excluded from $ menu: %+v", skillItems)
		}
	}

	ctrl.State.StatCaches.SkillsByProject["proj-1\x00codex"] = []agentproto.SkillMeta{}
	pvCodex := &PaneView{
		PickerUI: PaneModelPickerState{EngineOverride: agentproto.EngineCodex},
	}
	hooksItems := ctrl.BuildAgentComposerPopupItems(AgentComposerTriggerArgs{
		Blk:     &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat},
		Pv:      pvCodex,
		Proj:    proj,
		HasProj: true,
		Tx:      locales.In("en"),
		Trig:    AgentComposerTrigger{Kind: "/", Query: "hooks"},
	})
	foundHooks := false
	for _, it := range hooksItems {
		if it.SlashID == AgentSlashHooks && it.Title == "/hooks" {
			foundHooks = true
			break
		}
	}
	if !foundHooks {
		t.Fatalf("expected /hooks in slash popup items, got %+v", hooksItems)
	}
}

// Declaring a command in agentSlashCommands is all it takes: it chips as soon
// as it can take an argument, has a tooltip, and no provider can take its name.
func TestEveryBuiltinSlashCommandIsRecognized(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	tx := locales.In("en")
	for _, cmd := range agentSlashCommands {
		for _, name := range []string{string(cmd.id), cmd.alias} {
			if name == "" {
				continue
			}
			chips := ctrl.agentComposerCommandChips("/"+name+" now", gateway.LocalServerID, agentproto.EngineCodex)
			if len(chips) != 1 || chips[0].Start != 0 || chips[0].End != len(name)+1 {
				t.Errorf("/%s chips = %+v", name, chips)
			}
		}
		if cmd.desc(tx) == "" {
			t.Errorf("/%s has no description", cmd.id)
		}
		if !cmd.takesArgument && cmd.run == nil {
			t.Errorf("/%s does nothing when chosen", cmd.id)
		}
	}
}

// /goal and /hive chip together in either order; no other command follows one.
func TestPairedSlashCommands(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	for draft, want := range map[string]int{
		"/goal /hive fix it": 2,
		"/hive /goal fix it": 2,
		"/goal /hive":        1,
		"/goal /btw fix it":  1,
		"/goal fix /hive it": 1,
	} {
		if got := ctrl.agentComposerCommandChips(draft, gateway.LocalServerID, agentproto.EngineCodex); len(got) != want {
			t.Errorf("%q has %d command chips, want %d", draft, len(got), want)
		}
	}
	if trig := detectAgentComposerTrigger("/goal /hi", 9, 9); trig.Kind != "/" || trig.After != AgentSlashHive || trig.Query != "hi" {
		t.Errorf("trigger after /goal = %+v", trig)
	}
	if trig := detectAgentComposerTrigger("/goal fix /hi", 13, 13); trig.Kind != "" {
		t.Errorf("trigger mid-sentence = %+v", trig)
	}
}

// An @ right after Chinese text starts a mention, as it does in the message
// once sent; one inside a Latin word, as in an email address, does not.
func TestAnAtNeedsNoSpaceAfterChineseText(t *testing.T) {
	for _, tc := range []struct {
		draft string
		caret int
		want  AgentComposerTrigger
	}{
		{"看下@", 3, AgentComposerTrigger{Kind: "@", Start: 2, End: 3}},
		{"看下@main还有", 7, AgentComposerTrigger{Kind: "@", Start: 2, End: 7, Query: "main"}},
		{"对比，@src/@types", 14, AgentComposerTrigger{Kind: "@", Start: 3, End: 14, Query: "src/@types"}},
		{"me@example", 10, AgentComposerTrigger{}},
	} {
		if got := detectAgentComposerTrigger(tc.draft, tc.caret, tc.caret); got != tc.want {
			t.Errorf("%q: %+v, want %+v", tc.draft, got, tc.want)
		}
	}
}

// fakeFlowStart offers one Workflow wherever it is asked.
type fakeFlowStart struct{ FlowStart }

func (*fakeFlowStart) FlowOffer(locales.Messages, agentchat.FlowPlace, agentchat.FlowPick) (agentchat.FlowOffer, bool) {
	return agentchat.FlowOffer{Name: "Development"}, true
}

// /workflow has the next message start a Workflow, whose run belongs to the
// chat: a chat that works by itself offers it, a new one too. In the chat of a
// Bot it opens the sheet of the app, which asks for the project.
func TestSlashWorkflowPutsAWorkflowOn(t *testing.T) {
	host := newFakeChatHost()
	host.flows = &fakeFlowStart{}
	ctrl, _ := newTestChatController(host)
	ctrl.Host = &slashPopupTestHost{fakeChatHost: host}
	ctrl.State.Index.Projects = []agentproto.Project{
		{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"},
		{ID: "proj-bot", Name: "Assistant", RootPath: "/tmp/bots/b1", Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleBot}},
	}
	ctrl.State.Index.Sessions = []agentproto.Session{
		{ID: "sess-1", ProjectID: "proj-1"},
		{ID: "sess-bot", ProjectID: "proj-bot", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}},
		{ID: "sess-node", ProjectID: "proj-1", Schedulers: agentproto.SessionSchedulers{Flow: &agentproto.FlowSeat{Flow: "flow-1", Node: "build"}}},
		{ID: "sess-member", ProjectID: "proj-1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember}},
	}
	tx := locales.In("en")
	offered := func(blk *kit.UIBlock) bool {
		items := ctrl.BuildAgentComposerPopupItems(AgentComposerTriggerArgs{
			Blk: blk, Pv: &PaneView{PickerUI: PaneModelPickerState{EngineOverride: agentproto.EngineCodex}}, Tx: tx, Trig: AgentComposerTrigger{Kind: "/", Query: "work"},
		})
		for _, it := range items {
			if it.Title == "/"+string(AgentSlashWorkflow) {
				return true
			}
		}
		return false
	}
	if !offered(&kit.UIBlock{ID: "blk-new", Kind: kit.BlockKindAgentChat, ProjectID: "proj-1"}) {
		t.Error("a new chat does not offer /workflow")
	}
	// Choosing it there would do nothing: the chat of a node belongs to its
	// run, and a member of a hive is reached through the hive.
	if offered(&kit.UIBlock{ID: "blk-node", Kind: kit.BlockKindAgentChat, SessionID: "sess-node"}) {
		t.Error("the chat of a node offers /workflow")
	}
	if offered(&kit.UIBlock{ID: "blk-member", Kind: kit.BlockKindAgentChat, SessionID: "sess-member"}) {
		t.Error("a member of a hive offers /workflow")
	}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	if !offered(blk) {
		t.Fatal("a chat does not offer /workflow")
	}
	cmd, ok := agentBuiltinSlashCommand(string(AgentSlashWorkflow))
	if !ok || cmd.takesArgument || !cmd.opensSurface {
		t.Fatalf("/workflow is %+v", cmd)
	}
	pv := &PaneView{}
	cmd.run(ctrl, nil, AgentComposerTriggerArgs{Blk: blk, Pv: pv, Tx: tx})
	if !pv.Flow.On || len(host.workflows) != 0 {
		t.Fatalf("choosing /workflow: on=%v, the app was asked for %v", pv.Flow.On, host.workflows)
	}
	bot := &kit.UIBlock{ID: "blk-bot", Kind: kit.BlockKindAgentChat, SessionID: "sess-bot"}
	if !offered(bot) {
		t.Fatal("the chat of a Bot does not offer /workflow")
	}
	pv = &PaneView{}
	cmd.run(ctrl, nil, AgentComposerTriggerArgs{Blk: bot, Pv: pv, Tx: tx})
	if pv.Flow.On || len(host.workflows) != 1 || host.workflows[0] != "blk-bot" {
		t.Fatalf("choosing /workflow for a Bot: on=%v, the app was asked for %v", pv.Flow.On, host.workflows)
	}
}
