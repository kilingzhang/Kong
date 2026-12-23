package gateway_test

import (
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A chat lives on the computer of its agent, and its project may be on another
// one. The app lists it under that project, whichever of the two it is on.
func TestAChatIsListedUnderItsProjectOnAnotherComputer(t *testing.T) {
	const here, studio, gone = "hostid:here", "hostid:studio", "hostid:gone"
	rt := gateway.NewRuntime()
	rt.Nodes[studio] = &gateway.MeshNodeState{InMesh: true, Summary: kongrpc.MeshNodeSummary{ID: studio, HostID: studio}}
	host := &stubGatewayHost{desktop: true}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT: &rt, Srv: &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: here}}, Prefs: &p, Host: host,
	})
	project := func(id string) agentproto.Project { return agentproto.Project{ID: id, Name: id, RootPath: "/" + id} }
	ref := func(id, device string) agentproto.Project {
		p := project(id)
		p.Host = &agentproto.ProjectHost{Device: device, RootPath: p.RootPath}
		return p
	}

	mgr.RecordServerAgentIndex(studio, agentproto.IndexSnapshot{
		Revision:    1,
		Projects:    []agentproto.Project{project("game")},
		ProjectRefs: []agentproto.Project{ref("site", here)},
		Sessions:    []agentproto.Session{{ID: "there", ProjectID: "site", ProjectHost: here}},
	})
	mgr.RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision:    1,
		Projects:    []agentproto.Project{project("site")},
		ProjectRefs: []agentproto.Project{ref("game", studio), ref("lost", gone), ref("unused", gone)},
		Sessions: []agentproto.Session{
			{ID: "own", ProjectID: "site"},
			{ID: "there", ProjectID: "site"}, // moved, and not let go of yet
			{ID: "far", ProjectID: "game", ProjectHost: studio, Lineage: agentproto.SessionLineage{SpawnedBySessionID: "there", SpawnedByDevice: studio}},
			{ID: "orphan", ProjectID: "lost", ProjectHost: gone},
		},
	})

	want := map[string]string{"own": "site", "far": "@" + studio + "/game", "@" + studio + "/there": "site", "orphan": "@" + gone + "/lost"}
	projects := map[string]agentproto.Project{}
	for _, p := range host.appliedIndex.Projects {
		if _, twice := projects[p.ID]; twice {
			t.Errorf("project %q is listed twice", p.ID)
		}
		projects[p.ID] = p
	}
	if len(projects) != 3 || projects["@"+studio+"/game"].IsElsewhere() || !projects["@"+gone+"/lost"].IsElsewhere() {
		t.Errorf("projects = %+v", projects)
	}
	for _, s := range host.appliedIndex.Sessions {
		if s.ProjectID != want[s.ID] {
			t.Errorf("chat %q is under %q, want %q", s.ID, s.ProjectID, want[s.ID])
		}
		if s.ID == "far" && s.Lineage.SpawnedBySessionID != "@"+studio+"/there" {
			t.Errorf("chat %q was started by %q, want the chat on the other computer", s.ID, s.Lineage.SpawnedBySessionID)
		}
		if _, ok := projects[s.ProjectID]; !ok {
			t.Errorf("chat %q is under no listed project", s.ID)
		}
		delete(want, s.ID)
	}
	if len(want) != 0 {
		t.Errorf("chats not listed: %v", want)
	}

	// The same holds for a chat in a reply.
	for server, wantProject := range map[string]string{gateway.LocalServerID: "@" + studio + "/game", studio: "@" + studio + "/game"} {
		raw, _ := json.Marshal(map[string]any{"session": agentproto.Session{ID: "far", ProjectID: "game", ProjectHost: studio}, "project": ref("game", studio)})
		var out struct {
			Session agentproto.Session `json:"session"`
			Project agentproto.Project `json:"project"`
		}
		if err := json.Unmarshal(mgr.QualifyReply(server, raw), &out); err != nil || out.Session.ProjectID != wantProject || out.Project.ID != wantProject {
			t.Errorf("reply of %s = %+v, %v, want project %q", server, out, err, wantProject)
		}
	}
}
