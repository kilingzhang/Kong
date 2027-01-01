package sidebar

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// These guard docs/specs/session-list.md: the list holds what the user opened,
// and everything else is in the row of what it works for.

type helperFixture struct {
	host    *testHost
	shelves *ShelfState
	query   string
	ctrl    *Controller
	tt      *ui.Tester
	tx      locales.Messages
}

func newHelperFixture(t *testing.T, sessions ...agentproto.Session) *helperFixture {
	t.Helper()
	fx := &helperFixture{
		host: &testHost{
			localeTag: "en", motion: int(kit.MotionOff),
			projects:     []agentproto.Project{{ID: "p", Name: "Kong", RootPath: "/tmp/kong"}},
			sessions:     sessions,
			menuBuilders: map[string]func() []kit.ActionSheetItem{},
		},
		shelves: &ShelfState{}, tx: locales.In("en"),
	}
	for i := range fx.host.sessions {
		if fx.host.sessions[i].ProjectID == "" {
			fx.host.sessions[i].ProjectID = "p"
		}
	}
	fx.ctrl = New(fx.host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, fx.shelves, &PaletteState{}, &fx.query)
	fx.tt = ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			fx.ctrl.RenderBody(c, &ui.Theme{}, p, kit.Metrics(false), 10)
		})
	}, 300, 900)
	fx.tt.Frame()
	fx.tt.Frame()
	return fx
}

func (fx *helperFixture) row(t *testing.T, title string) ui.Rect {
	t.Helper()
	info, ok := fx.tt.AccessByRole(ui.RoleButton, title)
	if !ok || info.Bounds.H <= 0 {
		t.Fatalf("no row %q; texts=%v", title, fx.tt.Texts())
	}
	return info.Bounds
}

func (fx *helperFixture) hasRow(title string) bool {
	_, ok := fx.tt.AccessByRole(ui.RoleButton, title)
	return ok
}

func minutesAgo(n int) int64 { return time.Now().Add(-time.Duration(n) * time.Minute).UnixMilli() }

func helperOf(owner string, n int, status string) agentproto.Session {
	return agentproto.Session{
		ID: fmt.Sprintf("%s-h%d", owner, n), Title: fmt.Sprintf("Helper %d of %s", n, owner), Status: status, MessageCount: 2,
		CreatedAt: minutesAgo(20), UpdatedAt: minutesAgo(10),
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: owner, ReportsBack: true},
	}
}

func TestTheListDoesNotGrowWithHelpers(t *testing.T) {
	for _, compact := range []bool{false, true} {
		var want ui.Rect
		for _, helpers := range []int{0, 500} {
			sessions := []agentproto.Session{
				{ID: "refunds", Title: "Refunds and export", Status: "idle", CreatedAt: minutesAgo(30), UpdatedAt: minutesAgo(2)},
				{ID: "below", Title: "The one below", Status: "idle", CreatedAt: minutesAgo(40), UpdatedAt: minutesAgo(50)},
			}
			for i := range helpers {
				status, unread := "idle", i%2 == 0
				if i%10 == 0 {
					status = "error"
				}
				h := helperOf("refunds", i, status)
				h.HasUnread = unread
				sessions = append(sessions, h)
			}
			fx := newHelperFixture(t, sessions...)
			if compact {
				fx.shelves.Triage.CompactRows = true
				fx.tt.Frame()
			}
			if got := fx.row(t, "The one below"); helpers == 0 {
				want = got
			} else if got != want {
				t.Errorf("compact %v: with %d helpers the row below is at %+v, without them at %+v", compact, helpers, got, want)
			}
			for _, text := range fx.tt.Texts() {
				if strings.HasPrefix(text, "Helper ") {
					t.Errorf("a helper stands in the list: %q", text)
				}
			}
			working, pinned, recents, scheduled, _, _, _ := fx.ctrl.FamilyBuckets(time.Now())
			if counts := fx.ctrl.computeDesktopTriageCounts(working, pinned, recents, scheduled); counts.AttentionCount != 0 || counts.RunningCount != 0 {
				t.Errorf("%d finished helpers ask for attention %d, running %d", helpers, counts.AttentionCount, counts.RunningCount)
			}
		}
	}
}

