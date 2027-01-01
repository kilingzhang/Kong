package bots

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestMenuItems(t *testing.T) {
	app := newFakeApp(
		bot("b1", "Assistant", primary),
		bot("b2", "Reviewer", func(v *agentproto.BotView) { v.Section = "Work" }),
		bot("b3", "Triage", func(v *agentproto.BotView) { v.Pinned = true }),
		bot("b4", "Archivist", func(v *agentproto.BotView) { v.Hidden = true }),
		bot("b5", "Scout", func(v *agentproto.BotView) { v.Hidden, v.UnreadCount, v.AttentionCount, v.LatestAtMs = true, 1, 1, 5 }),
		bot("b6", "Reader", func(v *agentproto.BotView) { v.Hidden, v.LatestAtMs = true, 5 }),
	)
	ctl := New(app)
	find := func(id string) agentchat.BotEntry {
		e, _ := app.bots.Find(kit.LocalServerID, id)
		return e
	}
	const always = "Edit name and picture | Agent and model | Check in now | Check-ins | Voice | Start over | Duplicate"
	for id, want := range map[string]string{
		"b1": "Edit name and picture | Agent and model | Check in now | Check-ins | Voice | Start over | Duplicate | - | Choose another main Bot | Delete",
		"b2": "Pin to top | - | " + always + " | Move out of Work | Move to new section | - | Hide | Delete",
		"b3": "Unpin | - | " + always + " | Move to Work | Move to new section | - | Hide | Delete",
		"b4": always + " | - | Unhide | Delete",
		"b5": "Mark as Read | - | " + always + " | - | Unhide | Delete",
		"b6": "Mark as unread | - | " + always + " | - | Unhide | Delete",
	} {
		if got := labels(ctl.MenuItems(tx, find(id))); got != want {
			t.Errorf("menu of %s = %s\nwant %s", id, got, want)
		}
	}

	run(t, ctl.MenuItems(tx, find("b5")), tx.AgentMarkSessionRead())
	run(t, ctl.MenuItems(tx, find("b6")), tx.BotsMarkUnread())
	if !slices.Equal(app.marked, []string{"chat-b5 false", "chat-b6 true"}) {
		t.Fatalf("marked = %q", app.marked)
	}
	run(t, ctl.MenuItems(tx, find("b3")), tx.BotsUnpin())
	run(t, ctl.MenuItems(tx, find("b3")), tx.BotsMoveTo("Work"))
	run(t, ctl.MenuItems(tx, find("b1")), tx.BotsDuplicate())
	run(t, ctl.sectionMenuItems(tx, "Work"), tx.BotsSectionRemove())
	calls := strings.Join(app.takeCalls(), "\n")
	for _, want := range []string{`upsert {"id":"b3","pinned":false}`, `duplicate {"id":"b1","name":"Assistant copy"}`, `"section":"Work"`} {
		if !strings.Contains(calls, want) {
			t.Errorf("calls miss %s:\n%s", want, calls)
		}
	}
	if len(app.toasts) != 0 {
		t.Fatalf("toasts=%q", app.toasts)
	}
}

