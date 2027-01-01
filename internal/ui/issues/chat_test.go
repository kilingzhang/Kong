package issues

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// showChat draws what a chat shows of its tasks: the chip in its header, the
// part of its details, and the tab of Link automatically. sess is "" for a new
// chat.
func showChat(t *testing.T, a *fakeApp, sess string, paneW float32) *screen {
	t.Helper()
	ctl := newController(a)
	return drawn(t, a, ctl, 1000, 860, func(base Args) {
		p := base.Palette
		args := func(w, h float32) ChatArgs {
			base.W, base.H = live.Just(w), live.Just(h)
			return ChatArgs{Args: base, Place: "pane", Block: "blk", Now: func() Chat {
				at := Chat{Draft: a.draft, Project: &agentproto.IssueProject{Device: devRemote, ID: "p-kong", Name: "Kong"}}
				if sess != "" {
					at.Session, _ = a.Chat("", sess)
				}
				return at
			}}
		}
		ui.Row().Style(wide, style.Height(style.Fill), style.Align(style.Stretch)).Children(func() {
			ui.Column().Style(style.Width(580)).Children(func() {
				ui.Row().Style(wide, style.Height(44), style.Padding(0, 14), style.Gap(8), middle).Children(func() {
					title := live.Of(func() string { return args(0, 0).Now().Session.Title })
					ui.Text(title).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
					ctl.RenderChip(args(paneW, 22))
				})
				ui.Column().Style(style.Width(280), style.Margin(300, 0, 0, 14), style.Padding(6), style.Radius(14), style.Background(p.SurfaceRaised), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
					ctl.RenderChatTasks(args(268, 0))
				})
			})
			ui.Column().Style(style.Width(420)).Children(func() {
				if sess != "" {
					ctl.RenderAutomatic(args(420, 860))
				}
			})
			ctl.RenderDialogs(base)
		})
	})
}

// worked is the sample chat that works on a task now, and worked on one before.
func worked() *fakeApp {
	a := sampleTasks()
	font := a.ref("remote-129")
	chat := agentproto.Resource{Kind: agentproto.ResourceSession, Device: devRemote, ID: "s-fix"}
	a.rec("remote-128", 40*time.Minute, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: &chat, Spans: []agentproto.IssueSpan{{FromMs: ago(30 * time.Minute)}}}})
	a.link("remote-129", 30*time.Minute, you, agentproto.ResourceLink{Resource: chat, Relation: agentproto.RelationWorksOn, Spans: []agentproto.IssueSpan{{FromMs: ago(30 * time.Minute)}}})
	a.bind("s-fix", &font)
	a.store = agentchat.NewIssuesController(&fakeStoreHost{a})
	a.load()
	return a
}

func proposed() *fakeApp {
	a := sampleTasks()
	turn := func(before time.Duration, text string) agentproto.IssueTurnMark {
		return agentproto.IssueTurnMark{AtMs: ago(before), Text: text}
	}
	commit := func(hash, title string, before ...time.Duration) agentproto.IssueChatCommit {
		out := agentproto.IssueChatCommit{Link: agentproto.ResourceLink{
			Resource: agentproto.Resource{Kind: agentproto.ResourceCommit, ID: hash + "d4e5f60718293a4b5c6d7e8f901234567", Repo: kongProject.Repo}, Relation: agentproto.RelationProduced,
			ResourceSeen: agentproto.ResourceSeen{Title: title},
		}}
		for _, b := range before {
			out.Changed = append(out.Changed, ago(b))
		}
		return out
	}
	helper := a.chat(devRemote, "s-helper", "并发刷新的测试", "main", agentproto.EngineCodex, "p-kong", 50*time.Minute, nil)
	helper.SeenAtMs = ago(50 * time.Minute)
	a.analysis = agentproto.IssueAnalysis{
		SessionID: "s-fix", Files: 4,
		Turns: []agentproto.IssueTurnMark{
			turn(60*time.Minute, "手机上登录后偶尔会闪退，日志里是刷新登录凭证时出的错，帮我修一下。"), turn(40*time.Minute, "测试跑一下，没问题就提交。"), turn(20*time.Minute, "顺手把设置页字体选择器的错位也修一下。"),
		},
		Commits: []agentproto.IssueChatCommit{commit("a1b2c3d", "fix(auth): one refresh at a time", 55*time.Minute), commit("9f8e7d6", "fix(settings): font picker offset", 15*time.Minute)},
		Started: []agentproto.ResourceLink{helper},
		Stretches: []agentproto.IssueStretch{
			{From: 1, To: 2, Name: "修复刷新登录凭证时的竞态", Issue: a.ref("remote-128"), Relation: agentproto.RelationWorksOn, Sure: true,
				Why: "对话在修登录后的闪退；改的 auth/refresh.go，T-128 的另一个会话也改过。"},
			{From: 3, To: 3, Name: "修了设置页字体选择器的错位", Issue: a.ref("remote-129"), Relation: agentproto.RelationWorksOn,
				Why: "改的 settings/font_picker.go 和任务标题对得上。"},
		},
	}
	return a
}

