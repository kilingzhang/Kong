# MCP Apps (Port from T3 Code)

- **Status**: Proposed. The client card host it renders into is landed ([generative-ui.md](generative-ui.md)); the provider and RPC layers are not started.
- **Domain**: Rendering interactive [MCP Apps](https://github.com/modelcontextprotocol/ext-apps) inline under their tool calls, with a host bridge for app-driven tool calls, resource reads, model context, links, and downloads
- **Reference**: `pingdotgg/t3code` at `2fe9f93296` (2026-12-05), local checkout `~/t3code`

## 1. Relation to the Codex Initialize Alignment

Kong's Codex `initialize` capabilities now match T3 Code except for the MCP Apps extension:

| Capability | T3 Code (`apps/server/src/orchestration-v2/Adapters/CodexAdapterV2.ts:359`) | Kong today |
| --- | --- | --- |
| `experimentalApi` | `true` | `true` |
| `optOutNotificationMethods` | `["turn/diff/updated"]` | `["turn/diff/updated"]` |
| `extensions` | `{"io.modelcontextprotocol/ui": {"mimeTypes": ["text/html;profile=mcp-app"]}}` | none |

`openai/form` and `requestAttestation` are not declared by either client. Kong renders its own "current turn changes" preview from applied `fileChange` items instead of `turn/diff/updated`, so the opt-out is safe. Declaring `io.modelcontextprotocol/ui` is the last gap and is only useful once this spec ships, because the declaration tells Codex to surface MCP App UIs that the client must render.

## 2. What T3 Code Implements

### 2.1 Shared protocol module (`packages/shared/src/mcpApp.ts`)

- Constants: protocol version `2026-01-26`, MIME type `text/html;profile=mcp-app`, extension id `io.modelcontextprotocol/ui`, resource scheme `ui://`.
- Limits: HTML document at most 5 MiB; frame height clamped to 80..2000 DIP with a 320 default; CSP domain lists at most 32 entries of 256 characters each, accepting only scheme-qualified origins with optional `*.` subdomain wildcards.
- `readMcpAppReference` validates `{attachmentId, server, tool, resourceUri, csp, permissions, prefersBorder}`; `mcpAppToolResourceUri` reads `_meta.ui.resourceUri` with the deprecated flat `ui/resourceUri` fallback; `mcpAppToolCallableByApp` enforces `_meta.ui.visibility` containing `"app"`.
- `mcpAppContentSecurityPolicy` builds a default-deny CSP (`default-src 'none'`, inline script and style only from declared resource domains, `connect-src` only from declared connect domains, `frame-src blob:` plus declared frame domains, `base-uri 'none'`, `form-action 'none'`).
- HTML injection helpers: `injectMcpAppCsp` (meta tag after the doctype), `injectMcpAppThemeBootstrap` (color scheme before `ui/initialize` plus `ui/notifications/host-context-changed`), `injectMcpAppCookieBootstrap` (opaque origins throw on cookie reads), and `injectMcpAppDocumentBootstrap` (a `MessageChannel` bound to the live document so a replaced document cannot keep the host bridge).

### 2.2 Server (`apps/server/src/mcpApps/`)

- `McpAppSnapshot.ts` (94 lines): when a tool result carries a `ui://` resource with the MCP App MIME type, it decodes `text` or base64 `blob`, enforces the size cap, injects the CSP, writes the document as a `.html` attachment, and returns an `McpAppReference` carrying CSP, permissions, and border preference.
- `McpAppRequests.ts` (225 lines): host-side JSON-RPC surface with `toolInfo`, `callTool`, `readResource`, and `updateModelContext`. It resolves the app from the turn item, requires the provider session to be running (`session-stopped`), enforces `_meta.ui.visibility` and `readOnlyHint` server-side, and only accepts model context from the app's own thread or its fork descendants (16 KiB cap in `McpAppModelContext.ts`).
- `McpSignIn.ts` (819 lines): MCP server sign-in flows, including URL-mode elicitation, so apps from servers that need OAuth can run.
- Codex adapter (`CodexAdapterV2.ts:8716`): `listTools`, `callTool`, and `readResource` map to Codex app-server requests `mcpServerStatus/list`, `mcpServer/tool/call`, and `mcpServer/resource/read`. Claude Code 2.1.301+ is supported through `ClaudeAdapterV2.ts` with the same interface.
- Model context is attached to the next provider turn or steer rather than injected as a separate item.

### 2.3 Client runtime and clients

- `packages/client-runtime/src/mcpApps/host.ts` (581 lines): the JSON-RPC host bridge. Requests from the app: `ui/initialize`, `tools/call`, `resources/read`, `ui/open-link`, `ui/message`, `ui/request-display-mode`, `ui/update-model-context`, `ui/download-file`. Notifications from the host: `ui/notifications/tool-input`, `tool-result`, `initialized`, `size-changed`, `request-teardown`, `host-context-changed`, and `ui/resource-teardown` on teardown.
- Web (`apps/web/src/components/chat/McpAppFrame.tsx`, 543 lines) renders a sandboxed iframe; desktop Electron hosts the same page; mobile React Native uses `McpAppWebView.tsx` (656 lines).
- User-facing behavior (`docs/user/html-renders.md`): the host asks before an app runs a non-read-only tool, posts a message to the thread, opens a link (mobile), or saves a file; navigating away from its own page stops the app; apps stay viewable after a turn ends but interaction requires the agent session to be running; fullscreen returns with `Esc`.

## 3. What Kong Already Has

- **SDK**: `third_party/codex-sdk-go` exposes `Client.Mcp.ListServerStatus`, `Client.Mcp.ToolCall`, and `Client.Mcp.ResourceRead` (`appserver/protocol/mcp.go:454-489`), which are the same three Codex requests T3 uses. `McpToolCallThreadItem` already carries `Server`, `Tool`, `Arguments`, `Result`, `ReadOnlyHint`, `McpAppResourceURI`, `AppContext`, and `McpAppUI` (`appserver/protocol/thread_item.go:179`). Since upstream sync `5c05c76` the item also carries `EnvironmentID`, and the three requests accept `EnvironmentID` to select one exact server registration. The host bridge must pass the originating item's value through; omitting it keeps name-only selection.
- **Provider layer**: `internal/agentsvc/codex/item_convert.go` converts MCP tool calls to `TurnItem{Kind: "mcp_tool"}` but drops `McpAppUI`, `AppContext`, and the raw result content; `agentproto.TurnItem` has no MCP App fields.
- **Desktop rendering**: the `mygo` UI framework provides `Window.NewWebView` with `LoadHTML(html, baseURL)`, `Eval`, `CallAsyncFunction`, `SetUserScripts`, `SetContentRules`, and `PageOptions.PreloadScript`/`TrustedOrigins`. Kong already embeds WebViews for its in-app browser (`internal/ui/browser/panel.go`), with resize smoothing in `internal/ui/kit/resize_smooth.go`; no WebView currently sits inline in the timeline.
- **Cross-device path**: mobile and web clients do not talk to the provider directly; they receive session events and call RPCs through `internal/kongd`. The provider package is not built on iOS or Android (`//go:build !ios && !android`).
- **Approvals**: `internal/agentsvc` already routes provider approval requests to `PendingRequest` cards on every client.

## 4. Proposed Architecture

### 4.1 Provider layer (`internal/agentsvc/codex`)

1. Declare `extensions: {"io.modelcontextprotocol/ui": {"mimeTypes": ["text/html;profile=mcp-app"]}}` in `BuildInitializeParams` together with the existing opt-out list, matching `CodexAdapterV2.ts:359`.
2. Extend `agentproto.TurnItem` with `McpApp *McpAppMeta{Server, Tool, ResourceURI, PreferredDisplayMode}` and populate it from `McpToolCallThreadItem.McpAppUI`, `McpAppResourceURI`, and `AppContext` in `convertThreadItem`. The card is rendered where the `mcp_tool` item renders.
3. Snapshot the HTML document when the tool result does not embed it: call `Client.Mcp.ResourceRead` with the item's `threadId` and `ui://` URI, pick the content whose MIME type is `text/html;profile=mcp-app`, and enforce the 5 MiB cap.
4. Port the CSP builder and the three HTML injections from `mcpApp.ts` into `internal/agentsvc/mcpapp/` as pure Go functions with table-driven tests that mirror T3's fixtures.
5. Store documents under the state directory as `<sessionID>/<itemID>.html` and delete them in `Service.DeleteSession` (`internal/agentsvc/thread_ops.go:293`), which already clears per-session runtime state. Documents are keyed by item so hydration replays the same card.

### 4.2 Service and RPC layer (`internal/agentsvc`, `internal/kongd`)

1. Add an `McpAppHost` capability to the driver interface, mirroring `McpAppRequests.ts`: `ToolInfo`, `CallTool`, `ReadResource`, and `UpdateModelContext`, each resolving the app from the stored turn item and refusing when the session is not running.
2. Enforce server-side: `_meta.ui.visibility` must include `"app"`; a call the app makes runs without a per-call confirmation, matching the decision recorded in section 7; `UpdateModelContext` only accepts text content from the app's own session or a forked descendant and caps it at 16 KiB.
3. Attach accepted model context to the next user turn or steer, as T3 does, instead of adding a synthetic timeline item.
4. Add gateway RPCs `agent.mcpApp.toolInfo`, `agent.mcpApp.callTool`, `agent.mcpApp.readResource`, `agent.mcpApp.updateModelContext`, and `agent.mcpApp.document` so mobile and web clients use the same server-side enforcement as desktop.

### 4.3 Clients

1. **Desktop**: the card host of [generative-ui.md](generative-ui.md) shows the CSP-injected document in the same `kong-card` sandbox the Codex `visualize` cards use. The MCP Apps JSON-RPC bridge is ported from `host.ts` into `internal/ui/chat/mcpapp/` and speaks to the host over the card's same-origin request paths, so the same bridge is tested headlessly. Size notifications set the card height; fullscreen returns with `Esc`.
2. **Web viewer and mobile**: the same card host serves the web viewer and the iOS and Android apps; the page is the same sandboxed frame, and both clients speak the gateway RPCs in 4.2. Phones are interactive, not view-only.
3. **Prompts**: a card's tool calls need no per-call confirmation (section 7). `ui/message` and `ui/open-link` require a user gesture in the page, which the card runtime enforces; `ui/open-link` opens the default browser with `https` links only.

## 5. Open Investigations Before Phase 2

- ~~Whether `mygo.WebView` exposes a JS-to-Go message channel usable for `postMessage` bridging~~ Resolved: the card shell relays what the frame posts over same-origin `fetch` to the `kong-card` scheme.
- Whether current Codex embeds the MCP App HTML in the tool result content or only the `ui://` reference; this decides whether `ResourceRead` is required on the hot path.
- Which real MCP App server to use as the end-to-end fixture (an official `ext-apps` example server) and whether it needs sign-in.
- Whether the MCP document needs its own CSP beyond the card host's: the host's policy allows inline script and style and the CDN list, while an app's declared domains are narrower.

## 6. Delivery Phases and Verification

| Phase | Scope | Verification |
| --- | --- | --- |
| 1 | Protocol constants, CSP builder, HTML injections, `TurnItem` fields, initialize extension, document snapshot | `go test ./internal/agentsvc/mcpapp/` with T3-mirrored fixtures; `TestRealCodexBinaryHandshakeV2Profile` asserts the extension on the wire |
| 2 | Driver `McpAppHost`, server-side enforcement, model context, gateway RPCs | `./script/test.sh ./internal/agentsvc ./internal/kongd`; real Codex binary against a local MCP App server fixture |
| 3 | Desktop card and bridge | Headless bridge tests, then isolated VM acceptance for real rendering, sizing, fullscreen, and approval prompts |
| 4 | Web viewer and mobile | Physical device for mobile install and validation; VM for the web viewer |

## 7. Decisions

1. **Mobile scope** (decided 2026-12-11): phones are interactive, using the same card host as desktop. Not view-only.
2. **Approval policy** (decided 2026-12-11): a call a web card makes does not ask for confirmation every time. Host-side checks (visibility, running session, argument shape) still apply.
3. **Provider order**: Codex first, Claude Code 2.1.301+ second, matching T3's support matrix.
4. **Storage**: documents under the state directory and deleted with the session, as proposed, or kept with exported session archives.

## 8. Out of Scope

- Visual replies (self-contained HTML renders asked from the agent), which T3 ships separately from MCP Apps.
- Legacy `openai/form` MCP forms, which neither client declares.
