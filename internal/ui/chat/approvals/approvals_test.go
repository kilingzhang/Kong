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
	"kong/internal/client/prefs"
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

func (answeredCardTestHost) MonoFontFamily() string               { return kit.SystemCodeFont }
func (answeredCardTestHost) ScaledDocFont(base float32) float32   { return base }
func (answeredCardTestHost) ScaledCardMonoFont(b float32) float32 { return b }
func (answeredCardTestHost) ShieldReadIcon() kit.IconRef          { return kit.AgentShieldReadIcon }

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

type reqTransTestHost struct {
	subagentBadgeTestHost
	enabled         bool
	mode            string
	retransReqs     []agentproto.PendingRequest
	retransAnswered []string
	responded       []agentproto.RequestDecision
	recordedAns     []map[string][]string
}

func (h *reqTransTestHost) Messages(c *ui.Context) locales.Messages {
	return locales.In("zh-Hans")
}
func (h *reqTransTestHost) MotionDisabled(*ui.Context) bool     { return true }
func (h *reqTransTestHost) OverdriveMotion(*ui.Context) bool    { return false }
func (h *reqTransTestHost) HD2DEnergyScale(*ui.Context) float32 { return 1 }
func (h *reqTransTestHost) Progress(ui.Element, string, bool, *ui.Context) float32 {
	return 1
}
func (h *reqTransTestHost) Viewport() kit.ViewportProfile                     { return kit.ViewportProfile{} }
func (h *reqTransTestHost) UseTouchUI(*ui.Context) bool                       { return false }
func (h *reqTransTestHost) TouchControlSize(_ *ui.Context, m float32) float32 { return m }
func (h *reqTransTestHost) TouchHapticSelection(*ui.Context)                  {}
func (h *reqTransTestHost) TouchHapticLight(*ui.Context)                      {}
func (h *reqTransTestHost) TouchHapticSuccess(*ui.Context)                    {}
func (h *reqTransTestHost) FolderIcon() kit.IconRef                           { return kit.FolderIcon }
func (h *reqTransTestHost) ShieldReadIcon() kit.IconRef                       { return kit.AgentShieldReadIcon }
func (h *reqTransTestHost) SquarePenIcon() kit.IconRef                        { return kit.AgentSquarePenIcon }
func (h *reqTransTestHost) ToolFileIcon(s string) kit.IconRef                 { return kit.ToolFileIcon(s) }
func (h *reqTransTestHost) DeckState(_ string, _ bool) *DeckState             { return &DeckState{} }
func (h *reqTransTestHost) IsBlockFocused(string) bool                        { return false }
func (h *reqTransTestHost) RequestInFlight(string) bool                       { return false }
func (h *reqTransTestHost) HasBlockingPopover(string) bool                    { return false }
func (h *reqTransTestHost) HasComposerDraftOrTrigger(string) bool             { return false }
func (h *reqTransTestHost) PaneProjectRoot(string) string                     { return "" }
func (h *reqTransTestHost) ResolvePendingRequestFallback(_ string, r agentproto.PendingRequest) agentproto.PendingRequest {
	return r
}
func (h *reqTransTestHost) OpenSubagentPane(string, string) {}
func (h *reqTransTestHost) OpenFilePreviewFromBlock(string, string, kit.FilePreviewTarget) {
}
func (h *reqTransTestHost) ActionBlockedToast(string, string)             {}
func (h *reqTransTestHost) OpenInternalBrowserURL(string, string, string) {}
func (h *reqTransTestHost) FocusComposer(*ui.Context, string)             {}
func (h *reqTransTestHost) RespondRequest(_, _ string, d agentproto.RequestDecision) {
	h.responded = append(h.responded, d)
}
func (h *reqTransTestHost) RecordAnsweredUserInput(_ string, _ agentproto.PendingRequest, answers map[string][]string, _ time.Time) {
	h.recordedAns = append(h.recordedAns, answers)
}
func (h *reqTransTestHost) TrySideChatFromOther(locales.Messages, string, string, func()) bool {
	return false
}
func (h *reqTransTestHost) TranslationPrefsForSession(string) (bool, string) {
	return h.enabled, h.mode
}
func (h *reqTransTestHost) RequestPendingRequestTranslation(_ string, req agentproto.PendingRequest, _ bool) {
	h.retransReqs = append(h.retransReqs, req)
}
func (h *reqTransTestHost) RequestAnsweredInputTranslation(_ string, reqID string, _ AnsweredUserInput, _ bool) {
	h.retransAnswered = append(h.retransAnswered, reqID)
}
func (h *reqTransTestHost) RenderBilingualRailBlock(c *ui.Context, opts BilingualRailBlockOpts) {
	railAlpha := float32(0.24)
	if opts.Theme != nil && opts.Theme.Dark {
		railAlpha = 0.28
	}
	ui.Row(c.Key(opts.Key)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(1.5).Radius(1).Background(opts.Palette.Accent.Alpha(railAlpha)).Shrink(0)
		ui.Text(c, opts.ZhMarkdown).FontSize(12).TextColor(opts.Secondary).FillWidth().MinWidth(0)
	})
}

