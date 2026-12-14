package sidebar

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

type fakeBotsHost struct{}

func (fakeBotsHost) NormalizeServerID(id string) string {
	if strings.TrimSpace(id) == "" {
		return kit.LocalServerID
	}
	return id
}
func (fakeBotsHost) QualifyServerEntityID(sid, raw string) string {
	if raw == "" || sid == kit.LocalServerID {
		return raw
	}
	return "@host:" + sid + "/" + raw
}
func (fakeBotsHost) HasControlBackendFor(string) bool { return false }
func (fakeBotsHost) ServerIDs() []string              { return []string{kit.LocalServerID} }
func (fakeBotsHost) ServerLabel(sid string) string    { return sid }
func (fakeBotsHost) RunAgentRPC(fn func())            {}
func (fakeBotsHost) CallServerNode(context.Context, string, string, any, any) error {
	return nil
}
func (fakeBotsHost) PostUIUpdate(fn func()) { fn() }
func (fakeBotsHost) InvalidateAllWindows()  {}

func botView(id, name, role, state, headline string, seed uint64, created int64) agentproto.BotView {
	return agentproto.BotView{
		Bot: agentproto.Bot{
			ID: id, Name: name, Role: role, AvatarSeed: seed, ChatSessionID: "chat-" + id,
			ProjectID: "proj-" + id, OwnProject: true, Enabled: true, CreatedAt: created,
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite, DecidesFor: agentproto.BotDecidesOwnWork,
		},
		State:          state,
		LatestHeadline: headline,
	}
}

func newBotsTestController(views ...agentproto.BotView) *agentchat.BotsController {
	b := agentchat.NewBotsController(fakeBotsHost{})
	b.All()
	b.ApplyList(kit.LocalServerID, agentproto.BotListResult{Bots: views})
	return b
}

func saveBotsShot(tt *ui.Tester, name string) {
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	if f, err := os.Create(filepath.Join(dir, name)); err == nil {
		_ = png.Encode(f, tt.Image())
		_ = f.Close()
	}
}

