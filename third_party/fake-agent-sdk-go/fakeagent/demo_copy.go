package fakeagent

import (
	"fmt"
	"strings"
)

// NormalizeDemoLocale normalizes caller locales into either "zh-Hans" or "en".
func NormalizeDemoLocale(locale string) string {
	lower := strings.ToLower(strings.TrimSpace(locale))
	if strings.HasPrefix(lower, "zh") {
		return "zh-Hans"
	}
	return "en"
}

func isZHDemoLocale(locale string) bool {
	return NormalizeDemoLocale(locale) == "zh-Hans"
}

// DemoSlashCommands returns localized /demo-* slash commands exposed by DemoSuite.
func DemoSlashCommands(locale string) []SlashCommand {
	if isZHDemoLocale(locale) {
		return []SlashCommand{
			{Name: "demo-all", Description: "展示思考、工具、子代理与富文本格式总览"},
			{Name: "demo-interleave", Description: "演示思考块与单工具卡片按时间穿插"},
			{Name: "demo-question", Description: "打开多步选择题卡片并切换能力预设"},
			{Name: "demo-approve", Description: "打开命令执行与文件修改 Diff 审批卡"},
			{Name: "demo-subagents", Description: "演示并行子代理卡片与上下文压缩"},
			{Name: "demo-slow", Description: "20 段慢速流式输出（测试滚动跟随、插话与停止）"},
			{Name: "demo-bg", Description: "启动带实时日志流的常驻后台任务（测试停止）"},
			{Name: "demo-alerts", Description: "触发会话警告提示条与失败错误横幅"},
			{Name: "demo-plan", Description: "生成可展开的 Proposed Plan 交付方案卡"},
			{Name: "demo-mcp", Description: "触发 MCP OAuth 授权横幅与动态 Elicitation 表单"},
			{Name: "demo-media", Description: "展示 image_view 缩略图与 Citations 引用气泡"},
			{Name: "demo-caps-basic", Description: "切换为基础能力（隐藏 1M、Auto 权限与扩展命令）"},
			{Name: "demo-caps-full", Description: "恢复全量能力（开启全部模型参数与斜杠命令）"},
		}
	}
	return []SlashCommand{
		{Name: "demo-all", Description: "Overview of thoughts, tools, subagents & rich Markdown"},
		{Name: "demo-interleave", Description: "Chronological thought and single-tool card interleaving"},
		{Name: "demo-question", Description: "Multi-step AskUserQuestion card & live capability switch"},
		{Name: "demo-approve", Description: "Blocking command execution & file diff approval cards"},
		{Name: "demo-subagents", Description: "Parallel subagent cards & context compaction summary"},
		{Name: "demo-slow", Description: "20-segment paced stream for scroll, steer & interrupt"},
		{Name: "demo-bg", Description: "Persistent background command with live logs & stop"},
		{Name: "demo-alerts", Description: "Session warning strip & turn error banner"},
		{Name: "demo-plan", Description: "Expandable Proposed Plan deliverable card"},
		{Name: "demo-mcp", Description: "MCP OAuth prompt banner & dynamic elicitation form"},
		{Name: "demo-media", Description: "Inline image_view thumbnail & Citations memory pill"},
		{Name: "demo-caps-basic", Description: "Switch to Basic capabilities (hide 1M, Auto & optional commands)"},
		{Name: "demo-caps-full", Description: "Restore Full capabilities (enable all options & commands)"},
	}
}

func demoStageSuggestion(locale string, nextStage int) string {
	zh := isZHDemoLocale(locale)
	switch nextStage {
	case 1:
		if zh {
			return "开始按顺序测试全部交互"
		}
		return "Start walkthrough"
	case 2:
		if zh {
			return "继续：打开多步提问卡并切换能力"
		}
		return "Next: AskUserQuestion & switch capabilities"
	case 3:
		if zh {
			return "继续：测试命令与文件审批弹窗"
		}
		return "Next: test command & diff approvals"
	case 4:
		if zh {
			return "继续：展示并发子代理与压缩摘要"
		}
		return "Next: parallel subagents & compaction"
	case 5:
		if zh {
			return "继续：慢速流式输出（测试滚动、插话与停止）"
		}
		return "Next: slow stream for scroll, steer & stop"
	case 6:
		if zh {
			return "继续：测试常驻后台任务与两步停止"
		}
		return "Next: persistent background task & stop"
	case 7:
		if zh {
			return "继续：触发额度警告条与错误横幅"
		}
		return "Next: quota warning & error banner"
	case 8:
		if zh {
			return "继续：生成 Proposed Plan 可展开方案卡"
		}
		return "Next: Proposed Plan deliverable card"
	case 9:
		if zh {
			return "继续：测试 MCP OAuth 授权与动态表单"
		}
		return "Next: MCP OAuth & elicitation form"
	case 10:
		if zh {
			return "继续：展示图片缩略图与引用来源气泡"
		}
		return "Next: image_view thumbnail & Citations pill"
	default:
		if zh {
			return "聊聊这轮带上的上下文参数，或切换基础能力"
		}
		return "Check active context, @ mentions, or switch to basic capabilities"
	}
}

