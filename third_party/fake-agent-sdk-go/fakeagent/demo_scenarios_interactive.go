package fakeagent

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func (d *DemoSuite) scriptBlockingQuestions(ctx context.Context, ctrl *TurnController, baseID, locale string, nextStage, depth int) {
	_, _, _ = d.sessionStats(ctrl.SessionID())
	thQSum, thQBody := "Preparing question options", "Preparing capability preset and inspection choices."
	if isZHDemoLocale(locale) {
		thQSum, thQBody = "准备交互提问卡", "整理能力预设与下一步验证选项。"
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thQSum, thQBody, 1100); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	dec, err := ctrl.RequestInteraction(ctx, InteractionRequest{
		ID:        baseID + "-ask",
		Kind:      InteractionUserInput,
		ItemID:    baseID + "-ask-item",
		Questions: demoCapabilitiesQuestions(locale),
	})
	if err != nil {
		ctrl.CompleteInterrupted()
		return
	}
	if dec.SteerInput != nil {
		d.finishWithSteer(ctx, ctrl, *dec.SteerInput, depth)
		return
	}
	if steer, wErr := d.simWait(ctx, ctrl, 5); wErr != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	chosenRaw := strings.Join(dec.Answers["capability_mode"], ", ")
	lowerChosen := strings.ToLower(chosenRaw)
	if strings.Contains(lowerChosen, "basic") || strings.Contains(chosenRaw, "基础") || strings.Contains(chosenRaw, "精简") {
		d.SetProfile(DemoProfileBasic)
	} else if IsApprovedAction(dec.Action) && chosenRaw != "" {
		d.SetProfile(DemoProfileFull)
	}

	activeProfile := d.Profile()
	var reply string
	if isZHDemoLocale(locale) {
		reply = fmt.Sprintf(
			"### 提问卡结果已生效\n\n"+
				"| 字段 | 选择结果 |\n| :--- | :--- |\n"+
				"| 提交动作 | `%s` |\n"+
				"| 能力预设 | `%s`（当前沙盒实时配置为 **`%s`**） |\n"+
				"| 重点测试项 | `%v` |\n\n"+
				"> 点开输入框模型选项或输入 <kbd>/</kbd>，可直接对比 `1M`、`Thinking`、`Fast` 与 `/compact` 的显隐变化；随时说 **“切回全量能力”** 或 **“切换基础能力”** 即可重切。",
			dec.Action, chosenRaw, activeProfile, dec.Answers["focus"],
		)
	} else {
		reply = fmt.Sprintf(
			"### AskUserQuestion Applied\n\n"+
				"| Field | Selection |\n| :--- | :--- |\n"+
				"| Action | `%s` |\n"+
				"| Preset | `%s` (active profile: **`%s`**) |\n"+
				"| Focus areas | `%v` |\n\n"+
				"> Open the model popover or type <kbd>/</kbd> in the composer to observe `1M`, `Thinking`, `Fast`, and `/compact` update live. Say **\"switch to full capabilities\"** or **\"switch to basic capabilities\"** anytime.",
			dec.Action, chosenRaw, activeProfile, dec.Answers["focus"],
		)
	}
	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-msg", "", reply); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, nextStage))
	ctrl.Complete()
}

