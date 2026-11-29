# Claude CLI 回放录制工具（`record-claude-replay`）

## 用途与测试隔离规则

`script/record-claude-replay` 是一个**手动运行**的 CLI 录像工具。它会在隔离工作目录中启动本机真实的 `claude` CLI（启用双向 `stream-json`），按顺序发送指定的 Prompt，并将交互过程脱敏后保存为 `claude_transcript.ndjson`，供离线回归测试使用。

- **自动化测试严格离线**：`go test` 与 `./script/test.sh` 永远只读取 `third_party/claude-sdk-go/claude/testdata/replay/` 下的 `.ndjson` 语料做离线回放，绝对不启动真实 `claude` 进程。
- **仅在需要抓取或刷新真实协议流量时**，才手动运行 `go run ./script/record-claude-replay`。

## 命令行参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-scenario` | `simple` | 场景名；写入 `transcript_start.scenario`，也决定路径脱敏目录 `/tmp/claude-replay-<scenario>`。内置预设：`simple`、`multi_turn`、`claude_auto_mode`、`tool_call_read_only`。 |
| `-prompt` | 由 `-scenario` 预设决定 | 要发送的 Prompt，**可重复传入多个**实现多轮顺序对话；传入时会覆盖预设 Prompt。 |
| `-model` | `claude-sonnet-4-6` | 传给 `claude --model` 的模型名。 |
| `-permission-mode` | `bypassPermissions` | 权限模式，可选 `bypassPermissions`、`auto`、`acceptEdits`、`plan`、`default`。 |
| `-cwd` | 新建临时目录 | 工作目录。不传时自动创建临时目录并在退出后清理；需要前置种子文件或 `.claude/settings.json` 时手动指定目录。 |
| `-claude` | 从 `PATH` 查找 `claude` | 手动指定 `claude` 可执行文件路径。 |
| `-out` | 标准输出（stdout） | 输出 `claude_transcript.ndjson` 的目标路径，父目录不存在时会自动创建。 |
| `-timeout` | `3m` | 整次录制的总超时时间。 |

## 新增一个事件抓取的 4 步流程

### 第 1 步：构造强约束 Prompt（及可选前置环境）并录制

为了让模型稳定触发目标事件而不做多余动作，Prompt 需要明确写出**目标工具/命令名、禁止无关操作、以及固定的结束回复语**。

1. **单轮触发特定工具事件**：
   ```sh
   go run ./script/record-claude-replay \
     -scenario claude_todo_event \
     -model claude-sonnet-4-6 \
     -permission-mode bypassPermissions \
     -prompt "Use the TodoWrite tool once to create one pending item titled 'verify replay', then reply with exactly: todo done. Do not read files or run shell commands." \
     -out third_party/claude-sdk-go/claude/testdata/replay/claude_todo_event/claude_transcript.ndjson
   ```

2. **多轮触发斜杠命令或连续上下文事件**（重复 `-prompt`，工具会在上一轮收到 `result` 后发送下一条）：
   ```sh
   go run ./script/record-claude-replay \
     -scenario claude_my_compact \
     -prompt "Reply with exactly: first turn ready" \
     -prompt "/compact" \
     -out third_party/claude-sdk-go/claude/testdata/replay/claude_my_compact/claude_transcript.ndjson
   ```

3. **触发权限询问（`can_use_tool`）或依赖 `.claude/settings.json` 的场景**：
   ```sh
   mkdir -p /tmp/my-seed/.claude
   echo '{"disableAutoMode":"disable"}' > /tmp/my-seed/.claude/settings.json

   go run ./script/record-claude-replay \
     -scenario claude_my_perm_event \
     -cwd /tmp/my-seed \
     -permission-mode default \
     -prompt "Create hello.txt containing 'hi' using the Write tool. Do not run shell commands." \
     -out third_party/claude-sdk-go/claude/testdata/replay/claude_my_perm_event/claude_transcript.ndjson
   ```

### 第 2 步：检查录制帧与路径脱敏

确认目标原始帧已经被录下，且本机临时路径已替换为规范路径 `/tmp/claude-replay-<scenario>`：

```sh
grep 'TodoWrite' third_party/claude-sdk-go/claude/testdata/replay/claude_todo_event/claude_transcript.ndjson
grep '/tmp/claude-replay-' third_party/claude-sdk-go/claude/testdata/replay/claude_todo_event/claude_transcript.ndjson
```

如果录制目录中带有个人敏感信息或非预期噪音，请先清理后再提交。

### 第 3 步：补齐协议解析与回放断言

1. 在 `third_party/claude-sdk-go/protocol/` 中补齐新帧或子类型的强类型解码，并在 `third_party/claude-sdk-go/claude/replay_fixtures_test.go`（`TestClaudeSDKReplayAllFixtures`，自动扫描 `third_party/claude-sdk-go/claude/testdata/replay/*/claude_transcript.ndjson`）中验证解码无未知帧。
2. 在 `internal/agentsvc/claude/` 中映射对应强类型事件或控制请求，并在 `internal/agentsvc/claude/replay_fixtures_test.go`（`TestClaudeReplayAllFixtures`）的 `assertScenarioSpecificInvariants` 中新增 `case "<scenario>":`，断言转换后的 `SessionEvent` / `StepEvent` / 审批记录符合预期。

### 第 4 步：离线回放验证

```sh
(cd third_party/claude-sdk-go && GOWORK=off go test -v -run '^TestClaudeSDKReplayAllFixtures/claude_todo_event$' ./claude)
env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR CI=true \
  go test -v -run '^TestClaudeReplayAllFixtures/claude_todo_event$' ./internal/agentsvc/claude
```

## 当前能力边界

`script/record-claude-replay` 当前覆盖**单进程、按轮次顺序发送 Prompt、且对所有 `can_use_tool` 自动回复 `allow`** 的录制流程。

以下依赖特定时序或跨进程控制的场景目前未提供命令行开关：
- 流式输出半途插话（`steer`）
- 执行中发送 `interrupt` 控制帧
- 对 `can_use_tool` 回复 `deny`
- 首轮 `result` 后继续挂起等待后台子任务/定时唤醒（background wake）
- 跨进程 `--resume` 或 `--fork-session`、`--settings` 参数组合及挂载测试 MCP Server

需要覆盖以上场景时，可先扩展 `script/record-claude-replay/main.go` 的参数与控制帧逻辑，或按 `replayTranscriptEntry` 结构手工整理/拼接录制条目。
