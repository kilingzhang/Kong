package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type scheduledTaskMarkdownHost struct {
	*fakeHost
	calls []AgentMarkdownOpts
}

func (h *scheduledTaskMarkdownHost) RenderAgentMarkdown(opts AgentMarkdownOpts) ui.Element {
	h.calls = append(h.calls, opts)
	return ui.Text("MD:" + opts.Source).Style(style.FontSize(11))
}

// schedulesPageTester draws the page of the scheduled tasks as wide as w.
func schedulesPageTester(s *Controller, w int) *ui.Tester {
	width := float32(w)
	tt := ui.NewTesterWith(func() {
		s.RenderScheduledTasksPage(kit.Colors(kit.IsDark()), ScheduledTasksPageArgs{HeaderH: live.Just(float32(44)), W: live.Just(width)})
	}, width, 800, ui.TesterOptions{Now: time.Now()})
	tt.Frame()
	return tt
}

func TestScheduledTaskRowRendersMarkdownTitleAndCleansChrome(t *testing.T) {
	const (
		rawTitle = "**Ship** `v2`"
		clean    = "Ship v2"
	)
	host := &scheduledTaskMarkdownHost{fakeHost: newFakeHost()}
	ctrl := New(host)
	task := agentproto.ScheduledTask{
		ID:        "task-md",
		Title:     rawTitle,
		Prompt:    "Draft **notes**",
		Enabled:   true,
		ProjectID: "proj-1",
		Schedule: agentproto.ScheduledTaskSchedule{
			Type:  agentproto.ScheduleTypeOnce,
			RunAt: "2030-01-01T00:00:00Z",
		},
		LastRunStatus: agentproto.ScheduledRunStatusNever,
	}

	host.schedTasks = map[string]ScheduledTasksServerSnapshot{kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{task}}}
	tester := schedulesPageTester(ctrl, 1100)

	var titleCall bool
	for _, call := range host.calls {
		if call.Source != rawTitle {
			continue
		}
		titleCall = true
		if call.FontSize != kit.FontBody || call.FontWeight != kit.WeightMedium ||
			call.MaxLines != 1 {
			t.Fatalf("task title must keep its title scale through Markdown: %+v", call)
		}
	}
	if !titleCall {
		t.Fatalf("task title did not reach the shared Markdown renderer: %+v", host.calls)
	}
	if !tester.HasText("MD:" + rawTitle) {
		t.Fatalf("task title was not rendered through Markdown; texts=%v", tester.Texts())
	}

	var switchLabel bool
	for _, info := range tester.AccessAll() {
		if info.Role != ui.RoleSwitch && info.Role != ui.RoleButton {
			continue
		}
		if strings.Contains(info.Name, "**") || strings.Contains(info.Name, "`") {
			t.Fatalf("accessibility label keeps Markdown markers: %q", info.Name)
		}
		if info.Name == "Enable "+clean {
			switchLabel = true
		}
	}
	if !switchLabel {
		t.Fatalf("missing cleaned switch label; access=%+v", tester.AccessAll())
	}

	tx := locales.In("en")
	if err := tester.Click(tx.SchedTaskRunNowAction()); err != nil {
		t.Fatalf("click run now: %v", err)
	}
	if len(host.toasts) == 0 || !strings.Contains(host.toasts[len(host.toasts)-1], clean) ||
		strings.Contains(host.toasts[len(host.toasts)-1], "**") {
		t.Fatalf("run-now toast must use the cleaned task title: %v", host.toasts)
	}

	if err := tester.Click(tx.SchedTaskMoreActions()); err != nil {
		t.Fatalf("open the menu: %v", err)
	}
	if err := tester.ChooseMenuItem(tx.SchedTaskDeleteAction()); err != nil {
		t.Fatalf("choose delete of %v: %v", tester.Menu(), err)
	}
	if ctrl.SchedTasks.DeleteTitle != clean {
		t.Fatalf("delete dialog title = %q, want %q", ctrl.SchedTasks.DeleteTitle, clean)
	}

	ctrl.OpenScheduledTaskDeliveries(kit.LocalServerID, task)
	if ctrl.SchedTasks.DelivUI.DeliveriesTaskTitle != clean {
		t.Fatalf("deliveries dialog title = %q, want %q", ctrl.SchedTasks.DelivUI.DeliveriesTaskTitle, clean)
	}
}

func TestScheduledTaskRowPromptPreviewHidesSessionReferenceWireText(t *testing.T) {
	const (
		wire = `<session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
		want = "先看 排查设备卡死 的日志"
	)
	host := &scheduledTaskMarkdownHost{fakeHost: newFakeHost()}
	ctrl := New(host)
	task := agentproto.ScheduledTask{
		ID:        "task-ref",
		Title:     "Daily check",
		Prompt:    "先看 " + wire + " 的日志",
		Enabled:   true,
		ProjectID: "proj-1",
		Schedule: agentproto.ScheduledTaskSchedule{
			Type:  agentproto.ScheduleTypeOnce,
			RunAt: "2030-01-01T00:00:00Z",
		},
		LastRunStatus: agentproto.ScheduledRunStatusNever,
	}

	host.schedTasks = map[string]ScheduledTasksServerSnapshot{kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{task}}}
	tester := schedulesPageTester(ctrl, 1100)

	for _, call := range host.calls {
		if strings.Contains(call.Source, "session_reference") || strings.Contains(call.Source, "session_id") {
			t.Fatalf("scheduled task preview leaked wire text: %q", call.Source)
		}
	}
	if !tester.HasText(want) {
		t.Fatalf("no prompt preview %q in %v", want, tester.Texts())
	}
	if tester.HasText("session_reference") || tester.HasText("session_id") {
		t.Fatal("rendered scheduled task row leaked reference wire text")
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "scheduled-task-session-reference.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
}