// The list reads like a messenger: the main Bot and the pinned ones on top,
// then what each of the others said last.
func TestRosterListsAndOpensBots(t *testing.T) {
	app := newFakeApp(
		bot("b1", "Assistant", primary),
		bot("b2", "Reviewer", func(v *agentproto.BotView) { v.LatestText, v.UnreadCount = "Two findings in the login page.", 1 }),
		bot("b3", "Triage", func(v *agentproto.BotView) { v.Pinned, v.AttentionCount = true, 1 }),
		bot("b4", "Scout", func(v *agentproto.BotView) { v.State = agentproto.BotStateWorking }),
		bot("b5", "Archivist", func(v *agentproto.BotView) { v.Hidden, v.LatestText = true, "Nothing to file." }),
	)
	app.now = kit.BotNow{Does: kit.BotLooks, Step: "Reads the news"}
	ctl := New(app)
	tt := show(t, app, ctl, "chat-b1")
	for _, want := range []string{"Two findings in the login page.", "Reads the news", tx.BotsStateNeedsYou()} {
		if !tt.HasText(want) {
			t.Errorf("%q is missing, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("Archivist") {
		t.Error("a hidden Bot shows in the list")
	}
	click(t, tt, ui.RoleButton, tx.BotsHidden())
	if !tt.HasText("Nothing to file.") {
		t.Errorf("the hidden Bots did not open, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, "Reviewer")
	if app.shown != "chat-b2" || !tt.HasText("chat chat-b2") {
		t.Fatalf("shown = %q", app.shown)
	}

	// Enter opens the first Bot found.
	click(t, tt, ui.RoleTextField, tx.BotsSearch())
	tt.Type("sco")
	frames(tt)
	if tt.HasText("Two findings in the login page.") || !tt.HasText("Scout") {
		t.Fatalf("texts = %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	frames(tt)
	if app.shown != "chat-b4" || ctl.roster.query != "" {
		t.Fatalf("shown = %q, query = %q", app.shown, ctl.roster.query)
	}
}

// The first Bot asks for its name and its look in its own chat.
func TestMeetingTheMainBot(t *testing.T) {
	app := newFakeApp()
	ctl := New(app)
	tt := show(t, app, ctl, "")
	for _, want := range []string{tx.BotsMeetMainHello(), tx.BotsMeetMainAsk(), tx.BotsSayHello()} {
		if want != tx.BotsSayHello() && !tt.HasText(want) {
			t.Fatalf("%q is missing, texts=%v", want, tt.Texts())
		}
	}
	if app.calls != nil {
		t.Fatalf("nothing is made before the user agrees, calls=%q", app.calls)
	}
	// The card stands in the middle of the chat, which begins after the sidebar.
	if name, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsFieldName()); !ok || math.Abs(float64(name.Bounds.X+name.Bounds.W/2-(270+1080)/2)) > 1 {
		t.Errorf("the card for the name and the look is not in the middle: %v", name.Bounds)
	}
	shot(tt, "bots-meet-main.png")
	retype(t, tt, tx.BotsFieldName(), "Momo")
	click(t, tt, ui.RoleRadio, tx.BotsShapeName("owl"))
	if app.fail["upsert"] = errors.New("the computer is asleep"); true {
		click(t, tt, ui.RoleButton, tx.BotsMeetDone())
	}
	if !tt.HasText("the computer is asleep") || !app.meeting {
		t.Fatalf("a failure should stay in the meeting, texts=%v", tt.Texts())
	}
	delete(app.fail, "upsert")
	click(t, tt, ui.RoleButton, tx.BotsMeetDone())
	calls := app.takeCalls()
	if len(calls) != 1 || !strings.Contains(calls[0], `"name":"Momo"`) || !strings.Contains(calls[0], `"shape":"owl"`) || !strings.Contains(calls[0], `"primary":true`) {
		t.Fatalf("calls = %q", calls)
	}
	if app.shown != "chat-new" || ctl.meet != nil || ctl.Meeting() {
		t.Fatalf("shown = %q, meeting = %v", app.shown, ctl.meet)
	}
}

// Another Bot starts the same way. The list shows it once the user is done.
func TestMeetingAnotherBot(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	ctl := New(app)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleButton, tx.BotsNewBot())
	if !app.meeting || !tt.HasText(tx.BotsMeetHello()) {
		t.Fatalf("meeting = %v, texts=%v", app.meeting, tt.Texts())
	}
	if tt.HasText(tx.BotsSayHello()) {
		t.Fatalf("a Bot that is not saved should not be in the list, texts=%v", tt.Texts())
	}
	shot(tt, "bots-meet-another.png")
	click(t, tt, ui.RoleButton, tx.BotsMeetDone())
	if !tt.HasText(tx.BotsNameRequired()) {
		t.Fatalf("a Bot needs a name, texts=%v", tt.Texts())
	}
	retype(t, tt, tx.BotsFieldName(), "assistant")
	click(t, tt, ui.RoleButton, tx.BotsMeetDone())
	if !tt.HasText(tx.BotsNameTaken()) || len(app.calls) != 0 {
		t.Fatalf("a taken name should be refused, texts=%v calls=%q", tt.Texts(), app.calls)
	}

	retype(t, tt, tx.BotsFieldName(), "Scout")
	if tt.HasText(tx.BotsNameTaken()) {
		t.Fatal("a new name should clear the error")
	}
	app.picture = testPNG(20, 20)
	click(t, tt, ui.RoleButton, tx.BotsPictureUpload())
	shot(tt, "bots-meet-picture.png")
	click(t, tt, ui.RoleButton, tx.BotsMeetDone())
	calls := app.takeCalls()
	if len(calls) != 2 || !strings.Contains(calls[0], `"name":"Scout"`) || strings.Contains(calls[0], `"primary":true`) || !strings.HasPrefix(calls[1], `avatar.set {"id":"new"`) {
		t.Fatalf("calls = %.300q", calls)
	}
	if app.shown != "chat-new" {
		t.Fatalf("the new Bot's chat should open, shown=%q", app.shown)
	}
}

// A new Bot the user does not finish leaves nothing behind.
func TestLeavingANewBot(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary), bot("b2", "Triage", nil))
	ctl := New(app)
	tt := show(t, app, ctl, "chat-b2")
	begin := func() {
		t.Helper()
		click(t, tt, ui.RoleButton, tx.BotsNewBot())
		if name, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsFieldName()); !ok || name.Value != "" {
			t.Fatalf("a new Bot should start without a name, field=%+v", name)
		}
		retype(t, tt, tx.BotsFieldName(), "Scout")
	}
	begin()
	click(t, tt, ui.RoleButton, tx.BotsCancel())
	if app.shown != "chat-b2" || ctl.meet != nil {
		t.Fatalf("Cancel should go back to the chat before, shown = %q, meeting = %v", app.shown, ctl.meet)
	}
	begin()
	click(t, tt, ui.RoleButton, "Assistant")
	if app.shown != "chat-b1" || ctl.meet != nil || tt.HasText("Scout") {
		t.Fatalf("another Bot should end it, shown = %q, meeting = %v, texts=%v", app.shown, ctl.meet, tt.Texts())
	}
	begin()
	if calls := app.takeCalls(); len(calls) != 0 {
		t.Fatalf("nothing should be saved, calls=%q", calls)
	}
}

// A user who does not wait for a new Bot to be saved still hears that it failed.
func TestANewBotThatFailsAfterTheUserLeft(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	ctl := New(app)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleButton, tx.BotsNewBot())
	retype(t, tt, tx.BotsFieldName(), "Scout")
	app.fail["upsert"] = errors.New("the computer is asleep")
	app.OpenSession("chat-b1") // before the answer is there
	ctl.finishMeeting(tx)
	frames(tt)
	if want := tx.BotsMeetFailed("Scout") + ": the computer is asleep"; !slices.Contains(app.toasts, want) || app.shown != "chat-b1" || ctl.meet != nil {
		t.Fatalf("toasts = %q, shown = %q, meeting = %v", app.toasts, app.shown, ctl.meet)
	}
}

