# Kong Git Worktree 全面对齐设计规格书

> 历史存档。2026-11-24 用 Artideck（当时名为 Ryugi）撰写并批准的 Git worktree 设计稿。内容保持原样，不代表现状。

本文档汇总全部已确认的架构决策与工程细节，作为 Kong 对齐 T3 Code Git Worktree 底层能力与全链路前端交互的最终实施规格书。确认无误后请在文末选择批准并 Submit。

## 1. 意图与背景

当前 Kong 在 `internal/agentsvc/worktree/manager.go` 已有面向 Swarm、定时任务与 Creation Mode 的 lease 式 worktree 管理器，但普通对话线程尚无法原生以 worktree 作为隔离工作区，也缺乏大仓库秒级创建、可见的准备流水线、并行 AI 分支命名、分支/worktree 互通复用、Agent 主动迁移（MCP Handoff）、缺失重建与自动清理策略。

本次设计的目标是将 Git Worktree 升级为 Kong 所有会话的一等工作区能力：普通对话与调度器共用同一套高性能、可恢复、低资源占用的底层引擎，并在 Composer、时间线、分支选择器、侧边栏、删除确认与设置页提供完整一致的原生 MyGo 交互体验。

## 2. 目标、非目标与反目标

### 目标

- **统一 Git Worktree 引擎**：升级现有 `internal/agentsvc/worktree/manager.go`，同时服务普通会话、Swarm、定时任务与 Creation Mode，保留 `EnsureGoModRelativeSymlinks` 与历史 lease 兼容。
- **秒级创建体验**：在 macOS APFS 上通过纯 Go `unix.Clonefile` + `.git/index` v2 stat 重写实现 CoW 检出缓存，不满足条件时透明降级为并行 `git worktree add`。
- **透明、可中断的异步准备流水线**：5 阶段实时进度流（Fetch → Checkout → Submodules → Setup Script → Start Agent），并行分支命名，支持随时 **Cancel**（回滚清理并恢复草稿）与 **Work locally**（原地取消并切本地立即重发）。
- **全链路原生交互**：Composer 3 态工作区切换（当前检出 / 新建 worktree / 复用上一个 worktree）、Base Branch 与 *Start from remote*、时间线 Setup 卡片（含 4 行 PTY tail 与 *Open terminal*）、智能分支/PR 选择与已有 worktree 自动复用、侧边栏状态、孤儿删除确认与 Settings → Worktrees 分层设置页。
- **安全与自愈**：共享 checkout 并发切分支保护、外部切分支同步、缺失 worktree 自动原地重建、跨平台（macOS / Windows NTFS junction / git-annex）安全删除，以及带脏文件保护的自动清理策略。
- **进阶协同能力（M4）**：提供内置 MCP 工具支持 Agent 在对话中途主动 Handoff 到新 worktree 并无缝续跑；支持多子仓库项目自动编排镜像目录结构的 Task Folder。

### 非目标

- 不支持 Git 以外的版本控制工具（如 jj、Mercurial、SVN），不引入多余的通用 VCS 抽象层。
- 不兼容 `t3.json`，也不引入仓库根目录配置文件（如 `.kong.json`）；全部项目配置统一归口到 Kong 自身项目设置与 `Project.Scripts`。
- 不引入单输入框多模型并发广播（Multi-Model Send）；现有单会话与 Swarm/Subagent 并发模型保持不变。
- 不引入外部 Node 守护进程或第三方 worktree CLI 依赖。

### 反目标

- **绝不静默丢失用户未提交修改**：任何自动清理、启动孤儿回收、取消回滚、PR 刷新或跨平台删除都不得在未满足脏文件保护条件时强删用户变更。
- **绝不引入空闲轮询或后台空转**：分支同步、状态刷新、清理任务必须事件驱动或按到期单次调度；空闲与窗口隐藏时保持 0 子进程、0 无效 IPC、0 重绘。
- **绝不破坏已有 Swarm / 定时任务 / Creation Mode**：旧 lease 目录格式与接口调用必须向后兼容。

## 3. 已确认决策与默认约定

### 已确认决策