func TestChatLook(t *testing.T) {
	t.Run("chip", func(t *testing.T) { showChat(t, worked(), "s-fix", 700).shot("chat-tasks") })
	t.Run("pick", func(t *testing.T) {
		s := showChat(t, sampleTasks(), "s-fix", 700)
		s.press("未关联任务")
		s.shot("chat-pick")
	})
	t.Run("found", func(t *testing.T) {
		s := showChat(t, proposed(), "s-fix", 700)
		s.press("开始分析")
		s.shot("chat-automatic")
	})
	t.Run("start", func(t *testing.T) { showChat(t, proposed(), "s-fix", 700).shot("chat-automatic-start") })
}

func TestChipNamesTheTask(t *testing.T) {
	a := worked()
	s := showChat(t, a, "s-fix", 700)
	s.has("T-129 · dev-remote", "+1", "正在处理", "为止")
	s.press("T-129 · dev-remote")
	if len(a.opened) != 1 || a.opened[0] != "remote-129 beside s-fix" {
		t.Fatalf("the chip opens the task beside the chat, opened %q", a.opened)
	}
	// Narrow panes keep the chip, then leave out the number, then all of it.
	chips := func(w float32) (out []string) {
		for _, n := range showChat(t, worked(), "s-fix", w).AccessAll() {
			if n.Role == ui.RoleButton && n.Name == "T-129 · dev-remote" {
				out = append(out, n.Name)
			}
		}
		return out
	}
	if got := chips(330); len(got) != 0 {
		t.Fatalf("a narrow pane has no room for the chip, got %q", got)
	}
}

func TestChipMenu(t *testing.T) {
	a := worked()
	s := showChat(t, a, "s-fix", 700)
	s.RightClickAt(middleOf(s.button("T-129 · dev-remote")))
	s.settle()
	s.press("不再处理这个任务")
	s.sent(`unbind {"session_id":"s-fix"}`)
	s.has("未关联任务")
}

func TestPickATask(t *testing.T) {
	a := sampleTasks()
	s := showChat(t, a, "s-fix", 700)
	a.takeCalls()
	s.press("未关联任务")
	s.has("Kong 的任务", "手机端登录后闪退", "自动关联")
	s.hasNot("官网下载页改版")
	s.Type("字体")
	s.settle()
	s.has("新建任务“字体”")
	s.typed(0, ui.KeyEnter)
	s.sent(`bind {"session_id":"s-fix","issue":{"device":"hostid:remote","id":"remote-129"`)
	s.has("T-129 · dev-remote")
}

