package issues

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestLook(t *testing.T) {
	const w, h = 1208, 820
	list := func(name string, do func(s *screen)) {
		t.Run(name, func(t *testing.T) {
			s := showPage(t, sampleTasks(), w, h)
			if do != nil {
				do(s)
			}
			s.settle()
			s.shot(name)
		})
	}
	page := func(name string, do func(s *screen)) {
		list(name, func(s *screen) {
			s.ctl.openTask("remote-128")
			s.settle()
			if do != nil {
				do(s)
			}
		})
	}
	list("list", nil)
	list("filter", func(s *screen) { s.press("筛选") })
	list("display", func(s *screen) { s.press("显示") })
	list("row-menu", func(s *screen) { _ = s.RightClick("手机端登录后闪退") })
	list("closed", func(s *screen) { s.press("已关闭") })
	list("board", func(s *screen) { s.press("看板") })
	list("new", func(s *screen) { s.press("新建任务") })
	list("stages", func(s *screen) {
		s.ctl.openTask("remote-128")
		s.settle()
		s.press("阶段")
		s.press("编辑阶段…")
	})
	list("search", func(s *screen) { s.press("搜索"); s.Type("登录"); s.settle() })
	list("picked", func(s *screen) { s.typed(0, ui.KeyJ); s.typed(0, ui.KeyX); s.typed(ui.Shift, ui.KeyDown) })
	page("task", nil)
	page("task-stage", func(s *screen) { s.press("阶段") })
	page("task-labels", func(s *screen) { s.press("标签") })
	page("task-state", func(s *screen) { s.press("状态") })
	page("task-chat", func(s *screen) { s.press("添加会话") })
	page("task-link", func(s *screen) { s.press("添加链接") })
	page("task-move", func(s *screen) { s.press("设备") })
	page("task-end", func(s *screen) { s.Scroll(ui.Point{X: 500, Y: 400}, 0, 3000); s.settle() })
	t.Run("task-away", func(t *testing.T) {
		a := sampleTasks()
		s := showPage(t, a, w, h)
		s.ctl.openTask("remote-128")
		s.settle()
		a.away[devRemote] = true
		s.settle()
		s.shot("task-away")
	})
	for name, change := range noticeStates {
		t.Run(name, func(t *testing.T) {
			a := sampleTasks()
			change(a)
			s := showPage(t, a, w, h)
			s.ctl.openTask("remote-128")
			s.settle()
			s.shot(name)
			p := showPhone(t, a)
			p.ctl.Show("remote-128")
			p.settle()
			p.shot("phone-" + name)
		})
	}
	t.Run("tab", func(t *testing.T) { showTask(t, sampleTasks(), "remote-128", "s-fix", 440, 860).shot("tab") })
	t.Run("empty", func(t *testing.T) { showPage(t, newFakeApp(), w, h).shot("empty") })
}

// noticeStates are the ways a task has something to say at its top.
var noticeStates = map[string]func(a *fakeApp){
	"task-merged": func(a *fakeApp) {
		a.link("remote-128", time.Minute, kong, request(412, "fix(auth): one refresh at a time", agentproto.SeenMerged, agentproto.SeenPassed))
	},
	"task-deleted": func(a *fakeApp) {
		a.rec("remote-128", time.Minute, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordDelete, Delete: &agentproto.IssueDelete{}})
	},
	"task-reopen": func(a *fakeApp) {
		a.rec("remote-128", time.Hour, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted}})
		l := agentproto.ResourceLink{Resource: agentproto.Resource{Kind: agentproto.ResourceCommit, ID: "77aa001", Repo: "https://github.com/acme/kong"}, Relation: agentproto.RelationProduced}
		l.Title = "fix(auth): keep the old one a little longer"
		a.link("remote-128", time.Minute, kong, l)
	},
}

// open shows one task of the samples as the whole page.
func open(t *testing.T, id string) *screen {
	t.Helper()
	s := showPage(t, sampleTasks(), 1208, 1400)
	s.ctl.openTask(id)
	s.settle()
	s.app.takeCalls()
	return s
}

func (s *screen) typed(mods ui.Modifiers, key ui.Key) {
	s.Key(mods, key)
	s.settle()
}

func (s *screen) sent(want ...string) {
	s.t.Helper()
	if len(s.app.toasts) > 0 && s.app.refuse == nil {
		s.t.Errorf("something was refused: %q", s.app.toasts)
	}
	calls := strings.Join(s.app.takeCalls(), "\n")
	for _, w := range want {
		if !strings.Contains(calls, w) {
			s.t.Errorf("%s was not sent, calls:\n%s", w, calls)
		}
	}
}

