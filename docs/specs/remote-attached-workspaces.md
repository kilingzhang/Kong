# 远程附着工作区（代码留本机，跨设备调用 Agent）

- **Status**: Proposed（架构与三端挂载方案已确认，按第 10 节分阶段实施）
- **Domain**: 项目源码与资料只留在代码本机，按需借用已配对远程设备上的模型算力或 Agent 进程协同开发
- **Related Specs**: [scheduling-and-sessions.md](scheduling-and-sessions.md), [worktrees.md](worktrees.md), [mesh-network.md](mesh-network.md)

## 1. 背景与设计约束

用户希望在日常开发中把项目源码、Git 历史、文档、环境变量、构建工具链和会话记录全部保留在自己的电脑（**代码本机**）上，同时可以随时选择其他已配对设备（**外援设备**）上的 Agent 加入当前项目干活，无需把代码同步到外援设备，也不在外援设备硬盘留下项目资料。

本方案锁定以下四条前置约束：

1. **只维护唯一一套挂载架构**：不维护旧版 macOS 兼容路径，也不维护「无挂载环境 → MCP Tool Proxy」降级模式。如果目标设备未启用虚拟挂载能力，直接返回明确错误提示，拒绝承接附着工作区会话。
2. **三端各自只保留唯一原生挂载方案（保持 `CGO_ENABLED=0` 交叉编译链不断）**：
   - **macOS（26.0+）**：苹果官方 **FSKit**（打包为 `Kong.app` 的 App Extension，需安装 `Kong.app` 并嵌入含 FSKit 权限的 Provisioning Profile）。
   - **Linux**：内核自带 **FUSE3**（纯 Go `github.com/hanwen/go-fuse/v2`）。
   - **Windows**：**WinFsp**（纯 Go `syscall.NewLazyDLL` 动态调用 `winfsp-*.dll` 原生 C ABI，不引入 CGO，随 Kong Windows NSIS 安装包集成）。
3. **外援设备零源码落盘**：虚拟文件系统仅在内存中缓存元数据与文件内容；会话结束或断链后立即卸载，并按各引擎真实进程模型关闭会话持久化或精准清理单会话产物，不留下源码与含代码片段的 CLI transcript。
4. **重计算全部回代码本机**：全仓搜索、编译、测试、Git 操作和 Dev Server 全部回到代码本机原生执行；外援设备无需安装项目 SDK、依赖库或环境变量。

## 2. 角色定义与三层执行模型

### 2.1 角色定义

- **代码本机（Workspace Host）**：存放项目源码、Git 仓库、APFS/Git worktree、会话历史、审批队列与构建工具链的电脑。所有项目资料只存在这台电脑的硬盘上。
- **外援设备（Agent Runner）**：提供模型算力或独立 Agent 进程（如另一台 Mac / Linux / Windows 上登录的 Claude Code、Codex、Antigravity、Cursor 等）的已配对电脑。硬盘上不存项目源码。

### 2.2 按真实需求分层

不是所有“借用另一台设备”的需求都需要跨机跑 Agent，方案按实际诉求分成三层：

| 层级 | 真实场景 | 执行位置 | 适用引擎 | 说明 |
| --- | --- | --- | --- | --- |
| **Tier 1：远端模型桥接** | 外援设备有本地 GPU（Ollama / MLX / vLLM）或 API / 网络出口 | **Agent 留在代码本机跑**，仅把模型 HTTP 请求经 Kong Mesh 转发到外援设备 | Claude、Codex、Pi、OpenCode 等支持自定义 BaseURL 的引擎 | 零文件系统开销，100% 本地磁盘与构建 |
| **Tier 2：远程附着工作区（本文核心）** | 借用外援设备上已登录的闭源 Agent 订阅，或多台设备组建 Swarm 加入本机项目 | **文件面走外援设备纯内存 VFS 挂载；搜索 / 编译 / 测试 / Git 回代码本机原生执行** | **全部引擎**（Claude / Codex / Antigravity / ACP / Pi） | 局域网接近本地速度；WAN 下重复读命中内存缓存，重操作全在代码本机跑 |
| **Tier 3：远端自有代码与构建环境** | 外援设备是专用构建机（如独立 `ios-build` Mac）且本身已有代码仓库 | **整场会话直接在外援设备运行** | 全部引擎 | 复用现有 [remote/driver.go](../../internal/agentsvc/remote/driver.go)，不做改动 |

## 3. 总体架构与代码归属

### 3.1 总体数据流

```mermaid
flowchart LR
  subgraph Host["代码本机 (kongd)"]
    direction TB
    Session["Session / History / Approval / Swarm"]
    WT["Worktree Manager (APFS / Git)"]
    WSFS["wsfs 文件服务 + fsnotify 变更流"]
    Exec["本机执行面 (workspace_exec / search / git)"]
    WT --> WSFS
    WT --> Exec
  end

  subgraph Runner["外援设备 (kongd)"]
    direction TB
    Ephem["Ephemeral Session (无持久化 / 单会话精准清理)"]
    Agent["Agent 进程 (Claude / Codex / AGY / ACP / Pi)"]
    VFSCore["统一 Go VFS 核心 (纯内存缓存 + Flush 写穿屏障)"]
    Mount["OS 薄挂载壳 (macOS FSKit / Linux FUSE3 / Windows WinFsp)"]
    MCP["ctrlmcp 薄代理 (workspace_* / service_* / device_*)"]
    Ephem --> Agent
    Agent -- "POSIX 文件读写" --> Mount
    Mount --> VFSCore
    Agent -- "MCP / DynamicTool" --> MCP
  end

  Session <-- "同一双向 Mesh Link (remote.Driver 控制与事件流)" --> Ephem
  WSFS <-- "同一双向 Mesh Link (wsfs.* RPC + wsfs.changes)" --> VFSCore
  Exec <-- "同一双向 Mesh Link (workspace.* / capability 转发)" --> MCP
```

### 3.2 代码归属（90% 跨平台共用纯 Go 核心 + 3 个薄 OS 挂载壳）

- **新增模块**：
  - `internal/wsfs`：代码本机侧工作区租约管理、路径越界隔离、`wsfs.*` 文件处理、`.git` 虚拟化视图、`fsnotify` 变更监听与流推送。
  - `internal/wsfsclient`：外援设备侧统一纯 Go VFS 核心（纯内存 inode/数据 LRU 缓存、打开句柄级写缓冲与 `Flush` 写穿 `write_seq` 屏障、主动失效、防扫描风暴规则、挂载生命周期与崩溃清理；全平台 `CGO_ENABLED=0`）。
  - `internal/wsfsmount`：三端薄挂载适配层（不破坏现有 [build-windows.sh](../../script/build-windows.sh) 与 [build-server-tarballs.sh](../../script/build-server-tarballs.sh) 的 `CGO_ENABLED=0` 交叉编译链）：
    - `mount_linux.go`（`//go:build linux`）：基于纯 Go `github.com/hanwen/go-fuse/v2` 对接 Linux `/dev/fuse`（FUSE3，零 CGO）。
    - `mount_windows.go`（`//go:build windows`）：通过纯 Go `syscall.NewLazyDLL` / `golang.org/x/sys/windows` 直接动态调用 `winfsp-x64.dll` / `winfsp-a64.dll` 原生 C ABI（不使用依赖 CGO 的 `cgofuse`），将回调映射至 `internal/wsfsclient.Core`。
    - `mount_darwin.go`（`//go:build darwin`）：管理本地 Unix Domain Socket 服务端并触发 FSKit 卷挂载/卸载。
    - `darwin/KongFSKitExtension/`：macOS Swift App Extension（macOS 26.0+ `FSUnaryFileSystem` + `FSGenericURLResource`），将内核文件系统请求转发给本地 Unix Socket。
