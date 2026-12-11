# Generative UI (cards an agent writes as HTML)

- **Status**: Active for Codex `visualize` cards. MCP Apps and T3 Code Visual replies reuse the same card host and are still proposed ([mcp-apps.md](mcp-apps.md)).
- **Domain**: An agent answer can reference a small HTML fragment, and Kong shows it inline in the conversation inside a sandboxed, isolated web page.
- **Related Specs**: [mcp-apps.md](mcp-apps.md) (MCP server apps), [scheduling-and-sessions.md](scheduling-and-sessions.md) (follow-up turns), [mobile-experience.md](mobile-experience.md)

## 1. Decision

One card host serves every producer of generated interfaces:

| Producer | Status |
| --- | --- |
| Codex `visualize` markers | Landed |
| T3 Code Visual replies (`html_render`, `html_preview` tools) | Proposed |
| MCP Apps (`text/html;profile=mcp-app` resources) | Proposed, per [mcp-apps.md](mcp-apps.md) |

The fragment is HTML, not a description language. A later stage may add native MyGo blocks for content that does not need script, but it does not replace this host: the three producers above already emit HTML, and a phone cannot run the provider packages that would translate it.

The host is one implementation with one set of rules, so fixing a card bug or a sandbox hole fixes it for all three producers.

## 2. What the user sees

- A card inside the reply, where the agent referenced the fragment, in the reply's column. It is clipped to a rounded surface with a hairline border and follows the app's light or dark appearance.
- While the fragment is being read, a placeholder with the card's title. If the fragment cannot be read or is not a valid fragment, the placeholder says the visualization could not be loaded.
- The card's height is its content's height, measured by the page. The wheel and the touchpad over the card scroll the conversation, not the page.
- Links inside the card open in the default browser, never in place and never inside the card.
- Tabs and tooltips written against the documented classes work without the fragment writing script for them.
- On a phone the same card renders and is interactive. It is a native web view in the timeline, not a separate preview screen.

## 3. The reference an agent writes

Codex writes the reference on a line of its own, as the `visualize` plugin defines it:

```
\uE200visualize\uE202{"path":"/abs/path/chart.html","mode":"wide","title":"Revenue"}\uE201
```

- `path` is the absolute path of the fragment on the executor that wrote it. It is required and must be non-empty, without control characters, at most 4 KiB.
- `mode` is `wide` or absent. The host accepts `wide` and records it.
- `title` names the card in placeholders and the page title; absent, the file name is used with dashes and underscores read as spaces.

