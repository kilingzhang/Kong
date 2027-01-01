package settings

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// runsHost has chats outside the archive, and notes the one that was opened.
type runsHost struct {
	*scheduleWindowsHost
	open  []agentproto.Session
	shown string
}

func (h *runsHost) FindSessionAny(id string) (agentproto.Session, bool) {
	for _, s := range h.open {
		if s.ID == id {
			return s, true
		}
	}
	return agentproto.Session{}, false
}

func (h *runsHost) BindActivePaneToSession(id string) { h.shown = id }

// The window of a schedule lists its runs, the newest first, and gives back one
// that is in the archive (docs/specs/session-list.md 4).
func TestAScheduleListsItsRuns(t *testing.T) {
	host, tx := &runsHost{scheduleWindowsHost: newScheduleWindowsHost()}, locales.In("en")
	s := New(host)
	tt := schedulesPageTester(s, 560)
	task := agentproto.ScheduledTask{ID: "hours", Title: "Hours", Enabled: true, ProjectID: "project", Prompt: "Check",
		Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: time.Hour.Milliseconds()}}
	s.OpenEditScheduledTaskEditor(kit.LocalServerID, task)
	frames(tt)
	runs := func() (n int) {
		for _, node := range tt.AccessAll() {
			for i := range host.taskRuns {
				if node.Role == ui.RoleButton && node.Name == kit.ChatTime(tx, time.UnixMilli(host.taskRuns[i].CreatedAt), time.Now()) {
					n++
				}
			}
		}
		return n
	}
	if runs() > 0 {
		t.Error("a schedule that never ran has a list of runs")
	}

	now := time.Now()
	for i := range 30 {
		at := now.Add(-time.Duration(i+1) * 24 * time.Hour).UnixMilli()
		sess := agentproto.Session{ID: fmt.Sprintf("run-%02d", i), Status: "idle", MessageCount: 2, CreatedAt: at, UpdatedAt: at, ScheduledTaskID: "hours"}
		switch i {
		case 0:
			sess.PendingCount = 1
		case 1:
			sess.Status = "error"
		}
		if i < 3 {
			host.open = append(host.open, sess)
		} else {
			sess.ArchivedAt = &at
		}
		host.taskRuns = append(host.taskRuns, sess)
	}
	frames(tt)
	ed := &s.SchedTasks.EditorUI
	ed.EditorScroll.ScrollTo(0, 10_000)
	frames(tt)
	when := func(i int) string { return kit.ChatTime(tx, time.UnixMilli(host.taskRuns[i].CreatedAt), now) }
	for _, want := range []string{tx.SchedTaskRuns(), when(0), when(4), tx.HelperNeedsYou(), tx.HelperFailed(), tx.ShowMoreFmt(20)} {
		if !tt.HasText(want) {
			t.Errorf("the window does not say %q: %v", want, tt.Texts())
		}
	}
	if n := runs(); n != 5 {
		t.Errorf("the window lists %d runs at first, want 5", n)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "schedule-runs.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	pressNamed(t, tt, ui.RoleButton, when(4))
	if host.openedSession != "run-04" || host.shown != "run-04" {
		t.Errorf("the archive gave back %q and %q shows, want run-04", host.openedSession, host.shown)
	}
	host.openedSession = ""
	pressNamed(t, tt, ui.RoleButton, when(2))
	if host.openedSession != "" || host.shown != "run-02" {
		t.Errorf("a run outside the archive opened %q, archive %q", host.shown, host.openedSession)
	}
	pressNamed(t, tt, ui.RoleButton, tx.ShowMoreFmt(20))
	if tt.HasText(tx.ShowMoreFmt(20)) || !tt.HasText(tx.ShowMoreFmt(5)) {
		t.Errorf("after asking for more: %v", tt.Texts())
	}
}
