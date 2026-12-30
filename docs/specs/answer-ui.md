# Answer UI (native interfaces an agent writes inside its answer)

- **Status**: Active. Approved by the user on 2026-12-22 with every recommendation of section 9 (moejs as the engine, old `render_ui` cards read into the component tree, blocks without a `Card` unframed). All six groups of section 7 are built.
- **Domain**: How an agent's answer carries an interactive interface that Kong draws natively on every device while the answer is still streaming. It replaced the `render_ui` tool.
- **Product link**: [PRODUCT.md](../../PRODUCT.md): answers that show the work instead of describing it, on the Mac, the iPhone and the iPad alike.
- **Related Specs**: [generative-ui.md](generative-ui.md) (HTML cards, the card host and the full screen viewer, which stay), [mcp-apps.md](mcp-apps.md), [mobile-experience.md](mobile-experience.md), [DESIGN.md](../../DESIGN.md)

## 1. Why

Kong has two ways for an agent to show an interface, and neither fits everyday answers:

- **`render_ui`** offers 10 fixed block types (metrics, chart, table, list, comparison, tabs, callout, actions, text, divider) that cannot be nested into new layouts. Anything they do not cover, such as two cities' weather side by side or a mock group chat, falls back to HTML.
- **`render_html`** can draw anything, but it is a web view per card, slow to start, heavy on a phone, and free enough that every agent invents its own colors, sizes and controls. The card that started this work wrote about 60 lines of its own CSS before any content.
- **Both are tool calls.** Providers do not stream tool arguments to Kong, so a card appears only after the whole call is written, and the card lives in a file on the executor that other devices must fetch.

ChatGPT's Intelligent UI (source below) solved the same problem with a middle layer: small composable components that look right with no settings, a little JavaScript for state, written inside the answer so it streams, and drawn natively on phones. Kong's native UI (MyGo) and Markdown pipeline make the same design possible here.

### 1.1 Source

- OpenAI, "How we built Intelligent UI", 2026-12-18, <https://openai.com/index/how-we-built-intelligent-ui/>. Taken over: a format built from Markdown, JSX and JavaScript rather than a bespoke language; low-level components (`box`, `text`) next to higher ones; "every component had to look good with no properties set"; tags closed automatically while streaming; script placed just before the control it powers, so the top of an answer works while the rest streams; component identity and state kept across streamed updates; native views on phones; HTML kept as an escape hatch with the shared styles; model code sandboxed with no network. Not taken over: server-side compilation (Kong compiles on each client from the answer text), image search inside the answer, and training for taste (Kong relies on defaults, rules and a self-check, Group 6).

## 2. The format

An agent writes a fenced block with the info string `kong-ui` anywhere in its Markdown answer. Prose stays Markdown around it.

````markdown
Here is the sale so far.

```kong-ui
<script>
const [sold, setSold] = useState(10)
</script>
<Card title="Bake sale">
  <Row>
    <Metric label="Cookies sold" value={sold} />
    <Metric label="Raised" value={`$${sold * 2}`} tone="positive" />
  </Row>
  <Button onPress={() => setSold(sold + 1)}>Sell a cookie</Button>
</Card>
```
````