- **目标范围**：底层实现与前端交互全面对齐 T3 Code 的 worktree 体系（*你的要求*）。
- **版本控制范围**：仅支持 Git，不引入通用 VCS 抽象层或其他版本控制工具（*你的要求*）。
- **配置文件约定**：仅使用 Kong 内部项目设置，不兼容 `t3.json`，不引入仓库根目录配置文件（*你的要求 / 第 1 轮已采纳*）。
- **交付方式**：一份总设计，按 M1 → M2 → M3 → M4 四个可独立验收的里程碑连续落地（*第 1 轮已采纳*）。
- **引擎融合**：统一升级现有 `internal/agentsvc/worktree/manager.go`，普通对话与 Swarm / 定时任务 / Creation Mode 共用同一套引擎与 CoW 缓存（*第 1 轮已采纳*）。
- **APFS CoW 缓存**：macOS APFS 上默认开启（每仓库最多保留 3 份干净树缓存，设置页可关闭并立即清缓存），非 APFS 或不满足约束时自动降级（*第 1 轮已采纳*）。
- **多仓库 Task Folder**：完整纳入并在 M4 落地，前三个里程碑预留接口扩展位（*第 1 轮已采纳*）。
- **视觉实现**：无需额外 Artboard，严格按 Kong `DESIGN.md` 与现有组件规范直接实现，配合 Stage 1 PNG 快照与必要时的 Stage 2 验证（*第 1 轮已采纳*）。
- **M4 MCP Worktree 工具暴露策略**：不增加额外设置开关，默认基于当前工作区判断——对位于本地 Git 仓库且尚未进入 worktree 的会话默认注入 `kong_worktree_status` / `kong_worktree_handoff`；非 Git 项目或已在 worktree 中的会话保持 0 worktree MCP 工具（*你的要求*）。
- **M2 非 Claude 引擎并行分支命名**：优先复用主机已配置可用的快速文本生成通道，不可用时自动降级为首条消息确定性 slug，全引擎零阻塞（*你的确认*）。
- **Composer 入口布局与默认选项**：新会话默认工作区为当前检出（`Current checkout`）；工作区切换与分支/Base 选择器直接集成在 Composer 底部项目选择器右侧的分支区域（当前 `⑂ main` 所在位置，位于 `[项目]` 右侧、`[模型 · 权限]` 左侧），保持紧凑直观（*你的要求与参考截图*）。

### 我的默认决策（审阅批准前可随时批注调整）

- **工作区模式记忆**：在默认 `Current checkout` 基础上，按项目记住用户上次在 Composer 选择的模式（*我的默认决策*）。
- **默认 `startFromOrigin`**：默认为 `false`（基于所选本地分支建 worktree），可在 Composer 下拉底部单次切换或在 Settings → Worktrees 设为全局/项目默认（*我的默认决策*）。
- **默认分支命名模式**：默认为 `semantic`（如 `feat/...`、`fix/...`、`refactor/...`）；`static` 模式默认前缀为 `kong/`（*我的默认决策*）。
- **默认 Submodules 策略**：默认为 `recursive`，高级设置可切为 `top-level` 或 `none`（*我的默认决策*）。
- **默认自动清理与脏文件保护**：所有自动清理规则默认关闭；关闭 `worktreeOnDelete` 时删除孤立 worktree 会话弹二次确认框；`worktreeKeepWhen` 默认为 `uncommitted-changes`（*我的默认决策*）。
- **已启动会话中途变更 `cwd` 的跨引擎切换策略**：无论是 M3 分支选择器切到已有 worktree 还是 M4 MCP Handoff，统一走 Kong 现有的 `TransitionCreateWithHandoff`（在新 `cwd` 建全新原生线程 + 确定性可移植历史交接 + `kong_thread_read`，保留 Kong 时间线不断裂），兼容全部 8 个引擎而无需脆弱地搬运 Claude JSONL（*我的默认决策*）。
- **事件触发边界（零空闲轮询）**：PR 合并清理在 `fs.git.prs` 刷新、手动点击“立即清理”以及应用启动/窗口聚焦时按仓库限流触发；外部 `BranchSync` 在现有按需 `fs.git.*` 刷新、turn 起止、窗口聚焦触发，并仅对当前活跃可见 worktree 会话挂载轻量的 `.git/worktrees/<name>/HEAD` OS 文件监听（窗口隐藏或空闲时挂起，0 子进程）（*我的默认决策*）。
- **MCP 工具命名**：命名为 `kong_worktree_status` 与 `kong_worktree_handoff`（*我的默认决策*）。

