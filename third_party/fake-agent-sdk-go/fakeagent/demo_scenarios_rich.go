package fakeagent

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

func (d *DemoSuite) scriptProposedPlan(ctx context.Context, ctrl *TurnController, baseID, locale string, nextStage, depth int) {
	_, _, _ = d.sessionStats(ctrl.SessionID())
	thSum, thBody := "Drafting proposed rollout plan", "Structuring multi-step changes and test checkpoints."
	runningPlan := "# Proposed Plan: Decoupled Chat UI\n\nPreparing rollout steps..."
	fullPlan := "# Proposed Plan: Decoupled Chat UI\n\n" +
		"Switch every UI panel onto `agentchat.Port` and `ProviderCapabilities`.\n\n" +
		"## Implementation Steps\n" +
		"- [x] Remove hardcoded engine-name checks from capability gates\n" +
		"- [x] Route turn start, attach, steer, interrupt, and compact via `agentchat.Port`\n" +
		"- [x] Add `SupportedRuntimeModes` so the `Auto` sandbox mode follows declared support\n" +
		"- [ ] Exercise Proposed Plan cards with >10 lines and expand toggle\n" +
		"- [ ] Exercise dynamic `mcpElicitation` schema forms and OAuth prompt banner\n" +
		"- [ ] Verify `image_view` workspace thumbnails and `Citations` popovers\n\n" +
		"## Verification\n" +
		"1. Run `go vet`, `archlint`, and `internal/agentsvc/fake` tests.\n" +
		"2. Inspect rendered desktop light/dark PNG frames under `KONG_RENDER_DIR`."
	if isZHDemoLocale(locale) {
		thSum, thBody = "整理实施计划卡片", "拆分改造阶段、验证命令与能力开关。"
		runningPlan = "# 实施方案：对话面板解耦与 Fake Agent 对接\n\n正在生成方案详情..."
		fullPlan = "# 实施方案：对话面板解耦与 Fake Agent 对接\n\n" +
			"将对话发送与交互指令统一接到 `agentchat.Port`，并让界面开关只读取能力声明。\n\n" +
			"## 执行清单\n" +
			"- [x] 清理子代理停止、思考开关、权限档位与默认模型展示中的引擎名分支\n" +
			"- [x] 统一通过 `agentchat.Port` 与 `kongd` 收发 Fake Agent 会话请求\n" +
			"- [x] 在 `ProviderStatusSnapshot` 中下发 `SupportedRuntimeModes`\n" +
			"- [ ] 生成超过 10 行的 Proposed Plan 交付卡，检查展开/复制交互\n" +
			"- [ ] 弹出 `mcpElicitation` 动态表单与外部 MCP OAuth 授权提示条\n" +
			"- [ ] 渲染 `image_view` 缩略图与 `Citations` 来源引用气泡\n\n" +
			"## 验证方式\n" +
			"1. 执行 `go vet`、`archlint` 与 `internal/agentsvc/fake` 单测。\n" +
			"2. 检查渲染截图中的方案卡、弹窗控件与引用浮层。"
	}

	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thSum, thBody, 900); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	planID := baseID + "-plan"
	ctrl.EmitProposedPlan(planID, runningPlan, "running")
	if steer, err := d.simWait(ctx, ctrl, 10); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	ctrl.EmitProposedPlan(planID, fullPlan, "completed")
	if steer, err := d.simWait(ctx, ctrl, 3); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	ctrl.EmitTokenUsage(2600, 310, 800, 200000)
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, nextStage))
	ctrl.Complete()
}