func (d *DemoSuite) scriptBlockingApprovals(ctx context.Context, ctrl *TurnController, baseID, locale string, nextStage, depth int) {
	_, _, cwd := d.sessionStats(ctrl.SessionID())
	thSum, thBody := "Checking privileged actions", "Preparing cache cleanup command and theme diff."
	cmdReason := "Clear temporary sandbox cache directory"
	fileReason := "Apply sample theme token update"
	if isZHDemoLocale(locale) {
		thSum, thBody = "检查待审批操作", "准备执行缓存清理命令与主题文件修改。"
		cmdReason = "清理临时沙盒缓存目录（用于测试命令审批与会话授权作用域）"
		fileReason = "应用示例主题配色改动（用于测试文件 Diff 审批弹窗）"
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thSum, thBody, 1050); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	ctrl.EmitCommand(CommandEvent{
		ItemID: baseID + "-cmd", Command: "rm -rf .sandbox-cache", Cwd: cwd, Status: "running",
	})
	if steer, err := d.simWait(ctx, ctrl, 5); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	dec1, err := ctrl.RequestInteraction(ctx, InteractionRequest{
		ID:                baseID + "-req-cmd",
		Kind:              InteractionCommandExecution,
		ItemID:            baseID + "-cmd",
		Command:           "rm -rf .sandbox-cache",
		Cwd:               cwd,
		Reason:            cmdReason,
		AllowSessionScope: true,
	})
	if err != nil {
		ctrl.CompleteInterrupted()
		return
	}
	if dec1.SteerInput != nil {
		d.finishWithSteer(ctx, ctrl, *dec1.SteerInput, depth)
		return
	}
	exitCode := int32(0)
	cmdStatus := "completed"
	cmdOut := "removing .sandbox-cache/index...\nremoved 18 cached entries.\n"
	cmdDurMs := int64(1080)
	if !IsApprovedAction(dec1.Action) {
		exitCode = 1
		cmdStatus = "declined"
		cmdOut = "declined by user"
		cmdDurMs = 300
		if steer, wErr := d.simWait(ctx, ctrl, 4); wErr != nil {
			ctrl.CompleteInterrupted()
			return
		} else if steer != nil {
			d.finishWithSteer(ctx, ctrl, *steer, depth)
			return
		}
	} else {
		for _, line := range []string{"removing .sandbox-cache/index...\n", "removed 18 cached entries.\n"} {
			ctrl.EmitCommandOutputDelta(baseID+"-cmd", line)
			if steer, wErr := d.simWait(ctx, ctrl, 7); wErr != nil {
				ctrl.CompleteInterrupted()
				return
			} else if steer != nil {
				d.finishWithSteer(ctx, ctrl, *steer, depth)
				return
			}
		}
	}
	ctrl.EmitCommand(CommandEvent{
		ItemID: baseID + "-cmd", Command: "rm -rf .sandbox-cache", Cwd: cwd, Output: cmdOut, ExitCode: &exitCode, Status: cmdStatus, DurationMs: cmdDurMs,
	})
	if steer, wErr := d.simWait(ctx, ctrl, 4); wErr != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	themeChanges := []FileDiff{{
		Path:      "src/theme.go",
		Kind:      "update",
		Additions: 2,
		Deletions: 1,
		Diff:      "@@ -10,3 +10,4 @@\n-accent = #3b82f6\n+accent = #2563eb\n+focusRing = #60a5fa",
	}}
	ctrl.EmitFileChange(FileChangeEvent{
		ItemID: baseID + "-diff", Status: "running", Changes: themeChanges,
	})
	if steer, wErr := d.simWait(ctx, ctrl, 4); wErr != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	dec2, err := ctrl.RequestInteraction(ctx, InteractionRequest{
		ID:      baseID + "-req-file",
		Kind:    InteractionFileChange,
		ItemID:  baseID + "-diff",
		Reason:  fileReason,
		Changes: themeChanges,
	})
	if err != nil {
		ctrl.CompleteInterrupted()
		return
	}
	if dec2.SteerInput != nil {
		d.finishWithSteer(ctx, ctrl, *dec2.SteerInput, depth)
		return
	}
	diffStatus := "completed"
	waitTicks := 10
	if !IsApprovedAction(dec2.Action) {
		diffStatus = "declined"
		waitTicks = 4
	}
	if steer, wErr := d.simWait(ctx, ctrl, waitTicks); wErr != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitFileChange(FileChangeEvent{
		ItemID:  baseID + "-diff",
		Status:  diffStatus,
		Changes: themeChanges,
	})

	cmdOutcome := OutcomeForDecision(InteractionCommandExecution, dec1)
	fileOutcome := OutcomeForDecision(InteractionFileChange, dec2)
	var summary string
	if isZHDemoLocale(locale) {
		summary = fmt.Sprintf(
			"### 审批处理结果\n\n"+
				"| 审批类型 | 目标 | 用户决策 | 授权作用域 |\n| :--- | :--- | :--- | :--- |\n"+
				"| 命令执行 | `rm -rf .sandbox-cache` | `%s` | `%s` |\n"+
				"| 文件 Diff | `src/theme.go` | `%s` | `once` |\n\n"+
				"> 上方命令卡片与 Diff 卡片已按真实点击结果显示完成或已拒绝状态。",
			cmdOutcome, firstNonEmptyDemo(dec1.GrantScope, "once"), fileOutcome,
		)
	} else {
		summary = fmt.Sprintf(
			"### Approval decisions recorded\n\n"+
				"| Kind | Target | Decision | Scope |\n| :--- | :--- | :--- | :--- |\n"+
				"| Command execution | `rm -rf .sandbox-cache` | `%s` | `%s` |\n"+
				"| File diff | `src/theme.go` | `%s` | `once` |\n\n"+
				"> Both timeline step cards above reflect your real allow/decline decision.",
			cmdOutcome, firstNonEmptyDemo(dec1.GrantScope, "once"), fileOutcome,
		)
	}
	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-msg", "", summary); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, nextStage))
	ctrl.Complete()
}