- **Markup** is a JSX subset: capitalized component tags from section 3, string and `{expression}` attributes, text children, `{expression}` children, and `key` on repeated children. No HTML tags, no `style`, no class names, no colors other than the tone names: looks come from Kong.
- **Script** goes in `<script>` elements inside the block. A script runs when its closing tag arrives, so state declared before a control is live by the time the control shows. Names a script declares are visible to the markup and scripts after it.
- **Text** inside `Text`, `Callout` and `ListItem` is inline Markdown (bold, italic, code, links).
- **One block is one program.** Blocks in the same answer do not share state.
- **Limits**: 64 KiB per block, 2,000 nodes, depth 24, 32 blocks per answer. A block over a limit shows as a plain code block with a one-line note.
- **Outside Kong** (an export, a copy, a provider's own client) the block reads as a code block, so the answer still makes sense as text.

## 3. Components

The guidance an agent reads lists every component with its attributes (`answerui.Guidance`). Every component looks right with no properties set, at any width from 320 to 1,400pt, in light and dark, at every chat text size. Sizes, radii, spacing and colors come from [DESIGN.md](../../DESIGN.md) tokens; the agent picks only structure, content and a few named variants.

| Kind | Components |
|---|---|
| Layout | `Stack` (vertical; `align` places its text, rows and controls too), `Row` (horizontal, wraps on narrow widths), `Grid` (fluid columns), `Box` (`variant`: outline, plain, selected; `tone`; `onPress`), `Divider`, `Spacer` |
| Content | `Text` (`variant`: title, heading, label, caption; `muted`, `tone`), `Badge`, `Avatar` (initials or image, Kong's avatar palette), `Icon` (Kong's icon set by name; `size`: sm, md, lg), `Image` (https URL or a file in the session's workspace; a web picture downloads on the device showing the answer and stays in its cache, and one that does not load says so and loads again when pressed), `Link`, `Code` |
| Controls | `Button` (`variant`: primary, secondary, ghost, danger), `Input` (`type`: password hides what is typed; number, email, tel and url bring their phone keyboards), `TextArea`, `Select`/`Option`, `Toggle`, `Checkbox`, `Slider`, `Tabs`/`Tab`, `Segmented` |
| Data | `Metric`, `Metrics`, `Chart` (bar, line, progress), `Table` (sortable, pinned first column, sideways scroll), `List`/`ListItem` (kv, timeline, checklist; each shows an item's subtitle, value, badge and status, and only the checklist its `checked`), `Comparison`, `Callout`, `Actions` |
| Frame | `Card` (`title`, `subtitle`): the framed card with header and full screen button, as cards are today |

- **Data components are the retired `render_ui` tool's blocks** with the same fields as attributes, drawn by the same native code, moved into `internal/ui/chat/answerview`, now nestable inside layout components. Old saved `render_ui` cards are read into the same tree (`answerui.FromUISpec`) and drawn by it.
- **Tones** are names, not colors: `accent`, `positive`, `negative`, `warning`; no tone is neutral. A tone has the same color in every component.
- **Without a `Card`**, a block flows in the answer like prose, with no frame. A `Card` adds the frame, title and full screen viewer from [generative-ui.md](generative-ui.md).
- **Narrow widths** follow the native cards' rule: below 420pt content width, `Row` wraps, `Grid` drops to fewer columns, `Comparison` stacks and `Table` scrolls under its pinned first column.

## 4. Runtime

- **One sandbox per block.** Kong compiles the block's markup and scripts into one JavaScript program: JSX becomes `h(type, props, children)` calls. The program runs in a pure-Go engine (decision 9.1) with no DOM, no network, no file access and no way to build code from text (`eval` and `Function` throw). Timers are `setTimeout` and `setInterval`, at least 16 ms and 100 ms apart, at most 16 pending, run by the app. The program's output is a tree of component nodes that MyGo draws.
- **API** inside the sandbox: `useState`, `useMemo`, `useRef`, `useEffect`, `console`, and `kong.followUp(prompt)` (fills the composer for the user to send, as card follow-ups do today), `kong.copy(text)`, `kong.open(url)` (opens as a link in the answer would). The `kong` calls work only while the block handles a tap or a change the person made. Nothing else.
- **Budgets**: 100 ms for the first run, 20 ms per event, 16 MiB of memory, interrupted beyond that; a block past its memory starts again from its saved state, and a block that trips a budget twice stops reacting and says so.
- **Identity**: a node's identity is its path in the tree plus its `key`. State, scroll position, an input's text and a picked tab stay with that identity across re-renders, across streamed updates (section 5), and when the timeline drops and rebuilds the block while scrolling. State lives in memory per block, keyed by the block's place in the timeline (the message's keyed path plus the block's place in it), for the 48 blocks drawn most recently; older ones are let go of.
- **Drawing** stays immediate mode: the program re-runs only after an event or a streamed update, and each frame draws the cached tree, so an idle block costs nothing.

## 5. Streaming

- The Markdown pipeline hands each `kong-ui` fence to the answer UI renderer through the per-language code block hook (`opts.Code["kong-ui"]`, set with the answer's Markdown options), on the Mac, the iPhone and the iPad alike. A user's own message and short excerpts show the block as code.
- While the fence is open, the parser closes open tags and strings at the end of the text it has, drops a trailing half-written attribute, and renders that tree. The user never sees raw tag text of a recognized block.
- Scripts run when `</script>` arrives; a handler that names something not yet declared fails quietly while the block streams, and works once it is declared. Emphasis whose closing marker has not come yet is held back rather than shown as `**`.
- Each block compiles on a goroutine of its own, never on the window's thread: the whole block is parsed again, and while one compile runs, newer text replaces what the next compiles, so a block streaming in compiles its newest text, never a backlog. Measured on a recorded answer streamed token by token: frames of the block p50 0.2 ms and p95 3.6 ms, against 2.7 ms and 5.2 ms for the same text as a highlighted code block.
- Because the interface lives in the answer text, the session store, sync to other devices, export, handoff and session reads carry it with no card file and no fetch from the executor.

## 6. The escape hatch and what goes away

- **`render_html` stays** for what native components cannot draw (3D, audio, custom canvas, maps), with the base styles of [generative-ui.md](generative-ui.md). It loads nothing from other websites: its description sends their pictures to `Image`, and `preview_html` names each one the card blocks.
- **Pictures and videos in prose**: a paragraph of `![name](https://…)` in what the user's own agent writes shows the picture, downloaded on the device showing the chat, or a video that loads when played. A document, a task, or the user's own message shows only the name, since anyone may have written the address and opening it would call on that address.
- **`render_ui` is gone** (clean replacement): the tool, its schema and its guidance were deleted in Group 5. Its block types live on as the Data components. Cards it saved in past conversations keep rendering by reading the saved JSON spec into the same component tree (decision 9.2).
- MCP Apps and Codex `visualize` references are unchanged.

## 7. Intention Groups

Build in this order; each group's invariant is checked before the next starts, one commit per group.

1. **[Language: parse `kong-ui` blocks into a component tree]**
   - **Scope**: a new `internal/genui/answerui` package: tolerant JSX-subset parser with streaming closure, component schema and attribute validation, limits, JSX-to-JS compiler, the moejs session that runs a block, and the reader of old `render_ui` specs. Pure Go, no UI.
   - **Invariant**: every prefix of a valid block parses without error to a tree that is a prefix of the full block's tree; malformed input never panics and yields a plain code block; fuzz tests cover it.
2. **[Components: draw every component natively with good defaults]**
   - **Scope**: layout, content, control and frame components in a new `internal/ui/chat/answerview` package on `mygo/ui` and `kit`, behind a small `Host` interface; the Data components reuse today's native block renderers, moved there and made nestable. Groups 1 and 2 land in one commit: archlint refuses a package nothing imports, and the drawing package is the language package's first importer.
   - **Invariant**: a gallery block using every component with no attributes renders without overlap, clipping or overflow at 320, 393, 760 and 1,400pt, light and dark, chat text 12 to 20, checked in rendered tests and by looking at the images.
3. **[Runtime: run scripts in a sandbox and keep state by identity]**
   - **Scope**: the pure-Go engine, the `h`, hooks and `kong` API, budgets, event dispatch, identity-keyed state that survives timeline rebuilds.
   - **Invariant**: a block cannot reach the network, files or Kong beyond the listed API (tests try each); an endless loop is interrupted within its budget; a moved slider keeps its value after the block scrolls away and back.
4. **[Streaming: render blocks progressively in the answer]**
   - **Scope**: the code block hook, coalesced compiles off the window's thread, scripts on close, handlers that fail quietly until declared. Groups 3 and 4 land in one commit: the block store has no caller before the hook.
   - **Invariant**: replaying a recorded answer token by token never shows raw tags, never loses a control's state between updates, and keeps the frame time of a long streaming block within the timeline's budget (measured before and after).
5. **[Guidance and retirement: teach `kong-ui`, retire `render_ui`]**
   - **Scope**: `VisualAnswerInstructions`, the MCP tool list (`render_ui` removed, `render_html` described as the escape hatch), reading old saved `render_ui` specs into the component tree, locale keys for the few new strings, [generative-ui.md](generative-ui.md) and this spec moved to Active.
   - **Invariant**: live Codex and Antigravity sessions on the Mac (never Claude Code, which the user does not allow as a test provider) write `kong-ui` blocks that render, stream and react, also seen on the iPhone; an old conversation with `render_ui` cards still shows them.
   - **Built**: the guidance text is `answerui.Guidance` (a test runs its example and checks it names every component), carried as `agentsvc.VisualAnswerInstructions`. It also says that a tool the user wants to use now belongs in the answer, since a first live run had Codex start building a web page in the project for "give me a tip calculator". The `render_ui` tool, its schema, handler and `genui.SaveUISpec` are gone; old cards still render through `FromUISpec`. Answers in a Bot's chat go through the same Markdown path, so blocks render there too.
   - **Checked** on 2026-12-22 against an isolated server (Claude disabled) with three plain Codex prompts that did not mention `kong-ui` (a weather comparison with a unit switch, a tip calculator, a laptop picker): each answer was a `kong-ui` block, and replayed token by token through the chat's Markdown at 393 and 760pt it never showed raw source, and a tap on its control updated every value that depended on it. Agents' CSS words (`justify="space-between"`) are accepted, and chart units starting with a sign join their number (`12°C`, `9/10`). Not yet checked: Antigravity (installed only on the dev Mac) and a real iPhone, which draws the same code.
6. **[Self-check: let an agent see its block before answering]**
   - **Scope**: a `preview_ui` tool that draws a block headless at a width and appearance and returns a screenshot plus warnings (overflow, clipped or tiny text, a script error, a budget hit), as `preview_html` does for HTML.
   - **Invariant**: the warnings fire on a deliberately broken block and stay quiet on the gallery block.
   - **Built**: `preview_ui` (root sessions, read-only) takes the block's `source` with or without its fence, a `width` (760 by default, 393 a phone) and an `appearance`. The server cannot draw: Kong's architecture keeps UI code out of the command-line binary it runs from. So it starts Kong's app headless as `<app> __preview-ui`, which reads the request on stdin, draws the block with the chat's components and card header at that width, and writes the result on stdout without opening a window (about 0.9 s). The app launching the server names its executable in `KONG_APP_EXECUTABLE` (the Kong.app holding `libKongCore.dylib` on macOS, `Kong.exe` beside `KongServer.exe` on Windows), and the Mac launcher does not count such a start toward crash-loop recovery. The result is a PNG screenshot and warnings: from running the block (`answerui.Check`: does not compile, script failed or took too long, a component or attribute Kong does not have, a data component with nothing to draw, an Image without an https src, a `checked` item outside a checklist) and from drawing it (a web picture that does not load within 10 s, with the reason; a Metric value, button, action or table figure cut off at that width). Without the app, as on a Linux server, the block is only run, and the result says it was not drawn. Text size is not checked: components pick their own sizes, all at least 11pt.

## 8. Impact

- **Shared code and contracts**: the Markdown code block hook (every answer passes through it), the native card renderers (made nestable), the MCP tool list every engine sees, `VisualAnswerInstructions` (in every session's base instructions), and `go.mod` (the JavaScript engine).
- **Devices**: drawn by each client from the answer text, so the Mac, the iPhone, the iPad and Windows all render the same block; no web view involved.
- **Size and cost**: the engine adds to the app and the iPhone binary (measured in Group 3); a block costs nothing when idle.
- **Compatibility**: old `render_ui` cards keep rendering through the same components; HTML cards, MCP Apps and `visualize` references are untouched.

## 9. Decisions for the user

1. **Logic: a small JavaScript engine, or bindings only.** Recommended: a pure-Go JavaScript engine. It gives agents the logic they already know (filter, sort, compute) and matches the source's design. The alternative is a small binding language (set a value, show when, repeat over a list) with no engine, smaller and simpler, but agents will hit its walls and fall back to HTML.
   - **Candidate: [moejs](https://github.com/MoeForge/moejs)** (Apache-2.0, pure Go, no cgo). Checked on 2026-12-22 at `v0.2.0-alpha.4` with a probe shaped like a block (hooks, `h()` tree of a card, a filtered and sorted list of 40 rows, a button press), on the dev Mac, beside goja (`v0.0.0-20261220122146`) running the same script:

     | | moejs | goja |
     |---|--:|--:|
     | Compile the block | 126 µs | 134 µs |
     | New sandbox and first run, per block | 5 µs | 5 µs |
     | Render the tree | 17 µs | 45 µs |
     | Button press and re-render | 14 µs | 38 µs |
     | Endless loop stopped (20 ms budget) | 22 ms | 22 ms |
     | Memory limit | yes, stopped a hog at 16 MiB in 3 ms | none |
     | Stripped probe binary (hello world: 1.6 MB) | 8.3 MB | 10.8 MB |

     With dynamic code turned off, the block saw no `fetch`, timers, `require`, `process` or `eval`. Its library packages build for iOS, Android, Windows and Linux without cgo. A runtime stopped by its memory limit stays stopped (`ClearInterrupt` does not revive it), so Kong discards it and starts a new one, which resets that block's state; that matches the budget rule of section 4.
   - **Risks**: three months old (first commit 2026-09-24), alpha versions, one main author (22 of 39 commits), an alpha helper library (`moego`), and an open engine bug. Kong pins an exact version, keeps the engine behind one small interface in `answerui` so a swap to goja touches one file, and never enables its JIT (unsupported on iOS and hardened macOS apps).
2. **Old `render_ui` cards.** Recommended: keep reading saved specs into the new component tree, since the Data components carry the same fields; it is a reader, not a second path. The alternative is to drop them, and past conversations show those cards as plain tool rows.
3. **Blocks without a `Card` flow in the answer with no frame.** Recommended as written: it is what makes an answer read as an answer rather than a stack of cards. The alternative frames every block.

## 10. Non-Goals

- No network, files, tools or model calls from a block; follow-ups still go through the composer for the user to send.
- No HTML, CSS, class names or custom colors in `kong-ui`; that is `render_html`'s job.
- No state shared between blocks, and no block state kept across an app restart.
- No change to HTML cards, MCP Apps, the full screen viewer, or approvals.
- **Diff hygiene**: no renames or reformatting outside the groups; Group 2's reuse of native block renderers moves code only as far as nesting needs, with no behavior change to existing blocks.

## 11. Execution and review contract

- Implement the groups in order and verify each invariant before the next, one commit per group.
- If the work needs a change outside these groups or touches a shared contract not listed in section 8, stop and add it as a new group rather than folding it into one.
- Visual invariants are checked by looking at rendered images at the listed widths, not by passing tests alone.