## 4. 架构总览与模块边界

```mermaid
flowchart LR
  subgraph UI["MyGo UI (root package)"]
    Composer["Composer 条\n(工作区3态 / Base / 多仓库)"]
    SetupCard["时间线 WorktreeSetupCard\n(5阶段 / 4行Tail / Cancel / Work locally)"]
    BranchPop["Branch/PR 选择器\n(复用Worktree / 检出PR)"]
    SettingsUI["Settings -> Worktrees\n(全局 & 项目级继承)"]
  end

  subgraph RPC["kongd RPC & Event Stream"]
    AgentRPC["agent.* & worktree.* RPC"]
    GitRPC["fs.git.* (含共享保护/PR检出)"]
    TermRPC["termsvc PTY (Setup脚本终端)"]
  end

  subgraph Core["agentsvc & worktree 引擎"]
    Launch["SessionLaunch + WorktreeSetupTracker\n(异步5阶段 + 并行分支命名)"]
    SyncRestore["BranchSync / RestoreMissing / StorageCleanup"]
    MCP["ctrlmcp\n(kong_worktree_status / handoff)"]
    WTMgr["worktree.Manager\n(CoW Cache / Removal / Submodules / TaskFolder)"]
  end

  Composer --> AgentRPC
  BranchPop --> GitRPC
  SetupCard <--> AgentRPC
  SetupCard --> TermRPC
  SettingsUI --> AgentRPC
  AgentRPC --> Launch
  AgentRPC --> SyncRestore
  Launch --> WTMgr
  Launch --> TermRPC
  MCP --> WTMgr
  MCP --> Launch
  SyncRestore --> WTMgr
  GitRPC --> SyncRestore
```

**核心数据与持久化边界**：

- **全局/项目级 Worktree 配置**：持久化于 `<StateDir>/worktree_settings.json`（由 `kongd` 托管，通过 RPC 读写并广播变更，确保桌面端、移动端与远程 host 看到同一份主机配置）。项目级覆盖按 `project_id` 存储，支持 `inherit` / `off` / `custom`。
- **Session / Project 字段扩展**（`internal/agentsvc/types.go`）：复用 `WorktreeLeaseID`、`WorktreePath`、`Branch`、`SettledAt`，新增 `LastSettledAt *int64`（`ArchiveSession` 与 `auto_archive.go` 归档时保留原始结算时间，不清空）与 `TaskFolderRoot string`（M4）；`Project` 新增 `TrackedRepos []string` 与 `WorktreeLayoutCommand string`（M4）；`ProjectScript` 新增 `RunOnWorktreeCreate bool` 与 `Async bool`（M2）。
- **向后兼容与启动孤儿回收边界**：旧 lease 保留在 `<StateDir>/worktrees/leases.json`，新对话 worktree 同样登记 lease 并标记 `Origin: "session"|"swarm"|"scheduled"|"creation"`。`AttachSchedulingRuntime` 启动时的 `ReclaimOrphans` **严格收窄为仅回收未关联的 Swarm/定时任务 lease 及崩溃残留的 `kong-create-*` 锁**，绝不回收 `Origin == "session"`、已归档会话或用户手动保留的 worktree。

## 5. 分阶段详细设计（M1–M4）

### M1：统一 Git Worktree 引擎与 APFS CoW 加速缓存

**范围**：`internal/agentsvc/worktree/` 包升级（无 UI 变更，独立全量单元测试验收）。

