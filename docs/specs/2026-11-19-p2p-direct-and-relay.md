# L3 架构规格文档：零第三方账号跨网直连（Layer 2 P2P 打洞与可选自建中继）

- **状态**：已确认（按 Group 1 → Group 6 依次实施并验证）
- **复杂度**：`L3 架构级`
- **日期**：2026-11-19
- **关联规格**：[2026-11-18-multi-network-pairing-and-icloud-mesh.md](2026-11-18-multi-network-pairing-and-icloud-mesh.md) · [kong-remote-protocol.md](kong-remote-protocol.md)

---

## 1. 背景与设计目标

在第一层多网配对与 iCloud 自动组网基础上，同 Apple ID 设备在同局域网内已可自动直连，但跨网段（例如家庭 Wi-Fi 连公司 Mac，或手机 5G 连家里 Mac）目前仍依赖开启 Tailscale。

本规格定义第二层 **零第三方账号跨网直连与可选自建中继** 的完整最终架构：

1. **零账号跨网直连（P2P）**：
   - 自动发现本机公网 IPv6 与路由器 UPnP IGD / NAT-PMP 映射端口，支持零信令直连（`quic://<ip>:<port>`）。
   - 借助国内外免费公开 STUN 服务器识别 NAT 类型与公网映射端口，复用现有 Apple iCloud `NSUbiquitousKeyValueStore` 作为同 Apple ID 私有信令通道，触发双端 UDP/QUIC 同时打洞（`p2p://<host_id>`）。
   - 控制信令 WebSocket、终端流与文件 HTTP 请求全部复用同一条 QUIC 连接，单台远程设备只需打洞一次。
2. **可选自建加密中继（`kong relay serve` 与标准 TURN）**：
   - 当双端均处于严格对称型 NAT（如 4G/5G 热点与严格企业防火墙）或网络屏蔽 UDP 时，自动回退至用户可选的自建中继：
     - **一条命令部署**：在任意有公网 IP 的 VPS 上执行 `kong relay serve` 启动基于 HTTPS/WebSocket 的透明加密字节中继（默认支持 443/8443 端口，可穿透禁 UDP 防火墙）。
     - **兼容标准 TURN**：同时支持已有 RFC 5766 `turn://` / `turns://` 服务器地址，通过 `net.PacketConn` 直接承载 QUIC 流量。
   - **端到端加密，零信任中继**：中继服务器只转发已由端到端 TLS 1.3（SPKI 指纹锁定）加密的密文流，中继节点无法解密或篡改任何会话内容。
   - **iCloud 自动共享中继地址**：在任意一台 Apple 设备填入中继地址后，经 iCloud 自动同步到同一 Apple ID 下的其余 Mac / iPhone / iPad。
3. **低功耗与限次重试约束**：
   - 空闲且未配置中继时，后台零 STUN 轮询、零中继心跳、零外部进程。
   - 连接失败严格沿用自动重试最多 3 次后停止的策略，并明确报告双端对称 NAT 原因，直到用户在设置中手动点击「重试」。

---

## 2. 正交意图分组（Intention Groups）

### Group 1：`[P2P 基础传输]` UDP 套接字复用、STUN/NAT 探测、IPv6 与 UPnP/NAT-PMP