func TestARowSaysHowFarItsHelpersAre(t *testing.T) {
	started := minutesAgo(20)
	owner := agentproto.Session{ID: "refunds", Title: "Refunds and export", Status: "idle", Branch: "main", CreatedAt: minutesAgo(30), UpdatedAt: minutesAgo(2)}
	sessions := []agentproto.Session{owner}
	for i, status := range []string{"running", "running", "idle", "idle"} {
		h := helperOf("refunds", i, status)
		if status == "running" {
			h.TurnStartedAt = &started
		}
		sessions = append(sessions, h)
	}
	fx := newHelperFixture(t, sessions...)
	fx.shelves.WorkingExpanded = true
	fx.tt.Frame()
	if says := fx.tx.SidebarHelpersAtWorkFmt(2, 4); !slices.ContainsFunc(fx.tt.Texts(), func(s string) bool { return strings.Contains(s, says) }) {
		t.Errorf("the row does not say %q; texts=%v", says, fx.tt.Texts())
	}
	high := fx.row(t, "Refunds and export").H

	for i := range fx.host.sessions {
		fx.host.sessions[i].Status = "idle"
	}
	fx = newHelperFixture(t, fx.host.sessions...)
	if slices.ContainsFunc(fx.tt.Texts(), func(s string) bool { return strings.Contains(s, "at work") }) {
		t.Errorf("the words stay once all are done; texts=%v", fx.tt.Texts())
	}
	if got := fx.row(t, "Refunds and export").H; got != high {
		t.Errorf("the row is %v high while helpers work and %v after", high, got)
	}
}

// What a chat said before its helpers are done is no result yet, on the card
// beside its row as in the row.
func TestTheCardOfARowWaitsForTheHelpers(t *testing.T) {
	owner := agentproto.Session{ID: "refunds", Title: "Refunds and export", Status: "idle", HasUnread: true, CreatedAt: minutesAgo(30), UpdatedAt: minutesAgo(2)}
	fx := newHelperFixture(t, owner, helperOf("refunds", 0, "running"), helperOf("refunds", 1, "running"))
	fx.host.previews = map[string]SessionPreview{"refunds": {StatusKind: "idle", StatusTitle: fx.tx.SidebarUnreadResult(), Snippet: "Started both."}}
	fx.shelves.WorkingExpanded = true
	fx.tt.SetSize(900, 900)
	fx.tt.Frame()
	row := fx.row(t, "Refunds and export")
	fx.tt.Move(row.X+20, row.Y+row.H/2)
	fx.tt.Frame()
	fx.tt.Advance(200 * time.Millisecond)
	fx.tt.Frame()
	if _, ok := fx.tt.AccessByRole(ui.RolePopup, "Refunds and export"); !ok {
		t.Fatalf("no card beside the row; texts=%v", fx.tt.Texts())
	}
	says, texts := fx.tx.SidebarHelpersAtWorkFmt(2, 2), fx.tt.Texts()
	if !slices.Contains(texts, says) || slices.Contains(texts, fx.tx.SidebarUnreadResult()) {
		t.Errorf("the card does not say %q; texts=%v", says, texts)
	}
}

func TestAHelpersQuestionIsInTheRowOfItsOwner(t *testing.T) {
	asks := helperOf("refunds", 1, "running")
	asks.PendingCount, asks.PendingApprovalCount = 1, 1
	fx := newHelperFixture(t,
		agentproto.Session{ID: "newer", Title: "Newer chat", Status: "idle", CreatedAt: minutesAgo(5), UpdatedAt: minutesAgo(1)},
		agentproto.Session{ID: "refunds", Title: "Refunds and export", Status: "running", CreatedAt: minutesAgo(90), UpdatedAt: minutesAgo(80)},
		asks,
	)
	if fx.row(t, "Refunds and export").Y >= fx.row(t, "Newer chat").Y {
		t.Error("what waits for the user does not stand on top of Recents")
	}
	if fx.hasRow("Helper 1 of refunds") {
		t.Error("the helper has a row beside its owner's")
	}
	if !slices.ContainsFunc(fx.tt.Texts(), func(s string) bool { return s == fx.tx.AgentSidebarPendingBadge(1) }) {
		t.Errorf("the row carries no mark; texts=%v", fx.tt.Texts())
	}
	clickRoleAtCenter(t, fx.tt, ui.RoleButton, "Refunds and export")
	if !slices.Equal(fx.host.boundIDs, []string{"refunds-h1"}) {
		t.Errorf("a press on the row opened %v, want the question", fx.host.boundIDs)
	}
	fx.host.activeID = "refunds-h1"
	fx.tt.Frame()
	clickRoleAtCenter(t, fx.tt, ui.RoleButton, "Refunds and export")
	if fx.host.boundIDs[len(fx.host.boundIDs)-1] != "refunds" {
		t.Errorf("with the question open a press opened %v, want the owner", fx.host.boundIDs)
	}
}