| 模块 | 关键设计 |
| --- | --- |
| **路径与受管校验**<br>`directory.go` | 支持自定义 `WorktreesDirectory`（展开 `~`、必须是绝对路径且非文件系统根目录），同时记录 `PreviousWorktreesDirectories`。新 worktree 默认路径：`<worktreesDir>/<repoName>/<branch前23UTF8字节>-<sha256(realGitCommonDir + "\0" + branch)前16位>`，冲突递增 `-2`/`-3`。`IsManagedWorktreePath` 解析最近真实祖先 symlink，只放行受管根下恰好两级子路径或已登记 lease 路径。 |
| **APFS CoW 检出缓存**<br>`checkout_cache.go`<br>`checkout_cache_darwin.go`<br>`index_stat.go` | 仅在 macOS（`darwin`）且 `FastCheckout == true` 时启用，缓存根目录 `<StateDir>/worktree-checkout-cache/<sha256(realCommonDir)前16位>/<treeSha>-<fingerprint16>/`（含 `files/`、`index`、`directories`）：<br>1. **前置门槛**：Git ≥ 2.42、SHA-1 对象格式、同卷（`stat.Dev` 相同）、无 `hooks/post-index-change`、非 `core.sparseCheckout`、无相对路径 `core.attributesfile`、无 Git LFS/smudge filter。<br>2. **指纹与防篡改**：指纹对影响检出的 git config（`autocrlf/eol/symlinks/ignorecase/filemode/filter/lfs/extensions`）及 attributes 内容做 SHA-256。构建缓存时回拨目录 mtime 并记录纳秒快照到 `directories`，使用前后双向复核，发现篡改立即原子重命名丢弃。<br>3. **克隆与重写 Index**：先 `git worktree add --no-checkout --lock --reason kong-create-<uuid>` 注册；再用 `unix.Clonefile` 逐项克隆 `files/*`；纯 Go 解析 Git index v2 并按新文件 `lstat` 重写 ctime/mtime/dev/ino/size 后原子替换 `<worktreeGitDir>/index`（校验 SHA-1）；树不同时执行 `git -c checkout.workers=0 -c core.hooksPath=/dev/null read-tree -m -u <baseTree> <targetTree>`；最后补跑 `git hook run --ignore-missing post-checkout -- 0000... <commit> 1`。<br>4. **后台构建与淘汰**：单仓库并发度 1，距最近缓存变动 ≥ 500 文件才后台构建新快照；每仓库最多留 3 份，30 天未访问自动清理；关闭 `FastCheckout` 时立即递增 generation 并清空缓存。<br>5. **失败回滚**：任一步失败立即解锁并 `git worktree remove --force`，透明降级到标准 `git -c checkout.workers=0 worktree add`。 |
| **进度、Submodules 与锁**<br>`manager.go` | 支持 `AcquireProgress` 回调：通过 `GIT_PROGRESS_DELAY=0` 解析 stderr 检出百分比；`HEAD:.gitmodules` 存在且配置非 `none` 时执行 `git submodule init` + `git submodule update --init [--recursive] --progress`，部分失败时补检出已克隆子模块并报 warning；完成后执行 `git update-index -q --refresh` 与 `EnsureGoModRelativeSymlinks`；写入 `branch.<name>.kong-base` / `kong-merge-base-ref`；创建期间挂 `--lock --reason kong-create-<uuid>`，完成后解锁。 |
| **跨平台安全删除**<br>`removal.go` | 移除前强制传 `-c status.showUntrackedFiles=normal`；检测并兼容 `git-annex` 把 `.git` 换成 symlink 的场景；Windows 下镜像 Git 锁/子模块/脏状态检查后用 `os.RemoveAll` 解除 NTFS junction 再清理 Git 元数据。 |

### M2：五阶段异步 Setup 流水线、并行分支命名与核心交互

**范围**：`internal/agentsvc/`、`internal/kongd/`、`internal/termsvc/`、`agent_ui.go`、`agent_composer_drafts.go`、`thread_details_dialogs.go`、`locales/*.json`。