- **范围**
  - 引入纯 Go 依赖 `github.com/quic-go/quic-go`（支持 macOS、Linux、iOS）。
  - 新增 `internal/kongd/p2p` 包：
    - `demux.go`：RFC 7983 首字节分流 `demuxPacketConn`，在单一 `*net.UDPConn` 上同时复用 STUN（首字节 `0x00..0x03` 且含魔数 `0x2112A442`）、鉴权打洞包（`KPG1`，首字节 `0x1b` + `"KPG1"` + `kind` + 16 字节 `sessionID` + 24 字节 HMAC-SHA256）与 QUIC 流量（`>= 0x40`）。
    - `stun.go`：纯 Go RFC 5389 STUN 客户端，并行请求多个国内外公开 STUN 服务器（默认 `stun.miwifi.com:3478`、`stun.qq.com:3478`、`stun.cloudflare.com:3478`、`stun.l.google.com:19302`，测试中可注入本地 STUN 服务器），比较 `XOR-MAPPED-ADDRESS` 判断 NAT 类型（`public` / `cone` / `symmetric` / `unknown`）。
    - `portmap.go`：纯 Go 路由器 NAT-PMP（RFC 6886）与 UPnP IGD（SSDP + SOAP `AddPortMapping` / `DeletePortMapping`），单次探测限时 1.5 秒；仅当映射成功时才按租期按需续约，退出时释放映射。
    - `ipv6.go`：枚举全局单播 IPv6 地址（`2000::/3`，排除 link-local、回环、Tailscale ULA `fd7a:115c:a1e0::/48` 及虚拟网桥接口）。
    - `punch.go`：鉴权打洞协调器，支持向对端候选地址发送 `KPG1` 探测与确认回包；支持单边 Easy-Symmetric NAT 的小步长端口预测并发打洞；命中首包或超时即立即停止发包。
- **不变量**
  - STUN 探测、打洞包与 QUIC 共享同一个操作系统 UDP 套接字，确保 NAT 映射端口完全一致。
  - 未通过 HMAC 校验的 `KPG1` 报文静默丢弃，绝不回包（防 UDP 反射放大）。
  - 空闲时零周期性 STUN 轮询、零外部命令调用；`.test` 测试二进制默认不监听 `0.0.0.0`。
  - 确定性单元测试覆盖 `demuxPacketConn` 分流、本地双 STUN 服务器的 Cone vs Symmetric 分类、以及虚拟双 NAT 下的 Cone↔Cone 打洞与非法 HMAC 拒绝。

### Group 2：`[QUIC 服务端与客户端]` `quic://` 直连、`p2p://` 会话复用与本地 RPC

- **范围**
  - 扩展 `ServerSettings` 与 `NetworkStatus`（`internal/kongd/management_types.go`、`management.go`）：
    - `ServerSettings` 新增 `P2PEnabled`（默认 `true`）、`RelayURL`（可选，支持 `kong-relay://`、`https://`、`turn://`、`turns://`）、`STUNServers`（可选覆盖列表）。
    - `NetworkStatus` 新增 `P2PEnabled`、`P2PPort`、`NATType`、`PublicAddresses`（静态可达 `quic://` 地址：公网 IPv6 / UPnP 映射地址）、`P2PAddresses`（`p2p://<host_id>`）、`RelayState`（`disabled` / `connecting` / `connected` / `error`）、`RelayError`。
  - 新增 `internal/kongd/p2p_listener.go` 并接入 `internal/kongd/server.go`：
    - 随 `kongd` 启动与 `DirectPort` 配套的 UDP + QUIC 监听（复用现有 `mesh-tls.{crt,key}`，TLS 1.3，ALPN `kong-p2p/1`，`KeepAlivePeriod: 15s`，`MaxIdleTimeout: 60s`）。
    - 将每个 QUIC 连接上接受的双向 `*quic.Stream` 适配为 `net.Conn`，送入 `http.Server{Handler: s.remoteServeHandler(s.authorizeP2PRequest)}`。
    - `authorizeP2PRequest` 返回匿名 `p2p` 来源，由现有 `remoteServeHandler` 强制校验配对 Bearer token；公网 `p2p` 与 `relay` 通道禁止兑换 6 位短码（6 位短码仅限局域网），并启用 QUIC 握手速率限制（突增时触发 RFC 9000 Retry）与最大并发连接上限。
  - 扩展 `internal/kongd/client.go`：
    - 支持 `quic://<host>:<port>` 与 `p2p://<host_id>`（后者通过 `ClientOptions.P2PDial` 注入信令与打洞/中继连接器），首次连接建立一条 `*quic.Conn` 并缓存在 `Client` 上，后续控制 WebSocket、终端 WebSocket 与 `Client.HTTPClient` 直接调用 `OpenStreamSync` 复用，关闭 `Client` 时统一释放。
  - 新增本地管理 RPC（`internal/kongd/p2p_methods.go`、`client_p2p.go`）：
    - `p2p.probe`（按需刷新 NAT 与公网候选地址）
    - `p2p.accept_offer`（供桌面端 iCloud 信令桥接唤醒本机 `kongd`：校验 HMAC、采集本机候选地址、异步向发起方打洞并返回应答载荷）