func TestPropertiesChangeInPlace(t *testing.T) {
	s := open(t, "remote-128")
	s.press("阶段")
	s.typed(0, ui.Key3)
	s.sent(`"edit":{"stage":"test"}`)
	s.has("阶段从「实现」变为「测试」")
	s.press("优先级")
	s.press("紧急")
	s.sent(`"edit":{"priority":"urgent"}`)
	s.press("标签")
	s.Type("性能")
	s.settle()
	s.typed(0, ui.KeyEnter)
	s.sent(`"edit":{"labels":["bug","登录","性能"]}`)
	s.typed(0, ui.KeyEscape)
	s.press("项目")
	s.press("无项目")
	s.sent(`"edit":{"project":{"id":""}}`)
	s.has("不再属于项目 Kong")
}

func TestCloseAndOpenAgain(t *testing.T) {
	s := open(t, "remote-128")
	s.press("状态")
	s.typed(0, ui.Key1)
	s.sent(`"close":{"as":"completed"}`)
	s.has("关闭为「已完成」", "T-128 · dev-remote 已关闭为「已完成」")
	s.press("撤销")
	s.sent(`"reopen"`)
	s.press("状态")
	s.press("重复…")
	s.Type("白屏")
	s.settle()
	s.hasNot("登录后白屏") // It repeats another one itself.
	s.typed(ui.Cmd, ui.KeyA)
	s.Type("下载页")
	s.settle()
	s.typed(0, ui.KeyEnter)
	s.sent(`"relation":"duplicate_of"`, `"close":{"as":"duplicate"}`)
}

func TestTitleAndDescription(t *testing.T) {
	s := open(t, "remote-128")
	s.press("标题")
	s.typed(ui.Cmd, ui.KeyA)
	s.Type("登录后不再闪退")
	s.typed(0, ui.KeyEnter)
	s.sent(`"edit":{"title":"登录后不再闪退"}`)
	s.has("标题改为「登录后不再闪退」")
	s.press("标题")
	s.Type("写错了")
	s.typed(0, ui.KeyEscape)
	s.sent()
	if got := s.app.view("remote-128").Title; got != "登录后不再闪退" {
		t.Errorf("Escape kept %q", got)
	}

	at, _ := s.Find(s.app.view("remote-128").Description)
	s.ClickAt(ui.Point{X: at.X + 20, Y: at.Y + 10})
	s.settle()
	s.typed(ui.Cmd, ui.KeyA)
	s.Type("新的说明")
	s.typed(0, ui.KeyEscape) // A key throws nothing away that was typed.
	s.typed(ui.Cmd, ui.KeyEnter)
	s.sent(`"edit":{"description":"新的说明"}`)
	s.has("新的说明", "修改了说明")
}

func TestProposal(t *testing.T) {
	a := sampleTasks()
	text, title := "Agent 写的说明", "Agent 起的标题"
	a.rec("remote-132", 0, bySession("s-fast", devRemote, "发布脚本提速", "claude"), agentproto.IssueRecord{
		Kind: agentproto.IssueRecordProposal, Proposal: &agentproto.IssueProposal{Action: agentproto.ProposalMake, Title: &title, Description: &text, Why: "说明是空的"},
	})
	s := showPage(t, a, 1208, 900)
	s.ctl.openTask("remote-132")
	s.settle()
	s.has("发布脚本提速 建议这样改", text, title, "说明是空的")
	s.press("改一下再用")
	s.Type("，我改过")
	s.typed(ui.Cmd, ui.KeyEnter)
	s.sent(`"action":"accept"`)
	is := a.view("remote-132")
	if is.Title != title || is.Description != text+"，我改过" || len(is.Proposals) != 0 {
		t.Errorf("after accepting: %q %q %v", is.Title, is.Description, is.Proposals)
	}
	s.hasNot("建议这样改")
}

