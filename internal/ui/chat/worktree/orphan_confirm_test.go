package worktree

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type rpcCall struct {
	serverID string
	method   string
	params   map[string]any
}

type routingHost struct {
	stubHost

	mu    sync.Mutex
	calls []rpcCall
}

func (h *routingHost) SplitServerEntityID(id string) (string, string) {
	return pathfmt.SplitServerEntityID(id)
}

func (h *routingHost) CallAgentRPCWithGeneration(_ context.Context, serverID, method string, params, _ any) error {
	typed, _ := params.(map[string]any)
	h.mu.Lock()
	h.calls = append(h.calls, rpcCall{serverID: serverID, method: method, params: typed})
	h.mu.Unlock()
	return nil
}

func (h *routingHost) nextCall(t *testing.T) rpcCall {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		if len(h.calls) > 0 {
			call := h.calls[0]
			h.calls = h.calls[1:]
			h.mu.Unlock()
			return call
		}
		h.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("worktree removal RPC was not sent")
	return rpcCall{}
}

func TestAWorktreeIsRemovedWhereItsProjectIs(t *testing.T) {
	host := &routingHost{}
	ctrl := NewController(host)

	if got := ctrl.worktreeServerID("proj-local"); got != "local" {
		t.Fatalf("a project of this computer has its worktrees here, got %q", got)
	}

	host.orphan = OrphanConfirm{
		Open:   true,
		Action: "delete",
		// The chat lives on another computer than its project.
		SessionID:    "@peer-b/sess-1",
		ProjectID:    "@peer-a/proj-1",
		ProjectRoot:  "/remote/repo",
		WorktreePath: "/remote/wt/feat-a",
		Branch:       "feat/a",
	}

	confirmed := host.OrphanConfirm()
	ctrl.RemoveWorktree(ctrl.worktreeServerID(confirmed.ProjectID), confirmed.WorktreePath, confirmed.ProjectRoot, true)
	call := host.nextCall(t)
	if call.serverID != "peer-a" || call.method != "worktree.remove" {
		t.Fatalf("orphan removal went to server=%q method=%q", call.serverID, call.method)
	}
	if call.params["worktree_path"] != "/remote/wt/feat-a" || call.params["project_root"] != "/remote/repo" {
		t.Fatalf("orphan removal sent wrong paths: %+v", call.params)
	}
}

func TestAChatChangesItsWorktreeWhereTheChatIs(t *testing.T) {
	host := &routingHost{}
	NewController(host).RebindSession("pane", "@peer-b/sess-1", "/remote/wt/feat-a", "feat/a")
	call := host.nextCall(t)
	if call.serverID != "peer-b" || call.method != "agent.worktree.rebind" || call.params["session_id"] != "sess-1" || call.params["worktree_path"] != "/remote/wt/feat-a" {
		t.Fatalf("asked %q with %q %+v", call.serverID, call.method, call.params)
	}
}

