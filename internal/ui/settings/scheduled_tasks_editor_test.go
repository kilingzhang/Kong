package settings

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// scheduleWindowsHost keeps what the windows save and delete.
type scheduleWindowsHost struct {
	*fakeHost
	saved   []agentproto.ScheduledTaskUpsertInput
	list    []deliverySummary
	read    []string // the deliveries that were read in full
	deleted []agentproto.ScheduledTaskDeleteWebhookDeliveriesInput
}

func (h *scheduleWindowsHost) UpsertScheduledTaskAsync(_ string, in agentproto.ScheduledTaskUpsertInput, done func(agentproto.ScheduledTask, error)) {
	h.saved = append(h.saved, in)
	done(agentproto.ScheduledTask{ID: in.ID}, nil)
}

func (h *scheduleWindowsHost) ListScheduledTaskWebhookDeliveriesAsync(_, _ string, done func(agentproto.ScheduledTaskListWebhookDeliveriesResult, error)) {
	done(agentproto.ScheduledTaskListWebhookDeliveriesResult{Deliveries: slices.Clone(h.list)}, nil)
}

func (h *scheduleWindowsHost) GetScheduledTaskWebhookDeliveryAsync(_, _, id string, done func(agentproto.ScheduledTaskGetWebhookDeliveryResult, error)) {
	h.read = append(h.read, id)
	for _, sum := range h.list {
		if sum.ID == id {
			done(agentproto.ScheduledTaskGetWebhookDeliveryResult{Delivery: agentproto.ScheduledTaskWebhookDelivery{
				ScheduledTaskWebhookDeliverySummary: sum, Body: `{"of":"` + id + `"}`, Headers: map[string]string{"x-id": "header of " + id},
				RenderedPrompt: "## Look at " + id + "\nThen **answer** it.\n\n![a picture](https://example.com/a.png)",
			}}, nil)
		}
	}
}

func (h *scheduleWindowsHost) DeleteScheduledTaskWebhookDeliveriesAsync(_ string, in agentproto.ScheduledTaskDeleteWebhookDeliveriesInput, done func(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult, error)) {
	h.deleted = append(h.deleted, in)
	h.list = slices.DeleteFunc(h.list, func(d deliverySummary) bool { return in.All || slices.Contains(in.DeliveryIDs, d.ID) })
	done(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{Remaining: len(h.list)}, nil)
}

func newScheduleWindowsHost() *scheduleWindowsHost {
	h := &scheduleWindowsHost{fakeHost: newFakeHost()}
	h.motion, h.targetID = int(kit.MotionOff), kit.LocalServerID
	h.projects = []agentproto.Project{{ID: "project", Name: "Kong"}}
	return h
}

// pressNamed clicks what has the role and a name that starts so.
func pressNamed(t *testing.T, tt *ui.Tester, role ui.AccessRole, name string) {
	t.Helper()
	for _, n := range tt.AccessAll() {
		if n.Role == role && strings.HasPrefix(n.Name, name) {
			tt.ClickAt(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
			frames(tt)
			return
		}
	}
	t.Fatalf("no %v named %q among %q", role, name, tt.Texts())
}

func frames(tt *ui.Tester) {
	for range 4 {
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
	}
}

// TestEditorSaysWhenTheTaskRunsNext follows what is picked. An unchanged time
// goes on from the saved one, as it does on the server.
func TestEditorSaysWhenTheTaskRunsNext(t *testing.T) {
	now, tx := time.Now(), locales.In("en")
	hourly := agentproto.ScheduledTask{ID: "hourly", Title: "Hourly", Enabled: true, NextRunAt: agentproto.FormatScheduledISO(now.Add(5*time.Minute + 30*time.Second)),
		Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: time.Hour.Milliseconds()}}
	d := scheduledTaskToDraft(kit.LocalServerID, hourly)
	says := func(want string) {
		t.Helper()
		if got, bad := d.nextRun(tx, "UTC", now); bad.text != "" || !strings.Contains(got, want) {
			t.Errorf("it says %q %q, want %q", got, bad.text, want)
		}
	}
	says("in 5")
	d.IntervalMinutes = "30"
	says("in 30")
	d.Enabled = false
	says(tx.SchedTaskStatusPaused())

	s := New(newScheduleWindowsHost())
	tt := schedulesPageTester(s, 1100)
	s.OpenEditScheduledTaskEditor(kit.LocalServerID, hourly)
	frames(tt)
	if !tt.HasText("in 5") {
		t.Errorf("the window does not say when it runs next: %q", tt.Texts())
	}
	s.SchedTasks.EditorUI.Draft.IntervalMinutes = "soon"
	if frames(tt); !tt.HasText(tx.SchedTaskErrIntervalInvalid()) || tt.HasText("in 5") {
		t.Errorf("a time that is wrong shows %q", tt.Texts())
	}
}

