package fakeagent

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

type demoIntent int

const (
	demoIntentNone demoIntent = iota
	demoIntentCapsBasic
	demoIntentCapsFull
	demoIntentAll
	demoIntentInterleave
	demoIntentQuestion
	demoIntentApprove
	demoIntentSubagents
	demoIntentSlow
	demoIntentBg
	demoIntentAlerts
	demoIntentPlan
	demoIntentMCP
	demoIntentMedia
)

func classifyDemoIntent(prompt string) demoIntent {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	switch {
	case hasAnyDemoSub(lower, "/demo-caps-basic", "基础能力", "精简能力", "隐藏扩展", "基础模式", "basic cap", "basic profile", "switch to basic"):
		return demoIntentCapsBasic
	case hasAnyDemoSub(lower, "/demo-caps-full", "全量能力", "全部能力", "完整能力", "开启扩展", "全量模式", "恢复能力", "切回全量", "full cap", "full profile", "switch to full"):
		return demoIntentCapsFull
	case hasAnyDemoSub(lower, "/demo-all", "全组件", "全部组件", "all component"):
		return demoIntentAll
	case hasAnyDemoSub(lower, "/demo-interleave", "穿插", "交替", "单工具", "interleave"):
		return demoIntentInterleave
	case hasAnyDemoSub(lower, "/demo-question", "提问", "问我", "选择题", "切换能力", "能力预设", "切能力", "question", "ask me", "capability preset"):
		return demoIntentQuestion
	case hasAnyDemoSub(lower, "/demo-approve", "审批", "权限", "删除缓存", "approve", "approval", "permission"):
		return demoIntentApprove
	case hasAnyDemoSub(lower, "/demo-subagents", "子代理", "并发", "压缩", "subagent", "compaction"):
		return demoIntentSubagents
	case hasAnyDemoSub(lower, "/demo-slow", "慢速", "慢点", "插话", "打断", "滚动", "slow", "steer"):
		return demoIntentSlow
	case hasAnyDemoSub(lower, "/demo-bg", "后台", "常驻", "background"):
		return demoIntentBg
	case hasAnyDemoSub(lower, "/demo-alerts", "限流", "告警", "警告", "报错", "错误", "异常", "alert", "error"):
		return demoIntentAlerts
	case hasAnyDemoSub(lower, "/demo-plan", "出个方案", "方案卡", "计划卡", "proposed plan", "propose a plan"):
		return demoIntentPlan
	case hasAnyDemoSub(lower, "/demo-mcp", "mcp", "oauth", "elicitation", "动态表单", "表单"):
		return demoIntentMCP
	case hasAnyDemoSub(lower, "/demo-media", "图片", "缩略图", "引用", "citation", "image_view", "media"):
		return demoIntentMedia
	default:
		return demoIntentNone
	}
}