func clickWorktreeButtonLabel(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	info, ok := tt.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatalf("missing button %q in texts=%v", label, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	tt.Frame()
}

func TestArchiveFamilyConfirmModal(t *testing.T) {
	tx := locales.In("en")
	wtSettings := agentproto.DefaultWorktreeSettings()
	host := &routingHost{
		stubHost: stubHost{
			projects: map[string]agentproto.Project{
				"proj-1":         {ID: "proj-1", RootPath: "/local/repo"},
				"@peer-a/proj-r": {ID: "@peer-a/proj-r", RootPath: "/remote/repo"},
			},
			sessions: []agentproto.Session{
				{ID: "parent", ProjectID: "proj-1", Title: "Parent", Status: "idle", WorktreePath: "/local/wt/p", Branch: "feat/p"},
				{ID: "child-run", ProjectID: "proj-1", Title: "Running Child", Status: "running", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent", ReportsBack: true}},
				{ID: "@peer-a/child-wt", ProjectID: "@peer-a/proj-r", Title: "Remote WT Child", Status: "idle", WorktreePath: "/remote/wt/c", Branch: "feat/c", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent", ReportsBack: true}},
			},
		},
	}
	host.draft.Settings = &wtSettings
	ctrl := NewController(host)

	var tt *ui.Tester
	tt = ui.NewTesterWith(func() {
		c := ui.Current()
		theme := c.Theme()
		p := kit.Colors(theme.Dark)
		tones := kit.AgentTones{Secondary: p.Muted, Tertiary: p.Muted}
		surf := kit.AgentSurfaces(0, theme, p)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
			ctrl.RenderOrphanDeleteModal(theme, p, tones, surf, tx)
		})
	}, 640, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	// Standalone session without orphan worktree archives directly without opening the modal.
	host.sessions = append(host.sessions, agentproto.Session{ID: "stand", ProjectID: "proj-1", Status: "idle"})
	ctrl.RequestArchiveWithCheck("stand")
	if host.orphan.Open {
		t.Fatal("standalone session without orphan worktree must archive without modal")
	}
	if !slices.Equal(host.archivedIDs, []string{"stand"}) {
		t.Fatalf("expected direct archive of stand, got %v", host.archivedIDs)
	}
	host.archivedIDs = nil

	// Parent with 2 chats that work for it (1 running) and 2 orphan worktrees prompts with Keep vs Delete Worktrees.
	ctrl.RequestArchiveWithCheck("parent")
	tt.Frame()
	if !host.orphan.Open || host.orphan.ChildCount != 2 || host.orphan.RunningCount != 1 || len(host.orphan.OrphanWorktrees) != 2 {
		t.Fatalf("unexpected archive family modal state: %+v", host.orphan)
	}
	if want := tx.AgentArchiveFamilyTitle(2); !tt.HasText(want) {
		t.Fatalf("missing title %q in %v", want, tt.Texts())
	}
	if want := tx.AgentArchiveFamilyDetailRunning(2, 1); !tt.HasText(want) {
		t.Fatalf("missing running detail %q in %v", want, tt.Texts())
	}
	if want := tx.AgentArchiveFamilyWorktreesNote(2); !tt.HasText(want) {
		t.Fatalf("missing worktrees note %q in %v", want, tt.Texts())
	}

	clickWorktreeButtonLabel(t, tt, tx.AgentArchiveFamilyKeepWorktrees())
	if host.orphan.Open {
		t.Fatal("modal must close after Keep Worktrees")
	}
	if !slices.Equal(host.archivedIDs, []string{"parent", "child-run", "@peer-a/child-wt"}) {
		t.Fatalf("Keep Worktrees archived=%v", host.archivedIDs)
	}
	host.mu.Lock()
	wtCalls := len(host.calls)
	host.mu.Unlock()
	if wtCalls != 0 {
		t.Fatalf("Keep Worktrees must not remove worktrees, got %d calls", wtCalls)
	}

	// Re-open and test Archive + Delete Worktrees across owning local + remote servers.
	host.archivedIDs = nil
	ctrl.RequestArchiveWithCheck("parent")
	tt.Frame()
	clickWorktreeButtonLabel(t, tt, tx.AgentArchiveFamilyDeleteWorktrees())
	if !slices.Equal(host.archivedIDs, []string{"parent", "child-run", "@peer-a/child-wt"}) {
		t.Fatalf("Delete Worktrees archived=%v", host.archivedIDs)
	}
	call1 := host.nextCall(t)
	call2 := host.nextCall(t)
	gotPaths := map[string]string{call1.serverID: call1.params["worktree_path"].(string), call2.serverID: call2.params["worktree_path"].(string)}
	if gotPaths["local"] != "/local/wt/p" || gotPaths["peer-a"] != "/remote/wt/c" {
		t.Fatalf("unexpected worktree removal calls: %+v / %+v", call1, call2)
	}

	// Family with children and 0 orphan worktrees shows single Archive All confirm button.
	host.archivedIDs = nil
	host.sessions = []agentproto.Session{
		{ID: "p-no-wt", ProjectID: "proj-1", Status: "idle"},
		{ID: "c-no-wt", ProjectID: "proj-1", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "p-no-wt", ReportsBack: true}},
	}
	ctrl.RequestArchiveWithCheck("p-no-wt")
	tt.Frame()
	clickWorktreeButtonLabel(t, tt, tx.AgentArchiveFamilyConfirm())
	if !slices.Equal(host.archivedIDs, []string{"p-no-wt", "c-no-wt"}) {
		t.Fatalf("Archive All confirm archived=%v", host.archivedIDs)
	}
}
