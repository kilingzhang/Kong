# 多设备全通道自动组网、单一客户端内核与 SQLite 单库统一详细设计文档

- **状态**：已废弃（Status: Superseded by [mesh-and-store.md](mesh-and-store.md) — 历史重构实施记录）
- **复杂度**：`L3 High-Risk / Architectural`
- **日期**：2026-11-25
- **关联上下文**：整合多设备全通道组网重构与客户端/服务端边界统一结论（桌面端与移动端共用唯一客户端实现，差异仅限底层连接方式与宿主 OS 外壳）
- **适用范围**：`internal/kongdb`（新增）、`internal/kongd`、`internal/agentsvc`、`internal/applecloud`、`internal/nodebridge`、以及根包 `package main` 全量客户端与设置界面
- **设计基准**：零历史兼容包袱、不保留散装 JSON/TOML 双写、不保留桌面/移动双套业务分叉；完整保留全部 5 条传输通道及其原生加密/登录能力。

---

## 1. 设计背景与核心目标

### 1.1 现状问题清单
1. **服务端缺少统一数据库，状态散落近二十个文件**：`kongd` 与 `agentsvc` 未接入 SQLite，`hosts.json`、`hosts.toml`（含删除墓碑）、`paired-clients.json`、`icloud-mesh-token.json`、`mesh-roster.json`、`mesh_profile.json`、`node_config.json`、`node_secrets.json`、`workspace_layout.json`、`remotehost.json`、`resource_protection.json`、`state.json`、`agent_store.json`、`drafts.json`、`scheduled_tasks.json` 及各引擎会话快照全部手写文件原子替换。
2. **扫码、本地存储、iCloud 三套数据结构割裂，iCloud 握手过度复杂**：同一台主机的连接信息被拆成 `PairingBundle`、`HostRecord`、`CloudHostCard` 三套结构；iCloud 同时写 CloudKit 与 64 字节键上限的 `NSUbiquitousKeyValueStore`，并叠加了 `CredentialRequest`、HPKE `CredentialGrant`、`/api/icloud/exchange`、26 次退避轮询、2 小时未用清理和 15 分钟吊销墓碑，但桌面端 `kongd` 反倒没有自动拉取同账号主机完成建联。
3. **通道准入与业务权限耦合**：连入设备被拆成 `tailscale_owner`、`tailscale_identified`、`paired_bearer`、`login_server`、离线 14 天 `DeviceCert` 等多种身份头衔，散落大量权限特判。
4. **客户端入口与重连缺乏纪律**：桌面端混入无意义的“切换远端入口”功能；移动端跨所有机器并发测速抢连、断线自动跳往其他机器；拨号器不区分“通道未开启”“本机无对应网络”“凭证已失效”与“暂时网络超时”，存在盲目重试。
5. **桌面端与移动端客户端严重分叉（违背单一客户端原则）**：
   - **50+ 处 `shouldUseRemoteFS` 本地磁盘直读捷径**：桌面端连本机时绕过 `kongd` 直接 `os.ReadDir` / `os.ReadFile`，导致同一套文件树、预览、媒体加载维护两套代码路径；
   - **`a.server.client` 旁路与 `a.hub` 历史残余并存**：多处业务代码绕过 `GatewayClient` 直接读写 `a.server.client`，同时残留旧 1-to-N 时代的 `serverHub` 双份投影状态；
   - **滥用 `isDesktopPlatform()` 屏蔽服务端功能与个人偏好**：「设备与网络」硬拆成桌面本机、移动入口、远端节点 **3 套平行页面**；SSH 节点添加/导入弹窗、Tailscale 登录弹窗、共享桌面宿主设置、资源保护、Kong CLI、Creation Mode 以及 `MeshProfile` 中的快捷键/密度/内容最大宽度均被错误绑在“客户端是否为桌面端”上，导致手机/iPad 管理 Mac/Linux Server 时大量功能缺失。
6. **重复造轮子与未接通模块残留**：`internal/kongnet/mesh`（独立 UDP 签名组播信标、离线 14 天证书）、`internal/kongnet/session`、`internal/kongnet/sim`、`internal/kongd/relay/{roster_coord,udp_relay}.go` 与主路径重叠。

### 1.2 六大核心设计目标
1. **单库统一持久化**：引入纯 Go SQLite（`modernc.org/sqlite`），所有服务端业务、配置、节点与配对状态统一存入 `<StateDir>/kong.db`（WAL 模式），彻底清除散装 JSON/TOML。
2. **五条传输通道完整保留**：`lan`、`tailscale`、`p2p`、`relay`、`ssh` 各自的底层加密与原生登录认证机制 100% 保留。
3. **单一 `NodeCard` 贯穿全链路**：定义无 iCloud 直接组网所需的标准「节点连接名片（`NodeCard`）」；扫码配对、在线节点刷新、本地数据库存储均使用同一结构；**iCloud 仅作为自动同步 `NodeCard`（附加密凭证）的云端共享表**。
4. **业务权限严格两档化**：各通道完成各自的身份核验后，进门后的业务权限只分 `PrincipalLocal`（本机同 UID Unix Socket）与 `PrincipalExternal`（全部外部网络设备，权限完全一致）。
5. **固定客户端入口 + 有纪律的分通道状态机**：桌面端恒连本机 `unix://`；移动端固定只连用户选定的入口主机；拨号与重连严格区分“未开启/本机不支持”“鉴权硬错误”“暂时网络不通”，杜绝盲目重试与擅自切机。
6. **桌面与移动完全同一套客户端内核**：除底层入口连接方式（本机 `unix://` vs 网络通道）与极薄宿主 OS 外壳外，桌面端与移动端的业务通路（100% 经 `GatewayClient`，零本地文件直读）及设置页功能完全一致，仅按视口尺寸与触控/键鼠自适应交互排版。

---

## 2. 总体拓扑与客户端/服务端边界