func TestProfileEditsTheLook(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary), bot("b2", "Reviewer", nil))
	ctl := New(app)
	tt := show(t, app, ctl, "chat-b2")
	click(t, tt, ui.RoleButton, "Reviewer") // the row, or the name above the chat
	if !ctl.profileOpen {
		ctl.SetProfileOpen(true)
		frames(tt)
	}
	shot(tt, "bots-profile.png")
	run(t, app.menus["bot-profile-menu-"+kit.LocalServerID+"/b2"](), tx.BotsEditLook())
	frames(tt)
	shot(tt, "bots-profile-edit.png")

	// Nothing changes until the user saves.
	retype(t, tt, tx.BotsFieldName(), "Nobody")
	click(t, tt, ui.RoleButton, tx.BotsCancel())
	if calls := app.takeCalls(); len(calls) != 0 || tt.HasText("Nobody") {
		t.Fatalf("calls = %q", calls)
	}
	click(t, tt, ui.RoleButton, tx.BotsEditLook())
	tt.Advance(doubleTapTime)
	frames(tt)
	retype(t, tt, tx.BotsFieldName(), " assistant ")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if !tt.HasText(tx.BotsNameTaken()) || len(app.calls) != 0 {
		t.Fatalf("a taken name should be refused, texts=%v calls=%q", tt.Texts(), app.calls)
	}
	retype(t, tt, tx.BotsFieldName(), "Reviewer")
	retype(t, tt, tx.BotsFieldJob(), "Reviews every PR")
	click(t, tt, ui.RoleRadio, tx.BotsShapeName("owl"))
	click(t, tt, ui.RoleButton, tx.BotsSave())
	calls := app.takeCalls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], `upsert {"id":"b2"`) || !strings.Contains(calls[0], `"label":"Reviews every PR"`) ||
		!strings.Contains(calls[0], `"shape":"owl"`) || strings.Contains(calls[0], `"name"`) {
		t.Fatalf("calls = %q", calls)
	}

	click(t, tt, ui.RoleButton, tx.BotsEditLook())
	tt.Advance(doubleTapTime)
	frames(tt)
	app.picture = []byte("not a picture")
	click(t, tt, ui.RoleButton, tx.BotsPictureUpload())
	if len(app.toasts) != 1 || !strings.Contains(app.toasts[0], tx.BotsPictureUnreadable()) {
		t.Fatalf("toasts = %q", app.toasts)
	}
	app.picture = testPNG(40, 20)
	click(t, tt, ui.RoleButton, tx.BotsPictureUpload())
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if calls := app.takeCalls(); len(calls) != 1 || !strings.HasPrefix(calls[0], `avatar.set {"id":"b2"`) {
		t.Fatalf("calls = %.200q", calls)
	}
	if ctl.page(app.bots.All()[1]).edit != nil {
		t.Fatal("the fields stay open after saving")
	}
}

