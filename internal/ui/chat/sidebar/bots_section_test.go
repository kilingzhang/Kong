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

func menuLabels(items []kit.ActionSheetItem) string {
	var labels []string
	for _, it := range items {
		labels = append(labels, it.Label)
	}
	return strings.Join(labels, "|")
}

func TestSidebarBotsSectionRowsAndActions(t *testing.T) {
	now := time.Now()
	ms := now.Add(-time.Minute).UnixMilli()
	// The assistant leads even when an extra bot is older.
	assistant := botView("b1", "Assistant", "", agentproto.BotStateQuiet, "Two PRs are ready for review", 0x5eed01, 5)
	assistant.Main = true
	assistant.UnreadCount = 1
	reviewer := botView("b2", "Reviewer", "Reviews every PR", agentproto.BotStateWorking, "", 0x5eed02, 2)
	triage := botView("b3", "Triage", "", agentproto.BotStateNeedsYou, "Deploy is waiting for your approval", 0x5eed03, 3)
	triage.AttentionCount = 2
	paused := botView("b4", "Night shift", "Watches CI overnight", agentproto.BotStateQuiet, "", 0x5eed04, 4)
	paused.Enabled = false
	bots := newBotsTestController(assistant, reviewer, triage, paused)

	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}
	host := &testHost{
		bots:     bots,
		projects: []agentproto.Project{proj},
		motion:   int(kit.MotionOff),
		sessions: []agentproto.Session{
			{ID: "s1", ProjectID: proj.ID, Title: "Fix the sidebar", Status: "idle", CreatedAt: ms, UpdatedAt: ms},
			{ID: "chat-b1", ProjectID: "proj-b1", Title: "Assistant", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}, BotID: "b1", CreatedAt: ms, UpdatedAt: ms},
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

	tx := host.Tx(nil)
	var prevY float32 = -1
	for _, name := range []string{"Assistant", "Reviewer", "Triage", "Night shift"} {
		row, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatalf("bot row %q not rendered", name)
		}
		if row.Bounds.Y <= prevY {
			t.Fatalf("bot row %q out of order", name)
		}
		prevY = row.Bounds.Y
	}
	// No section header and no + button: the assistant row is the top.
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsNewBot()); ok {
		t.Fatal("the list must not show a New bot button")
	}
	// The bot chat lives in the bot rows only, never in the session list.
	if _, ok := tt.AccessByRole(ui.RoleButton, "Fix the sidebar"); !ok {
		t.Fatal("ordinary session row missing")
	}
	assistantRow, _ := tt.AccessByRole(ui.RoleButton, "Assistant")
	sessRow, _ := tt.AccessByRole(ui.RoleButton, "Fix the sidebar")
	if sessRow.Bounds.Y <= prevY {
		t.Fatalf("bot rows must sit above the session list: last bot y=%v session y=%v", prevY, sessRow.Bounds.Y)
	}
	count := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, "Assistant") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("bot chat should show once (bot row only), got %d buttons", count)
	}
	// Bot work never folds under the hidden chat: it is a row of its own.
	workRow, ok := tt.AccessByRole(ui.RoleButton, "Bump the release notes")
	if !ok || workRow.Bounds.X > sessRow.Bounds.X+0.5 {
		t.Fatalf("bot work must be a top-level row like any session: found=%v work=%+v session=%+v", ok, workRow.Bounds, sessRow.Bounds)
	}

	tt.ClickAt(assistantRow.Bounds.X+assistantRow.Bounds.W/2, assistantRow.Bounds.Y+assistantRow.Bounds.H/2)
	tt.Frame()
	if host.activeID != "chat-b1" {
		t.Fatalf("clicking a bot row should open its chat, active=%q", host.activeID)
	}
	tt.Frame()
	saveBotsShot(tt, "bots-section-light-active.png")

	// The assistant cannot be deleted from here; its menu adds extra bots.
	items := host.menuBuilders["bot-row-actions-"+kit.LocalServerID+"-b1"]()
	if got, want := menuLabels(items), tx.BotsActivity()+"|"+tx.BotsNewChat()+"|"+tx.BotsPause()+"||"+tx.BotsNewBot(); got != want {
		t.Fatalf("assistant menu = %q, want %q", got, want)
	}
	items[0].Run()
	items[4].Run()
	items = host.menuBuilders["bot-row-actions-"+kit.LocalServerID+"-b4"]()
	if got, want := menuLabels(items), tx.BotsActivity()+"|"+tx.BotsNewChat()+"|"+tx.BotsResume()+"||"+tx.BotsDelete(); got != want {
		t.Fatalf("extra bot menu = %q, want %q", got, want)
	}
	items[2].Run()
	items[4].Run()
	if got := strings.Join(host.botCalls, ","); got != "activity:chat-b1,create,enabled:b4:true,delete:b4" {
		t.Fatalf("menu actions = %q", got)
	}

	dark = true
	host.activeID = ""
	tt.Frame()
	saveBotsShot(tt, "bots-section-dark.png")
	host.material = 0
	tt.Frame()
	saveBotsShot(tt, "bots-section-dark-glass.png")
}

func TestSidebarBotsSectionGetStartedAndHiddenStates(t *testing.T) {
	host := &testHost{motion: int(kit.MotionOff)}
	shelves := ShelfState{}
	host.shelvesRef = &shelves
	host.projects = []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))
	dark := false
	render := func(c *ui.Context) {
		th := &ui.Theme{Dark: dark}
		p := kit.Colors(dark)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, th, p, kit.Metrics(false), 10)
		})
	}
	tt := ui.NewTester(render, 288, 360)
	tt.Frame()
	tx := host.Tx(nil)
	getStarted := func() (ui.AccessInfo, bool) {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == tx.BotsAssistantName() && info.Description == tx.BotsAssistantGetStarted() {
				return info, true
			}
		}
		return ui.AccessInfo{}, false
	}
	if _, ok := getStarted(); ok {
		t.Fatal("Get started should stay hidden until a host answers")
	}

	host.bots = agentchat.NewBotsController(fakeBotsHost{})
	tt.Frame()
	if _, ok := getStarted(); ok {
		t.Fatal("Get started should stay hidden while the list loads")
	}
	host.bots.ApplyList(kit.LocalServerID, agentproto.BotListResult{})
	tt.Frame()
	row, ok := getStarted()
	if !ok {
		t.Fatal("Get started row missing after an empty list")
	}
	saveBotsShot(tt, "bots-section-get-started.png")
	tt.ClickAt(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	tt.Frame()
	if got := strings.Join(host.botCalls, ","); got != "intro" {
		t.Fatalf("Get started should open the introduction, calls=%q", got)
	}

	// Extra bots without an assistant still show Get started first.
	host.bots.ApplyList(kit.LocalServerID, agentproto.BotListResult{Bots: []agentproto.BotView{
		botView("b2", "Reviewer", "Reviews every PR", agentproto.BotStateQuiet, "", 0x5eed02, 2),
	}})
	tt.Frame()
	row, ok = getStarted()
	reviewer, ok2 := tt.AccessByRole(ui.RoleButton, "Reviewer")
	if !ok || !ok2 || reviewer.Bounds.Y <= row.Bounds.Y {
		t.Fatalf("Get started must lead the extra bots: get started=%v %+v reviewer=%v %+v", ok, row.Bounds, ok2, reviewer.Bounds)
	}
	dark = true
	tt.Frame()
	saveBotsShot(tt, "bots-section-get-started-dark.png")
}