- **复用与扩展现有模块**：
  - 协议注册表：[methods_table.go](../../internal/kongproto/methods_table.go)（声明新增的 `wsfs.*`、`workspace.*`、`ai.proxy.*` 方法及 Lane / 预算）。
  - 代码本机控制与执行：[remote_exec.go](../../internal/kongd/remote_exec.go)、[fs_methods.go](../../internal/kongd/fs_methods.go)、[worktree_methods.go](../../internal/kongd/worktree_methods.go)、[agent_methods.go](../../internal/kongd/agent_methods.go)、[ai_providers.go](../../internal/kongd/ai_providers.go)、[workspace_ports.go](../../internal/kongd/workspace_ports.go)、[node_proxy.go](../../internal/kongd/node_proxy.go)。
  - 会话、调度与能力层：[remote/driver.go](../../internal/agentsvc/remote/driver.go)、[ctrlmcp/policy.go](../../internal/agentsvc/ctrlmcp/policy.go)、[cross_agent_handoff.go](../../internal/agentsvc/cross_agent_handoff.go)、[worktree/manager.go](../../internal/agentsvc/worktree/manager.go)、[swarm/tools_add.go](../../internal/agentsvc/sched/swarm/tools_add.go)。
  - 打包脚本：[build-creation-bundle.sh](../../script/build-creation-bundle.sh)（打包签名 `KongFSKitExtension`）、[build-windows.sh](../../script/build-windows.sh)（Windows NSIS 安装包集成 WinFsp）。

## 4. 协议与 RPC 设计

所有新增 RPC 均遵循 [mesh-network.md](mesh-network.md) 第 4 节规则：在 [methods_table.go](../../internal/kongproto/methods_table.go) 中统一声明 Lane、预算与幂等属性；未声明的方法一律拒绝。

### 4.1 工作区附着租约（`WorkspaceAttachment`）

当代码本机决定把某个会话（或 Swarm 成员）交给外援设备执行时，先在本机创建一条租约记录并随 `agent.session.create` 下发：

```go
type ExtraRoot struct {
	Alias    string `json:"alias"`     // 如 "ue-engine"；当 Scope=="*" 时固定为 "*"
	Scope    string `json:"scope"`     // "dir"（具名目录）| "*"（全部本机文件系统，需用户显式开启）
	ReadOnly bool   `json:"read_only"` // 默认 true；仅当显式允许且会话为 full-access 时可写
	// HostPath 仅保存在代码本机服务端租约表中，不下发到不可信上下文；用于路径映射提示时按需提供展示路径
}

type WorkspaceAttachment struct {
	AttachmentID    string      `json:"attachment_id"`          // 唯一租约 ID
	HostDeviceKey   string      `json:"host_device_key"`        // 代码本机 Ed25519 设备公钥标识
	HostOS          string      `json:"host_os"`                // darwin | linux | windows（供跨系统 Shell 与路径映射）
	HostArch        string      `json:"host_arch"`              // arm64 | amd64
	HostShell       string      `json:"host_shell"`             // zsh | bash | pwsh | cmd
	SessionID       string      `json:"session_id"`             // 代码本机持有的会话 ID
	WorktreeID      string      `json:"worktree_id,omitempty"`  // 若启用 worktree 隔离，绑定其 lease ID
	RepoName        string      `json:"repo_name"`              // 用于构造外援设备挂载目录名
	RuntimeMode     string      `json:"runtime_mode"`           // read-only | workspace-write | full-access
	ExtraRoots      []ExtraRoot `json:"extra_roots,omitempty"`  // 可选：显式授权的外部目录或 "*" 全部目录
	CapabilityToken string      `json:"capability_token"`       // 仅对该租约有效的随机令牌
	InitialGen      uint64      `json:"initial_gen"`            // 初始 workspace_gen
	ExpiresAtUnixMs int64       `json:"expires_at_unix_ms"`
}
```