// TestDoubleTapOnTheFace: twice on the face pats the Bot,
// once changes how it looks.
func TestDoubleTapOnTheFace(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleButton, tx.BotsEditLook())
	click(t, tt, ui.RoleButton, tx.BotsEditLook())
	tt.Advance(2 * doubleTapTime)
	frames(tt)
	if calls := app.takeCalls(); len(calls) != 1 || !strings.HasPrefix(calls[0], `pat {"id":"b1","at_ms":`) || ctl.pages[kit.LocalServerID+"/b1"].edit != nil {
		t.Fatalf("calls = %q", calls)
	}
	if e := app.bots.All()[0]; len(e.Pats) != 1 || ctl.moods[pageKey(e)].flash != pixelart.BotShy {
		t.Fatalf("after a pat: %v, face %d", e.Pats, ctl.moods[pageKey(e)].flash)
	}
}

func TestStartOverAndDeleteAskFirst(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary), bot("b2", "Reviewer", nil))
	ctl := New(app)
	tt := show(t, app, ctl, "chat-b1")
	menu := app.menus["bots-menu-"+kit.LocalServerID+"/b2"]
	run(t, menu(), tx.BotsStartOver())
	frames(tt)
	if !tt.HasText(tx.BotsStartOverTitle("Reviewer")) || len(app.calls) != 0 {
		t.Fatalf("starting over should ask first, texts=%v", tt.Texts())
	}
	shot(tt, "bots-start-over.png")
	click(t, tt, ui.RoleButton, tx.BotsStartOver())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`new_chat {"id":"b2"}`}) || app.shown != "chat-b2" || ctl.confirm.open {
		t.Fatalf("calls = %q, shown = %q", calls, app.shown)
	}

	run(t, menu(), tx.BotsDelete())
	frames(tt)
	if !tt.HasText(tx.BotsDeleteConfirmTitle("Reviewer")) {
		t.Fatalf("delete should ask first, texts=%v", tt.Texts())
	}
	shot(tt, "bots-delete.png")
	click(t, tt, ui.RoleButton, tx.BotsDeleteAction())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`delete {"id":"b2"}`}) || ctl.confirm.open {
		t.Fatalf("calls = %q, asking = %v", calls, ctl.confirm.open)
	}
	if app.shown != "chat-b1" {
		t.Fatalf("the main Bot's chat should take the place of the deleted one, shown %q", app.shown)
	}
}

func TestChooseAndReplaceTheMainBot(t *testing.T) {
	app := newFakeApp(bot("b1", "Reviewer", func(v *agentproto.BotView) { v.Label = "Reviews every PR" }), bot("b2", "Triage", nil))
	ctl := New(app)
	tt := show(t, app, ctl, "")
	click(t, tt, ui.RoleButton, tx.BotsIntroChoose())
	if !tt.HasText(tx.BotsPrimaryChooseTitle()) {
		t.Fatalf("texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleRadio, "Triage")
	shot(tt, "bots-choose-primary.png")
	app.fail["set_primary"] = errors.New("the computer is asleep")
	click(t, tt, ui.RoleButton, tx.BotsConfirm())
	if !ctl.choose.open || !tt.HasText("the computer is asleep") {
		t.Fatalf("a failure should stay in the dialog, texts=%v", tt.Texts())
	}
	delete(app.fail, "set_primary")
	click(t, tt, ui.RoleButton, tx.BotsConfirm())
	if calls := app.takeCalls(); ctl.choose.open || !slices.Equal(calls, []string{`set_primary {"id":"b2"}`}) || app.shown != "chat-b2" {
		t.Fatalf("open=%v calls=%q shown=%q", ctl.choose.open, calls, app.shown)
	}

	app.change(func(list []agentproto.BotView) { list[1].Primary = true })
	ctl.OpenChooseMain()
	frames(tt)
	if !tt.HasText(tx.BotsPrimaryReplaceDesc("Triage")) {
		t.Fatalf("texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleRadio, "Triage"); ok {
		t.Fatal("the current main Bot is not a choice")
	}
}

func TestRoutinePage(t *testing.T) {
	ms := time.Now().UnixMilli()
	hook := agentproto.BotRoutineView{BotRoutine: agentproto.BotRoutine{
		ID: "rt_1", BotID: "b1", Name: "Deploy watch", Enabled: true, Instruction: "Read the deploy result and tell me when it failed.",
		Triggers: []agentproto.BotTrigger{{Type: agentproto.BotTriggerWebhook, Filter: "production only"}},
	}}
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary, v.Routines = true, []agentproto.BotRoutineView{hook} }))
	app.detail = agentproto.BotRoutineDetail{BotRoutineView: hook, Webhook: &agentproto.BotWebhook{URL: "https://studio.example/hooks/bots/rt_1", Key: "k-123"},
		Runs: []agentproto.BotRoutineRun{
			{ID: "run_2", Status: agentproto.BotRunRunning, Cause: agentproto.BotRunTest, StartedAtMs: ms},
			{ID: "run_1", Status: agentproto.BotRunFailed, Cause: agentproto.BotTriggerWebhook, Error: "Codex is signed out.", StartedAtMs: ms - 60_000},
		}}
	ctl := New(app)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleButton, tx.BotsScreen())
	click(t, tt, ui.RoleButton, "Deploy watch")
	for _, want := range []string{hook.Instruction, tx.BotsWhenWebhook() + " · " + tx.BotsWhenFilter("production only"), "Authorization: Bearer k-123", tx.BotsRunCause("webhook"), "Codex is signed out."} {
		if !tt.HasText(want) {
			t.Fatalf("%q is missing, texts=%v", want, tt.Texts())
		}
	}
	shot(tt, "bots-routine-webhook.png")
	click(t, tt, ui.RoleButton, tx.BotsCopyItem(tx.BotsWebhookAddress()))
	if tt.Clipboard() != "https://studio.example/hooks/bots/rt_1" {
		t.Fatalf("clipboard = %q", tt.Clipboard())
	}

	click(t, tt, ui.RoleButton, tx.BotsRoutineTest())
	click(t, tt, ui.RoleSwitch, tx.BotsRoutineOn())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`routines.test {"id":"rt_1"}`, `routines.enable {"id":"rt_1","enabled":false}`}) {
		t.Fatalf("calls = %q", calls)
	}
	if !tt.HasText(tx.BotsRoutinePaused()) {
		t.Fatalf("the page should say that it is paused, texts=%v", tt.Texts())
	}

	run(t, app.menus["bot-profile-menu-"+kit.LocalServerID+"/b1rt_1"](), tx.BotsRoutineDelete())
	frames(tt)
	click(t, tt, ui.RoleButton, tx.BotsDeleteAction())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`routines.delete {"id":"rt_1"}`}) || ctl.pages[kit.LocalServerID+"/b1"].routineID != "" {
		t.Fatalf("calls = %q", calls)
	}
}