```mermaid
flowchart TB
    subgraph SingleClient["唯一客户端内核（桌面与移动同一套代码 · 100% 经单一 GatewayClient 通信）"]
        MacShell["macOS 外壳：固定连 unix://server.sock + 按需拉起本机守护进程 + 托盘/Finder"]
        MobileShell["iOS / iPadOS 外壳：固定连用户选定的 1 台入口 Server + 灵动岛/后台保活/扫码"]
    end

    subgraph Cloud["Apple iCloud Private Database（KongMeshZone）"]
        SyncTable["NodeCard 同步表（仅充当免扫码中转站）<br/>recordName = host_id<br/>明文：NodeCard JSON · 加密：access_token / relay_secret"]
    end

    subgraph Mesh["Kong Server 节点网（每节点单库 kong.db）"]
        ServerA["Mac Server A（kong.db）<br/>LAN / Tailscale / P2P / Relay + 出站 SSH"]
        ServerB["Mac Server B（kong.db）<br/>LAN / Tailscale / P2P / Relay"]
        ServerC["Linux Server C（kong.db）<br/>无 iCloud，由 Server A 经 ssh:// 直连管理"]
    end

    MacShell -->|"PrincipalLocal（Unix 同 UID）"| ServerA
    MobileShell -->|"PrincipalExternal（按 NodeCard 开启状态与本机网络选路）"| ServerA

    ServerA <-->|"发布本机 NodeCard & 监听拉取同账号 NodeCard"| SyncTable
    ServerB <-->|"发布本机 NodeCard & 监听拉取同账号 NodeCard"| SyncTable
    MobileShell -.->|"读取名下主机 NodeCard 列表"| SyncTable

    ServerA <-->|"PrincipalExternal（LAN / Tailscale / P2P / Relay 择优长连）"| ServerB
    ServerA <-->|"ssh:// OpenSSH ControlMaster"| ServerC
```

### 2.1 客户端与服务端严格职责边界

| 边界维度 | Kong Server（`kongd`，持有 `kong.db`） | Kong Client（桌面端 & 移动端完全同一套实现） |
| :--- | :--- | :--- |
| **持久化数据** | 100% 持有项目、会话、草稿、译文覆盖层、定时任务、`MeshProfile`、`NodeConfig`、`peer_nodes`、`paired_devices` | **零业务文件落盘**；仅存原生窗口几何、通用离线发件箱缓冲，以及移动端的入口选择 `bootstrap_gateways.json` + Keychain Token |
| **文件与 Git 访问** | 统一提供 `fs.*`、`/api/fs/*`、`git.*`、`workspace.ports.list` | **100% 经 `GatewayClient` 请求目标节点**（废除客户端本地 `os.ReadDir`/`os.ReadFile` 直读分支） |
| **多机互联** | `PeerHub` 负责与 `peer_nodes` 建立长连接、汇总全网索引、单层受控转发 | 永远只连 **1 个**入口网关（桌面固定本机 `unix://`，移动固定用户所选主机），不建 1-to-N 连接 |
| **功能可用性判定** | 在 `NodeCard.Capabilities` 中如实声明本节点 OS 与支持的服务端特性 | **只查目标节点的 `NodeCapabilities`** 决定显示哪些节点设置与弹窗，绝不看客户端自身是 macOS 还是 iOS |
| **仅有的平台薄壳差异** | macOS 节点额外持有屏幕录制/辅助功能/本地网络 TCC 宿主 `Kong Server.app` | macOS：拉起/平滑升级本机 `kongd`、托盘/Dock、Finder 打开外部应用；iOS：后台保活、Live Activity、摄像头扫码 |

---

## 3. 单库 `<StateDir>/kong.db` 存储架构与 Schema 设计

### 3.1 状态目录布局（消除散装 JSON/TOML，保留系统硬性契约路径）

```text
<StateDir>/
├── kong.db                 # 0600，唯一持久化状态库（含 WAL 文件 kong.db-wal / kong.db-shm）
├── server.sock             # 本机控制面 Unix Socket（路径超 96 字节时映射至 /tmp/kong-<hash>.sock）
├── kongd.log               # 滚动服务端日志
├── servers/<EndpointHash>/ # 仅保留 macOS launchd 守护进程运行态：Kong Server.app（保持既有 TCC 授权路径不变）、start.lock、runtime.json
├── tailnet/                # 仅在启用内置 tsnet 时由 tailscale 库自身维护的节点密钥目录
├── creation/               # 仅在使用 Creation Mode 时供 kong-host C 启动器在加载前读取 active.json
└── extensions/ ...         # 已安装扩展包二进制与第三方 CLI（codex / claude / agy）自身读取的运行目录
```

> **清理范围**：原散落在 `<StateDir>` 与 `<ServerDir>` 下的 `hosts.json`、`hosts.toml`、`paired-clients.json`、`icloud-mesh-token.json`、`icloud-mesh-identity`、`mesh-roster.json`、`host-id`、`mesh-tls.crt/key`、`iroh-secret.key`、`mesh_profile.json`、`node_config.json`、`node_secrets.json`、`workspace_layout.json`、`state.json`、`remotehost.json`、`resource_protection.json`、`liveactivity-devices.json`、`ext_overlays/*.json`、`agent_store.json`、`drafts.json`、`scheduled_tasks.json`、`worktree_settings.json`、`leases.json`、`*_binary_config.json`、`*_models_cache.json`、`*_sessions/*.json` **全部废除，100% 迁入 `kong.db`**。

### 3.2 SQLite 初始化参数
使用 `modernc.org/sqlite`（纯 Go，`CGO_ENABLED=0` 直接编译），启动时固定执行：
```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;
```

### 3.3 完整数据库表定义（DDL）

