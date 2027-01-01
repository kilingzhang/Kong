package approvals

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

var goTest = agentproto.PendingRequest{
	ID: "cmd", Kind: agentproto.PendingRequestCommandExecution, SessionID: "sess", Reason: "The tests need the network.", Command: "go test ./...", Cwd: "/work/shop",
}

func question(id, text string, options ...string) agentproto.PendingQuestion {
	q := agentproto.PendingQuestion{ID: id, Question: text}
	for _, o := range options {
		q.Options = append(q.Options, agentproto.PendingQuestionOption{Label: o})
	}
	return q
}

func asks(id string, questions ...agentproto.PendingQuestion) agentproto.PendingRequest {
	return agentproto.PendingRequest{ID: id, Kind: agentproto.PendingRequestUserInput, SessionID: "sess", Questions: questions}
}

// TestRequestKeys answers a request with the keyboard, which writes in the
// message box once that holds text.
func TestRequestKeys(t *testing.T) {
	pn := newPane(t, options{}, goTest)
	pn.shows("go test ./...", "The tests need the network.", "Message box")
	pn.Key(0, ui.KeyEnter)
	if d := pn.last(); d.Action != "accept" || d.HandlerAttribution != "user" {
		t.Fatalf("Return answers %+v", d)
	}
	// Escape stops the agent, but for in the card.
	pn.Key(0, ui.KeyEscape)
	if len(pn.responded) != 0 {
		t.Fatalf("Escape answers from outside the card: %+v", pn.responded)
	}
	pn.click(RequestTitle(pn.tx, goTest))
	pn.Key(0, ui.KeyEscape)
	if d := pn.last(); d.Action != "decline" {
		t.Fatalf("Escape answers %+v", d)
	}
	pn.writing = true
	pn.Frame()
	pn.Key(0, ui.KeyEnter)
	pn.Key(0, ui.KeyEscape)
	if len(pn.responded) != 0 {
		t.Fatalf("the keyboard answers beside a message: %+v", pn.responded)
	}
	pn.writing, pn.flying = false, "cmd"
	pn.Frame()
	pn.Key(0, ui.KeyEnter)
	if len(pn.responded) != 0 {
		t.Fatalf("a request is answered twice: %+v", pn.responded)
	}
}

// TestTheButtonShowsTheKeyThatPressesIt marks the button with the Command key
// while Return alone belongs to the message box.
func TestTheButtonShowsTheKeyThatPressesIt(t *testing.T) {
	pn := newPane(t, options{}, goTest)
	combo := ui.ShortcutText(ui.Cmd, ui.KeyEnter)
	pn.hides(combo)
	pn.typing = true
	pn.Frame()
	pn.shows(combo)
	pn.writing = true
	pn.Frame()
	pn.hides(combo)
}

// TestDeckOpensAndCloses has the message box make room for a request, and take
// it back with the card still readable. The next request begins anew.
func TestDeckOpensAndCloses(t *testing.T) {
	pn := newPane(t, options{moves: true})
	top := func() float32 {
		r, ok := pn.Find("Message box")
		if !ok {
			t.Fatalf("no message box in %v", pn.Texts())
		}
		return r.Y
	}
	closed := top()
	pn.reqs = []agentproto.PendingRequest{goTest}
	pn.Frame()
	pn.Advance(60 * time.Millisecond)
	half := top()
	pn.Settle()
	open := top()
	if !(closed < half && half < open) || open < closed+80 {
		t.Fatalf("the message box stands at %v, %v and %v", closed, half, open)
	}
	if pn.draft.active != "cmd" {
		t.Fatalf("active request = %q", pn.draft.active)
	}
	pn.draft.scope = true
	pn.reqs = nil
	pn.Frame()
	pn.Advance(60 * time.Millisecond)
	pn.shows("go test ./...")
	pn.Key(0, ui.KeyEnter)
	if len(pn.responded) != 0 {
		t.Fatalf("a closing card is answered: %+v", pn.responded)
	}
	pn.Settle()
	pn.hides("go test ./...")
	if top() != closed || pn.draft.active != "" || pn.draft.scope {
		t.Fatalf("message box at %v, draft %+v", top(), pn.draft)
	}
	if pn.FrameRequested() {
		t.Fatal("the closed deck goes on drawing")
	}
}