// The profile says when routines run next, and switches them without leaving.
func TestProfileListsRoutines(t *testing.T) {
	daily := agentproto.BotRoutineView{BotRoutine: agentproto.BotRoutine{
		ID: "rt_1", BotID: "b1", Name: "Morning brief", Enabled: true, Instruction: "Sum up my day.",
		Triggers: []agentproto.BotTrigger{{Type: agentproto.BotTriggerSchedule, EveryMinutes: 30}},
	}}
	broken := daily
	broken.ID, broken.Name, broken.LastRun = "rt_2", "Rent reminder", &agentproto.BotRoutineRun{Status: agentproto.BotRunFailed, Error: agentproto.BotRunErrLimit}
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary, v.Routines = true, []agentproto.BotRoutineView{daily, broken} }))
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	if !tt.HasText(tx.BotsMainRole()) || !tt.HasText(kit.BotRoutineWhen(tx, daily.BotRoutine, "UTC")) || !tt.HasText(tx.BotsRunErrorLimit()) {
		t.Fatalf("texts=%v", tt.Texts())
	}
	run(t, app.menus["bot-routine-menu-rt_1"](), tx.BotsRoutinePause())
	frames(tt)
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`routines.enable {"id":"rt_1","enabled":false}`}) || !tt.HasText(tx.BotsRoutinePaused()) {
		t.Fatalf("calls = %q, texts=%v", calls, tt.Texts())
	}

	// Next time it opens on the Bot, not on a routine looked at earlier.
	click(t, tt, ui.RoleButton, "Morning brief")
	click(t, tt, ui.RoleButton, tx.BotsProfileClose())
	if ctl.profileOpen {
		t.Fatal("the profile stays open")
	}
	click(t, tt, ui.RoleButton, tx.BotsScreen())
	if !tt.HasText("Rent reminder") {
		t.Fatalf("texts=%v", tt.Texts())
	}
}

