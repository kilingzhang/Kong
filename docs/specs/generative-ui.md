# Generative UI (cards an agent writes as HTML)

- **Status**: Active. Kong's built-in `render_html` (HTML cards) and `render_ui` (native UI block cards) work in every engine; Codex `visualize` markers and external `html_render` tool outputs remain supported inputs. MCP Apps reuse the same card host ([mcp-apps.md](mcp-apps.md)).
- **Domain**: An agent answer can reference an HTML fragment or structured native UI block spec, and Kong renders it inline in the conversation (and in an expandable wide modal when requested).
- **Related Specs**: [mcp-apps.md](mcp-apps.md) (MCP server apps), [scheduling-and-sessions.md](scheduling-and-sessions.md) (follow-up turns), [mobile-experience.md](mobile-experience.md)

## 1. Decision

One card host serves every producer of generated interfaces:

| Producer | Status |
| --- | --- |
| Kong `render_html` tool (built-in MCP) | Landed (plus `preview_html` headless WebKit check) |
| Kong `render_ui` tool (built-in MCP native blocks) | Landed (desktop & mobile without WebView) |
| Codex `visualize` markers | Landed, compatible input |
| External `html_render` tool outputs (such as T3 Code) | Landed, compatible input |
| MCP Apps (`text/html;profile=mcp-app` resources) | Landed ([mcp-apps.md](mcp-apps.md)) |

HTML fragments remain supported for custom canvas/SVG/diagram visualizations alongside native MyGo block cards (`render_ui`), which render with `mygo/ui` and `kit` primitives without WebView overhead on desktop or mobile.

The host is one implementation with one set of rules, so fixing a card bug or a sandbox hole fixes it for all producers.

## 2. What the user sees

- A card inside the reply, where the agent referenced the fragment or called `render_html` / `render_ui` / `html_render`, in the reply's column. It shows a compact header with its title, an optional `Wide` badge when `mode` is `"wide"`, and an `Expand` action that opens a wider modal viewer (`ui.DialogBase`, dismissed with `Esc` or the close button).
- While the card is being read, a placeholder with the card's title. If it cannot be read or fails validation, the placeholder says the card could not be loaded.
- HTML cards match their measured content height (`scroll` on the outer timeline, wheel/touchpad passes through via `ScrollToContainer`). Native UI cards adapt layout across desktop and phone viewports natively.
- Links inside HTML cards open in the default browser, never in place and never inside the card.
- Follow-up actions inside HTML or native cards place the prompt into the conversation composer for review. Copy actions write to the system clipboard.

## 3. The reference an agent writes

Codex writes the reference on a line of its own, as the `visualize` plugin defines it:

```
\uE200visualize\uE202{"path":"/abs/path/chart.html","mode":"wide","title":"Revenue"}\uE201
```

- `path` is the absolute path of the fragment on the executor that wrote it. It is required and must be non-empty, without control characters, at most 4 KiB.
- `mode` is `wide` or absent. The host accepts `wide` and records it.
- `title` names the card in placeholders and the page title; absent, the file name is used with dashes and underscores read as spaces.