func TestNewTaskForAChat(t *testing.T) {
	a := sampleTasks()
	s := showChat(t, a, "s-phone", 700)
	s.press("未关联任务")
	s.Type("登录要有离线提示")
	s.settle()
	s.press("新建任务“登录要有离线提示”")
	// The computer of the chat is the first choice.
	s.has("新建任务", "dev")
	s.press("创建任务")
	s.sent(`create {"change":`, `"title":"登录要有离线提示"`, `bind {"session_id":"s-phone"`)
	if a.at["dev-100"] != devMac {
		t.Fatalf("the task is kept on the chat's computer, have %v", a.at)
	}
}

func TestDraftTask(t *testing.T) {
	a := sampleTasks()
	s := showChat(t, a, "", 700)
	s.press("未关联任务")
	s.hasNot("自动关联")
	s.press("手机端登录后闪退")
	if a.draft == nil || a.draft.ID != "remote-128" {
		t.Fatalf("the new chat takes the task, got %v", a.draft)
	}
	s.settle()
	s.press("T-128 · dev-remote")
	s.press("未关联任务")
	if a.draft != nil {
		t.Fatalf("the new chat has no task again, got %v", a.draft)
	}
}

func TestLinkAutomatically(t *testing.T) {
	a := proposed()
	s := showChat(t, a, "s-fix", 700)
	s.has("开始分析")
	if calls := a.takeCalls(); len(calls) > 0 {
		t.Fatalf("nothing is read before the user asks, calls %q", calls)
	}
	s.press("开始分析")
	s.sent(`analyze {"session_id":"s-fix"}`)
	s.has("看了这个会话的 3 轮对话、4 个改过的文件和 2 个提交", "第 1–2 轮", "第 3 轮", "把握高", "把握中", "a1b2c3d fix(auth): one refresh at a time", "并发刷新的测试")

	// The second turn goes to the font picker as well: both cards cannot have it.
	s.press("第 3 轮")
	s.press("从第 3 轮开始")
	s.press("2  测试跑一下，没问题就提交。")
	s.has("第 2 轮已经算在另一条建议的任务里了")
	s.press("第 1–2 轮")
	s.press("到第 2 轮为止")
	s.press("1  手机上登录后偶尔会闪退，日志里是刷新登录凭证时出的错，帮我修一下。")
	s.hasNot("已经算在另一条建议")

	s.toggle("a1b2c3d fix(auth): one refresh at a time")
	s.press("同意并关联")
	s.sent(`accept {"session_id":"s-fix"`, `"from":1,"to":1`, `"from":2,"to":3`, `"later":2`, `"except":["a1b2c3dd4e5f60718293a4b5c6d7e8f901234567"]`, `"chats":[{"kind":"session"`)
	s.has("已关联", "全部撤销")
	s.press("全部撤销")
	s.sent(`undo {"session_id":"s-fix"`)
	s.has("第 2–3 轮")
}

func TestLinkAutomaticallyToANewTask(t *testing.T) {
	a := proposed()
	a.analysis.Stretches = nil
	s := showChat(t, a, "s-fix", 700)
	s.press("开始分析")
	s.has("没有找到和这个会话有关的任务")
	s.hasNot("同意并关联")
	s.press("再加一条关联")
	s.has("第 1–3 轮")
	s.Type("登录要稳")
	s.settle()
	s.press("新建任务“登录要稳”")
	s.press("新任务放在")
	s.press("win-pc")
	s.shot("chat-automatic-new")
	s.press("同意并关联")
	s.sent(`"title":"登录要稳"`, `"home":"hostid:magic"`, `"later":1`)
	s.has("T-140 · win-pc")
	s.press("关闭")
	if last := a.opened[len(a.opened)-1]; last != "no automatic for s-fix" {
		t.Fatalf("closing puts the tab away, opened %q", a.opened)
	}
}