func TestUserInputCardTranslationModesPreservesKeysAndErrorRetry(t *testing.T) {
	tx := locales.In("zh-Hans")
	host := &reqTransTestHost{enabled: true, mode: prefs.TranslationModeBilingual}
	ctrl := New(host)

	req := agentproto.PendingRequest{
		ID:        "req-ui-tr-1",
		SessionID: "sess-ui-1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{
			ID:       "q1",
			Header:   "Approval",
			Question: "May it also change your Kong setup without asking?",
			IsOther:  true,
			Options: []agentproto.PendingQuestionOption{
				{Label: "Only when I ask (Recommended)", Description: "Asks in chat before editing anything.", Preview: "dry_run = true"},
				{Label: "Yes, use judgment", Description: "Makes changes automatically."},
			},
		}},
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationPluginID: {
				PluginID: translationPluginID,
				Kind:     "request_translation",
				Status:   "ready",
				Questions: []agentproto.QuestionTranslation{{
					ID:       "q1",
					Header:   "审批",
					Question: "在未询问你的情况下，它是否也可以修改你的 Kong 配置？",
					Options: []agentproto.QuestionOptionTranslation{
						{Label: "仅在我询问时（推荐）", Description: "修改任何内容前先在对话中向你确认。"},
						{Label: "是的，自行判断", Description: "自动应用修改。"},
					},
				}},
			},
		},
	}

	qIdx := 0
	activeID := req.ID
	scope := false
	submitting := false
	answers := map[string][]string{}
	otherSel := map[string]bool{}
	otherText := map[string]string{}
	var multiSel map[string]bool
	transErrs := map[string]string{}
	failedDecs := map[string]agentproto.RequestDecision{}
	draft := DraftState{
		QuestionIdx:       &qIdx,
		ActiveID:          &activeID,
		ScopeSession:      &scope,
		DraftAnswers:      &answers,
		OtherSelected:     &otherSel,
		OtherText:         &otherText,
		MultiSelect:       &multiSel,
		Submitting:        &submitting,
		TranslationErrors: &transErrs,
		FailedDecisions:   &failedDecs,
	}

	tester := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("ui-tr-harness")).Fill().Padding(16).Background(p.Canvas).Children(func() {
			ctrl.renderUserInputCard(c, userInputCardArgs{
				t: c.Theme(), p: p, tones: tones, tx: tx,
				blockID: "blk-1", sessionID: "sess-ui-1", draft: draft, st: &DeckState{}, req: req, disableMotion: true,
			})
		})
	}, 720, 460, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tester.Frame()

	// Bilingual mode renders both English & Chinese for question, options, and descriptions, keeping preview verbatim.
	for _, want := range []string{
		"May it also change your Kong setup without asking?",
		"在未询问你的情况下，它是否也可以修改你的 Kong 配置？",
		"Only when I ask (Recommended)",
		"仅在我询问时（推荐）",
		"修改任何内容前先在对话中向你确认。",
		"dry_run = true",
	} {
		if !tester.HasText(want) {
			t.Fatalf("missing %q in bilingual UserInputCard, texts=%v", want, tester.Texts())
		}
	}
	saveAnsweredCardPNG(t, os.Getenv("KONG_RENDER_DIR"), "user-input-card-bilingual.png", tester)

	// Clicking option #2 in Bilingual mode selects exact English key, NOT translated Chinese text.
	if err := tester.Click("Yes, use judgment"); err != nil {
		t.Fatalf("failed to click second option button: %v", err)
	}
	tester.Frame()
	if err := tester.Click(tx.AgentSubmit()); err != nil {
		t.Fatalf("failed to click Submit button: %v", err)
	}
	tester.Frame()
	if len(host.responded) != 1 || len(host.responded[0].Answers["q1"]) != 1 || host.responded[0].Answers["q1"][0] != "Yes, use judgment" {
		t.Fatalf("expected RespondRequest to submit exact English option key, got %+v", host.responded)
	}

	// Chinese-only mode hides English prose and displays translated Chinese.
	host.mode = prefs.TranslationModeChinese
	tester.Frame()
	if !tester.HasText("仅在我询问时（推荐）") || tester.HasText("Only when I ask (Recommended)") {
		t.Fatalf("expected Chinese-only option label without English, got %v", tester.Texts())
	}

	// Translation send error banner allows Send Original (SkipTranslation=true).
	transErrs[req.ID] = "rate limit"
	failedDecs[req.ID] = agentproto.RequestDecision{Action: "accept", Answers: map[string][]string{"q1": {"改用中文回答"}}, HandlerAttribution: "user"}
	tester.Frame()
	if !tester.HasText(tx.ChatTransInputFailedFmt("rate limit")) {
		t.Fatalf("missing translation send error banner, got %v", tester.Texts())
	}
	if err := tester.Click(tx.ChatTransSkipAndSend()); err != nil {
		t.Fatalf("failed to click Send Original button: %v", err)
	}
	tester.Frame()
	if len(host.responded) != 2 || !host.responded[1].SkipTranslation || host.responded[1].Answers["q1"][0] != "改用中文回答" {
		t.Fatalf("expected SkipTranslation=true with raw Chinese answer, got %+v", host.responded)
	}

	// AnsweredInputCard renders bilingual question + custom Chinese answer with EN subtext.
	answeredRec := AnsweredUserInput{
		SessionID: "sess-ui-1",
		Questions: req.Questions,
		Answers:   map[string][]string{"q1": {"Only apply automatically during work hours"}},
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationPluginID: {
				PluginID:         translationPluginID,
				Kind:             "request_translation",
				Status:           "ready",
				Questions:        req.ExtensionOverlays[translationPluginID].Questions,
				AnswerOriginals:  map[string][]string{"q1": {"仅在工作时间自动执行"}},
				AnswerTranslated: map[string][]string{"q1": {"Only apply automatically during work hours"}},
			},
		},
	}
	host.mode = prefs.TranslationModeBilingual
	ansTester := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("ans-tr-harness")).Fill().Padding(16).Background(p.Canvas).Children(func() {
			ctrl.RenderAnsweredInputCard(c, p, tones, tx, "blk-1", "ans-tr-1", answeredRec)
		})
	}, 620, 260, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	ansTester.Frame()
	if !ansTester.HasText("在未询问你的情况下，它是否也可以修改你的 Kong 配置？") ||
		!ansTester.HasText("仅在工作时间自动执行") ||
		!ansTester.HasText("EN · Only apply automatically during work hours") {
		t.Fatalf("unexpected AnsweredInputCard bilingual texts: %v", ansTester.Texts())
	}
	saveAnsweredCardPNG(t, os.Getenv("KONG_RENDER_DIR"), "answered-input-card-bilingual.png", ansTester)
}