func demoSlowStreamChunks(locale string) []string {
	if isZHDemoLocale(locale) {
		return []string{
			"### 流式排版与滚动跟随巡检\n\n",
			"> **当前处于慢速分段流**：你可以向上滚动测试离开底部不强拉，直接输入消息插话或排队，或按 <kbd>Esc</kbd> 随时中止生成。\n\n",
			"#### 1. 交互检查清单\n\n",
			"- [x] 贴近底部且未主动滑动时自动跟随新内容\n",
			"- [x] 滚轮或触控板上滑离开底部后保持当前阅读位置\n",
			"- [ ] 生成中途发送文字即可触发中途转向（Steer）或排队\n\n",
			"#### 2. 富文本内联语义与视觉标签\n\n",
			"- **色卡与渐变**：`#2563eb`、`#10b981`、`linear-gradient(135deg, #2563eb, #8b5cf6)`\n",
			"- **快捷键徽章**：按 <kbd>⌘</kbd>+<kbd>Enter</kbd> 发送，或按 <kbd>⌘K</kbd> 呼出全局搜索\n",
			"- **接口状态徽章**：`GET /api/v1/sessions` → `200 OK` · `POST /api/v1/turns/steer` → `202 Accepted`\n",
			"- **时间与定时**：`2026-11-28T09:30:00+08:00` · `*/15 * * * *`\n\n",
			"#### 3. 代码块与自动跟随判断\n\n```go\n",
			"func shouldPinBottom(scrollY, maxY float32, scrolling bool) bool {\n",
			"    if scrolling {\n        return false\n    }\n",
			"    return scrollY >= maxY-2\n}\n```\n\n",
			"#### 4. 分层职责对照表\n\n",
			"| 层级 | 所属模块 | 职责说明 |\n",
			"| :--- | :--- | :--- |\n",
			"| UI 渲染层 | `package main` + `agentchat` | 消费标准时间线事件与能力开关渲染界面 |\n",
			"| Fake Agent Runtime | `fake-agent-sdk-go/fakeagent` | 驱动生命周期事件、后台任务、子代理与示例剧本 |\n\n",
			"---\n\n20 段结构化流式输出已完成；随时可以继续提问，或再发送 **“慢点输出”** 复测。",
		}
	}
	return []string{
		"### Live Streaming & Scroll Inspection\n\n",
		"> **Slow paced emission active**: scroll up to verify unpin stability, type a follow-up to test steer or queue, or press <kbd>Esc</kbd> to interrupt.\n\n",
		"#### 1. Interactive Checklist\n\n",
		"- [x] Auto-follow pins near the bottom while not actively scrolling\n",
		"- [x] Wheel or trackpad upward swipe detaches cleanly without fighting scroll\n",
		"- [ ] Sending a follow-up mid-turn triggers live steer redirect or queued execution\n\n",
		"#### 2. Rich Inline Markdown Tokens\n\n",
		"- **Color & gradient swatches**: `#2563eb`, `#10b981`, `linear-gradient(135deg, #2563eb, #8b5cf6)`\n",
		"- **Keycaps**: Press <kbd>⌘</kbd>+<kbd>Enter</kbd> to submit, or <kbd>⌘K</kbd> for quick navigation\n",
		"- **HTTP badges**: `GET /api/v1/sessions` -> `200 OK`, `POST /api/v1/turns/steer` -> `202 Accepted`\n",
		"- **Timestamp & cron**: `2026-11-28T09:30:00+08:00` · `*/15 * * * *`\n\n",
		"#### 3. Fenced Code & Auto-Follow Guard\n\n```go\n",
		"func shouldPinBottom(scrollY, maxY float32, scrolling bool) bool {\n",
		"    if scrolling {\n        return false\n    }\n",
		"    return scrollY >= maxY-2\n}\n```\n\n",
		"#### 4. Architecture Layer Summary\n\n",
		"| Layer | Package | Responsibility |\n",
		"| :--- | :--- | :--- |\n",
		"| Chat UI | `package main` + `agentchat` | Render standard timeline cards & capability controls |\n",
		"| Fake Agent Runtime | `fake-agent-sdk-go/fakeagent` | Drive lifecycle events, background tasks, subagents & demo suite |\n\n",
		"---\n\nFinished streaming all 20 structured segments cleanly; send any prompt to continue.",
	}
}

