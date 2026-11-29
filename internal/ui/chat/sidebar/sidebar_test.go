package sidebar

import (
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type testHost struct {
	Host
	sessions []agentproto.Session
	projects []agentproto.Project
	offline  map[string]bool
	pending  map[string]int
}

func (h *testHost) IndexRevision() uint64                 { return 1 }
func (h *testHost) IndexSessions() []agentproto.Session   { return h.sessions }
func (h *testHost) IndexProjects() []agentproto.Project   { return h.projects }
func (h *testHost) ConfirmedOfflineRemoteHostsHash() uint64 { return 0 }
func (h *testHost) IsSessionInScope(sess agentproto.Session) bool {
	return !h.offline[kit.AgentSessionServerID(sess)]
}
func (h *testHost) IsUntouchedEmptySession(agentproto.Session) bool { return false }
func (h *testHost) SessionViewInfo(sessionID string) SessionViewInfo {
	return SessionViewInfo{PendingRequests: h.pending[sessionID]}
}

func TestBucketsSplitsAndCachesSessions(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	recentMs := now.Add(-2 * time.Hour).UnixMilli()
	olderMs := now.Add(-48 * time.Hour).UnixMilli()
	pinnedAt := now.Add(-1 * time.Hour).UnixMilli()
	settledAt := now.Add(-3 * time.Hour).UnixMilli()

	host := &testHost{
		sessions: []agentproto.Session{
			{ID: "s-run", Status: "running", UpdatedAt: recentMs},
			{ID: "s-pin", Status: "idle", PinnedAt: &pinnedAt, PinOrderKey: "a", UpdatedAt: recentMs},
			{ID: "s-recent", Status: "idle", UpdatedAt: recentMs},
			{ID: "s-older", Status: "idle", UpdatedAt: olderMs},
			{ID: "s-settled", Status: "idle", SettledAt: &settledAt, UpdatedAt: recentMs},
			{ID: "s-sched", Status: "idle", ScheduledTaskID: "task-1", UpdatedAt: recentMs},
			{ID: "s-child", Status: "running", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent}, UpdatedAt: recentMs},
		},
	}
	var q string
	search := SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}
	shelves := ShelfState{}
	palette := PaletteState{}
	ctrl := New(host, &search, &shelves, &palette, &q)

	working, pinned, recents, scheduled, older, settled, anyRunning := ctrl.Buckets(now)
	if !anyRunning || len(working) != 1 || working[0].ID != "s-run" {
		t.Fatalf("unexpected working bucket: %+v anyRunning=%v", working, anyRunning)
	}
	if len(pinned) != 1 || pinned[0].ID != "s-pin" {
		t.Fatalf("unexpected pinned bucket: %+v", pinned)
	}
	if len(recents) != 1 || recents[0].ID != "s-recent" {
		t.Fatalf("unexpected recents bucket: %+v", recents)
	}
	if len(older) != 1 || older[0].ID != "s-older" {
		t.Fatalf("unexpected older bucket: %+v", older)
	}
	if len(settled) != 1 || settled[0].ID != "s-settled" {
		t.Fatalf("unexpected settled bucket: %+v", settled)
	}
	if len(scheduled) != 1 || scheduled[0].ID != "s-sched" {
		t.Fatalf("unexpected scheduled bucket: %+v", scheduled)
	}
	if !ctrl.AnySessionRunning() {
		t.Fatalf("expected AnySessionRunning true")
	}

	ctrl.OpenQuickPalette(true)
	if !palette.PaletteOpen || !palette.PalettePreferCommands {
		t.Fatalf("expected palette opened with preferCommands")
	}
	ctrl.ToggleQuickPalette(true)
	if palette.PaletteOpen {
		t.Fatalf("expected matching ToggleQuickPalette to close palette")
	}
}