// TestWaveBeginsAtTheButton runs the wave of an approval once, from the button.
func TestWaveBeginsAtTheButton(t *testing.T) {
	pn := newPane(t, options{moves: true}, goTest)
	before := pn.Image()
	btn, ok := pn.AccessByRole(ui.RoleButton, pn.tx.AgentReqAllowOnce())
	if !ok {
		t.Fatalf("no button in %v", pn.Texts())
	}
	pn.click(pn.tx.AgentReqAllowOnce())
	if want := btn.Bounds.X + btn.Bounds.W/2 - 16; pn.deck.wave.x != want {
		t.Fatalf("the wave begins at %v, want %v", pn.deck.wave.x, want)
	}
	pn.Advance(100 * time.Millisecond)
	if slices.Equal(before.Pix, pn.Image().Pix) {
		t.Fatal("no wave shows")
	}
	pn.MoveTo(ui.Point{X: 5, Y: 5})
	pn.Settle()
	if pn.FrameRequested() {
		t.Fatal("the wave goes on")
	}
	if d := pn.last(); d.Action != "accept" {
		t.Fatalf("answer = %+v", d)
	}
}

// TestQuestionsByKeyboard goes through two questions with the digits, the
// arrows and Return.
func TestQuestionsByKeyboard(t *testing.T) {
	pn := newPane(t, options{moves: true}, asks("two", question("where", "Which server?", "Staging", "Production"), question("when", "When?", "Now", "Tonight")))
	pn.shows("Which server?", pn.tx.AgentReqQueueBadge(1, 2))
	pn.hides("When?")
	pn.Key(0, ui.KeyEnter)
	if len(pn.responded) != 0 || pn.draft.at != 0 {
		t.Fatal("Return goes on without an answer")
	}
	pn.Key(0, ui.Key2)
	pn.Frame()
	if got := pn.draft.answers["where"]; !slices.Equal(got, []string{"Production"}) || pn.draft.at != 0 {
		t.Fatalf("answers = %v at question %d", got, pn.draft.at)
	}
	// It turns to the next question by itself, once the pick was seen.
	pn.Advance(250 * time.Millisecond)
	pn.shows("When?")
	pn.Settle()
	pn.hides("Which server?")
	pn.Key(0, ui.KeyLeft)
	pn.Settle()
	pn.shows("Which server?")
	pn.Key(0, ui.KeyUp)
	pn.Frame()
	if got := pn.draft.answers["where"]; !slices.Equal(got, []string{"Staging"}) {
		t.Fatalf("answers = %v", got)
	}
	// Turning by hand first takes the place of turning by itself.
	pn.Key(0, ui.KeyRight)
	pn.Settle()
	if pn.draft.at != 1 {
		t.Fatalf("question %d", pn.draft.at)
	}
	pn.Key(0, ui.Key1)
	pn.Frame()
	pn.Key(0, ui.KeyEnter)
	d := pn.last()
	if d.Action != "accept" || !slices.Equal(d.Answers["where"], []string{"Staging"}) || !slices.Equal(d.Answers["when"], []string{"Now"}) {
		t.Fatalf("answer = %+v", d)
	}
	if len(pn.recorded) != 1 {
		t.Fatalf("recorded = %v", pn.recorded)
	}
}

// TestQuestionSeveralAnswers lets the user pick more than one answer, and write
// one beside them. Letters and arrows stay in the field.
func TestQuestionSeveralAnswers(t *testing.T) {
	pn := newPane(t, options{}, asks("one", question("where", "Which servers?", "Staging", "Production")))
	pn.click(pn.tx.AgentMultiSelect())
	pn.Key(0, ui.Key1)
	pn.Key(0, ui.Key2)
	pn.Frame()
	pn.Key(0, ui.Key3)
	pn.Frame()
	if !pn.Focused(pn.tx.AgentOtherAnswer()) {
		t.Fatal("the last digit does not go to the field")
	}
	pn.Type("Canary 1")
	pn.Key(0, ui.KeyLeft)
	pn.Frame()
	pn.Key(0, ui.KeyEnter)
	if d := pn.last(); !slices.Equal(d.Answers["where"], []string{"Staging", "Production", "Canary 1"}) {
		t.Fatalf("answer = %+v", d)
	}
}

// TestTypedAnswerSurvivesTranslation keeps the answer being written, and the
// field it is written in, as the translation of the question arrives.
func TestTypedAnswerSurvivesTranslation(t *testing.T) {
	req := asks("late", question("where", "Which server?", "Staging", "Production"))
	pn := newPane(t, options{locale: "zh-Hans"}, req)
	pn.translates, pn.mode = true, prefs.TranslationModeBilingual
	field, ok := pn.AccessByRole(ui.RoleTextField, pn.tx.AgentOtherAnswer())
	if !ok {
		t.Fatalf("no field in %v", pn.Texts())
	}
	pn.ClickAt(ui.Point{X: field.Bounds.X + 20, Y: field.Bounds.Y + field.Bounds.H/2})
	pn.Type("Cana")
	req.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{translationPluginID: {
		PluginID: translationPluginID, Kind: "request_translation", Status: "ready",
		Questions: []agentproto.QuestionTranslation{{ID: "where", Question: "哪台服务器？"}},
	}}
	pn.reqs = []agentproto.PendingRequest{req}
	pn.Settle()
	pn.shows("Which server?", "哪台服务器？")
	pn.Type("ry")
	pn.Key(0, ui.KeyEnter)
	if d := pn.last(); !slices.Equal(d.Answers["where"], []string{"Canary"}) {
		t.Fatalf("answer = %+v", d)
	}
}