```sql
-- 1. Schema 版本表
CREATE TABLE IF NOT EXISTS schema_migrations (
    version       INTEGER PRIMARY KEY,
    applied_at_ms INTEGER NOT NULL
);

-- 2. 本机节点密码学身份表（固定单行 singleton = 1）
CREATE TABLE IF NOT EXISTS node_identity (
    singleton            INTEGER PRIMARY KEY CHECK (singleton = 1),
    host_id              TEXT NOT NULL,
    iroh_secret_hex      TEXT NOT NULL, -- 32 字节 Ed25519 私钥种子（64 位 hex）
    tls_cert_pem         TEXT NOT NULL, -- ECDSA P-256 自签名 Mesh TLS 证书
    tls_key_pem          TEXT NOT NULL, -- ECDSA P-256 私钥
    tls_fp               TEXT NOT NULL, -- "sha256:<64-hex>" SPKI 公钥指纹
    icloud_account_scope TEXT NOT NULL DEFAULT '', -- 当前绑定的 Apple ID 摘要，检测切账号/退出
    icloud_token_id      TEXT NOT NULL DEFAULT '', -- 关联 paired_devices 中本机签发给同 iCloud 的凭证行 ID
    created_at_ms        INTEGER NOT NULL,
    updated_at_ms        INTEGER NOT NULL
);

-- 3. 远端对等节点表
CREATE TABLE IF NOT EXISTS peer_nodes (
    id             TEXT PRIMARY KEY, -- "peer:<host_id>" 或 "ssh:<hash>"
    host_id        TEXT NOT NULL DEFAULT '',
    label          TEXT NOT NULL,
    source         TEXT NOT NULL CHECK (source IN ('icloud', 'paired', 'ssh')),
    node_card_json TEXT NOT NULL DEFAULT '{}', -- 完整标准 NodeCard JSON
    ssh_endpoint   TEXT NOT NULL DEFAULT '',   -- 仅 source = 'ssh' 时使用，如 "ssh://dev@10.0.0.8:22"
    ssh_agent      TEXT NOT NULL DEFAULT '',
    access_token   TEXT NOT NULL DEFAULT '',   -- 连向该远端节点使用的 Bearer Token
    relay_secret   TEXT NOT NULL DEFAULT '',   -- 连向该远端节点自建 kong-relay 的完整鉴权 URL
    disabled       INTEGER NOT NULL DEFAULT 0, -- 用户手动停用开关
    auth_failed    INTEGER NOT NULL DEFAULT 0, -- 凭证或指纹硬错误熔断标记（1 = 暂停自动重试）
    auth_error     TEXT NOT NULL DEFAULT '',
    created_at_ms  INTEGER NOT NULL,
    updated_at_ms  INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_peer_nodes_host_id
    ON peer_nodes(host_id) WHERE host_id != '';

-- 4. 获准访问本机的外部设备凭证与远程桌面权限表
CREATE TABLE IF NOT EXISTS paired_devices (
    id              TEXT PRIMARY KEY,
    token_sha256    TEXT NOT NULL UNIQUE,
    -- 仅 kind = 'icloud' 的本机共享行保留明文以便重启后重发 CloudKit；kind = 'paired' 恒为空字符串
    token_plaintext TEXT NOT NULL DEFAULT '',
    kind            TEXT NOT NULL CHECK (kind IN ('icloud', 'paired')),
    device_id       TEXT NOT NULL DEFAULT '', -- 连入设备在 hello 中声明的稳定设备标识
    label           TEXT NOT NULL,
    screen_view     INTEGER NOT NULL DEFAULT 0,
    desktop_control INTEGER NOT NULL DEFAULT 0,
    authz_version   INTEGER NOT NULL DEFAULT 1,
    created_at_ms   INTEGER NOT NULL,
    last_seen_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_paired_devices_device_id
    ON paired_devices(device_id) WHERE device_id != '';

-- 5. 结构化配置键值表（存放 mesh_profile / node_config / node_secrets / workspace_layout / remotehost / resource_protection / shared_state / worktree_settings / archive_policy / engine_configs 等）
CREATE TABLE IF NOT EXISTS configs (
    key            TEXT PRIMARY KEY,
    revision       INTEGER NOT NULL DEFAULT 1,
    origin_host_id TEXT NOT NULL DEFAULT '',
    updated_at_ms  INTEGER NOT NULL,
    value_json     TEXT NOT NULL
);

-- 6. 项目、会话、执行配置、草稿、覆盖层、引擎会话状态、定时任务、Worktree 租约与推送设备表
CREATE TABLE IF NOT EXISTS projects (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    root_path     TEXT NOT NULL,
    sort_order    INTEGER NOT NULL DEFAULT 0,
    archived      INTEGER NOT NULL DEFAULT 0,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL,
    provider      TEXT NOT NULL,
    status        TEXT NOT NULL,
    archived      INTEGER NOT NULL DEFAULT 0,
    background    INTEGER NOT NULL DEFAULT 0,
    sort_order    INTEGER NOT NULL DEFAULT 0,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_project_active
    ON sessions(project_id, archived, updated_at_ms DESC);

CREATE TABLE IF NOT EXISTS execution_profiles (
    id            TEXT PRIMARY KEY,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS drafts (
    key           TEXT PRIMARY KEY,
    session_id    TEXT NOT NULL DEFAULT '',
    project_id    TEXT NOT NULL DEFAULT '',
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS turn_overlays (
    scope_id      TEXT NOT NULL,
    item_id       TEXT NOT NULL,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL,
    PRIMARY KEY (scope_id, item_id)
);

CREATE TABLE IF NOT EXISTS engine_session_states (
    engine        TEXT NOT NULL, -- 'antigravity' | 'claude' | 'acp' | 'scheduler_events'
    session_id    TEXT NOT NULL,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL,
    PRIMARY KEY (engine, session_id)
);

CREATE TABLE IF NOT EXISTS scheduled_tasks (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL DEFAULT '',
    enabled       INTEGER NOT NULL DEFAULT 1,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS worktree_leases (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL,
    session_id    TEXT NOT NULL DEFAULT '',
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS liveactivity_devices (
    device_id     TEXT PRIMARY KEY,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);
```

---

## 4. 统一数据契约：`NodeCard`（节点连接名片）与三路同构同步

### 4.1 `NodeCard` 与 `NodeCapabilities` 定义

`NodeCard` 完整承载**无 iCloud 时两台设备直接组网所需的全部公开连接参数与服务端能力声明**：