// TestEditorGoesToWhatIsMissing saves with the keyboard alone: every time the
// window goes to the box that is still empty.
func TestEditorGoesToWhatIsMissing(t *testing.T) {
	host, tx := newScheduleWindowsHost(), locales.In("en")
	s := New(host)
	tt := schedulesPageTester(s, 1100)
	s.OpenNewScheduledTaskEditor(kit.LocalServerID)
	frames(tt)
	ed := &s.SchedTasks.EditorUI
	save := func() { tt.Key(ui.Cmd, ui.KeyEnter); frames(tt) }

	save()
	if ed.EditorErr != tx.SchedTaskErrTitleRequired() {
		t.Fatalf("without a name it says %q", ed.EditorErr)
	}
	tt.Type("Bill")
	if frames(tt); ed.Draft.Title != "Bill" || ed.EditorErr == tx.SchedTaskErrTitleRequired() {
		t.Fatalf("the name is %q and the window still says %q", ed.Draft.Title, ed.EditorErr)
	}
	save()
	if ed.EditorErr != tx.SchedTaskErrPromptRequired() {
		t.Fatalf("without a prompt it says %q", ed.EditorErr)
	}
	tt.Type("Send it")
	frames(tt)
	save()
	if len(host.saved) != 1 || host.saved[0].Title != "Bill" || host.saved[0].Prompt != "Send it" || host.saved[0].ProjectID != "project" {
		t.Fatalf("saved %+v, the window says %q", host.saved, ed.EditorErr)
	}
	if ed.EditorOpen {
		t.Error("the window stays open after it saved")
	}
}