func TestComments(t *testing.T) {
	s := open(t, "remote-132")
	s.press("写评论…")
	s.Type("先做最小的一版")
	s.settle()
	s.typed(ui.Cmd, ui.KeyEnter)
	s.sent(`"comment":{"text":"先做最小的一版"}`)
	s.has("先做最小的一版", "写评论…")
	if err := s.RightClick("先做最小的一版"); err != nil {
		t.Fatal(err)
	}
	s.settle()
	s.press("标为决定")
	s.sent(`"decision":true`)
	s.has("决定")
	_ = s.RightClick("先做最小的一版")
	s.settle()
	s.press("修改")
	s.Type("，再加选项")
	s.typed(ui.Cmd, ui.KeyEnter)
	s.has("先做最小的一版，再加选项", "改过")
	_ = s.RightClick("先做最小的一版，再加选项")
	s.settle()
	s.press("删除")
	s.sent(`"removed":true`)
	s.hasNot("先做最小的一版")

	// A comment its home refuses goes back to the box.
	s.app.refuse = errors.New("no room")
	s.press("写评论…")
	s.Type("会被拒绝")
	s.typed(ui.Cmd, ui.KeyEnter)
	if s.ctl.page("page", "remote-132").comment != "会被拒绝" || len(s.app.toasts) != 1 {
		t.Errorf("the refused comment is lost: %q", s.app.toasts)
	}
}

func TestLinkSomething(t *testing.T) {
	s := open(t, "remote-132")
	s.app.found["#77"] = request(77, "Export as Markdown", agentproto.SeenOpen, agentproto.SeenPassed)
	s.app.offers = []agentproto.ResourceLink{{
		Resource: agentproto.Resource{Kind: agentproto.ResourceCommit, ID: "ffee00112233", Repo: kongProject.Repo}, ResourceSeen: agentproto.ResourceSeen{Title: "feat: export", SeenAtMs: ago(time.Hour)},
	}}
	s.press("添加链接")
	s.Type("#77")
	s.settle()
	s.Advance(linkPause)
	s.ctl.now = func() time.Time { return testNow.Add(linkPause) }
	s.settle()
	s.has("#77 Export as Markdown", "GitHub PR · acme/kong · 待合并", "它和任务的关系")
	s.press("关系")
	s.press("为它产生")
	s.press("关联")
	s.sent(`resolve {"text":"#77"`, `"relation":"produced"`)
	s.has("关联了 PR #77")

	s.press("添加链接")
	s.press("提交")
	s.has("ffee001 feat: export")
	s.press("ffee001 feat: export")
	s.typed(0, ui.KeyEnter)
	s.sent(`"id":"ffee00112233"`, `"relation":"related"`)

	s.press("添加链接")
	s.press("另一个任务")
	s.Type("下载页")
	s.settle()
	s.press("官网下载页改版")
	s.press("关系")
	s.press("挡住这个任务")
	s.press("关联")
	s.sent(`"relation":"blocked_by"`)
	s.has("被挡住")
	_ = s.RightClick("ffee001 feat: export")
	s.settle()
	s.press("取消关联")
	s.sent(`"unlink":{"link_id"`)
}

func TestChatsOfATask(t *testing.T) {
	s := open(t, "remote-128")
	s.press("iPhone 上回归测试登录流程")
	s.press("添加会话")
	s.typed(0, ui.KeyEnter) // The first entry has the keys at once.
	s.press("添加会话")
	s.Type("搜索")
	s.settle()
	s.typed(0, ui.KeyEnter)
	s.sent(`bind {"session_id":"s-find","issue":{"device":"hostid:remote","id":"remote-128"`)
	if got := strings.Join(s.app.opened, ", "); got != "chat s-phone, new chat for remote-128" {
		t.Errorf("opened %s", got)
	}
}

// TestNewChatFromTheMenuOfATask: the dots at the top start a chat for the task,
// as long as its home is in reach.
func TestNewChatFromTheMenuOfATask(t *testing.T) {
	s := open(t, "remote-128")
	s.press(tx.IssuesMore())
	s.press(tx.IssueStartChat())
	if got := strings.Join(s.app.opened, ", "); got != "new chat for remote-128" || s.app.first != "" {
		t.Errorf("opened %s with %q", got, s.app.first)
	}
	a := sampleTasks()
	s = showPage(t, a, 1208, 1400)
	a.away[devRemote] = true
	s.ctl.openTask("remote-128")
	s.settle()
	s.press(tx.IssuesMore())
	s.has(tx.IssueCopyName())
	s.hasNot(tx.IssueStartChat())
}