```go
// NodeCard 是描述一台 Kong Server 连接方式与节点能力的唯一标准结构。
type NodeCard struct {
    Version      int                 `json:"version"`       // 固定为 1
    HostID       string              `json:"host_id"`       // "hostid:<hex>"
    Label        string              `json:"label"`         // 如 "Mac Studio"
    Platform     string              `json:"platform"`      // "macos" | "linux" | "windows"
    TLSFP        string              `json:"tls_fp"`        // "sha256:<64-hex>" Mesh TLS SPKI 指纹
    Capabilities NodeCapabilities    `json:"capabilities"`  // 驱动客户端设置页显隐的服务端真实能力
    Channels     NodeChannelManifest `json:"channels"`      // 各通道显式开关与连接参数
    UpdatedAtMs  int64               `json:"updated_at_ms"` // 单调递增毫秒时间戳
}

// NodeCapabilities 如实描述该 Server 节点支持的能力，客户端据此渲染完全一致的设置与操作项。
type NodeCapabilities struct {
    OS                         string   `json:"os"`                                     // "darwin" | "linux" | "windows"
    Arch                       string   `json:"arch"`                                   // "arm64" | "amd64"
    Hostname                   string   `json:"hostname,omitempty"`
    SupportsSSHOutbound        bool     `json:"supports_ssh_outbound"`                  // 能否发起 ssh:// 连接并管理 ~/.ssh/config
    SupportsTailscale          bool     `json:"supports_tailscale"`                     // 是否编译内置/支持配置 Tailscale
    SupportsRemoteDesktop      bool     `json:"supports_remote_desktop"`                // 是否具备宿主屏幕共享后端（macOS）
    ScreenCaptureReady         bool     `json:"screen_capture_ready,omitempty"`
    AccessibilityReady         bool     `json:"accessibility_ready,omitempty"`
    SupportsResourceProtection bool     `json:"supports_resource_protection"`           // 是否支持宿主进程资源保护策略
    SupportsKongCLI            bool     `json:"supports_kong_cli"`                      // 是否支持安装本机 kong 命令行链接
    SupportsCreationMode       bool     `json:"supports_creation_mode"`                 // 是否支持 Creation Mode 构建工作区
    Features                   []string `json:"features,omitempty"`
}

// NodeChannelManifest 明确区分每条通道是「未开启」还是「已开启并具备地址」。
type NodeChannelManifest struct {
    LAN       LANChannelInfo       `json:"lan"`
    Tailscale TailscaleChannelInfo `json:"tailscale"`
    P2P       P2PChannelInfo       `json:"p2p"`
    Relay     RelayChannelInfo     `json:"relay"`
}

type LANChannelInfo struct {
    Enabled   bool     `json:"enabled"`
    Endpoints []string `json:"endpoints,omitempty"` // 如 ["https://192.168.1.20:8421"]
}

type TailscaleChannelInfo struct {
    Enabled   bool     `json:"enabled"`
    DNSName   string   `json:"dns_name,omitempty"`
    Endpoints []string `json:"endpoints,omitempty"` // 如 ["https://mac.tailnet.ts.net:8421", "https://100.86.1.5:8421"]
}

type P2PChannelInfo struct {
    Enabled     bool     `json:"enabled"`
    EndpointID  string   `json:"endpoint_id,omitempty"`  // 64 位 hex Ed25519 公钥
    RelayURL    string   `json:"relay_url,omitempty"`    // 主 Iroh Relay URL
    DirectAddrs []string `json:"direct_addrs,omitempty"` // 过滤掉 Fake-IP 与回环后的 UDP ip:port 列表
}

type RelayChannelInfo struct {
    Enabled  bool   `json:"enabled"`
    Endpoint string `json:"endpoint,omitempty"` // "relay://<host_id>"
}
```

### 4.2 三条完全同构的 `NodeCard` 分发路径

```mermaid
sequenceDiagram
    participant A as Server A (kongd)
    participant CK as iCloud Private DB<br/>(仅作免扫码同步表)
    participant B as Server B / 任意客户端

    Note over A,B: 路径 1：无 iCloud 手动配对（扫码 / 配对码 / 局域网 PIN）
    A->>B: 扫码 kong://pair?b=<NodeCard + 一次性 nonce>（或 mDNS 发现后输 6 位 PIN）
    B->>A: POST /api/pair/exchange (nonce 或 PIN)
    A-->>B: 返回 { card: NodeCard, access_token, relay_secret } → 写入 peer_nodes / bootstrap

    Note over A,B: 路径 2：已建联在线实时刷新（不依赖 iCloud）
    A->>A: 切换了通道开关或网卡 IP 变化 → 生成新 NodeCard (updated_at_ms++)
    A-->>B: 控制连接推送事件 node_card_changed(NodeCard)
    B->>B: 若 updated_at_ms 更新，直接更新本地保存的 NodeCard

    Note over A,B: 路径 3：登录同 iCloud 自动组网（云端自动传递路径 1 的同构结果）
    A->>CK: 写入单条记录 KongMeshItem (recordName=host_id)<br/>kind="node_card" · payload=JSON(NodeCard + access_token + relay_secret)
    CK-->>B: Zone 变更通知 / 启动拉取 (WHERE host_id != self)
    B->>B: 解出 { NodeCard, access_token, relay_secret } → 自动 Upsert 本地节点表并建联
```

- **彻底删除旧 iCloud 冗余状态机**：移除 `NSUbiquitousKeyValueStore` 双写、`StoredCredentialRequest`、`StoredCredentialGrant`、HPKE 加解密握手、`/api/icloud/exchange`、26 次轮询退避、2 小时未用清理与 15 分钟吊销墓碑。
- **复用已上线 CloudKit Production Schema**：`KongMeshItem` 记录复用已在 Apple CloudKit 生产环境部署的 `kind`（`"node_card"`）与 `payload`（JSON 序列化后的 `NodeCard` 与私有凭证，存储于用户专属 Private DB）字段，无需在生产环境新增字段。
- **桌面端后台自动建联**：桌面 `kongd` 直接在后台订阅 `KongMesh`，拉取同账号其他主机的 `NodeCard` 自动写入 `kong.db` 的 `peer_nodes` 并交由 `PeerHub` 连接，完全无需客户端 UI 弹窗手动导入；退出或切换 Apple ID 时自动吊销旧凭证并清除 `source = 'icloud'` 节点。

---

## 5. 五条传输通道原生能力与两档权限模型

### 5.1 五条传输通道各自保留的原生加密与门卫认证