// TestWebhookChecksSayHowTheyAreSet reads the checks closed, opens one and
// takes a condition away, and has a wrong value open its check.
func TestWebhookChecksSayHowTheyAreSet(t *testing.T) {
	host, tx := newScheduleWindowsHost(), locales.In("en")
	age := 60
	hook := agentproto.ScheduledTask{ID: "hook", Title: "Hook", Prompt: "Look", Enabled: true, ProjectID: "project",
		Webhook: &agentproto.ScheduledTaskWebhookEndpoint{URL: "https://studio.example/hooks/1"},
		Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeWebhook, MaxDeliveryAgeMinutes: &age,
			Dedupe: &agentproto.ScheduledTaskWebhookDedupe{CoalesceKey: "{{body.id}}"},
			Filters: []agentproto.ScheduledTaskWebhookFilter{
				{Path: "body.action", Op: agentproto.WebhookFilterOpEquals, Value: "opened"}, {Path: "body.id", Op: agentproto.WebhookFilterOpExists}}}}
	s := New(host)
	tt := schedulesPageTester(s, 1100)
	s.OpenEditScheduledTaskEditor(kit.LocalServerID, hook)
	frames(tt)
	ed := &s.SchedTasks.EditorUI
	for _, want := range []string{hook.Webhook.URL, tx.SchedTaskWebhookRulesFmt(2), tx.SchedTaskWebhookAgeFmt("60"), tx.SchedTaskWebhookMergedFmt("120"), tx.SchedTaskWebhookUnsigned()} {
		if !tt.HasText(want) {
			t.Errorf("the window does not say %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText(tx.SchedTaskWebhookAddFilter()) {
		t.Error("a check is open that nobody opened")
	}
	pressNamed(t, tt, ui.RoleButton, tx.SchedTaskWebhookFilters())
	pressNamed(t, tt, ui.RoleButton, tx.SchedTaskWebhookRemoveFilter())
	if len(ed.Draft.Filters) != 1 || ed.Draft.Filters[0].Path != "body.id" || !tt.HasText(tx.SchedTaskWebhookRulesFmt(1)) {
		t.Errorf("the conditions left are %+v, shown as %q", ed.Draft.Filters, tt.Texts())
	}

	ed.Draft.CoalesceWindow = "5"
	tt.Key(ui.Cmd, ui.KeyEnter)
	if frames(tt); len(host.saved) != 0 || !tt.HasText(tx.SchedTaskErrCoalesceWinInvalid()) || !tt.HasText(tx.SchedTaskWebhookCoalesceKey()) {
		t.Errorf("a wait that is too short: saved %d times, the window says %q", len(host.saved), tt.Texts())
	}
	ed.Draft.CoalesceWindow = "30"
	tt.Key(ui.Cmd, ui.KeyEnter)
	if frames(tt); len(host.saved) != 1 || host.saved[0].Schedule.Dedupe.CoalesceWindowSeconds != 30 || len(host.saved[0].Schedule.Filters) != 1 {
		t.Errorf("saved %+v", host.saved)
	}
}

func deliveriesWindow(t *testing.T, w int) (*scheduleWindowsHost, *Controller, *ui.Tester) {
	t.Helper()
	at := func(d time.Duration) string { return agentproto.FormatScheduledISO(time.Now().Add(-d)) }
	host := newScheduleWindowsHost()
	host.list = []deliverySummary{
		{ID: "waits", Method: "POST", ReceivedAt: at(time.Minute), Outcome: agentproto.WebhookOutcomeCoalesced, PendingWindow: true},
		{ID: "ran", Method: "POST", ReceivedAt: at(time.Hour), Outcome: agentproto.WebhookOutcomeAccepted},
		{ID: "failed", Method: "POST", ReceivedAt: at(2 * time.Hour), Outcome: agentproto.WebhookOutcomeDispatchFailed, Error: "the computer did not answer"},
		{ID: "ran before", Method: "GET", ReceivedAt: at(50 * time.Hour), Outcome: agentproto.WebhookOutcomeAccepted},
	}
	s := New(host)
	tt := schedulesPageTester(s, w)
	s.OpenScheduledTaskDeliveries(kit.LocalServerID, agentproto.ScheduledTask{ID: "hook", Title: "Hook"})
	frames(tt)
	return host, s, tt
}

// TestADeliveryShowsItsPromptFormatted opens a request, whose prompt reads as in
// the editor.
func TestADeliveryShowsItsPromptFormatted(t *testing.T) {
	_, _, tt := deliveriesWindow(t, 1100)
	shootBoth(tt, "settings-delivery-prompt")
	for _, want := range []string{"Look at waits", "Then answer it."} {
		if !tt.HasText(want) {
			t.Errorf("the prompt lacks %q: %q", want, tt.Texts())
		}
	}
}

// TestDeliveriesShowARequestBesideTheList goes through the requests with the
// keyboard, narrows the list, reads it again and deletes one: some request is
// always open, the one that is next to what was there.
func TestDeliveriesShowARequestBesideTheList(t *testing.T) {
	host, s, tt := deliveriesWindow(t, 1100)
	tx, dl := locales.In("en"), &s.SchedTasks.DelivUI
	open := func(id string) {
		t.Helper()
		if dl.SelectedDeliveryID != id || !tt.HasText("header of "+id) || !tt.HasText(tx.SchedTaskDeliveriesMatchCountFmt(len(dl.Deliveries), len(dl.Deliveries))) && !s.SchedTasks.DeliveriesFilterActive() {
			t.Fatalf("open is %q, want %q beside the list: %q", dl.SelectedDeliveryID, id, tt.Texts())
		}
	}
	open("waits")
	for range 2 {
		tt.Key(0, ui.KeyDown)
		frames(tt)
	}
	open("failed")
	if !tt.HasText(tx.SchedTaskOutcomeDispatchFailedMeans()) || !tt.HasText("the computer did not answer") {
		t.Errorf("a request that failed does not say why: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyUp)
	frames(tt)
	open("ran")

	reads := len(host.read)
	pressNamed(t, tt, ui.RoleButton, tx.SchedTaskRefreshAction())
	open("ran")
	if len(host.read) != reads+1 {
		t.Errorf("reading the list again read the open request %d times", len(host.read)-reads)
	}

	pressNamed(t, tt, ui.RoleButton, tx.SchedTaskDeliveryDeleteAction())
	if len(host.deleted) != 1 || !slices.Equal(host.deleted[0].DeliveryIDs, []string{"ran"}) {
		t.Fatalf("deleted %+v", host.deleted)
	}
	open("failed")

	dl.DeliveriesFilterMethod = "GET"
	frames(tt)
	open("ran before")
	dl.DeliveriesQuery = "nothing has this"
	if frames(tt); dl.SelectedDeliveryID != "" || !tt.HasText(tx.SchedTaskDeliveriesFilteredEmpty()) {
		t.Errorf("a filter that leaves nothing shows %q", tt.Texts())
	}
	pressNamed(t, tt, ui.RoleButton, tx.SchedTaskDeliveriesResetFilters())
	open("waits")
}

// TestDeliveriesAskBeforeARunIsLost asks before it deletes a request that still
// waits to run, and before it deletes all.
func TestDeliveriesAskBeforeARunIsLost(t *testing.T) {
	host, s, tt := deliveriesWindow(t, 1100)
	tx, dl := locales.In("en"), &s.SchedTasks.DelivUI
	pressNamed(t, tt, ui.RoleButton, tx.SchedTaskDeliveryDeleteAction())
	if len(host.deleted) != 0 || !tt.HasText(tx.SchedTaskDeliveryPendingDeleteConfirm()) {
		t.Fatalf("deleted %+v without a question: %q", host.deleted, tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if frames(tt); !dl.DeliveriesOpen || tt.HasText(tx.SchedTaskDeliveryPendingDeleteConfirm()) {
		t.Fatalf("Escape at the question: window open %v, %q", dl.DeliveriesOpen, tt.Texts())
	}

	dl.DeliveriesConfirmClear = true
	if frames(tt); !tt.HasText(tx.SchedTaskDeliveriesClearAllConfirmFmt(4)) || !tt.HasText(tx.SchedTaskDeliveriesClearPendingNote()) {
		t.Errorf("deleting all asks %q", tt.Texts())
	}
	pressNamed(t, tt, ui.RoleButton, tx.SchedTaskDeliveriesConfirmDeleteBtn())
	if len(host.deleted) != 1 || !host.deleted[0].All || !tt.HasText(tx.SchedTaskDeliveriesEmpty()) {
		t.Errorf("deleted %+v, the window shows %q", host.deleted, tt.Texts())
	}
}

// TestDeliveriesOpenOverTheListWithoutRoom shows one at a time.
func TestDeliveriesOpenOverTheListWithoutRoom(t *testing.T) {
	host, s, tt := deliveriesWindow(t, 600)
	tx, dl := locales.In("en"), &s.SchedTasks.DelivUI
	if dl.SelectedDeliveryID != "" || len(host.read) != 0 {
		t.Fatalf("%q opened by itself", dl.SelectedDeliveryID)
	}
	pressNamed(t, tt, ui.RoleListItem, tx.SchedTaskOutcomeDispatchFailed())
	if !tt.HasText("header of failed") {
		t.Fatalf("the request does not show: %q", tt.Texts())
	}
	pressNamed(t, tt, ui.RoleButton, tx.SchedTaskDeliveryBack())
	if dl.SelectedDeliveryID != "" || tt.HasText("header of failed") || !tt.HasText(tx.SchedTaskOutcomePendingWindow()) {
		t.Errorf("back shows %q", tt.Texts())
	}
}

// TestThePromptIsWrittenWhereItIsRead opens a task and types into its prompt,
// with no mode to switch, and goes from the name to the prompt with Return.
func TestThePromptIsWrittenWhereItIsRead(t *testing.T) {
	host, tx := newScheduleWindowsHost(), locales.In("en")
	s := New(host)
	tt := schedulesPageTester(s, 1100)
	task := agentproto.ScheduledTask{ID: "hours", Title: "Hours", Enabled: true, ProjectID: "project", Prompt: "Check\nthe **hours**",
		Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: time.Hour.Milliseconds()}}
	s.OpenEditScheduledTaskEditor(kit.LocalServerID, task)
	frames(tt)
	ed := &s.SchedTasks.EditorUI
	if ed.EditorScroll.MaxY() != 0 {
		t.Errorf("the window scrolls %v with nothing to scroll", ed.EditorScroll.MaxY())
	}
	for _, mode := range []string{tx.SchedTaskEditAction(), tx.FilePreviewModeRendered()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, mode); ok {
			t.Errorf("the prompt still has a button %q", mode)
		}
	}
	box, ok := tt.AccessByRole(ui.RoleTextField, tx.SchedTaskFieldPrompt())
	if !ok {
		t.Fatalf("no box for the prompt among %q", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: box.Bounds.X + 9, Y: box.Bounds.Y + 10})
	frames(tt)
	tt.Type("Now: ")
	tt.Key(ui.Cmd, ui.KeyEnter)
	if frames(tt); len(host.saved) != 1 || host.saved[0].Prompt != "Now: Check\nthe **hours**" {
		t.Fatalf("saved %+v, the window says %q", host.saved, ed.EditorErr)
	}

	s.OpenNewScheduledTaskEditor(kit.LocalServerID)
	frames(tt)
	tt.Type("Bill")
	tt.Key(0, ui.KeyEnter)
	frames(tt)
	tt.Type("- Send it")
	tt.Key(0, ui.KeyEnter)
	tt.Type("Tell me")
	if frames(tt); ed.Draft.Title != "Bill" || ed.Draft.Prompt != "- Send it\n- Tell me" {
		t.Errorf("wrote %q and %q", ed.Draft.Title, ed.Draft.Prompt)
	}
}
