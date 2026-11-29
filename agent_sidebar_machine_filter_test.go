package main

import (
	"image/png"
	"kong/internal/agentproto"
	sidebarui "kong/internal/ui/chat/sidebar"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/testpreview"
)

func TestSidebarMachineFilter(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.msg()

	host := kongproto.HostRecord{ID: "dev-remote", Label: "Build Mac"}
	a.gw.Hosts = []kongproto.HostRecord{host, {ID: "offline", Label: "Studio Mac"}}
	a.gw.Nodes[host.ID] = &meshNodeState{ServerConnState: serverConnState{Record: host, Connected: true}}
	a.gwMgr().RecordLocalAgentIndex(a.chatCtrl().State.Index)
	marker := int64(1)
	a.gwMgr().RecordServerAgentIndex(host.ID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: env.proj1.ID, Name: env.proj1.Name, RootPath: "/srv/alpha"},
			{ID: "tools", Name: "Build Tools", RootPath: "/srv/tools"},
		},
		Sessions: []agentproto.Session{
			{ID: "remote-pinned", ProjectID: env.proj1.ID, Title: "Remote Pinned", UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity"}, PinnedAt: &marker},
			{ID: "remote-running", ProjectID: env.proj1.ID, Title: "Remote Running", Status: "running"},
			{ID: "remote-settled", ProjectID: env.proj1.ID, Title: "Remote Settled", SettledAt: &marker},
			{ID: "remote-recent", ProjectID: "tools", Title: "Remote Recent"},
		},
	})
	tt.Frame()

	clickPopup := func(label string) {
		t.Helper()
		r, ok := findInPopup(tt, ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing popup button %q", label)
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
	}
	save := func(name string) {
		t.Helper()
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
	}

	click(t, tt, m.SidebarProjectFilter())
	clickPopup(m.SidebarMachineScope(m.SidebarAllMachines()))
	for _, name := range []string{m.SidebarAllMachines(), m.HostLocalLabel(), host.Label, "Studio Mac"} {
		if _, ok := findInPopup(tt, ui.RoleButton, name); !ok {
			t.Fatalf("missing machine choice %q", name)
		}
	}
	save("machine-filter-choices.png")
	clickPopup(host.Label)
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen || !a.chatCtrl().State.SidebarSearch.MachineFilterPicking || len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[host.ID] {
		t.Fatalf("selecting a machine should keep the machine picker open for multi-select: open=%v picking=%v ids=%+v", a.chatCtrl().State.SidebarSearch.ProjectFilterOpen, a.chatCtrl().State.SidebarSearch.MachineFilterPicking, a.chatCtrl().State.SidebarSearch.MachineFilterIDs)
	}
	save("machine-filter-choices-selected.png")
	clickPopup(m.NavBack())
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen || a.chatCtrl().State.SidebarSearch.MachineFilterPicking || len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[host.ID] {
		t.Fatal("returning from machine picker should show the selected machine's projects in the open filter")
	}
	if _, ok := findInPopup(tt, ui.RoleButton, env.proj1.Name); !ok {
		t.Fatal("expected the selected machine's copy of the project")
	}
	if _, ok := findInPopup(tt, ui.RoleButton, m.RemoteOpenFolderOnHost(host.Label)); !ok {
		t.Fatal("expected the selected machine's folder action")
	}
	for _, name := range []string{env.proj2.Name, m.HostLocalLabel() + " · " + env.proj1.Name, m.AgentAddProject()} {
		if _, ok := findInPopup(tt, ui.RoleButton, name); ok {
			t.Fatalf("unexpected project or folder action %q from a different machine", name)
		}
	}
	save("machine-filter-projects.png")

	clickPopup(env.proj1.Name)
	remoteProjectID := qualifyServerEntityID(host.ID, env.proj1.ID)
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[host.ID] || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[remoteProjectID] {
		t.Fatalf("machine and project should both be selected while popover stays open: open=%v machines=%v projects=%v", a.chatCtrl().State.SidebarSearch.ProjectFilterOpen, a.chatCtrl().State.SidebarSearch.MachineFilterIDs, a.chatCtrl().State.SidebarSearch.ProjectFilterIDs)
	}
	save("machine-filter-projects-checked.png")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	working, pinned, recents, settled, _ := a.agentSidebarShelfBuckets()
	if len(working) != 1 || len(pinned) != 1 || len(recents) != 0 || len(settled) != 1 {
		t.Fatalf("combined scope leaked across shelves: working=%d pinned=%d recent=%d settled=%d", len(working), len(pinned), len(recents), len(settled))
	}
	if proj, ok := a.chatCtrl().AgentPreferredNewSessionProject(); !ok || proj.ID != remoteProjectID {
		t.Fatalf("new chat should target the scoped project, got %q", proj.ID)
	}

	combined := m.SidebarClearFilterScope(host.Label + " · " + env.proj1.Name)
	if _, ok := tt.AccessByRole(ui.RoleButton, combined); !ok {
		t.Fatal("expected the active machine and project to be available on the sidebar chip")
	}
	engineLabel := a.settingsCtrl().EngineDisplayLabel(m, agentproto.EngineAntigravity)
	row, ok := tt.AccessByRole(ui.RoleButton, "Remote Pinned")
	if !ok || row.Description != engineLabel {
		t.Fatalf("expected the session row to announce %q, got %q", engineLabel, row.Description)
	}
	logo, logoOK := tt.Find(engineLabel)
	project, projectOK := tt.Find(env.proj1.Name)
	machine, machineOK := tt.Find(host.Label)
	titleRect, titleOK := tt.Find("Remote Pinned")
	if !logoOK || !projectOK || !machineOK || !titleOK {
		t.Fatalf("missing session metadata: title=%t project=%t machine=%t logo=%t", titleOK, projectOK, machineOK, logoOK)
	}
	centerY := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	if project.X+project.W > machine.X ||
		machine.X+machine.W > logo.X ||
		project.Y <= titleRect.Y ||
		math.Abs(float64(centerY(project)-centerY(machine))) > 1.0 ||
		math.Abs(float64(centerY(machine)-centerY(logo))) > 1.0 {
		t.Fatalf("expected project, machine, and agent logo aligned on the metadata line below title: title=%v project=%v machine=%v logo=%v", titleRect, project, machine, logo)
	}
	save("machine-filter-scope-chip.png")
	click(t, tt, combined)
	if len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 0 || len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 0 || !tt.HasText("Remote Recent") {
		t.Fatal("clearing the scope chip should restore all machines and projects")
	}
	if _, ok := tt.Find(host.Label); !ok {
		t.Fatalf("remote sessions should render %q machine tag while remote hosts are visible", host.Label)
	}
	if localRow, ok := findSidebarButton(tt, env.s1.Title); !ok {
		t.Fatalf("missing local session row %q", env.s1.Title)
	} else if localBadge, ok := tt.Find(m.HostLocalLabel()); ok &&
		localBadge.Y >= localRow.Y-1 && localBadge.Y+localBadge.H <= localRow.Y+localRow.H+1 {
		t.Fatalf("local sessions should omit %q machine tag in sidebar rows: row=%+v badge=%+v", m.HostLocalLabel(), localRow, localBadge)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, combined); ok {
		t.Fatal("scope chip should be hidden while unfiltered")
	}

	// Multi-select machines and projects across machines.
	click(t, tt, m.SidebarProjectFilter())
	clickPopup(m.SidebarMachineScope(m.SidebarAllMachines()))
	clickPopup(m.HostLocalLabel())
	clickPopup(host.Label)
	if len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 2 || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[localServerID] || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[host.ID] {
		t.Fatalf("expected both local and remote machines selected, got %+v", a.chatCtrl().State.SidebarSearch.MachineFilterIDs)
	}
	clickPopup(m.NavBack())
	if _, ok := findInPopup(tt, ui.RoleButton, m.SidebarMachineScope(m.SidebarFilterMachineCount(2))); !ok {
		t.Fatalf("expected machine scope button to show %q", m.SidebarFilterMachineCount(2))
	}
	localProjLabel := a.gwMgr().ServerLabel(localServerID) + " · " + env.proj1.Name
	remoteProjLabel := host.Label + " · " + env.proj1.Name
	clickPopup(localProjLabel)
	clickPopup(remoteProjLabel)
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 2 || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[env.proj1.ID] || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[remoteProjectID] {
		t.Fatalf("expected both local and remote projects selected, got %+v", a.chatCtrl().State.SidebarSearch.ProjectFilterIDs)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	multiScope := m.SidebarClearFilterScope(m.SidebarFilterMachineCount(2) + " · " + m.SidebarFilterProjectCount(2))
	if _, ok := tt.AccessByRole(ui.RoleButton, multiScope); !ok {
		t.Fatalf("expected multi-machine and multi-project scope chip %q", multiScope)
	}
	// Unchecking a machine prunes its selected projects.
	click(t, tt, m.SidebarProjectFilterMulti("2")+" · "+m.SidebarFilterMachineCount(2))
	clickPopup(m.SidebarMachineScope(m.SidebarFilterMachineCount(2)))
	clickPopup(m.HostLocalLabel())
	if len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[host.ID] {
		t.Fatalf("expected unchecking local to leave only remote host selected, got %+v", a.chatCtrl().State.SidebarSearch.MachineFilterIDs)
	}
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[remoteProjectID] {
		t.Fatalf("expected local project pruned when local machine unchecked, got %+v", a.chatCtrl().State.SidebarSearch.ProjectFilterIDs)
	}
	clickPopup(m.NavBack())
	clickPopup(m.SidebarAllProjects())
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 0 || len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[host.ID] || !tt.HasText("Remote Recent") {
		t.Fatal("All Projects should restore all projects within the chosen machine")
	}
	if _, visible := findSidebarButton(tt, env.s1.Title); visible {
		t.Fatal("local session leaked into remote scope")
	}

	click(t, tt, m.SidebarSearchLabel())
	tt.Type(env.s1.Title)
	tt.Frame()
	if !tt.HasText(m.SidebarSearchEmpty()) || len(a.chatCtrl().AgentMatchingSessions(env.s1.Title)) != 0 {
		t.Fatal("sidebar search leaked a local result into remote scope")
	}
	click(t, tt, m.SidebarClearFilters())
	if len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 0 || len(a.chatCtrl().AgentMatchingSessions(env.s1.Title)) != 1 {
		t.Fatal("clearing filters should restore cross-machine search results")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	click(t, tt, m.SidebarProjectFilter())
	clickPopup(m.SidebarMachineScope(m.SidebarAllMachines()))
	clickPopup(m.HostLocalLabel())
	clickPopup(m.NavBack())
	_, localVisible := findSidebarButton(tt, env.s1.Title)
	if len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[localServerID] || tt.HasText("Remote Recent") || !localVisible {
		t.Fatal("local filter should show only local sessions")
	}
	clickPopup(m.SidebarMachineScope(m.HostLocalLabel()))
	clickPopup(m.NavBack())
	if a.chatCtrl().State.SidebarSearch.MachineFilterPicking || !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen || !a.chatCtrl().State.SidebarSearch.MachineFilterIDs[localServerID] {
		t.Fatal("Back should return to the current project selection")
	}
	clickPopup(m.SidebarMachineScope(m.HostLocalLabel()))
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("Escape should dismiss the machine picker")
	}
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{})
	if len(a.chatCtrl().State.SidebarSearch.MachineFilterIDs) != 0 {
		t.Fatal("removing all remote machines should restore an unfiltered sidebar")
	}
}