| 通道 | 监听/拨号实现 | 原生传输层加密（完整保留） | 通道门卫如何核验身份（完整保留） | 核验通过后的业务身份 |
| :--- | :--- | :--- | :--- | :--- |
| **Unix Socket** | `unix://<StateDir>/server.sock` | 内核本机进程间通信 | 操作系统内核 `LOCAL_PEERCRED` / `SO_PEERCRED` 校验调用进程 `UID == kongd UID` | **`PrincipalLocal`** |
| **`lan`** | `directListenerService`（默认 `:8421`） | TLS 1.3 + `mesh-tls` SPKI 公钥指纹固定 | 校验 `Authorization: Bearer <access_token>` 命中 `paired_devices` | **`PrincipalExternal`** |
| **`tailscale`** | 优先复用宿主机 `tailscaled`，或启用内置 `tsnet` | Tailscale WireGuard 隧道 + TLS | ① 同 Tailscale 账号设备经 `tailscaled WhoIs` 验证直接放行（免 Token）；或 ② 持有效 `Bearer <access_token>` 放行 | **`PrincipalExternal`** |
| **`p2p`** | Rust `irohp2p`（QUIC Stream + DatagramHub） | Iroh Ed25519 端到端 QUIC 加密（含自定义中继、Fake-IP `IP_BOUND_IF` 绕过与 DoH 解析、自适应 HTTP 代理探测） | QUIC 层验证对端 Ed25519 `EndpointID` + HTTP 层校验 `Bearer <access_token>` | **`PrincipalExternal`** |
| **`relay`** | `relayClientManager` + `kong relay serve` | 外层 HTTPS/WSS + **内层端到端 `mesh-tls` SPKI 指纹固定**（中继服务器不可见明文） | 中继层校验 `relay_secret` 准入 + 内层 HTTP 校验 `Bearer <access_token>` | **`PrincipalExternal`** |
| **`ssh`**（出站） | `sshtunnel` OpenSSH `ControlMaster` | OpenSSH 加密隧道（复用 `~/.ssh/config`、Key/Agent、`sshaskpass` 密码提示，支持远程安装/拉起 `kong`） | 远端操作系统 SSH 登录认证，转发远端 `server.sock` | 本机直调为 `PrincipalLocal`；跨机转发强制降为 **`PrincipalExternal`** |

### 5.2 两档业务权限矩阵

进门之后不再区分 `tailscale_owner`、`tailscale_identified`、`paired_bearer`、`login_server`、`DeviceCert`，只分 **`PrincipalLocal`** 与 **`PrincipalExternal`**：

| 能力域 | `PrincipalLocal`（本机 `unix://` 同 UID） | `PrincipalExternal`（任意外部认证设备，无高低之分） |
| :--- | :---: | :---: |
| 项目、会话、回合、审批、草稿、文件树、Git Diff、终端、用量查询 | 允许 | **允许** |
| 读写 `MeshProfile`、读写目标节点 `NodeConfig`、管理目标节点 `peer_nodes`（含添加 SSH 主机、Tailscale 登录） | 允许 | **允许** |
| 访问目标节点 `localhost:<port>` 网页预览与扩展面板（如 Ryugi） | 允许 | **允许** |
| 远程桌面观看 / 键鼠控制（`remotehost.*`） | 允许 | 按 `paired_devices` 中该 `device_id` 的独立 `screen_view` / `desktop_control` 开关控制 |
| 停止本机守护进程（`server.stop`）、进程级宿主切换、可写 `creation.*` | **允许** | **拒绝（`403 Refused`，防止远端误停导致失联或越权改宿主二进制）** |

---

## 6. 有纪律的分通道选路与重连状态机（拒绝盲目重试）

服务端 `PeerHub` 与移动端入口连接器**共用同一个单主机连接引擎 `HostConnector`**。

### 6.1 本机网络环境快照（`LocalNetSnapshot`）
由 `NWPathMonitor` / 网卡事件驱动维护（0 轮询）：
- `HasAnyNetwork bool`：是否存在任何可用网络出口。
- `HasLAN bool`：是否存在活动的物理局域网接口（Wi-Fi / 以太网，排除纯蜂窝网络 `pdp_ip` 与虚拟 `utun`）。
- `TailscaleReady bool`：本机 Tailscale 是否处于连接可用态。
- `PathSignature string`：当前活跃网卡与本地子网 IP 摘要（用于识别“本机是否换了网络环境”）。

### 6.2 拨号前通道资格过滤规则（Pre-Dial Filter）
未满足条件的通道直接标为 `Skipped`，**0 发包、0 重试**：

| 通道 | 必须同时满足的资格条件 | 不满足时的跳过原因 |
| :--- | :--- | :--- |
| **`lan`** | `card.Channels.LAN.Enabled` 且地址非空 + `localNet.HasLAN` + 当前 `PathSignature` 未处于 `lan` 超时冷却中 | `disabled_on_peer` / `no_local_lan` / `lan_path_cooldown` |
| **`tailscale`** | `card.Channels.Tailscale.Enabled` 且地址非空 + `localNet.TailscaleReady` | `disabled_on_peer` / `local_tailscale_off` |
| **`p2p`** | `card.Channels.P2P.Enabled` 且 `EndpointID` 有效 + `localNet.HasAnyNetwork` | `disabled_on_peer` / `no_network` |
| **`relay`** | `card.Channels.Relay.Enabled` 且 `relaySecret != ""` + `localNet.HasAnyNetwork` | `disabled_on_peer` / `missing_relay_secret` / `no_network` |
| **`ssh`** | 仅 `kongd` 服务端出站且 `sshEndpoint != ""` + `localNet.HasAnyNetwork` | `client_unsupported` / `no_network` |

### 6.3 状态机与四条重连纪律

