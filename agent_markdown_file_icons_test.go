package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestAgentMarkdownFileIconsTableAndProseCraft(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.collapsed = true
	a.prefs.Notifications.Working.Enabled = false
	a.prefs.Notifications.Done.Enabled = false
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "T3 Code Session Switch Analysis", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	// Verify file link icon + color helpers directly across common languages and web URLs.
	p := a.themePalette(false, kit.Colors(false))
	for _, sample := range []string{
		filepath.Join(h.repoDir, "Orchestrator.ts"),
		filepath.Join(h.repoDir, "history_paging.go"),
		filepath.Join(h.repoDir, "README.md"),
	} {
		if _, ok := kit.MarkdownFileLinkIcon("file://"+sample, h.repoDir, 14, false, p); !ok {
			t.Fatalf("expected file link icon for %q", sample)
		}
		if col, ok := kit.MarkdownFileLinkColor("file://"+sample, h.repoDir, false, p); !ok || col.A == 0 {
			t.Fatalf("expected calm ink link color for %q, got ok=%v col=%+v", sample, ok, col)
		}
	}
	if _, ok := kit.MarkdownFileLinkIcon("https://example.com/docs", h.repoDir, 14, false, p); ok {
		t.Fatal("web URL must not get a local file link icon")
	}
	if _, ok := kit.MarkdownFileLinkColor("https://example.com/docs", h.repoDir, false, p); ok {
		t.Fatal("web URL must keep Theme.Link accent color")
	}

	orchTS := "file://" + filepath.Join(h.repoDir, "Orchestrator.ts")
	switchTS := "file://" + filepath.Join(h.repoDir, "ProviderSwitchService.ts")
	policyTS := "file://" + filepath.Join(h.repoDir, "ProviderSessionTransitionPolicy.ts")
	handoffTS := "file://" + filepath.Join(h.repoDir, "ContextHandoffService.ts")
	modelTS := "file://" + filepath.Join(h.repoDir, "modelSwitch.ts")
	agUI := "file://" + filepath.Join(h.repoDir, "antigravity_settings_ui.go")
	histGo := "file://" + filepath.Join(h.repoDir, "history_paging.go")
	opsGo := "file://" + filepath.Join(h.repoDir, "thread_ops.go")
	crossGo := "file://" + filepath.Join(h.repoDir, "cross_agent_handoff.go")
	budgetGo := "file://" + filepath.Join(h.repoDir, "handoff_budget.go")
	switchGo := "file://" + filepath.Join(h.repoDir, "switch.go")
	schedGo := "file://" + filepath.Join(h.repoDir, "scheduler_runtime.go")
	integGo := "file://" + filepath.Join(h.repoDir, "scheduling_integration_test.go")

	md1 := "### 结论\n\n" +
		"**T3 Code 真正支持在同一个 Thread (Session) 内原地切换 Agent，并在来回切换时保留统一时间线与上下文。**\n" +
		"Kong 目前是“前端直接挡掉、后端半成品”：UI 层在已有消息的 Session 里切换 Agent 时会直接跳去新建空草稿；后端虽然照着 T3 Code 写了 4 态切换状态机（`ProviderSwitchService`），但在统一时间线存储、上下文交接方式、切回旧 Agent 的增量同步、历史加载、后台任务防护上都存在明显断层。\n\n" +
		"---\n\n" +
		"### 一、T3 Code 如何在同一个 Thread 内切换 Agent\n\n" +
		"1. **配置切换（两阶段，不建新 Thread）**\n" +
		"   UI 发送 `thread.model-selection.set` / `provider.switch`，[Orchestrator.ts](" + orchTS + ") 调用 [ProviderSwitchService.ts](" + switchTS + ") 和 [ProviderSessionTransitionPolicy.ts](" + policyTS + ") 规划转移（`reuse` / `switch_model_in_session` / `restart_and_resume` / `create_with_handoff` / `reject`）：\n" +
		"   - 先拦截运行中的 Turn（报 `OrchestratorProviderSelectionBusyError`）以及旧会话仍在跑的后台子代理/命令（`sessionHasBackgroundWork`）。\n" +
		"   - 仅更新 `thread.modelSelection` 并释放需要关闭的旧 `providerSession`，不创建新 Thread。\n" +
		"2. **下一次发消息时才真正切换与交接**\n" +
		"   发消息时，[Orchestrator.ts](" + orchTS + ") 发现 `activeProviderThread.providerInstanceId !== modelSelection.instanceId`，在同一个 App Thread 下创建或复用目标的 `providerThread`（一个 App Thread 拥有多条 `providerThreads`，所有消息/工具/切换事件都统一落盘到 EventStore + ProjectionStore）。\n" +
		"3. **区分“首次切入”与“切回旧 Agent”的精确交接**\n" +
		"   [Orchestrator.ts](" + orchTS + ") 通过 `lastDeliveredRunForProviderThread` 计算目标 Agent 上次看到的是哪一轮：\n" +
		"   - **首次切入（无目标 native thread）**：用 `full_thread_summary`，按 token 预算打包历史对话（[ContextHandoffService.ts](" + handoffTS + ")），超预算的项保留 `itemId`，提示模型按需用 `t3_thread_read` 翻查。\n" +
		"   - **切回曾经用过的 Agent（A → B → A）**：复用 A 的旧 native thread，只用 `delta_since_target_last_seen` 补充 B 期间新增的轮次，不重复塞全量历史。\n" +
		"4. **交付幂等与时间线显式展示**\n" +
		"   `ContextHandoffDelivery.ts` 记录每条 handoff 在对应 `nativeThreadId` 上的交付状态（`pending` / `injected` / `inline`），支持原生历史注入或 inline 注入，避免重试重复塞入；时间线上会渲染专门的 `handoff` / `modelSwitch` 分隔项（[modelSwitch.ts](" + modelTS + ")）。\n\n" +
		"---\n\n" +
		"### 二、对比差异与 Kong 当前实现的 6 个问题\n\n" +
		"| 维度 | T3 Code | Kong 当前实现 | Kong 的问题 |\n" +
		"| --- | --- | --- | --- |\n" +
		"| **1. UI 入口与交互** | 随时可在当前 Thread 切 Agent，留在本会话 | [antigravity_settings_ui.go](" + agUI + ") 的 `canSwitchPaneEngine` 限制为 `MessageCount == 0 && ActiveNativeThreadID == \"\"`；有消息时 `selectComposerEngineAndModel` 直接调用 `switchChatBlockToDraft` 新建空草稿 | **用户根本无法在同一个 Session 里切 Agent**。即使空 Session 切 Agent，也是直接删掉旧 Session 重建。后端 `ProviderSwitchService` 实际上只被调度器/Orchestrator 路径触发，普通用户切不进去。 |\n" +
		"| **2. 历史时间线存储** | 统一存储在自有 EventStore/ProjectionStore，与底层 Provider 解耦 | 历史强绑定各 Provider 自己的存储：[history_paging.go](" + histGo + ") 和 `ForkSession`（[thread_ops.go](" + opsGo + ")）直接按 `sess.EffectiveEngine()` 分发读单个引擎的历史 | **同一个 Session 混用多个 Agent 后历史会断裂/丢失**：比如先 Codex 聊 5 轮再切 Claude，`UserSelection` 变成 Claude 后，刷新/翻页/Fork 都只去读 Claude 的 transcript，Codex 那 5 轮直接看不到。 |\n" +
		"| **3. 上下文交接机制** | 确定性地从统一时间线抽取对话记录（`selectHistory` + token budget + `t3_thread_read` 按需回查），0 额外模型调用 | [cross_agent_handoff.go](" + crossGo + ") 的 `buildWarmOrFallbackHandoff` 让旧 Agent 跑一次 20 秒超时的隐藏 LLM 采样写 10-20 行摘要；失败则退回仅传 git diff + 最近命令，完全不传对话内容 | 1) 切换延迟高（最多卡 20s）且消耗旧 Agent 额度；2) 如果旧 Agent 离线/超限/报错，采样必然失败，退回后对话上下文直接丢失；3) Kong 其实已经移植了 `BuildPortableHistoryHandoff`（[handoff_budget.go](" + budgetGo + ")），但只用在了 Antigravity/ACP fork 和恢复上，没接到 `ProviderSwitchService` 的跨 Agent 切换里。 |\n" +
		"| **4. 切回旧 Agent (A → B → A)** | 复用 A 的 native thread，并精准计算 `delta_since_target_last_seen` 仅补 B 期间的增量 | [switch.go](" + switchGo + ") 确实查了 `NativeThreadIDForInstance` 拿到旧 `resumeID`，但 [scheduler_runtime.go](" + schedGo + ") 只要 `TransitionCreateWithHandoff` 就一律走 `buildWarmOrFallbackHandoff`，没有记录每个 `ProviderThreadBinding` 最后看到哪一轮 | 切回 A 时，要么让 B 总结全量历史（重复且失真），要么 B 采样失败丢失 B 期间的对话，没有增量边界追踪。 |\n\n" +
		"---\n\n" +
		"### 三、如果要达到与 T3 Code 一致的体验，建议的修复顺序\n\n" +
		"1. **先建立统一会话历史视图**：给 `Session` 的跨引擎 turn 记录统一读取与分页层，解决“切完 Agent 刷新丢前几轮历史”的根本问题。\n" +
		"2. **替换/改造跨 Agent Handoff 生成**：把 [scheduler_runtime.go](" + schedGo + ") 里的 `buildWarmOrFallbackHandoff` 改为默认走已有的确定性 `BuildPortableHistoryHandoff`，旧 Agent 离线或超限也能零延迟完整交接。\n" +
		"3. **补齐跨驱动切换前的后台任务检查**：在 `closeLiveProviderSession` 之前统一检查 `HasRunningBackgroundTasks`。\n" +
		"4. **放开 UI 原地切换**：更新 [antigravity_settings_ui.go](" + agUI + ") 的 `canSwitchPaneEngine` 和 `selectComposerEngineAndModel`，允许非运行中、非隐藏子会话在原 Session 切换 `engineOverride`。"

	md2 := "后台全量检索已完成，结果与上述分析完全一致：除 `internal/agentsvc/` 和集成测试（[scheduling_integration_test.go](" + integGo + ")）外，没有其他地方调用 `ProviderSwitchService`。\n\n" +
		"如果你决定动手改造，可以告诉我先从哪一步开始（例如先出详细改造方案，还是直接改后端 handoff / 历史合并 / UI 原地切换）。"

	now := time.Now()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-1", Kind: "user", Completed: true, Status: "completed", SentAtMs: now.Add(-11 * time.Hour).UnixMilli(),
			Text: "帮我看一下 t3 code 如何在一个 session 切换 agent 的 和我们的 区别 看看差异 我们实现有问题"},
		{ID: "c-1", TurnID: "t-1", Kind: "command", Completed: true, Status: "completed", DurationMs: 32000, Command: "rg ProviderSwitchService internal/agentsvc"},
		{ID: "c-2", TurnID: "t-1", Kind: "command", Completed: true, Status: "completed", DurationMs: 28000, Command: "rg canSwitchPaneEngine ."},
		{ID: "a-1", TurnID: "t-1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: md1},
		{
			ID: "sub-1", TurnID: "t-1", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusCompleted,
			DurationMs: 14000,
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "agy:sub-1",
				ThreadID:   "sub-1",
				Title:      "Search switch service callers in Kong internal",
				Status:     agentproto.SubagentStatusCompleted,
				Result:     "Verified all callers under internal/agentsvc/.",
			}},
		},
		{ID: "a-2", TurnID: "t-1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: md2},
	}
	sv.Disclosures.TurnDurationMs["t-1"] = 60000
	sv.Disclosures.TurnCompletedAtMs["t-1"] = now.Add(-11 * time.Hour).UnixMilli()
	sv.ContentSeq++

	tt := ui.NewTesterWith(a.view, 936, 2520, ui.TesterOptions{Dark: false, Preferences: ui.Preferences{ReduceMotion: true}})
	tt.SetScale(2)
	tt.SetVibrancy(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 0
	tt.Frame()
	tt.Frame()

	if pv.MdLayout.MdOptsLight == nil || pv.MdLayout.MdOptsLight.Theme == nil {
		t.Fatal("expected light markdown theme initialized")
	}
	if pv.MdLayout.MdOptsLight.Theme.TableRadius < 9 {
		t.Fatalf("expected rounded markdown table radius >= 9, got %v", pv.MdLayout.MdOptsLight.Theme.TableRadius)
	}
	if !pv.MdLayout.MdOptsLight.Theme.TableFillWidth {
		t.Fatal("expected desktop markdown tables to enable TableFillWidth")
	}
	if pv.MdLayout.MdOptsLight.LinkIcon == nil || pv.MdLayout.MdOptsLight.LinkColor == nil {
		t.Fatal("expected markdown LinkIcon and LinkColor wired")
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "prose_table_craft_light.png", tt)
		a.prefs.Interface.Scheme = 2
		tt.SetDark(true)
		tt.Frame()
		tt.Frame()
		writeRender(t, dir, "prose_table_craft_dark.png", tt)
	}
}