func TestSidebarHostLabelStripsKongPrefix(t *testing.T) {
	if got := pathfmt.DisplayHostLabel("kong-lab-pc-01"); got != "lab-pc-01" {
		t.Fatalf("pathfmt.DisplayHostLabel(\"kong-lab-pc-01\") = %q, want %q", got, "lab-pc-01")
	}
	if got := pathfmt.DisplayHostLabel("Kong-Studio"); got != "Studio" {
		t.Fatalf("pathfmt.DisplayHostLabel(\"Kong-Studio\") = %q, want %q", got, "Studio")
	}
	if got := pathfmt.DisplayHostLabel("Build Mac"); got != "Build Mac" {
		t.Fatalf("pathfmt.DisplayHostLabel(\"Build Mac\") = %q, want %q", got, "Build Mac")
	}
	if got := pathfmt.DisplayHostLabel("kong-"); got != "kong-" {
		t.Fatalf("pathfmt.DisplayHostLabel(\"kong-\") = %q, want %q", got, "kong-")
	}

	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt

	host := kongproto.HostRecord{ID: "dev-kong-host", Label: "kong-lab-pc-01"}
	a.gw.Hosts = []kongproto.HostRecord{host}
	a.gw.Nodes[host.ID] = &meshNodeState{ServerConnState: serverConnState{Record: host, Connected: true}}
	a.gwMgr().RecordLocalAgentIndex(a.chatCtrl().State.Index)
	a.gwMgr().RecordServerAgentIndex(host.ID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "portal", Name: "mini-app-shell", RootPath: "/srv/mini-app-shell"},
		},
		Sessions: []agentproto.Session{
			{ID: "remote-kong-prefix", ProjectID: "portal", Branch: "develop", Title: "MCP 实现会话接管"},
		},
	})
	tt.Frame()

	if got := a.gwMgr().ServerLabel(host.ID); got != "lab-pc-01" {
		t.Fatalf("a.gwMgr().ServerLabel(%q) = %q, want %q", host.ID, got, "lab-pc-01")
	}
	hostRect, ok := tt.Find("lab-pc-01")
	if !ok {
		t.Fatalf("expected stripped host label %q in sidebar row, texts=%v", "lab-pc-01", tt.Texts())
	}
	if _, ok := tt.Find("kong-lab-pc-01"); ok {
		t.Fatalf("expected %q prefix stripped in sidebar row, texts=%v", "kong-", tt.Texts())
	}
	if _, ok := tt.Find("develop"); !ok {
		t.Fatalf("expected branch %q to remain visible beside full host label, texts=%v", "develop", tt.Texts())
	}
	if hostRect.W <= 0 || hostRect.X+hostRect.W > a.sidebarWidth {
		t.Fatalf("host label %+v out of sidebar bounds (%.1f)", hostRect, a.sidebarWidth)
	}
	saveSnapshot(t, tt, "sidebar-host-full-without-kong-prefix")
}

