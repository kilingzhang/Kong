package bots

import (
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestProfileWorkSessions(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary = true }))
	ctl := New(app)
	app.shown = "chat-b1"
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")

	// The profile opens on the Bot itself, with the switch to its sessions.
	if !tt.HasText("Assistant") || !tt.HasText(tx.BotsProfileTabProfile()) {
		t.Fatalf("expected profile info and tabs, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	if !tt.HasText(tx.BotsSessionsEmpty()) || !tt.HasText(tx.BotsSessionsEmptyNote("Assistant")) {
		t.Fatalf("expected empty sessions state, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsSessionsSearch()); ok {
		t.Fatal("empty sessions list should not show search")
	}

	// Populate running, waiting, finished, moved and Bot-only sessions.
	app.work = []WorkSession{
		{ID: "w-run", Title: "Sync Apple Health", ProjectName: "Kong", Running: true, MayShowInList: true},
		{ID: "w-wait", Title: "Summarize inbox", ProjectName: "Mail", Waiting: true, MayShowInList: true},
		{ID: "w-done-1", Title: "Fix crash log", ProjectName: "Kong", MayShowInList: true},
		{ID: "w-done-2", Title: "Audit hooks", ProjectName: "Kong", MayShowInList: true, ShowInSessions: true},
		{ID: "w-done-3", Title: "Trim docs", ProjectName: "Kong", MayShowInList: true},
		{ID: "w-local", Title: "Only in Bots"},
	}
	frames(tt)
	// What waits for the user comes first, then what runs, then the rest.
	inOrder(t, tt, tx.BotsWorkStatusWaiting(), "Summarize inbox", tx.BotsWorkStatusRunning(), "Sync Apple Health",
		tx.BotsSessionsOver(), "Fix crash log", "Audit hooks", "Trim docs", "Only in Bots")
	if !tt.HasText(tx.HelperInList()) || !tt.HasText(tx.BotWorkBannerInBotWorkspace()) {
		t.Fatalf("expected moved tag and Bot-only note, texts=%v", tt.Texts())
	}

	// Search matches titles and project names, leaves out empty groups, and
	// explains no matches.
	retype(t, tt, tx.BotsSessionsSearch(), "audit")
	if !tt.HasText("Audit hooks") || tt.HasText("Fix crash log") || tt.HasText(tx.BotsWorkStatusWaiting()) {
		t.Fatalf("search should keep matching session, texts=%v", tt.Texts())
	}
	retype(t, tt, tx.BotsSessionsSearch(), "zzz")
	if !tt.HasText(tx.BotsSessionsNoMatch()) {
		t.Fatalf("expected no-match state, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsSearchClear())
	if !tt.HasText("Fix crash log") || tt.HasText(tx.BotsSessionsNoMatch()) {
		t.Fatalf("clearing search should restore sessions, texts=%v", tt.Texts())
	}

	// Opening a session shows its live detail in the sidebar; it stays put.
	var gotID string
	var gotW, gotH float32
	app.workTranscript = func(id string, w, h func() float32) {
		gotID = id
		ui.Text("live transcript for " + id)
		ui.Watch(func() [2]float32 { return [2]float32{w(), h()} }, func(size, _ [2]float32) { gotW, gotH = size[0], size[1] })
	}
	click(t, tt, ui.RoleButton, "Sync Apple Health")
	if len(app.workOpens) != 0 {
		t.Fatalf("opening detail should not open the session elsewhere, workOpens=%v", app.workOpens)
	}
	if app.workPreview != "w-run" {
		t.Fatalf("work preview = %q, want w-run", app.workPreview)
	}
	if !tt.HasText("live transcript for w-run") || !named(tt, tx.BotsWorkOpenWide()) || !named(tt, tx.BotsWorkBackToSessions()) {
		t.Fatalf("expected session detail with transcript and controls, texts=%v", tt.Texts())
	}
	if gotID != "w-run" || gotW < 100 || gotH < 100 {
		t.Fatalf("transcript rendered id=%q at %v x %v", gotID, gotW, gotH)
	}
	if !named(tt, tx.BotsWorkStop()) || !named(tt, tx.HelperShowInList()) {
		t.Fatalf("expected detail actions Stop and Move to Sessions, texts=%v", tt.Texts())
	}

	// Interjecting from the sidebar sends a message without opening or moving it.
	retype(t, tt, tx.BotsWorkSayPlaceholder(), "Check status")
	click(t, tt, ui.RoleButton, tx.AgentSend())
	if !slices.Equal(app.workSent, []string{"w-run: Check status"}) {
		t.Fatalf("workSent = %v, want [w-run: Check status]", app.workSent)
	}
	if len(app.workOpens) != 0 || !slices.Equal(app.workMoves, []string(nil)) {
		t.Fatalf("sending message moved session: opens=%v moves=%v", app.workOpens, app.workMoves)
	}
	retype(t, tt, tx.BotsWorkSayPlaceholder(), "One more")
	tt.Key(0, ui.KeyEnter)
	frames(tt)
	if !slices.Equal(app.workSent, []string{"w-run: Check status", "w-run: One more"}) {
		t.Fatalf("Enter should send message, workSent=%v", app.workSent)
	}

	// Stop and move work from the detail, updating its actions. Stop is there
	// as long as nothing is written.
	retype(t, tt, tx.BotsWorkSayPlaceholder(), "x")
	if named(tt, tx.BotsWorkStop()) || !named(tt, tx.AgentSend()) {
		t.Fatal("a message should turn Stop into Send")
	}
	tt.Key(0, ui.KeyEscape)
	frames(tt)
	click(t, tt, ui.RoleButton, tx.BotsWorkStop())
	if !slices.Equal(app.workStops, []string{"w-run"}) {
		t.Fatalf("workStops = %v, want [w-run]", app.workStops)
	}
	click(t, tt, ui.RoleButton, tx.HelperShowInList())
	if !slices.Equal(app.workMoves, []string{"w-run true"}) {
		t.Fatalf("workMoves = %v, want [w-run true]", app.workMoves)
	}
	frames(tt)
	if !named(tt, tx.HelperTakeOutOfList()) || !tt.HasText(tx.HelperInList()) {
		t.Fatalf("expected moved detail to offer Move back to Bot and tag, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.HelperTakeOutOfList())
	if !slices.Equal(app.workMoves, []string{"w-run true", "w-run false"}) {
		t.Fatalf("workMoves = %v, want [w-run true, w-run false]", app.workMoves)
	}

	// Going back returns to the list and releases the live preview.
	app.workTranscript = nil
	click(t, tt, ui.RoleButton, tx.BotsWorkBackToSessions())
	if app.workPreview != "" || !tt.HasText("Fix crash log") {
		t.Fatalf("back should release preview and show list, preview=%q texts=%v", app.workPreview, tt.Texts())
	}

	// Opening the session wide releases the preview and asks the app to show it.
	click(t, tt, ui.RoleButton, "Sync Apple Health")
	click(t, tt, ui.RoleButton, tx.BotsWorkOpenWide())
	if !slices.Equal(app.workOpens, []string{"w-run"}) || app.workPreview != "" {
		t.Fatalf("Open wide opens=%v preview=%q", app.workOpens, app.workPreview)
	}

	// A running session stops from its line, without opening it.
	click(t, tt, ui.RoleButton, tx.BotsWorkStop())
	if !slices.Equal(app.workStops, []string{"w-run", "w-run"}) || app.workPreview != "" {
		t.Fatalf("line stop workStops=%v preview=%q", app.workStops, app.workPreview)
	}

	// The menu of a line opens, stops and moves a session.
	if app.menus["bot-work-more-w-done-1"] == nil {
		t.Fatal("missing menu button for w-done-1")
	}
	build := app.menus["bot-work-menu-w-done-1"]
	if build == nil {
		t.Fatal("missing context menu for w-done-1")
	}
	run(t, build(), tx.BotsWorkOpenWide())
	if !slices.Equal(app.workOpens, []string{"w-run", "w-done-1"}) {
		t.Fatalf("menu open workOpens=%v", app.workOpens)
	}
	run(t, build(), tx.HelperShowInList())
	if !slices.Equal(app.workMoves, []string{"w-run true", "w-run false", "w-done-1 true"}) {
		t.Fatalf("menu move workMoves=%v", app.workMoves)
	}
	frames(tt)
	build = app.menus["bot-work-menu-w-done-1"]
	run(t, build(), tx.HelperTakeOutOfList())
	if app.workMoves[len(app.workMoves)-1] != "w-done-1 false" {
		t.Fatalf("menu move back workMoves=%v", app.workMoves)
	}
	run(t, app.menus["bot-work-menu-w-run"](), tx.BotsWorkStop())
	if !slices.Equal(app.workStops, []string{"w-run", "w-run", "w-run"}) {
		t.Fatalf("menu stop workStops=%v", app.workStops)
	}

	// Back releases the preview; switching back to the profile shows info.
	click(t, tt, ui.RoleButton, "Only in Bots")
	if app.workPreview != "w-local" {
		t.Fatalf("expected preview pinned to w-local, got %q", app.workPreview)
	}
	click(t, tt, ui.RoleButton, tx.BotsWorkBackToSessions())
	if app.workPreview != "" {
		t.Fatalf("back should release preview, got %q", app.workPreview)
	}
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabProfile())
	if !tt.HasText("Assistant") || named(tt, tx.BotsWorkOpenWide()) {
		t.Fatalf("switching to profile should show info, texts=%v", tt.Texts())
	}
	// Closing the profile from a session detail also releases the preview.
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	click(t, tt, ui.RoleButton, "Only in Bots")
	if app.workPreview != "w-local" {
		t.Fatalf("expected preview pinned again, got %q", app.workPreview)
	}
	click(t, tt, ui.RoleButton, tx.BotsProfileClose())
	if app.workPreview != "" {
		t.Fatalf("closing profile should release preview, got %q", app.workPreview)
	}
	ctl.SetProfileOpen(true)
	frames(tt)
	if !tt.HasText("Assistant") || named(tt, tx.BotsWorkOpenWide()) {
		t.Fatalf("reopening profile should open on the Bot's info, texts=%v", tt.Texts())
	}
}

// named reports whether something on screen has this name, such as a button
// with an icon alone.
func named(tt *ui.Tester, name string) bool {
	_, ok := tt.AccessNamed(name)
	return ok
}

// inOrder checks that the texts stand one below the other.
func inOrder(t *testing.T, tt *ui.Tester, want ...string) {
	t.Helper()
	at := 0
	for _, text := range tt.Texts() {
		if at < len(want) && text == want[at] {
			at++
		}
	}
	if at < len(want) {
		t.Fatalf("%q is not in its place, texts=%v", want[at], tt.Texts())
	}
}

// What stands side by side is level, and what stands below each other begins and
// ends on the same lines.
func TestWorkSessionsLineUp(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary = true }))
	app.work = []WorkSession{{ID: "w-run", Title: "Sync Apple Health", ProjectName: "Kong", Running: true, MayShowInList: true}}
	app.shown = "chat-b1"
	for _, phone := range []bool{false, true} {
		ctl := New(app)
		ctl.SetProfileOpen(true)
		var tt *ui.Tester
		if phone {
			tt = showPhone(app, ctl)
		} else {
			tt = show(t, app, ctl, "chat-b1")
		}
		click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
		at := func(name string) ui.Rect {
			t.Helper()
			info, ok := tt.AccessNamed(name)
			if !ok {
				t.Fatalf("%q is missing, texts=%v", name, tt.Texts())
			}
			return info.Bounds
		}
		midX := func(r ui.Rect) float32 { return r.X + r.W/2 }
		midY := func(r ui.Rect) float32 { return r.Y + r.H/2 }
		shut, tabs, more, row := at(tx.BotsProfileClose()), at(tx.BotsProfileTabs()), at(tx.BotsMoreActions("Sync Apple Health")), at("Sync Apple Health")
		if midY(shut) != midY(tabs) {
			t.Fatalf("phone=%v: the tabs stand at %v, the close button at %v", phone, midY(tabs), midY(shut))
		}
		if midX(shut) != midX(more) {
			t.Fatalf("phone=%v: the menu of a line stands at %v, the close button at %v", phone, midX(more), midX(shut))
		}
		if tabs.X != row.X || shut.X+shut.W != row.X+row.W {
			t.Fatalf("phone=%v: a line goes from %v to %v, the bar from %v to %v", phone, row.X, row.X+row.W, tabs.X, shut.X+shut.W)
		}
		if !phone {
			if screen := at(tx.BotsScreen()); midY(screen) != midY(shut) {
				t.Fatalf("the header of the chat stands at %v, the bar beside it at %v", midY(screen), midY(shut))
			}
		}
		ctl.SetProfileOpen(false)
	}
}

// Every page of the profile begins its text on one line and ends it on another,
// and the parts of a page keep the same distance, whatever they show.
func TestProfileKeepsItsDistances(t *testing.T) {
	brief := briefRoutine()
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) {
		v.Primary, v.Routines, v.Files = true, []agentproto.BotRoutineView{brief}, []string{agentproto.BotFileSoul, agentproto.BotFileUser}
	}))
	app.detail = agentproto.BotRoutineDetail{BotRoutineView: brief}
	app.today = agentproto.BotTodayResult{Done: []agentproto.BotTodayRow{{Kind: agentproto.BotTodayRoutine, Title: "Morning brief", Text: "Two reviews wait.", AtMs: 1}}}
	app.memory = agentproto.BotMemoriesResult{Memories: []agentproto.BotMemory{{ID: "m1", Content: "User lives in Osaka"}}}
	app.life = agentproto.BotLife{Companion: true, Diary: []agentproto.BotDiaryDay{{Day: "2026-12-24", File: "diary/2026-12-24.md", Line: "What a day."}}}
	app.work = []WorkSession{
		{ID: "w-wait", Title: "Summarize inbox", ProjectName: "Mail", Waiting: true},
		{ID: "w-done", Title: "Fix crash log", ProjectName: "Kong"},
	}
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	tt.Resize(1280, 960) // room for the profile at its widest
	frames(tt)
	// at is where a text stands, or the row that has it as its name.
	at := func(name string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(name)
		if !ok {
			t.Fatalf("%q is missing, texts=%v", name, tt.Texts())
		}
		return r
	}
	left := func() float32 {
		t.Helper()
		shut, ok := tt.AccessNamed(tx.BotsProfileClose())
		if !ok {
			t.Fatal("the profile has no close button")
		}
		width := float32(ProfileWidth)
		if st := ctl.page(ctl.host.Bots().All()[0]); st.routineID != "" {
			width = routineWidth
		}
		return shut.Bounds.X + shut.Bounds.W + pageEdge - width
	}
	lines := func(page string, want float32, names ...string) {
		t.Helper()
		for _, name := range names {
			if got := at(name).X - left(); got != want {
				t.Errorf("%s: %q begins at %v, want %v", page, name, got, want)
			}
		}
	}
	const row, text, beside = pageEdge, pageEdge + pageInset, pageEdge + pageInset + markWidth + markGap
	// apart is how far the heading below stands from the text above it.
	apart := func(page, above, below string) {
		t.Helper()
		a, b := at(above), at(below)
		if got := b.Y - (a.Y + a.H); got < sectionGap-1 || got > sectionGap+2 {
			t.Errorf("%s: %q stands %v below %q, want %v", page, below, got, above, sectionGap)
		}
	}

	when := kit.BotRoutineWhen(tx, brief.BotRoutine, ctl.zone(time.Now()))
	lines("profile", text, tx.BotsRoutines(), tx.BotsFiles(), tx.BotsNotifications())
	lines("profile", beside, when)
	lines("profile", row, "Morning brief", tx.BotsFileSoul(), tx.BotsFileUser())
	apart("profile", when, tx.BotsFiles())
	tabs, _ := tt.AccessNamed(tx.BotsProfileTabs())
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	if now, _ := tt.AccessNamed(tx.BotsProfileTabs()); now.Bounds != tabs.Bounds {
		t.Errorf("the tabs move from %v to %v", tabs.Bounds, now.Bounds)
	}
	lines("sessions", text, tx.BotsWorkStatusWaiting(), tx.BotsSessionsOver())
	lines("sessions", beside, "Mail", "Kong")
	lines("sessions", row, "Summarize inbox", "Fix crash log")
	apart("sessions", "Mail", tx.BotsSessionsOver())
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabProfile())

	click(t, tt, ui.RoleButton, tx.BotsToday())
	lines("today", text, tx.BotsToday(), tx.BotsTodayDone(1))
	lines("today", beside, "Two reviews wait.")
	click(t, tt, ui.RoleButton, tx.BotsBack())
	click(t, tt, ui.RoleButton, tx.BotsMemory())
	lines("memory", text, tx.BotsMemory(), tx.BotsMemoryAboutYou())
	lines("memory", row, "User lives in Osaka")
	click(t, tt, ui.RoleButton, tx.BotsBack())
	click(t, tt, ui.RoleButton, tx.BotsLife())
	lines("life", text, tx.BotsLife(), tx.BotsLifeSwitch(), tx.BotsDiary())
	lines("life", beside, "What a day.")
	click(t, tt, ui.RoleButton, tx.BotsBack())
	click(t, tt, ui.RoleButton, "Morning brief")
	lines("routine", text, "Morning brief", tx.BotsRoutineInstruction(), tx.BotsRuns())
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	lines("form", text, tx.BotsRoutineEditTitle(), tx.BotsFieldName(), tx.BotsRoutineWhen())
	lines("form", beside, tx.BotsTriggerSchedule())
}