func (d *DemoSuite) scriptSubagentsAndCompaction(ctx context.Context, ctrl *TurnController, baseID, locale string, nextStage, depth int) {
	turnNum, prevPrompt, cwd := d.sessionStats(ctrl.SessionID())
	thSum, thBody := "Dispatching parallel subagents", "Starting layout and interaction worker subagents."
	title1, prompt1 := "Layout Inspector", "Inspect chat card spacing"
	title2, prompt2 := "Interaction Verifier", "Verify approval and input cards"
	comm := "Intermediate commentary between parallel subagents and compaction."
	th1Sum, th1Body := "Scanning view layout helpers", "Reading src/chat_view.go and src/theme.go for TrackScroll pin checks."
	th2Sum, th2Body := "Running port contract tests", "Verifying agentchat.Port and docs/architecture.md consistency."
	report1 := "### Layout Inspection Summary\n\n| File | Finding | Status |\n| :--- | :--- | :--- |\n| `src/chat_view.go` | `pinAutoFollow` checks `y >= maxY-2` | OK |\n| `src/theme.go` | Surface contrast tokens valid | OK |"
	report2 := "### Interaction Verification Report\n\n- Executed `go test -v ./internal/client/agentchat` (`PASS`).\n- Checked multi-step approval cards and live companion split focus."
	if isZHDemoLocale(locale) {
		thSum, thBody = "分发并行子代理任务", "启动布局巡检与交互检查两个子代理。"
		title1, prompt1 = "布局巡检代理", "检查时间线与输入栏间距"
		title2, prompt2 = "交互检查代理", "验证折叠状态与上下文记忆"
		comm = "并行子代理执行期间的中间说明文本。"
		th1Sum, th1Body = "读取时间线布局实现", "查看 src/chat_view.go 与 src/theme.go 中的自动跟随滚动逻辑。"
		th2Sum, th2Body = "运行端口契约测试", "检查 agentchat.Port 接口行为及 docs/architecture.md 说明。"
		report1 = "### 布局巡检代理报告\n\n| 检查文件 | 结论 | 状态 |\n| :--- | :--- | :--- |\n| `src/chat_view.go` | `pinAutoFollow` 仅在贴近底部且未滚动时吸附 | 正常 |\n| `src/theme.go` | 卡片边框与深浅配色对比度正常 | 正常 |"
		report2 = "### 交互检查代理报告\n\n- 已执行 `go test -v ./internal/client/agentchat`，全部测试用例通过。\n- 子代理独立伴随侧栏、会话详情列表及折叠状态保持正常。"
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thSum, thBody, 1000); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	ctrl.RunSubagents(ctx, []SubagentSpec{
		{
			ItemID:     baseID + "-s1",
			SubagentID: "worker-layout",
			AgentPath:  title1,
			Title:      title1,
			Role:       "research",
			Prompt:     prompt1,
			Model:      "fake-lite",
			Effort:     "low",
			Script: demoChildScript(d, th1Sum, th1Body, demoCommandSpec{
				Command: "sed -n '1,12p' src/chat_view.go src/theme.go",
				Cwd:     cwd,
				Lines: []string{
					"// RenderAgentTimeline keeps reasoning and tool steps in strict execution order.\n",
					"func pinAutoFollow(y, maxY float32, scrolling bool) bool { return !scrolling && y >= maxY-2 }\n",
				},
				Output: "// RenderAgentTimeline keeps reasoning and tool steps in strict execution order.\nfunc pinAutoFollow(y, maxY float32, scrolling bool) bool { return !scrolling && y >= maxY-2 }",
				Actions: []CommandAction{
					{Kind: "read", Path: "src/chat_view.go", Name: "chat_view.go"},
					{Kind: "read", Path: "src/theme.go", Name: "theme.go"},
				},
			}, nil, report1),
		},
		{
			ItemID:     baseID + "-s2",
			SubagentID: "worker-verify",
			AgentPath:  title2,
			Title:      title2,
			Role:       "verifier",
			Prompt:     prompt2,
			Model:      "fake-pro",
			Effort:     "high",
			Script: demoChildScript(d, th2Sum, th2Body, demoCommandSpec{
				Command: "go test -v ./internal/client/agentchat",
				Cwd:     cwd,
				Lines: []string{
					"=== RUN   TestProviderCatalogCapabilities\n",
					"--- PASS: TestProviderCatalogCapabilities (0.01s)\n",
				},
				Output:     "=== RUN   TestProviderCatalogCapabilities\n--- PASS: TestProviderCatalogCapabilities (0.01s)\nPASS",
				DurationMs: 920,
			}, nil, report2),
		},
	})
	if ctx.Err() != nil {
		ctrl.CompleteInterrupted()
		return
	}
	if steer, ok := ctrl.TrySteer(); ok {
		d.finishWithSteer(ctx, ctrl, steer, depth)
		return
	}

	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-comm", "commentary", comm); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	if steer, err := d.simWait(ctx, ctrl, 6); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitCompaction(baseID+"-cmp", 22400, 5800)
	if steer, err := d.simWait(ctx, ctrl, 5); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	var reply string
	if isZHDemoLocale(locale) {
		reply = fmt.Sprintf(
			"### 并发子代理与压缩摘要完成（第 %d 轮）\n\n"+
				"- **子代理**：`%s`、`%s`（均已从运行中进入完成状态）\n"+
				"- **上下文压缩**：`22.4K -> 5.8K tokens`\n"+
				"- **上一轮记忆**：`%s`",
			turnNum, title1, title2, firstNonEmptyDemo(prevPrompt, "初始对话"),
		)
	} else {
		reply = fmt.Sprintf(
			"### Parallel Subagents & Compaction Complete (Turn #%d)\n\n"+
				"- **Workers**: `%s`, `%s` (`running -> completed`)\n"+
				"- **Compaction**: `22.4K -> 5.8K tokens`\n"+
				"- **Previous turn recalled**: `%s`",
			turnNum, title1, title2, firstNonEmptyDemo(prevPrompt, "welcome"),
		)
	}
	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-msg", "", reply); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, nextStage))
	ctrl.Complete()
}

