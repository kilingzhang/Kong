package approvals

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestBuildUserInputAnswersAndMultiSelect(t *testing.T) {
	qIdx := 0
	activeID := "req-1"
	scope := false
	submitting := false
	answers := map[string][]string{"q1": {"Staging", "Prod"}, "q_opt": nil}
	otherSel := map[string]bool{"q1": true}
	otherText := map[string]string{"q1": "Canary"}
	var multiSel map[string]bool

	draft := DraftState{
		QuestionIdx:   &qIdx,
		ActiveID:      &activeID,
		ScopeSession:  &scope,
		DraftAnswers:  &answers,
		OtherSelected: &otherSel,
		OtherText:     &otherText,
		MultiSelect:   &multiSel,
		Submitting:    &submitting,
	}
	req := agentproto.PendingRequest{
		Kind: agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{
			{
				ID:            "q1",
				IsMultiSelect: true,
				IsOther:       true,
				Options:       []agentproto.PendingQuestionOption{{Label: "Staging"}, {Label: "Prod"}},
			},
			{
				ID:       "q_opt",
				Optional: true,
				Options:  []agentproto.PendingQuestionOption{{Label: "canary"}},
			},
			{
				ID:       "q_req",
				Optional: false,
			},
		},
	}

	got := BuildUserInputAnswers(req, draft)
	if !slices.Equal(got["q1"], []string{"Staging", "Prod", "Canary"}) {
		t.Fatalf("multi-select answers = %v", got["q1"])
	}
	if _, exists := got["q_opt"]; exists {
		t.Fatalf("expected unanswered optional key q_opt omitted, got %v", got)
	}
	if v, exists := got["q_req"]; !exists || len(v) != 0 {
		t.Fatalf("expected unanswered required key q_req preserved as empty slice, got %v", got)
	}

	draft.setMultiSelect("q1", false)
	got = BuildUserInputAnswers(req, draft)
	if !slices.Equal(got["q1"], []string{"Canary"}) {
		t.Fatalf("single-select override answers = %v", got["q1"])
	}
}

func TestMaskAnsweredUserInput(t *testing.T) {
	questions := []agentproto.PendingQuestion{
		{ID: "q_secret", IsSecret: true},
		{ID: "q_plain", Options: []agentproto.PendingQuestionOption{{Label: "A"}}},
	}
	qsCopy, masked := MaskAnsweredUserInput(questions, map[string][]string{
		"q_secret": {"my-token"},
		"q_plain":  {" A ", ""},
	})
	if len(qsCopy) != 2 || masked["q_secret"][0] != "••••••" {
		t.Fatalf("unexpected masked output: qs=%+v masked=%+v", qsCopy, masked)
	}
	if !slices.Equal(masked["q_plain"], []string{"A"}) {
		t.Fatalf("unexpected trimmed plain answer: %+v", masked["q_plain"])
	}
}

func TestMergePendingRequestItemFallback(t *testing.T) {
	cmdReq := MergePendingRequestItemFallback(agentproto.PendingRequest{
		Kind: agentproto.PendingRequestCommandExecution,
	}, nil, "go test ./...", "/tmp/repo")
	if cmdReq.Command != "go test ./..." || cmdReq.Cwd != "/tmp/repo" {
		t.Fatalf("unexpected command fallback merge: %+v", cmdReq)
	}

	fcReq := MergePendingRequestItemFallback(agentproto.PendingRequest{
		Kind: agentproto.PendingRequestFileChange,
		Changes: []agentproto.FileChangeSummary{
			{Path: "a.go"},
		},
	}, []agentproto.FileChangeSummary{
		{Path: "a.go", Kind: "update", Diff: "@@ -1 +1 @@\n-old\n+new", Additions: 1, Deletions: 1},
	}, "", "")
	if fcReq.Changes[0].Diff == "" || fcReq.Changes[0].Kind != "update" || fcReq.Changes[0].Additions != 1 {
		t.Fatalf("unexpected file change fallback merge: %+v", fcReq.Changes[0])
	}
}

func TestDeckStateLivePointerPropagation(t *testing.T) {
	var groupBounds ui.Rect
	var dockedBounds ui.Rect
	var burstAt time.Time

	var st DeckState
	st.Init(&groupBounds, &dockedBounds, &burstAt)
	if st.qFocusIdx != -1 {
		t.Fatalf("expected qFocusIdx initialized to -1, got %d", st.qFocusIdx)
	}
	now := time.Unix(1700000000, 0)
	st.setBurstAt(now)
	if !burstAt.Equal(now) || !st.getBurstAt().Equal(now) {
		t.Fatalf("burstAt pointer did not update: %v", burstAt)
	}
	wantDocked := ui.Rect{X: 1, Y: 2, W: 300, H: 80}
	st.setDockedCardBounds(wantDocked)
	if dockedBounds != wantDocked {
		t.Fatalf("dockedBounds = %+v, want %+v", dockedBounds, wantDocked)
	}
	groupBounds = ui.Rect{X: 10, Y: 20, W: 400, H: 120}
	if st.groupBounds() != groupBounds {
		t.Fatalf("groupBounds = %+v, want %+v", st.groupBounds(), groupBounds)
	}
}