func TestWorkDetailMissingSession(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", nil))
	ctl := New(app)
	app.shown = "chat-b1"
	ctl.SetProfileOpen(true)
	app.work = []WorkSession{{ID: "w-gone", Title: "Removed session"}}
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	click(t, tt, ui.RoleButton, "Removed session")
	// The host cannot render the session transcript: the detail explains it.
	if !tt.HasText(tx.BotsWorkGone()) {
		t.Fatalf("expected unavailable session message, texts=%v", tt.Texts())
	}
	if app.workPreview != "w-gone" {
		t.Fatalf("preview = %q, want w-gone", app.workPreview)
	}
	// If the session disappears from the list, the detail closes and list shows.
	app.work = nil
	frames(tt)
	if app.workPreview != "" || !tt.HasText(tx.BotsSessionsEmpty()) {
		t.Fatalf("missing session should close detail, preview=%q texts=%v", app.workPreview, tt.Texts())
	}
}

func TestPhoneProfileSessions(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary = true }))
	ctl := New(app)
	app.shown = "chat-b1"
	app.work = []WorkSession{
		{ID: "w-run", Title: "Sync Apple Health", ProjectName: "Kong", Running: true, MayShowInList: true},
		{ID: "w-moved", Title: "Audit hooks", ProjectName: "Kong", MayShowInList: true, ShowInSessions: true},
		{ID: "w-local", Title: "Only in Bots"},
	}
	app.workTranscript = func(id string, _, _ func() float32) {
		ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12)).Children(func() { ui.Text("live transcript for " + id) })
	}
	ctl.SetProfileOpen(true)
	tt := showPhone(app, ctl)
	if !tt.HasText(tx.BotsProfileTabProfile()) || !tt.HasText(tx.BotsProfileTabSessions()) {
		t.Fatalf("phone profile should show tabs, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	if _, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsSessionsSearch()); !ok {
		t.Fatalf("phone sessions list missing search field, texts=%v", tt.Texts())
	}
	if !tt.HasText("Sync Apple Health") || !tt.HasText(tx.BotsSessionsOver()) || !named(tt, tx.BotsMoreActions("Sync Apple Health")) {
		t.Fatalf("phone sessions list missing controls, texts=%v", tt.Texts())
	}
	shot(tt, "bots-work-phone-list.png")
	click(t, tt, ui.RoleButton, "Sync Apple Health")
	if app.workPreview != "w-run" || !tt.HasText("live transcript for w-run") || !named(tt, tx.BotsWorkOpenWide()) || !tt.HasText(tx.BotsWorkSayPlaceholder()) {
		t.Fatalf("phone detail missing preview or controls, preview=%q texts=%v", app.workPreview, tt.Texts())
	}
	shot(tt, "bots-work-phone-detail.png")
	click(t, tt, ui.RoleButton, tx.BotsWorkBackToSessions())
	if app.workPreview != "" {
		t.Fatalf("back should release preview, got %q", app.workPreview)
	}
}

