# Generative UI (cards an agent writes as HTML)

- **Status**: Active. Kong's built-in `render_html` (HTML cards) and `render_ui` (native UI block cards) work in every engine; Codex `visualize` markers and external `html_render` tool outputs remain supported inputs. MCP Apps reuse the same card host and full screen viewer ([mcp-apps.md](mcp-apps.md)).
- **Domain**: An agent answer can reference an HTML fragment or structured native UI block spec, and Kong renders it inline in the conversation, laid out for the width it has, and full screen on request.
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

- **The card.** A card inside the reply, where the agent referenced the fragment or called `render_html` / `render_ui` / `html_render`, in the reply's column at the column's full width. Its header shows the title, the subtitle of a native card, and a full screen button (`Full screen`, an icon; 26pt on desktop, the 44pt touch size on touch screens). Cards have no width modes: every card fits the column it is in.
- **Loading and failure.** While the card is being read, a placeholder with the card's title and a spinner. If it cannot be read or fails validation, the placeholder says the card could not be loaded and offers `Try again`, which reads it again.
- **Full screen.** The full screen button opens the card over the whole window: an opaque page with a bar holding the title and a close button, and the card's content using all the room below, scrollable. On a phone the bar sits below the status bar and the close button is the 44pt glass circle of the phone top bars; on a Mac it sits beside the window controls, drags the window, and has a 28pt close button with an `Esc` tooltip. `Esc` closes it everywhere. Native content enters with a short rise and fade (none when motion is off); web content shows at once.
- **The same card, not a copy.** The viewer shows the card's own state. A native card keeps its tab, sort, checks and the point picked on a chart; an HTML card's live page moves into the viewer (the conversation keeps a placeholder of the card's height reading `Showing in full screen`) and moves back on close, so what the user did in it stays. A follow-up action in the viewer fills the composer and closes the viewer.
- **Native cards follow their width, not the platform.** Blocks lay out for the content width the card measured (below 420pt is the narrow layout), so a narrow desktop split looks like a phone and an iPad like a desktop:
  - Text size: every block's text, the card header's title and subtitle included, follows Kong's chat text size (12 to 20pt, a factor of 0.85 to 1.45 against the default 14), and widths that depend on text (tiles, table columns, axis labels) grow with it. Header titles take up to two lines rather than losing their end.
  - Metrics: tiles as wide as their longest value needs (96 to 220pt), as many per row as fit, balanced so no tile is left alone on the last row.
  - Charts: round axis values (0, 500, 1,000). Bars always grow from zero, negative values below it; a line whose values span less than half their distance from zero starts near them (a trend between 118 and 180 runs over 100 to 200), else from zero. The value axis is as wide as its labels, a percent sign on every value and any other unit only on the top one (`2,000 k`); point labels sit at a regular step from the first point, the smallest step whose labels never touch, with the last point added when it fits. Hover shows a point's values on desktop; a tap picks a point on touch and keeps it picked until tapped again. Full screen charts take about a third of the screen's height (180 to 360pt).
  - Tables: columns sized to their content; columns of words wrap (up to three lines) before the table gets wider than the card, figures never wrap and align at the end. A table still too wide scrolls sideways with its first column pinned, and its right edge fades while columns hide past it, so it reads as scrollable even when a column ends exactly at the edge. A card shows the first 8 rows of a table or list longer than 10, with `Show all N rows` opening full screen, where every row shows.
  - Tabs: every label shows whole. On touch screens equal segments span the card while the longest label fits one, else segments as wide as their labels spread across it; with a pointer the control is as wide as its labels. When even that is too wide, the tabs scroll sideways and the edge fades where labels hide.
  - Lists, comparisons and actions: a value wraps at the end of its row instead of pushing its label out, and a label never breaks inside a word (up to 120pt); comparisons sit side by side only while each option keeps about 210pt, else they stack; on a narrow card the primary action spans the card's width and the other actions fill the rows they wrap onto. Checklist rows grow to touch height on touch screens.
  - Text blocks render as the conversation's Markdown, in the card and full screen.
- **HTML cards** match their measured content height (`scroll` on the outer timeline, wheel/touchpad passes through via `ScrollToContainer`); full screen they lay out at the viewer's width (up to 1280pt) and the viewer scrolls them. Their base text size follows Kong's chat text size.
- Links inside HTML cards open in the default browser, never in place and never inside the card.
- Follow-up actions inside HTML or native cards place the prompt into the conversation composer for review. Copy actions write to the system clipboard.

## 3. The reference an agent writes

Codex writes the reference on a line of its own, as the `visualize` plugin defines it:

```
visualize{"path":"/abs/path/chart.html","title":"Revenue"}
```

- `path` is the absolute path of the fragment on the executor that wrote it. It is required and must be non-empty, without control characters, at most 4 KiB.
- `title` names the card in placeholders and the page title; absent, the file name is used with dashes and underscores read as spaces.
- Other fields, such as the `mode` Codex may write, are ignored.

`genui.SplitAnswer` cuts answer text into text runs and references. A malformed reference renders nothing rather than garbage. While an answer streams, an unterminated reference is hidden; a complete entity that is not a `visualize` reference (such as Codex's `cite`) stays text.

## 4. Built-in visual tools (`render_html`, `render_ui`, `preview_html`)

Kong's own MCP gateway (`internal/agentsvc/ctrlmcp`) exposes `render_html`, `render_ui`, and `preview_html` to the root session of every engine, so visual cards do not depend on provider-specific plugins:

- **`render_html`**: takes `html` (required) and `title`. Validates the fragment with `genui.ValidateFragment`, writes `.html` under `<state dir>/cards/<session hash>/`, and returns `{"path","title"}`.
- **`render_ui`**: takes `spec` (structured JSON object matching `genui.UISpec`) or `blocks`, `title`, and `subtitle`. Validates with `genui.ValidateUISpec` across 10 block types (`metrics`, `chart` [`bar`, `line`, `progress`], `table` [with optional sorting], `list` [`kv`, `timeline`, `checklist`], `comparison`, `tabs`, `callout`, `actions`, `text`, `divider`), writes `.json` under `<state dir>/cards/<session hash>/`, and returns `{"path","title","kind":"ui"}`. Kong renders it natively via `mygo/ui` and `kit` without spawning a WebView.
- **Retired `mode`**: the tools no longer declare a `mode` (`inline`/`wide`). Arguments are not schema-checked on the server, so an agent that still sends it gets its card.
- **`preview_html`** (macOS desktop, read-only): invokes `kong __internal preview-html` to render an HTML fragment off-screen in `WKWebView` (`purego`, `CGO_ENABLED=0`), returning content height, horizontal overflow status, console logs, missing images, and a PNG screenshot content block so the agent can verify layout before finishing. Its `width` is 760 (a desktop answer) by default; 360 checks a phone.
- **Storage & permissions**: directories are `0700` and files `0600`. One session keeps at most 32 fragments/specs and 16 MiB. All three tools are read-only risk (`readOnlyHint: true`) and write only to Kong's own cache directory.
- **Rendering**: completed `render_html`, `render_ui`, and external `html_render` tool steps render as cards instead of tool rows and remain visible under collapsed work traces.
- **Guidance**: `agentsvc.VisualAnswerInstructions` and the tool descriptions tell agents when to use `render_ui`, `render_html`, and `preview_html`, and that cards are read on phones (about 340pt wide) as well as desktops and open full screen at any width: native cards keep labels, values and cells short; HTML cards use fluid layouts (the base `viz-grid`, SVG and canvas sized to their container, wide tables in `.table-responsive`), avoid fixed widths over 320px and `vh` units, keep SVG text legible as its viewBox scales (labels in HTML beside the SVG, or at least 11px at 340px wide), and are checked with `preview_html` at 360 as well as 760.

## 5. The card host (`internal/genui`)

- **Scheme**: the `kong-card` custom scheme is registered at package init, before any window exists. Pages are served at `kong-card://card/<id>/shell`.
- **Shell page**: a Kong-owned page holding one iframe with `sandbox="allow-scripts"` and `referrerpolicy="no-referrer"`. The fragment document is carried in the iframe's `data-srcdoc` attribute, HTML-escaped, and set as `srcdoc` by the shell script. The shell hides its own overflow (`overflow: hidden`) so system scrollbars never narrow the iframe during layout, sets the iframe's height to every reported value, and serializes `height` posts so an earlier measurement cannot overwrite a newer one.
- **Document options**: `BuildDocument(fragment, DocumentOptions{Title, Dark, FontSize})` sets an explicit `color-scheme` (`light` or `dark`) on the shell, the iframe, and the fragment's `<html>` element, and embeds the theme in `#kong-card-globals` (and in `mcp-shell.js` for MCP Apps). That keeps both `light-dark(...)` CSS tokens and JS theme APIs (`window.openai.theme`, `data-theme`, MCP `appearance`) aligned with Kong's appearance even when it differs from the OS theme. `FontSize` (11 to 24px; 0 keeps the stylesheet's 15px) sets `--font-size-base` on the fragment's `<html>`; the chat passes its text size scaled from 14 to 15, so a larger chat text makes larger cards. A change of theme or text size increments the card's generation and rebuilds its page, keeping the last height so the conversation does not jump; in-flight loads from the previous style are discarded.
- **Base styles for small screens**: `card.css` keeps media inside the card (`img`, `video`, `canvas`, `svg` at most 100% wide, raster media keep their aspect ratio) and the fragment's outer blocks at most the card's width (border-box, so a block written at a desktop width wraps its content instead), lets table cells break only between words with headers and figure cells (`.text-end`, `.tabular-nums`) on one line, removes the tap highlight, makes buttons, tabs and checks `touch-action: manipulation`, and on coarse pointers raises buttons and inputs to 36px and pills to 32px.
- **MCP App shell**: `BuildMcpAppShell` builds a second shell for a whole MCP App document. It uses `sandbox="allow-scripts allow-forms"` (the T3 sandbox), forwards camera and microphone permissions the app declared, and runs `mcp-shell.js`, which performs the MCP Apps document handshake and relays JSON-RPC frames to the card's same-origin `mcp` route.
- **Frame document**: the base stylesheet (`card.css`), the runtime (`bridge.js`), then the fragment. It declares a restrictive CSP: no navigation targets, no nested frames, no forms, no network except inline script and style and a fixed list of CDNs for script, style, image, font and media sources.
- **Shell policy**: the shell CSP is the frame policy plus `frame-src 'self'` and `connect-src 'self'`; a sandboxed `srcdoc` frame inherits its parent's policy, so the shell must allow everything the frame allows and the same-origin posts the shell makes.
- **Runtime**: fragments are written against the Codex visualization surface: `window.openai` with the theme, `widgetState`, `setWidgetState`, `openExternal`, `sendFollowUpMessage`, and the `openai:set_globals` event. At `DOMContentLoaded`, and for tables the card adds later, the runtime puts every table not already inside a box that scrolls sideways into a `.table-responsive` box, so a table too wide for a phone scrolls instead of widening the card. The runtime signals readiness on `DOMContentLoaded` (`kong-card-ready`) so slow external resources do not delay initial sizing, reports the content height over a `MessageChannel` port handed over in a one-time `kong-card-initialize` message, re-measures on `ResizeObserver`, `window.load`, font load, and host `kong-card-measure`, and implements the tab and tooltip behaviors of the base styles. The base stylesheet gives `body` `display: flow-root` so child margins and floats stay inside its box, and the runtime skips zero-width frames and measures the body's content plus its margins, not the document element: the shell sizes the frame from that report, so including the frame viewport would let it grow but never shrink and leave blank space below a card whose content became shorter.
- **Host sizing under UI zoom**: MyGo lays embedded web views out in unscaled window DIPs while `ui.Box` heights are in zoomed content DIPs. When sizing the outer card box, the chat host divides the page's reported height by `c.Zoom()` and adds the frame's top and bottom border so non-100% UI scale neither leaves blank space below a card nor clips its bottom edge.
- **Requests**: the shell posts `height`, `open-external` and `follow-up` to same-origin paths over `fetch`. The registry binds a card to the page that first asked for its shell; other pages get 404. Request bodies are capped at 8 KiB and heights are clamped to 0..10,000.
- **Links**: `open-external` accepts only `https` URLs, after the frame checked `navigator.userActivation.isActive`.
- **Follow-up**: a card's message is placed in the composer of the conversation that showed it, for the user to review and send. It is not sent automatically.
- **Limits**: fragments are at most 1 MiB and must not be whole documents (no doctype, `<html>`, `<head>` or `<body>`). The registry keeps at most 64 documents; the least recently added leave first.
- **Lifecycle**: `internal/ui/chat` owns one `*mygo.WebView` per visible card through `ui.Local` (`agentHTMLCardState`); when the element leaves the built timeline, the web view is destroyed and the document is removed from the registry. Scrolling a card out of the virtualized timeline and back rebuilds it from the fragment. While the card shows full screen, the viewer holds the page: the page's heights at the conversation's and the viewer's widths are kept apart, and a card whose element went meanwhile closes its page when the viewer closes.

## 6. Integration in the conversation

- `renderAgentAssistantBody` merges display text with original item references (`mergeVisualSegments`), so translated answers preserve cards even if the translator omits `visualize...` markers. Under bilingual reading mode, prose segments in a visual answer render through `RenderBilingualMarkdown`.
- A card reads its fragment or JSON spec from the executor that wrote it (through the gateway via `ReadNodeFileBytes` on remote/mobile clients, or local disk on local desktop).
- Code: `visualize_card_ui.go` finds references and dispatches; `native_card_ui.go`, `native_card_chart_ui.go` and `native_card_table_ui.go` lay out native blocks from a `nativeRenderCtx` (content width, full screen, touch); `html_card_ui.go` owns HTML pages; `visual_card_chrome_ui.go` holds the shared header, notices and placeholder; `visual_card_fullscreen_ui.go` is the viewer (`agentCardFullscreen` on the controller, drawn by the chat pane showing the card's block with `ui.DialogBase`).

## 7. Security

- The fragment runs in an opaque origin: it cannot read the app's pages, cookies or storage, call Go methods, open windows, download files, or navigate the top page.
- The CSP denies all network access except the fixed CDN list, and denies nested frames, forms and base URLs.
- The shell is untrusted as well (`PageOptions{Untrusted: true}`); its only powers are the same-origin posts it makes to the card's own endpoints.
- Fragment references are data in the answer. Reading a fragment does not execute anything until the sandboxed page parses it.
- Links are `https` only. Follow-up messages require a user gesture in the card.
- A page that is not the card's own gets no access to its endpoints, even if it knows the card ID.

## 8. Verification

- `internal/genui` unit tests cover marker splitting (complete, malformed, other entities, unterminated, multiple, a retired `mode`), fragment validation, document assembly, escaping, color scheme and font size, the two CSPs, and every registry route (shell binding, height clamp, https-only links, follow-up, body cap, unknown routes, removal). Fragment storage tests cover validation, stable paths, per-session separation and pruning.
- `ctrlmcp` tests cover the `render_html` declaration (domain, risk, schema without `mode`, session exposure) and the tool list root sessions see. `kongd` tests cover saving cards, including arguments that still carry `mode`.
- Chat tests cover reading the saved path from Codex, Claude and Antigravity style tool names and results; the step staying visible when the trace collapses; every native block on a desktop and a phone width with tabs, checks, sorting and copy; the viewer covering the window with an opaque page, keeping the card's tab and sort, closing with its button, `Esc` and a follow-up; `Show all N rows` opening every row full screen; table planning (fit, wrap, sideways scroll with a pinned column narrow enough); figure detection; axis values, units and number formatting; point label spacing; the HTML card's page and heights across full screen and an element that went; and an MCP app's full screen opening and closing the viewer.
- Rendered headless at 393×852 (light, dark, landscape) and 1280×900: cards in the conversation and full screen, a picked bar, and a table scrolled sideways under its pinned first column. A size sweep then rendered the same card in the conversation and full screen at 320×568, 375×667 (also at chat text 20 and UI scale 130%), 440×956, phone landscape 667×375 and 932×430 with side safe areas, iPad 744×1133 and 1180×820, and desktop windows 480, 760 and 2560 wide.
- HTML base styles and the runtime were checked in `preview_html`'s WebKit at 320, 343 (light and dark), 600 and 1080 wide, with a fragment that follows the guidance and one that does not (a 600px wrapper, an unwrapped wide table, a long URL and code line, an 800px canvas, a 900px image): neither overflows the card at any width.
- `go test ./internal/genui`, `go vet` on the touched packages, and the affected chat tests run on every change. Locale catalogs stay in sync through `go tool mygo generate .` and `go tool mygo i18n check .`.
- An earlier signed e2e build in a headless macOS VM, driven by a fixture session with no live provider, showed the saved `render_html` fragment as a card under the collapsed trace row: tabs, stats and bars in light and dark, "Add build" incrementing the count with its tooltip, and "Staging" switching the badge.

## 9. Limits and open items

1. **Follow-up is not sent automatically.** It fills the composer for user review.
2. **Headless WebKit preview.** `preview_html` runs on macOS desktop builds (`darwin` via `purego`); other host platforms report preview unavailable so the agent can rely on `render_ui` or proceed directly.
3. **Web views in headless tests.** Headless tests have no web views, so an HTML card's page moving into the viewer and back, its full screen height, and app full screen are checked by state tests, not by rendering; a real window and a phone check them.
4. **Width estimates.** Tiles, axis labels, tabs, label columns and buttons are sized from text measured as drawn (`MeasureText`); table columns are planned from an estimate of text width, with slack, so the plan stays a pure function. Labels on the value axis hang from its edge so a figure is never cut.
5. **SVG text in HTML cards** scales with the SVG's viewBox; Kong cannot resize it, so legibility on a phone rests on the guidance above.

## 10. Out of scope

- Generated interfaces for approvals and permission requests. Those stay the native cards of `internal/ui/chat/approvals`.
- Letting a card call provider tools directly. Tool calls from a card go through the host and, for non-read-only tools, the approval flow.
- Arbitrary web browsing inside a card: navigation, downloads and popups are denied.