- **不变量**
  - `quic://` 与 `p2p://` 100% 强制执行 SPKI 指纹校验与 Bearer token 鉴权，伪造证书 100% 拒绝。
  - 单台设备的多路控制与终端流复用同一条已连通的 QUIC 连接，无需重复打洞。
  - 现有 LAN / Tailscale / SSH 通道行为保持 100% 不变。

### Group 3：`[可选自建中继]` `kong relay serve` 透明加密中继与标准 TURN 客户端

- **范围**
  - 新增 `internal/kongd/relay` 包：
    - **Kong 自建中继服务端与客户端**（`kong_relay.go`）：
      - 服务端监听单个 HTTPS/TLS 端口（支持自定义证书或自动生成持久化自签证书并打印 `tls_fingerprint`；也支持放在 Caddy/Nginx TLS 反代后的 `--insecure-http` 模式）。
      - 暴露两个 WebSocket 端点：`/relay/host?host_id=...`（服务端长连注册，携带中继共享 token）与 `/relay/dial?host_id=...`（客户端发起中继连接，携带中继共享 token）。
      - 中继匹配同一 `host_id` 的挂起连接后，通过 WebSocket 二进制帧做全双工透明字节桥接（`net.Conn`），客户端直接在该 `net.Conn` 之上与服务端完成端到端 TLS 1.3（锁定 `host.TLSFingerprint`）握手，再跑 Kong 控制/终端协议。
      - 暴露简洁分享 URL：`kong-relay://<token>@<host>:<port>?fp=sha256:...`（或 `kong-relay://<token>@<host>:443`）。
    - **标准 RFC 5766 TURN UDP 客户端**（`turn_client.go`）：
      - 解析 `turn://user:pass@host:port`，完成 Allocate（含 401 Nonce/Realm MD5 鉴权）、Refresh、CreatePermission、Send/Data Indication，封装为 `net.PacketConn` 直接给 `quic.Transport` 建连使用。
  - 在 `internal/servercli/cli.go` 与 `cmd/kong/main.go` 注册 `kong relay serve` 子命令，支持 `--listen`、`--token`、`--cert`、`--key`、`--state-dir`、`--insecure-http`，首次启动自动生成随机 token 并直接打印可直接粘贴到 Kong 设置的中继地址。
  - 在 `internal/kongd/server.go` 接入中继注册客户端：仅当 `ServerSettings.RelayURL` 非空时启动单个轻量注册会话（指数退避，状态写入 `NetworkStatus.RelayState`）；清空 `RelayURL` 后立即断开，恢复零后台连接。
- **不变量**
  - 端到端加密：中继节点只转发密文，无法获取会话内容，也无法伪造目标主机的 `tls_fingerprint`。
  - 未配置 `RelayURL` 时零网络请求、零 goroutine 驻留。
  - 集成测试覆盖 `kong relay serve` 端到端完整 Kong RPC 通信、错误中继 token 拒绝、错误主机 `tls_fingerprint` 拒绝，以及本地模拟 TURN 服务器的数据中继。

### Group 4：`[iCloud 信令与跨端同步]` `internal/applecloud` 原生扩展与 `applecloud_sync.go` 桥接