func hasAnyDemoSub(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// TurnScript returns the DefaultTurn script executing interactive demo scenarios.
func (d *DemoSuite) TurnScript() TurnScript {
	return func(ctx context.Context, ctrl *TurnController) {
		in := ctrl.Input()
		d.recordPrompt(ctrl.SessionID(), in.Prompt)
		ctrl.SetSteerHandler(func(sCtx context.Context, sCtrl *TurnController, steer TurnInput) {
			d.finishWithSteer(sCtx, sCtrl, steer, 1)
		})
		d.executeTurnInput(ctx, ctrl, ctrl.TurnID(), in, 0)
	}
}

func (d *DemoSuite) effectiveTurnLocale(prompt string) string {
	for _, r := range prompt {
		if unicode.Is(unicode.Han, r) {
			return "zh-Hans"
		}
	}
	return d.Locale()
}

func (d *DemoSuite) executeTurnInput(ctx context.Context, ctrl *TurnController, baseID string, in TurnInput, steerDepth int) {
	loc := d.effectiveTurnLocale(in.Prompt)
	intent := classifyDemoIntent(in.Prompt)
	sid := ctrl.SessionID()

	switch intent {
	case demoIntentCapsBasic:
		d.scriptSwitchCapabilities(ctx, ctrl, baseID, DemoProfileBasic, loc, steerDepth)
		return
	case demoIntentCapsFull:
		d.scriptSwitchCapabilities(ctx, ctrl, baseID, DemoProfileFull, loc, steerDepth)
		return
	}

	var stage int
	switch intent {
	case demoIntentAll:
		stage = d.advanceStage(sid, 1)
	case demoIntentInterleave:
		d.advanceStage(sid, 1)
		d.scriptChronologicalInterleave(ctx, ctrl, baseID, loc, steerDepth)
		return
	case demoIntentQuestion:
		stage = d.advanceStage(sid, 2)
	case demoIntentApprove:
		stage = d.advanceStage(sid, 3)
	case demoIntentSubagents:
		stage = d.advanceStage(sid, 4)
	case demoIntentSlow:
		stage = d.advanceStage(sid, 5)
	case demoIntentBg:
		stage = d.advanceStage(sid, 6)
	case demoIntentAlerts:
		stage = d.advanceStage(sid, 7)
	case demoIntentPlan:
		stage = d.advanceStage(sid, 8)
	case demoIntentMCP:
		stage = d.advanceStage(sid, 9)
	case demoIntentMedia:
		stage = d.advanceStage(sid, 10)
	default:
		if steerDepth > 0 {
			d.finishGenericSteer(ctx, ctrl, baseID, in, loc, steerDepth)
			return
		}
		stage = d.advanceStage(sid, 0)
	}

	switch stage {
	case 1:
		d.scriptAllComponents(ctx, ctrl, baseID, in, loc, 2, steerDepth)
	case 2:
		d.scriptBlockingQuestions(ctx, ctrl, baseID, loc, 3, steerDepth)
	case 3:
		d.scriptBlockingApprovals(ctx, ctrl, baseID, loc, 4, steerDepth)
	case 4:
		d.scriptSubagentsAndCompaction(ctx, ctrl, baseID, loc, 5, steerDepth)
	case 5:
		d.scriptSlowStreamAndSteer(ctx, ctrl, baseID, loc, 6, steerDepth)
	case 6:
		d.scriptBackgroundTask(ctx, ctrl, baseID, loc, 7, steerDepth)
	case 7:
		d.scriptAlertsAndError(ctx, ctrl, baseID, loc, steerDepth)
	case 8:
		d.scriptProposedPlan(ctx, ctrl, baseID, loc, 9, steerDepth)
	case 9:
		d.scriptMCPElicitation(ctx, ctrl, baseID, loc, 10, steerDepth)
	case 10:
		d.scriptMediaAndCitations(ctx, ctrl, baseID, loc, 11, steerDepth)
	default:
		d.scriptMultiTurnChat(ctx, ctrl, baseID, in, loc, steerDepth)
	}
}

func (d *DemoSuite) finishWithSteer(ctx context.Context, ctrl *TurnController, steer TurnInput, depth int) {
	loc := d.effectiveTurnLocale(steer.Prompt)
	d.recordPrompt(ctrl.SessionID(), steer.Prompt)
	nextBase := fmt.Sprintf("%s-s%d", ctrl.TurnID(), depth+1)
	if intent := classifyDemoIntent(steer.Prompt); intent != demoIntentNone && depth < 3 {
		thSum, thBody := "Applying mid-turn redirect", fmt.Sprintf("Switching live execution inside active turn to `%s`.", strings.TrimSpace(steer.Prompt))
		if isZHDemoLocale(loc) {
			thSum = "按中途插话切换执行内容"
			thBody = fmt.Sprintf("已在当前回合内响应插话，转向执行 `%s`。", strings.TrimSpace(steer.Prompt))
		}
		ctrl.CompleteThought(nextBase+"-steer-th", thSum, thBody, 300)
		d.executeTurnInput(ctx, ctrl, nextBase, steer, depth+1)
		return
	}
	d.finishGenericSteer(ctx, ctrl, nextBase, steer, loc, depth+1)
}

func (d *DemoSuite) finishGenericSteer(ctx context.Context, ctrl *TurnController, baseID string, steer TurnInput, locale string, depth int) {
	tid := ctrl.TurnID()
	thSum, thBody := "Applied steer", "Redirected active turn."
	reply := fmt.Sprintf("### Steered Mid-Turn\n\nActive turn `%s` redirected immediately to your follow-up:\n\n> %s", tid, steer.Prompt)
	if isZHDemoLocale(locale) {
		thSum, thBody = "已接收中途插话", "当前回合已按最新指令转向。"
		reply = fmt.Sprintf("### 已响应中途插话\n\n正在生成的回合 `%s` 已直接转向处理你的新要求：\n\n> %s", tid, steer.Prompt)
	}
	ctrl.EmitThoughtDelta(baseID+"-steer-th", thSum, thBody)
	if nextSteer, err := d.simWait(ctx, ctrl, 4); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if nextSteer != nil && depth < 3 {
		d.finishWithSteer(ctx, ctrl, *nextSteer, depth)
		return
	}
	ctrl.CompleteThought(baseID+"-steer-th", thSum, thBody, 550)
	if nextSteer, err := d.streamMarkdown(ctx, ctrl, baseID+"-steer-msg", "", reply); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if nextSteer != nil && depth < 3 {
		d.finishWithSteer(ctx, ctrl, *nextSteer, depth)
		return
	}
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, 6))
	ctrl.Complete()
}

