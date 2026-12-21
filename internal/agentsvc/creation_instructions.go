//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"slices"
	"strings"

	"kong/internal/workshopslot"
)

// VisualAnswerInstructions tells the model when to draw an inline card with
// Kong's render_ui / render_html tools. SessionBaseInstructions carries it to
// every engine through the same developer/session instructions path each engine
// already uses, so no provider needs a separate copy.
const VisualAnswerInstructions = "When a chart, dashboard, diagram, comparison, timeline, table, checklist, or interactive explainer answers the user better than prose, prefer render_ui for structured native cards (KPIs, bar/line/progress charts, tables, comparisons, timelines, checklists, tabs, action buttons) and use render_html (calling preview_html first when layout or script checks help) for custom SVG/Canvas diagrams or bespoke HTML/JS. Cards are read on phones as well as desktops, so keep them fluid and their labels short. Keep the surrounding answer brief and do not paste HTML or raw UI JSON into the answer."

// SessionExposesRenderHTML reports whether the session's control MCP catalog
// includes render_html. Only root sessions own a visible timeline to draw into;
// child sessions, subagents and side chats do not.
func SessionExposesRenderHTML(sess agentproto.Session) bool {
	return !sess.IsHiddenChild() && strings.TrimSpace(sess.Lineage.ParentSessionID) == ""
}

func containsInstructionBlock(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	if haystack == needle {
		return true
	}
	return strings.HasPrefix(haystack, needle+"\n\n") ||
		strings.HasSuffix(haystack, "\n\n"+needle) ||
		strings.Contains(haystack, "\n\n"+needle+"\n\n")
}

// PrependUniqueInstructionBlocks joins non-empty trimmed prefixBlocks ahead of existing
// using "\n\n", omitting any prefix block already present as a standalone section.
func PrependUniqueInstructionBlocks(existing string, prefixBlocks ...string) string {
	var parts []string
	var combined strings.Builder
	trimmedExisting := strings.TrimSpace(existing)
	add := func(block string) {
		clean := strings.TrimSpace(block)
		if clean == "" {
			return
		}
		if containsInstructionBlock(combined.String(), clean) || containsInstructionBlock(trimmedExisting, clean) {
			return
		}
		if combined.Len() > 0 {
			combined.WriteString("\n\n")
		}
		combined.WriteString(clean)
		parts = append(parts, clean)
	}
	for _, blk := range prefixBlocks {
		add(blk)
	}
	if trimmedExisting != "" {
		parts = append(parts, trimmedExisting)
	}
	return strings.Join(parts, "\n\n")
}

// SessionBaseInstructions returns persistent session environment instructions
// (CreationInstructions, visual-answer guidance for sessions that expose
// render_html, then AttachedWorkspaceInstructions). Safe when s is nil.
func (s *Service) SessionBaseInstructions(sess agentproto.Session, proj agentproto.Project) string {
	var base string
	if s != nil {
		base = s.CreationInstructions(sess, proj)
	}
	visual := ""
	if SessionExposesRenderHTML(sess) {
		visual = VisualAnswerInstructions
	}
	att := AttachedWorkspaceInstructions(sess, proj)
	return PrependUniqueInstructionBlocks(att, base, visual)
}

// ComposeSessionDeveloperInstructions prepends SessionBaseInstructions ahead of any
// extra developer instructions, deduplicating already-present blocks.
func (s *Service) ComposeSessionDeveloperInstructions(sess agentproto.Session, proj agentproto.Project, extra ...string) string {
	var extraParts []string
	for _, blk := range extra {
		if t := strings.TrimSpace(blk); t != "" {
			extraParts = append(extraParts, t)
		}
	}
	tail := PrependUniqueInstructionBlocks("", extraParts...)
	return PrependUniqueInstructionBlocks(tail, s.SessionBaseInstructions(sess, proj))
}

func (s *Service) composeCodexDeveloperInstructions(sess agentproto.Session, proj agentproto.Project, plan TurnPlan, effProfile agentproto.ExecutionProfile) (string, bool) {
	var parts []string
	if base := s.SessionBaseInstructions(sess, proj); base != "" {
		parts = append(parts, base)
	}
	hasScheduled := false
	var ctxBlocks []string
	for _, blk := range plan.AppendContext {
		if t := strings.TrimSpace(blk); t != "" && !slices.Contains(ctxBlocks, t) {
			ctxBlocks = append(ctxBlocks, t)
		}
	}
	if ap := strings.TrimSpace(effProfile.AppendPrompt); ap != "" && !slices.Contains(ctxBlocks, ap) {
		ctxBlocks = append(ctxBlocks, ap)
	}
	if len(ctxBlocks) > 0 {
		hasScheduled = true
		parts = append(parts, schedulerContextOpenTag+"\n"+strings.Join(ctxBlocks, "\n\n")+"\n"+schedulerContextCloseTag)
	}
	return strings.Join(parts, "\n\n"), hasScheduled
}