- **范围**
  - 扩展 `internal/applecloud`（`applecloud.go`、`swift/Sources/Applecloud/Applecloud.swift`，重新生成 `applecloud_native.go` 并通过 `go tool mygo native check internal/applecloud`）：
    - `PublishP2PSignal(ctx, key, payloadJSON string) error`：向私有 `NSUbiquitousKeyValueStore` 写入限时打洞信令（键前缀 `kong.p2p.sig.`）并立即同步。
    - `FetchP2PSignals(ctx, prefix string) ([]P2PSignal, error)`：读取匹配前缀的未过期信令，并自动清理超过 60 秒的陈旧信令键。
    - `SaveSharedRelayURL(ctx, relayURL string) error` / `LoadSharedRelayURL(ctx) (string, error)`：所有密钥（各主机配对 token、共享 Tailscale Auth Key、共享自建中继/TURN 地址）**仅通过端到端加密的 iCloud 数据保护钥匙串同步**，绝不写入 `NSUbiquitousKeyValueStore`；KVS 仅存非敏感主机坐标与限时 60 秒的打洞信令。
  - 扩展 `applecloud_sync.go`：
    - 发布本机 `CloudHostCard` 时，除 LAN / Tailscale 地址外，将静态公网 `quic://`（IPv6 / UPnP）与 `p2p://<host_id>` 一并写入候选地址列表。
    - 收到 `NSUbiquitousKeyValueStore.didChangeExternallyNotification` 时，拉取发给本机 `HostID` 的新打洞请求（`kong.p2p.sig.req.<selfHostID>.<sessionID>`），调用本地 `kongd` 的 `p2p.accept_offer` 发起并发打洞，并将应答写回 `kong.p2p.sig.ans.<sessionID>`。
    - 客户端发起 `p2p://<targetHostID>` 连接时，通过 `dialP2PWithICloud` 在本地临时 UDP 套接字采集候选地址 → 发布 `req` → 等待 `ans` → 与对端同时发送 `KPG1` 打洞包 → 建起 QUIC 连接；若双端均为 `symmetric` 或打洞超时且已配置中继，自动切入加密中继（`kong-relay://` 或 `turn://`）。
    - 自动同步拉取同 Apple ID 共享的中继地址到本机配置。
- **不变量**
  - 继续复用已有 `SD58V5WA54.app.kong` 描述文件，无需额外部署 CloudKit 生产表结构；无描述文件时安全降级不崩溃。
  - 信令键带严格 60 秒自动过期清理，不会撑爆 KVS 配额。
  - 单元测试使用假 iCloud 后端完成双节点完整「发请求 → 应答 → 并发打洞 → QUIC 建连」以及「双端对称 NAT → 自动中继回退」端到端验证。

### Group 5：`[多路建连与限次重试]` `server_hub.go` Happy Eyeballs 优先级与清晰诊断

- **范围**
  - 更新 `server_hub.go` 的路线分类、排序与拨号器：
    - 优先级顺序：**LAN (`https://192.168...`) → 静态直连 QUIC (`quic://`) → Tailscale (`https://100...` / `*.ts.net`) → P2P 打洞 (`p2p://`) → SSH (`ssh://`)**。
    - `p2p://` 路由超时设为 12 秒（覆盖 iCloud 信令往返 + UDP 打洞 + 可选中继回退），且与前置路由按阶梯并发（本地局域网秒连时立即取消 P2P 信令，不浪费流量）。
    - 准确标记当前活跃传输类型：`lan`、`p2p`（含 `quic://` 与 UDP 打洞直连）、`relay`（经 `kong-relay` / TURN 转发）、`tailscale`、`ssh`。
    - 当 P2P 因双端对称 NAT 失败且未配置中继时，记录清晰可行动的错误文案；严格遵守「最多自动重试 3 次后停止，直到用户手动点击重试」。
    - 当活跃连接处于 `p2p` / `relay` / `tailscale` 且系统网络变化切回局域网时，后台探测并在 LAN 恢复后平滑切回局域网。