// TestTypedAnswerUnlessChoicesOnly has a question take an answer in the user's
// own words, unless it says that it does not.
func TestTypedAnswerUnlessChoicesOnly(t *testing.T) {
	q := question("ok", "Only when I ask?", "Yes", "No")
	pn := newPane(t, options{}, asks("old", q))
	if _, ok := pn.AccessByRole(ui.RoleTextField, pn.tx.AgentOtherAnswer()); !ok {
		t.Fatalf("no field in %v", pn.Texts())
	}
	q.ChoicesOnly = true
	pn = newPane(t, options{}, asks("closed", q))
	if _, ok := pn.AccessByRole(ui.RoleTextField, pn.tx.AgentOtherAnswer()); ok {
		t.Fatal("a question with fixed answers has a field")
	}
}

// TestHelperBadge names the helper that asks without the markup of its title,
// and opens it.
func TestHelperBadge(t *testing.T) {
	req := goTest
	req.SubagentSessionID = "helper"
	req.SubagentTitle = `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	pn := newPane(t, options{locale: "zh-Hans"}, req)
	pn.shows("排查设备卡死")
	pn.hides("<session_reference>", "session_id")
	for _, source := range pn.sources {
		if slices.Contains([]string{req.SubagentTitle}, source) {
			t.Fatalf("Markdown gets %q", source)
		}
	}
	pn.click(cleanAgentLabel(subagentAttributionBadge(pn.tx, req.SubagentTitle)))
	if !slices.Equal(pn.opened, []string{"helper"}) {
		t.Fatalf("opened = %v", pn.opened)
	}
	picture(t, pn.Tester, "request-helper")
}

// TestFileChange lists the files a request changes, and opens one.
func TestFileChange(t *testing.T) {
	req := agentproto.PendingRequest{
		ID: "files", Kind: agentproto.PendingRequestFileChange, SessionID: "sess", GrantRoot: "/work/shop",
		Changes: []agentproto.FileChangeSummary{
			{Path: "/work/shop/cart.go", Kind: "update", Diff: "@@ -1,2 +1,2 @@\n package shop\n-var old = 1\n+var cart = 2\n", Additions: 1, Deletions: 1},
			{Path: "/work/shop/new.go", Kind: "add", Diff: "+package shop\n", Additions: 1},
		},
	}
	pn := newPane(t, options{}, req)
	pn.shows("cart.go", "new.go", "+1", "-1", "var old = 1", "var cart = 2", pn.tx.AgentToolDiffAdded())
	pn.click("cart.go")
	if len(pn.opened) != 1 || len(pn.blocked) != 0 {
		t.Fatalf("opened = %v, blocked = %v", pn.opened, pn.blocked)
	}
	picture(t, pn.Tester, "request-files")
	pn.click(pn.tx.AgentReqAllowOnce())
	if d := pn.last(); d.Action != "accept" {
		t.Fatalf("answer = %+v", d)
	}
}

// TestFormKeepsValues fills in the form of an app, whose values go back as the
// app named them whatever the words the user reads.
func TestFormKeepsValues(t *testing.T) {
	req := agentproto.PendingRequest{
		ID: "form", SessionID: "sess", Kind: agentproto.PendingRequestMcpElicitation, ServerName: "deploy-mcp", Reason: "Choose the environment for this rollout.",
		ElicitationFields: []agentproto.ElicitationField{{
			Name: "target_env", Title: "Target Environment", Description: "Where should the release go?", Type: "string", Required: true,
			Options: []agentproto.ElicitationOption{{Value: "prod_us_east", Label: "Production (US East)"}, {Value: "staging", Label: "Staging"}},
		}, {Name: "note", Title: "Note", Type: "string"}},
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{translationPluginID: {
			PluginID: translationPluginID, Kind: "request_translation", Status: "ready", Reason: "请选择此次发布的部署环境。",
			ElicitationFields: []agentproto.ElicitationFieldTranslation{{
				Name: "target_env", Title: "目标环境", Description: "版本将发布到哪里？", OptionLabels: []string{"生产环境（美东）", "预发布环境"},
			}},
		}},
	}
	pn := newPane(t, options{locale: "zh-Hans"}, req)
	pn.translates, pn.mode = true, prefs.TranslationModeBilingual
	pn.Settle()
	pn.shows("Choose the environment for this rollout.", "请选择此次发布的部署环境。", "Target Environment", "目标环境",
		"Where should the release go?", "版本将发布到哪里？", "Production (US East)", "生产环境（美东）")
	pn.Key(0, ui.KeyEnter)
	if len(pn.responded) != 0 {
		t.Fatalf("a form without its answers goes out: %+v", pn.responded)
	}
	pn.click("Production (US East)")
	picture(t, pn.Tester, "form-bilingual")
	pn.click(pn.tx.AgentReqSubmit())
	if d := pn.last(); !slices.Equal(d.Answers["target_env"], []string{"prod_us_east"}) {
		t.Fatalf("answer = %+v", d)
	}
}

// TestQuestionTranslation shows a question in the user's language, and answers
// it in the agent's.
func TestQuestionTranslation(t *testing.T) {
	req := asks("q", agentproto.PendingQuestion{
		ID: "q1", Header: "Approval", Question: "May it also change your Kong setup without asking?", IsOther: true,
		Options: []agentproto.PendingQuestionOption{
			{Label: "Only when I ask (Recommended)", Description: "Asks in chat before editing anything.", Preview: "dry_run = true"},
			{Label: "Yes, use judgment", Description: "Makes changes automatically."},
		},
	})
	translated := []agentproto.QuestionTranslation{{
		ID: "q1", Header: "审批", Question: "在未询问你的情况下，它是否也可以修改你的 Kong 配置？",
		Options: []agentproto.QuestionOptionTranslation{
			{Label: "仅在我询问时（推荐）", Description: "修改任何内容前先在对话中向你确认。"},
			{Label: "是的，自行判断", Description: "自动应用修改。"},
		},
	}}
	req.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{translationPluginID: {
		PluginID: translationPluginID, Kind: "request_translation", Status: "ready", Questions: translated,
	}}
	pn := newPane(t, options{locale: "zh-Hans"}, req)
	pn.translates, pn.mode = true, prefs.TranslationModeBilingual
	pn.Settle()
	pn.shows("May it also change your Kong setup without asking?", "在未询问你的情况下，它是否也可以修改你的 Kong 配置？",
		"Only when I ask (Recommended)", "仅在我询问时（推荐）", "修改任何内容前先在对话中向你确认。", "dry_run = true")
	picture(t, pn.Tester, "question-bilingual")
	pn.click("Yes, use judgment")
	pn.click(pn.tx.AgentSubmit())
	if d := pn.last(); !slices.Equal(d.Answers["q1"], []string{"Yes, use judgment"}) {
		t.Fatalf("answer = %+v", d)
	}

	pn.mode = prefs.TranslationModeChinese
	pn.Settle()
	pn.shows("仅在我询问时（推荐）")
	pn.hides("Only when I ask (Recommended)")

	// An answer that could not be translated can go out as the user wrote it.
	pn.draft.errors = map[string]string{"q": "rate limit"}
	pn.draft.failed = map[string]agentproto.RequestDecision{"q": {Action: "accept", Answers: map[string][]string{"q1": {"改用中文回答"}}}}
	pn.Settle()
	pn.shows(pn.tx.ChatTransInputFailedFmt("rate limit"))
	pn.click(pn.tx.ChatTransSkipAndSend())
	if d := pn.last(); !d.SkipTranslation || !slices.Equal(d.Answers["q1"], []string{"改用中文回答"}) {
		t.Fatalf("answer = %+v", d)
	}
}

// TestQuestionOnAPhone has room for the fingers, and for the keyboard, which
// takes most of what the answers have.
func TestQuestionOnAPhone(t *testing.T) {
	pn := newPane(t, options{phone: true}, asks("q", question("where", "Which server should this go to?", "Staging", "Production", "Canary", "Nightly", "Local", "The old one")))
	pn.viewport = kit.ViewportProfile{DockedComposer: true, SinglePane: true, UsableH: 620, KeyboardOpen: true}
	pn.Settle()
	field, ok := pn.AccessByRole(ui.RoleTextField, pn.tx.AgentOtherAnswer())
	if !ok {
		t.Fatalf("no field in %v", pn.Texts())
	}
	asked, _ := pn.Find("Which server should this go to?")
	if room := field.Bounds.Y - asked.Y; room > 150 {
		t.Fatalf("%v above the field with the keyboard up", room)
	}
	picture(t, pn.Tester, "question-phone")
	pn.viewport.KeyboardOpen = false
	pn.Settle()
	if again, _ := pn.AccessByRole(ui.RoleTextField, pn.tx.AgentOtherAnswer()); again.Bounds.Y <= field.Bounds.Y {
		t.Fatalf("the answers have no more room without the keyboard: %v and %v", field.Bounds, again.Bounds)
	}
	if r, _ := pn.AccessByRole(ui.RoleButton, "Staging"); r.Bounds.H < 40 {
		t.Fatalf("an answer is %v high", r.Bounds.H)
	}
}