func formatDemoInputTokensMarkdown(in TurnInput, locale string) string {
	var extra strings.Builder
	zh := isZHDemoLocale(locale)
	if len(in.Mentions) > 0 {
		if zh {
			fmt.Fprintf(&extra, "\n- **`@` 引用文件**：`%s`", strings.Join(in.Mentions, "`, `"))
		} else {
			fmt.Fprintf(&extra, "\n- **`@` Mentions**: `%s`", strings.Join(in.Mentions, "`, `"))
		}
	}
	if len(in.Skills) > 0 {
		if zh {
			fmt.Fprintf(&extra, "\n- **`$` 引用技能**：`%s`", strings.Join(in.Skills, "`, `"))
		} else {
			fmt.Fprintf(&extra, "\n- **`$` Skills**: `%s`", strings.Join(in.Skills, "`, `"))
		}
	}
	return extra.String()
}

func (d *DemoSuite) scriptAllComponents(ctx context.Context, ctrl *TurnController, baseID string, in TurnInput, locale string, nextStage, depth int) {
	turnNum, _, cwd := d.sessionStats(ctrl.SessionID())
	if c := ctrl.SessionID(); c != "" && cwd == "" {
		cwd = "."
	}
	cp := getDemoOverviewCopy(locale, turnNum, demoStageSuggestion(locale, nextStage), formatDemoInputTokensMarkdown(in, locale))

	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th1", cp.thoughtInspectSummary, cp.thoughtInspectBody, 1800); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.runCommand(ctx, ctrl, demoCommandSpec{
		ItemID:  baseID + "-cmd1",
		Command: "go test ./internal/client/agentchat",
		Cwd:     cwd,
		Lines: []string{
			"=== RUN   TestGatewayPortDispatch\n",
			"    dispatch_test.go:28: verified Fake/Codex/Claude ports\n",
			"--- PASS: TestGatewayPortDispatch (0.02s)\n",
		},
		Output:     "=== RUN   TestGatewayPortDispatch\n    dispatch_test.go:28: verified Fake/Codex/Claude ports\n--- PASS: TestGatewayPortDispatch (0.02s)\nPASS",
		DurationMs: 1480,
		Actions: []CommandAction{
			{Kind: "read", Path: "src/chat_view.go"},
			{Kind: "search", Query: "ProviderCatalog"},
		},
	}); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th2", cp.thoughtSummary2, cp.thoughtBody2, 1300); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.runFileChange(ctx, ctrl, baseID+"-diff1", []FileDiff{{
		Path:      "src/chat_view.go",
		Kind:      "update",
		Additions: 14,
		Deletions: 3,
		Diff:      "@@ -1,4 +1,6 @@\n-oldLayout()\n+newCapabilityDrivenLayout()\n+renderWorkItemsChronological()",
	}}); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.runMCPTool(ctx, ctrl, MCPToolEvent{
		ItemID: baseID + "-mcp1", Server: "context7", Tool: "query-docs", Query: "mygo TrackScroll", Output: cp.mcpOutput, DurationMs: 860,
	}); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.runWebSearch(ctx, ctrl, baseID+"-web1", "mygo TrackScroll pin bottom", cp.webOutput, 780); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.runPlan(ctx, ctrl, baseID+"-plan1", cp.planText); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	subThoughtSum, subThoughtBody := "Auditing step card spacing", "Reading docs/architecture.md to verify timeline card contracts."
	subReport := "### UI Audit Report\n\n- Checked `docs/architecture.md` card layout constraints.\n- Verified independent step collapse and status indicators."
	if isZHDemoLocale(locale) {
		subThoughtSum, subThoughtBody = "巡检界面布局细节", "读取 docs/architecture.md 核对时间线卡片与折叠规范。"
		subReport = "### 界面巡检子代理报告\n\n- 已核对 `docs/architecture.md` 中的时间线与卡片规范。\n- 卡片间距、换行与独立折叠状态均表现正常。"
	}
	ctrl.RunSubagents(ctx, []SubagentSpec{{
		ItemID:     baseID + "-sub1",
		SubagentID: "sub-ui-audit",
		AgentPath:  cp.subagentAuditTitle,
		Title:      cp.subagentAuditTitle,
		Role:       "verifier",
		Prompt:     cp.subagentAuditPrompt,
		Model:      "fake-pro",
		Effort:     "medium",
		Script: demoChildScript(d, subThoughtSum, subThoughtBody, demoCommandSpec{
			Command: "sed -n '1,6p' docs/architecture.md",
			Cwd:     cwd,
			Output:  "# Decoupled Chat UI Architecture\nKong separates conversation UI components from backend providers via agentchat.Port.",
			Actions: []CommandAction{{Kind: "read", Path: "docs/architecture.md", Name: "architecture.md"}},
		}, nil, subReport),
	}})
	if ctx.Err() != nil {
		ctrl.CompleteInterrupted()
		return
	}
	if steer, ok := ctrl.TrySteer(); ok {
		d.finishWithSteer(ctx, ctrl, steer, depth)
		return
	}

	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-comm1", "commentary", cp.commentaryText); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.simWait(ctx, ctrl, 5); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitCompaction(baseID+"-cmp1", 18400, 6200)
	if steer, err := d.simWait(ctx, ctrl, 5); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-msg", "", cp.overviewMarkdown); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	ctrl.EmitTokenUsage(int64(turnNum*2400), 480, 900, 200000)
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, nextStage))
	ctrl.Complete()
}