type demoOverviewCopy struct {
	thoughtInspectSummary string
	thoughtInspectBody    string
	thoughtSummary2       string
	thoughtBody2          string
	mcpOutput             string
	webOutput             string
	planText              string
	subagentAuditTitle    string
	subagentAuditPrompt   string
	subagentAuditResult   string
	commentaryText        string
	overviewMarkdown      string
}

func getDemoOverviewCopy(locale string, turnNum int, nextPromptHint, extraTokens string) demoOverviewCopy {
	if isZHDemoLocale(locale) {
		return demoOverviewCopy{
			thoughtInspectSummary: "梳理当前时间线与工具顺序",
			thoughtInspectBody:    "检查 **思考块与工具穿插顺序**、单个工具直接渲染卡片，以及表格、代码块与流式图排版。",
			thoughtSummary2:       "整理本轮展示内容",
			thoughtBody2:          "已确认「思考 → 单命令 → 思考」交错顺序，接下来输出结构化总览并附带下一步操作建议。",
			mcpOutput:             "已确认 TrackScroll 仅在贴近底部且未主动滑动时自动跟随。",
			webOutput:             "已读取本地调试文档片段。",
			planText:              "1. 验证思考与工具按时间交错展示\n2. 在对话内弹出提问卡并切换能力预设\n3. 验证审批弹窗、慢速流插话、常驻后台与告警恢复",
			subagentAuditTitle:    "界面布局巡检",
			subagentAuditPrompt:   "检查步骤卡片间距与折叠状态",
			subagentAuditResult:   "卡片间距、换行与折叠状态正常。",
			commentaryText:        "中间说明消息（commentary）：用来确认非最终正文流也会按顺序插在工具卡片之间。",
			overviewMarkdown: fmt.Sprintf(
				"### 第 %d 轮 · 时间线与富文本总览\n\n"+
					"> 本轮一次展示了思考折叠块、单个工具卡、Diff 修改、MCP、搜索、计划、子代理与压缩摘要。\n\n"+
					"| 界面模块 | 状态 | 建议尝试的话 |\n| :--- | :--- | :--- |\n"+
					"| 思考 + 工具穿插 + 压缩 | 已渲染 | **“继续”** / **“审批”** / **“慢点输出”** |\n"+
					"| 能力动态切换 | 就绪 | **“切换基础能力”** / **“恢复全量能力”** |\n\n"+
					"#### 富文本组件检查\n\n"+
					"- **色卡与渐变**：`#10a37f`、`linear-gradient(135deg, #10a37f, #6c63ff)`\n"+
					"- **快捷键与状态**：<kbd>⌘K</kbd> · `GET /api/v1/sessions` → `200 OK` · `*/5 * * * *`\n\n"+
					"```mermaid\nflowchart LR\n  UI[纯 UI 渲染层] --> Port[agentchat 端口]\n  Port --> SDK[Fake SDK 剧本]\n```\n\n"+
					"```go\nctrl.StepDelay(ctx, tick)\n```%s\n\n"+
					"直接回复 **“继续”**（或点上方建议 `%s`）即可进入多步提问与能力切换。",
				turnNum, extraTokens, nextPromptHint,
			),
		}
	}
	return demoOverviewCopy{
		thoughtInspectSummary: "Inspect timeline & tool order",
		thoughtInspectBody:    "Checking **chronological interleaving**, flat single-tool cards, and structured Markdown blocks.",
		thoughtSummary2:       "Prepare turn summary",
		thoughtBody2:          "Verified Thought -> single Command -> Thought ordering before rendering the overview reply.",
		mcpOutput:             "Verified TrackScroll auto-follow pins only near MaxY when not scrolling.",
		webOutput:             "Matched local sandbox notes.",
		planText:              "1. Verify thought/tool interleaving\n2. Switch capability preset in chat via AskUserQuestion\n3. Exercise approvals, slow steer, background stop & alert recovery",
		subagentAuditTitle:    "Layout Verifier",
		subagentAuditPrompt:   "Inspect step cards and collapse controls",
		subagentAuditResult:   "Card spacing and independent collapse toggles look clean.",
		commentaryText:        "Intermediate commentary update placed inline before the final summary.",
		overviewMarkdown: fmt.Sprintf(
			"### Turn #%d · Timeline & Surface Overview\n\n"+
				"> Showcases chronological thinking, single-tool card, diff, MCP, search, plan, subagent, and compaction cards.\n\n"+
				"| Surface | Status | Try saying in chat |\n| :--- | :--- | :--- |\n"+
				"| Thought + tools + compaction | Rendered | `\"Next\"` / `\"approvals\"` / `\"slow stream\"` |\n"+
				"| Live capability switching | Ready | `\"switch to basic capabilities\"` |\n\n"+
				"#### Rich Token Preview\n\n"+
				"- **Swatches & gradients**: `#10a37f`, `linear-gradient(135deg, #10a37f, #6c63ff)`\n"+
				"- **Keycap, HTTP & cron**: <kbd>⌘K</kbd> · `GET /api/v1/sessions` -> `200 OK` · `*/5 * * * *`\n\n"+
				"```mermaid\nflowchart LR\n  UI[Chat UI] --> Port[agentchat Port]\n  Port --> SDK[Fake SDK]\n```\n\n"+
				"```go\nctrl.StepDelay(ctx, tick)\n```%s\n\n"+
				"Send **\"Next\"** (or click `%s`) to enter `AskUserQuestion` & live capability switching.",
			turnNum, extraTokens, nextPromptHint,
		),
	}
}