func TestWorkActionsOfflineToast(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary = true }))
	app.work = []WorkSession{{ID: "w-run", Title: "Sync Apple Health", ProjectName: "Kong", Running: true, MayShowInList: true}}
	ctl := New(app)
	app.shown = "chat-b1"
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	app.offline = true
	app.bots.All()
	frames(tt)

	click(t, tt, ui.RoleButton, tx.BotsWorkStop())
	run(t, app.menus["bot-work-more-w-run"](), tx.HelperShowInList())
	// Its detail still opens, and its buttons say the same.
	click(t, tt, ui.RoleButton, "Sync Apple Health")
	if app.workPreview != "w-run" || !tt.HasText(tx.BotsWorkGone()) {
		t.Fatalf("offline detail should open and explain missing transcript, preview=%q texts=%v", app.workPreview, tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsWorkStop())
	click(t, tt, ui.RoleButton, tx.HelperShowInList())
	if len(app.workStops) != 0 || len(app.workMoves) != 0 {
		t.Fatalf("offline actions should not reach the host, stops=%v moves=%v", app.workStops, app.workMoves)
	}
	if len(app.toasts) != 4 {
		t.Fatalf("offline actions should explain themselves, toasts=%v", app.toasts)
	}
	for _, got := range app.toasts {
		if !strings.Contains(got, tx.BotsComputerOffline()) {
			t.Fatalf("toast = %q, want offline explanation", got)
		}
	}
}