func demoMCPElicitationFields(locale string) (reason string, fields []ElicitationField) {
	if isZHDemoLocale(locale) {
		return "请填写 Linear MCP 工单同步配置，提交后继续当前回合。", []ElicitationField{
			{
				Name:        "team",
				Title:       "目标团队",
				Description: "选择同步工单写入的 Linear 团队",
				Type:        "string",
				Required:    true,
				Options: []ElicitationOption{
					{Value: "KONG", Label: "Kong Core"},
					{Value: "UI", Label: "Desktop UI"},
				},
			},
			{
				Name:        "environment",
				Title:       "环境标识",
				Description: "填写运行环境名称（例如 staging 或 prod）",
				Type:        "string",
				Required:    true,
			},
			{
				Name:        "notify_watchers",
				Title:       "通知关注者",
				Description: "是否在状态变更后推送通知",
				Type:        "boolean",
			},
			{
				Name:        "scopes",
				Title:       "授权权限范围",
				Description: "勾选允许访问的 MCP 能力（可多选）",
				Type:        "array",
				Options: []ElicitationOption{
					{Value: "issues:read", Label: "读取工单"},
					{Value: "comments:write", Label: "写入评论"},
				},
			},
		}
	}
	return "Provide Linear MCP sync parameters to continue this turn.", []ElicitationField{
		{
			Name:        "team",
			Title:       "Target Team",
			Description: "Choose the destination Linear workspace team",
			Type:        "string",
			Required:    true,
			Options: []ElicitationOption{
				{Value: "KONG", Label: "Kong Core"},
				{Value: "UI", Label: "Desktop UI"},
			},
		},
		{
			Name:        "environment",
			Title:       "Environment",
			Description: "Deployment target (e.g. staging or prod)",
			Type:        "string",
			Required:    true,
		},
		{
			Name:        "notify_watchers",
			Title:       "Notify Watchers",
			Description: "Send updates after sync completes",
			Type:        "boolean",
		},
		{
			Name:        "scopes",
			Title:       "Permission Scopes",
			Description: "Select MCP capabilities to grant",
			Type:        "array",
			Options: []ElicitationOption{
				{Value: "issues:read", Label: "Issues Read"},
				{Value: "comments:write", Label: "Comments Write"},
			},
		},
	}
}

