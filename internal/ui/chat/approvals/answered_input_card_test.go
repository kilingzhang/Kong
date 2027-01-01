package approvals

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

// scene shows what view makes with the controller of a pane that has no request.
func scene(t *testing.T, o options, view func(pn *pane, ctrl *Controller, p kit.Palette, tones kit.AgentTones)) *pane {
	t.Helper()
	pn := &pane{testHost: &testHost{}, t: t, tx: locales.In(o.locale)}
	ctrl := New(pn.testHost)
	pn.Tester = ui.NewTesterWith(func() {
		kit.InLook(nil, func() {
			p := kit.Colors(kit.IsDark())
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(24), s.Gap(12)).Children(func() {
				view(pn, ctrl, p, kit.AgentChatTones(0, kit.Theme(), p))
			})
		})
	}, o.w, o.h, ui.TesterOptions{Dark: o.dark, Preferences: ui.Preferences{ReduceMotion: true}})
	pn.Frame()
	return pn
}

func TestRenderAnsweredInputCardVisuals(t *testing.T) {
	cases := []struct {
		name   string
		locale string
		dark   bool
		cards  []struct {
			id  string
			rec AnsweredUserInput
		}
		wantTexts []string
	}{
		{
			name:   "answered-card-zh-light",
			locale: "zh-Hans",
			dark:   false,
			cards: []struct {
				id  string
				rec AnsweredUserInput
			}{
				{
					id: "zh-single",
					rec: AnsweredUserInput{
						Questions: []agentproto.PendingQuestion{{
							ID:       "q1",
							Question: "放大镜修复已在 MyGo 本地提交 (c4aa7609)，并在模拟器验证通过：长按拖动选中和拖动选择手柄时系统放大镜都持续跟随。要把它交付到 Kong，需要把这个提交推送到你的 mygo fork，然后提升 Kong 的 go.mod 版本。现在推送吗？",
						}},
						Answers: map[string][]string{"q1": {"推送并更新依赖（推荐）"}},
					},
				},
				{
					id: "zh-multi",
					rec: AnsweredUserInput{
						Questions: []agentproto.PendingQuestion{
							{
								ID:            "q1",
								Header:        "发布范围",
								Question:      "选择本次同步更新的目标环境（可多选）？",
								IsMultiSelect: true,
								Options: []agentproto.PendingQuestionOption{
									{Label: "Staging 预发", Preview: "env=staging\nrollout=canary"},
									{Label: "Production 生产"},
								},
							},
							{
								ID:       "q2",
								Question: "API 访问令牌",
								IsSecret: true,
							},
							{
								ID:       "q3",
								Question: "是否附加额外构建备注？",
								Optional: true,
							},
						},
						Answers: map[string][]string{
							"q1": {"Staging 预发", "Production 生产"},
							"q2": {"••••••"},
						},
					},
				},
				{
					id: "zh-skipped",
					rec: AnsweredUserInput{
						Questions: []agentproto.PendingQuestion{{
							ID:       "q1",
							Question: "是否需要保留旧版兼容分支？",
						}},
						Answers: map[string][]string{},
					},
				},
			},
			wantTexts: []string{"已询问 1 个问题", "已回答", "推送并更新依赖（推荐）", "Staging 预发", "Production 生产", "••••••", "已跳过"},
		},
		{
			name:   "answered-card-en-dark",
			locale: "en",
			dark:   true,
			cards: []struct {
				id  string
				rec AnsweredUserInput
			}{
				{
					id: "en-single",
					rec: AnsweredUserInput{
						Questions: []agentproto.PendingQuestion{{
							ID:       "q1",
							Question: "The magnifier fix is committed locally in MyGo (c4aa7609). Push to your fork and bump Kong's go.mod now?",
						}},
						Answers: map[string][]string{"q1": {"Push and update dependency (Recommended)"}},
					},
				},
				{
					id: "en-multi",
					rec: AnsweredUserInput{
						Questions: []agentproto.PendingQuestion{
							{
								ID:            "q1",
								Header:        "Targets",
								Question:      "Which environments should receive this release?",
								IsMultiSelect: true,
							},
							{
								ID:       "q2",
								Question: "Release notes override (optional)",
								Optional: true,
							},
						},
						Answers: map[string][]string{
							"q1": {"Staging", "Canary"},
						},
					},
				},
			},
			wantTexts: []string{"Asked 1 question", "Answered", "Push and update dependency (Recommended)", "Staging", "Canary", "Skipped"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pn := scene(t, options{locale: tc.locale, dark: tc.dark, w: 840, h: 740}, func(pn *pane, ctrl *Controller, p kit.Palette, tones kit.AgentTones) {
				ui.Column().Style(s.MaxWidth(760), s.Width(s.Fill), s.Gap(10)).Children(func() {
					for _, item := range tc.cards {
						ctrl.RenderAnsweredInputCard(AnsweredInputCardOpts{
							Palette: p, Tones: tones, Tx: pn.tx, ID: item.id, Record: func() AnsweredUserInput { return item.rec },
						})
					}
				})
			})
			pn.shows(tc.wantTexts...)
			picture(t, pn.Tester, tc.name)
		})
	}
}

