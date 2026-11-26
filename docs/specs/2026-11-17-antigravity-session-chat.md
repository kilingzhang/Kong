# Session Interface Antigravity Alignment Specification

Date: 2026-11-17
Status: Superseded by [DESIGN.md](../../DESIGN.md) and [AGENTS.md](../../AGENTS.md) (turn spacing, user-bubble metadata placement, and chronological non-merged thinking blocks follow `DESIGN.md` §2.2 and `AGENTS.md` Core Invariants)
Scope: session chat surfaces (timeline, folding, follow-up questions, message layout, composer, scroll feedback)
Decisions:
- Structure, density, type sizes, motion, and material layers align with Antigravity 2.32.1.
- Colors continue to derive from the Kong theme. Antigravity's gray steps are not hardcoded.
- Keep pixel accents (the running pixel spinner and completion sparkle), but they are no longer the dominant timeline structure.
- Agent follow-up questions are inline in the timeline and become an answered card in place after a response.

---

## 1. Density and Typography

- Main reply body text is 14pt with a 1.62 line height (`p.Text`).
- Process and trajectory text (thought titles, tool steps, intermediate notes) drops uniformly to 12.5pt in the secondary color (`tones.Secondary`). Inline code fragments use an 11.5pt monospace font and footnotes use 11pt, so process information clearly recedes behind the main conversation.
- The session column keeps its adjustable width, defaulting to 840pt, with 16pt horizontal insets.
- In-turn user messages and assistant replies are 10pt apart. Trajectory and final reply are 6–8pt apart. Cross-turn spacing is 26pt for a clear turn rhythm.
- The bottom fade is 48pt and the top scroll fade is 28pt.
- User bubbles use at most 80% of the column width, with 8pt vertical and 12pt horizontal padding, 12pt corners, and a 0.75pt outer hairline. Content taller than 9em is clipped with a bottom fade and expands on click.
- The assistant body action bar always reserves a 22pt row. During streaming it is an invisible placeholder with no interactive buttons, avoiding a 27pt height jump when output finishes.

## 2. Timeline Folding

### 2.1 Rows

- Every collapsible trajectory row is at least 26pt tall (scaled with body font size), uses `Padding(3, 6, 3, 2)`, aligns visually with the main reply body on the left, uses 7pt corners, and spaces elements 5pt apart.
- Titles are 12.5pt in the secondary color and brighten slightly when expanded.
- The trailing chevron is 13pt and rotates 90° when expanded.
- Hover uses the theme `p.Hover` background and press uses `p.Pressed`.
- While running, a 12pt pixel spinner remains as the leading state dot. It is removed on completion, and a 240ms pixel sparkle plays at the start of the row at the completion moment.

### 2.2 Expanded Body

- Left inset is 14pt. A 1pt vertical rail (`tones.CardBorder`) is drawn at `x = 6pt` to anchor the expansion level.
- Expand and collapse smoothly interpolate height, opacity, and a `-4pt -> 0` offset.
- Maximum height is 200pt for an expanded thought body. Expanded tool bodies hand scrolling to the outer timeline to avoid nested scroll conflicts.
- During automatic streaming animation, never take over `holdScrollFrames`; bottom-follow must not be interrupted. Only an explicit user expand or collapse locks the current viewport position.

### 2.3 Thought Blocks

- Consecutive thought items merge into one block.
- The running title is `Thinking for Ns` and updates every second. After completion it becomes `Thought for Ns`, or `Thought Process` when no duration exists.
- **The block stays collapsed to one row by default**, both while running and after completion. This removes the 200pt auto-expansion while running and the sudden collapse when a tool starts, which caused visual jumps. While collapsed and running, a single-line ellipsis preview in `tones.Tertiary` shows the latest thought summary to the right of the title. After the user expands it manually, the 200pt body stays expanded even when tools begin. As soon as `final_answer` starts, any open thought item moves to the completed state immediately.
- The expanded thought body uses 12.5pt secondary text and is at most 200pt tall. While running it uses `markdown.Stream` for word-by-word fade-in and follows the bottom automatically. A user wheel-up releases following, and scrolling back to the bottom restores it.
- Timers request one frame per second only while running and return to zero after completion.
- Title changes use a word-boundary-aligned text slot: English words and paths align as whole words, avoiding clipped ghosting inside words. Numbers roll digit by digit in tabular figures (`tnum`) over 260ms with a 30ms delay per digit. Word-segment changes interpolate width and crossfade softly. A low-contrast 2.2s shimmer continues while running and does not stop during digit rolls. Reduce Motion switches immediately.

### 2.4 Consecutive Work Blocks (Thoughts + Tools)