```mermaid
stateDiagram-v2
    [*] --> Idle
    Idle --> Paused : 本机完全断网 / 用户手动停用节点 / 移动端退至后台挂起
    Paused --> Dialing : 网络恢复 / 用户启用 / 移动端切回前台

    Idle --> Dialing : 存在 >=1 条合资格通道
    Dialing --> Connected : 最快通道完成握手 + server.bootstrap

    Dialing --> AuthFailed : 收到 401/403 或 TLS SPKI 指纹不匹配
    AuthFailed --> Dialing : iCloud 节点单次刷新到新凭证 / 用户手动更新配对凭证

    Dialing --> BackoffWait : 所有合资格通道均超时或连接拒绝（软错误）
    BackoffWait --> Dialing : 退避定时器到期 (1s→2s→5s→15s→60s)<br/>或 网络切换 / 切回前台 / 收到新 NodeCard / 手动点重连

    Connected --> Dialing : WebSocket 断开（15s Ping 超时或对端重启）
    Connected --> Connected : 本机新接入 Wi-Fi (HasLAN 变 true) → 后台单次试拨 lan 成功后平滑切换
```

1. **同机内部错峰拨号**：仅对通过过滤的通道按 `lan (0ms) → tailscale (+250ms) → p2p (+500ms) → relay (+750ms)` 发起连接；前序通道失败立即提前触发下一通道，最先成功者胜出并取消其余尝试。
2. **硬错误立即熔断（`AuthFailed`）**：遇到 `401/403` 或 TLS SPKI 指纹不匹配立即停止重试（iCloud 节点仅单次拉取 CloudKit 检查对端是否刚轮换凭证；仍失败则落盘 `auth_failed = 1` 静止报错）。
3. **死路通道按网络签名冷却**：跨网 Wi-Fi 下 `lan` 私有 IP 超时 1 次后绑定当前 `PathSignature` 冷却跳过，后续重连只拨跨网通道，直到用户切换了 Wi-Fi（`PathSignature` 改变）才自动解除。
4. **连通后零轮询 + 事件唤醒 + 后台静止**：任一通道连通后其余通道 0 后台探测（仅在本机新连入 Wi-Fi 时单次试拨 `lan` 无感升级）；网络恢复/切回前台/手动点重连立即清零退避；移动端挂起后台时暂停定时器。

---

## 7. 单一客户端通路、固定入口与服务端单层转发

### 7.1 客户端内部彻底统一为单一 `GatewayClient` 通路
1. **消除双套连接与缓存残留**：
   - 删除业务层对 `a.server.client` 的直接引用，删除旧 1-to-N 时代的 `serverHub`（`a.hub`）平行缓存结构与 `isRemoteIngressGateway()` 分支；全量客户端状态统一归并到单一 `GatewayClient` 与 `nodes[nodeID]` 表。
   - **彻底移除 50+ 处 `shouldUseRemoteFS` 本地磁盘直读捷径**：`explorer.go`、`file_preview*.go`、`agent_tool_cards.go`、`agent_multimodal_audio.go`、`agent_image_editor.go`、`terminal_block.go`、`workspace_splits.go` 全部统一通过 `GatewayClient` 调用目标节点的 `fs.*` / `/api/fs/*`（桌面本机 `unix://` 延迟亚毫秒级，彻底消灭桌面与移动双路径差异）；仅 `Reveal in Finder` / `Open in External App` 等客户端宿主外壳动作保留本机判断。
   - **通用断网发件箱与未连入时直接配对**：原 `mobile_outbox.go` 升级为双端通用的客户端离线发件箱；未连入入口网关时（例如首次启动或入口离线时扫码添加新入口），直接调用配对兑换接口完成添加。
2. **固定入口策略**：
   - **macOS 桌面端**：固定直连本机 `unix://<StateDir>/server.sock`（未运行时自动拉起本机 `kongd`），删除桌面端切换远端入口的全部代码与 UI。
   - **iOS / iPadOS 移动端**：固定连接 `bootstrap_gateways.json` 中的 `selected_gateway_id`（断线只重连该主机，绝不跨机测速、绝不自动跳机；切换入口仅由用户在移动端顶部「当前接入主机」选择器中手动点选）。

### 7.2 服务端单层受控转发与 `NodeWebBridge`
1. **单一布尔标记 `Forwarded` 替代多跳路由头**：
   - 同 iCloud 的各台桌面 `kongd` 已两两直连；桌面节点配置的 `ssh://` Linux 主机作为其直连子节点对外展示。
   - 控制面 `RequestMessage` 与数据面 `/api/mesh/node/<nodeID>/*` 统一用 `Forwarded bool`（HTTP 头 `X-Kong-Forwarded: 1`）替代 `ViaHostIDs` 与 `DelegatedPrincipal`：已带 `Forwarded` 的请求严禁二次转发；转发至直连 `ssh://` 子节点前由入口节点拦截所有 `PrincipalLocal` 专属方法，目标端收到 `Forwarded == true` 一律按 `PrincipalExternal` 权限执行。
2. **`NodeWebBridge` 统一回环桥接**：保留 `internal/nodebridge` 与 `/api/node/loopback/<port>/*`（10 分钟端口票据，拒绝非回环地址与 `kongd` 自身端口），桌面与移动端一致支持目标节点 `localhost:<port>` 网页预览、Ryugi 面板、模拟器画面与媒体流，关闭面板立即释放本地临时端口。

---

## 8. 双端完全一致的设置页与 `NodeCapabilities` 驱动模型

彻底清理设置与业务界面中被滥用的 `a.isDesktopPlatform()` 判断，严格按**配置属性与目标节点能力**驱动渲染（桌面与移动仅在宽屏双栏 vs 窄屏单栏钻取、悬停 vs 触控交互上自适应）：