func TestMcpElicitationTranslationPreservesValues(t *testing.T) {
	tx := locales.In("zh-Hans")
	host := &reqTransTestHost{enabled: true, mode: prefs.TranslationModeBilingual}
	ctrl := New(host)

	req := agentproto.PendingRequest{
		ID:         "req-mcp-tr-1",
		SessionID:  "sess-mcp-1",
		Kind:       agentproto.PendingRequestMcpElicitation,
		ServerName: "deploy-mcp",
		Reason:     "Choose the environment for this rollout.",
		ElicitationFields: []agentproto.ElicitationField{{
			Name:        "target_env",
			Title:       "Target Environment",
			Description: "Where should the release go?",
			Type:        "string",
			Required:    true,
			Options: []agentproto.ElicitationOption{
				{Value: "prod_us_east", Label: "Production (US East)"},
				{Value: "staging", Label: "Staging"},
			},
		}},
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationPluginID: {
				PluginID: translationPluginID,
				Kind:     "request_translation",
				Status:   "ready",
				Reason:   "请选择此次发布的部署环境。",
				ElicitationFields: []agentproto.ElicitationFieldTranslation{{
					Name:         "target_env",
					Title:        "目标环境",
					Description:  "版本将发布到哪里？",
					OptionLabels: []string{"生产环境（美东）", "预发布环境"},
				}},
			},
		},
	}

	qIdx := 0
	activeID := req.ID
	scope := false
	submitting := false
	answers := map[string][]string{}
	otherSel := map[string]bool{}
	otherText := map[string]string{}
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

	tester := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("mcp-tr-harness")).Fill().Padding(16).Background(p.Canvas).Children(func() {
			ctrl.renderMcpElicitationCard(c, mcpCardArgs{
				t: c.Theme(), p: p, tones: tones, tx: tx,
				blockID: "blk-mcp", sessionID: "sess-mcp-1", draft: draft, st: &DeckState{}, req: req, queueLen: 1, disableMotion: true,
			})
		})
	}, 680, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tester.Frame()

	for _, want := range []string{
		"Choose the environment for this rollout.",
		"请选择此次发布的部署环境。",
		"Target Environment",
		"目标环境",
		"Where should the release go?",
		"版本将发布到哪里？",
		"Production (US East)",
		"生产环境（美东）",
	} {
		if !tester.HasText(want) {
			t.Fatalf("missing %q in bilingual MCP elicitation card, texts=%v", want, tester.Texts())
		}
	}
	if err := tester.Click("Production (US East)"); err != nil {
		t.Fatalf("failed to click translated MCP option: %v", err)
	}
	tester.Frame()
	if err := tester.Click(tx.AgentReqSubmit()); err != nil {
		t.Fatalf("failed to submit MCP form: %v", err)
	}
	tester.Frame()
	if len(host.responded) != 1 || len(host.responded[0].Answers["target_env"]) != 1 || host.responded[0].Answers["target_env"][0] != "prod_us_east" {
		t.Fatalf("expected MCP submit to preserve option Value 'prod_us_east', got %+v", host.responded)
	}
}

