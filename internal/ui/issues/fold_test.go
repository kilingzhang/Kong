package issues

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

var worker = bySession("s-fix", devRemote, "修复登录闪退", agentproto.EngineCodex)

func (a *fakeApp) says(id string, before time.Duration, lines int, first string) {
	text := first + strings.Repeat("\n这一行说了做过什么。", lines-1)
	a.rec(id, before, worker, agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text}})
}

func (a *fakeApp) checked(id string, before time.Duration, passed bool, commands ...string) {
	for _, command := range commands {
		a.rec(id, before, kong, agentproto.IssueRecord{Kind: agentproto.IssueRecordCheck, Check: &agentproto.IssueCheck{Device: devRemote, SessionID: "s-fix", Command: command, Passed: passed}})
	}
}

// buttons are the places of all buttons of a name, in and out of view.
func (s *screen) buttons(name string) (out []ui.Rect) {
	for _, node := range s.AccessAll() {
		if node.Name == name && node.Role == ui.RoleButton {
			out = append(out, node.Bounds)
		}
	}
	return out
}

func (s *screen) only(name string) ui.Rect {
	s.t.Helper()
	all := s.buttons(name)
	if len(all) != 1 {
		s.t.Fatalf("%d buttons are named %q, texts=%q", len(all), name, s.Texts())
	}
	return all[0]
}

// at is where a text begins, or the top of the view when that is further up.
func (s *screen) at(text string) float32 {
	s.t.Helper()
	for _, node := range s.AccessAll() {
		if strings.HasPrefix(node.Name, text) || strings.HasPrefix(node.Value, text) {
			return node.Bounds.Y
		}
	}
	s.t.Fatalf("%q does not show, texts=%q", text, s.Texts())
	return 0
}

func TestLongCommentsAreFolded(t *testing.T) {
	const head = 45 // what stands above the task
	for _, moves := range []bool{false, true} {
		t.Run(fmt.Sprintf("motion=%v", moves), func(t *testing.T) {
			a := sampleTasks()
			a.moves = moves
			a.says("remote-132", 3*time.Hour, 60, "一条很长的评论")
			a.says("remote-132", 2*time.Hour, 11, "一条不长的评论")
			a.says("remote-132", time.Hour, 2, "一条很短的评论")
			for range 5 {
				a.says("remote-132", time.Minute, 11, "还有一条")
			}
			s := showPage(t, a, 1208, 1000)
			rest := func() {
				s.settle()
				s.Advance(time.Second)
				s.settle()
			}
			s.ctl.openTask("remote-132")
			rest()

			more := s.only("展开") // the long one alone
			top := s.at("一条很长的评论")
			if h := more.Y - top; h < commentLow-20 || h > commentLow+20 {
				t.Errorf("a folded comment shows %.0f", h)
			}
			if gap := s.at("一条很短的评论") - s.at("一条不长的评论"); gap < 11*20 {
				t.Errorf("a comment a little longer than the fold was cut to %.0f", gap)
			}

			s.press("展开")
			rest()
			less := s.only("收起")
			if h := less.Y - s.at("一条很长的评论"); h < 60*18 {
				t.Errorf("an open comment shows %.0f", h)
			}

			// Read to its end, its top is far above. Closing brings it back.
			s.Scroll(ui.Point{X: 500, Y: 500}, 0, s.only("收起").Y-600)
			rest()
			if at := s.at("一条很长的评论"); at > head {
				t.Fatalf("the top of the comment is still in view, at %.0f", at)
			}
			less = s.only("收起")
			s.ClickAt(middleOf(less))
			rest()
			if at := s.at("一条很长的评论"); at <= head || at > head+80 {
				t.Errorf("after closing, the comment begins at %.0f", at)
			}
			s.only("展开")
		})
	}
}

func TestAnOpenCommentStaysOpen(t *testing.T) {
	a := sampleTasks()
	a.says("remote-132", time.Hour, 60, "一条很长的评论")
	s := showPage(t, a, 1208, 1000)
	s.ctl.openTask("remote-132")
	s.settle()
	s.press("展开")
	s.Scroll(ui.Point{X: 500, Y: 500}, 0, 400)
	s.settle()
	at := s.ctl.page("page", "remote-132").scroll.Y()
	s.ctl.openTask("remote-128")
	s.settle()
	s.ctl.openTask("remote-132")
	s.settle()
	s.only("收起")
	if now := s.ctl.page("page", "remote-132").scroll.Y(); at == 0 || now != at {
		t.Errorf("back at the task, the page stands at %.0f instead of %.0f", now, at)
	}
}

func TestPassedChecksAreOneLine(t *testing.T) {
	a := sampleTasks()
	a.checked("remote-132", 50*time.Minute, true, "go vet ./a", "go test ./a", "go test ./b", "go test ./c")
	a.checked("remote-132", 40*time.Minute, false, "go test ./broken")
	a.checked("remote-132", 30*time.Minute, true, "go test ./d", "go test ./e")
	s := showPage(t, a, 1208, 1000)
	s.ctl.openTask("remote-132")
	s.settle()
	// Two are not a run, and one that failed never hides in one.
	s.has("4 项检查通过", "检查没通过：go test ./broken", "检查通过：go test ./d", "检查通过：go test ./e")
	s.hasNot("检查通过：go test ./a", "2 项检查通过")
	s.press("4 项检查通过")
	s.has("检查通过：go vet ./a", "检查通过：go test ./a", "检查通过：go test ./b", "检查通过：go test ./c")
	s.press("4 项检查通过")
	s.hasNot("检查通过：go vet ./a")
}