func TestListByKeys(t *testing.T) {
	s := showPage(t, sampleTasks(), 1208, 820)
	s.app.takeCalls()
	s.typed(0, ui.KeyJ)
	s.typed(0, ui.KeyDown)
	s.typed(0, ui.KeyX)
	s.has("已选 1 个")
	s.typed(ui.Shift, ui.KeyDown)
	s.has("已选 2 个")
	s.typed(0, ui.KeyS)
	s.typed(0, ui.Key4)
	s.sent(`"id":"remote-126"`, `"id":"magic-12"`, `"stage":"deploy"`)
	s.typed(0, ui.KeyEscape)
	s.hasNot("已选")
	s.typed(0, ui.KeyEnter)
	s.has("Windows 安装包体积检查", "3 / 9")
	s.typed(0, ui.KeyJ)
	s.has("4 / 9")
	s.typed(0, ui.KeyEscape)
	s.has("新建任务")
	s.typed(0, ui.KeyC)
	s.Type("键盘新建的任务")
	s.settle()
	s.typed(ui.Cmd, ui.KeyEnter)
	s.sent(`create {`, `"title":"键盘新建的任务"`)
	s.has("键盘新建的任务", "已创建 T-133 · dev-remote")
}

func TestDeleteOffersUndo(t *testing.T) {
	s := showPage(t, sampleTasks(), 1208, 820)
	_ = s.RightClick("支持把会话导出为 Markdown")
	s.settle()
	s.press("删除")
	s.hasNot("支持把会话导出为 Markdown")
	s.has("已删除 T-132 · dev-remote，30 天内可以在「已关闭」里恢复")
	s.press("撤销")
	s.has("支持把会话导出为 Markdown")
}

func TestFilter(t *testing.T) {
	s := showPage(t, sampleTasks(), 1208, 820)
	s.press("筛选")
	s.Type("website")
	s.settle()
	s.typed(0, ui.KeyEnter)
	s.typed(0, ui.KeyEscape)
	s.has("官网下载页改版", "官网放上新版截图")
	s.hasNot("手机端登录后闪退")
	s.press("去掉这个筛选")
	s.has("手机端登录后闪退")
}

func TestDragOnTheBoard(t *testing.T) {
	s := showPage(t, sampleTasks(), 1208, 820)
	s.press("看板")
	from, _ := s.Find("更新后第一次启动变慢")
	to, _ := s.Find("部署")
	s.Press(ui.Point{X: from.X + 10, Y: from.Y + 5}, 0)
	for i := range 6 {
		s.MoveTo(ui.Point{X: from.X + (to.X-from.X)*float32(i+1)/6, Y: from.Y + 40})
		s.Frame()
	}
	s.Release(ui.Point{X: to.X, Y: from.Y + 40})
	s.settle()
	s.sent(`"id":"dev-9"`, `"stage":"deploy"`)
}

func TestMoveToAnotherDevice(t *testing.T) {
	s := open(t, "remote-132")
	s.press("设备")
	s.press("移到 dev")
	s.sent(`move {`, `"to":"hostid:dev"`)
}

// TestWebPage: what is on a code host opens there, whichever host it is.
func TestWebPage(t *testing.T) {
	for _, tc := range []struct {
		want string
		r    agentproto.Resource
	}{
		{"https://github.com/acme/kong/pull/412", agentproto.Resource{Kind: agentproto.ResourceRequest, ID: "https://github.com/acme/kong/pull/412"}},
		{"https://github.com/acme/kong/commit/abc", agentproto.Resource{Kind: agentproto.ResourceCommit, ID: "abc", Repo: "https://github.com/acme/kong"}},
		{"https://gitlab.com/acme/app/-/commit/abc", agentproto.Resource{Kind: agentproto.ResourceCommit, ID: "abc", Repo: "https://gitlab.com/acme/app"}},
		{"https://github.com/acme/kong/tree/fix/crash", agentproto.Resource{Kind: agentproto.ResourceBranch, ID: "fix/crash", Repo: "https://github.com/acme/kong"}},
		{"https://github.com/acme/kong/blob/abc/a%20b/main.go#L10-L20", agentproto.Resource{Kind: agentproto.ResourceCode, ID: "abc:a b/main.go#L10-L20", Repo: "https://github.com/acme/kong"}},
		{"", agentproto.Resource{Kind: agentproto.ResourceCommit, ID: "abc", Repo: "/Users/me/kong"}},
		{"", agentproto.Resource{Kind: agentproto.ResourceFile, Device: devMac, ID: "/tmp/a.txt"}},
	} {
		if got := webPage(agentproto.ResourceLink{Resource: tc.r}); got != tc.want {
			t.Errorf("%s %s opens %q, want %q", tc.r.Kind, tc.r.ID, got, tc.want)
		}
	}
}