func TestSidebarBotsSectionRowsAndActions(t *testing.T) {
	now := time.Now()
	ms := now.Add(-time.Minute).UnixMilli()
	chief := botView("b1", "Chief of staff", "Keeps watch over all your work", agentproto.BotStateQuiet, "Two PRs are ready for review", 0x5eed01, 1)
	chief.UnreadCount = 1
	reviewer := botView("b2", "Reviewer", "Reviews every PR", agentproto.BotStateWorking, "", 0x5eed02, 2)
	triage := botView("b3", "Triage", "", agentproto.BotStateNeedsYou, "Deploy is waiting for your approval", 0x5eed03, 3)
	triage.AttentionCount = 2
	paused := botView("b4", "Night shift", "Watches CI overnight", agentproto.BotStateQuiet, "", 0x5eed04, 4)
	paused.Enabled = false
	bots := newBotsTestController(chief, reviewer, triage, paused)

	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}
	host := &testHost{
		bots:     bots,
		projects: []agentproto.Project{proj},
		motion:   int(kit.MotionOff),
		sessions: []agentproto.Session{
			{ID: "s1", ProjectID: proj.ID, Title: "Fix the sidebar", Status: "idle", CreatedAt: ms, UpdatedAt: ms},
			{ID: "chat-b1", ProjectID: "proj-b1", Title: "Chief of staff", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}, BotID: "b1", CreatedAt: ms, UpdatedAt: ms},
			// Work the bot chat started has the hidden chat as its parent.
			{ID: "w1", ProjectID: proj.ID, Title: "Bump the release notes", Status: "idle", BotID: "b1",
				Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "chat-b1"}, CreatedAt: ms - 1, UpdatedAt: ms - 1},
		},
	}
	shelves := ShelfState{}
	host.shelvesRef = &shelves
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	dark := false
	render := func(c *ui.Context) {
		th := &ui.Theme{Dark: dark}
		p := kit.Colors(dark)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, th, p, m, 10)
		})
	}
	tt := ui.NewTester(render, 288, 520)
	tt.Frame()
	saveBotsShot(tt, "bots-section-light.png")

	for _, name := range []string{"Chief of staff", "Reviewer", "Triage", "Night shift"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, name); !ok {
			t.Fatalf("bot row %q not rendered", name)
		}
	}
	// The bot chat lives in the Bots section only, never in the session list.
	if _, ok := tt.AccessByRole(ui.RoleButton, "Fix the sidebar"); !ok {
		t.Fatal("ordinary session row missing")
	}
	chiefRow, _ := tt.AccessByRole(ui.RoleButton, "Chief of staff")
	sessRow, _ := tt.AccessByRole(ui.RoleButton, "Fix the sidebar")
	if sessRow.Bounds.Y <= chiefRow.Bounds.Y {
		t.Fatalf("Bots section must sit above the session list: bot y=%v session y=%v", chiefRow.Bounds.Y, sessRow.Bounds.Y)
	}
	count := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, "Chief of staff") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("bot chat should show once (Bots row only), got %d buttons", count)
	}
	// Bot work never folds under the hidden chat: it is a row of its own.
	workRow, ok := tt.AccessByRole(ui.RoleButton, "Bump the release notes")
	if !ok || workRow.Bounds.X > sessRow.Bounds.X+0.5 {
		t.Fatalf("bot work must be a top-level row like any session: found=%v work=%+v session=%+v", ok, workRow.Bounds, sessRow.Bounds)
	}

	tt.ClickAt(chiefRow.Bounds.X+chiefRow.Bounds.W/2, chiefRow.Bounds.Y+chiefRow.Bounds.H/2)
	tt.Frame()
	if host.activeID != "chat-b1" {
		t.Fatalf("clicking a bot row should open its chat, active=%q", host.activeID)
	}
	tt.Frame()
	saveBotsShot(tt, "bots-section-light-active.png")

	tx := host.Tx(nil)
	add, ok := tt.AccessByRole(ui.RoleButton, tx.BotsNewBotTooltip())
	if !ok {
		t.Fatal("+ button missing")
	}
	tt.ClickAt(add.Bounds.X+add.Bounds.W/2, add.Bounds.Y+add.Bounds.H/2)
	tt.Frame()
	if len(host.botCalls) == 0 || host.botCalls[len(host.botCalls)-1] != "create" {
		t.Fatalf("+ should open the create dialog, calls=%v", host.botCalls)
	}

	items := host.menuBuilders["bot-row-actions-"+kit.LocalServerID+"-b4"]()
	var labels []string
	for _, it := range items {
		labels = append(labels, it.Label)
	}
	if got := strings.Join(labels, "|"); got != tx.BotsPage()+"|"+tx.BotsNewChat()+"|"+tx.BotsEnable()+"||"+tx.BotsDelete() {
		t.Fatalf("context menu = %q", got)
	}
	items[2].Run()
	items[4].Run()
	if got := strings.Join(host.botCalls[1:], ","); got != "enabled:b4:true,delete:b4" {
		t.Fatalf("menu actions = %q", got)
	}

	hdr, _ := tt.AccessByRole(ui.RoleButton, tx.BotsSectionTitle())
	tt.ClickAt(hdr.Bounds.X+hdr.Bounds.W/2, hdr.Bounds.Y+hdr.Bounds.H/2)
	tt.Frame()
	if !shelves.Triage.BotsCollapsed {
		t.Fatal("header click should fold the section")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Reviewer"); ok {
		t.Fatal("folded section still shows rows")
	}
	folded, _ := tt.AccessByRole(ui.RoleButton, "Fix the sidebar")
	if folded.Bounds.Y >= sessRow.Bounds.Y {
		t.Fatalf("session list should move up when Bots fold: %v -> %v", sessRow.Bounds.Y, folded.Bounds.Y)
	}
	saveBotsShot(tt, "bots-section-light-folded.png")
	shelves.Triage.BotsCollapsed = false

	dark = true
	host.activeID = ""
	tt.Frame()
	saveBotsShot(tt, "bots-section-dark.png")
	host.material = 0
	tt.Frame()
	saveBotsShot(tt, "bots-section-dark-glass.png")
}

func TestSidebarBotsSectionEmptyAndHiddenStates(t *testing.T) {
	host := &testHost{motion: int(kit.MotionOff)}
	shelves := ShelfState{}
	host.shelvesRef = &shelves
	host.projects = []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))
	render := func(c *ui.Context) {
		th := &ui.Theme{}
		p := kit.Colors(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, th, p, kit.Metrics(false), 10)
		})
	}
	tt := ui.NewTester(render, 288, 360)
	tt.Frame()
	tx := host.Tx(nil)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsSectionTitle()); ok {
		t.Fatal("Bots section should stay hidden until a host answers")
	}

	host.bots = agentchat.NewBotsController(fakeBotsHost{})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsSectionTitle()); ok {
		t.Fatal("Bots section should stay hidden while the list loads")
	}
	host.bots.ApplyList(kit.LocalServerID, agentproto.BotListResult{})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsSectionTitle()); !ok {
		t.Fatal("Bots header missing after an empty list")
	}
	hint, ok := tt.AccessByRole(ui.RoleButton, tx.BotsCreate())
	if !ok {
		t.Fatal("empty hint missing")
	}
	saveBotsShot(tt, "bots-section-empty.png")
	tt.ClickAt(hint.Bounds.X+hint.Bounds.W/2, hint.Bounds.Y+hint.Bounds.H/2)
	tt.Frame()
	if len(host.botCalls) != 1 || host.botCalls[0] != "create" {
		t.Fatalf("empty hint should open the create dialog, calls=%v", host.botCalls)
	}
}
