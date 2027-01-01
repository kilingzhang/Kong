//go:build darwin && !ios

package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	settingsui "kong/internal/ui/settings"
)

func TestCreationChatsHiddenFromSidebarUntilEnabled(t *testing.T) {
	state := t.TempDir()
	t.Setenv("KONG_STATE_DIR", state)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(state, "preferences.json"))
	gw := newFakeGateway("host:creation-sidebar")
	a := newApp()
	a.setTestGateway(gw)
	a.prefs.Interface.Language = "zh-Hans"
	a.setLanguage("zh-Hans")
	a.server.Connected = true

	now := time.Now().UnixMilli()
	creation := agentproto.Project{ID: "creation-ws", Name: agentproto.CreationProjectName, RootPath: t.TempDir(),
		Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation}}
	normal := agentproto.Project{ID: "normal-ws", Name: "Kong", RootPath: t.TempDir()}
	creationSess := agentproto.Session{ID: "creation-chat", ProjectID: creation.ID, Title: "Kong widget", Status: "idle", MessageCount: 4, PinnedAt: &now}
	normalSess := agentproto.Session{ID: "normal-chat", ProjectID: normal.ID, Title: "Kong release notes", Status: "idle", MessageCount: 4}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{creation, normal},
		Sessions: []agentproto.Session{creationSess, normalSess},
	})

	tt := testpreview.NewTester(t, a.inWindow(), 1180, 720)
	tt.SetDark(false)
	tt.Frame()
	if tt.HasText(creationSess.Title) {
		t.Fatal("a creation chat showed in the sidebar before the mode was enabled")
	}
	if !tt.HasText(normalSess.Title) {
		t.Fatal("the sidebar stopped listing ordinary chats")
	}

	nc, ok := a.gwMgr().NodeConfigFor(localServerID)
	if !ok {
		t.Fatal("missing local node config")
	}
	nc.CreationModeEnabled = true
	a.gwMgr().StoreNodeConfig(localServerID, nc)
	tt.Frame()
	if !tt.HasText(creationSess.Title) {
		t.Fatal("enabling the mode did not bring the old creation chat back into the sidebar")
	}
}