// BuildCreationDeveloperInstructions builds concise, safety-bounded developer instructions
// injected whenever a creation Codex session starts or resumes a thread.
func BuildCreationDeveloperInstructions(stateDir, repoDir, helpersDir string) string {
	helpersNote := "kong creation verify-and-build --state-dir " + stateDir
	if helpersDir != "" {
		helpersNote = filepath.Join(helpersDir, "kong") + " creation verify-and-build --state-dir " + stateDir + " --helpers-dir " + helpersDir
	}
	rootDir := workshopslot.RootDir(stateDir)
	inspectBin := "kong"
	if helpersDir != "" {
		inspectBin = filepath.Join(helpersDir, "kong")
	}
	perceptionNote := fmt.Sprintf(`Read-only perception (use these instead of ad-hoc state-file reads; all output is bounded, redacted JSON):
- %s inspect status --state-dir %s: version, active slot, server health, toolchain, recent errors.
- %s inspect config --state-dir %s: compact category index; add --key KEY, --search TERM, or --category NAME for lazy detail and current values.
- %s inspect store --state-dir %s: project and session metadata only; message bodies are never returned.
- %s inspect logs --state-dir %s: list or tail client/server/build logs; add --id SESSION_OR_BUILD_ID to correlate.`,
		inspectBin, stateDir, inspectBin, stateDir, inspectBin, stateDir, inspectBin, stateDir)
	diagNote := fmt.Sprintf(`Diagnostics & troubleshooting:
- Client diagnostics log: %s (8 MiB or daily rotation, 7 day retention, 100 MB total cap; Diagnostic logging is on by default in Settings > Logs & Diagnostics).
- Server daemon log: %s.
- Crash reports: ~/Library/Logs/DiagnosticReports/Kong*.ips.
- Build failures: read the build log tail and stage from the Creation Mode status; the pending receipt is %s.
- Apply failures: inspect %s and KONG_BOOT_FALLBACK_REASON.
- Read AGENTS.md in the workspace root for the full troubleshooting playbook and safe diagnostic rules.`,
		filepath.Join(stateDir, "diagnostics", "client.log"),
		filepath.Join(stateDir, "servers", "<endpoint-hash>.log"),
		filepath.Join(rootDir, "builds", "pending", "receipt.json"),
		filepath.Join(rootDir, "active.json"))
	return fmt.Sprintf(`You are Kong's Creation Mode engineering agent modifying Kong's own Go + MyGo desktop application source.

Workspace:
- Repository root: %s (reconstructed directly from the official source archive plus enabled FeaturePatches; do NOT rely on git CLI or .git history).
- State directory: %s

Strict safety & architecture boundaries:
1. NEVER create, edit, or delete protected files: cmd/kong-host/, cmd/kong/, internal/creation/, internal/workshopslot/, internal/notices/, internal/applecloud/, internal/windowchrome/, */swift/*, *_native.go, mygo.json, go.mod, go.sum, vendor/, build/, script/build-creation-bundle.sh, or paths escaping the workspace.
2. Multi-language (i18n) invariant: every user-facing UI string change MUST synchronously update both locales/en.json and locales/zh-Hans.json with identical key names, key order, and placeholders. If adding shortcuts, also add them to resources/ui/shortcuts-actions.json and add shortcutAction_<id_with_underscores> keys. NEVER hand-edit locales/catalog_gen.go (verification gates regenerate it).
3. UI & animation invariants: respect Animation Style: Off / Reduce Motion (a.codexMotionDisabled(c)) and never overwrite ScrollState.Y unconditionally while a container is scrolling. Keep background probes event-driven with zero idle polling.
4. Keep edits focused, clean, and cohesive so they stay self-contained within a single FeaturePatch and export cleanly as an upstream .patch.

Verification & building:
- Use standard file tools to read and edit Go/JSON files inside the workspace.
- To verify and build a hot-swappable slot (Gates 0-2 using the CLT-free portable Go + Zig toolchain), either ask the user to click [Check & Create] in the Creation Mode header or invoke:
  %s
- Once a build passes into builds/pending/, Kong's GUI applies Gate 3 Canary verification and performs an ~1s hot slot switch while preserving kongd (for UI-only edits) and open tabs/drafts.

%s

%s`, repoDir, stateDir, helpersNote, perceptionNote, diagNote)
}