// Each Bot keeps its own files; the profile opens them, and on the phone it
// gets out of the way of the file.
func TestProfileOpensTheFiles(t *testing.T) {
	filed := func(v *agentproto.BotView) {
		v.Folder = "/bots/b1"
		v.Files = []string{agentproto.BotFileSoul, agentproto.BotFileUser, agentproto.BotFileHeartbeat, "memory/2026-12-17.md", "memory/2026-12-16.md"}
	}
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary = true; filed(v) }))
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	for _, want := range []string{tx.BotsFiles(), tx.BotsFileSoul(), tx.BotsFileUser(), tx.BotsFileHeartbeat(), tx.BotsFileNotes()} {
		if !tt.HasText(want) {
			t.Fatalf("%q is missing, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText(tx.BotsFileAgents()) || tt.HasText("2026-12-16") {
		t.Fatalf("a file that is not there, or a day, has a row of its own: %v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsFileUser())
	run(t, app.menus["bot-file-notes-"+kit.LocalServerID+"/b1"](), "2026-12-16")
	want := []string{"/bots/b1 USER.md", "/bots/b1 memory/2026-12-16.md"}
	if !slices.Equal(app.files, want) || !ctl.profileOpen {
		t.Fatalf("opened %q, profile = %v", app.files, ctl.profileOpen)
	}

	phone := newFakeApp(bot("b1", "Assistant", filed))
	pctl := New(phone)
	phone.shown = "chat-b1"
	pctl.SetProfileOpen(true)
	pt := showPhone(phone, pctl)
	click(t, pt, ui.RoleButton, tx.BotsFileUser())
	if !slices.Equal(phone.files, []string{"/bots/b1 USER.md"}) || pctl.profileOpen {
		t.Fatalf("opened %q, profile = %v", phone.files, pctl.profileOpen)
	}
}

// The menu sets when a Bot checks in on the user.
func TestChangeCheckIns(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	open := func() {
		t.Helper()
		run(t, app.menus["bot-profile-menu-"+kit.LocalServerID+"/b1"](), tx.BotsCheckIns())
		frames(tt)
		if !tt.HasText(tx.BotsCheckInsDesc("Assistant")) {
			t.Fatalf("the dialog did not open, texts=%v", tt.Texts())
		}
	}
	saved := func() agentproto.BotCheckIn {
		t.Helper()
		click(t, tt, ui.RoleButton, tx.BotsSave())
		calls := app.takeCalls()
		if len(calls) != 1 || !strings.HasPrefix(calls[0], "upsert ") {
			t.Fatalf("calls = %q", calls)
		}
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal([]byte(strings.TrimPrefix(calls[0], "upsert ")), &in); err != nil || in.ID != "b1" || in.CheckIn == nil {
			t.Fatalf("input = %+v, %v", in, err)
		}
		return *in.CheckIn
	}

	// The usual times are saved as such, so they follow Kong's own.
	open()
	if n := len(ctl.checkIn.times); !ctl.checkIn.on || n != len(agentproto.DefaultBotCheckInTimes) {
		t.Fatalf("state = %+v", ctl.checkIn)
	}
	if c := saved(); c.Off || c.Times != nil {
		t.Fatalf("saved %+v", c)
	}

	open()
	click(t, tt, ui.RoleButton, tx.BotsCheckInsRemove("13:30"))
	click(t, tt, ui.RoleButton, tx.BotsCheckInsRemove("17:30"))
	click(t, tt, ui.RoleButton, tx.BotsCheckInsAdd())
	ctl.checkIn.times[0] = clockOf("10:15")
	if c := saved(); c.Off || !slices.Equal(c.Times, []string{"10:15", "21:30", "23:30"}) {
		t.Fatalf("saved %+v", c)
	}

	open()
	ctl.checkIn.on = false
	frames(tt)
	if tt.HasText(tx.BotsCheckInsTimes()) {
		t.Fatal("a Bot that does not check in has no times to set")
	}
	if c := saved(); !c.Off {
		t.Fatalf("saved %+v", c)
	}
}

// The profile has the gist of the day, and opens the whole of it.
func TestToday(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) {
		v.Primary = true
		v.Routines = []agentproto.BotRoutineView{{BotRoutine: agentproto.BotRoutine{ID: "r1", Name: "Morning brief", Enabled: true}}}
	}))
	now := time.Now()
	at := func(h int) int64 {
		return time.Date(now.Year(), now.Month(), now.Day(), h, 5, 0, 0, time.Local).UnixMilli()
	}
	app.today = agentproto.BotTodayResult{
		Waiting: []agentproto.BotTodayRow{{Kind: agentproto.BotTodaySession, Status: agentproto.BotReportNeedsYou, Title: "Fix release script", Text: "rm -r build", AtMs: at(9), SessionID: "s1"}},
		Done: []agentproto.BotTodayRow{
			{Kind: agentproto.BotTodayCheckIn, Status: agentproto.BotReportMessage, Text: "Your train leaves at five.", AtMs: at(13)},
			{Kind: agentproto.BotTodayRoutine, Status: agentproto.BotReportMessage, Title: "Morning brief", Text: "Two reviews wait.", AtMs: at(8), RoutineID: "r1"},
		},
		Quiet: []agentproto.BotTodayRow{{Kind: agentproto.BotTodayCheckIn, Status: agentproto.BotReportQuiet, AtMs: at(9)}},
	}
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	if !tt.HasText(tx.BotsTodayWaiting(1)) {
		t.Fatalf("no gist in the profile: %v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsToday())
	for _, want := range []string{tx.BotsTodayWaitingTitle(), "rm -r build", tx.BotsTodayMorning(), "Two reviews wait.", tx.BotsTodayAfternoon(), "Your train leaves at five.", tx.BotsTodayQuiet(1)} {
		if !tt.HasText(want) {
			t.Errorf("the page misses %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText(tx.BotsTodayEvening()) {
		t.Error("an empty part of the day shows")
	}
	click(t, tt, ui.RoleButton, "Fix release script")
	if !slices.Equal(app.workOpens, []string{"s1"}) {
		t.Fatalf("opened %q", app.workOpens)
	}
	click(t, tt, ui.RoleButton, tx.BotsCheckInNow())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`check_in {"id":"b1"}`}) {
		t.Fatalf("calls = %q", calls)
	}
	click(t, tt, ui.RoleButton, "Morning brief")
	if !tt.HasText(tx.BotsRoutineInstruction()) {
		t.Fatalf("the routine did not open: %v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsBack())
	if !tt.HasText(tx.BotsTodayWaitingTitle()) {
		t.Fatalf("back goes to the day: %v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsBack())
	if tt.HasText(tx.BotsTodayWaitingTitle()) || !tt.HasText(tx.BotsRoutines()) {
		t.Fatalf("back again goes to the Bot: %v", tt.Texts())
	}
}

// TestChangeTheMode: a new mode alone leaves the agent as it is, so that one
// that is signed out does not hold it up.
func TestChangeTheMode(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) {
		v.Primary = true
		v.Profile = agentproto.ExecutionProfile{Driver: agentproto.DriverCodex, Model: "gpt-6"}
		v.RuntimeMode = agentproto.RuntimeModeFullAccess
	}))
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	run(t, app.menus["bot-profile-menu-"+kit.LocalServerID+"/b1"](), tx.BotsAgent())
	frames(tt)
	if app.agent.RuntimeMode == nil || *app.agent.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("the dialog offers no mode: %+v", app.agent)
	}
	*app.agent.RuntimeMode = agentproto.RuntimeModeReadOnly
	frames(tt)
	calls := app.takeCalls()
	if len(calls) != 1 {
		t.Fatalf("calls = %q", calls)
	}
	var in agentproto.BotUpsertInput
	if err := json.Unmarshal([]byte(strings.TrimPrefix(calls[0], "upsert ")), &in); err != nil || in.Profile != nil || in.RuntimeMode == nil || *in.RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("input = %+v, %v", in, err)
	}
}

func TestChangeTheAgent(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) {
		v.Primary = true
		v.Profile = agentproto.ExecutionProfile{Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:work", Model: "gpt-6", ServiceTier: "fast"}
	}))
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	if tt.HasText("gpt-6") || tt.HasText(tx.BotsAgent()) {
		t.Fatalf("the profile shows the agent, texts=%v", tt.Texts())
	}
	open := func() {
		t.Helper()
		run(t, app.menus["bot-profile-menu-"+kit.LocalServerID+"/b1"](), tx.BotsAgent())
		frames(tt)
		if !tt.HasText(tx.BotsAgentDesc("Assistant")) {
			t.Fatalf("the dialog did not open, texts=%v", tt.Texts())
		}
	}
	saved := func() agentproto.ExecutionProfile {
		t.Helper()
		frames(tt)
		calls := app.takeCalls()
		if len(calls) != 1 || !strings.HasPrefix(calls[0], "upsert ") {
			t.Fatalf("calls = %q", calls)
		}
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal([]byte(strings.TrimPrefix(calls[0], "upsert ")), &in); err != nil || in.ID != "b1" || in.Profile == nil {
			t.Fatalf("input = %+v, %v", in, err)
		}
		return *in.Profile
	}

	// The same agent keeps its account, and fast mode turns off.
	open()
	if *app.agent.Engine != agentproto.EngineCodex || *app.agent.Model != "gpt-6" || *app.agent.ServiceTier != "fast" || app.agent.RuntimeMode != nil {
		t.Fatalf("field = %+v", app.agent)
	}
	*app.agent.Model, *app.agent.Effort, *app.agent.ServiceTier = "", "high", ""
	if p := saved(); p.ProviderInstanceID != "codex:work" || p.Model != "" || p.Effort != "high" || p.ServiceTier != "default" {
		t.Fatalf("profile = %+v", p)
	}
	if !ctl.agent.open || tt.HasText(tx.BotsSave()) {
		t.Fatal("the dialog stays open, and there is nothing to save")
	}
	frames(tt)
	if calls := app.takeCalls(); len(calls) != 0 {
		t.Fatalf("it was saved again: %q", calls)
	}

	// While the list of models is open nothing is kept.
	ctl.agent.picker.Open = true
	*app.agent.Effort = "low"
	frames(tt)
	if calls := app.takeCalls(); len(calls) != 0 {
		t.Fatalf("kept while choosing: %q", calls)
	}
	ctl.agent.picker.Open = false
	if p := saved(); p.Effort != "low" {
		t.Fatalf("profile = %+v", p)
	}

	// A failure says so, and shows what the Bot still runs on.
	app.fail["upsert"] = errors.New("this agent is not available")
	*app.agent.Engine, *app.agent.Model = agentproto.EngineGrok, ""
	frames(tt)
	if !tt.HasText("this agent is not available") || *app.agent.Engine != agentproto.EngineCodex {
		t.Fatalf("engine=%s texts=%v", *app.agent.Engine, tt.Texts())
	}
	delete(app.fail, "upsert")
	*app.agent.Engine, *app.agent.Model = agentproto.EngineGrok, ""
	if p := saved(); p.Driver != agentproto.DriverACP || p.ProviderInstanceID != "acp:grok" {
		t.Fatalf("profile = %+v", p)
	}

	// Escape closes the list of models before the dialog.
	open()
	ctl.agent.picker.Open = true
	tt.Key(0, ui.KeyEscape)
	frames(tt)
	if !ctl.agent.open || ctl.agent.picker.Open {
		t.Fatal("Escape should close only the list")
	}
	tt.Key(0, ui.KeyEscape)
	frames(tt)
	if ctl.agent.open || len(app.takeCalls()) != 0 {
		t.Fatal("Escape should close the dialog and save nothing")
	}
}