func TestCreationModeSettingsOptIn(t *testing.T) {
	state := t.TempDir()
	t.Setenv("KONG_STATE_DIR", state)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(state, "preferences.json"))
	gw := newFakeGateway("host:creation-settings")
	gw.Handle("creation.status", func(context.Context, string, json.RawMessage) (any, error) {
		return kongproto.StatusSnapshot{ActiveSlot: kongproto.SlotFactory}, nil
	})
	a := newApp()
	a.setTestGateway(gw)
	a.prefs.Interface.Language = "zh-Hans"
	a.setLanguage("zh-Hans")
	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	tt := testpreview.NewTester(t, a.settingsView, 1100, 650)
	tt.SetDark(false)
	tx := a.tx()
	check := func(enabled bool) ui.AccessInfo {
		t.Helper()
		tt.Frame()
		sw, ok := tt.AccessByRole(ui.RoleSwitch, tx.CreationModeEnable())
		if !ok || sw.Checked != enabled || a.creationModeEnabled() != enabled {
			t.Fatalf("switch: found=%v checked=%v node=%v want=%v; settings=%v", ok, sw.Checked, a.creationModeEnabled(), enabled, tt.Texts())
		}
		for _, label := range []string{tx.CreationSidebarAction(), tx.CreationEnvRow(), tx.CreationSubpageWorkshop()} {
			if tt.HasText(label) != enabled {
				t.Fatalf("%q visibility should be %v; settings=%v", label, enabled, tt.Texts())
			}
		}
		return sw
	}
	clickSwitch := func(sw ui.AccessInfo) {
		tt.ClickAt(ui.Point{X: sw.Bounds.X + sw.Bounds.W/2, Y: sw.Bounds.Y + sw.Bounds.H/2})
	}
	pickerShowsCreation := func() bool {
		return slices.ContainsFunc(a.chatCtrl().AgentFilteredProjects(""), agentproto.Project.IsCreation)
	}
	requirePushed := func(want bool) {
		t.Helper()
		calls := gw.Calls()
		for i := len(calls) - 1; i >= 0; i-- {
			if calls[i].Method != "config.node.set" {
				continue
			}
			var in kongproto.NodeConfigSetInput
			if err := json.Unmarshal(calls[i].Params, &in); err != nil {
				t.Fatalf("config.node.set params: %v", err)
			}
			if in.Config.CreationModeEnabled != want {
				t.Fatalf("saved creation_mode_enabled=%v, want %v", in.Config.CreationModeEnabled, want)
			}
			return
		}
		t.Fatal("the switch never saved the choice to the server")
	}

	sw := check(false)
	a.creation.RefreshStatus()
	a.creation.OpenSession(false) // A saved shortcut must not enter or download anything.
	if pickerShowsCreation() || gw.CallCount("creation.status") != 0 || gw.CallCount("creation.open_session") != 0 {
		t.Fatal("Creation Mode was exposed or contacted before opt-in")
	}
	saveUITesterRenderSnapshot(t, tt.Tester, "creation-settings-off")
	clickSwitch(sw)
	sw = check(true)
	if sw.Disabled {
		t.Fatal("the switch stayed disabled after the saved choice was acknowledged")
	}
	requirePushed(true)
	if !pickerShowsCreation() || gw.CallCount("creation.open_session") != 0 || gw.CallCount("creation.toolchain.setup") != 0 || gw.CallCount("creation.source.setup") != 0 {
		t.Fatal("enabling should expose the entry without opening a session or downloading anything")
	}
	tt.Advance(400 * time.Millisecond)
	saveUITesterRenderSnapshot(t, tt.Tester, "creation-settings-on")

	old := agentproto.Project{ID: "old-creation", Name: agentproto.CreationProjectName, Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation}}
	pinnedAt := time.Now().UnixMilli()
	oldSess := agentproto.Session{ID: "old-creation-sess", ProjectID: old.ID, Title: "Old creation chat", PinnedAt: &pinnedAt}
	oldArchived := agentproto.Session{ID: "old-creation-archived", ProjectID: old.ID, Title: "Old archived creation"}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Projects:         []agentproto.Project{old},
		Sessions:         []agentproto.Session{oldSess},
		ArchivedSessions: []agentproto.Session{oldArchived},
	})
	if proj, ok := a.chatCtrl().AgentDefaultProject(); ok {
		t.Fatalf("an ordinary new chat must not default to the creation workspace: %+v", proj)
	}
	hasSession := func(list []agentproto.Session) bool {
		return slices.ContainsFunc(list, func(s agentproto.Session) bool { return s.ID == oldSess.ID })
	}
	hasArchived := func() bool {
		return slices.ContainsFunc(a.chatCtrl().AgentVisibleArchivedSessions(), func(s agentproto.Session) bool { return s.ID == oldArchived.ID })
	}
	if !hasSession(a.chatCtrl().AgentVisibleSessions()) || !hasSession(a.chatCtrl().AgentPinnedSessions(gateway.LocalServerID)) || len(a.chatCtrl().AgentMatchingSessions("Old creation")) != 1 || !hasArchived() {
		t.Fatal("an enabled Mac should still list its old creation chats")
	}
	clickSwitch(sw)
	check(false)
	requirePushed(false)
	if pickerShowsCreation() || gw.CallCount("config.node.set") != 2 {
		t.Fatal("turning off must hide both existing and virtual creation workspaces and persist the choice")
	}
	if hasSession(a.chatCtrl().AgentVisibleSessions()) || hasSession(a.chatCtrl().AgentPinnedSessions(gateway.LocalServerID)) || len(a.chatCtrl().AgentMatchingSessions("Old creation")) != 0 || hasArchived() {
		t.Fatal("turning off must hide old creation chats from the sidebar, pinned shelf, search, and archive")
	}
	if _, ok := a.chatCtrl().AgentFindProject(old.ID); !ok {
		t.Fatal("turning off deleted the existing creation workspace")
	}
	if _, ok := a.chatCtrl().AgentFindSession(oldSess.ID); !ok {
		t.Fatal("turning off deleted the existing creation chat")
	}
}