// TestAnsweredInputCardTranslation shows what the user wrote with what the
// agent got.
func TestAnsweredInputCardTranslation(t *testing.T) {
	rec := AnsweredUserInput{
		SessionID: "sess", Questions: []agentproto.PendingQuestion{question("q1", "May it change your setup?")},
		Answers: map[string][]string{"q1": {"Only during work hours"}},
	}
	pn := scene(t, options{locale: "zh-Hans", w: 620, h: 260}, func(pn *pane, ctrl *Controller, p kit.Palette, tones kit.AgentTones) {
		pn.translates, pn.mode = true, prefs.TranslationModeBilingual
		ctrl.RenderAnsweredInputCard(AnsweredInputCardOpts{
			Palette: p, Tones: tones, Tx: pn.tx, ID: "a", Record: func() AnsweredUserInput { return rec },
		})
	})
	pn.shows("Only during work hours")
	rec.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{translationPluginID: {
		PluginID: translationPluginID, Kind: "request_translation", Status: "ready",
		Questions:        []agentproto.QuestionTranslation{{ID: "q1", Question: "它可以修改你的配置吗？"}},
		AnswerOriginals:  map[string][]string{"q1": {"仅在工作时间"}},
		AnswerTranslated: map[string][]string{"q1": {"Only during work hours"}},
	}}
	pn.Frame()
	pn.shows("它可以修改你的配置吗？", "仅在工作时间", "EN · Only during work hours")
	picture(t, pn.Tester, "answered-bilingual")
}

// TestAnsweredUserInputs lists the answers of a turn that is not shown with it,
// oldest first.
func TestAnsweredUserInputs(t *testing.T) {
	at := time.Unix(1_000_000, 0)
	rec := func(turn, text string, after time.Duration) AnsweredUserInput {
		return AnsweredUserInput{TurnID: turn, At: at.Add(after), Questions: []agentproto.PendingQuestion{question("q", text)}}
	}
	all := map[string]AnsweredUserInput{"b": rec("", "Second?", time.Second), "a": rec("", "First?", 0), "c": rec("turn", "Elsewhere?", 0), "d": rec("", "Shown above?", 0)}
	pn := scene(t, options{locale: "en", w: 620, h: 400}, func(pn *pane, ctrl *Controller, p kit.Palette, tones kit.AgentTones) {
		ctrl.RenderAnsweredUserInputs(AnsweredUserInputsRenderOpts{
			Palette: p, Tones: tones, Tx: pn.tx, SessionID: "sess", Answered: func() map[string]AnsweredUserInput { return all },
			Seen: func(id string) bool { return id == "d" },
		})
	})
	pn.shows("First?", "Second?")
	pn.hides("Elsewhere?", "Shown above?")
	first, _ := pn.Find("First?")
	second, _ := pn.Find("Second?")
	if first.Y >= second.Y {
		t.Fatalf("the first is at %v, the second at %v", first, second)
	}
}