func (d *DemoSuite) scriptChronologicalInterleave(ctx context.Context, ctrl *TurnController, baseID, locale string, depth int) {
	_, _, cwd := d.sessionStats(ctrl.SessionID())
	th1Sum, th1Body := "Read layout tree", "Inspecting **thought 1** before command execution."
	th2Sum, th2Body := "Summarize result", "Preparing **thought 2** after the single command."
	msg := "### Chronological Ordering Verified\n\n- `Thought (2s)` -> single `Command` card (no extra group wrapper) -> `Thought (3s)` -> `Final Reply`\n- Toggle each disclosure independently to verify per-step collapse state."
	if isZHDemoLocale(locale) {
		th1Sum, th1Body = "读取界面布局", "先记录 **第 1 段思考**，随后执行一条命令。"
		th2Sum, th2Body = "分析命令输出", "命令完成后继续记录 **第 2 段思考**，不会合并到工具上方。"
		msg = "### 时间顺序校验完成\n\n- 严格按顺序渲染：`第 1 段思考` → `单条命令卡片（无多余分组头）` → `第 2 段思考` → `最终回复`\n- 可分别展开/收起每条思考与命令卡片，确认折叠状态互不干扰。"
	}

	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th1", th1Sum, th1Body, 2000); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.runCommand(ctx, ctrl, demoCommandSpec{
		ItemID:     baseID + "-cmd1",
		Command:    "go test ./ui",
		Cwd:        cwd,
		Lines:      []string{"=== RUN   TestTimelineInterleave\n", "--- PASS: TestTimelineInterleave (0.24s)\n"},
		Output:     "=== RUN   TestTimelineInterleave\n--- PASS: TestTimelineInterleave (0.24s)\nok",
		DurationMs: 1320,
	}); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th2", th2Sum, th2Body, 2400); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-msg", "", msg); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitTokenUsage(1800, 140, 400, 200000)
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, 2))
	ctrl.Complete()
}