| 设置分类 / 功能项 | 旧实现的问题 | 重构后的统一显隐与读写规则（桌面 == 移动） |
| :--- | :--- | :--- |
| **通用 / 外观 / 通知 / 归档 / 翻译模式（`MeshProfile`）** | 移动端用 `isDesktopPlatform()` 隐藏了快捷键、布局密度、内容最大宽度；桌面端隐藏了内置麦克风偏好 | **双端 100% 对等展示**，统一读写 `config.mesh.get/set`（iPad 外接键盘同样可配快捷键、调密度与宽度）；仅纯客户端 OS 外壳项（macOS Dock/菜单栏图标位置、iOS 后台保活开关）按客户端自身 OS 显隐 |
| **设备与网络页（`devices_settings.go`）** | 硬拆成桌面本机、移动入口、远端节点 **3 套平行页面**，字段与弹窗不一致 | **合并为唯一一套「目标节点配置页」**（顶部节点选择器切换当前查看的节点；移动端顶部额外带一行「当前接入主机」选择器）：统一展示该节点 5 条通道配置、远端 `peer_nodes` 分通道健康状态、以及获准访问该节点的 `paired_devices` 权限表 |
| **SSH 远端主机添加 / 探活 / `~/.ssh/config` 导入弹窗** | 被 `if a.isDesktopPlatform()` 锁死，手机连着 Mac 入口 Server 也无法为其添加 SSH Linux 机 | 改为检查 **`targetNode.Capabilities.SupportsSSHOutbound`**——手机/iPad 管理 Mac/Linux 节点时同样可添加 `ssh://` 主机、探活并打开导入弹窗 |
| **Tailscale 登录 / Tag 管理弹窗** | 在 `settings.go` 中被 `if a.isDesktopPlatform()` 屏蔽 | 改为检查 **`targetNode.Capabilities.SupportsTailscale`**，双端均可为目标节点完成 Tailscale 登录与配置 |
| **共享桌面宿主设置（Remote Desktop Host）** | 检查客户端 `isDesktopPlatform() && GOOS == "darwin"`，手机管不到 Mac 入口的共享桌面配置 | 改为检查 **`targetNode.Capabilities.SupportsRemoteDesktop`**（仅 macOS 本机系统设置隐私页跳转按钮在非本机连接时提示到宿主机器授权） |
| **会话资源保护 / Kong CLI / Creation Mode** | 全部写死检查客户端 `isDesktopPlatform()` | 分别改为检查 **`targetNode.Capabilities.SupportsResourceProtection` / `SupportsKongCLI` / `SupportsCreationMode`** |
| **停止本机守护进程（Stop Server）** | 仅桌面本机可见 | 唯一保留检查 **`isPrincipalLocalConn`**（仅当前通过本机 `unix://` 直连时显示停止按钮，防止远端误关死导致失联） |

---

## 9. 模块删减与改造对照清单

| 处理动作 | 目标路径 | 说明 |
| :--- | :--- | :--- |
| **新增** | `internal/kongdb/` | 纯 Go SQLite（`modernc.org/sqlite`）单库封装、DDL 迁移与各领域表事务读写 |
| **新增** | `internal/kongd/node_card.go` | 统一 `NodeCard`、`NodeCapabilities`、`NodeChannelManifest` 定义与合并校验 |
| **新增** | `internal/kongd/host_connector.go` | 服务端 `PeerHub` 与移动端共用的分通道资格过滤、错峰拨号、硬错误熔断与冷却退避引擎 |
| **彻底删除** | `internal/kongnet/{mesh,session,sim}/`、`internal/kongd/lan_mesh.go` | 删除独立 UDP 签名组播信标、离线 14 天 `DeviceCert`、以及未接主路径的实验复用层与模拟器 |
| **彻底删除** | `internal/kongd/relay/{roster_coord,udp_relay}.go` | 删除中继实验名册协调器与独立 UDP 中继（保留 `kong_relay.go` 与 `apns.go`） |
| **彻底删除** | `internal/kongd/{client_icloud_exchange,migrate_v2,login_server}.go` | 删除 `/api/icloud/exchange`、旧散装 JSON 迁移脚本、`login_server` 旁路认证 |
| **彻底删除** | `gateway_icloud.go`（桌面同步状态机）、`bootstrap_dialer.go`（跨机抢连） | 桌面 iCloud 同步全部收归 `kongd`；移动端改为读 CloudKit 名片 + `HostConnector` 固定入口连接 |
| **重构瘦身** | `internal/applecloud/`（Swift + Go） | 移除 KVS 双写与 HPKE 请求/授权握手，精简为 `KongMeshZone` 单表 `NodeCard` 读写 + `NWPathMonitor` |
| **重构瘦身** | `internal/kongd/{hosts,pairing,mesh_registry,peer_hub,node_proxy}.go` | 全部切换至 `kong.db`，拉平 `PrincipalLocal/External`，单布尔位 `Forwarded` 转发 |
| **重构瘦身** | `internal/agentsvc/{store,drafts,scheduled_tasks,...}.go` | 全部持久化切换至 `kong.db` 对应表，彻底移除散装 `.json` 落盘 |
| **重构瘦身** | `gateway_client.go`、`gateway_mesh.go`、`explorer.go`、`file_preview*.go` 等 | 移除 `a.server.client` 直调、`a.hub` 残余、`isRemoteIngressGateway` 与 50+ 处 `shouldUseRemoteFS` 本地直读 |
| **重构瘦身** | `settings.go`、`devices_settings.go`、`devices_remote_ui.go`、`settings_device_target.go`、`interface.go` | 三套设备设置页合而为一，所有服务端能力改按 `NodeCapabilities` 显隐，双端设置功能 100% 保持一致 |

---

## 10. 正交实施路线图（Intention Groups 1 → 7）

### Group 1：`[SQLite Unified Store]` 引入单库 `kong.db` 并收拢全部服务端散装状态文件
- **范围**：引入 `modernc.org/sqlite`，实现 `internal/kongdb` 及第 3.3 节全部表结构；将 `kongd` 与 `agentsvc` 的身份密钥、节点、配对设备、配置、项目、会话、执行配置、草稿、覆盖层、定时任务、引擎会话状态、Worktree 租约与 Live Activity 设备全部迁入 `<StateDir>/kong.db`；删除 `hosts.toml` + `Tombstones`、`migrate_v2.go` 及全部旧散装 JSON 读写代码（保留 macOS `Kong Server.app` 固定激活路径以维持既有 TCC 授权）。
- **可验证不变量（Invariant）**：
  - `CI=true CGO_ENABLED=0` 下编译与单元/无头测试全部通过；
  - 启动并操作 `kongd` 后，`<StateDir>` 下不再生成任何业务/配置散装 `.json` 或 `.toml` 文件；重启后全部状态从 `kong.db` 100% 恢复。

