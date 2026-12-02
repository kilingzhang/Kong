package sidebar

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type testHost struct {
	Host
	sessions []agentproto.Session
	projects []agentproto.Project
	offline  map[string]bool
	pending  map[string]int
	rdItems  []ResidentRemoteDesktopItem
	focused  []string
	pipped   []string
	disced   []string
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
func (h *testHost) ResidentRemoteDesktops() []ResidentRemoteDesktopItem { return h.rdItems }
func (h *testHost) FocusRemoteDesktopSession(key string)                { h.focused = append(h.focused, key) }
func (h *testHost) ToggleRemoteDesktopPiP(key string)                   { h.pipped = append(h.pipped, key) }
func (h *testHost) DisconnectRemoteDesktopSession(key string)           { h.disced = append(h.disced, key) }
func (h *testHost) UsesPhoneSessionRoot() bool                          { return false }
func (h *testHost) PhoneBottomDockActive() bool                         { return false }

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

func TestSidebarResidentRemoteDesktopStrip(t *testing.T) {
	host := &testHost{}
	ctrl := New(host, &SearchState{}, &ShelfState{}, &PaletteState{}, new(string))

	render := func(c *ui.Context) {
		dark := false
		tTheme := &ui.Theme{Dark: dark}
		p := kit.Colors(dark)
		m := kit.Metrics(false)
		tx := locales.In("zh-Hans")
		ui.Column(c).Fill().Padding(12).Background(p.Canvas).Children(func() {
			ui.Spacer(c)
			ctrl.renderSidebarRemoteDesktopStrip(c, tTheme, p, m, tx)
		})
	}

	tt := ui.NewTester(render, 240, 220)
	tt.Frame()
	if tt.HasText("远程操控") {
		t.Fatalf("expected no resident strip when 0 sessions, got texts=%v", tt.Texts())
	}

	host.rdItems = []ResidentRemoteDesktopItem{
		{Key: "mac-studio", Label: "Mac Studio M4", Phase: "live", Tier: "background", Active: false},
		{Key: "mac-mini", Label: "Mac mini", Phase: "reconnecting", Tier: "pip", ReconnectAttempt: 2, PiP: true},
	}
	tt.Frame()
	for _, want := range []string{"远程操控", "Mac Studio M4", "后台", "Mac mini", "重连中 #2"} {
		if !tt.HasText(want) {
			t.Fatalf("sidebar strip missing %q; texts=%v", want, tt.Texts())
		}
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "sidebar-resident-rd-strip.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	_ = tt.Click("Mac Studio M4")
	if len(host.focused) != 1 || host.focused[0] != "mac-studio" {
		t.Fatalf("expected focus callback for mac-studio, got %v", host.focused)
	}
	tt.Frame()
	btn, ok := tt.AccessByRole(ui.RoleButton, "断开连接")
	if ok {
		tt.Move(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
		tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
		if len(host.disced) != 1 {
			t.Fatalf("expected disconnect click to invoke host, got %v", host.disced)
		}
	}
}