func TestBuildDynamicToolAnswersAndMcpValidation(t *testing.T) {
	answers := map[string][]string{"output": {"ok"}}
	other := map[string]bool{}
	draft := DraftState{DraftAnswers: &answers, OtherSelected: &other}
	got := BuildDynamicToolAnswers(draft)
	if !slices.Equal(got["output"], []string{"ok"}) {
		t.Fatalf("unexpected dynamic tool output: %+v", got)
	}

	tx := locales.In("en")
	minVal := 1.0
	maxVal := 10.0
	req := agentproto.PendingRequest{
		ID:   "mcp-1",
		Kind: agentproto.PendingRequestMcpElicitation,
		ElicitationFields: []agentproto.ElicitationField{
			{Name: "count", Type: "integer", Required: true, MinValue: &minVal, MaxValue: &maxVal},
			{Name: "flag", Type: "boolean"},
		},
	}
	if isMcpFormValid(tx, req, draft) {
		t.Fatalf("expected missing required count to fail form validation")
	}
	answers["count"] = []string{"5"}
	if !isMcpFormValid(tx, req, draft) {
		t.Fatalf("expected valid form once count=5 provided")
	}
}

type answeredCardTestHost struct {
	Host
}

func (answeredCardTestHost) MonoFontFamily() string            { return kit.DefaultMonoFont }
func (answeredCardTestHost) ScaledDocFont(base float32) float32 { return base }
func (answeredCardTestHost) ScaledCardMonoFont(b float32) float32 { return b }
func (answeredCardTestHost) ShieldReadIcon() kit.IconRef       { return kit.AgentShieldReadIcon }

func saveAnsweredCardPNG(t *testing.T, dir, name string, tester *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tester.Image()); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRenderAnsweredInputCardVisuals(t *testing.T) {
	ctrl := New(answeredCardTestHost{})
	renderDir := os.Getenv("KONG_RENDER_DIR")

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
			name:   "answered-card-zh-light.png",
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
			name:   "answered-card-en-dark.png",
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
			tx := locales.In(tc.locale)
			tester := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				tones := kit.AgentChatTones(0, c.Theme(), p)
				ui.Column(c).Fill().Background(p.Canvas).Padding(24).Gap(12).Children(func() {
					ui.Column(c).MaxWidth(760).FillWidth().Gap(10).Children(func() {
						ui.Text(c, "等待后台观察器返回结果。").FontSize(14).TextColor(p.Text)
						for _, item := range tc.cards {
							ctrl.RenderAnsweredInputCard(c, p, tones, tx, "", item.id, item.rec)
						}
					})
				})
			}, 840, 740)
			tester.SetDark(tc.dark)
			tester.Frame()
			for _, want := range tc.wantTexts {
				if !tester.HasText(want) {
					t.Fatalf("missing expected text %q, got %v", want, tester.Texts())
				}
			}
			saveAnsweredCardPNG(t, renderDir, tc.name, tester)
		})
	}
}

func TestSubagentAttributionBadgeShowsDisplayText(t *testing.T) {
	tx := locales.In("en")
	wire := `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	got := subagentAttributionBadge(tx, wire)
	if strings.Contains(got, "<session_reference>") || !strings.Contains(got, "排查设备卡死") {
		t.Fatalf("subagentAttributionBadge() = %q, want the referenced session title", got)
	}
	if fallback := subagentAttributionBadge(tx, "  "); !strings.Contains(fallback, tx.AgentSubagentLabel()) {
		t.Fatalf("subagentAttributionBadge() = %q, want the generic subagent label", fallback)
	}
}

type subagentBadgeTestHost struct {
	ctrlMCPConfirmTestHost
	sources []string
}

func (h *subagentBadgeTestHost) RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element {
	h.sources = append(h.sources, opts.Source)
	return ui.Text(c, opts.Source)
}

func TestPendingRequestSubagentBadgeShowsDisplayText(t *testing.T) {
	tx := locales.In("zh-Hans")
	wire := `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	host := &subagentBadgeTestHost{}
	ctrl := New(host)
	req := agentproto.PendingRequest{
		ID:                "req-sub-1",
		Kind:              agentproto.PendingRequestCommandExecution,
		SessionID:         "sess-root",
		SubagentSessionID: "sess-sub",
		SubagentTitle:     wire,
		Command:           "go test ./...",
	}
	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("subagent-badge-harness")).Fill().Padding(16).Background(p.Canvas).Children(func() {
			ctrl.renderPendingRequestCard(c, reqRenderCtx{
				Theme: c.Theme(), Palette: p, Tones: tones, Tx: tx, Req: req, SessionID: "sess-root",
				Deck: &DeckState{}, DisableMotion: true,
			}, 1, false)
		})
	}, 620, 240)
	tester.Frame()
	if !tester.HasText("排查设备卡死") {
		t.Fatalf("missing referenced session title on the subagent badge, got %v", tester.Texts())
	}
	if tester.HasText("<session_reference>") || tester.HasText("session_id") {
		t.Fatalf("wire payload leaked into the request card, got %v", tester.Texts())
	}
	for _, src := range host.sources {
		if strings.Contains(src, "<session_reference>") {
			t.Fatalf("wire payload reached the Markdown renderer: %q", src)
		}
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "request-card-subagent-reference.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tester.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}
}