func TestAScheduleIsOneRow(t *testing.T) {
	var sessions []agentproto.Session
	for i := range 6 {
		sessions = append(sessions, agentproto.Session{
			ID: fmt.Sprintf("run%d", i), Title: fmt.Sprintf("Nightly check %d", i), Status: "idle", ScheduledTaskID: "nightly", MessageCount: 2,
			CreatedAt: minutesAgo(10 + 60*i), UpdatedAt: minutesAgo(9 + 60*i),
		})
	}
	fx := newHelperFixture(t, sessions...)
	fx.shelves.ScheduledExpanded = true
	fx.tt.Frame()
	fx.row(t, "Nightly check 0")
	for i := 1; i < 6; i++ {
		if fx.hasRow(fmt.Sprintf("Nightly check %d", i)) {
			t.Errorf("run %d has a row beside the newest one", i)
		}
	}
	// A run that waits keeps the row of its schedule marked.
	fx.host.sessions[4].PendingCount = 1
	if n := fx.ctrl.SessionPendingCount(fx.host.sessions[0]); n != 1 {
		t.Errorf("the schedule's row counts %d questions, want the one of the earlier run", n)
	}
}

func TestSearchFindsHelpersAfterTheUsersChats(t *testing.T) {
	helper := helperOf("refunds", 1, "idle")
	helper.Title = "Export works offline"
	helper.UpdatedAt = minutesAgo(1)
	fx := newHelperFixture(t,
		agentproto.Session{ID: "refunds", Title: "Refunds and export", Status: "idle", CreatedAt: minutesAgo(30), UpdatedAt: minutesAgo(30)},
		helper,
	)
	fx.query = "export"
	fx.tt.Frame()
	fx.tt.Frame()
	in := fx.tx.HelperInOwner("Refunds and export")
	if !fx.tt.HasText(in) {
		t.Errorf("the helper is found without its owner %q; texts=%v", in, fx.tt.Texts())
	}
	for _, by := range []string{fx.tx.SidebarSearchByAnyone(), fx.tx.SidebarSearchByMe(), fx.tx.SidebarSearchByAgents()} {
		clickRoleAtCenter(t, fx.tt, ui.RoleButton, by)
	}
	if fx.host.SessionSearchOpenedBy() != agentproto.OpenedByAll {
		t.Errorf("three presses end at %q, want all again", fx.host.SessionSearchOpenedBy())
	}

	var entries []PaletteEntry
	found := func(query string) (ids []string) {
		tt := ui.NewTester(func(c *ui.Context) { entries = fx.ctrl.QuickPaletteEntries(c, &ui.Theme{}, fx.tx, query) }, 600, 700)
		tt.Frame()
		for _, e := range entries {
			if e.Kind == PaletteEntrySession {
				ids = append(ids, e.sess.ID)
			}
		}
		return ids
	}
	if got := found("export"); !slices.Equal(got, []string{"refunds", helper.ID}) {
		t.Errorf("the palette finds %v, want the user's chat before the newer helper", got)
	}
	if got := found(""); !slices.Equal(got, []string{"refunds"}) {
		t.Errorf("without words the palette lists %v, want only the user's chats", got)
	}
	fx.host.searchOpenedBy = agentproto.OpenedByAgents
	if got := found("export"); !slices.Equal(got, []string{helper.ID}) {
		t.Errorf("by agents the palette finds %v", got)
	}
}

func TestAHelperCanBeTakenIntoTheList(t *testing.T) {
	helper := helperOf("refunds", 1, "idle")
	helper.ShowInSessions = true
	fx := newHelperFixture(t,
		agentproto.Session{ID: "refunds", Title: "Refunds and export", Status: "idle", CreatedAt: minutesAgo(30), UpdatedAt: minutesAgo(30)},
		helper,
	)
	fx.row(t, helper.Title)
	labels := func(id string) (out []string) {
		for key, build := range fx.host.menuBuilders {
			if strings.HasSuffix(key, "-"+id) || strings.HasSuffix(key, id) {
				for _, it := range build() {
					out = append(out, it.Label)
				}
				return out
			}
		}
		t.Fatalf("no menu for %s", id)
		return nil
	}
	if got := labels(helper.ID); !slices.Contains(got, fx.tx.HelperTakeOutOfList()) {
		t.Errorf("menu of a helper in the list = %v", got)
	}
	if got := labels("refunds"); slices.Contains(got, fx.tx.HelperTakeOutOfList()) || slices.Contains(got, fx.tx.HelperShowInList()) {
		t.Errorf("menu of the user's own chat = %v", got)
	}
}