func TestSidebarHidesConfirmedOfflineRemoteDeviceSessions(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	a.gwMgr().RecordLocalAgentIndex(a.chatCtrl().State.Index)

	nowMs := time.Now().UnixMilli()
	marker := nowMs
	seedHost := func(id, label, sessID, title string, pinned, running, settled bool) kongproto.HostRecord {
		rec := kongproto.HostRecord{ID: id, Label: label}
		sess := agentproto.Session{
			ID:        sessID,
			ProjectID: "proj-" + id,
			Title:     title,
			CreatedAt: nowMs,
			UpdatedAt: nowMs,
		}
		if pinned {
			sess.PinnedAt = &marker
		}
		if running {
			sess.Status = "running"
		}
		if settled {
			sess.SettledAt = &marker
		}
		a.gwMgr().RecordServerAgentIndex(id, agentproto.IndexSnapshot{
			Revision: 1,
			Projects: []agentproto.Project{{ID: "proj-" + id, Name: "Repo " + label, RootPath: "/srv/" + id}},
			Sessions: []agentproto.Session{sess},
		})
		return rec
	}

	onlineRec := seedHost("dev-remote", "dev-remote", "s-online", "Online Remote Task", false, false, false)
	offlineRec := seedHost("build-pc", "build-pc", "s-offline", "Offline Magic Task", true, false, false)
	stoppedRec := seedHost("game", "game", "s-stopped", "Stopped Game Task", false, true, false)
	sleepingRec := seedHost("sleep-mac", "sleep-mac", "s-sleeping", "Sleeping Mac Task", false, false, true)
	authRec := seedHost("auth-mac", "auth-mac", "s-auth", "Auth Failed Task", false, false, false)
	restartingRec := seedHost("restart-mac", "restart-mac", "s-restarting", "Restarting Mac Task", false, false, false)
	connectingRec := seedHost("dial-mac", "dial-mac", "s-connecting", "Connecting Mac Task", false, false, false)
	transientRec := seedHost("blip-mac", "blip-mac", "s-transient", "Transient Blip Task", false, false, false)

	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{onlineRec, offlineRec, stoppedRec, sleepingRec, authRec, restartingRec, connectingRec, transientRec}
	setNode := func(rec kongproto.HostRecord, connected, connecting, authFailed bool, state kongproto.NodePresenceState, dormant bool) {
		st := a.gw.Nodes[rec.ID]
		st.Record = rec
		st.Connected = connected
		st.Connecting = connecting
		st.AuthFailed = authFailed
		st.Presence = hostPresenceView{State: state, Dormant: dormant}
	}
	setNode(onlineRec, true, false, false, kongproto.NodePresenceOnline, false)
	setNode(offlineRec, false, false, false, kongproto.NodePresenceOffline, true)
	setNode(stoppedRec, false, false, false, kongproto.NodePresenceStopped, true)
	setNode(sleepingRec, false, false, false, kongproto.NodePresenceSleeping, true)
	setNode(authRec, false, false, true, kongproto.NodePresenceUnknown, false)
	setNode(restartingRec, false, false, false, kongproto.NodePresenceRestarting, false)
	setNode(connectingRec, false, true, false, kongproto.NodePresenceOffline, true)
	setNode(transientRec, false, false, false, kongproto.NodePresenceOnline, false)
	a.gw.Mu.Unlock()

	tt.Frame()

	for _, hidden := range []string{"Offline Magic Task", "Stopped Game Task", "Sleeping Mac Task", "Auth Failed Task"} {
		if tt.HasText(hidden) {
			t.Fatalf("expected confirmed-offline session %q hidden from sidebar, texts=%v", hidden, tt.Texts())
		}
		if matches := a.chatCtrl().AgentMatchingSessions(hidden); len(matches) != 0 {
			t.Fatalf("expected confirmed-offline session %q excluded from sidebar search, got %+v", hidden, matches)
		}
	}
	for _, visible := range []string{env.s1.Title, "Online Remote Task", "Restarting Mac Task", "Connecting Mac Task", "Transient Blip Task"} {
		if !tt.HasText(visible) {
			t.Fatalf("expected non-offline session %q visible in sidebar, texts=%v", visible, tt.Texts())
		}
		if matches := a.chatCtrl().AgentMatchingSessions(visible); len(matches) == 0 {
			t.Fatalf("expected non-offline session %q in sidebar search", visible)
		}
	}

	// Quick palette (Cmd+K) must also exclude confirmed-offline sessions while keeping active/transient ones.
	var paletteEntries []sidebarui.PaletteEntry
	testpreview.NewTester(t, func(c *ui.Context) {
		paletteEntries = a.sidebarUI().QuickPaletteEntries(c, c.Theme(), a.msg(), "task")
	}, 400, 300).Frame()
	hasPaletteTitle := func(title string) bool {
		for _, e := range paletteEntries {
			if e.Title == title {
				return true
			}
		}
		return false
	}
	for _, hidden := range []string{"Offline Magic Task", "Stopped Game Task", "Auth Failed Task"} {
		if hasPaletteTitle(hidden) {
			t.Fatalf("expected confirmed-offline session %q excluded from quick palette", hidden)
		}
	}
	for _, visible := range []string{"Online Remote Task", "Restarting Mac Task", "Connecting Mac Task", "Transient Blip Task"} {
		if !hasPaletteTitle(visible) {
			t.Fatalf("expected non-offline session %q included in quick palette", visible)
		}
	}

	// Already-open sessions on confirmed-offline devices must remain resolvable via agentFindSession.
	if _, ok := a.chatCtrl().AgentFindSession(qualifyServerEntityID("build-pc", "s-offline")); !ok {
		t.Fatal("expected offline device session to remain resolvable for already-open panes")
	}

	// Live state transitions via applyMeshNodesSnapshot must invalidate the sidebar bucket cache immediately.
	a.gwMgr().ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{
		{ID: "self", IsIngress: true, Online: true, PresenceState: kongproto.NodePresenceOnline},
		{ID: "dev-remote", Label: "dev-remote", Online: false, PresenceState: kongproto.NodePresenceOffline, Dormant: true, AgentIndexUnchanged: true},
		{ID: "build-pc", Label: "build-pc", Online: true, PresenceState: kongproto.NodePresenceOnline, Dormant: false, AgentIndexUnchanged: true},
	})
	tt.Frame()
	if tt.HasText("Online Remote Task") {
		t.Fatalf("expected dev-remote session to disappear after going confirmed offline, texts=%v", tt.Texts())
	}
	if !tt.HasText("Offline Magic Task") {
		t.Fatalf("expected build-pc session to reappear after coming back online, texts=%v", tt.Texts())
	}
}