func TestLinkAutomaticallyFails(t *testing.T) {
	a := proposed()
	a.refuse = &kongproto.APIError{Code: kongproto.ErrCodeNotSupported, Message: "no model"}
	s := showChat(t, a, "s-fix", 700)
	s.press("开始分析")
	s.has("dev-remote 上还没有 Kong 可以使用的 AI 服务")
	s.shot("chat-automatic-model")
	s.press("去设置")
	if len(a.opened) != 1 || a.opened[0] != "providers of dev-remote" {
		t.Fatalf("the way to the provider leads to that computer, opened %q", a.opened)
	}
	a.refuse = nil
	s.press("重试")
	s.has("关联建议")
	s.press("拒绝")
	s.has("开始分析")
}

func (s *screen) button(name string) ui.Rect {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Name == name && n.Role == ui.RoleButton {
			return n.Bounds
		}
	}
	s.t.Fatalf("no button %q", name)
	return ui.Rect{}
}

func (s *screen) toggle(name string) {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Name == name && n.Role == ui.RoleCheckBox {
			s.ClickAt(middleOf(n.Bounds))
			s.settle()
			return
		}
	}
	s.t.Fatalf("no check box %q", name)
}

func TestStepsOfAnAgent(t *testing.T) {
	a := worked()
	ctl := newController(a)
	login, font := agentproto.IssueURI(a.ref("remote-128")), agentproto.IssueURI(a.ref("remote-129"))
	acts := func(s Step) (open, undo func()) {
		sess, _ := a.Chat("", "s-fix")
		return ctl.StepActs(tx, sess, s)
	}
	open, undo := acts(Step{Address: font, Self: true, Before: login})
	if open == nil || undo == nil {
		t.Fatal("the step offers to open the task and to take the link back")
	}
	open()
	if len(a.opened) != 1 || a.opened[0] != "remote-129 beside s-fix" {
		t.Fatalf("opened %q", a.opened)
	}
	a.takeCalls()
	undo()
	s := &screen{t: t, app: a}
	s.sent(`unbind {"session_id":"s-fix","undo":true}`, `bind {"session_id":"s-fix","issue":{"device":"hostid:remote","id":"remote-128"`)
	if _, undo = acts(Step{Address: font, Self: true, Before: login}); undo != nil {
		t.Fatal("what was taken back is not offered again")
	}

	// A link is taken away by its ID, and a new task goes as long as no other
	// chat has it.
	link := a.view("remote-128").Links[len(a.view("remote-128").Links)-1].LinkID
	if _, undo = acts(Step{Address: login, Link: link}); undo == nil {
		t.Fatal("a link can be taken back")
	}
	undo()
	s.sent(`"unlink":{"link_id":"` + link + `","undo":true}`)
	if _, undo = acts(Step{Address: login, Made: true}); undo != nil {
		t.Fatal("a task that other chats work on is not deleted from here")
	}
	if _, undo = acts(Step{Address: agentproto.IssueURI(a.ref("remote-132")), Made: true}); undo == nil {
		t.Fatal("a new task can be taken back")
	}
	undo()
	s.sent(`"id":"remote-132"`, `"delete":{}`)
	if open, _ = acts(Step{Address: agentproto.IssueURI(a.ref("remote-132"))}); open != nil {
		t.Fatal("a deleted task is not offered any more")
	}
}

// TestChangedFilesWithoutATask: a chat that changed files and has no task says so
// at its chip, and comes first where a task takes up a chat.
func TestChangedFilesWithoutATask(t *testing.T) {
	a := sampleTasks()
	a.chat(devRemote, "s-loose", "整理日志格式", "main", agentproto.EngineCodex, "p-kong", 30*time.Hour, func(s *agentproto.Session) { s.ChangedFiles = true })
	a.chat(devRemote, "s-talk", "只是聊聊", "main", agentproto.EngineCodex, "p-kong", 31*time.Hour, nil)
	hint := func(sess string) string {
		s := showChat(t, a, sess, 700)
		s.shot("chip-" + sess)
		for _, n := range s.AccessAll() {
			if n.Role == ui.RolePopUpButton && n.Name == "未关联任务" {
				return n.Description
			}
		}
		return ""
	}
	if got := hint("s-loose"); got != tx.IssueLooseHint() {
		t.Errorf("the chip of a chat with changes says %q", got)
	}
	if got := hint("s-talk"); got != tx.IssueNoneHint() {
		t.Errorf("the chip of a chat without says %q", got)
	}

	s := showPage(t, a, 1208, 1400)
	s.ctl.openTask("remote-128")
	s.settle()
	s.press("添加会话")
	s.shot("task-chat-loose")
	s.has(tx.IssueLooseChats(), "整理日志格式", tx.IssueRecentChats())
	if texts := s.Texts(); slices.Index(texts, "整理日志格式") > slices.Index(texts, tx.IssueRecentChats()) {
		t.Errorf("the chat with changes comes after the recent ones: %q", texts)
	}
	s.press("整理日志格式")
	s.sent(`bind {"session_id":"s-loose"`)
}