### Group 2：`[Unified NodeCard, Capabilities & Two-Tier Auth]` 统一 `NodeCard`、能力声明与两档权限并清理实验包
- **范围**：实现 `NodeCard`、`NodeCapabilities` 与 `NodeChannelManifest`；保留 5 条通道原生加密与门卫认证，进门后统一映射为 `PrincipalLocal` 与 `PrincipalExternal` 两档；统一手动配对码与 mDNS + 6 位 PIN 至 `POST /api/pair/exchange` 返回 `{NodeCard, AccessToken, RelaySecret}`，支持在线推送 `node_card_changed`；删除 `internal/kongnet/{mesh,session,sim}`、`lan_mesh.go`、`login_server.go`、`relay/{roster_coord,udp_relay}.go`。
- **可验证不变量（Invariant）**：
  - 5 条通道原生握手正常；经 `lan / tailscale / p2p / relay` 任一通道连入均获得一致的 `PrincipalExternal` 权限，访问 `PrincipalLocal` 专属方法 100% 返回 `403`。

### Group 3：`[iCloud NodeCard Sync]` 重构 CloudKit 单表 `NodeCard` 自动同步组网
- **范围**：重写 `internal/applecloud`（Swift + Go 接口），移除 KVS 双写、HPKE 请求/授权与 `/api/icloud/exchange`，仅保留 `KongMesh` Private DB 的 `KongMeshItem`（`kind="node_card"` + `payload`）单表 `NodeCard` 增量同步与 `NWPathMonitor`；在桌面 `kongd` 内实现本机 `NodeCard` 自动发布与同账号远端 `NodeCard` 自动写入 `peer_nodes`；处理退出/切换账号自动清理；重新编译原生模块。
- **可验证不变量（Invariant）**：
  - 两台同 `AccountScope` 的 `kongd` 启动后无需人工干预，自动在各自 `kong.db` 写入对方 `NodeCard` 并触发建联；退出或切换账号后立即吊销旧凭证并清除 `source = 'icloud'` 节点。

### Group 4：`[Disciplined HostConnector, Fixed Ingress & 1-Hop Forward]` 分通道有纪律重连、固定客户端入口与单层转发
- **范围**：实现共用的 `HostConnector`（拨号前资格过滤、同机错峰拨号、`401/403`/SPKI 硬错误熔断、按 `PathSignature` 冷却死路 `lan`、连通后零轮询、Wi-Fi 接入单次无感升级、前后台生命周期联动）；桌面端固定直连本机 `unix://` 并移除远端入口切换；移动端严格固定连接 `selected_gateway_id`；简化 `PeerHub` 与 `node_proxy.go` 为单一 `Forwarded: bool` 单层受控转发。
- **可验证不变量（Invariant）**：
  - 未开启通道与纯蜂窝网下的 `lan` 通道产生 0 次拨号；返回 `401/403` 时立即置 `auth_failed = 1` 停止重连；移动端断线只重连用户所选主机，绝不自动跳往其他主机；跨机操作 `ssh://` 子节点的会话、终端、文件与 `localhost` 预览正常且不越权。

### Group 5：`[Single Client Data Path & RemoteFS Unification]` 清理客户端本地文件直读捷径与双连接残余
- **范围**：移除 `explorer.go`、`file_preview*.go`、`agent_tool_cards.go`、`agent_multimodal_audio.go`、`agent_image_editor.go`、`terminal_block.go`、`workspace_splits.go` 中 50+ 处 `shouldUseRemoteFS` 本地直读分支，统一走 `GatewayClient` 的 `fs.*` / `/api/fs/*`；清理业务层对 `a.server.client` 的直接访问与旧 `a.hub` 冗余结构；将离线发件箱升级为双端通用组件。
- **可验证不变量（Invariant）**：
  - 根包业务文件浏览、预览与媒体加载中不再存在 `shouldUseRemoteFS` 绕过 `GatewayClient` 的本地磁盘直读代码（仅保留 Finder/外部应用打开判断）；桌面与移动在 `FakeGateway` 无头测试下走完全相同的 RPC 序列。

### Group 6：`[Unified Settings UI & NodeCapabilities Gating]` 三合一设置页、基于 `NodeCapabilities` 统一双端功能与词条更新
- **范围**：将桌面本机、移动入口、远端节点三套「设备与网络」设置页合并为唯一一套目标节点配置页；移除 `settings.go`、`interface.go`、`remotehost_settings_ui.go`、`codex_binary_settings.go`、`advanced_settings.go`、`devices_remote_ui.go` 中误用 `isDesktopPlatform()` 隐藏 `MeshProfile` 偏好或服务端功能（SSH 添加/导入、Tailscale 登录、共享桌面、资源保护、Kong CLI、Creation Mode）的逻辑，统一改为按 `targetNode.Capabilities` 显隐；清理并更新 `locales/{en,zh-Hans}.json`，重新生成 `locales/catalog_gen.go`。
- **可验证不变量（Invariant）**：
  - 模拟移动端连接一台 macOS 入口节点渲染设置页时，可完整显示并操作 `MeshProfile` 全量项（含快捷键、密度、内容宽度）及该节点支持的 SSH 管理、Tailscale 登录、共享桌面与资源保护设置；`go tool mygo i18n check .` 与 `scan_jargon.py` 全部通过。

### Group 7：`[Full Verification & Signed Install]` 全链路联调、Stage 2 验证与本地签名安装
- **范围**：运行 `go tool mygo vet .` 与全部受影响包集成测试；按需通过 `cua-pool` 隔离环境执行 Stage 2 界面交互验收并清理测试进程；执行 `./script/build-creation-bundle.sh` 正式签名并更新安装 `/Applications/Kong.app`。
- **可验证不变量（Invariant）**：
  - 全部测试 100% 通过，`ps` 检查 0 残留测试进程，`/Applications/Kong.app` 正常热替换启动。

---

## 11. 明确不做的内容（Non-Goals）

1. **不保留任何历史数据迁移与双轨兼容代码**：不兼容旧版散装 JSON/TOML、不兼容旧版 iCloud HPKE 请求/授权记录、不保留 `compat.go` 降级兼容分支。
2. **不在移动端运行后台 `kongd` 或承担流量跳板**：移动端与桌面端共用同一套客户端代码，仅连接方式为网络接入用户选定的固定入口 Server。
3. **不改动 Agent 引擎内部执行协议、PTY 终端渲染或 RemoteView 音视频编解码算法本身**。