func (d *DemoSuite) scriptSlowStreamAndSteer(ctx context.Context, ctrl *TurnController, baseID, locale string, nextStage, depth int) {
	d.sessionStats(ctrl.SessionID())
	thInit, thBody := "Streaming slowly", "Pacing output so you can test scroll unpin, steer, queue, or Stop..."
	thDone, thDoneBody := "Completed slow stream", "Finished all 20 paced Markdown segments."
	if isZHDemoLocale(locale) {
		thInit, thBody = "慢速流式输出中", "故意放慢每段输出速度，方便你现在测试：向上滚动脱离自动跟随、直接输入发送来插话/排队，或按 Esc 中断..."
		thDone, thDoneBody = "慢速流完成", "已按节奏输出全部 20 段结构化内容。"
	}

	ctrl.EmitThoughtDelta(baseID+"-th", thInit, "")
	if steer, err := d.simWait(ctx, ctrl, 5); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		ctrl.CompleteThought(baseID+"-th", thDone, thDoneBody, 400)
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	for _, tc := range demoStreamChunks(thBody, 10, 12) {
		ctrl.EmitThoughtDelta(baseID+"-th", thInit, tc)
		if steer, err := d.simWait(ctx, ctrl, 1); err != nil {
			ctrl.CompleteInterrupted()
			return
		} else if steer != nil {
			ctrl.CompleteThought(baseID+"-th", thDone, thDoneBody, 600)
			d.finishWithSteer(ctx, ctrl, *steer, depth)
			return
		}
	}

	chunks := demoSlowStreamChunks(locale)
	var full strings.Builder
	for _, chunk := range chunks {
		full.WriteString(chunk)
		ctrl.EmitTextDelta(baseID+"-msg", "", chunk)
		steer, err := d.simWait(ctx, ctrl, 6)
		if err != nil {
			ctrl.CompleteInterrupted()
			return
		}
		if steer != nil {
			ctrl.CompleteThought(baseID+"-th", thDone, thDoneBody, 800)
			d.finishWithSteer(ctx, ctrl, *steer, depth)
			return
		}
	}
	ctrl.CompleteThought(baseID+"-th", thDone, thDoneBody, 9800)
	ctrl.CompleteText(baseID+"-msg", "", full.String())
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, nextStage))
	ctrl.Complete()
}

