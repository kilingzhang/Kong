# MCP Apps (Port from T3 Code)

- **Status**: Active for Codex sessions on desktop and mobile gateway clients. A completed `mcpToolCall` that carries a `ui://` document renders as an interactive card, can call its own server while the session runs, and can leave model context for later turns. Claude and ACP providers are not wired yet.
- **Domain**: Rendering interactive [MCP Apps](https://github.com/modelcontextprotocol/ext-apps) inline under their tool calls, with a host bridge for app-driven tool calls, resource reads, model context, links, and downloads
- **Reference**: `pingdotgg/t3code` at `2fe9f93296` (2026-12-05), local checkout `~/t3code`

## 1. Codex initialize alignment

Kong's Codex `initialize` capabilities match T3 Code, including the MCP Apps extension:

| Capability | T3 Code (`apps/server/src/orchestration-v2/Adapters/CodexAdapterV2.ts:359`) | Kong |
| --- | --- | --- |
| `experimentalApi` | `true` | `true` |
| `optOutNotificationMethods` | `["turn/diff/updated"]` | `["turn/diff/updated"]` |
| `extensions` | `{"io.modelcontextprotocol/ui": {"mimeTypes": ["text/html;profile=mcp-app"]}}` | same |

`internal/agentsvc/codex/protocol_profile.go` builds this object; `protocol_version_test.go` asserts the extension is the only declared one.

## 2. What T3 Code implements

### 2.1 Shared protocol module (`packages/shared/src/mcpApp.ts`)

- Constants: protocol version `2026-01-26`, MIME type `text/html;profile=mcp-app`, extension id `io.modelcontextprotocol/ui`, resource scheme `ui://`.
- Limits: HTML document at most 5 MiB; frame height clamped to 80..2000 DIP with a 320 default; CSP domain lists at most 32 entries of 256 characters each, accepting only scheme-qualified origins with optional `*.` subdomain wildcards.
- `readMcpAppReference` validates `{attachmentId, server, tool, resourceUri, csp, permissions, prefersBorder}`; `mcpAppToolResourceUri` reads `_meta.ui.resourceUri` with the deprecated flat `ui/resourceUri` fallback; `mcpAppToolCallableByApp` enforces `_meta.ui.visibility` containing `"app"`.
- `mcpAppContentSecurityPolicy` builds a default-deny CSP (`default-src 'none'`, inline script and style only from declared resource domains, `connect-src` only from declared connect domains, `frame-src blob:` plus declared frame domains, `base-uri 'none'`, `form-action 'none'`).
- HTML injection helpers: `injectMcpAppCsp` (meta tag after the doctype), `injectMcpAppThemeBootstrap` (color scheme before `ui/initialize` plus `ui/notifications/host-context-changed`), `injectMcpAppCookieBootstrap` (opaque origins throw on cookie reads), and `injectMcpAppDocumentBootstrap` (a `MessageChannel` bound to the live document so a replaced document cannot keep the host bridge).

### 2.2 Server (`apps/server/src/mcpApps/`)

- `McpAppSnapshot.ts`: when a tool result carries a `ui://` resource with the MCP App MIME type, it decodes `text` or base64 `blob`, enforces the size cap, injects the CSP, writes the document as a `.html` attachment, and returns an `McpAppReference` carrying CSP, permissions, and border preference.
- `McpAppRequests.ts`: host-side JSON-RPC surface with `toolInfo`, `callTool`, `readResource`, and `updateModelContext`. It resolves the app from the turn item, requires the provider session to be running (`session-stopped`), enforces `_meta.ui.visibility` and `readOnlyHint` server-side, and only accepts model context from the app's own thread or its fork descendants (16 KiB cap in `McpAppModelContext.ts`).
- Codex adapter: `listTools`, `callTool`, and `readResource` map to Codex app-server requests `mcpServerStatus/list`, `mcpServer/tool/call`, and `mcpServer/resource/read`.
- Model context is attached to the next provider turn or steer rather than injected as a separate item.

### 2.3 Client runtime

- `packages/client-runtime/src/mcpApps/host.ts`: the JSON-RPC host bridge. Requests from the app: `ui/initialize`, `tools/call`, `resources/read`, `ui/open-link`, `ui/message`, `ui/request-display-mode`, `ui/update-model-context`, `ui/download-file`. Notifications from the host: `ui/notifications/tool-input`, `tool-result`, `initialized`, `size-changed`, `request-teardown`, `host-context-changed`, and `ui/resource-teardown` on teardown.
- `McpAppFrame.tsx` renders a sandboxed `iframe` (`sandbox="allow-scripts allow-forms"`, no `allow-same-origin`). It asks before an app runs a non-read-only tool, checks `toolInfo.callable` before `callTool`, opens links only after a user gesture, and shows “The {server} app was closed” with a “Show app” action after teardown. Fullscreen uses a popover.
- Apps stay viewable after a turn ends, but interaction requires the agent session to be running.

## 3. Kong implementation

### 3.1 Protocol and storage (`internal/agentsvc/mcpapp`)

- `protocol.go` ports the T3 constants and validators: `MaxHTMLBytes` 5 MiB, `DefaultHeight` 320 with an 80..2000 clamp, `ValidResourceURI`, `ToolCallableByApp`, `ReadDocument`, and the CSP/permission parsers.
- `document.go` ports the four injections: `InjectCSP`, `InjectCookieBootstrap`, `InjectThemeBootstrap`, and `InjectDocumentBootstrap`. `DocumentHTML(html, csp, proof)` applies all four in order; the shell embeds the result as an escaped `srcdoc`.
- `snapshot.go` stores each card under `<state dir>/mcpapps/<session hash>/<item>.html` plus a `.json` sibling with server, tool, resource URI, display mode, environment, CSP, permissions, border preference, tool input/result, and the read-only hint. `WriteSnapshot` refuses documents over the cap or invalid UTF-8. `ReadSnapshot` returns false when nothing is stored.
- Snapshots are removed with the session in `Service.DeleteSession` (`internal/agentsvc/thread_ops.go`), which also clears model context.

### 3.2 Provider layer (`internal/agentsvc/codex`)

- `item_convert.go` converts `McpToolCallThreadItem` into `TurnItem{Kind: "mcp_tool", McpApp: {Server, Tool, ResourceURI, PreferredDisplayMode}}` using `mcpAppUi.resourceUri`, the flat `mcpAppResourceUri` fallback, and `appContext`/`environmentId`.
- `mcp_app_host.go` implements `agentsvc.McpAppHost`:
  - `McpAppDocument` answers from the stored snapshot first, so a card still opens after its session stops; otherwise it reads the resource once and stores it. A resource read is bounded at 4 seconds.
  - `McpAppCallTool` resolves the stored snapshot, requires the tool to belong to the card's own server, requires `_meta.ui.visibility` to include `"app"`, then calls `mcpServer/tool/call` with the item's environment.
  - `McpAppReadResource` and `McpAppToolInfo` use the same snapshot and server confinement.
- On `item/completed`, `events.go` calls `captureMcpAppSnapshot`. It stores only completed results without errors, and marks `TurnItem.McpApp.Snapshot` so the client knows a stored document is available. Diagnostics record `mcp_app.capture_failed` and `mcp_app.capture_write_failed` without content.

### 3.3 Service and RPC layer

- `internal/agentsvc/mcp_app_model_context.go` holds the `McpAppHost` interface, model-context storage, and the wire document conversion.
- Model context is per session and item. `SetMcpAppModelContext` accepts at most 16 KiB of text, empty text clears the card's note, and notes are rendered as hidden `<mcp_app_context item_id server tool>` blocks in the next user turn (`scheduler_driver_helpers.go`) or steer (`scheduler_turn_settle.go`). A fresh context and session deletion clear them.
- Gateway methods (`internal/kongproto/methods_table.go`, `internal/kongd/mcp_app_methods.go`):
  - `agent.mcp_app.document` serves a stored snapshot without a live session; otherwise it needs the running provider host.
  - `agent.mcp_app.call_tool`, `agent.mcp_app.read_resource`, and `agent.mcp_app.tool_info` require a running session and return 409 with `ErrMcpAppSessionStopped` otherwise.
  - `agent.model_context.set` stores or clears a card's note; oversized text is 400, a missing session 404.
- The document response includes the raw HTML, CSP, permissions, display mode, tool input and result, and the read-only hint. Content never leaves the device; the client builds the frame locally.

### 3.4 Desktop card and bridge

- `internal/genui` gained `BuildMcpAppShell`: a shell page with `data-kong-mcp-app`, one sandboxed iframe (`sandbox="allow-scripts allow-forms"`), the app document in `data-srcdoc`, and `mcp-shell.js`. The shell script performs the MCP Apps document handshake over a `MessageChannel`, relays frames over same-origin `fetch("mcp")`, reports height changes, and gates `open-link` and `message` on `document.activeElement === frame` plus `navigator.userActivation?.isActive`.
- `internal/genui/registry.go` accepts `Handlers.MCP`: a card's `mcp` path decodes JSON-RPC frames (320 KiB body cap) and returns the host's frames.
- `internal/ui/chat/mcpapp` is the Go port of `host.ts`: `initialize`, `ping`, `tools/call`, `resources/read`, `ui/open-link`, `ui/message`, `ui/request-display-mode`, `ui/update-model-context`, and `ui/download-file`. Malformed params are `-32602`; refusals are `-32000` with a readable message. `callTool` checks `ToolInfo.Callable`, runs read-only tools directly, and confirms other tools through a dialog that shows the server, tool title, and compacted arguments.
- `internal/ui/chat/mcp_app_card_ui.go` renders the card:
  - Detection: completed `mcp_tool` items with a server and a valid `ui://` URI render as a card instead of a tool row, both in an expanded trace and under the collapsed work row.
  - Loading: `agent.mcp_app.document` runs off the UI thread; the card shows a placeholder until the document arrives and a failure notice when it does not.
  - Frame: the document is prepared with a random proof token, the declared CSP and permissions, and hosted in a `mygo.WebView` (`Untrusted` page) sized to the reported height, default 320.
  - Tool calls go through the gateway with the session, item, server, and environment, so the server re-checks visibility even when the app asks directly.
  - `ui/open-link` opens `https` links in the default browser. `ui/message` sends a follow-up turn through the normal agent path.
  - Host context reports `Platform: "mobile"` on phone clients and `"desktop"` on desktop clients.
  - Non-read-only `tools/call` confirmations offer `Cancel`, `Allow`, and `Always in session` (`agentMcpAppAllowSession`), caching session-scoped tool approvals per `(session, server, tool)`.
  - Downloads use `Dialog.Save` / directory open on desktop and `Dialog.SaveCopy` via the system export sheet on mobile; existing files on desktop are never overwritten (`name 2.ext`).
  - An app asking for `fullscreen` opens in the full screen viewer that generative UI cards use ([generative-ui.md](generative-ui.md) §2): its live page moves out of the conversation, which keeps a placeholder of the card's height, and fills the window below a bar with the app's title and a close button. Closing the viewer, `Esc`, or the app asking for `inline` returns the page to the conversation; closing by the user notifies the app via `ui/notifications/host-context-changed` (`inline`, `exitMcpAppFullscreen`).
  - Teardown leaves fullscreen first and then shows “The {server} app was closed” with “Show app”.
  - Appearance follows Kong's light or dark theme, not the system appearance the web view reports: the shell sets `color-scheme` on its document and iframe, `hostContext.theme` comes from the card's Kong theme (which wins over the frame's own system report), and a theme switch reloads the app under the new scheme. A torn-down app stays closed until “Show app”.
- The card survives a stopped session with its stored snapshot, but tool calls, resource reads, tool info, and link/message actions that need the provider report that the session is not running.

## 4. Limits and known gaps

- **Providers**: only Codex implements `McpAppHost`. Claude and ACP sessions show the MCP tool call as a normal row. The provider package runs on the host/daemon and reaches mobile clients over gateway RPCs.
- **Sign-in**: MCP servers that need OAuth can run only when the Codex app-server already has a usable session; the T3 `McpSignIn` flow is not ported.
- **Resources**: `resources/read` from an app is proxied only for the app's own server; other servers are refused.
- **Snapshot timing**: the document is captured when the tool item completes. A turn that is interrupted before the item completes has no stored card.

## 5. Verification

- `go test ./internal/agentsvc/mcpapp/` covers the protocol constants, CSP builder, injections, document decoding, snapshot write/read, and size limits.
- `go test ./internal/agentsvc/codex/` covers item conversion, the initialize extension, snapshot capture, and the host checks (server confinement, callable visibility, stopped sessions).
- `go test ./internal/agentsvc/` covers model-context ordering, replacement, clearing, the 16 KiB cap, and missing sessions.
- `go test ./internal/kongd/` covers the document RPC serving a stored snapshot without a live session, the 409 stopped-session path, and `agent.model_context.set` (`400`/`404`).
- `go test ./internal/genui/` covers the MCP shell (sandbox, allow attribute, proof escaping, default height) and the registry MCP route (frame relay, 413 oversize, 404 without a handler).
- `go test ./internal/ui/chat/mcpapp/` covers the host bridge: initialize, tool call confirmation and refusal, read-only tools, malformed params, resource reads, links, messages, display mode, downloads, and model context.
- `go test ./internal/ui/chat/ -run 'TestAgentMcpApp|TestWriteMcpAppDownload|TestMcpAppDetail'` covers card detection, deliverable selection, download naming, and argument compaction.
- Visual acceptance uses a signed e2e build in an isolated macOS VM with a fixture Codex app-server that reports one `mcpToolCall` carrying a `ui://` document. It verifies the card's real rendering, height reporting, a tool round-trip, teardown and “Show app”, and that switching Kong to dark reloads the app dark with legible controls.

## 6. Out of scope

- T3 Code Visual replies (self-contained HTML renders asked from the agent), which T3 ships separately from MCP Apps and Kong's built-in `render_html` already covers.
- Legacy `openai/form` MCP forms, which neither client declares.