func (d *DemoSuite) scriptBackgroundTask(ctx context.Context, ctrl *TurnController, baseID, locale string, nextStage, depth int) {
	_, _, cwd := d.sessionStats(ctrl.SessionID())
	restoredFull := false
	if d.Profile() != DemoProfileFull {
		d.SetProfile(DemoProfileFull)
		restoredFull = true
	}

	sampleRoutes := []string{"/api/v1/sessions", "/api/v1/turns/stream", "/src/chat_view.go", "/src/theme.go"}
	tick := d.StreamTick()
	tickInterval := 40 * time.Millisecond
	maxTicks := 240
	if tick > 0 {
		tickInterval = max(850*time.Millisecond, tick*12)
		maxTicks = 60
	}
	if err := ctrl.StartBackgroundCommand(BackgroundCommandSpec{
		TaskID:  "bg-dev-server",
		ItemID:  baseID + "-bg-cmd",
		Command: "npm run dev -- --port 4310",
		Cwd:     cwd,
		InitialDeltas: []string{
			"\n  VITE v6.2.0  ready in 184 ms\n",
			"\n  ➜  Local:   http://localhost:4310/\n  ➜  Network: http://192.168.1.42:4310/\n",
			"[vite] hmr update /src/chat_view.go (42ms)\n",
			"GET /api/v1/sessions 200 12ms\n",
		},
		TickInterval: tickInterval,
		MaxTicks:     maxTicks,
		StopOutput:   "Stopped from UI.",
		TickFunc: func(n int, _ time.Duration) string {
			ts := time.Now().Format("15:04:05")
			target := sampleRoutes[n%len(sampleRoutes)]
			if n%2 == 0 {
				return fmt.Sprintf("[%s] [vite] hmr update %s (%dms)", ts, target, 18+n*2)
			}
			return fmt.Sprintf("[%s] GET %s 200 %dms", ts, target, 7+n)
		},
	}); err != nil {
		ctrl.Fail(err.Error())
		return
	}

	if steer, err := d.simWait(ctx, ctrl, 8); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	var reply string
	if isZHDemoLocale(locale) {
		note := ""
		if restoredFull {
			note = "\n- 已自动切回 `全量能力` 预设，以显示后台任务停止按钮。"
		}
		reply = fmt.Sprintf(
			"### 模拟常驻后台命令运行中\n\n"+
				"- **任务标识**：`bg-dev-server`（`npm run dev -- --port 4310`）%s\n"+
				"- 回合结束后，该命令步骤卡会保留 **停止** 操作；连续点击 **停止 → 确认停止** 即可测试通过 `provider.task.stop` 终止后台进程。",
			note,
		)
	} else {
		note := ""
		if restoredFull {
			note = "\n- Switched back to `Full` capability preset so background task controls are active."
		}
		reply = fmt.Sprintf(
			"### Persistent Background Command Running\n\n"+
				"- **Task ID**: `bg-dev-server` (`npm run dev -- --port 4310`)%s\n"+
				"- Click **Stop -> Confirm** on the running step card above to test two-step cancellation via `provider.task.stop`.",
			note,
		)
	}
	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-msg", "", reply); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, nextStage))
	ctrl.Complete()
}