1. **异步启动协议与五阶段 Setup 追踪器**：扩展 `CreateSession` / 首条 `SendMessage` 参数支持 `WorkspaceStrategy`（`local` | `existing_worktree` | `worktree`，含 `base_ref`、`branch`、`start_from_origin`、`repositories`）。选 `worktree` 时立即创建会话并持久化首条用户消息，后台 goroutine 启动 `WorktreeSetupTracker`，按序推进 `fetch` → `checkout` → `submodules` → `setup-script` → `agent`，通过 `kongd` 事件流广播递增 sequence 的 `WorktreeSetupSnapshot`（完成后保留 30 秒），暴露 `agent.worktree.setup.get`、`agent.worktree.setup.cancel`、`agent.worktree.setup.retry`、`agent.worktree.setup.continue`、`agent.worktree.setup.work_locally` RPC。
2. **并行分支命名**：未显式指定分支名时，先用临时分支（`kong/wt-<8hex>` 或 `static` 前缀）立即建 worktree，同时并行调用主机已配置可用的快速文本生成通道（20 秒超时；若当前主机无可用快速通道，自动降级为基于首条消息的确定性 slug），按 `branchNamingMode`（`semantic` / `static` / `custom`）生成最终分支名；进入 `agent` 阶段前等待命名完成并原子执行 `git branch -m`，同步所有共享该 worktree 的会话 `Branch`；失败或超时保留临时分支并写入非阻塞系统提示。
3. **Setup Script 在持久 PTY 中运行**：扩展 `ProjectScript` 增加 `RunOnWorktreeCreate bool` 与 `Async bool`（在现有项目脚本编辑弹窗增加开关）。在 worktree 目录下通过 `termsvc` 创建并绑定到当前 `session_id` 的持久 PTY 终端，以随机 sentinel（`__KONG_SETUP_DONE__<token>:<exitCode>`）捕获退出码，剥离 ANSI 后流式推送最后 4 行 tail。
4. **Composer 底部工作区与 Base Branch 条**：升级 `agent_ui.go` Composer 底部项目选择器右侧的分支位置（当前 `⑂ main` 区域）：① 3 态工作区下拉（默认 `Current checkout` / `New worktree` / `Previous worktree (<branch>)`，启动后锁定显示目录名、Hover 看全路径、右键复制路径）；② Base Branch 选择器（`New worktree` 模式下显示 `From <branch>` / `From <branch> (remote)`，底部内置 **Start from remote** 开关）；③ 窄宽迟滞折叠为图标，避免挤占右侧模型与权限控件。
5. **时间线 WorktreeSetupCard 与取消 / 逃生 / 失败恢复生命周期**：
    - 卡片展示 5 个阶段行、运行状态与计时器、checkout 百分比、setup script 4 行等宽日志框、**Details** 折叠区与 **Open terminal** 按钮；嵌入模式下完成后自动折叠为单行摘要（`Worktree ready · 1.8s`）。
    - **Cancel**：中断准备、回滚删除刚建的 worktree 和临时分支；若该会话尚无已完成 turn，则删除该空会话并将原输入与附件完整恢复回未绑定 Composer 草稿。
    - **Work locally**（运行中可见）：原子取消 worktree 准备并回滚清理，**原地改绑同一 `session_id`** 为 `local`（清空 `WorktreePath`/`WorktreeLeaseID`，写入当前本地分支），立即用已持久化的首条消息启动 Agent turn（零页面跳动）。
    - **同步 Setup Script 非 0 退出**：保留 worktree 与已绑定的 PTY 终端供用户排障，卡片提供 **Retry setup**、**Open terminal**、**Start agent anyway**、**Work locally** 与 **Cancel** 五个恢复动作；异步脚本失败仅标记阶段失败/警告，不阻塞已启动的 Agent。

### M3：智能分支/PR 复用、并发保护、自愈恢复、自动清理与设置页

**范围**：`internal/kongd/git_ops.go`、`internal/kongd/fs_types.go`、`internal/agentsvc/`、`workspace_header_ui.go`、`agent_ui.go`、`settings` 页面。