func TestUserInputCardAllowsTypedAnswerUnlessChoicesOnly(t *testing.T) {
	tx := locales.In("zh-Hans")
	host := &reqTransTestHost{enabled: false}
	ctrl := New(host)

	makeTester := func(q agentproto.PendingQuestion) *ui.Tester {
		req := agentproto.PendingRequest{
			ID:        "req-typed-" + q.ID,
			SessionID: "sess-1",
			Kind:      agentproto.PendingRequestUserInput,
			Questions: []agentproto.PendingQuestion{q},
		}
		qIdx := 0
		activeID := req.ID
		scope := false
		submitting := false
		answers := map[string][]string{}
		otherSel := map[string]bool{}
		otherText := map[string]string{}
		var multiSel map[string]bool
		transErrs := map[string]string{}
		failedDecs := map[string]agentproto.RequestDecision{}
		draft := DraftState{
			QuestionIdx:       &qIdx,
			ActiveID:          &activeID,
			ScopeSession:      &scope,
			DraftAnswers:      &answers,
			OtherSelected:     &otherSel,
			OtherText:         &otherText,
			MultiSelect:       &multiSel,
			Submitting:        &submitting,
			TranslationErrors: &transErrs,
			FailedDecisions:   &failedDecs,
		}
		tester := ui.NewTesterWith(func(c *ui.Context) {
			p := kit.Colors(c.Theme().Dark)
			tones := kit.AgentChatTones(0, c.Theme(), p)
			ui.Column(c.Key("typed-harness-" + q.ID)).Fill().Padding(16).Background(p.Canvas).Children(func() {
				ctrl.renderUserInputCard(c, userInputCardArgs{
					t: c.Theme(), p: p, tones: tones, tx: tx,
					blockID: "blk-typed", sessionID: "sess-1", draft: draft, st: &DeckState{}, req: req, disableMotion: true,
				})
			})
		}, 680, 360, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		tester.Frame()
		return tester
	}

	// Older remote daemon question without IsOther must still show the typed-answer field.
	compatTester := makeTester(agentproto.PendingQuestion{
		ID:       "q_remote_old",
		Question: "Only when I ask?",
		Options:  []agentproto.PendingQuestionOption{{Label: "Yes"}, {Label: "No"}},
	})
	if _, ok := compatTester.AccessByRole(ui.RoleTextField, tx.AgentOtherAnswer()); !ok {
		t.Fatalf("expected typed-answer field for default question without ChoicesOnly, texts=%v", compatTester.Texts())
	}

	// ChoicesOnly question (e.g. boolean / confirm) hides the typed-answer field.
	closedTester := makeTester(agentproto.PendingQuestion{
		ID:          "q_closed",
		Question:    "Confirm?",
		ChoicesOnly: true,
		Options:     []agentproto.PendingQuestionOption{{Label: "Confirm"}, {Label: "Cancel"}},
	})
	if _, ok := closedTester.AccessByRole(ui.RoleTextField, tx.AgentOtherAnswer()); ok {
		t.Fatalf("did not expect typed-answer field when ChoicesOnly=true")
	}
}
