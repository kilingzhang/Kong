package settings

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type scheduledTaskMarkdownHost struct {
	*fakeHost
	calls []AgentMarkdownOpts
}

func (h *scheduledTaskMarkdownHost) RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element {
	h.calls = append(h.calls, opts)
	return ui.Text(c, "MD:"+opts.Source).FontSize(11)
}

func TestScheduledTaskRowRendersMarkdownTitleAndCleansChrome(t *testing.T) {
	const (
		rawTitle = "**Ship** `v2`"
		clean    = "Ship v2"
	)
	host := &scheduledTaskMarkdownHost{fakeHost: newFakeHost()}
	ctrl := New(host)
	ctrl.SchedTasks.BusyTaskKeys = make(map[string]bool)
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

	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ctrl.renderScheduledTaskRow(c, p, ctrl.host.Tx(c), kit.LocalServerID, task, "UTC", time.Now())
	}, 760, 420)
	tester.Frame()

	var titleCall bool
	for _, call := range host.calls {
		if call.Source != rawTitle {
			continue
		}
		titleCall = true
		if !call.Title || call.FontSize != 13.5 || call.FontWeight != 600 ||
			call.MaxLines != 1 || !call.ToneOverride {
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

	if err := tester.Click(tx.SchedTaskDeleteAction()); err != nil {
		t.Fatalf("click delete: %v", err)
	}
	if ctrl.SchedTasks.DeleteTitle != clean {
		t.Fatalf("delete dialog title = %q, want %q", ctrl.SchedTasks.DeleteTitle, clean)
	}

	ctrl.OpenScheduledTaskDeliveries(kit.LocalServerID, task)
	if ctrl.SchedTasks.DelivUI.DeliveriesTaskTitle != clean {
		t.Fatalf("deliveries dialog title = %q, want %q", ctrl.SchedTasks.DelivUI.DeliveriesTaskTitle, clean)
	}
}