- **分支与 PR 选择器增强**：`FSGitBranchItem` 增加 `WorktreePath`、`IsDefault`，列表展示 `current` / `worktree` / `remote` / `default` 徽标；选中已在其他 worktree 检出的分支时，先实时校验该 worktree HEAD，确认后把当前会话改绑到该 worktree（若会话已启动，下一轮走 `TransitionCreateWithHandoff`；若当前有活跃 turn 则拦截并 Toast 提示先停止 turn）；支持粘贴 PR URL/`#123` 一键 *Checkout PR into worktree*（复用干净 PR worktree 时优先 `merge --ff-only`，强推时记录 `refs/kong/pre-refresh` 后 `reset --merge`）；前端引入 `BranchHold` 防状态流乱序闪回。
- **共享 Checkout 并发保护**：`fs.git.checkout` 执行前扫描同仓库根（含 monorepo 子目录与已归档但仍在跑的会话）是否存在活跃 turn，若有则拒绝切换并提示正在运行的会话名、建议改用 worktree。
- **外部切分支同步（BranchSync）**：在按需 `fs.git.*` 刷新、turn 起止、窗口聚焦，以及活跃可见 worktree 会话的 `.git/worktrees/<name>/HEAD` 轻量文件监听（隐藏/空闲时暂停）触发时，按 worktree 锁批量对齐所有共享该 `WorktreePath` 的会话 `Branch`。
- **缺失 Worktree 自动原地重建（RestoreMissingWorktree）**：发起新 turn 或打开终端前，若受管 `WorktreePath` 不存在（或仅剩 `node_modules` / `.next` 残留），在 workspace lease 锁保护下按「本地分支 → `origin/<branch>` → 仓库默认基线」自动原地重建。
- **侧边栏与孤儿删除确认**：侧边栏 worktree 会话展示目录简称并独立按 `sess.WorktreePath` 展示分支/状态；删除会话前向服务端查询该 `WorktreePath` 的全部占用会话（排除随主会话删除的 side chat），若已孤立且未开启 `worktreeOnDelete`，弹破坏性二次确认框询问是否连同 worktree 删除。
- **自动存储清理与 Settings → Worktrees 设置页**：新增独立 **Settings → Worktrees**（支持全局与项目级 `Inherit / Off / Custom`），统一管理 Creation（目录、Fast Checkout APFS CoW、Start from remote、Submodules）、Branches（命名模式/前缀/自定义指令）与 Cleanup（`worktreeOnDelete`、`worktreeOnMerge`、`worktreeAfterDays`、`worktreeSettledAfterDays`、`worktreeUnchanged`、手动立即清理及报告）。`worktreeKeepWhen` 精确定义 3 档：① `any-local-files`（保留任意本地文件含 gitignored 如 `.env`，排除 `node_modules`）、② `uncommitted-changes`（默认：保留已修改和未追踪文件，删除 gitignored）、③ `tracked-changes`（仅保留已追踪文件修改，删除未追踪与 gitignored）。归档不触发 `worktreeOnDelete`，且保留 `LastSettledAt` 供 `worktreeSettledAfterDays` 跨自动归档继续计时。

### M4：MCP Worktree Handoff 与多仓库 Task Folder

**范围**：`internal/agentsvc/ctrlmcp/`、`internal/agentsvc/worktree/task_folder.go`、`internal/agentsvc/`、`agent_ui.go`。

- **MCP Worktree Handoff**：在 `ctrlmcp.Gateway` 注册受会话凭证约束的 `kong_worktree_status` 与 `kong_worktree_handoff`（参数：`branch`、`base_ref`、`start_from_origin`、`run_setup_script`、`continuation_prompt`）。**暴露策略**：无额外开关，默认基于当前工作区判断——对本地 Git 仓库且尚未进入 worktree 的会话自动注入（相应更新仅面向非 Git 或已在 worktree 会话的 zero-MCP 集成测试约束）；非 Git 项目及已在 worktree 的会话仍保持 0 worktree MCP。执行流：同会话串行防重入，拒绝已在 worktree 或已归档会话 → 创建 worktree/Task Folder → 乐观锁 `expectedWorktreePath == ""` 原子改绑（失败即回滚清理）→ 按需运行 setup script → 返回工具结果后立即中断/分离当前引擎 turn，并在新 worktree 上通过 `TransitionCreateWithHandoff` 自动投递 `continuation_prompt` 续跑（若省略则等待用户下一条消息）。
- **多仓库 Task Folder 契约**：
  - **路径语义**：`Session.TaskFolderRoot` 为镜像公共祖先 `anchor` 根；`Session.WorktreePath` 为镜像后的 `projectPath`（即 Agent 的 `cwd`，单仓库时两者退化为 `TaskFolderRoot == ""`）。
  - **默认镜像与自定义布局**：默认以并发度 4 为勾选的非 submodule 子仓库创建同名分支 worktree；若项目配置了 `WorktreeLayoutCommand`，则替代默认镜像逻辑，在 `Project.RootPath` 下加项目锁执行（10 分钟超时），传入环境变量 `KONG_WORKTREE_ROOT`、`KONG_WORKTREE_PROJECT_PATH`、`KONG_WORKTREE_BRANCH`、`KONG_WORKTREE_BASE`、`KONG_WORKTREE_REPOSITORIES`（换行分隔），完成后由 Kong 校验每个目标目录都是指向对应仓库且位于目标分支的合法 linked worktree 后再纳管。
  - **Setup Script 与 Git UI 交互**：`RunOnWorktreeCreate` 在 `Session.WorktreePath` 执行一次并注入上述 `KONG_WORKTREE_*` 环境变量；当 Task Folder 包含多个仓库时，Thread Details 分支选择器与 Diff 面板顶部显示紧凑仓库切换器（主项目本身是 Git 仓库时默认选中主仓库，否则选中首个有改动或首个仓库）；分支重命名、缺失恢复与删除以 Task Folder 为单元协同执行。Composer 在 `New worktree` 下提供多仓库勾选器（记住上次选择，超过 8 个仓库显示搜索框；非 Git 容器目录支持输入公共 base 分支名，不存在该分支的仓库自动回退各自默认分支）。