// On the phone the list is the screen, and the profile a page over the chat.
func TestPhoneListAndProfile(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary, v.AttentionCount = true, 1 }),
		bot("b2", "Reviewer", func(v *agentproto.BotView) { v.LatestText = "Two findings in the login page." }))
	ctl := New(app)
	tt := showPhone(app, ctl)
	if !tt.HasText("Two findings in the login page.") || !tt.HasText(tx.BotsStateNeedsYou()) || app.asked == 0 {
		t.Fatalf("asked=%d texts=%v", app.asked, tt.Texts())
	}
	click(t, tt, ui.RoleButton, "Reviewer")
	click(t, tt, ui.RoleButton, "Reviewer")
	if app.shown != "chat-b2" || !ctl.profileOpen || !tt.HasText(tx.BotsNotifications()) {
		t.Fatalf("shown=%q open=%v texts=%v", app.shown, ctl.profileOpen, tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsProfileClose())
	if ctl.profileOpen || tt.HasText(tx.BotsNotifications()) {
		t.Fatal("the profile stays open")
	}
}

func TestWaitingBots(t *testing.T) {
	app := newFakeApp(
		bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary, v.UnreadCount = true, 3 }),
		bot("b2", "Triage", func(v *agentproto.BotView) { v.AttentionCount = 2 }),
		bot("b3", "Reviewer", nil),
		bot("b4", "Put away", func(v *agentproto.BotView) { v.Hidden, v.UnreadCount, v.AttentionCount = true, 1, 1 }),
	)
	if n, attention := New(app).Waiting(); n != 2 || attention != 1 {
		t.Fatalf("waiting = %d bots, %d need the user", n, attention)
	}
	if list := waiting(app.bots.All()); list[0].Name != "Triage" || list[1].Name != "Assistant" {
		t.Fatalf("first is %q", list[0].Name)
	}
}