func (d *DemoSuite) scriptMultiTurnChat(ctx context.Context, ctrl *TurnController, baseID string, in TurnInput, locale string, depth int) {
	turnNum, prevPrompt, cwd := d.sessionStats(ctrl.SessionID())
	prof := d.Profile()
	zh := isZHDemoLocale(locale)
	thoughtSummary := fmt.Sprintf("Thinking on turn #%d", turnNum)
	thoughtBody := fmt.Sprintf("Evaluating prompt `%s` under model `%s` (`%s`), mode `%s`, capability `%s`.",
		strings.TrimSpace(in.Prompt), firstNonEmptyDemo(in.Model, "fake-pro"), firstNonEmptyDemo(in.Effort, "medium"), firstNonEmptyDemo(in.RuntimeMode, "full-access"), prof)
	if zh {
		thoughtSummary = fmt.Sprintf("第 %d 轮推理思考", turnNum)
		thoughtBody = fmt.Sprintf("结合上轮上下文 `%s`，在模型 `%s`（强度 `%s`，权限模式 `%s`，能力预设 `%s`）下处理本轮输入。",
			firstNonEmptyDemo(prevPrompt, "无"), firstNonEmptyDemo(in.Model, "fake-pro"), firstNonEmptyDemo(in.Effort, "medium"), firstNonEmptyDemo(in.RuntimeMode, "full-access"), prof)
	}

	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thoughtSummary, thoughtBody, 1200); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	var toolSteer *TurnInput
	var toolErr error
	switch turnNum % 3 {
	case 1:
		toolSteer, toolErr = d.runCommand(ctx, ctrl, demoCommandSpec{
			ItemID:     baseID + "-cmd",
			Command:    fmt.Sprintf("echo \"sandbox turn %d\"", turnNum),
			Cwd:        cwd,
			Lines:      []string{fmt.Sprintf("sandbox turn %d\n", turnNum)},
			Output:     fmt.Sprintf("sandbox turn %d", turnNum),
			DurationMs: 780,
		})
	case 2:
		toolSteer, toolErr = d.runFileChange(ctx, ctrl, baseID+"-diff", []FileDiff{{
			Path: "README.md", Kind: "update", Additions: 1, Deletions: 0,
			Diff: fmt.Sprintf("@@ -1,2 +1,3 @@\n+Turn %d note recorded.", turnNum),
		}})
	default:
		toolSteer, toolErr = d.runWebSearch(ctx, ctrl, baseID+"-search", in.Prompt, "Simulated sandbox context lookup.", 750)
	}
	if toolErr != nil {
		ctrl.CompleteInterrupted()
		return
	} else if toolSteer != nil {
		d.finishWithSteer(ctx, ctrl, *toolSteer, depth)
		return
	}

	var b strings.Builder
	if zh {
		fmt.Fprintf(&b, "### 第 %d 轮自由对话\n\n", turnNum)
		fmt.Fprintf(&b, "| 项目 | 当前值 |\n| :--- | :--- |\n")
		fmt.Fprintf(&b, "| 本轮输入 | `%s` |\n", strings.TrimSpace(in.Prompt))
		if prevPrompt != "" {
			fmt.Fprintf(&b, "| 上一轮内容 | `%s` |\n", prevPrompt)
		}
		fmt.Fprintf(&b, "| 模型与推理 | `%s` · `%s` · 能力预设 `%s` |\n",
			firstNonEmptyDemo(in.Model, "默认"), firstNonEmptyDemo(in.Effort, "默认"), prof)
		fmt.Fprintf(&b, "| 窗口 / Fast / 权限 | `%s` · `%s` · Ultracode `%v` · `%s` |\n",
			firstNonEmptyDemo(in.ContextWindow, "200k"), firstNonEmptyDemo(in.ServiceTier, "standard"), in.Ultracode, firstNonEmptyDemo(in.RuntimeMode, "full-access"))
		b.WriteString(formatDemoInputTokensMarkdown(in, locale))
		b.WriteString("\n\n> 可继续发送任意内容，或直接说：**“切换基础能力”** / **“恢复全量能力”** / **“试试审批”** / **“问我个问题”** / **“慢点输出”** / **“触发告警”**。")
	} else {
		fmt.Fprintf(&b, "### Turn #%d · Open Multi-Turn Chat\n\n", turnNum)
		fmt.Fprintf(&b, "| Field | Active Value |\n| :--- | :--- |\n")
		fmt.Fprintf(&b, "| Prompt | `%s` |\n", strings.TrimSpace(in.Prompt))
		if prevPrompt != "" {
			fmt.Fprintf(&b, "| Previous turn | `%s` |\n", prevPrompt)
		}
		fmt.Fprintf(&b, "| Model & preset | `%s` · `%s` · profile `%s` |\n",
			firstNonEmptyDemo(in.Model, "default"), firstNonEmptyDemo(in.Effort, "default"), prof)
		fmt.Fprintf(&b, "| Window / Tier / Mode | `%s` · `%s` · Ultracode `%v` · `%s` |\n",
			firstNonEmptyDemo(in.ContextWindow, "200k"), firstNonEmptyDemo(in.ServiceTier, "standard"), in.Ultracode, firstNonEmptyDemo(in.RuntimeMode, "full-access"))
		b.WriteString(formatDemoInputTokensMarkdown(in, locale))
		b.WriteString("\n\n> Ask anytime in chat: `\"switch to basic capabilities\"`, `\"switch to full capabilities\"`, `\"test approvals\"`, `\"ask me a question\"`, `\"slow stream\"`, or `\"test alerts\"`.")
	}

	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-msg", "", b.String()); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitTokenUsage(int64(turnNum*1500), 220, 400, 200000)
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, 11))
	ctrl.Complete()
}