`genui.SplitAnswer` cuts answer text into text runs and references. A malformed reference renders nothing rather than garbage. While an answer streams, an unterminated reference is hidden; a complete entity that is not a `visualize` reference (such as Codex's `cite`) stays text.

## 4. Built-in visual tools (`render_html`, `render_ui`, `preview_html`)

Kong's own MCP gateway (`internal/agentsvc/ctrlmcp`) exposes `render_html`, `render_ui`, and `preview_html` to the root session of every engine, so visual cards do not depend on provider-specific plugins:

- **`render_html`**: takes `html` (required), `title`, and `mode` (`inline` default, `wide`). Validates the fragment with `genui.ValidateFragment`, writes `.html` under `<state dir>/cards/<session hash>/`, and returns `{"path","title","mode"}`.
- **`render_ui`**: takes `spec` (structured JSON object matching `genui.UISpec`) or `blocks`, `title`, `subtitle`, and `mode`. Validates with `genui.ValidateUISpec` across 10 block types (`metrics`, `chart` [`bar`, `line`, `progress`], `table` [with optional sorting], `list` [`kv`, `timeline`, `checklist`], `comparison`, `tabs`, `callout`, `actions`, `text`, `divider`), writes `.json` under `<state dir>/cards/<session hash>/`, and returns `{"path","title","mode","kind":"ui"}`. Kong renders it natively via `mygo/ui` and `kit` without spawning a WebView.
- **`preview_html`** (macOS desktop, read-only): invokes `kong __internal preview-html` to render an HTML fragment off-screen in `WKWebView` (`purego`, `CGO_ENABLED=0`), returning content height, horizontal overflow status, console logs, missing images, and a PNG screenshot content block so the agent can verify layout before finishing.
- **Storage & permissions**: directories are `0700` and files `0600`. One session keeps at most 32 fragments/specs and 16 MiB. All three tools are read-only risk (`readOnlyHint: true`) and write only to Kong's own cache directory.
- **Rendering**: completed `render_html`, `render_ui`, and external `html_render` tool steps render as cards instead of tool rows and remain visible under collapsed work traces.
- **Guidance**: `agentsvc.VisualAnswerInstructions` informs root sessions when to use `render_ui`, `render_html`, and `preview_html`.

## 5. The card host (`internal/genui`)

- **Scheme**: the `kong-card` custom scheme is registered at package init, before any window exists. Pages are served at `kong-card://card/<id>/shell`.
- **Shell page**: a Kong-owned page holding one iframe with `sandbox="allow-scripts"` and `referrerpolicy="no-referrer"`. The fragment document is carried in the iframe's `data-srcdoc` attribute, HTML-escaped, and set as `srcdoc` by the shell script. The shell hides its own overflow (`overflow: hidden`) so system scrollbars never narrow the iframe during layout, sets the iframe's height to every reported value, and serializes `height` posts so an earlier measurement cannot overwrite a newer one.
- **Shell theme**: `BuildDocumentThemed` sets an explicit `color-scheme` (`light` or `dark`) on the shell, the iframe, and the fragment's `<html>` element, and embeds the theme in `#kong-card-globals` (and in `mcp-shell.js` for MCP Apps). That keeps both `light-dark(...)` CSS tokens and JS theme APIs (`window.openai.theme`, `data-theme`, MCP `appearance`) aligned with Kong's appearance even when it differs from the OS theme. Switching the theme increments the card's generation and rebuilds it so in-flight loads from the previous theme are discarded.
- **MCP App shell**: `BuildMcpAppShell` builds a second shell for a whole MCP App document. It uses `sandbox="allow-scripts allow-forms"` (the T3 sandbox), forwards camera and microphone permissions the app declared, and runs `mcp-shell.js`, which performs the MCP Apps document handshake and relays JSON-RPC frames to the card's same-origin `mcp` route.
- **Frame document**: the base stylesheet (`card.css`), the runtime (`bridge.js`), then the fragment. It declares a restrictive CSP: no navigation targets, no nested frames, no forms, no network except inline script and style and a fixed list of CDNs for script, style, image, font and media sources.
- **Shell policy**: the shell CSP is the frame policy plus `frame-src 'self'` and `connect-src 'self'`; a sandboxed `srcdoc` frame inherits its parent's policy, so the shell must allow everything the frame allows and the same-origin posts the shell makes.
- **Runtime**: fragments are written against the Codex visualization surface: `window.openai` with the theme, `widgetState`, `setWidgetState`, `openExternal`, `sendFollowUpMessage`, and the `openai:set_globals` event. The runtime signals readiness on `DOMContentLoaded` (`kong-card-ready`) so slow external resources do not delay initial sizing, reports the content height over a `MessageChannel` port handed over in a one-time `kong-card-initialize` message, re-measures on `ResizeObserver`, `window.load`, font load, and host `kong-card-measure`, and implements the tab and tooltip behaviors of the base styles. The base stylesheet gives `body` `display: flow-root` so child margins and floats stay inside its box, and the runtime skips zero-width frames and measures the body's content plus its margins, not the document element: the shell sizes the frame from that report, so including the frame viewport would let it grow but never shrink and leave blank space below a card whose content became shorter.
- **Host sizing under UI zoom**: MyGo lays embedded web views out in unscaled window DIPs while `ui.Box` heights are in zoomed content DIPs. When sizing the outer card box, the chat host divides the page's reported height by `c.Zoom()` and adds the frame's top and bottom border so non-100% UI scale neither leaves blank space below a card nor clips its bottom edge.
- **Requests**: the shell posts `height`, `open-external` and `follow-up` to same-origin paths over `fetch`. The registry binds a card to the page that first asked for its shell; other pages get 404. Request bodies are capped at 8 KiB and heights are clamped to 0..10,000.
- **Links**: `open-external` accepts only `https` URLs, after the frame checked `navigator.userActivation.isActive`.
- **Follow-up**: a card's message is placed in the composer of the conversation that showed it, for the user to review and send. It is not sent automatically.
- **Limits**: fragments are at most 1 MiB and must not be whole documents (no doctype, `<html>`, `<head>` or `<body>`). The registry keeps at most 64 documents; the least recently added leave first.
- **Lifecycle**: `internal/ui/chat` owns one `*mygo.WebView` per visible card through `ui.Local`; when the element leaves the built timeline, the web view is destroyed and the document is removed from the registry. Scrolling a card out of the virtualized timeline and back rebuilds it from the fragment.

## 6. Integration in the conversation

- `renderAgentAssistantBody` merges display text with original item references (`mergeVisualSegments`), so translated answers preserve cards even if the translator omits `\uE200visualize\uE202...\uE201` markers. Under bilingual reading mode, prose segments in a visual answer render through `RenderBilingualMarkdown`.
- A card reads its fragment or JSON spec from the executor that wrote it (through the gateway via `ReadNodeFileBytes` on remote/mobile clients, or local disk on local desktop).
- Tool cards and native block cards share `renderAgentVisualCardHeader`, opening `agentExpandedCardState` in `ui.DialogBase` when expanded.

## 7. Security

- The fragment runs in an opaque origin: it cannot read the app's pages, cookies or storage, call Go methods, open windows, download files, or navigate the top page.
- The CSP denies all network access except the fixed CDN list, and denies nested frames, forms and base URLs.
- The shell is untrusted as well (`PageOptions{Untrusted: true}`); its only powers are the same-origin posts it makes to the card's own endpoints.
- Fragment references are data in the answer. Reading a fragment does not execute anything until the sandboxed page parses it.
- Links are `https` only. Follow-up messages require a user gesture in the card.
- A page that is not the card's own gets no access to its endpoints, even if it knows the card ID.

## 8. Verification

- `internal/genui` unit tests cover marker splitting (complete, malformed, other entities, unterminated, multiple), fragment validation, document assembly and escaping, the two CSPs, and every registry route (shell binding, height clamp, https-only links, follow-up, body cap, unknown routes, removal). Fragment storage tests cover validation, stable paths, per-session separation, mode normalization and pruning.
- `ctrlmcp` tests cover the `render_html` declaration (domain, risk, schema, session exposure) and the tool list root sessions see. Chat tests cover reading the saved path from Codex, Claude and Antigravity style tool names and results, and the step staying visible when the trace collapses.
- `go test ./internal/genui`, `go vet` on the touched packages, and the affected chat tests run on every change. Locale catalogs stay in sync through `go tool mygo generate .` and `go tool mygo i18n check .`.
- A signed e2e build in a headless macOS VM, driven by a fixture session with no live provider, showed the saved `render_html` fragment as a card under the collapsed trace row: tabs, stats and bars in light and dark, "Add build" incrementing the count with its tooltip, and "Staging" switching the badge. Force refresh re-read the fragment from disk and re-rendered it, the sidebar preview still showed the answer text, and a Codex marker card from an earlier turn still rendered. Not visually verified: a live running turn (the VM has no provider), the expanded trace state (the fixture row exposes no disclosure control), and phone width.

## 9. Limits and open items

1. **Follow-up is not sent automatically.** It fills the composer for user review.
2. **Headless WebKit preview.** `preview_html` runs on macOS desktop builds (`darwin` via `purego`); other host platforms report preview unavailable so the agent can rely on `render_ui` or proceed directly.
3. **Interactive testing on physical phone.** Native block layout (`390×1800`) and card rendering pass headless tests and mobile build compilation; visual inspection on device runs during release qualification.

## 10. Out of scope

- Generated interfaces for approvals and permission requests. Those stay the native cards of `internal/ui/chat/approvals`.
- Letting a card call provider tools directly. Tool calls from a card go through the host and, for non-read-only tools, the approval flow.
- Arbitrary web browsing inside a card: navigation, downloads and popups are denied.