- Follow Antigravity 2.32.1's `DTb` / `MTb` grouping rule: as long as no `commentary` or `assistant` body paragraph interrupts them, adjacent `thought` items and tool calls merge into **one consecutive work block**. This prevents 1–2s short thoughts from fragmenting a tool chain into dozens of alternating rows.
- If a consecutive range contains only `thought` items, render it as the single-row thought block in 2.3. If it contains one tool and no adjacent thought, render a single 26pt tool row directly.
- A consecutive work block with multiple steps or alternating thoughts and tools **stays collapsed to one row by default** while running and morphs in place: during tool execution it shows the current action and step count (for example, `Reading foo.go · 3 steps`); when tools finish and the next short thought starts, it switches to `Thinking for Ns · 3 steps`. Clicking the block header or an expanded child step keeps it expanded.
- After that phase ends, for example when the next `commentary` body starts, the same row switches in place to a deduplicated summary (for example, `Explored 3 files, ran 2 commands, edited 2 files`; repeated reads or edits of the same path count once). If any step in the block has a nonzero exit code or failed, the collapsed row shows an error badge at the end (for example, `Exit code 1`). Expanding it lists every thought and tool row in strict real execution order.

### 2.5 Turn Footer

- Initialize the `worked-open` progress value early while running. When `final_answer` begins or the turn completes, smoothly collapse multiple trajectory items into a single `Worked for Ns` row.
- Expanding `Worked for Ns` lays out that turn's thought rows, intermediate notes, and tool steps directly along the same 1pt vertical rail in real execution order. It does not add a second tool-group folding header.

### 2.6 Minimal Streaming Mode (Experimental Toggle)

- Settings > Labs offers an optional "Minimal streaming timeline" switch (`Developer.MinimalStream`, off by default), matching Antigravity 2.32.1's `ephemeralToolCalls` + `progressUpdatesCollapsible` experiment.
- When enabled, during streaming (`running == true`):
  - **Transient tool row**: completed thought blocks and tool calls no longer stack segment by segment in the main timeline. One live status row stays at the bottom with a pixel spinner, the current action or live thought summary, and cumulative tool steps. If a step failed, a compact error badge appears. Clicking the row expands every thought and tool detail so far along the 1pt rail. Commands still running in the background remain visible directly.
  - **Progress-note folding and structured reports preserved**: intermediate `commentary` notes are classified by structure and length. Structured reports containing Markdown tables, a heading plus body, multiple lists or paragraphs or code blocks, or long explanations always stay in place. The latest short progress note stays in place above the live status row. Earlier short progress notes that have been superseded collapse into a top `Worked for Xs · N updates` / `工作了 Xs · N 条进展` row, which expands to reveal the history.
- After the turn completes (`running == false`), tools and short progress notes collapse into a single `Worked for <duration>` row. Independent structured reports stay visible in place and are not rendered twice when expanded.

## 3. Follow-Up Question Cards

- A pending follow-up question appears as the last step in the timeline instead of above the composer.
- Header: an `info` icon plus `Asking N questions`, with `1 of 3` and left/right navigation when there are multiple questions.
- When options have descriptions, the label is 14pt and the description is 12pt secondary.
- Option rows are 28pt for single-select and 32pt for multi-select, with 6/8pt horizontal and 4pt vertical padding and 8pt corners.
- No border at rest. Hover uses the theme `p.Hover` background. Selection uses a `p.Hover` background plus a `tones.CardBorder` hairline.
- Option text is 14pt, secondary when unselected and body color when selected, with at most 3 lines. Hovering an overflowing option shows the full text.
- Index numbers use a 16pt square monospace shortcut badge, never a circular number.
- The last row is always `Other (write your answer)` with a pencil icon. Secret questions use a password field and a lock badge. Answered secret answers are masked with dots in the answered card.
- The footer has a ghost `Skip` button and a primary `Continue` / `Submit` button. The primary button drops to 50% opacity when submission is unavailable. Enter continues or submits, Esc skips, Cmd+Esc skips all, 1-9 select directly, and arrow keys move.
- Single-select advances 200ms after selection. Reduce Motion advances immediately and leaves no timer.
- Multi-select: when a question has `isMultiSelect`, it defaults to multi-select. Without the field, a `Multi-select` pill in the header toggles it, and Cmd/Ctrl+click on any option enters multi-select and toggles that option. Multi-select options become 32pt checkbox rows. Multi-select answers and custom written answers submit together as a string array. The upstream `request_user_input` protocol does not yet expose `isMultiSelect`. Kong has already wired the data structure and UI so it can be used as soon as the protocol adds the field.
- Question changes slide in horizontally over 200ms and 10pt.
- After answering, an answered card appears in place: 12pt corners, a hairline border, an `Asked N questions` header, and answers listed per question with 0.5pt dividers between question and answer.

## 4. Motion

- Primary easing is `cubic-bezier(0.16, 1, 0.3, 1)`.
- Expanded bodies smoothly interpolate height and opacity. Streaming text reveals word by word with `CatchUp: 150ms, Fade: 140ms`.
- The scroll-to-bottom button uses a 300ms opacity and 16pt offset transition.
- The running title keeps the pixel spinner. The shimmer uses restrained contrast (0.28 in dark mode, 0.20 in light mode) and joins continuously with digit rolls. It runs zero frames at rest.
- `Animation Style: Off` and Reduce Motion: every visual transition lands in one frame and leaves no timers.

