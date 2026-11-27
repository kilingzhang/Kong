package main

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

func TestSidebarMachineFilter(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.msg()

	host := kongd.HostRecord{ID: "dev-remote", Label: "Build Mac"}
	a.gw.hosts = []kongd.HostRecord{host, {ID: "offline", Label: "Studio Mac"}}
	a.gw.nodes[host.ID] = &meshNodeState{serverConnState: serverConnState{record: host, connected: true}}
	a.recordLocalAgentIndex(a.agent.index)
	marker := int64(1)
	a.recordServerAgentIndex(host.ID, agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{
			{ID: env.proj1.ID, Name: env.proj1.Name, RootPath: "/srv/alpha"},
			{ID: "tools", Name: "Build Tools", RootPath: "/srv/tools"},
		},
		Sessions: []agentsvc.Session{
			{ID: "remote-pinned", ProjectID: env.proj1.ID, Title: "Remote Pinned", UserSelection: agentsvc.ExecutionProfile{Driver: agentsvc.DriverACP, ProviderInstanceID: "acp:antigravity"}, PinnedAt: &marker},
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
	if !a.agent.sidebarSearch.projectFilterOpen || a.agent.sidebarSearch.machineFilterID != host.ID {
		t.Fatal("selecting a machine should return to its projects in the open filter")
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
	if a.agent.sidebarSearch.machineFilterID != host.ID || !a.agent.sidebarSearch.projectFilterIDs[remoteProjectID] {
		t.Fatalf("machine and project should both be selected: %q, %v", a.agent.sidebarSearch.machineFilterID, a.agent.sidebarSearch.projectFilterIDs)
	}
	working, pinned, recents, settled, _ := a.agentSidebarShelfBuckets()
	if len(working) != 1 || len(pinned) != 1 || len(recents) != 0 || len(settled) != 1 {
		t.Fatalf("combined scope leaked across shelves: working=%d pinned=%d recent=%d settled=%d", len(working), len(pinned), len(recents), len(settled))
	}
	if proj, ok := a.agentPreferredNewSessionProject(); !ok || proj.ID != remoteProjectID {
		t.Fatalf("new chat should target the scoped project, got %q", proj.ID)
	}

	combined := m.SidebarClearFilterScope(host.Label + " · " + env.proj1.Name)
	if _, ok := tt.AccessByRole(ui.RoleButton, combined); !ok {
		t.Fatal("expected the active machine and project to be available on the sidebar chip")
	}
	engineLabel := a.engineDisplayLabel(m, agentsvc.EngineAntigravity)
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
	if a.agent.sidebarSearch.machineFilterID != "" || len(a.agent.sidebarSearch.projectFilterIDs) != 0 || !tt.HasText("Remote Recent") {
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
	click(t, tt, m.SidebarProjectFilter())
	clickPopup(m.SidebarMachineScope(m.SidebarAllMachines()))
	clickPopup(host.Label)
	clickPopup(env.proj1.Name)
	click(t, tt, m.SidebarProjectFilterActive(env.proj1.Name)+" · "+host.Label)
	clickPopup(m.SidebarAllProjects())
	if len(a.agent.sidebarSearch.projectFilterIDs) != 0 || a.agent.sidebarSearch.machineFilterID != host.ID || !tt.HasText("Remote Recent") {
		t.Fatal("All Projects should restore all projects within the chosen machine")
	}
	if _, visible := findSidebarButton(tt, env.s1.Title); visible {
		t.Fatal("local session leaked into remote scope")
	}

	click(t, tt, m.SidebarSearchLabel())
	tt.Type(env.s1.Title)
	tt.Frame()
	if !tt.HasText(m.SidebarSearchEmpty()) || len(a.agentMatchingSessions(env.s1.Title)) != 0 {
		t.Fatal("sidebar search leaked a local result into remote scope")
	}
	click(t, tt, m.SidebarClearFilters())
	if a.agent.sidebarSearch.machineFilterID != "" || len(a.agentMatchingSessions(env.s1.Title)) != 1 {
		t.Fatal("clearing filters should restore cross-machine search results")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	click(t, tt, m.SidebarProjectFilter())
	clickPopup(m.SidebarMachineScope(m.SidebarAllMachines()))
	clickPopup(m.HostLocalLabel())
	_, localVisible := findSidebarButton(tt, env.s1.Title)
	if a.agent.sidebarSearch.machineFilterID != localServerID || tt.HasText("Remote Recent") || !localVisible {
		t.Fatal("local filter should show only local sessions")
	}
	clickPopup(m.SidebarMachineScope(m.HostLocalLabel()))
	clickPopup(m.NavBack())
	if a.agent.sidebarSearch.machineFilterPicking || !a.agent.sidebarSearch.projectFilterOpen || a.agent.sidebarSearch.machineFilterID != localServerID {
		t.Fatal("Back should return to the current project selection")
	}
	clickPopup(m.SidebarMachineScope(m.HostLocalLabel()))
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.agent.sidebarSearch.projectFilterOpen {
		t.Fatal("Escape should dismiss the machine picker")
	}
	a.applyHostsListOutput(kongd.HostsListOutput{})
	if a.agent.sidebarSearch.machineFilterID != "" {
		t.Fatal("removing all remote machines should restore an unfiltered sidebar")
	}
}

func TestSidebarHostLabelStripsKongPrefix(t *testing.T) {
	if got := displayHostLabel("kong-lab-pc-01"); got != "lab-pc-01" {
		t.Fatalf("displayHostLabel(\"kong-lab-pc-01\") = %q, want %q", got, "lab-pc-01")
	}
	if got := displayHostLabel("Kong-Studio"); got != "Studio" {
		t.Fatalf("displayHostLabel(\"Kong-Studio\") = %q, want %q", got, "Studio")
	}
	if got := displayHostLabel("Build Mac"); got != "Build Mac" {
		t.Fatalf("displayHostLabel(\"Build Mac\") = %q, want %q", got, "Build Mac")
	}
	if got := displayHostLabel("kong-"); got != "kong-" {
		t.Fatalf("displayHostLabel(\"kong-\") = %q, want %q", got, "kong-")
	}

	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt

	host := kongd.HostRecord{ID: "dev-kong-host", Label: "kong-lab-pc-01"}
	a.gw.hosts = []kongd.HostRecord{host}
	a.gw.nodes[host.ID] = &meshNodeState{serverConnState: serverConnState{record: host, connected: true}}
	a.recordLocalAgentIndex(a.agent.index)
	a.recordServerAgentIndex(host.ID, agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{
			{ID: "portal", Name: "mini-app-shell", RootPath: "/srv/mini-app-shell"},
		},
		Sessions: []agentsvc.Session{
			{ID: "remote-kong-prefix", ProjectID: "portal", Branch: "develop", Title: "MCP 实现会话接管"},
		},
	})
	tt.Frame()

	if got := a.serverLabel(host.ID); got != "lab-pc-01" {
		t.Fatalf("a.serverLabel(%q) = %q, want %q", host.ID, got, "lab-pc-01")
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