租约与外部目录规则：
- **默认最小范围**：当 `extra_roots` 为空时，每个租约在代码本机严格绑定到单一项目目录（或指定 worktree 根），不可跨目录访问。
- **具名外部目录（如 UE 引擎、共享 SDK、同级库）**：用户可在项目设置里显式添加只读外部根目录（如 `ue-engine -> UE_5.5`）；检测到 `.uproject` 等关联外部引擎的项目文件时，UI 可自动提示“检测到本机 UE 引擎目录，是否允许外援 Agent 只读查阅？”，由用户点一次确认写入项目配置。
- **通配 `*`（全部本机目录）**：用户可在项目设置或会话授权中显式配置 `*`，表示允许外援 Agent 访问代码本机全部路径（适合全权信任的个人设备，省去逐个列举外部依赖目录）。`*` 永远不会默认开启；默认以只读挂载，仅当同时设置 `read_only: false` 且会话为 `full-access` 时允许写入项目外路径。代码本机为 Windows 时，`*` 下按盘符投影为 `/.kong-ext/host/C/...`、`/.kong-ext/host/D/...`。
- **外部目录的挂载与缓存策略**：具名外部目录与 `*` 挂载在独立子路径（如 `<mount_root>/.kong-ext/<alias>/` 或 `<mount_root>/.kong-ext/host/`），全部采用**按需单文件读取、禁止目录预热、不开全盘 `fsnotify` 监听**，因此即使关联 50 GB 的 UE 引擎目录或开启 `*`，也不会产生扫描风暴或磁盘占用。
- **代码本机防休眠**：只要代码本机存在活跃租约且关联会话有运行中的 turn，代码本机自动持有一把防空闲休眠锁（macOS 复用 `IOPMAssertion`，Windows 使用 `SetThreadExecutionState`，Linux 使用 `systemd-inhibit`），所有关联 turn 结算后立即释放。
- 租约通过外援设备的活跃会话心跳自动续期（默认租期 5 分钟，每 60 秒续期）；会话关闭、用户取消或超过租期未续期时，代码本机立即吊销租约并停止 `fsnotify` 监听。
- **复用同一双向 Mesh `Link`**：会话创建方向为「代码本机 → 外援设备」，挂载运行后的 `wsfs.*`、`wsfs.changes` 订阅与 `workspace.*` 调用方向为「外援设备 → 代码本机」。外援设备必须直接通过 `HostDeviceKey` 复用当前已建立的双向 Mesh `Link`（[mesh-network.md](mesh-network.md#L68)），不另起独立反拨连接，确保单向网络 ACL 或 SSH 通道下反向调用同样可达。
- 所有 `wsfs.*` 和 `workspace.*` 请求都必须校验：`Principal` 是已配对设备且匹配租约归属设备、`capability_token` 有效、租约未过期。

### 4.2 文件面 RPC（`wsfs.*`）与变更订阅

| 方法 / 主题 | Lane | 预算 | Idempotent | Ordered | 作用与关键参数 |
| --- | --- | --- | --- | --- | --- |
| `wsfs.stat` | `LaneNormal` | 15 s | `true` | `false` | 按 `(root_alias, path)` 返回单路径 `stat`（类型、大小、mode、mtime、etag/version、symlink 目标）；`root_alias` 为空时指项目根 |
| `wsfs.readdir_plus` | `LaneNormal` | 15 s | `true` | `false` | 一次返回目录下批量条目的名称 + 完整 `stat`（支持分页游标），消除 `ls`/遍历的 N 次 RTT |
| `wsfs.read` | `LaneNormal` | 15 s | `true` | `false` | 按 `(root_alias, path, offset, length)` 分块读取小/中等源码文件（≤ 4 MiB 文件，单次上限 256 KiB） |
| `wsfs.read_bulk` | `LaneBulk` | 流式无总时限（遵守无进展超时） | `true` | `false` | 读取 > 4 MiB 的大文件/二进制资产（如 UE `.uasset`/`.pak`、大日志），绕过内存缓存直通流式读取，不挤占小源码并发 |
| `wsfs.write` | `LaneNormal` | 15 s | `false` | `true` | 按 `(root_alias, path, offset, data, truncate, mode, idempotency_key)` 写回代码本机，返回最新单调递增的 `write_seq` 与 `stat`；**更新已有文件时默认保留原 POSIX 权限位**，防止 Windows 外援覆盖 macOS/Linux 可执行脚本的 `0755` 权限 |
| `wsfs.mkdir` | `LaneNormal` | 15 s | `false` | `true` | 创建目录，返回 `write_seq` 与 `stat` |
| `wsfs.rename` | `LaneNormal` | 15 s | `false` | `true` | 原子重命名（支持 POSIX `replace: true` 覆盖已有目标，支撑“写临时文件 + rename”原子保存），返回 `write_seq` |
| `wsfs.remove` | `LaneNormal` | 15 s | `false` | `true` | 删除文件或空目录，返回 `write_seq` |
| `wsfs.lease.renew` | `LaneBackground` | 60 s | `true` | `false` | 续期活跃租约 |
| `wsfs.lease.release` | `LaneNormal` | 15 s | `true` | `false` | 显式释放租约并关闭代码本机侧监听 |
| 订阅主题 `wsfs.changes` | Log Topic | — | — | — | 按 `(attachment_id, after_gen)` 推送 `{workspace_gen, changed_paths[], origin_attachment_id, origin_write_seq, reset}`；附带来源标识用于抑制写入自回声 |

> **为什么拆出 `wsfs.read`（`LaneNormal`）与 `wsfs.read_bulk`（`LaneBulk`）？**  
> 按 [mesh-network.md](mesh-network.md#L119-L124)，`LaneBulk` 每条链路并发上限为 4，`LaneNormal` 并发上限为 32。将 ≤ 4 MiB 源码文件放在 `LaneNormal`，把 > 4 MiB 的大二进制文件切到 `LaneBulk` 并绕过内存缓存，既保证日常并发读源码低延迟，又防止打开大型二进制资产时冲爆内存缓存或阻塞小文件读取。

### 4.3 执行面 RPC（`workspace.*`）与 `ctrlmcp` 工具

外援设备在打开附着工作区会话时，自动往该会话的 `ctrlmcp` 注入以下 3 个工作区工具（普通本地会话不可见），底层分别调用代码本机的 3 个 RPC：

| MCP 工具名 | 代码本机 RPC | Lane | 作用与复用模块 |
| --- | --- | --- | --- |
| `workspace_exec` | `workspace.exec` | `LaneInteractive`（启动）+ 订阅流输出 | 复用 [remote_exec.go](../../internal/kongd/remote_exec.go)、`termsvc` PTY 与 `internal/agentsvc/services`。默认 `cwd` 设为租约绑定的 worktree，**天然运行在代码本机环境中，不限制调用项目目录外已安装的软件与工具链（如 UE UBT/UAT、Xcode、SDK）**；自动把参数和编译输出中的项目路径及已授权 `extra_roots` / `*` 路径与外援挂载路径双向映射；支持短命令同步返回与长命令流式输出。 |
| `workspace_search` | `workspace.search` | `LaneNormal`（预算 30 s） | 在代码本机直接执行 `rg`（内容正则）或 `fd`（文件名/glob），默认搜索项目根，也支持传 `root_alias`（或开启 `*` 后传本机路径）搜索 UE 引擎源码等外部目录；自动遵守 `.gitignore` 与跳过 `.git`；1 次 RTT 返回结构化匹配结果，路径统一映射回外援挂载路径。 |
| `workspace_git` | `workspace.git` | `LaneNormal`（预算 30 s） | 复用 [fs_methods.go](../../internal/kongd/fs_methods.go) 的 `fs.git_*` 与 worktree 能力，提供 `status` / `diff` / `log` / `branch` / `stage` / `commit` 等结构化操作，绝不让外援设备经虚拟盘扫描 `.git/objects`。 |

同时，附着工作区会话中以下三类能力必须明确路由到**代码本机**，避免落到外援设备：
- **后台服务（`service_start` / `service_stop` / `service_list` / `service_logs`）**：外援设备的 `ctrlmcp` 不在外援本地创建服务记录，而是携带代码本机 `SessionID` 与 `CapabilityToken` 直接经同一条 Mesh `Link` 转发回代码本机启动并托管（遵守 [scheduling-and-sessions.md](scheduling-and-sessions.md#L42-L52) 的独立存活与重启领养规则），确保 Dev Server / 测试服务在代码本机运行并可直接本机预览。
- **预览端口与设备截屏（`workspace.ports.*`、`workspace.loopback_ticket`、`portfwd.*`、`device_*`）**：同样经外援 `ctrlmcp` 薄转发回代码本机；在附着工作区会话中，`device_*` 未显式指定目标设备时默认指向**代码本机**，便于 Agent 直接查看本机运行中的网页或 UE 窗口。
- **聊天图片与文档附件（`pasted-images/`）**：用户在代码本机粘贴的截图不在项目代码目录内，须通过 `remote.Driver` 的 turn 输入通道随请求传入外援设备的内存或 ephemeral 临时目录（会话结束即删），不依赖项目 VFS 路径。
- **审批归属**：`workspace_exec` 与写类敏感操作统一由**代码本机**按本机项目审批规则和 `runtime_mode` 判定，需要确认时通过 `PendingRequest` 推给用户审批，不能由外援设备本地策略越权放行。

### 4.4 Tier 1 远端模型桥接 RPC

- 在代码本机提供本地 loopback HTTP 代理监听（仅绑 `127.0.0.1`，按会话签发短期 Bearer Token）。
- 新增 `ai.proxy.stream`（`LaneInteractive` 启动 + 流式响应），允许代码本机把兼容 Anthropic / OpenAI 协议的推理请求经 Kong Mesh 转发到已配对外援设备的 `aiProviders` 或其本地推理服务（Ollama / MLX / vLLM），实现“Agent 留在本机跑，只借远端 GPU 或模型网关”。

## 5. 统一 Go VFS 核心与一致性设计（`internal/wsfsclient`）

### 5.1 纯内存缓存与主动失效

- **缓存结构**：每个挂载实例维护独立的纯内存缓存：
  - 元数据表（path/inode → `stat` 与目录子项列表，TTL 无限直至收到失效事件或租约重置）；
  - 文件内容 LRU 块缓存（按 64 KiB 分页，单会话默认上限 256 MiB，超出即淘汰最久未读页，**绝不落盘**）；
  - **大文件绕过阈值（4 MiB）**：超过 4 MiB 的大文件不进入内存 LRU 缓存，改走 `wsfs.read_bulk` 流式分块直读，防止打开大型二进制资产或日志时把热源码缓存全部冲空。
- **读路径性能**：
  - 目录浏览通过 `wsfs.readdir_plus` 一次拉回全部子项元数据，预填充目录与子项 `stat` 缓存；
  - 重复读已缓存的源码、规则文件和 `stat` 直接命中内存（<0.1 ms，零网络往返）。
- **主动失效与写入自回声抑制**：
  - 代码本机对绑定项目目录开启 `fsnotify` 递归监听（排除 `.git/objects` 和忽略构建产物目录的高频噪音），变更后递增 `workspace_gen` 并通过 `wsfs.changes` 推送变更路径集合；
  - 推送事件携带 `origin_attachment_id` 与 `origin_write_seq`：外援设备若确认变更来自自己刚完成的写穿操作，直接忽略该自回声，避免刚写入内存的缓存下一毫秒被误清空；仅对外部修改立即清除内存与内核缓存（Linux FUSE `NotifyEntry`/`NotifyContent`、macOS FSKit / Windows WinFsp 对应失效回调）。

### 5.2 读写因果一致性屏障（消灭分布式脏读）

跨设备执行最常见的问题是：Agent 刚写完代码立刻调 `workspace_exec` 跑单测，或者 `workspace_exec` 刚跑完 `go generate` 后 Agent 立刻去读生成文件，如果只靠异步监听就会读到旧版本。本方案通过**写穿 + 序列号屏障**彻底解决：

```mermaid
sequenceDiagram
  participant Agent as 外援设备 Agent
  participant VFS as 外援设备 VFS 核心
  participant MCP as 外援设备 ctrlmcp
  participant Host as 代码本机 kongd

  Agent->>VFS: write(chunk 1..k) -> 句柄内存写缓冲合并
  Agent->>VFS: close() 触发同步 Flush() / fsync()
  VFS->>Host: wsfs.write(path, coalesced_data, idempotency_key)
  Host-->>VFS: ok (write_seq = 42, stat)
  VFS-->>Agent: Flush() / close() 返回成功

  Agent->>MCP: workspace_exec("go generate ./... && go test ./...")
  MCP->>VFS: 读取当前 latest_write_seq (= 42)
  MCP->>Host: workspace.exec(cmd, min_write_seq = 42)
  Note over Host: 确认 <= 42 的写全部落盘后再启动子进程
  Host-->>MCP: exit_code=0, output, workspace_gen=108, changed_paths=["gen_zz.go"]
  MCP->>VFS: 同步失效 changed_paths=["gen_zz.go"] 并推进 gen=108
  MCP-->>Agent: 返回命令输出

  Agent->>VFS: read("gen_zz.go")
  Note over VFS: 缓存已失效，必然从代码本机拉取最新版本
  VFS->>Host: wsfs.read("gen_zz.go")
  Host-->>VFS: 最新生成内容
  VFS-->>Agent: 返回最新内容
```

规则总结：
1. **句柄级写缓冲 + `Flush`/`Fsync` 同步写穿（严禁延迟到异步 `Release`）**：内核写文件时常拆成多次 `write(offset, buf)` 分块调用。`wsfsclient` 按打开文件句柄在内存中合并连续写入，避免每次 `write` 都产生串行网络 RTT；在**同步阻塞用户态 `close()` 返回的 `Flush` 钩子（以及 `Fsync` / WinFsp `Cleanup`/`Flush` / FSKit `synchronize`）**中一次性向代码本机提交 `wsfs.write` 并拿到递增的 `write_seq` 后再返回。**严禁**把写穿推迟到 FUSE 的异步 `Release` 回调（此时 `close()` 已返回，会破坏因果屏障）。
2. **执行前屏障**：每次调用 `workspace_exec` / `workspace_search` / `workspace_git` 都携带外援设备当前的 `latest_write_seq`，代码本机确保不晚于该序号的写全部落盘后再起进程。
3. **执行后同步失效**：上述三个 RPC 返回时，顺带附带执行期间捕获的 `changed_paths` 与最新 `workspace_gen`；外援设备 **先失效内存与内核缓存，再把工具结果交还给模型**。

### 5.3 `.git` 虚拟化与防扫描风暴

- **Worktree `.git` 问题**：代码本机创建的 Git worktree 中，根目录 `.git` 是一个文本文件，内容写着代码本机的绝对路径（如 `gitdir: /Users/dev/Kong/.git/worktrees/wt-1`）。外援设备无法解析这个路径。
- **处理方式**：
  - `wsfs` 在服务端把根目录 `.git` 虚拟投影为一个**只读的轻量目录**：仅提供虚拟生成的 `.git/HEAD`（反映当前分支名或 detached HEAD commit）和 `.git/config` 最小安全子集（不含凭据和宿主机绝对路径）；隐藏 `.git/objects`、`.git/pack`、`.git/logs` 等目录，防止远端工具误扫对象库。
  - `.gitignore` 正常可读，使 Agent 和辅助工具仍能识别忽略规则。
  - 所有真实 Git 读写与 diff 操作通过 `workspace_git` 或 `workspace_exec` 在代码本机执行。
- **防扫描风暴与误跑本地重命令保护**：
  - 默认把高频超大目录（`node_modules`、`target`、`build`、`.venv`、`.next`、`DerivedData`、`.gradle`、`Intermediate`、`Saved`）标为“按需单文件访问”：允许按已知路径打开单个文件（如读取某个包的类型定义），禁止目录预热，并对 `readdir_plus` 强制分页上限（单页最多 512 项）。
  - 针对无法彻底关闭内置 Shell 的引擎（Codex / Antigravity / Cursor），外援 VFS 对单挂载点实施短窗口异常遍历/批量写入检测（例如 2 秒内连续触发数千次目录扫描或大量构建产物写入）：触发后对非交互遍历限流保护 Mesh 链路，并记录事件向会话注入纠偏提示，引导改用 `workspace_search` / `workspace_exec`。

### 5.4 安全边界

- **根目录隔离与显式放权**：
  - 项目根与每个具名 `extra_roots` 均各自通过独立受限根目录句柄（Go 1.24+ `os.Root`）访问，拦截 `..` 穿越与指向授权目录外的符号链接读写；
  - 仅当用户显式配置了 `extra_roots` 通配符 `*` 时，才允许 `wsfs` 与 `workspace_search` 访问代码本机上的任意路径；未配置 `*` 时所有目录外路径一律拒绝。
- **读写权限硬执行**：
  - 当租约 `runtime_mode == "read-only"` 时，代码本机直接拒绝所有 `wsfs.write`/`mkdir`/`rename`/`remove` 以及写类 `workspace_exec`；
  - 具名 `extra_roots` 与 `*` 默认强制只读；仅在同时显式关闭 `read_only` 且会话为 `full-access` 时才允许写入项目外路径。
- **审计与授权**：沿用现有设备配对鉴权（`authorizeLinkRequest`）与 `remote.exec` 审计日志，每条 `workspace.exec` 及外部根访问审计记录关联 `attachment_id`、`session_id` 和调用设备公钥。

### 5.5 跨操作系统语义、防内核假死与长路径处理

1. **跨操作系统双向兼容（如 Windows 代码本机 ↔ macOS/Linux 外援设备）**：
   - **Shell 环境感知**：`WorkspaceAttachment` 携带 `host_os`、`host_arch`、`host_shell`，注入外援会话的持久化系统指令与 `workspace_exec` 描述，避免 macOS 外援 Agent 往 Windows 代码本机发送 `export` / `bash` 专属语法。
   - **路径双向规范化**：`workspace_exec` 与 `workspace_search` 的路径映射统一处理 `\` ↔ `/`、Windows 盘符（`D:\...` ↔ `/.kong-ext/host/D/...`）以及编译报错行号格式（`file.cpp(42)` 与 `file.cpp:42`）。
   - **权限位保护**：跨系统编辑已有文件时，`wsfs.write` 默认保留代码本机原 POSIX mode，防止 Windows 侧保存时清掉脚本执行位。
   - **原子保存与 Windows 句柄语义**：`wsfs.rename` 支持 POSIX 原子覆盖；WinFsp 适配层正确支持打开状态下标记 `delete-on-close`（`SetFileDisposition`），且 Windows 宿主机文件操作统一使用长路径前缀（`\\?\`）避开 260 字符上限。
2. **断网/重启时的 VFS 防内核假死**：
   - 所有 `wsfs.*` 调用受明确 deadline 约束（默认 10–15 s）；当 Mesh 链路状态进入 `Down`（非 `Restarting`）时不等超时立即失败，向 OS 内核返回 `EIO` / `ETIMEDOUT`，绝不无限阻塞内核文件系统线程导致进程进入不可中断状态。
   - 链路处于 `Restarting` 时最多等待短宽限期（15 s），超时同样立刻返回错误。
   - 卸载挂载点时按固定顺序执行：先终止 ephemeral Agent 进程组 → 正常卸载；若被外部进程占用超时，执行平台强制卸载（Linux lazy unmount、macOS force unmount、WinFsp 强制关闭卷句柄），确保绝不拖死外援设备。

## 6. 三端挂载适配层设计（`internal/wsfsmount`）

### 6.1 统一抽象与失败语义

三端实现同一个极简 Go 接口：

```go
type MountHandle interface {
	MountPoint() string
	InvalidatePath(relPath string)
	InvalidateAll()
	Unmount(ctx context.Context) error
}

type Mounter interface {
	CheckAvailable() error
	Mount(ctx context.Context, core *wsfsclient.Core, mountPoint string) (MountHandle, error)
}
```

- **严格单一模式**：外援设备在对外宣告自身支持附着工作区前（以及收到创建请求时）必须调用 `CheckAvailable()`。
- 若环境未就绪（例如 Linux 容器没有 `/dev/fuse`、macOS 尚未启用 FSKit 扩展、Windows 未安装 WinFsp 驱动），直接返回结构化错误码（`mount_unavailable` + 平台具体原因与启用指引），**不做任何降级模式**。

### 6.2 macOS（26.0+）：FSKit

- **SDK 版本门槛与挂载方式**：
  - `FSGenericURLResource` 在 Apple FSKit V2（**macOS 26.0**）引入（macOS 15.4 V1 仅支持块设备 `FSBlockDeviceResource`，不支持抽象 URL 挂载），因此 macOS 端最低要求 **macOS 26.0**，且外援设备必须安装 `Kong.app`（纯命令行 server tarball 无法向系统注册 App Extension）。
  - 在 **macOS 27.0+（FSKit V3）** 上优先使用 `FSClient.shared.mountSingleVolume`（系统托管挂载于 `/Volumes/` 下）与 `FSVolumeDataCacheHandler`（`FSKernelCacheCoherencyActionInvalidate` 主动失效内核缓存）；在 **macOS 26.x** 上通过 `/sbin/mount -F` 挂载自定义 `kongws://` URL 资源。
- **架构**：在 `Kong.app` 内新增 Swift App Extension `KongFSKitExtension`，继承 `FSUnaryFileSystem`，在 `Info.plist` 中声明 `FSSupportedSchemes: ["kongws"]`。
- **进程桥接**：外援设备 `kongd` 在用户私有目录（App Group 目录）下按挂载实例创建 Unix Domain Socket；`KongFSKitExtension` 仅做薄协议转发，把 `lookupItem` / `enumerateDirectory` / `read` / `write` / `synchronize` / `createItem` / `removeItem` / `renameItem` 等回调映射为二进制帧发给 `kongd` 的 `internal/wsfsclient`。
- **防 Spotlight 与 Finder 干扰**：
  - 挂载时携带 `MNT_DONTBROWSE`（`nobrowse`），不在 Finder 侧边栏与桌面弹出卷图标；
  - `wsfsclient` 在虚拟根目录中始终虚拟暴露只读空文件 `.metadata_never_index`，阻止 Spotlight 索引整个远端仓库。
- **受限 Entitlement 与构建签名**：`com.apple.developer.fskit.fsmodule`（及 27.0+ 的 `com.apple.developer.fskit.mount`）属于 Apple 受限 Entitlement，`fskitd` 拒绝加载本地 ad-hoc 签名扩展。[build-creation-bundle.sh](../../script/build-creation-bundle.sh) 必须在 `.appex/Contents/embedded.provisionprofile` 中嵌入开启了 FSKit Capability 的 Developer ID Provisioning Profile，随 `Kong.app` 一起签名、公证和安装。
- **首次启用引导**：macOS 不会静默启用第三方 FSKit 扩展，用户安装后需在「系统设置 → 通用 → 登录项与扩展 → 文件系统扩展」中开启一次。当 `CheckAvailable()`（通过 `FSClient.shared.installedExtensions` 检查 `isEnabled`）检测到扩展未启用时，UI 显示明确引导卡片并提供一键打开系统设置面板入口（27.0+ 直接调用 `FSClient.shared.openFileSystemExtensionsSettings()`）。

### 6.3 Linux：FUSE3

- **架构**：使用纯 Go `github.com/hanwen/go-fuse/v2` 直接对接内核 `/dev/fuse`（纯用户态、免 root、保持 `CGO_ENABLED=0`）。
- **挂载路径**：`$XDG_RUNTIME_DIR/kong/ws/<attachment_id>/<repo_name>`（若未设置 `XDG_RUNTIME_DIR` 则回退至 `$HOME/.cache/kong/ws/...`，仅存放空挂载点目录，不落盘文件内容）。
- **性能选项**：启用 `readdirplus`、`DirectMount`（FUSE3），属性与目录项内核缓存超时设较长值，由 `fsnotify` 推送触发 `NotifyEntry` / `NotifyContent` 主动失效，大幅降低重复 `stat` 延迟。

### 6.4 Windows：WinFsp

- **架构**：通过纯 Go `syscall.NewLazyDLL` 与 `golang.org/x/sys/windows` 直接动态调用 `winfsp-x64.dll` / `winfsp-a64.dll` 原生 C ABI（`FspFileSystemCreate` / `FspFileSystemSetMountPoint` / `FspFileSystemStartDispatcher`），将回调直接转发给共用的 `internal/wsfsclient.Core`。**不引入依赖 CGO 的 `cgofuse`**，确保 [build-windows.sh](../../script/build-windows.sh) 与 [build-server-tarballs.sh](../../script/build-server-tarballs.sh) 保持 `CGO_ENABLED=0` 跨平台交叉编译。
- **挂载路径**：挂载到用户本地空 NTFS 目录（`%LOCALAPPDATA%\Kong\ws\<attachment_id>\<repo_name>`），**不分配盘符**，避免占用盘符字母和污染资源管理器。
- **Callback frames**: WinFsp passes each argument of a callback in one machine word. Every callback declares the parameter count of `FSP_FILE_SYSTEM_INTERFACE` in `winfsp.h` and reads 32-bit and 8-bit arguments through a mask; [mount_windows_abi_test.go](../../internal/wsfsmount/mount_windows_abi_test.go) checks the counts. 32-bit Windows reports the mount as unsupported instead of running the callbacks with a wrong frame.
- **Names in the spelling of the host**: Windows matches names without regard to case, and WinFsp hands the mount names it put together itself in upper case, such as the old name of a rename and the directories of a new name. The workspace host may tell two spellings of a name apart, as Linux does. Before a name is used, each part of it is looked up in the listing of the directory above and spelled the way the host spells it. From the first part that has no match on, the name stays as it came, which is what a new name is made with.
- **Open files**: WinFsp asks for the context of a file node, not of a handle. While a name is open, every later Open of it is answered the context the name already has, until the last handle closes.
- **Directory listings**: after each change in a directory Windows asks for the whole directory again, and listing it costs the host one stat per entry. The mount keeps the listing of a directory for one second and enters the changes made through the mount into it, so making n files in one directory no longer asks for that directory n times.
- **驱动安装与权限**：
  - 随 Kong Windows NSIS 安装包（[build-windows.sh](../../script/build-windows.sh)）安装一次经微软签名的 WinFsp 驱动（Kong 已有 Windows 驱动打包经验，见 [build-win-vdd.ps1](../../script/build-win-vdd.ps1)）；
  - 安装完成后，日常启动 `KongServer.exe` 挂载与卸载工作区均以普通用户权限运行，无需管理员权限。
  - **发布许可要求**：WinFsp 为 GPLv3（附开源例外）与商业授权双许可；Kong 若以闭源商业形式随安装包分发 WinFsp，发布前需具备对应 WinFsp 商业授权。
- **防索引**：挂载卷关闭系统索引属性并设置隐藏目录属性，减少 Windows Search 与 Defender 对虚拟挂载点的无意义全盘扫描。

## 7. 多引擎适配与项目配置边界

### 7.1 引擎适配矩阵

| 引擎 | 文件读写、规则与 Diff | 搜索 / 构建 / 测试 / Git | 额外启动约束 |
| --- | --- | --- | --- |
| **Claude Code** | 原生 `Read`/`Edit`/`Write` 走 VFS；`CLAUDE.md`、rules、原生 diff 全保留 | 启动时传 `--disallowedTools Bash,Grep,Glob`，并由 `ctrlmcp` 注入 `workspace_exec` / `workspace_search` / `workspace_git` | 传 `--setting-sources user`，避免在外援设备误执行仓库内的 project hooks 或 `.mcp.json` |
| **Pi**（[pi/driver.go](../../internal/agentsvc/pi/driver.go)） | 原生走 VFS | Pi 扩展层直接接管 `bash` / `grep` / `find` 路由至代码本机 `workspace_*` | 无需额外提示词约束，完全透明 |
| **Codex**（[codex/dynamic_tools.go](../../internal/agentsvc/codex/dynamic_tools.go)） | 原生读文件与 `apply_patch` 走 VFS；`AGENTS.md` 自动生效 | 通过 `RegisterDynamicTool` 注入 `workspace_exec` / `workspace_search` / `workspace_git`，配合 `DeveloperInstructions` 引导所有搜索、编译、测试和 Git 命令调用 `workspace_*` | 因 VFS 是真实目录，即便模型偶发调用内置命令读取小文件也不会报错或读到空目录 |
| **Antigravity / 通用 ACP**（Cursor / Kimi / Grok / OpenCode） | 原生读写、规则、子代理与 diff 全走 VFS | 通过 `ctrlmcp` 注入 `workspace_exec` / `workspace_search` / `workspace_git`，并注入系统指令引导重操作回代码本机 | 禁用外援设备加载仓库内本地可执行 MCP |

> **上下文压缩后保持路由指令**：附着工作区的系统指令（代码本机 `host_os`/`host_shell`、`workspace_*` 与 `service_*` 路由规则、可用 `extra_roots` 列表）作为持久化 system/developer 指令模板在每轮/压缩恢复时自动保留，不随对话历史压缩丢失。

### 7.2 仓库配置边界：纯文本规则 vs 可执行配置

- **纯文本规则与文档**：`AGENTS.md`、`CLAUDE.md`、`.claude/skills/`、项目文档直接经 VFS 读取，在所有引擎下原生生效。
- **可执行配置**：仓库里的 `.mcp.json`、git hooks、Claude repo hooks、项目脚本**严禁在外援设备本地启动**（缺少依赖且存在环境错配风险）。需要提供给远端会话的项目级 MCP 工具，统一在代码本机启动并经 `ctrlmcp` 桥接。

## 8. 统一调用入口、会话归属、多机 Swarm 与零残留清理

### 8.1 统一调用入口（UI / Session 内 MCP / CLI / Swarm / 定时任务）

远程附着工作区不是单纯的 UI 交互，而是统一放在 `agentsvc.Service` 的会话创建与设备放置层。借助 Kong 统一的 `ctrlmcp.Gateway`（见 [scheduling-and-sessions.md](scheduling-and-sessions.md#L31-L34)），以下入口共用同一套判定与执行路径：

| 入口 | 调用方式 | 说明 |
| --- | --- | --- |
| **UI（桌面 / 手机）** | 在本地项目下新建会话（或已有会话切换设备/引擎）时选择其他已配对设备的 Agent | 本机签发租约，外援设备挂载虚拟盘执行；Timeline 与 Diff 留在本机 |
| **Session 内 Agent 调度（MCP）** | 复用现有 `session_targets` 与 `session_start`（[session_capabilities.go](../../internal/agentsvc/session_capabilities.go#L337-L361)），扩展 `workspace_attach` 参数 | 主会话 Agent 可先查 `session_targets` 发现支持挂载的外援设备与可用引擎，再调 `session_start`（配合 `server_id`/`device_requirements`、`use_worktree`、`wake_when_done`）派单给外援 Agent，完成后自动唤醒主会话 |
| **CLI（终端 / 脚本 / Session 内命令）** | 自动暴露为 `kong session targets` 与 `kong session start`（支持 `--server-id`、`--attach-workspace`、`--use-worktree`、`--wake-when-done`） | 无需打开 UI，在命令行、自动化脚本或会话内部 shell 中即可调度外援 Agent 加入当前本机项目 |
| **Swarm 与定时任务** | `swarm_manage`（[tools_add.go](../../internal/agentsvc/sched/swarm/tools_add.go#L34)）与 `schedule_save` 指定目标设备或 `device_requirements` | 同一场本机项目的 Swarm 可同时调度本机与多台外援设备并发干活；定时任务可按设备条件自动调度到外援设备 |

统一判定规则与工作区策略：
- **能力发现**：外援设备在设备能力与 `session_targets` 中回报 `supports_attached_workspace: bool`（由本机 `Mounter.CheckAvailable()` 实时判定）及可用引擎列表。
- **附着模式判定**：当 `project_id` 归属**代码本机**而目标 `server_id` 指向**另一台已配对设备**时，通过 `workspace_attach` 控制：
  - `attach`（本机项目派单到远端设备时的默认值）：签发 `WorkspaceAttachment`，走 Tier 2 纯内存虚拟挂载 + 代码本机执行；
  - `remote_native`（仅显式指定时）：走 Tier 3（[remote/driver.go](../../internal/agentsvc/remote/driver.go) 现有行为），直接使用外援设备本地已有仓库。
- **直连项目根 vs Worktree（照顾大型工程）**：单外援会话支持**直接附着项目根（`direct` 模式）**，不强制建 worktree——这对 50 GB 级别 UE 工程（Windows NTFS 无 APFS `clonefile`，且含大量未入 Git 的 `Content`/`Intermediate`）至关重要；当同项目并发多个外援会话、Swarm 多 worker 并行或用户显式勾选 `use_worktree` 时，才在代码本机分配独立 worktree。

### 8.2 会话归属与 `remote.Driver` 扩展

- **代码本机持有完整会话事实**：`Project`、`Session`、Worktree 租约、`engine_session_state` 历史记录、审批队列、Swarm 留言板全部留在代码本机。
- **扩展 [remote/driver.go](../../internal/agentsvc/remote/driver.go)**：
  - **跳过远端 `agent.project.add`**：现有 `remote.Driver.OpenSession` 新建会话时默认先调用远端的 `agent.project.add(root_path: cwd)`。当 `cfg.AttachedWorkspace != nil` 时，必须**跳过 `agent.project.add`**（代码本机的 `cwd` 在外援设备上不存在，且不能污染外援设备 `kong.db` 项目列表），直接调用 `agent.session.create(attached_workspace, ephemeral: true)`（支持无 `project_id` 的临时附着会话创建）。
  - 外援设备收到带 `attached_workspace` 的请求后：先通过 `Mounter.Mount` 挂出虚拟目录 → 配置 `ctrlmcp` 注入 `workspace_*` 并将 `service_*` / `device_*` 路由指向代码本机 → 以该挂载路径为 `cwd` 拉起目标引擎会话 → 通过现有 `SessionEvent` / `PendingRequest` 流回传进度与审批。
  - **外援重启后的恢复回退**：由于外援设备上的 ephemeral 会话不持久化，若 `ResumeNativeThreadID` 对应的远端会话已不存在（如外援设备重启过），代码本机不报 `session_not_found` 失败，而是自动签发新 `WorkspaceAttachment` 并通过 [cross_agent_handoff.go](../../internal/agentsvc/cross_agent_handoff.go) 的 `BuildPortableHistoryHandoff` 在外援设备无缝重建新挂载会话。
  - `TurnDiff`：当会话处于附着工作区模式时，代码本机直接基于本地项目/worktree 计算 diff，不在外援设备跨网执行 `git diff`。

### 8.3 多机 Swarm 协作

- 扩展 [swarm/tools_add.go](../../internal/agentsvc/sched/swarm/tools_add.go) 与调度器配置，允许为 Swarm 成员指定 `device`（外援设备）与 `workspace: "share"`。
- 代码本机为每个外援 worker 分配独立的本地 APFS/Git worktree 与独立 `WorkspaceAttachment`；各外援设备上的 Agent 互不干扰地并行修改各自挂载的 worktree，完成后在代码本机直接 review diff 并合并。

### 8.4 断线与切换恢复

- **短暂波动或服务重启（<15～30 s）**：复用 [mesh-network.md](mesh-network.md) 的 `Restarting` 宽限期、路径自动切换与幂等键机制，VFS 租约与会话自动续流。
- **外援设备长时间掉线或崩溃**：代码本机终止当前未完成 turn、吊销租约；用户可在同一会话里直接切换回代码本机或其他在线设备继续干活，复用 [cross_agent_handoff.go](../../internal/agentsvc/cross_agent_handoff.go) 的 `BuildPortableHistoryHandoff` 无缝交接上下文。

### 8.5 外援设备“零项目残留”清理机制

1. **内存级缓存**：VFS 缓存全部驻留进程内存，会话关闭或租约释放即卸载挂载点并释放内存。
2. **会话不入库**：`ephemeral: true` 的远端附着会话不写入外援设备本地的 `kong.db` 项目列表与会话历史。
3. **按引擎真实进程模型消除 CLI Transcript 残留（不破坏登录态与共享进程池）**：
   - **Claude Code**（[claude/probe.go](../../internal/agentsvc/claude/probe.go)）：**保持原 `CLAUDE_CONFIG_DIR` 不变**（在 macOS 上覆盖 `CLAUDE_CONFIG_DIR` 会导致 Keychain 服务名哈希变化而丢失登录态），直接启用原生 `--no-session-persistence` 阻止 transcript 落盘。
   - **Codex**（[codex/driver.go](../../internal/agentsvc/codex/driver.go)）：多会话共享常驻 `codex app-server` 进程，在 `thread/start` 中传原生 `ephemeral: true`（`ThreadStartParams.Ephemeral`），使该线程不持久化 rollout JSONL。
   - **Antigravity**（[antigravity/client_service_pin.go](../../internal/agentsvc/antigravity/client_service_pin.go)）：多会话共享 `agy` 进程池，在外援本地记录 ephemeral 会话映射的 `<conversation-id>`，会话关闭时精准删除 `appDataDir/brain/<conversation-id>/` 目录。
   - **通用 ACP / Pi**：优先传对应 CLI 的无持久化参数；无该参数的外部 CLI 则在会话结束时按会话 ID 清理其对应单会话缓存文件，不改动全局认证凭据路径。
4. **崩溃后自清理**：外援设备 `kongd` 每次启动时自动扫描 `<ws-mount-root>`、临时附件目录与记录的 ephemeral `<conversation-id>` 清理表，强制卸载并删除上次异常退出残留的孤儿挂载点与单会话产物。

## 9. 硬不变量与非目标

### 9.1 硬不变量

- **唯一挂载架构**：全平台只维护 FSKit / FUSE3 / WinFsp 一套虚拟挂载路径；不引入 MCP-only 降级模式或旧版 macOS SMB 兼容路径。
- **授权根目录硬隔离**：未配置 `*` 时，`wsfs` 与 `workspace_search` 所有文件访问必须严格落在项目根或显式授权的 `extra_roots` 各自 `os.Root` 句柄内，拒绝越界与符号链接逃逸；通配 `*` 仅能由用户显式开启，绝不默认生效。
- **零源码落盘**：外援设备硬盘不持久化任何项目源码、对象库或附着会话的 CLI transcript。
- **因果一致性**：所有 `workspace_exec` / `workspace_search` / `workspace_git` 必须等待 `<= min_write_seq` 全部落盘后才执行；外援设备必须先按返回 `changed_paths` 失效本地 VFS 缓存，再把工具输出交给模型。
- **VFS 永不无限阻塞**：网络超时或 Mesh 链路 `Down` 时，VFS 必须在 deadline 内向内核返回 `EIO`/`ETIMEDOUT`；卸载超时时必须支持强制卸载，不拖死外援设备。
- **代码本机持有审批与后台服务**：命令审批、`service_*` 后台服务和默认 `device_*` 目标归属代码本机；大文件（> 4 MiB）绕过 VFS 内存缓存走 `LaneBulk`。
- **统一注册表、能力层与入口**：新增 RPC 全部声明在 [methods_table.go](../../internal/kongproto/methods_table.go)；工作区工具全部声明在 `ctrlmcp.Gateway`；UI、Session 内 MCP、CLI、Swarm、定时任务统一走 `agentsvc.Service` 附着判定；本地 worktree 生命周期继续遵守 [worktrees.md](worktrees.md) 的单一 busy 规则与脏修改保护。

### 9.2 非目标（Non-Goals）

- 不自研类似 LayerFS 的内容寻址仓库或 CoW 分支文件系统（直接使用代码本机 Git / APFS worktree）。
- 不兼容旧版 macOS（低于 macOS 26.0，缺少 `FSGenericURLResource`），也不支持无挂载能力的受限容器降级模式。
- 不在外援设备本地运行代码仓库里的 hooks、构建脚本或 `.mcp.json` 本地进程。
- 不将手机端（iOS / Android）作为外援 Agent 执行节点（手机端仍只作为控制与审批客户端）。

## 10. 分阶段实施与验证计划

| 阶段 | 范围 | 核心产出 | 验证方式 |
| --- | --- | --- | --- |
| **Phase 1：Tier 1 远端模型桥接** | 本地 Agent 借用已配对设备的 AI Provider / 本地模型端口 | `ai.proxy.stream` + 本机 loopback HTTP 代理 + 模型选择器显示远端设备模型 | `./script/test.sh ./internal/kongd ./internal/aiprovider`；本地 mock 推理端点经双节点内存 Mesh 端到端流式转发测试 |
| **Phase 2：代码本机 `wsfs` + `workspace_*` + `remote.Driver` 附着协议** | `internal/wsfs` 服务端（租约、`os.Root` 隔离、`extra_roots` 与 `*` 授权、文件原语与 `read_bulk`、权限位保留、`fsnotify` 变更流与自回声标识、`.git` 虚拟化、本机防休眠锁）、`workspace_exec/search/git`（含跨 OS 路径映射与本机审批）、`service_*`/`device_*`/附件经双向 Mesh `Link` 转发、`remote.Driver` 免 `project.add` 附着创建与重启 handoff 重建、各引擎原生 ephemeral 无残留接入 | `methods_table.go` 声明、`internal/wsfs`、`ctrlmcp` 工作区与调度能力、`remote.Driver` 与各引擎 ephemeral 扩展 | 单元测试覆盖符号链接逃逸拒绝、`extra_roots` 与 `*` 权限边界、`read-only` 写拒绝、跨 OS 路径/权限位保留、`write_seq` 因果屏障、自回声过滤、Claude/Codex/AGY 无残留策略、CLI `kong session start --attach-workspace`；遵循不启真实外部 CLI 的规则使用 fake/replay 测试 |
| **Phase 3：统一 Go VFS 核心 + Linux FUSE3 & Windows WinFsp** | `internal/wsfsclient`（纯内存 LRU、>4 MiB 大文件绕过缓存、句柄级写缓冲与 `Flush`/`Fsync` 同步写穿、主动失效、防扫描风暴与异常限流、断链防假死与强制卸载）+ `mount_linux.go`（纯 Go `go-fuse/v2`）+ `mount_windows.go`（纯 Go `NewLazyDLL` 调 `winfsp-*.dll`，保持 `CGO_ENABLED=0`）+ Windows NSIS 安装包集成 WinFsp | 可在 Linux 与 Windows 挂载远端工作区并跑通 `workspace_*` 因果一致性，不破坏 macOS 交叉编译链 | `./script/check-build-matrix.sh` 交叉编译通过 + Linux 真实 `/dev/fuse` 集成测试 + Windows 真机/VM WinFsp 空目录挂载、无盘符污染、`Flush` 写穿、断网防卡死与 `go test` 因果一致性验收 |
| **Phase 4：macOS FSKit 挂载扩展（macOS 26.0+）** | `KongFSKitExtension`（`FSUnaryFileSystem` + `FSGenericURLResource`，27.0+ 启用 `FSClient.mountSingleVolume` 与 `FSVolumeDataCacheHandler`）+ Unix Socket 桥接 + `MNT_DONTBROWSE` / `.metadata_never_index` + Developer ID FSKit Provisioning Profile 嵌入 [build-creation-bundle.sh](../../script/build-creation-bundle.sh) + 首次启用系统设置引导 | macOS 26.0+ 零 kext 原生签名挂载 | 通过 `cua-pool` macOS 26+ 隔离 VM 验收签名扩展加载、挂载、无 Spotlight 扫描、断网防卡死、卸载与断线清理；验证 Claude / Codex / Antigravity / Pi 端到端行为 |
| **Phase 5：产品入口与多机 Swarm** | 桌面/移动端会话创建器支持为本地项目选择“其他设备上的 Agent（附着当前项目）”；项目设置支持配置 `extra_roots` 与 `*`（检测 `.uproject` 等外部引擎自动提示用户一键确认）；Swarm 与定时任务跨设备调度（支持 `direct` 与 `worktree` 策略）；双语文案同步（`locales/en.json`、`locales/zh-Hans.json`） | UI 入口、外部目录配置与检测提示、FSKit 启用引导卡片、Swarm 跨机调度、双语文案与 `mygo i18n check` | `go tool mygo vet .`、diff 范围 `ui.Tester` 无头测试 + `cua-pool` 交互验收 |