## 5. Scrolling

- While following the bottom, new messages and word wrapping lock to the bottom in real time without rewriting the scroll offset on unchanged frames, so a wheel-up or trackpad gesture detaches smoothly on frame 0.
- Back-to-bottom button: shown when more than 70pt from the bottom, 32pt circular, horizontally centered, 16pt above the composer.
- Top scroll fade is 28pt and the fixed bottom fade is 48pt.
- When the user expands or collapses a fold or switches follow-up questions, keep the current scroll position and never force a return to the bottom.

## 5.1 User Metadata

- Send time, work duration, copy, and revert sit to the left of the bubble. They are transparent at rest but keep their layout space and add no vertical height.
- Bubbles use at most 80% of the column width, `8pt / 12pt` padding, 12pt corners, and a 0.75pt outer hairline.
- The 9em (about 5 lines) collapse decision uses real layout: measure the full text invisibly and collapse only when it exceeds the clip height. Re-measure when the window width changes.
- When collapsed, the bottom 16% fades. Clicking the bubble text or the `Show more` label expands it. Expanded content shows in full with `Show less`.

## 6. Theme and Materials

- Every color comes from `rexPalette` / `codexTones`. Antigravity color values are never hardcoded.
- New hierarchy uses existing tokens only: `p.Text`, `tones.Secondary`, `tones.Tertiary`, `tones.CardBg`, `tones.CardBorder`, `p.Hover`, and `p.Pressed`.
- User bubbles and the composer hairline use `tones.CardBorder`. In Glass mode the existing vibrancy base supplies the material.
- Pixel elements are used only for the running spinner, completion sparkle, empty states, and global feedback.

## 7. Localization

New copy must update both `locales/en.json` and `locales/zh-Hans.json` with matching placeholders and ICU plurals:

- `codexThinkingFor`: `Thinking for {seconds}s` / `思考 {seconds}s`
- `codexWorkedFor`: `Worked for {duration}` / `工作了 {duration}`
- `codexGroupExplored`: `Explored {files}` / `已查看 {files}`
- `codexGroupRan`: `ran {count, plural, one {# command} other {# commands}}` / `运行了 {count} 条命令`
- `codexGroupEdited`: `edited {files}` / `编辑了 {files}`
- `codexAskingQuestions`: `Asking {count, plural, one {# question} other {# questions}}`
- `codexAskedQuestions`: `Asked {count, plural, one {# question} other {# questions}}`
- `codexMultiSelect`: `Multi-select` / `多选`
- `codexContinue`: `Continue` / `继续`
- `codexSubmit`: `Submit` / `提交`
- `codexSkip`: `Skip` / `跳过`
- `codexOtherAnswer`: `Other (write your answer)` / `其他（输入你的答案）`
- `experimentalMinimalStreamTitle` / `experimentalMinimalStreamDesc`: copy for the "Minimal streaming timeline" switch on the experimental settings page
- `codexWorkedForUpdates` / `codexProgressUpdatesCount`: `Worked for {duration} · {count, plural, one {# update} other {# updates}}` / `工作了 {duration} · {count, plural, other {# 条进展}}`

## 8. Verification

- Stage 1: `go tool mygo i18n check .`, `go tool mygo generate .`, `go tool mygo vet .`, `CGO_ENABLED=0 go test -count=1 ./...`, plus `ui.Tester` timeline snapshots.
- Covered scenarios: thought running, thought completed, per-digit duration roll, blurred status-text replacement, word-by-word thought body fade-in, single tool, multi-tool group, consecutive work block across interleaved thoughts, minimal streaming mode (transient tools hidden, past short progress notes folded, structured reports preserved in place, bottom single-row status expansion, turn-end settling), single-select follow-up, multi-select follow-up, multiple follow-up questions, 200ms auto-advance, answered card, long user message collapse and expand, wheel leaving the bottom, trackpad, scrollbar drag, and Reduce Motion.
- Automation: `TestCodexLabelPartsKeepSharedText`, `TestSplitCodexLabelTokens`, `TestCodexInlineAskAutoAdvance`, `TestCodexUserInputMultiSelectAnswers`, `TestCodexUserBubbleClampMeasuresAndClickExpands`, `TestCodexThoughtBodyFollowsStreamingBottom`, `TestCodexInterleavedThoughtToolWorkBlockAggregation`, `TestCodexMinimalStreamingMode`, `TestRenderAntigravityAskCard`, and `TestRenderCodexLabelMotion`. M2 cases in `internal/codexsvc` cover multi-answer JSON-RPC responses.
- Stage 2: walk the same scenarios in an isolated `cua-pool` instance.
- Stage 3: build with `./script/build-selfedit-bundle.sh` and replace `/Applications/Kong.app`.
