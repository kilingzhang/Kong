# Kong 远控与多机互联能力融合设计方案

- **Status**: Draft
- **Date**: 2026-12-01
- **Target Living Specs**: [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md), [mesh-and-store.md](mesh-and-store.md), [creation-and-observability.md](creation-and-observability.md)
- **已确认范围决策（2026-12-01）**：
  - `win-virtual-display-scope = include-iddcx-full`：Wave 2 同步完成 Windows User-Mode `IddCx`（UMDF2）虚拟显示驱动打包与签名。
  - `linux-backend-priority = x11-and-portal-together`：Wave 2 将 Linux X11/Xvfb 与 GNOME/KDE Wayland Portal + `libei` EIS 同波次交付并同步验收（仅 `wlroots` 保留为可选扩展）。
  - `portfwd-target-scope = loopback-default-lan-optin`：TCP 端口映射默认仅允许远端 `127.0.0.1` / `::1`，在 `RemoteHostSettings.PortForwardAllowLAN` 显式开启后才允许转发至远端局域网，且始终禁用 `169.254.0.0/16` 与 `fe80::/10`。

---

## 1. 背景、目标与范围边界

### 1.1 背景与设计前提

结合对UU 远程公开资料与开源实现 [VallierDev/uu-remote-linux](https://github.com/VallierDev/uu-remote-linux)（`v0.2.71`）的技术调研，对比 Kong 现有远控体系，可以看到双方的优势互补关系非常明确：

- **Kong 现有核心优势**：去中心化自建 Mesh（LAN / Tailscale / SSH / Iroh QUIC P2P / 自建 TLS 1.3 Relay）、基于 Iroh QUIC Datagram 的自定义 RTP 传输、Pion GCC + Pearson 丢包分类 + GF(256) Cauchy FEC、macOS `ScreenCaptureKit` + `VideoToolbox`（支持 4:4:4、HDR10 PQ、运行中热调码率、`CGVirtualDisplay`、单窗口 App Mode）以及显式 `control_lease` 租约与审计治理。
- **Kong 当前明显短板**：
  1. 弱网自适应决策算子（`TargetScale`、`TargetMaxFPS`）已计算但未接通采集/编码层，缺少低码率极限保底降帧和恢复防震荡；客户端解码队列仅 4 帧且 macOS 实时采集分辨率上限被锁在 `2560`；
  2. Windows 被控端仍走 DXGI 纹理拷贝到 `D3D11_USAGE_STAGING` 再由 CPU 转 NV12 的路径，未实现 GPU 零拷贝、4:4:4/HDR 与虚拟显示器驱动；
  3. 已有 `workspace.loopback_ticket` 和 `/api/node/loopback/` HTTP/WS 反向代理，但缺乏通用 TCP 端口映射与本地 `127.0.0.1` 绑定能力；
  4. Linux 被控端在 [backend_stub.go](../../internal/remotehostsvc/backend_stub.go) 中完全空白；
  5. 缺少被控端隐私防窥（遮罩/关屏/静音运行）及其进程崩溃自愈机制；
  6. 缺少面向远控排查的脱敏诊断自检命令、Mesh 内 Wake-on-LAN 与移动端防误拖触控手势。

本方案将以上可融合能力拆解为 **1 个共享契约前置层（Track 0）+ 6 条文件互不冲突的并行开发轨道（Track A–F）**，严格遵守 [PRODUCT.md](../../PRODUCT.md) 与 [architecture-harness.md](architecture-harness.md) 的架构约束，供多个开发代理或独立 `git worktree` 并行推进。

### 1.2 核心设计目标与架构不变式

1. **低资源常驻与事件驱动**：无远控会话、无端口映射规则、无防窥状态时，保持 `0` 后台子进程、`0` 空闲轮询、`0` 无效广播与重绘。
2. **Y 字形 5 层单向依赖**：严格遵守 `L0 Foundation -> L1 Domain Core -> [L2 Drivers -> L3-Server] || [L3-Client] -> L4 Entrypoints`，确保客户侧 UI 修改不触发 `KongServerDomainSHA256` 变更，CLI 隔离于 `L3-Client`。
3. **无外部 FFmpeg 运行时依赖**：延续原生系统框架（macOS CoreMedia/VideoToolbox、Windows D3D11/MF/NVENC）与 Linux 运行时 `dlopen` 策略，不引入外部 `ffmpeg` 子进程。
4. **体量与命名规范**：单文件 `<= 1000` 行、单函数 `<= 180` 行、位置参数 `<= 7` 个、结构体 bool 字段 `<= 6` 个（互斥状态一律用字符串常量或强类型枚举），按产品技术领域命名文件。
5. **与既有文档的边界**：macOS 登录窗口阶段借用 Apple Screen Sharing 补画面的方案由既有的 Artideck 文档 `document/mac-screen-control` 负责，本文不重复该设计；本文专注传输调优、Windows 零拷贝、TCP 端口映射、Linux 被控端、隐私防窥 Guard 与周边效率工具。

### 1.3 明确非目标（不引入项）

| 不引入能力 | 原因与替代机制 |
| --- | --- |
| 替换媒体栈为 WebRTC | Kong 现有 Iroh QUIC Datagram + GCC + Pearson + GF(256) Cauchy FEC 已避开 SRTP ROC 回绕卡死、DTLS 阻塞、SCTP 64 KB 限制和调码率必重启编码器的问题。 |
| 游戏手柄、键位宏、云电脑、TV 端 | 偏离 [PRODUCT.md](../../PRODUCT.md) 定义的跨多机 AI 生产工作台定位。 |
| 中心云账号与陌生人免配对协助码 | 与去中心化 Mesh、两层权限边界和可审计租约模型冲突。 |
| 内核驱动级本地磁盘盘符重定向 | 驱动维护与签名成本高；现有 `fs.*` RPC 与断点续传接口 `/api/fs/upload` 已覆盖研发文件传输需求。 |
| 默认 FFmpeg 外部编码进程 | 增加安装包体积与进程管理开销，且外部进程难以响应毫秒级按需 IDR。 |

---

## 2. 总体架构与 Y 字形分层归属

### 2.1 系统组件全景

```mermaid
flowchart TB
  subgraph Client["客户端（L4 UI / L4 CLI / L3-Client）"]
    UI["桌面与移动端远控面板 (internal/ui/remotedesktop)"]
    RV["原生解码与渲染 (internal/remoteview, mfdec)"]
    CLI["kong CLI / inspect (internal/servercli, agentinspect)"]
    KRPC["kongrpc 控制与 QUIC/WS 客户端 (L1-Wire)"]
  end

  subgraph Transport["L0 基础传输与协议层"]
    PROTO["kongproto 契约与接口定义"]
    RTP["remotertp (GCC / Pearson / Cauchy FEC / 自适应阶梯)"]
    PF["transport/portfwd (原始 TCP 流转发原语)"]
    IROH["irohp2p + meshconn (QUIC Stream & Datagram)"]
  end

  subgraph Server["L3-Server 服务端（kongd & remotehostsvc）"]
    MGR["RemoteHostManager + PeerHub"]
    NP["node_proxy + portfwd_handler (/api/portfwd/tunnel)"]
    SVC["remotehostsvc (平台装配 & Guard 生命周期)"]
    GUARD["独立子进程 kong __internal privacy-guard"]
  end

  subgraph Native["L1 跨平台原生主机后端"]
    MAC["macOS: remotehost (Swift SCK / VT / CGVirtualDisplay)"]
    WIN["Windows: winhost (Rust DXGI / D3D11 VPP / MF / NVENC)"]
    LNX["Linux: linuxhost (Rust XDamage / DRI3 VAAPI / NVENC / Portal+EIS)"]
  end

  UI --> RV
  UI --> KRPC
  CLI --> KRPC
  CLI --> MGR
  KRPC <-->|kong.control.v1 & QUIC/WS| MGR
  KRPC <-->|QUIC Datagram RTP+FEC| RTP
  KRPC <-->|QUIC BiStream / Upgrade| PF
  RTP --> IROH
  PF --> NP
  MGR --> SVC
  SVC --> MAC
  SVC --> WIN
  SVC --> LNX
  SVC -.写恢复记录 + 匿名管道监控.-> GUARD
```

### 2.2 `internal/archlint/layers.go` 新增包分层登记

所有新增 Go 包与文件必须在 [layers.go](../../internal/archlint/layers.go) 完成静态归属登记，确保 `go run ./script/archlint` 零例外通过：

| 新增/扩展包或文件 | 归属层级 | `foundationAllowedEdges` / 依赖约束 |
| --- | --- | --- |
| `internal/transport/portfwd`（新增） | `L0 Foundation` | `internal/archlint/layers.go` 显式允许依赖 `internal/kongproto`（必要时加 `internal/irohp2p`）；严禁依赖 `kongrpc`、`kongd` 或 `mygo/ui`。 |
| `internal/remotehost/linuxhost`（新增） | `L1 Domain Core` | 与 [winhost](../../internal/remotehost/winhost/winhost.go) 同级；仅依赖 `L0` 及 `github.com/egoist/mygo/native`，严禁引入 `mygo/ui` 或其他 `L1` 包。 |
| `internal/remotehostsvc` 新增 `service_linux.go`、`privacy_guard.go` | `L3-Server` | 连接 `L1` 原生后端与 `kongd`，严禁引入 `L3-Client` 与 `mygo/ui`。 |
| `internal/kongd` 新增 `portfwd_methods.go`、`remotehost_doctor.go`、`wol.go` 等 | `L3-Server` (`isDaemon`) | 仅在 `kongd` 内处理控制面、审计、门票核销与跨节点单跳转发。 |
| `internal/agentinspect/remotehost.go`（新增） | `L3-Server Host Adapter` | 只读脱敏聚合，沿用 [inspect.go](../../internal/agentinspect/inspect.go) 的只读边界。 |
| `internal/servercli` 新增 `privacy_guard_cmd.go`、`portfwd_cli.go`、`remote_cli.go` | `L4 CLI Entrypoint` | 仅可调用 `L3-Server` 与 `L1-Wire`，隔离于 `L3-Client` 和 `mygo/ui`。 |

---

## 3. 并行开发协作模型与契约冻结（Track 0）

### 3.1 并行依赖拓扑

```mermaid
flowchart LR
  T0["Track 0: 共享契约与分层登记冻结 (1-2 天)"]
  T0 --> TA["Track A: 弱网流控与高刷解码/输入防连发 (P0)"]
  T0 --> TB["Track B: Windows GPU 零拷贝与真彩/虚拟屏 (P1)"]
  T0 --> TC["Track C: Iroh QUIC TCP 端口映射 (P1)"]
  T0 --> TD["Track D: Linux 原生被控端 linuxhost (P1)"]
  T0 --> TE["Track E: 隐私防窥/静音/Guard 崩溃自愈 (P1)"]
  TA --> TF["Track F: 脱敏诊断 CLI / Mesh WOL / 小窗 / 移动手势 (P2)"]
  TC --> TF
  TD --> TF
  TE --> TF
```

**协作规则**：
- **Wave 0（前置串行，约 1–2 天）**：在主干合并 `Track 0`，一次性冻结所有跨包共享 DTO、RPC 方法名、可选接口、`archlint` 分层登记和前端/后端桩实现；合并后开启各自 `git worktree`。
- **Wave 1（立即全面并行）**：`Track A`、`Track B`、`Track C`、`Track D`、`Track E` 五条轨道文件完全隔离，各自运行独立单测并合入主干。
- **Wave 2（合并集成）**：在 `Track A/C/D/E` 契约就绪后合入 `Track F`，最后执行全平台 Stage 1 与 Stage 2 `cua-pool` 验收。

### 3.2 严格文件所有权矩阵（严禁跨界修改）

| 轨道 | 独占修改的现有文件 | 独占新增的文件 / 目录 | 只读依赖（不得修改） |
| --- | --- | --- | --- |
| **Track 0**（前置冻结） | [remotehost_types.go](../../internal/kongproto/remotehost_types.go)、[remotehost_contract.go](../../internal/kongproto/remotehost_contract.go)、[layers.go](../../internal/archlint/layers.go)、[remotehost_manager.go](../../internal/kongd/remotehost_manager.go)、[remotehost_methods.go](../../internal/kongd/remotehost_methods.go)、[cli.go](../../internal/servercli/cli.go)（仅注册命令入口） | `internal/transport/portfwd/doc.go`、`internal/remotehost/linuxhost/linuxhost.go`（空接口与桩） | 全仓现有实现 |
| **Track A**（P0 流控、高刷解码、遥测与输入） | [remotehost_budget_cc.go](../../internal/transport/remotertp/remotehost_budget_cc.go)、[remotehost_fec_gf256.go](../../internal/transport/remotertp/remotehost_fec_gf256.go)、[remotehost_rtp_media.go](../../internal/transport/remotertp/remotehost_rtp_media.go)、[remotehost_rtp_frames.go](../../internal/transport/remotertp/remotehost_rtp_frames.go)、[client_remotehost.go](../../internal/kongrpc/client_remotehost.go)、[remotehost_stream.go](../../internal/kongd/remotehost_stream.go)、[remotehost_capture.go](../../internal/kongd/remotehost_capture.go)、[Capture.swift](../../internal/remotehost/swift/Sources/Remotehost/Capture.swift)、[Encoder.swift](../../internal/remotehost/swift/Sources/Remotehost/Encoder.swift)、[Input.swift](../../internal/remotehost/swift/Sources/Remotehost/Input.swift)、[Decoder.swift](../../internal/remoteview/swift/Sources/Remoteview/Decoder.swift)、[mf_windows.rs](../../internal/remoteview/mfdec/rust/src/mf_windows.rs)、[stream_frames.go](../../internal/ui/remotedesktop/stream_frames.go) | `internal/ui/remotedesktop/stream_frames_test.go` | Track 0 冻结接口 |
| **Track B**（P1 Windows 零拷贝与虚拟屏驱动） | [winhost.go](../../internal/remotehost/winhost/winhost.go)、[win_capture.rs](../../internal/remotehost/winhost/rust/src/win_capture.rs)、[win_encoder.rs](../../internal/remotehost/winhost/rust/src/win_encoder.rs)、[win_input.rs](../../internal/remotehost/winhost/rust/src/win_input.rs)、[build-windows.sh](../../script/build-windows.sh)（仅用于 NSIS 安装包集成已签名的 `IddCx` 驱动产物） | `internal/remotehost/winhost/rust/src/win_nvenc.rs`、`internal/remotehost/winhost/rust/src/win_virtual_display.rs`、`internal/remotehost/winhost/rust/src/win_d3d_vpp.rs`、`drivers/windows/kong-virtual-display/**`、`script/build-win-vdd.ps1` | Track 0 冻结接口 |
| **Track C**（P1 TCP 端口映射） | [node_proxy.go](../../internal/kongd/node_proxy.go)（仅导出 `isAllowedMeshProxyPath` 条目）、[pairing_remote_serve.go](../../internal/kongd/pairing_remote_serve.go)（仅挂 `/api/portfwd/tunnel` 路由） | `internal/transport/portfwd/*`、`internal/kongd/portfwd_methods.go`、`internal/kongrpc/portfwd.go`、`internal/servercli/portfwd_cli.go` | [p2p_listener.go](../../internal/kongd/p2p_listener.go)、[client_quic.go](../../internal/kongrpc/client_quic.go) |
| **Track D**（P1 Linux 被控端） | [backend.go](../../internal/remotehostsvc/backend.go)（构建标签拓展至 `linux`）、[backend_stub.go](../../internal/remotehostsvc/backend_stub.go)、[net_helpers.go](../../internal/kongproto/net_helpers.go)、[host_connector.go](../../internal/transport/meshconn/host_connector.go) | `internal/remotehost/linuxhost/**`、`internal/remotehostsvc/service_linux.go` | [remotehost_types.go](../../internal/kongproto/remotehost_types.go) |
| **Track E**（P1 隐私防窥与 Guard） | [remotehost_unlock.go](../../internal/kongd/remotehost_unlock.go)、[remotehost_audio](../../internal/remotehost/swift/Sources/Remotehost/AudioEncoder.swift)、[win_audio.rs](../../internal/remotehost/winhost/rust/src/win_audio.rs)、[stage_controls.go](../../internal/ui/remotedesktop/stage_controls.go) | `internal/remotehostsvc/privacy_guard.go`、`internal/servercli/privacy_guard_cmd.go`、`internal/remotehost/swift/Sources/Remotehost/PrivacyScreen.swift`、`internal/remotehost/winhost/rust/src/win_privacy.rs` | Track 0 隐私枚举与 RPC |
| **Track F**（P2 诊断/HUD/WOL/小窗/手势） | [inspect.go](../../internal/agentinspect/inspect.go)、[app_mode.go](../../internal/ui/remotedesktop/app_mode.go)、[stream_input.go](../../internal/ui/remotedesktop/stream_input.go)、[canvas_hud.go](../../internal/ui/remotedesktop/canvas_hud.go)、[state.go](../../internal/ui/remotedesktop/state.go)、[connect.go](../../internal/ui/remotedesktop/connect.go)、[chrome_and_picker.go](../../internal/ui/remotedesktop/chrome_and_picker.go)（Wave 2 在 Track A 合入后顺带在 [stream_frames.go](../../internal/ui/remotedesktop/stream_frames.go) 接通 HUD 遥测读取） | `internal/agentinspect/remotehost.go`、`internal/servercli/remote_cli.go`、`internal/kongd/wol_methods.go`、`internal/ui/remotedesktop/touch_gesture.go` | Track A–E 产出接口 |

### 3.3 Track 0 冻结共享契约定义

以下核心类型和接口在 Track 0 一次性写入 [remotehost_types.go](../../internal/kongproto/remotehost_types.go)、[remotehost_rtp_media.go](../../internal/transport/remotertp/remotehost_rtp_media.go) 与 [remotehost_manager.go](../../internal/kongd/remotehost_manager.go)，各轨道严禁擅自更改字段名与 JSON Tag：

```go
// 1. Track A 共享：StreamProtectionDecision 自适应下发与后端扩展接口
// internal/transport/remotertp/remotehost_rtp_media.go
// RemoteHostRTPSenderConfig 新增：
//   OnAdapt func(dec StreamProtectionDecision) // 与原有 OnBitrate 兼容并存；非空时优先走 OnAdapt

// internal/kongd/remotehost_manager.go 新增可选接口（现有 macOS/Windows 未实现时自动回退 SetBitrate）：
type remoteHostStreamLimitsSetter interface {
    SetStreamLimits(ctx context.Context, encoderID string, bps, maxFPS int, scale float64) error
}

// 2. Track A 输入防连发契约（internal/kongproto/remotehost_types.go）：
// RemoteHostInputEvent 新增字段：
//   Seq    uint64 `json:"seq,omitempty"`    // 单调递增输入序号，用于高 RTT 乱序去重
//   Repeat bool   `json:"repeat,omitempty"` // 仅当显式为 true 时允许合成自动连发，默认 false 抑制系统连发

// 3. Track E 隐私防窥与主机静音契约（internal/kongproto/remotehost_types.go）：
type RemoteHostPrivacyMode string

const (
    RemoteHostPrivacyOff       RemoteHostPrivacyMode = "off"
    RemoteHostPrivacyCurtain   RemoteHostPrivacyMode = "curtain"    // 物理屏遮罩/壁纸，采集继续
    RemoteHostPrivacyScreenOff RemoteHostPrivacyMode = "screen_off" // 关闭物理输出或亮度归零
)

type RemoteHostPrivacyState struct {
    Mode          RemoteHostPrivacyMode `json:"mode"`
    HostMuted     bool                  `json:"host_muted"`
    GuardActive   bool                  `json:"guard_active"`
    GuardPID      int                   `json:"guard_pid,omitempty"`
    SupportedModes []RemoteHostPrivacyMode `json:"supported_modes,omitempty"`
}

// RemoteHostSettings 扩展持久化配置：
//   PrivacyAutoMode     RemoteHostPrivacyMode `json:"privacy_auto_mode,omitempty"`
//   MuteHostOnRemote    bool                  `json:"mute_host_on_remote,omitempty"`
//   PortForwardAllowLAN bool                  `json:"port_forward_allow_lan,omitempty"` // 默认 false（仅允许 127.0.0.1/::1）；节点显式开启后允许远端局域网，仍禁用 169.254.0.0/16 与 fe80::/10

// internal/kongd/remotehost_manager.go 新增可选后端接口：
type remoteHostPrivacyBackend interface {
    SetPrivacyMode(ctx context.Context, mode RemoteHostPrivacyMode) (RemoteHostPrivacyState, error)
    SetHostAudioMute(ctx context.Context, muted bool) error
}

// 4. Track C TCP 端口映射契约（internal/kongproto/remotehost_types.go 或 portfwd）：
type PortForwardSpec struct {
    RuleID     string `json:"rule_id"`
    LocalBind  string `json:"local_bind,omitempty"`  // 默认 "127.0.0.1:<port>"
    TargetHost string `json:"target_host"`           // 默认 "127.0.0.1"，按策略允许 LAN IP
    TargetPort int    `json:"target_port"`           // 1..65535
    NodeID     string `json:"node_id,omitempty"`     // 空表示当前被控端
}

type PortForwardTicket struct {
    Ticket      string `json:"ticket"`
    TargetHost  string `json:"target_host"`
    TargetPort  int    `json:"target_port"`
    ExpiresAtMs int64  `json:"expires_at_ms"`
}

// 5. Track F 脱敏诊断能力字段（internal/kongproto/remotehost_types.go）：
type RemoteHostDoctorReport struct {
    Platform           string                  `json:"platform"`
    Backend            string                  `json:"backend"` // "darwin" | "windows" | "linux-x11" | "linux-portal" | "none"
    Permissions        map[string]string       `json:"permissions"`
    HardwareEncoder    string                  `json:"hardware_encoder"` // "videotoolbox" | "nvenc" | "mf-d3d11" | "vaapi" | "software" | "none"
    SupportsHEVC       bool                    `json:"supports_hevc"`
    SupportsChroma444  bool                    `json:"supports_chroma_444"`
    SupportsHDR        bool                    `json:"supports_hdr"`
    SupportsZeroCopy   bool                    `json:"supports_zero_copy"`
    SupportsVirtualDisp bool                   `json:"supports_virtual_display"`
    PrivacyModes       []RemoteHostPrivacyMode `json:"privacy_modes"`
    PortForwardReady   bool                    `json:"port_forward_ready"`
    GuardHealthy       bool                    `json:"guard_healthy"`
    ActiveSessions     int                     `json:"active_sessions"`
    ActiveLeases       int                     `json:"active_leases"`
}

// 6. Track A & Track F 实时链路与端到端帧延迟遥测契约（internal/kongproto/remotehost_types.go）
// 仅在客户端开启监控面板并发起 stream.ping 时按需捎带于 stream.pong.telemetry；HUD 关闭时零额外发包。
type RemoteHostStreamTelemetry struct {
    CaptureDelayUs   int64   `json:"capture_delay_us,omitempty"`
    EncodeDelayUs    int64   `json:"encode_delay_us,omitempty"`
    PacerDelayUs     int64   `json:"pacer_delay_us,omitempty"`
    SenderLossPct    float64 `json:"sender_loss_pct,omitempty"`
    FECOverheadPct   float64 `json:"fec_overhead_pct,omitempty"`
    TargetBitrateBps int64   `json:"target_bitrate_bps,omitempty"`
    TargetFPS        int     `json:"target_fps,omitempty"`
    TargetScale      float64 `json:"target_scale,omitempty"`
    CongestionState  string  `json:"congestion_state,omitempty"`
}

// 接收端 2 秒滑动窗口 RTP 丢包与 FEC/NACK 恢复统计（由 RemoteHostRTPReceiver 计算，RemoteHostStream.NetworkStats() 暴露）
type RemoteHostReceiverNetStats struct {
    RawLossPct        float64 `json:"raw_loss_pct"`       // 网络层原始丢包率（FEC/NACK 修复前）
    EffectiveLossPct  float64 `json:"effective_loss_pct"` // 修复后实际残余丢包率
    FECRecoveredPkts  uint64  `json:"fec_recovered_pkts"`
    NACKRecoveredPkts uint64  `json:"nack_recovered_pkts"`
    WindowPackets     uint64  `json:"window_packets"`
}
```

**Track 0 新增/扩展 RPC 方法总表**：

| RPC 方法 | 所属轨道 | 最小鉴权 | 说明 |
| --- | --- | --- | --- |
| `remotehost.privacy.status` | Track E | 已配对观看/控制主体 | 查询当前隐私模式、主机静音及 Guard 健康状态 |
| `remotehost.privacy.set` | Track E | `remoteHostActionControl`（需控制租约或本地管理员） | 切换 `off` / `curtain` / `screen_off`（带多观看端引用计数） |
| `remotehost.audio.host_mute` | Track E | `remoteHostActionControl` | 开启或关闭被控端物理扬声器静音，远端仍正常收听声音 |
| `portfwd.ticket` | Track C | `canManageDevice` | 签发 15 秒一次性 TCP 隧道门票（校验禁止端口与元数据网段） |
| `portfwd.list` / `portfwd.open` / `portfwd.close` | Track C | `canManageDevice` / 本地管理 | 管理客户端本地 `127.0.0.1` 端口转发规则与活动流统计 |
| `remotehost.doctor` | Track F | `remoteHostActionEnumerate` | 返回 `RemoteHostDoctorReport` 脱敏诊断结构 |
| `mesh.wol.wake` | Track F | `canManageDevice` | 由同局域网在线节点向目标节点 `NodeCard` 发布的 MAC 发送 Magic Packet |

---

## 4. Track A：弱网流控联动、高刷解码呈递解耦与输入防连发（P0）

### 4.1 问题定位（基于当前源码）

1. **决策与执行断层**：[remotehost_budget_cc.go](../../internal/transport/remotertp/remotehost_budget_cc.go#L248-L261) 已输出 `TargetScale` 与 `TargetMaxFPS`，但 [remotehost_rtp_media.go](../../internal/transport/remotertp/remotehost_rtp_media.go#L411-L460) 只把 `VideoBitrateBps` 传给 `OnBitrate`，完全丢弃了缩放和帧率建议；同时 `remoteHostAdaptiveLadder` 最低仅降到 `20 fps`，在 600–800 kbps 中继弱网下仍易拖垮队列。
2. **带宽临界点锯齿震荡**：当前 `remoteHostProtectionBudgetController` 未记忆引发拥塞的“破损码率”，链路一旦恢复就立刻向上探测，导致每 10–20 秒打爆一次中继。
3. **客户端高刷队列与采集上限**：[stream_frames.go](../../internal/ui/remotedesktop/stream_frames.go#L158) `decodeQ` 仅 4 帧且每到来一帧串行等待，120/144Hz 输入偶发渲染延迟就会丢弃 P 帧、置 `readerDropWaitIDR = true` 并请求 IDR，造成“一抖就全屏卡顿”；同时 [Capture.swift](../../internal/remotehost/swift/Sources/Remotehost/Capture.swift#L143) 把实时采集 `limit` 锁死在 `2560`，使高分屏无法发挥 `Encoder.swift` 支持 4K 的能力。
4. **高 RTT 输入连发**：[Input.swift](../../internal/remotehost/swift/Sources/Remotehost/Input.swift) 和 [win_input.rs](../../internal/remotehost/winhost/rust/src/win_input.rs) 尚未对远端按键超时与系统自动连发做抑制，跨网长延迟下 `key_up` 晚于系统 autorepeat 阈值（约 500ms）便会打出大量重复字符。

### 4.2 详细改动设计

1. **接通自适应降帧与防锯齿恢复算法（`internal/transport/remotertp/`）**
   - 拓展 `remoteHostAdaptiveLadder` 极弱网阶梯（仅在码率已触及 `minVideoBps` 且连续处于 `"congested"` 超过 `3s` 时触发帧率下探）：
     - `>= 3.0 Mbps`: `scale=1.0, maxFPS=60`（受用户设置上限约束，高刷场景保留用户选择的 `120/144`）
     - `>= 1.5 Mbps`: `scale=1.0, maxFPS=45`
     - `>= 900 kbps`: `scale=0.75, maxFPS=30`
     - `>= 700 kbps`: `scale=0.55, maxFPS=20`
     - 持续触底 `minVideoBps`（600 kbps）：按 `[20 -> 12 -> 8 -> 5]` 每 3 秒阶梯下探，**优先保住每帧清晰度与操作可响应性，避免 60fps 冻屏**。
   - **破损码率记忆与 90% 上限爬升**：借鉴 `uu-remote-linux` `video_governor.rs`，在 `remoteHostProtectionBudgetController` 增加 `brokenBitrateBps` 与 `lastProbeAt`：
     - 当触发 `"congested"` 时记录 `brokenBitrateBps = effectiveTotal`；
     - 后续恢复爬升上限锁定在 `min(maxVideoBps, brokenBitrateBps * 90 / 100)`；
     - 仅当连续 `60s` 维持 `"normal"` 且无队列膨胀时，允许越过 `90%` 上限做一次递增探测；若再次拥塞则更新 `brokenBitrateBps` 并重置 `60s` 计时器。
   - **接通下发路径**：`RemoteHostRTPSender` 通过 `OnAdapt(dec)` 上报完整 `StreamProtectionDecision` → `RemoteHostManager.SetStreamLimits` 对多观看端取最小值（`min(bps)`, `min(maxFPS)`, `min(scale)`），同时做 8% 码率防抖与 `2s` 帧率/缩放防抖，再下发后端。
   - **后端无重启应用**：
     - macOS [Capture.swift](../../internal/remotehost/swift/Sources/Remotehost/Capture.swift)：在 `ScreenSource` 中新增 `updateStreamLimits(maxFPS, scale)`，直接调整 `SCStreamConfiguration.minimumFrameInterval` 并调用 `stream.updateConfiguration`，不重建 `SCStream`、不丢控制租约；缩放变更仅在比例跨越 `0.1` 阈值时平滑重配输出宽高。
     - Windows / Linux 后端：由采集节拍器按 `1_000_000 / maxFPS` 微秒做自适应跳帧，编码器按新码率热调。

2. **客户端批量解码 + 仅呈递最新帧 + 放开 4K 采集上限**
   - 改造 [stream_frames.go](../../internal/ui/remotedesktop/stream_frames.go)：
     - `decodeQ` 容量从 `4` 扩到 `8`；
     - 在解码工作协程实现**有界批量排空**：每次从 `decodeQ` 按 FIFO 连续消费最多 `8` 个压缩帧或累计耗时不超过 `4ms`（由解码器保持参考帧链不中断），解码完成后仅将**最后一帧可用图像**提交 UI 渲染刷新，丢弃中间过时画面，避免 `decodeQ` 积压引发不必要的 `RequestKeyframe`。
     - 检查 [Decoder.swift](../../internal/remoteview/swift/Sources/Remoteview/Decoder.swift) 与 [mf_windows.rs](../../internal/remoteview/mfdec/rust/src/mf_windows.rs)：把仅用于解码参考链但将被覆盖的中间帧跳过 `CMSampleBuffer` 呈递封装和纹理上传，进一步削减 GPU 拷贝。
   - 放开 macOS 4K 采集上限：将 [Capture.swift](../../internal/remotehost/swift/Sources/Remotehost/Capture.swift#L143) 实时流的 `limit` 由 `2560` 提升至 `3840`（`CaptureSnapshot` 维持 `2048`），同步调整 [remotehost.go](../../internal/kongd/remotehost.go#L43) `"high"` 预设为 `MaxWidth: 3840, MaxHeight: 2160`，由既有 [remotehost_device_policy.go](../../internal/kongd/remotehost_device_policy.go) 自动对老旧 GPU/移动设备降级封顶。

3. **高 RTT 按键防连发与看门狗保护**
   - macOS [Input.swift](../../internal/remotehost/swift/Sources/Remotehost/Input.swift)：构造 `CGEvent` 键盘事件时显式调用 `event.setIntegerValueField(.keyboardEventAutorepeat, value: input.repeat ? 1 : 0)`，并去重同一 `keyCode` 未带 `repeat=true` 的重复 `key_down`；
   - Windows [win_input.rs](../../internal/remotehost/winhost/rust/src/win_input.rs)：若 `held_keys` 已包含该扫描码且 `ev.repeat == false`，忽略重复下压；
   - 两端与 `RemoteHostManager` 租约层共同维护 `held_keys` 时间戳表，单键持续按下超过 `800ms` 未收到 `key_up` 或心跳续期时（非刻意长按修饰键或收到控制端断连/租约释放），自动补发合成 `key_up`。

4. **实时链路丢包与 6 段端到端帧耗时采集（无跨机时钟误差、无额外发包）**
   - **补齐 6 段帧耗时（复用现有 `RemoteHostPipelineTiming`）**：macOS（Track A）、Windows（Track B）、Linux（Track D）原生后端各自写入单帧 `CaptureDelayUs` 与 `EncodeDelayUs`；`RemoteHostRTPSender` 写入发送排队/平滑延迟 `PacerDelayUs`；[remotehost_rtp_frames.go](../../internal/transport/remotertp/remotehost_rtp_frames.go) 保留接收组帧 `AssemblyDelayUs`；`remoteview` 写入客户端解码与呈递 `DecodeDelayUs`、`RenderDelayUs`。
   - **无时钟偏差计算端到端帧延迟（`frm.`）**：不依赖两台主机系统时钟同步，统一按分段累加公式估算 `FrameLatencyMs = (CaptureDelayUs + EncodeDelayUs + PacerDelayUs)/1000 + RTT/2 + (AssemblyDelayUs + DecodeDelayUs + RenderDelayUs)/1000`。
   - **2 秒滑动窗口 RTP 丢包统计**：在 `RemoteHostRTPReceiver` 中按 16-bit 序号回绕安全统计 2 秒滑窗内期望包数、网络原始丢失率 `RawLossPct`、FEC/NACK 修复包数与修复后残余丢失率 `EffectiveLossPct`，由 [client_remotehost.go](../../internal/kongrpc/client_remotehost.go) `RemoteHostStream.NetworkStats()` 对上层暴露。
   - **零额外报文捎带回传**：[remotehost_stream.go](../../internal/kongd/remotehost_stream.go) 仅在 `stream.ping`（HUD 开启时 `1Hz` 触发，HUD 关闭时 `0` 触发）请求遥测时，把 `RemoteHostStreamTelemetry` 可选挂在既有 `stream.pong` 的 `telemetry` 字段中回传，不引入独立周期推送。

### 4.3 Track A 验收标准
- `remotehost_budget_cc_test.go` 覆盖：600 kbps 持续拥塞下探至 `5 fps`、`brokenBitrateBps` 90% 上限止步、60s 无丢包突破试探、多观看端取最小限制值。
- `stream_frames_test.go` 模拟 144Hz 压缩帧输入配合 60Hz 呈递与偶发 15ms 渲染卡顿：`0` 次参考链断裂、`0` 次非预期 IDR 请求。
- 高 RTT 输入单测：连续发送重复 `key_down(repeat=false)` 仅注入一次物理下压，断连/释放租约 100% 清空 `held_keys`。
- 丢包与遥测单测：在 `RemoteHostRTPReceiver` 注入模拟 5% 随机丢包并启用 FEC 恢复，验证 2 秒滑窗统计出 `RawLossPct ≈ 5%`、`EffectiveLossPct ≈ 0%`，且 `stream.ping`/`stream.pong` 能完整回传 `RemoteHostStreamTelemetry`。

---

## 5. Track B：Windows 采集编码 GPU 零拷贝与真彩/虚拟屏升级（P1）

### 5.1 现有瓶颈（[win_capture.rs](../../internal/remotehost/winhost/rust/src/win_capture.rs) & [win_encoder.rs](../../internal/remotehost/winhost/rust/src/win_encoder.rs)）

当前 `DxgiDuplicator::capture_frame` 每一帧都将 GPU 桌面纹理 `CopyResource` 到 `D3D11_USAGE_STAGING` 内存、再逐行 `memcpy` 到 CPU `Vec<u8>`，接着在 `win_encoder.rs` 中用 CPU 循环转换 BGRA -> NV12 并拷回 `MFCreateMemoryBuffer`。在 4K@60/144Hz 下 CPU 与内存带宽成为主要瓶颈；同时 `CaptureOptions` 中的 `Chroma444` 和 `HDR` 尚未在 Windows 接线，也缺少虚拟显示器。

### 5.2 零拷贝双硬件引擎架构

```mermaid
flowchart LR
  DXGI["DXGI IDXGIOutputDuplication\n(AcquireNextFrame -> ID3D11Texture2D GPU)"]
  DXGI -->|静止帧 timeout/AccumulatedFrames==0| SKIP["跳过编码 (0% 消耗)"]
  DXGI -->|有脏区/新帧| BRANCH{"硬件能力探测"}
  BRANCH -->|NVIDIA 驱动可用| NVENC["win_nvenc.rs (dlopen nvEncodeAPI64.dll)\n直接注册 ID3D11Texture2D\n支持 NV12 / AYUV(4:4:4) / P010(HDR)"]
  BRANCH -->|Intel / AMD / 通用 GPU| VPP["win_d3d_vpp.rs\nID3D11VideoProcessorBlt GPU 转码缩放 -> NV12"]
  VPP --> MFD3D["win_encoder.rs\nIMFDXGIDeviceManager + MF_SA_D3D11_AWARE 硬件 MFT"]
  BRANCH -->|无硬件编码器 / 失败| CPUFB["保留现有 CPU 回退路径"]
```

1. **通用 GPU 零拷贝路径（`win_d3d_vpp.rs` + [win_encoder.rs](../../internal/remotehost/winhost/rust/src/win_encoder.rs)）**
   - 保持 `DxgiDuplicator` 创建的 `ID3D11Device` 与 Media Foundation 共享，开启 `ID3D10Multithread::SetMultithreadProtected(true)` 并通过 `MFCreateDXGIDeviceManager` 绑定；
   - 查询 `IMFTransform::GetAttributes()` 的 `MF_SA_D3D11_AWARE`，非零时下发 `MFT_MESSAGE_SET_D3D_MANAGER`；
   - 使用 D3D11 `ID3D11VideoDevice` / `ID3D11VideoContext::VideoProcessorBlt` 在 GPU 显存内一步完成 `B8G8R8A8_UNORM -> NV12` 色彩空间转换与分辨率缩放（`max_width x max_height` 或自适应 `TargetScale`），通过 `MFCreateDXGISurfaceBuffer` 直接喂给硬件 MFT，**消除 Staging 读回与 CPU BGRA->NV12 转换**；
   - 当 `DXGI_OUTDUPL_FRAME_INFO.AccumulatedFrames == 0` 且无指针形状/位置变化时直接跳过采集与编码，实现桌面静置接近 `0%` GPU/CPU 占用。

2. **NVIDIA 增强零拷贝路径（`win_nvenc.rs`，遵循系统 DLL 依赖边界）**
   - 遵循 [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md)「`Winhost.dll` 仅静态链接 Windows 系统 DLL」的要求：通过 `LoadLibraryW("nvEncodeAPI64.dll")` 运行时动态加载 NVENC 12.1+，并复用内置 `nvEncodeAPI.h` 结构定义；若未安装 NVIDIA 驱动或初始化失败，无缝回退 `D3D11 VideoProcessor + MFT`；
   - 使用 `NV_ENC_DEVICE_TYPE_DIRECTX` 直接把 `ID3D11Texture2D`（无需转成 CUDA 指针）注册给 NVENC：
     - 标准模式：经 VPP 转 `DXGI_FORMAT_NV12` 送 H.264 Main / HEVC Main；
     - `Chroma444 == true`：经 VPP 输出 `DXGI_FORMAT_AYUV` 或 `R8G8B8A8` 注册为 `NV_ENC_BUFFER_FORMAT_ARGB`，启用 `NV_ENC_H264_PROFILE_HIGH_444_GUID` / `NV_ENC_HEVC_PROFILE_FREXT_GUID`；
     - `HDR == true`：探测显示器为 `DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020` 时采用 16-bit/10-bit `R10G10B10A2` / `P010` 纹理 + HEVC `Main10` PQ 编码；
   - 配置 `NV_ENC_PRESET_P4_GUID` + `NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY`、`enablePTD=0`、零 B 帧，支持 `nvEncReconfigureEncoder` 运行中热调码率（不中断会话，无需销毁编码器）与 `NV_ENC_PIC_FLAG_FORCEIDR` 按需关键帧。

3. **Windows 虚拟显示器驱动交付与集成（`win_virtual_display.rs` + `IddCx` UMDF2）**
   - 在 `drivers/windows/kong-virtual-display/` 实现基于 Windows WDK + `IddCx` 1.4+ 的 UMDF2 虚拟显示驱动（`KongVirtualDisplay`），支持动态创建虚拟显示器、按客户端请求或比例重设分辨率/刷新率（最高 4K@60/120Hz）以及在会话结束时销毁虚拟屏；
   - 新增 Windows 构建与签名脚本 `script/build-win-vdd.ps1`：使用 MSVC/WDK 编译 `KongVirtualDisplay.dll`、生成 `.inf` 与 `inf2cat` `.cat` 目录文件，并支持 `signtool`（EV/Attestation 正式签名以及开发 VM 测试签名模式）；
   - 通过 [build-windows.sh](../../script/build-windows.sh) 将预编译且已签名的驱动产物（`drivers/windows/kong-virtual-display/dist/<arch>/`）打入 NSIS 安装包，在安装/启用时调用 `pnputil /add-driver` 安装；在 macOS 交叉编译环境下若缺失预编译签名驱动产物，脚本输出明确提示并跳过驱动复制，保持现有跨平台桌面构建可用；
   - `win_virtual_display.rs` 通过命名管道 / `DeviceIoControl` 控制驱动；若用户未安装或手动禁用了驱动，`Info()` 中仍准确上报 `SupportsVirtualDisplay = false` 并自动隐藏虚拟屏入口，绝不阻塞常规桌面远控。

### 5.3 Track B 验收标准
- Win11 实机对比测试（1080p/4K@60fps）：CPU 占用较 Staging 拷贝路径下降 `>= 60%`，`DXGI Acquire -> Bitstream Output` 平均端到端编码延迟 `< 6ms`。
- 设备切屏、UAC 暗屏触发 `DXGI_ERROR_ACCESS_LOST` 后自动重建 Duplicator 并在 `<= 1s` 内继续推流不中断会话。
- NVENC 热调码率测试：`12 Mbps -> 2 Mbps -> 12 Mbps` 全程无编码器重启且无花屏。
- Windows 11 实机/VM 完成签名版 `KongVirtualDisplay` 安装（`pnputil /add-driver`）、动态建屏与会话结束销屏，在无物理显示器接入时仍能稳定采集推流；禁用或卸载驱动后自动回退并隐藏虚拟屏选项。

---

## 6. Track C：基于 Iroh QUIC Stream 的 TCP 端口映射（P1）

### 6.1 设计思路：补充而非替换现有 HTTP Loopback 代理

Kong 目前已在 [node_proxy.go](../../internal/kongd/node_proxy.go) 实现了 `workspace.loopback_ticket` 和 `/api/node/loopback/<port>/...`（HTTP/WebSocket 反向代理，供 Web 预览页内嵌访问）。但研发场景大量依赖原生 TCP 客户端（`psql`、`redis-cli`、`ssh`、gRPC 调试器、Chrome 本地 DevTools 或原生客户端访问 `127.0.0.1:<localPort>`）。

不同于 UU 远程在 WebRTC DataChannel 上自己封装 `SYN/FIN/DATA` 帧且无法处理 TCP 半关闭，Kong 可以直接把每条 TCP 连接映射到 **一条独立的原生双向流**（Iroh QUIC `BiStream` 或 TLS `net.Conn`），利用 `http.Hijacker` 零额外包头透传原始字节，天然获得 QUIC 流量控制、背压与 `CloseWrite()` 半关闭能力。

### 6.2 建连与跨 `PeerHub` 单跳序列

```mermaid
sequenceDiagram
  participant App as 本机程序 (127.0.0.1:L)
  participant Client as Kong 客户端 Listener (L0 portfwd)
  participant Ingress as 入口 kongd (可选 PeerHub 跳点)
  participant Target as 目标节点 kongd (node_proxy/portfwd)
  participant Svc as 目标主机服务 (Host:R)

  App->>Client: TCP Connect 127.0.0.1:L
  Client->>Target: RPC portfwd.ticket (经 PeerHub 路由)
  Target-->>Client: 15s 一次性 Ticket (绑定主体+目标)
  Client->>Ingress: OpenStream -> GET /api/mesh/node/<B>/api/portfwd/tunnel?ticket=... (Upgrade: kong.portfwd.v1)
  Ingress->>Target: 单跳转发 Upgrade 请求
  Target->>Target: 校验 Ticket + 安全策略检查
  Target->>Svc: net.DialTimeout("tcp", "Host:R", 5s)
  Target-->>Client: HTTP 101 Switching Protocols + Hijack 底层连接
  par 双向全双工流透传 (含 CloseWrite 半关闭)
    App-->>Svc: 原始 TCP 字节流
    Svc-->>App: 原始 TCP 字节流
  end
```

### 6.3 核心组件与安全边界

1. **L0 复用包 `internal/transport/portfwd/`**
   - `ListenerManager`：按规则在客户端按需监听 `127.0.0.1:<local_port>`（若传 `0` 则系统分配临时端口并返回）；没有转发规则时 `0` goroutine、`0` 端口监听。
   - 每接入一个本机 TCP 连接，分配单流并发槽位，向目标节点申请一次性 `portfwd.ticket`（TTL `15s`），经 `kongrpc.Client` 拨出底层 `net.Conn` 并完成 `HTTP/1.1 101 Switching Protocols (Upgrade: kong.portfwd.v1)` 握手后，用两条轻量协程执行 `io.Copy` 并在读到 `EOF` 时精准调用对端的 `CloseWrite()`。
   - 在 Iroh QUIC 连接上将流优先级设为 `IrohStreamPriorityInteractive`（低于实时键鼠控制、不抢占音视频主调度）。

2. **服务端鉴权与目的地限制（`internal/kongd/portfwd_methods.go` + [pairing_remote_serve.go](../../internal/kongd/pairing_remote_serve.go)）**
   - **禁止转发到自身控制端口**：复用 [node_proxy.go](../../internal/kongd/node_proxy.go#L81) `isOwnListeningPort` 拒绝访问 `kongd` 自身所有监听端口；
   - **目标地址策略**：默认 `RemoteHostSettings.PortForwardAllowLAN = false`，仅允许 `127.0.0.1` / `::1` / `localhost`；当被控节点显式开启 `PortForwardAllowLAN = true` 后才允许转发至远端局域网私网地址，且无论是否开启都强制禁止链接本地云元数据地址段 `169.254.0.0/16` 与 `fe80::/10`、多播及环回越权；
   - **Ticket 绑定**：门票绑定 `Principal` 身份（`pairedClientID` / `TailnetUser` / `peer`）+ `TargetHost:TargetPort`，一次消费立即作废；
   - **资源上限与审计**：单节点活跃 `portfwd` 流上限 `128`、单连接空闲超时（无读写 `10 分钟` 可配）、建连/断连记录写入 `remotehost-audit.jsonl`（严禁记录任何 TCP 载荷）；
   - 将 `/api/portfwd/tunnel` 加入 `node_proxy.go` `isAllowedMeshProxyPath` 白名单，使手机/本地桌面可透明穿透访问 SSH 接入节点或远端内网机器。

3. **与工作台及 CLI 集成**
   - 终端/会话消息流中已有的端口识别逻辑（基于 `workspace.ports.list`）可直接提供「本地映射」动作；
   - `Track F` 的 `kong [-S <host>] remote port-forward <localPort>:<targetHost>:<targetPort>` 提供脚本化后台/前台映射，退出（SIGINT/SIGTERM）自动关闭监听器。

---

## 7. Track D：Linux 原生被控端 `linuxhost`（P1）

### 7.1 架构定位与 MyGo Native Module 接入

借鉴 `VallierDev/uu-remote-linux` 在 X11、Wayland Portal/EIS、NVENC/VAAPI 零拷贝及系统保活上的实战验证，为 Kong 构建原生 Rust 模块 `internal/remotehost/linuxhost/`，完全镜像 [winhost](../../internal/remotehost/winhost/winhost.go) 的架构：

```text
internal/remotehost/linuxhost/
├── linuxhost.go              # //go:build linux && !android, 实现与 remotehost.Service 一致的方法集
├── linuxhost_native.go       # mygo:native 桥接生成
├── types.go
└── rust/
    ├── Cargo.toml            # x11rb, nix, zbus; 可选 feature: portal, wayland, nvenc, vaapi
    ├── build.rs              # 仅构建轻量 C shim (dri3/vaapi/nvenc/portal-eis)
    └── src/
        ├── lib.rs            # MyGo 服务入口 + 后端自适应探测与回退编排
        ├── x11_capture.rs    # XDamage + XShm / DRI3 DMA-BUF 事件驱动采集
        ├── x11_input.rs      # XTest 注入 + 按键期 autorepeat 抑制 + XFixes 光标 + X11 剪贴板
        ├── x11_displays.rs   # RandR 多显示器枚举、模式切换与退出自动恢复
        ├── portal_backend.rs # xdg-desktop-portal RemoteDesktop/ScreenCast + PipeWire + libei (EIS)
        ├── wlroots_backend.rs# 可选 Hyprland/niri wlr-screencopy + wlr-output-power
        ├── enc_nvenc.rs      # dlopen libcuda.so.1 / libnvidia-encode.so.1 (CUDA 锁页零拷贝)
        ├── enc_vaapi.rs      # dlopen libva.so.2 / libva-drm.so.2 (DRI3 DMA-BUF -> VPP -> VCN/QSV)
        ├── enc_openh264.rs   # 无 GPU 时轻量软编保底 (OpenH264 / dlopen x264)
        ├── audio_pulse.rs    # PulseAudio/PipeWire @DEFAULT_MONITOR@ -> AAC-LC 48kHz
        ├── lock_logind.rs    # D-Bus 订阅 logind LockedHint + dlopen libpam 解锁 + stale greeter 清理
        └── uinput_input.rs   # 可选 /dev/uinput 虚拟键鼠（无布局依赖）
```

在 [backend.go](../../internal/remotehostsvc/backend.go) 中将构建标签扩展为 `//go:build (darwin || windows || linux) && !ios && !android`，新增 `internal/remotehostsvc/service_linux.go` 装配 `linuxhost.New()`；[backend_stub.go](../../internal/remotehostsvc/backend_stub.go) 收窄为 `(!darwin && !windows && !linux) || ios || android`。

### 7.2 零硬依赖发行策略

借鉴 `uu-remote-linux` 最核心的可移植工程经验：
1. **运行时 `dlopen` 硬件与系统库**：`libcuda.so.1`、`libnvidia-encode.so.1`、`libva.so.2`、`libva-drm.so.2`、`libpam.so.0`、`libpulse.so.0` 均按需在运行时 `dlopen`，二进制本身不携带强 `DT_NEEDED`，保证同一份预编译发行包既能在纯 CPU 无头云服务器上运行，也能在装有 NVIDIA/AMD/Intel 驱动的图形工作站直接启用零拷贝硬编。
2. **启动硬件能力自检缓存**：参照 `uu-remote-linux` `warm_auto_probe` 策略，首次桌面会话前后台执行单帧合成 IDR 探测（超时 3s），记录 `NVENC -> VAAPI -> Software` 可用顺序，硬件探测失败缓存 10 分钟；`nvidia` 设备存在状态变化时自动刷新。

### 7.3 同波次双后端（X11/Xvfb + GNOME/KDE Wayland）与可选 wlroots 扩展

> 并行协作说明：按已确认范围，`X11/Xvfb` 与 `GNOME/KDE Wayland Portal + libei EIS` 在 Wave 2 同波次合并交付与验收。Track D 内部可基于 `lib.rs` 的统一采集/输入 trait，将 `x11_*.rs` 与 `portal_backend.rs` / `lock_logind.rs` / `uinput_input.rs` 拆为两个并行子任务推进，在 Wave 2 汇总验收。

1. **Wave 2 必选后端 A：X11 / Xorg 与 Xvfb 无头桌面**
   - **事件驱动采集（0 空转）**：`x11_capture.rs` 使用 `x11rb` 订阅根窗口 `XDamage`（`ReportLevel::NON_EMPTY`），配合 `poll(conn_fd)` 阻塞等待，无画面变动时不触发编码（静置 `0%` CPU）；若以 `Xvfb` 跑在无显示器开发机上，完全复用同一套 X11 路径。
   - **双零拷贝编码链路**：
     - **AMD / Intel GPU**：`DRI3`（`xcb_dri3_open` + `gbm_bo_create` + `xcb_dri3_pixmap_from_buffer`）直出 DMA-BUF fd → 导入 `VASurfaceID` → `VAAPI VPP` GPU 内色彩转换与缩放 → VCN/QSV 硬件 H.264/HEVC 编码，CPU 全程不碰像素（Mesa 26 radeonsi 场景下参照 `c_engine/vaapi_engine.c` 打包 SPS/PPS/VPS 与 slice header）；不支持 DRI3 时自动退回 `XShm + vaPutImage`。
     - **NVIDIA GPU**：采集尺寸等于编码尺寸时，调用 `cuMemHostRegister(..., CU_MEMHOSTREGISTER_DEVICEMAP)` 将 `XShm` 共享内存直接锁页映射给 NVENC DMA 读取，避免重复拷贝（4:2:0 且桌面与编码同卡合成场景通过自适应阈值或环境开关 `KONG_LINUX_NVENC_DIRECT` 控制）；支持 H.264 High 4:4:4 与 HEVC FRExt 4:4:4。
     - **编码器关键不变式**：所有硬件路径均支持 `set_bitrate` 热调码率与 `request_keyframe` 即时 IDR；GOP 设 `2s`（软编保底设 `0.5s`）。
   - **输入与多屏**：`x11_input.rs` 通过 XTest 注入，仅在存在远端未释放按键期间临时关闭 X11 全局 autorepeat，防止高 RTT 下重复打字；支持 `xrandr --listmonitors` 枚举独立显示器并按偏移裁剪采集与映射点击。

2. **Wave 2 必选后端 B：GNOME / KDE Wayland（Portal + `libei` EIS）**
   - **Portal 单会话合并 + Token 持久化**：通过 `zbus` 调用 `org.freedesktop.portal.RemoteDesktop` 与 `ScreenCast` 在同一会话内合并申请屏幕+输入+剪贴板权限，并将 `restore_token` 以 `0600` 权限写入 `<StateDir>/linux-portal-restore.json`（禁止打印到日志），避免每次重连弹出授权窗；若服务以固定桌面单元名启动，同时注册一致的 `app_id`。
   - **EIS 分数缩放输入**：调用 `ConnectToEIS` 接入 `libei >= 1.1`，通过 `ei_region_get_mapping_id` 精确匹配逻辑坐标系与帧像素宽高，彻底解决 GNOME 125% / 166.67% / 200% 分数缩放下 `NotifyPointerMotionAbsolute` 拒收坐标的问题。
   - **指针嵌入智能切换**：借鉴 `UU_PORTAL_CURSOR_MODE` 自动切换机制：收到连续绝对移动时隐藏流内光标（由 Kong 客户端绘制零延迟本地光标），切入指针锁定相对移动超过 `200ms` 时切换为流内嵌入光标并静默刷新配置。

3. **后续可选扩展：wlroots（Hyprland / niri）**
   - 动态插件 `libkong-wlroots.so`，使用 `wlr-screencopy-unstable-v1` 双缓冲采集与 `wlr-output-power-management-unstable-v1` 唤醒熄屏显示器，支持旋转输出（90°/180°/270°）矩阵映射。

### 7.4 锁屏状态、PAM 解锁与虚拟网卡过滤校验

- **无轮询锁屏感知**：通过系统 D-Bus 订阅 `org.freedesktop.login1.Session` 的 `LockedHint` 属性信号，断线时才带超时调用 `loginctl` 一次；锁屏下：
  - KDE Plasma Wayland 已永久授权时直接采集真实锁屏桌面并用 `uinput` 注入密码；
  - GNOME Wayland 锁屏会关闭 Portal 会话，此时保留控制通道上报 `screen_locked: true` 并在收到授权 `remotehost.unlock` 后通过 `dlopen("libpam.so.0")` 校验密码 + `Unlock` 解锁会话、随即自动重建 Portal 会话；
  - 集成 KDE `stale_greeter` 清理逻辑，避免配置指纹 PAM 时 `kscreenlocker_greet` 残留导致黑屏死锁。
- **Linux 虚拟网桥过滤核查**：经核查，[net_helpers.go](../../internal/kongproto/net_helpers.go) 与 [host_connector.go](../../internal/transport/meshconn/host_connector.go) 的 Go 层已排除 `docker*`/`br-*`/`veth*`/`virbr*`/`zt*`；Track D 需在 `internal/irohp2p/rust` 上报 `DirectAddrs` 时同步校验，确保 Linux 多容器/ZeroTier 环境下不向对端广播无效虚拟网卡地址，避免局域网误绕行。

---

## 8. Track E：隐私防窥、被控端静音运行与崩溃自愈 Guard（P1）

### 8.1 设计核心：恢复优先于隐身

改变物理屏幕亮度/电源、覆盖全屏拦截遮罩、屏蔽本机输入或劫持默认音频输出属于**高风险系统状态修改**。借鉴 `uu-remote-linux` `docs/privacy-screen.md` 的实战教训：**决不允许主进程异常退出（含 `SIGKILL` / 断电 / 崩溃）把主机永久锁在黑屏或无声状态。**

### 8.2 Guard 进程崩溃自愈状态机

```mermaid
stateDiagram-v2
  [*] --> Idle: "0 隐私状态 / 无 Guard 进程"
  Idle --> Persisting: "收到 remotehost.privacy.set 或主机静音"
  Persisting --> SpawnGuard: "先落盘 <StateDir>/privacy-recovery.json (原亮度/输出状态/默认声卡)"
  SpawnGuard --> Active: "启动 kong __internal privacy-guard 持有匿名管道读端"
  Active --> Active: "新观看端加入 (引用计数+1) 或本机事件触发护屏巡检"
  Active --> Restoring: "最后观看端断开 / 收到 off / 本机逃生热键"
  Active --> CrashRecover: "主进程崩溃 / SIGKILL -> 管道 EOF 或 PID 消失 (<500ms 检出)"
  CrashRecover --> Restoring: "Guard 独立执行硬件与音频恢复"
  Restoring --> Idle: "恢复完成 -> 清理 recovery.json -> Guard 退出"
```

### 8.3 跨平台防窥与主机静音实现矩阵

| 平台 | `curtain`（防窥遮罩模式） | `screen_off`（关屏/黑屏模式） | `HostMuted`（被控端静音运行） | 本机强制逃生机制 |
| --- | --- | --- | --- | --- |
| **macOS** | 创建全屏置顶 `NSWindow`（黑色或“远程使用中”提示），将窗口 ID 加入 [Capture.swift](../../internal/remotehost/swift/Sources/Remotehost/Capture.swift) `SCContentFilter` 的 `exceptingWindows`/排除应用列表，确保远程画面全透视而本机全遮挡。 | 在 `curtain` 基础上保存物理显示器原亮度并将 `CoreDisplay` / IOKit 背光亮度调至 `0`（避免断开信号导致 WindowServer 销毁虚拟桌面上下文）。 | 创建或切换隐式静音聚合策略/保存系统输出静音状态（结合 `ScreenCaptureKit` 仅排除本机扬声器放大器输出前采集或静音系统物理输出并保持内部音频流），结束时恢复原静音状态与音量。 | 监听全局不可屏蔽组合键（如连续按 3 次 `Esc` 或 `Cmd+Option+Ctrl+Esc`），立即恢复亮度、关闭遮罩并释放远端控制租约。 |
| **Windows** | 全屏置顶分层黑窗 + 调用 `SetWindowDisplayAffinity(hwnd, WDA_EXCLUDEFROMCAPTURE)`（Win10 2004+ 原生 API），DXGI Desktop Duplication 自动透视黑窗采集真实桌面，本机屏幕全黑显示防窥提示。 | 在 `curtain` 基础上保存显示器电源/亮度并调用 `SendMessageW(HWND_BROADCAST, WM_SYSCOMMAND, SC_MONITORPOWER, 2)` 或置黑，若本地唤醒输入触发点亮由宿主每 2s 重压回关闭。 | 通过 WASAPI 监听或虚拟端/应用级音量控制静音物理输出设备同时保留 loopback，结束时恢复原设备音量与静音位（若系统声卡不支持独立 loopback 则仅在提示支持时开放）。 | 支持 Win+Ctrl+Alt+Esc 逃生与 `Ctrl+Alt+Del` SAS 系统接管，触发立即退出 `WDA_EXCLUDEFROMCAPTURE` 遮罩并收回远端控制权。 |
| **Linux** | KDE Wayland：创建 KWin 虚拟输出 + `kscreen-doctor` 将窗口迁至虚拟屏 + 全屏壁纸遮罩覆盖物理屏 + 禁用本地 `InputDevice`（需 `/dev/uinput` 接管输入）。 | KDE：KWin 虚拟输出 + `kscreen-doctor` 关闭物理输出；GNOME：Mutter `DisplayConfig.PowerSaveMode=3`（2s 巡检抗唤醒）；X11：记录原值后 `xrandr --output <out> --brightness 0`。 | 创建 PulseAudio / PipeWire null sink `kong-remote-sink`，将默认输出及现有播放流迁入该 sink 并从 `kong-remote-sink.monitor` 采集音频，退出时恢复原默认输出并卸载模块（借鉴 `virtual_audio.rs`）。 | 监听 `uinput` 物理源或指定逃生热键；主进程异常时由 `privacy-guard` 直接调用 `xrandr`/D-Bus/`pactl` 全部还原。 |

### 8.4 自愈 Guard 硬性约束

1. **先落盘、再拉起 Guard、最后改系统状态**：任何修改物理显示、输入设备或默认音频设备的操作，必须等 `privacy-recovery.json` 写入磁盘且 `kong __internal privacy-guard --parent-pid <pid> --record <path>` 就绪确认后才可执行。
2. **纯进程边界检测，不靠心跳超时猜测**：`kongd` 与 `privacy-guard` 之间持有单向匿名管道（`os.Pipe()`）。`privacy-guard` 阻塞读取该管道 `EOF`（内核在父进程无论以何种方式终止都会毫秒级关闭写端触发 `EOF`），同时每 `2s` 校验一次 `kill(parentPID, 0)`，双保险零空转。
3. **启动期二次扫尾**：每次 `RemoteHostManager` 初始化时检查是否存在遗留的 `<StateDir>/privacy-recovery.json`（应对整机突然断电重启后的残余系统状态，如 X11 brightness=0 或 KWin 禁用的输入设备），若存在则先执行一次幂等恢复再删除记录。
4. **多观看端引用计数**：多个远控连接共享防窥状态，只有最后一位退出或本地用户触发逃生时才卸载防窥与静音。

---

## 9. Track F：脱敏诊断 CLI、Mesh WOL、小窗盯屏与移动手势（P2）

### 9.1 只读脱敏远控诊断：`kong inspect remotehost` & `kong remote`

- **遵循 [inspect.go](../../internal/agentinspect/inspect.go) 只读脱敏规范**：
  - `kong inspect remotehost [--state-dir DIR] [--json]` 输出 `RemoteHostDoctorReport`（平台、后端类型、TCC/Portal 权限枚举、硬件编码器探测结果、HEVC/4:4:4/HDR、零拷贝状态、虚拟屏、当前隐私 Guard 健康状态、活跃会话/租约计数）。
  - **严格脱敏**：绝不输出密码、Keychain 内容、剪贴板文本、截图、按键记录、IP/Token 或 QR 登录参数。
- **高阶 `kong remote` 命令群（`internal/servercli/remote_cli.go`）**：
  - `kong [-S <host>] remote status --json`
  - `kong [-S <host>] remote port-forward [--bind 127.0.0.1:8080] --target 127.0.0.1:8080`
  - `kong [-S <host>] remote wake <node_id_or_label>`
  - **统一退出码**：`0` 成功、`1` 通用运行错误、`2` 用法/参数错误、`101` 未配对或未授权、`102` 目标节点离线、`103` 被控端不支持或缺少权限、`104` 端口映射目标被安全策略拒绝。

### 9.2 Mesh 内同局域网 Wake-on-LAN（`internal/kongd/wol_methods.go`）

- 与 UU 远程依赖手机后台保活做 WOL 辅助设备不同，Kong 节点本身可能包含多台常在线设备（如路由侧 Linux 服务器、Mac mini、NAS）。
- **实现机制**：
  1. 在局域网探测中采集非虚拟物理网卡（过滤 `IsVirtualOrNonLANInterface`）的 `MAC` 与广播子网，写入 `NodeCard` 的可选字段 `WOLTargets []WOLTarget`（仅在已配对 Mesh 节点间同步，不对外公开）；
  2. 当用户调用 `mesh.wol.wake`（或 UI 设备离线页点击「远程唤醒」）唤醒离线节点 `T` 时，主控或入口节点挑选与 `T` 同一私网子网的在线同 Mesh 节点 `H`，通过 `PeerHub` 下发单次 UDP `Magic Packet`（`6x0xFF + 16xMAC`）发往 `255.255.255.255:9` 与对应子网定向广播地址。

### 9.3 小窗悬浮盯屏与移动端防误拖触控手势

1. **小窗盯屏（结合现有 App Mode）**：在 [app_mode.go](../../internal/ui/remotedesktop/app_mode.go) 与 [stage_controls.go](../../internal/ui/remotedesktop/stage_controls.go) 增加「小窗置顶 / 盯屏」切换按钮，支持将当前观看会话（默认只读，无输入租约，降帧至 `15–30 fps` 省电）收窄为紧凑悬浮窗，方便开发者在本地编辑器写代码时盯着远端 Xcode 构建、模拟器或 GUI 测试运行。
2. **移动端防误拖触控手势（`internal/ui/remotedesktop/touch_gesture.go`）**：
   - 参考 `uu-remote-linux` 在 Portal 下的手感验证，为 iOS/iPadOS 触控模式提供默认「智能防误拖」手势状态机（保留「经典左键拖拽」切换开关）：
     - 单指按下并在 `450ms` 内位移超过 `12pt`：转换为连续平滑滚动事件（`scroll` + `precise: true` + `scroll_phase`），避免在终端或代码文件里滑动屏幕时误把文字全部选中；
     - 单指按下停顿超过 `450ms` 后再移动：进入左键拖拽框选模式；
     - 短按轻触：正常左键点击。

### 9.4 实时性能监控角标与全链路诊断 HUD（紧凑 / 展开双形态）

- **会话时长与链路标签**：在 [state.go](../../internal/ui/remotedesktop/state.go) `rdViewportTelemetryState` 与 [connect.go](../../internal/ui/remotedesktop/connect.go) 记录流连接建立时间 `streamConnectedAt`，输出 `HH:MM:SS` 会话时长；扩展 [chrome_and_picker.go](../../internal/ui/remotedesktop/chrome_and_picker.go) 链路摘要，按实际传输与路径区分 `QUIC P2P`、`QUIC Relay` 与 `WSS`。
- **紧凑模式（8 行角落浮动 HUD）**：在 [canvas_hud.go](../../internal/ui/remotedesktop/canvas_hud.go) 基于等宽数字字体（`FontFeatures("tnum")`）渲染紧凑半透明 HUD，依次展示：`HH:MM:SS`、`QUIC P2P/Relay/WSS`、`fps`、`Kbps/Mbps`、`RTT ms`、`frm. ms`（全链路帧延迟）、`% loss`（修复后残余丢包率）与 `1080P/2K/4K` 分辨率档位，并按阈值分级着琥珀/红色（`RTT >= 45ms / 100ms`、`frm. >= 60ms / 120ms`、`loss > 0.5% / 2%`、`fps < 20`）。
- **展开模式（一键切换全链路诊断面板）**：点击紧凑 HUD 切换展开为完整 `renderRDDebugHUD` 诊断面板，在既有 `DecodeMs`、Scale、Input/Lease、Decoded/Dropped/Stutters 与 40 柱 `StutterTimeline` 基础上，新增 6 段 `frm.` 分项耗时（`Cap / Enc / Pace / ½RTT / Asm / Dec+Rnd`）、原始丢包率与 FEC/NACK 恢复率及冗余比例，以及当前自适应上限（`TargetBps / TargetFPS / TargetScale`）。
- **零空闲开销与多语言约束**：保持受 `rdTelemetryFlagDebugHUD` 开关控制，HUD 关闭时 `0` 轮询、`0` `stream.ping`、`0` 背景重绘；同步补充 `locales/*.json` 文案并执行 `go tool mygo i18n check .` 与 `go tool mygo generate .`。

---

## 10. 集成顺序、验证清单与风险登记

### 10.1 合入波次与跨平台验证要求

| 波次 | 包含轨道 | Stage 1 验证（必需） | Stage 2 验证（仅在涉及原生渲染/滚动/动画/系统行为时按差异触发） |
| --- | --- | --- | --- |
| **Wave 0** | Track 0 | `go tool mygo vet .`、`go run ./script/archlint`、`./script/test.sh ./internal/kongproto ./internal/kongd` | 无需 |
| **Wave 1** | Track A, Track C, Track E | 仅跑受影响包单测（`remotertp`、`portfwd`、`kongd`、`ui/remotedesktop`）+ Swift `swift test` / Rust `cargo test` | **Track A**：`cua-pool with-lease --kind vm` 验证弱网限速下掉帧平滑度、120Hz 呈递不卡顿、4K 画面清晰度；**Track E**：验证真实桌面防窥切换与 `kill -9` 强杀后 Guard `<= 1s` 自动恢复。 |
| **Wave 2** | Track B, Track D | Windows Rust `cargo test`、`./script/test.sh ./internal/remotehost/winhost` 与 `script/build-win-vdd.ps1` 驱动构建验证；Linux Rust `cargo test` & `go test ./internal/remotehost/linuxhost` | **Track B**：Windows 实机/VM DXGI 零拷贝 4K60 压测、Windows `IddCx` 驱动签名安装与无物理屏建屏推流；**Track D**：同波次合并验收 Ubuntu X11/Xvfb 及 GNOME/KDE Wayland 实机画面、EIS 分数缩放点击、logind 锁屏与 PAM 解锁。 |
| **Wave 3** | Track F | `./script/test.sh ./internal/agentinspect ./internal/servercli ./internal/ui/remotedesktop`、`go tool mygo i18n check .`、`go tool mygo generate .` 与 HUD 渲染单测（`TestRemoteDesktopFullParityHUDAndFourStateModifiersAndPrefs` 及紧凑/展开 HUD 测试，含 `KONG_RENDER_DIR` 截图校验） | `cua-pool` 验证小窗置顶、紧凑/展开 HUD 切换及移动端触控滑动滚动手势。 |

> 说明：凡修改服务端代码（`archlint.IsServerDomainPackage` 返回 `true` 的包），按 [AGENTS.md](../../AGENTS.md) 安装到 `/Applications/Kong.app` 时须走 `./script/build-creation-bundle.sh` 正式 Developer ID 签名与 `kong update install`，由 `KongServerDomainSHA256` 比对控制按需重启。

### 10.2 风险评估与回退预案

| 风险项 | 触发场景 | 缓解与回退策略 |
| --- | --- | --- |
| **防窥状态强杀未恢复** | 主机断电或权限异常导致亮度为 `0` / KWin 物理屏禁用 | 独立 `privacy-guard`（管道 EOF 毫秒级还原）+ 启动期 `privacy-recovery.json` 二次自愈 + 本机物理逃生热键；三层防护任意一层生效即可恢复。 |
| **Windows D3D11/NVENC 驱动兼容差异** | 精简版驱动、双显卡笔记本跨 GPU、老旧 GTX 7xx/9xx | VPP/NVENC 初始化失败自动无缝回退现有 CPU `Staging -> MFT` 路径，并受 `DefaultRemoteHostCompatPolicy` 约束。 |
| **Windows `IddCx` WDK 签名与跨平台构建耦合** | macOS 交叉编译主机缺少 Windows WDK 或 WHQL 签名私钥 | Windows CI 使用 `script/build-win-vdd.ps1` 产出签名驱动包，[build-windows.sh](../../script/build-windows.sh) 仅消费预编译签名产物；缺省产物时跳过复制并继续产出桌面安装包，且 `win_virtual_display.rs` 未检测到驱动时仍上报 `SupportsVirtualDisplay=false`。 |
| **Linux Wayland 锁屏 Portal 授权过期** | KDE 锁屏冷连接未永久授权 `app_id`，弹窗被遮挡 | `RestoreToken` 持久保存；未授权时自动回退黑帧+提示并走 logind/PAM 自动解锁后再建会话，不阻塞终端与端口映射。 |
| **macOS 4K144 码率冲击中继路径** | 打开 4K 后客户端经 Relay 连接导致拥塞 | `RemoteHostRTPSender` 检测 `isRelay` 时强制锁定初始 `2.5 Mbps` / 上限 `12 Mbps`，并在 Track A 接通 `TargetScale`（自动降到 `0.75/0.55`）与 `90%` 恢复上限。 |
| **TCP 端口映射误用内网横向访问** | 恶意构造目标端口访问本机控制面或云元数据 | 服务端强制复用 `isOwnListeningPort` 禁止自身控制端口，强制屏蔽 `169.254.0.0/16` 与 `fe80::/10`，且默认仅开放 `127.0.0.1`（仅 `PortForwardAllowLAN=true` 才开放远端局域网）。 |