// TestTasksAWordCanMean: a number finds that task first, also a closed one, a
// word the open tasks whose title holds it, and no word every open task. Those
// of the chat's project come first.
func TestTasksAWordCanMean(t *testing.T) {
	a := sampleTasks()
	ctl := newController(a)
	names := func(word string) (out []string) {
		for _, o := range ctl.Called(tx, word, nil, 4) {
			out = append(out, o.Name)
		}
		return out
	}
	for word, want := range map[string][]string{
		"T-128": {"T-128 · dev-remote"}, "128": {"T-128 · dev-remote"}, "登录": {"T-128 · dev-remote"},
		"dev-remote": nil, "闪退": {"T-128 · dev-remote"},
	} {
		if got := names(word); !slices.Equal(got, want) {
			t.Errorf("%q can mean %q, want %q", word, got, want)
		}
	}
	twelve := ctl.Called(tx, "12", nil, 4)
	if len(twelve) < 2 || twelve[0].Name != "T-12 · win-pc" || !twelve[0].ByNumber {
		t.Errorf("12 can mean %+v", twelve)
	}
	all := ctl.tasks(tx)
	open := slices.DeleteFunc(slices.Clone(all), func(t *task) bool { return t.act == actGone || t.over() })
	for _, none := range []string{"", "t-"} {
		if got := ctl.Called(tx, none, nil, 100); len(got) != len(open) || got[0].ID != open[0].ID {
			t.Errorf("%q can mean %+v, want the %d open tasks", none, got, len(open))
		}
	}
	at := slices.IndexFunc(open, func(t *task) bool { return t.Project != nil && !t.Project.SameAs(open[0].Project) })
	if at < 0 {
		t.Fatal("the samples have one project")
	}
	if got := ctl.Called(tx, "", open[at].Project, 100); len(got) != len(open) || got[0].ID != open[at].ID {
		t.Errorf("in the project of %q the first is %+v", open[at].Title, got[0])
	}
}

// TestTheTaskATextNames: only a whole name that one task has is that task.
func TestTheTaskATextNames(t *testing.T) {
	a := sampleTasks()
	ctl := newController(a)
	for text, want := range map[string]string{
		"T-128 · dev-remote": "remote-128", "t-128·DEV-remote": "remote-128", "T-12 · win-pc": "magic-12",
		"T-128": "", "T-128 · win-pc": "", "T-128 · dev": "", "see T-128 · dev-remote": "", "": "",
	} {
		ref, ok := ctl.Named(text)
		if ref.ID != want || ok != (want != "") {
			t.Errorf("%q names %q, want %q", text, ref.ID, want)
			continue
		}
		if ok {
			if o, known := ctl.Known(tx, ref.ID); !known || !strings.EqualFold(strings.ReplaceAll(o.Name, " ", ""), strings.ReplaceAll(text, " ", "")) || o.Title == "" {
				t.Errorf("%q is known as %+v", text, o)
			}
		}
	}
	if o, ok := ctl.Known(tx, "nobody"); ok {
		t.Errorf("an unknown task is %+v", o)
	}
}
