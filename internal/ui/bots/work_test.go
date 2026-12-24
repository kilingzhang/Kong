package bots

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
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
		{ID: "w-run", Title: "Sync Apple Health", ProjectName: "Kong", Running: true, CanMoveToSessions: true},
		{ID: "w-wait", Title: "Summarize inbox", ProjectName: "Mail", Waiting: true, CanMoveToSessions: true},
		{ID: "w-done-1", Title: "Fix crash log", ProjectName: "Kong", CanMoveToSessions: true},
		{ID: "w-done-2", Title: "Audit hooks", ProjectName: "Kong", CanMoveToSessions: true, ShowInSessions: true},
		{ID: "w-done-3", Title: "Trim docs", ProjectName: "Kong", CanMoveToSessions: true},
		{ID: "w-local", Title: "Only in Bots"},
	}
	frames(tt)
	if !tt.HasText(tx.BotsSessionsFilterAll(6)) || !tt.HasText(tx.BotsSessionsFilterActive(2)) || !tt.HasText(tx.BotsSessionsFilterMoved(1)) {
		t.Fatalf("expected filter counts, texts=%v", tt.Texts())
	}
	for _, title := range []string{"Sync Apple Health", "Summarize inbox", "Fix crash log", "Audit hooks", "Trim docs", "Only in Bots"} {
		if !tt.HasText(title) {
			t.Fatalf("expected session %q in list, texts=%v", title, tt.Texts())
		}
	}
	if !tt.HasText(tx.BotsWorkInSessions()) || !tt.HasText(tx.BotWorkBannerInBotWorkspace()) {
		t.Fatalf("expected moved tag and Bot-only note, texts=%v", tt.Texts())
	}

	// Filters narrow the list to active sessions and sessions in Sessions.
	click(t, tt, ui.RoleButton, tx.BotsSessionsFilterActive(2))
	if !tt.HasText("Sync Apple Health") || !tt.HasText("Summarize inbox") || tt.HasText("Fix crash log") {
		t.Fatalf("active filter should show only running/waiting sessions, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsSessionsFilterMoved(1))
	if !tt.HasText("Audit hooks") || tt.HasText("Sync Apple Health") {
		t.Fatalf("moved filter should show only sessions in Sessions, texts=%v", tt.Texts())
	}

	// Search matches titles and project names, and explains no matches.
	click(t, tt, ui.RoleButton, tx.BotsSessionsFilterAll(6))
	retype(t, tt, tx.BotsSessionsSearch(), "audit")
	if !tt.HasText("Audit hooks") || tt.HasText("Fix crash log") {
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
	app.workTranscript = func(c *ui.Context, id string, w, h float32) bool {
		gotID, gotW, gotH = id, w, h
		ui.Text(c, "live transcript for "+id)
		return true
	}
	click(t, tt, ui.RoleButton, "Sync Apple Health")
	if len(app.workOpens) != 0 {
		t.Fatalf("opening detail should not open the session elsewhere, workOpens=%v", app.workOpens)
	}
	if app.workPreview != "w-run" {
		t.Fatalf("work preview = %q, want w-run", app.workPreview)
	}
	if !tt.HasText("live transcript for w-run") || !tt.HasText(tx.BotsWorkOpenWide()) || !tt.HasText(tx.BotsWorkBackToSessions()) {
		t.Fatalf("expected session detail with transcript and controls, texts=%v", tt.Texts())
	}
	if gotID != "w-run" || gotW < 100 || gotH < 100 {
		t.Fatalf("transcript rendered id=%q at %v x %v", gotID, gotW, gotH)
	}
	if !tt.HasText(tx.BotsWorkStop()) || !tt.HasText(tx.BotsWorkMoveToSessions()) || tt.HasText(tx.BotsWorkViewHere()) {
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

	// Stop and move work from the detail, updating its actions.
	click(t, tt, ui.RoleButton, tx.BotsWorkStop())
	if !slices.Equal(app.workStops, []string{"w-run"}) {
		t.Fatalf("workStops = %v, want [w-run]", app.workStops)
	}
	click(t, tt, ui.RoleButton, tx.BotsWorkMoveToSessions())
	if !slices.Equal(app.workMoves, []string{"w-run true"}) {
		t.Fatalf("workMoves = %v, want [w-run true]", app.workMoves)
	}
	frames(tt)
	if !tt.HasText(tx.BotsWorkMoveToBot()) || !tt.HasText(tx.BotsWorkInSessions()) {
		t.Fatalf("expected moved detail to offer Move back to Bot and tag, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsWorkMoveToBot())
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
	click(t, tt, ui.RoleButton, tx.BotsWorkViewHere())
	if app.workPreview != "w-run" {
		t.Fatalf("View here should pin preview, got %q", app.workPreview)
	}
	click(t, tt, ui.RoleButton, tx.BotsWorkOpenWide())
	if !slices.Equal(app.workOpens, []string{"w-run"}) || app.workPreview != "" {
		t.Fatalf("Open wide opens=%v preview=%q", app.workOpens, app.workPreview)
	}

	// Context menu still offers opening, stopping and moving a session.
	build := app.menus["bot-work-menu-w-done-1"]
	if build == nil {
		t.Fatal("missing context menu for w-done-1")
	}
	run(t, build(), tx.BotsWorkOpen())
	if !slices.Equal(app.workOpens, []string{"w-run", "w-done-1"}) {
		t.Fatalf("menu open workOpens=%v", app.workOpens)
	}
	run(t, build(), tx.BotsWorkMoveToSessions())
	if !slices.Equal(app.workMoves, []string{"w-run true", "w-run false", "w-done-1 true"}) {
		t.Fatalf("menu move workMoves=%v", app.workMoves)
	}
	frames(tt)
	build = app.menus["bot-work-menu-w-done-1"]
	run(t, build(), tx.BotsWorkMoveToBot())
	if app.workMoves[len(app.workMoves)-1] != "w-done-1 false" {
		t.Fatalf("menu move back workMoves=%v", app.workMoves)
	}
	run(t, app.menus["bot-work-menu-w-run"](), tx.BotsWorkStop())
	if !slices.Equal(app.workStops, []string{"w-run", "w-run"}) {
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
	if !tt.HasText("Assistant") || tt.HasText(tx.BotsWorkOpenWide()) {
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
	if !tt.HasText("Assistant") || tt.HasText(tx.BotsWorkOpenWide()) {
		t.Fatalf("reopening profile should open on the Bot's info, texts=%v", tt.Texts())
	}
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
		{ID: "w-run", Title: "Sync Apple Health", ProjectName: "Kong", Running: true, CanMoveToSessions: true},
		{ID: "w-moved", Title: "Audit hooks", ProjectName: "Kong", CanMoveToSessions: true, ShowInSessions: true},
		{ID: "w-local", Title: "Only in Bots"},
	}
	app.workTranscript = func(c *ui.Context, id string, w, h float32) bool {
		ui.Row(c).FillWidth().Padding(10, 12).Children(func() { ui.Text(c, "live transcript for "+id) })
		return true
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
	if !tt.HasText("Sync Apple Health") || !tt.HasText(tx.BotsSessionsFilterAll(3)) || !tt.HasText(tx.BotsWorkViewHere()) {
		t.Fatalf("phone sessions list missing controls, texts=%v", tt.Texts())
	}
	shot(tt, "bots-work-phone-list.png")
	click(t, tt, ui.RoleButton, "Sync Apple Health")
	if app.workPreview != "w-run" || !tt.HasText("live transcript for w-run") || !tt.HasText(tx.BotsWorkOpenWide()) || !tt.HasText(tx.BotsWorkSayPlaceholder()) {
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
	app.work = []WorkSession{{ID: "w-run", Title: "Sync Apple Health", ProjectName: "Kong", Running: true, CanMoveToSessions: true}}
	ctl := New(app)
	app.shown = "chat-b1"
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	app.offline = true
	app.bots.All()
	frames(tt)

	for _, label := range []string{tx.BotsWorkStop(), tx.BotsWorkMoveToSessions()} {
		click(t, tt, ui.RoleButton, label)
	}
	if len(app.workStops) != 0 || len(app.workMoves) != 0 {
		t.Fatalf("offline actions should not reach the host, stops=%v moves=%v", app.workStops, app.workMoves)
	}
	if len(app.toasts) != 2 {
		t.Fatalf("offline actions should explain themselves, toasts=%v", app.toasts)
	}
	for _, got := range app.toasts {
		if !strings.Contains(got, tx.BotsComputerOffline()) {
			t.Fatalf("toast = %q, want offline explanation", got)
		}
	}
	// View here still opens the cached detail while the computer is away.
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	click(t, tt, ui.RoleButton, tx.BotsWorkViewHere())
	if app.workPreview != "w-run" || !tt.HasText(tx.BotsWorkGone()) {
		t.Fatalf("offline detail should open and explain missing transcript, preview=%q texts=%v", app.workPreview, tt.Texts())
	}
}