// TestProjectStages gives a project a list of its own, and goes back to the
// usual one.
func TestProjectStages(t *testing.T) {
	s := open(t, "remote-128")
	edit := func() {
		s.press("阶段")
		s.press("编辑阶段…")
		s.has("Kong 的阶段")
	}
	edit()
	st := &s.ctl.stages
	st.rows[1].text = "建模"
	s.press("上移")
	s.press("添加阶段")
	s.Type("验收")
	s.settle()
	s.press("保存")
	s.hasNot("Kong 的阶段")
	if got := s.app.stages["p-kong"]; !slices.Equal(got, []string{"建模", "plan", "test", "deploy", "验收"}) {
		t.Errorf("the stages are %q", got)
	}
	// The task keeps the stage that is not in the list any more.
	s.press("阶段")
	s.has("建模", "验收", "实现")
	s.typed(0, ui.KeyEscape)

	edit()
	s.app.refuse = errors.New("two stages are called 验收")
	s.press("保存")
	s.has("Kong 的阶段", "two stages are called 验收")
	s.app.refuse = nil
	s.press("恢复默认")
	s.press("保存")
	if got := s.app.stages["p-kong"]; !slices.Equal(got, agentproto.DefaultIssueStages) {
		t.Errorf("the stages are %q", got)
	}
}

// TestNewTaskAsksForItsTitle: with nothing written, both buttons of the new task
// ask for its title where it goes, instead of doing nothing.
func TestNewTaskAsksForItsTitle(t *testing.T) {
	s := showPage(t, sampleTasks(), 1208, 900)
	s.ctl.newTask(agentproto.IssueOpen{})
	s.settle()
	s.app.takeCalls()
	asks := func(want bool) {
		t.Helper()
		if s.ctl.make.title.missing != want {
			t.Errorf("the title asks for one: %v", !want)
		}
	}
	quiet := func() {
		t.Helper()
		if calls := s.app.takeCalls(); len(calls) != 0 {
			t.Errorf("without a title it sent %q", calls)
		}
	}
	asks(false)
	s.shot("new-task-empty")
	s.press("开会话聊清楚")
	quiet()
	asks(true)
	s.shot("new-task-title-first")
	s.Type("登录页")
	s.settle()
	asks(false)

	s.ctl.make.Title = ""
	s.typed(ui.Cmd, ui.KeyEnter)
	quiet()
	asks(true)
	s.ctl.make.open = false
	s.settle()
	s.ctl.newTask(agentproto.IssueOpen{})
	s.settle()
	asks(false)
}

// TestWorkANewTaskOutInAChat: the task is made and shows, and a new chat for it
// begins with what the user wrote.
func TestWorkANewTaskOutInAChat(t *testing.T) {
	s := showPage(t, sampleTasks(), 1208, 900)
	talk := func(o agentproto.IssueOpen, sent, first string) {
		t.Helper()
		s.ctl.show("")
		s.ctl.newTask(o)
		s.settle()
		s.press("开会话聊清楚")
		s.sent("create {", sent)
		id := s.ctl.Shown()
		if id == "" || s.ctl.make.open || s.ctl.make.Title != "" || s.ctl.make.Description != "" {
			t.Errorf("the task %q shows, the dialog is open: %v", id, s.ctl.make.open)
		}
		if got := s.app.opened[len(s.app.opened)-1]; got != "new chat for "+id {
			t.Errorf("then it did %q", got)
		}
		if want := first + "\n\n" + tx.IssueTalkFirst(); s.app.first != want {
			t.Errorf("the first message is %q", s.app.first)
		}
	}
	talk(agentproto.IssueOpen{Title: "登录页加上记住我", Description: "- [ ] 保存多久"}, `"title":"登录页加上记住我"`, "登录页加上记住我\n\n- [ ] 保存多久")
	// Words in the description are enough: their first line is the title at first.
	talk(agentproto.IssueOpen{Description: "导出聊天\n要带图片"}, `"title":"导出聊天"`, "导出聊天\n要带图片")

	// It starts in the project new chats go to, unless it is made in the group of
	// those without one.
	s.app.newIn = kongProject
	s.ctl.newTask(agentproto.IssueOpen{Title: "x"})
	if got := s.ctl.make.Project; got == nil || got.ID != kongProject.ID {
		t.Errorf("the new task starts in %+v", got)
	}
	s.ctl.newTask(agentproto.IssueOpen{Title: "x", Project: &agentproto.IssueProject{}})
	if got := s.ctl.make.Project; got != nil {
		t.Errorf("made among those without a project, it starts in %+v", got)
	}

	// A task that a chat waits for has one already.
	s.ctl.writeDown(agentproto.IssueOpen{Title: "x"}, "", "s-fix", "")
	s.settle()
	s.hasNot("开会话聊清楚")
}