func demoCapabilitiesQuestions(locale string) []Question {
	if isZHDemoLocale(locale) {
		return []Question{
			{
				ID:       "capability_mode",
				Header:   "引擎能力预设",
				Question: "选择这轮要切换测试的引擎能力预设：",
				IsOther:  true,
				Options: []QuestionOption{
					{Label: "基础能力", Description: "隐藏 1M、Thinking、Fast、/compact 与 /review，测试受限输入栏与斜杠菜单"},
					{Label: "全量能力", Description: "开放全部扩展能力开关（1M、Thinking、Ultracode、Fast、/compact 等）"},
				},
			},
			{
				ID:            "focus",
				Header:        "重点测试项（可选）",
				Question:      "接下来想重点关注哪些交互？",
				IsMultiSelect: true,
				Optional:      true,
				Options: []QuestionOption{
					{Label: "命令与文件审批", Description: "测试阻塞式允许/拒绝与单次/会话作用域"},
					{Label: "流式滚动与插话", Description: "测试滚轮上滑脱离底部、队列与中途改向"},
					{Label: "子代理与后台任务", Description: "测试并发子代理与两步停止常驻任务"},
				},
			},
		}
	}
	return []Question{
		{
			ID:       "capability_mode",
			Header:   "Capability Preset",
			Question: "Choose the capability preset to apply live in this conversation:",
			IsOther:  true,
			Options: []QuestionOption{
				{Label: "Basic capabilities", Description: "Hide 1M, Thinking, Fast, /compact & /review to test capability-driven UI"},
				{Label: "Full capabilities", Description: "Enable all toggles (1M, Thinking, Ultracode, Fast, /compact, /review)"},
			},
		},
		{
			ID:            "focus",
			Header:        "Focus Areas (Optional)",
			Question:      "Which interactions would you like to inspect next?",
			IsMultiSelect: true,
			Optional:      true,
			Options: []QuestionOption{
				{Label: "Approvals", Description: "Blocking command execution & file diff dialogs"},
				{Label: "Streaming & Steer", Description: "Auto-follow unpin, mid-turn steer & queue"},
				{Label: "Subagents & Background", Description: "Parallel workers & two-step background stop"},
			},
		},
	}
}