func (d *DemoSuite) scriptAlertsAndError(ctx context.Context, ctrl *TurnController, baseID, locale string, depth int) {
	_, _, cwd := d.sessionStats(ctrl.SessionID())
	thSum, thBody := "Checking sandbox quota", "Querying quota and account verification status."
	warnMsg := "Simulated usage warning: 82% of sandbox turn quota used."
	errMsg := "Simulated verification required: send any follow-up message to recover cleanly."
	if isZHDemoLocale(locale) {
		thSum, thBody = "检查沙盒配额状态", "请求配额与账号状态接口。"
		warnMsg = "模拟用量提醒：当前沙盒额度已使用 82%。"
		errMsg = "模拟需要账号验证：发送任意下一条消息即可自动清除错误横幅并恢复正常多轮对话。"
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thSum, thBody, 950); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	probeID := baseID + "-probe"
	ctrl.EmitCommand(CommandEvent{
		ItemID: probeID, Command: "curl -i https://api.sandbox.local/v1/quota", Cwd: cwd, Status: "running",
	})
	if steer, err := d.simWait(ctx, ctrl, 8); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	probeOut := "HTTP/2 429 Too Many Requests\nx-ratelimit-remaining: 0\n"
	ctrl.EmitCommandOutputDelta(probeID, probeOut)
	if steer, err := d.simWait(ctx, ctrl, 6); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	exitOne := int32(1)
	ctrl.EmitCommand(CommandEvent{
		ItemID: probeID, Command: "curl -i https://api.sandbox.local/v1/quota", Cwd: cwd,
		Output: probeOut, ExitCode: &exitOne, Status: "failed", DurationMs: 1050,
	})
	if steer, err := d.simWait(ctx, ctrl, 5); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	ctrl.Emit(RateLimitWarningEvent{
		SessionID:  ctrl.SessionID(),
		TurnID:     ctrl.TurnID(),
		WarningKey: "sandbox-limit-warning",
		Message:    warnMsg,
		ResetAt:    "21:00",
	})
	if steer, err := d.simWait(ctx, ctrl, 8); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.FailWithAction(errMsg, "https://accounts.google.com/signin/continue?sarp=1")
}

func (d *DemoSuite) scriptSwitchCapabilities(ctx context.Context, ctrl *TurnController, baseID, target, locale string, depth int) {
	d.sessionStats(ctrl.SessionID())
	thSum, thBody := "Switching capability preset", "Updating composer controls and slash menu live."
	if isZHDemoLocale(locale) {
		thSum, thBody = "切换引擎能力预设", "实时更新模型参数开关与斜杠菜单。"
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thSum, thBody, 850); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	d.SetProfile(target)
	if steer, err := d.simWait(ctx, ctrl, 4); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	var msg string
	if isZHDemoLocale(locale) {
		msg = fmt.Sprintf(
			"### 引擎能力预设已切换为 `%s`\n\n"+
				"| 检查入口 | `Full` 全量预设 | `Basic` 基础预设 |\n| :--- | :--- | :--- |\n"+
				"| 输入栏模型弹窗 | 显示 `1M`、`Thinking`、`Ultracode`、`Fast` | 仅保留基础模型与推理强度 |\n"+
				"| 斜杠 `/` 菜单 | 显示 `/compact` 与 `/review` | 隐藏 `/compact` 与 `/review` |\n\n"+
				"> 随时发送 **“切换基础能力”** 或 **“恢复全量能力”** 都能实时改写这些能力位。",
			target,
		)
	} else {
		msg = fmt.Sprintf(
			"### Sandbox Capabilities Switched to `%s`\n\n"+
				"| Surface | `Full` Preset | `Basic` Preset |\n| :--- | :--- | :--- |\n"+
				"| Composer model popover | Shows `1M`, `Thinking`, `Ultracode`, `Fast` | Basic model & effort only |\n"+
				"| Slash `/` menu | Includes `/compact` & `/review` | Hides `/compact` & `/review` |\n\n"+
				"> Say **\"switch to basic capabilities\"** or **\"switch to full capabilities\"** anytime.",
			target,
		)
	}
	if steer, err := d.streamMarkdown(ctx, ctrl, baseID+"-msg", "", msg); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, 11))
	ctrl.Complete()
}