// TestAgentWritesTheTaskDown: what an agent writes again and again while the
// user talks with it is one line, and the text from before can be put back.
func TestAgentWritesTheTaskDown(t *testing.T) {
	a := sampleTasks()
	by := bySession("s-fix", devRemote, "手机登录闪退排查", "claude")
	before := a.view("remote-128").Description
	edit := func(ago time.Duration, by agentproto.IssueAuthor, ed agentproto.IssueEdit) {
		a.rec("remote-128", ago, by, agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &ed})
	}
	text := func(s string) *string { return &s }
	edit(8*time.Minute, by, agentproto.IssueEdit{Title: text("登录后闪退"), Description: text("第一版")})
	edit(5*time.Minute, by, agentproto.IssueEdit{Description: text("第二版")})
	edit(2*time.Minute, by, agentproto.IssueEdit{Title: text("登录后不再闪退"), Description: text("第三版")})
	s := showPage(t, a, 1208, 1400)
	s.ctl.openTask("remote-128")
	s.settle()
	lines := 0
	for _, text := range s.Texts() {
		if text == "修改了说明" {
			lines++
		}
	}
	if lines != 1 {
		t.Errorf("three changes of the description are %d lines", lines)
	}
	s.has("标题改为「登录后不再闪退」")
	s.hasNot("标题改为「登录后闪退」")
	s.shot("task-written-by-agent")
	is := a.view("remote-128")
	var line happened
	for _, h := range timeline(&is) {
		if h.Field == agentproto.IssueFieldDescription && h.By.IsAgent() {
			line = h
		}
	}
	if line.Was != before {
		t.Fatalf("the line goes back to %q", line.Was)
	}
	s.app.takeCalls()
	backs := func() (n int) {
		for _, node := range s.AccessAll() {
			if node.Name == "恢复" && node.Role == ui.RoleButton {
				n++
			}
		}
		return n
	}
	if backs() != 2 {
		t.Fatalf("%d texts can be put back", backs())
	}
	s.press("恢复")
	s.press("恢复")
	if is := a.view("remote-128"); is.Description != before || is.Title != "手机端登录后闪退" || backs() != 0 {
		t.Errorf("after putting back: %q, %q, %d more", is.Title, is.Description, backs())
	}
}

// TestTheUserHasTheirPicture has it on their comments and in front of their
// own words, and never on what an agent wrote.
func TestTheUserHasTheirPicture(t *testing.T) {
	a := sampleTasks()
	red := image.NewRGBA(image.Rect(0, 0, 32, 32))
	draw.Draw(red, red.Bounds(), image.NewUniform(color.RGBA{R: 250, A: 255}), image.Point{}, draw.Src)
	var data bytes.Buffer
	if err := png.Encode(&data, red); err != nil {
		t.Fatal(err)
	}
	a.me = kit.UserPicture{BotAvatarImage: agentproto.BotAvatarImage{Hash: "red", Data: data.Bytes()}}
	mine, theirs := "先这样", "改好了"
	a.rec("remote-132", time.Hour, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &mine}})
	a.rec("remote-132", time.Minute, worker, agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{
		Text: &theirs, Said: &agentproto.IssueQuote{Device: devRemote, SessionID: "s-fix", Text: "改一下"},
	}})
	s := showPage(t, a, 1208, 1000)
	s.ctl.openTask("remote-132")
	s.settle()
	beside := func(text string) bool {
		t.Helper()
		at, ok := s.Find(text)
		if !ok {
			t.Fatalf("%q does not show, texts=%q", text, s.Texts())
		}
		img := s.Image()
		for y := int(at.Y); y < int(at.Y+at.H); y++ {
			for x := int(at.X) - 24; x < int(at.X)+34; x++ {
				if r, g, _, _ := img.At(x, y).RGBA(); r>>8 == 250 && g>>8 == 0 {
					return true
				}
			}
		}
		return false
	}
	if !beside("你") || !beside("你说过") {
		t.Error("the user's picture is missing")
	}
	if beside("改好了") {
		t.Error("an agent's words have the user's picture")
	}
}