// Every avatar name the app stores has its own drawing or ink.
func TestEveryAvatarNameIsDrawn(t *testing.T) {
	for _, shape := range agentproto.BotAvatarShapes {
		if !pixelart.HasBotShape(shape) {
			t.Errorf("no drawing for %q", shape)
		}
	}
	inks := map[s.Color]string{}
	for _, color := range agentproto.BotAvatarColors {
		ink := pixelart.BotInk(color, false)
		if other := inks[ink]; other != "" {
			t.Errorf("%q and %q share an ink", other, color)
		}
		inks[ink] = color
	}
}

// Kong's own reasons come in the app's language, what an engine said stays as it is.
func TestRunErrorIsInTheAppsLanguage(t *testing.T) {
	tx := locales.In("zh-Hans")
	for _, text := range []string{
		agentproto.BotRunErrLimit, agentproto.BotRunErrRestart, agentproto.BotRunErrStopped,
		agentproto.BotRunErrMissed, agentproto.BotRunErrEngine, agentproto.BotRunErrPassed,
	} {
		if got := runError(tx, text); got == text || got == "" {
			t.Errorf("%q = %q, want it in Chinese", text, got)
		}
		if got := runError(locales.In("en"), text); got != text {
			t.Errorf("%q = %q in English", text, got)
		}
	}
	if got := runError(tx, "402 Payment Required"); got != "402 Payment Required" {
		t.Errorf("an engine's words became %q", got)
	}
}