func (d *DemoSuite) scriptMCPElicitation(ctx context.Context, ctrl *TurnController, baseID, locale string, nextStage, depth int) {
	d.sessionStats(ctrl.SessionID())
	thSum, thBody := "Checking MCP connection and schema", "Opening mcpElicitation form first, then prompting linear OAuth sign-in after submission."
	mcpOut := `{"server":"linear","status":"auth_required"}`
	if isZHDemoLocale(locale) {
		thSum, thBody = "检查 MCP 连接与表单参数", "先弹出 mcpElicitation 动态表单，提交后再显示 linear OAuth 授权提示条。"
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thSum, thBody, 900); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	if steer, err := d.runMCPTool(ctx, ctrl, MCPToolEvent{
		ItemID: baseID + "-mcp", Server: "linear", Tool: "list_teams", Query: `{"workspace":"kong"}`, Output: mcpOut, DurationMs: 640,
	}); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	reason, fields := demoMCPElicitationFields(locale)
	dec, err := ctrl.RequestInteraction(ctx, InteractionRequest{
		ID:                baseID + "-elicit",
		Kind:              InteractionMCPElicitation,
		ItemID:            baseID + "-mcp",
		ServerName:        "linear",
		ElicitationMode:   "form",
		ElicitationURL:    "https://linear.app/settings/api",
		Reason:            reason,
		ElicitationFields: fields,
	})
	if err != nil {
		ctrl.CompleteInterrupted()
		return
	}
	if dec.SteerInput != nil {
		d.finishWithSteer(ctx, ctrl, *dec.SteerInput, depth)
		return
	}
	ctrl.EmitMCPAuthRequired("linear")
	if steer, wErr := d.simWait(ctx, ctrl, 4); wErr != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	teamVal := strings.Join(dec.Answers["team"], ", ")
	envVal := strings.Join(dec.Answers["environment"], ", ")
	notifyVal := strings.Join(dec.Answers["notify_watchers"], ", ")
	scopesVal := strings.Join(dec.Answers["scopes"], ", ")
	var reply string
	if isZHDemoLocale(locale) {
		reply = fmt.Sprintf(
			"### MCP OAuth 提示与动态表单已完成\n\n"+
				"| 字段 | 提交内容 |\n| :--- | :--- |\n"+
				"| 交互动作 | `%s` |\n"+
				"| `team` / `environment` | `%s` / `%s` |\n"+
				"| `notify_watchers` / `scopes` | `%s` / `%s` |\n\n"+
				"> 输入框上方已挂载 **`linear` OAuth 认证横幅**：点击 **认证** 会调用 `provider.mcp.authenticate` 并展开回调输入栏。",
			OutcomeForDecision(InteractionMCPElicitation, dec), firstNonEmptyDemo(teamVal, "-"), firstNonEmptyDemo(envVal, "-"),
			firstNonEmptyDemo(notifyVal, "-"), firstNonEmptyDemo(scopesVal, "-"),
		)
	} else {
		reply = fmt.Sprintf(
			"### MCP OAuth Banner & Elicitation Complete\n\n"+
				"| Field | Submitted Value |\n| :--- | :--- |\n"+
				"| Action | `%s` |\n"+
				"| `team` / `environment` | `%s` / `%s` |\n"+
				"| `notify_watchers` / `scopes` | `%s` / `%s` |\n\n"+
				"> Notice the **`linear` OAuth banner** above the composer: clicking **Authenticate** exercises `provider.mcp.authenticate` and reveals the callback URL input.",
			OutcomeForDecision(InteractionMCPElicitation, dec), firstNonEmptyDemo(teamVal, "-"), firstNonEmptyDemo(envVal, "-"),
			firstNonEmptyDemo(notifyVal, "-"), firstNonEmptyDemo(scopesVal, "-"),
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

func (d *DemoSuite) scriptMediaAndCitations(ctx context.Context, ctrl *TurnController, baseID, locale string, nextStage, depth int) {
	d.sessionStats(ctrl.SessionID())
	thSum, thBody := "Inspecting preview image and source references", "Loading ui-preview.png thumbnail and preparing memory citations."
	if isZHDemoLocale(locale) {
		thSum, thBody = "读取界面预览图并整理引用来源", "从隔离资源目录加载 ui-preview.png 缩略图，并附带源码与文档行号引用。"
	}
	if steer, err := d.streamThought(ctx, ctrl, baseID+"-th", thSum, thBody, 850); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	assetsRoot := d.ensureDemoAssets()
	previewAbs := filepath.Join(assetsRoot, "assets", "ui-preview.png")
	ctrl.EmitImageView(baseID+"-img", previewAbs, "running")
	if steer, err := d.simWait(ctx, ctrl, 9); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitImageView(baseID+"-img", previewAbs, "completed")
	if steer, err := d.simWait(ctx, ctrl, 4); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}

	citations := []CitationEntry{
		{Path: "docs/architecture.md", LineStart: 3, LineEnd: 6, Note: "Port boundary & capabilities"},
		{Path: "src/chat_view.go", LineStart: 3, LineEnd: 6, Note: "Chronological step renderer"},
	}
	var body string
	if isZHDemoLocale(locale) {
		citations[0].Note = "端口边界与能力开关说明"
		citations[1].Note = "按时间顺序渲染步骤与自动跟随滚动"
		body = fmt.Sprintf(
			"### 预览图缩略图与源码引用已就绪\n\n"+
				"- **图片缩略图卡片 (`image_view`)**：已从隔离演示目录加载 [`ui-preview.png`](file://%s)（`160x100` PNG）；不改动项目工作区文件。可点击上方步骤摘要展开并点击缩略图打开大图预览。\n"+
				"- **引用来源气泡 (`Citations`)**：点击下方 **`2 处引用`** 胶囊，可通过 `agent.memory_citations.read` 实时读取示例源码片段。",
			filepath.ToSlash(previewAbs),
		)
	} else {
		body = fmt.Sprintf(
			"### Inline Image Preview & Citations Ready\n\n"+
				"- **Thumbnail card (`image_view`)**: Loaded [`ui-preview.png`](file://%s) (`160x100` PNG) from isolated demo storage without writing into your project directory.\n"+
				"- **Source citations (`Citations`)**: Click the **`2 citations`** pill below to read excerpts via `agent.memory_citations.read`.",
			filepath.ToSlash(previewAbs),
		)
	}
	if steer, err := d.streamMarkdownWithCitations(ctx, ctrl, baseID+"-msg", "", body, citations); err != nil {
		ctrl.CompleteInterrupted()
		return
	} else if steer != nil {
		d.finishWithSteer(ctx, ctrl, *steer, depth)
		return
	}
	ctrl.EmitTokenUsage(3100, 290, 900, 200000)
	ctrl.EmitPromptSuggestion(demoStageSuggestion(locale, nextStage))
	ctrl.Complete()
}