- **不变量**
  - 同局域网可达时，P2P 信令在 LAN 建连后立即取消，零多余 iCloud 写入。
  - 双端对称 NAT 且无中继时，最多 4 次尝试（首次 + 3 次退避重试）后停止，不进入无限重试。

### Group 6：`[统一界面与文案]` 「设备与网络」P2P / 中继设置、状态标识与双阶段验证

- **范围**
  - 更新 `devices_settings.go` 与 `devices_remote_ui.go`：
    - **本机服务卡片**：新增「跨网直连 (P2P)」开关与当前 NAT 状态说明（公网直连 / 可打洞 / 对称型 NAT / 已连接自建中继），提供按需「检测网络」按钮。
    - **我的设备卡片**：展示 `P2P 直连` / `中继` 传输标签与实时延迟；展开路线列表清晰显示各候选路线（LAN / QUIC / P2P / Tailscale）与错误原因。
    - **高级网络与 SSH 折叠区**：新增「自建中继 / TURN（可选）」输入框与保存按钮，以及一键复制 `kong relay serve` 命令按钮；保存后通过 iCloud 同步给同账号其他设备。
  - 更新 `locales/en.json`、`locales/zh-Hans.json` 并重新生成 `locales/catalog_gen.go`，执行 `scan_jargon.py` 检查自然表达。
  - 补充无头 UI 测试与中英文 PNG 截图（覆盖 P2P 直连、中继连接、双端对称 NAT 停止重试、自建中继配置与 `Animation Style: Off`）。
- **不变量**
  - `go tool mygo i18n check .`、`go tool mygo generate .`、`go tool mygo native check internal/applecloud`、`go tool mygo vet .`、全部相关单测与无头截图全部通过。
  - Stage 2 `cua-pool` VM 实机验证与 Stage 3 正式 Developer ID 签名安装至 `/Applications/Kong.app` 全部通过。

---

## 3. 影响范围与兼容边界

- **共享模块与新增依赖**：
  - 新增纯 Go 依赖 `github.com/quic-go/quic-go`。
  - 修改原生 Swift 模块 `internal/applecloud`（受保护原生路径）。
  - 扩展 `ServerSettings`、`NetworkStatus`、`ClientOptions`、`servercli` 与 `server_hub.go`。
- **兼容策略**：
  - 所有新增 JSON 字段均带 `omitempty` 与合理默认值（`P2PEnabled` 默认开启，`RelayURL` 默认为空），兼容已有配置文件与老版本客户端。

---

## 4. 非目标（Non-Goals）

- 不自建也不依赖由 Kong 官方托管的公共信令或中继服务器。
- 不为非 iCloud 跨账号 / Linux 设备额外开发独立信令服务器（非 iCloud 设备可通过静态公网 `quic://` 或自建 `kong relay` 连通）。
- 空闲且未配置中继时，后台零 STUN 轮询、零心跳流量。
- 代码改动严格限定在上述 6 个意图分组内，不夹带无关重构或格式调整。

---

## 5. 执行与验收约定

1. 严格按 Group 1 → Group 6 顺序实施，每完成一组即运行该组定向测试验证不变量，再进入下一组。
2. 凡改动文档与 `locales/` 文案，均执行 `scan_jargon.py` 校验，确保表述直接自然。
3. 全部 6 组完成后，依次完成：
   - **Stage 1**：本地无头检查（`i18n check`、`generate`、`native check`、`vet`、定向与相关包单测、`ui.Tester` 中英文截图核对）。
   - **Stage 2**：`cua-pool` 隔离 VM 实机 GUI 验证（P2P 开关、NAT 探测、自建中继配置与端到端联通、双端对称 NAT 限次重试、路线展开、`Animation Style: Off` 与进程清理）。
   - **Stage 3**：使用 Developer ID 与 iCloud 描述文件通过 `./script/build-creation-bundle.sh` 构建并经 `kong update install` 安装至 `/Applications/Kong.app`。