`genui.SplitAnswer` cuts answer text into text runs and references. A malformed reference renders nothing rather than garbage. While an answer streams, an unterminated reference is hidden; a complete entity that is not a `visualize` reference (such as Codex's `cite`) stays text.

## 4. The card host (`internal/genui`)

- **Scheme**: the `kong-card` custom scheme is registered at package init, before any window exists. Pages are served at `kong-card://card/<id>/shell`.
- **Shell page**: a Kong-owned page holding one iframe with `sandbox="allow-scripts"` and `referrerpolicy="no-referrer"`. The fragment document is carried in the iframe's `data-srcdoc` attribute, HTML-escaped, and set as `srcdoc` by the shell script. The shell sets the iframe's height to every reported value, so the frame's viewport matches the height the host reserves for the card.
- **Frame document**: the base stylesheet (`card.css`), the runtime (`bridge.js`), then the fragment. It declares a restrictive CSP: no navigation targets, no nested frames, no forms, no network except inline script and style and a fixed list of CDNs for script, style, image, font and media sources.
- **Shell policy**: the shell CSP is the frame policy plus `frame-src 'self'` and `connect-src 'self'`; a sandboxed `srcdoc` frame inherits its parent's policy, so the shell must allow everything the frame allows and the same-origin posts the shell makes.
- **Runtime**: fragments are written against the Codex visualization surface: `window.openai` with the theme, `widgetState`, `setWidgetState`, `openExternal`, `sendFollowUpMessage`, and the `openai:set_globals` event. The runtime reports the content height over a `MessageChannel` port handed over in a one-time `kong-card-initialize` message, re-measures on `ResizeObserver` and on host `kong-card-measure`, and implements the tab and tooltip behaviors of the base styles.
- **Requests**: the shell posts `height`, `open-external` and `follow-up` to same-origin paths over `fetch`. The registry binds a card to the page that first asked for its shell; other pages get 404. Request bodies are capped at 8 KiB and heights are clamped to 0..10,000.
- **Links**: `open-external` accepts only `https` URLs, after the frame checked `navigator.userActivation.isActive`.
- **Follow-up**: a card's message is placed in the composer of the conversation that showed it, for the user to review and send. It is not sent automatically.
- **Limits**: fragments are at most 1 MiB and must not be whole documents (no doctype, `<html>`, `<head>` or `<body>`). The registry keeps at most 64 documents; the least recently added leave first.
- **Lifecycle**: `internal/ui/chat` owns one `*mygo.WebView` per visible card through `ui.Local`; when the element leaves the built timeline, the web view is destroyed and the document is removed from the registry. Scrolling a card out of the virtualized timeline and back rebuilds it from the fragment.

## 5. Integration in the conversation

- `renderAgentAssistantBody` splits the settled display text with `genui.SplitAnswer`; when a reference is present it builds a column of Markdown runs and cards. Streaming answers take the same path, so a card appears as soon as its reference is complete.
- A card reads its fragment from the executor that wrote it: through the gateway (`fs.read` via `gateway.Manager.ReadNodeFileBytes`) when the session runs on another device, or from the local file system when it runs here. The read happens off the UI thread; the page is attached on the main thread.
- Each card keeps its own state: path, server, loaded document, web view, measured height. The state is keyed by the reference path, so a rebuilt element does not reuse another fragment's page.
- Surfaces that show the answer without cards (sidebar previews, session digests) pass the text through `genui.StripReferences`, and digest generation strips references before persisting, so no marker text reaches a preview.
- When a message references a fragment, bilingual side-by-side reading is not applied to it. Translated text that drops the reference simply shows no card.

## 6. Security

- The fragment runs in an opaque origin: it cannot read the app's pages, cookies or storage, call Go methods, open windows, download files, or navigate the top page.
- The CSP denies all network access except the fixed CDN list, and denies nested frames, forms and base URLs.
- The shell is untrusted as well (`PageOptions{Untrusted: true}`); its only powers are the same-origin posts it makes to the card's own endpoints.
- Fragment references are data in the answer. Reading a fragment does not execute anything until the sandboxed page parses it.
- Links are `https` only. Follow-up messages require a user gesture in the card.
- A page that is not the card's own gets no access to its endpoints, even if it knows the card ID.

## 7. Verification

- `internal/genui` unit tests cover marker splitting (complete, malformed, other entities, unterminated, multiple), fragment validation, document assembly and escaping, the two CSPs, and every registry route (shell binding, height clamp, https-only links, follow-up, body cap, unknown routes, removal).
- The visual result is checked in an isolated VM with the app built from this tree: a fixture session carrying the same answer and reference a Codex `visualize` turn produces, in light and dark appearance, with the card's tabs, details toggle, tooltips, follow-up and external link exercised. Phone width was not checked on a phone build.
- `go test ./internal/genui`, `go vet` on the touched packages, and the affected chat tests run on every change. Locale catalogs stay in sync through `go tool mygo generate .` and `go tool mygo i18n check .`.

## 8. Limits and open items

1. **`wide` is accepted but not widened.** Cards fill the reply column like every other reply element; the expandable wider surface is not implemented.
2. **Follow-up is not sent automatically.** It fills the composer.
3. **Translation.** Cards are split from the display text. A translation that drops or rewrites the marker shows no card; a message with cards does not show the bilingual side-by-side overlay.
4. **T3 Code Visual replies and MCP Apps** reuse this host but are not wired: T3 needs its two tools mapped to references, and MCP Apps needs the provider, RPC and CSP work in [mcp-apps.md](mcp-apps.md).
5. **Phone verification.** The card uses the same web view path Kong's browser uses on iOS and Android; the rendered card and its interactions are verified on a phone before the phone build ships.
6. **Native blocks.** Content that does not need script may later be described as MyGo blocks and drawn natively. That stage is not designed here.

## 9. Out of scope

- Generated interfaces for approvals and permission requests. Those stay the native cards of `internal/ui/chat/approvals`.
- Letting a card call provider tools directly. Tool calls from a card go through the host and, for non-read-only tools, the approval flow.
- Arbitrary web browsing inside a card: navigation, downloads and popups are denied.