## 6. 留给实现者决定的事项

- 各包内部具体文件切分、Go 结构体字段 JSON tag 细节与错误类型命名。
- `git index` v2 二进制解码与 stat 重写器的具体缓冲实现（需覆盖标准/扩展 entry、非 v2 拒识与 SHA-1 尾校验测试）。
- `locales/en.json` 与所有目标语言 catalog 的具体 key 命名（遵守 `go tool mygo i18n check .` 与 `go tool mygo generate .`）。
- 每阶段单元测试与 `ui.Tester` 回归用例的 fixture 构造（所有测试严格隔离 `StateDir`、清除 `KONG_SERVER_SOCK` / `KONG_SERVER` / `KONG_STATE_DIR`，绝不碰用户真实数据与真实 Claude CLI）。

## 7. 验证策略

- **每个里程碑完成即验证**：`go tool mygo vet .` + 受影响包的 `./script/test.sh`（隔离临时 Git 仓库与临时 `StateDir`）。
- **M1 专项验证**：真实 Git 临时仓库测试 APFS CoW 命中/缓存复用/500 文件重建/mtime 篡改丢弃/LFS 与 sparse-checkout 自动降级/取消锁回滚/dirty 拒删/`go.mod` symlink 维护。
- **M2 & M3 专项验证**：`ui.Tester` 覆盖 Composer 3 态切换、Base Branch 与 Start from remote、WorktreeSetupCard 5 阶段/tail/Cancel/Work locally/Setup 失败恢复、Branch 选择器复用与并发保护、孤儿删确认与 Settings → Worktrees；产出 `KONG_RENDER_DIR` PNG 快照核对视觉；执行 `go tool mygo i18n check .` 与 `go tool mygo generate .`；对 PTY Setup 终端联动与动画在 Stage 2 `cua-pool` 做 diff-only 实机验收。
- **M4 专项验证**：MCP `kong_worktree_handoff` 端到端测试（含并发竞态回滚与 continuation 续跑）；多仓库 Task Folder 创建/同步改名/局部缺失恢复/安全删除测试。

## 8. 最终批准

## 评审批注

- 批注「Git」：只考虑Git 不考虑其他的版本控制工具
  - 处理：已更新：在「已确认的决定」中明确仅支持 Git、不引入通用 VCS 抽象层或其他版本控制工具，并已将第 1 项文案中的 Git/VCS 改为 Git 引擎。
- 批注「同时兼容 .kong.json / t3.json 可以让团队共享仓库级 worktree 初始化脚本并开箱即用。」：不需要兼容 t3 符合我们就好
  - 处理：已更新：在「已确认的决定」中明确不兼容 t3.json、按 Kong 自身规范设计，并已同步重写第 3 项选项（推荐直接扩展 Kong 现有的 Project.Scripts 与项目级设置）。
