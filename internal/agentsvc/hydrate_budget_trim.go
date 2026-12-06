//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func isPatchDocPath(path string) bool {
	low := strings.ToLower(strings.TrimSpace(path))
	return strings.HasSuffix(low, ".patch") || strings.HasSuffix(low, ".diff")
}

func isHeaderOnlyUnifiedDiff(lines []string) bool {
	hasPair := false
	for _, line := range lines {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "diff --git ") {
			hasPair = true
			continue
		}
		if strings.HasPrefix(line, "new file mode ") ||
			strings.HasPrefix(line, "deleted file mode ") ||
			strings.HasPrefix(line, "old mode ") ||
			strings.HasPrefix(line, "new mode ") ||
			strings.HasPrefix(line, "index ") {
			continue
		}
		return false
	}
	return hasPair
}

func isUnifiedDiffTextForPath(path, clean, kind string) bool {
	if (kind == "add" || kind == "delete") && isPatchDocPath(path) {
		return false
	}
	lines := strings.Split(clean, "\n")
	hasHunkHeader := false
	for _, line := range lines {
		if strings.HasPrefix(line, "@@ ") {
			hasHunkHeader = true
		}
		if strings.HasPrefix(line, "@@ ") ||
			strings.HasPrefix(line, "diff --git ") ||
			strings.HasPrefix(line, "--- ") ||
			strings.HasPrefix(line, "+++ ") {
			if kind != "add" && kind != "delete" {
				return true
			}
		}
	}
	if !hasHunkHeader && (kind == "add" || kind == "delete") && isHeaderOnlyUnifiedDiff(lines) {
		return true
	}
	if hasHunkHeader && (kind == "add" || kind == "delete") {
		inHunk := false
		for _, line := range lines {
			if strings.HasPrefix(line, "@@ ") {
				inHunk = true
				continue
			}
			if !inHunk || line == "" || line == `\ No newline at end of file` {
				continue
			}
			if kind == "add" && !strings.HasPrefix(line, "+") {
				return false
			}
			if kind == "delete" && !strings.HasPrefix(line, "-") {
				return false
			}
		}
		return true
	}
	if kind != "add" && kind != "delete" {
		return false
	}
	nonEmpty := 0
	for _, line := range lines {
		if line == "" {
			continue
		}
		nonEmpty++
		switch kind {
		case "add":
			if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+ ") {
				return false
			}
		case "delete":
			if !strings.HasPrefix(line, "-") || strings.HasPrefix(line, "- ") {
				return false
			}
		}
	}
	return nonEmpty > 0
}

func countDiffLines(diff string) (add, del int) {
	if diff == "" {
		return 0, 0
	}
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			add++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			del++
		}
	}
	return add, del
}

func normalizeFileChangeDiff(kind, raw string, rawIsPlainContent bool) (normalized string, add, del int) {
	normalized, add, del, _ = normalizeFileChangeDiffWithLimit(kind, raw, rawIsPlainContent, maxItemOutputBytes)
	return normalized, add, del
}

func NormalizeFileChangeDiffForPathWithLimit(path, kind, raw string, rawIsPlainContent bool, diffCap int) (normalized string, add, del int, truncated bool) {
	if raw == "" {
		return "", 0, 0, false
	}
	clean := strings.ReplaceAll(raw, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")

	if kind != "add" && kind != "delete" {
		if idx := strings.LastIndex(clean, "\n\nMoved to: "); idx >= 0 && !strings.Contains(clean[idx+2:], "\n") {
			clean = strings.TrimRight(clean[:idx], "\n")
		} else if strings.HasPrefix(clean, "Moved to: ") && !strings.Contains(clean, "\n") {
			clean = ""
		}
		add, del = countDiffLines(clean)
		return truncateUTF8Bytes(clean, diffCap), add, del, diffCap > 0 && len(clean) > diffCap
	}

	if !rawIsPlainContent && isUnifiedDiffTextForPath(path, clean, kind) {
		add, del = countDiffLines(clean)
		hasHunk := strings.HasPrefix(clean, "@@ ") || strings.Contains(clean, "\n@@ ")
		if !hasHunk && (add > 0 || del > 0) {
			body := strings.TrimSuffix(clean, "\n")
			if kind == "add" {
				clean = fmt.Sprintf("@@ -0,0 +1,%d @@\n%s", add, body)
			} else {
				clean = fmt.Sprintf("@@ -1,%d +0,0 @@\n%s", del, body)
			}
		}
		return truncateUTF8Bytes(clean, diffCap), add, del, diffCap > 0 && len(clean) > diffCap
	}

	trimmed := strings.TrimSuffix(clean, "\n")
	lines := strings.Split(trimmed, "\n")
	var b strings.Builder
	if kind == "add" {
		add = len(lines)
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@", add)
		for _, ln := range lines {
			b.WriteByte('\n')
			b.WriteByte('+')
			b.WriteString(ln)
		}
	} else {
		del = len(lines)
		fmt.Fprintf(&b, "@@ -1,%d +0,0 @@", del)
		for _, ln := range lines {
			b.WriteByte('\n')
			b.WriteByte('-')
			b.WriteString(ln)
		}
	}
	full := b.String()
	return truncateUTF8Bytes(full, diffCap), add, del, diffCap > 0 && len(full) > diffCap
}

func normalizeFileChangeDiffWithLimit(kind, raw string, rawIsPlainContent bool, diffCap int) (normalized string, add, del int, truncated bool) {
	return NormalizeFileChangeDiffForPathWithLimit("", kind, raw, rawIsPlainContent, diffCap)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " \t\r\n") + "\n…"
}

// UnwrapShellArgv unwraps a shell command slice (e.g. ["/bin/zsh", "-lc", "..."]).
func UnwrapShellArgv(argv []string) string {
	return unwrapShellArgv(argv)
}

func unwrapShellArgv(argv []string) string {
	args := argv
	if len(args) > 0 && filepath.Base(strings.TrimSpace(args[0])) == "env" {
		args = args[1:]
	}
	if len(args) >= 3 && agentproto.IsRecognizedShell(args[0]) {
		flag := strings.TrimSpace(args[1])
		switch {
		case (flag == "-lc" || flag == "-c" || flag == "-ilc" || flag == "-ic") && len(args) == 3:
			return strings.TrimSpace(args[2])
		case flag == "-l" && len(args) == 4 && strings.TrimSpace(args[2]) == "-c":
			return strings.TrimSpace(args[3])
		}
	}
	return agentproto.UnwrapShellCommand(strings.Join(argv, " "))
}

// IsNoRolloutError reports whether err indicates the Codex rollout file is not yet materialized.
func IsNoRolloutError(err error) bool {
	return isNoRolloutError(err)
}

func isNoRolloutError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no rollout") || strings.Contains(msg, "not materialized yet")
}

func fullHydrateResultSize(res *agentproto.HydrateResult) (int, bool) {
	if res == nil {
		return 0, false
	}
	encoded, err := json.Marshal(*res)
	if err != nil {
		return 0, false
	}
	return len(encoded), true
}

func cloneTurnForBudget(t agentproto.HydrateTurn) agentproto.HydrateTurn {
	cloned := t
	cloned.Items = make([]agentproto.TurnItem, len(t.Items))
	for i, it := range t.Items {
		cloned.Items[i] = cloneTurnItem(it)
	}
	return cloned
}

func isPrimaryTurnProseKind(kind string) bool {
	switch kind {
	case "user", "assistant", "commentary", "plan", "compaction", "scheduler_event":
		return true
	default:
		return false
	}
}

func markExpandableItemDetails(items []agentproto.TurnItem) {
	for i := range items {
		it := &items[i]
		if it.HasDetail {
			continue
		}
		switch it.Kind {
		case "thought":
			it.HasDetail = strings.TrimSpace(it.ThoughtSummary) != "" || strings.TrimSpace(it.ThoughtText) != ""
		case "command":
			it.HasDetail = strings.TrimSpace(it.Output) != ""
		case "file_change":
			if len(it.Changes) > 1 {
				it.HasDetail = true
				continue
			}
			for _, ch := range it.Changes {
				if strings.TrimSpace(ch.Diff) != "" {
					it.HasDetail = true
					break
				}
			}
		case "mcp_tool":
			it.HasDetail = strings.TrimSpace(it.Query) != "" || strings.TrimSpace(it.Output) != "" || strings.TrimSpace(it.Text) != "" || len(it.Media) > 0
		case "web_search":
			it.HasDetail = strings.TrimSpace(it.Output) != ""
		case "collab":
			it.HasDetail = strings.TrimSpace(it.Text) != "" || strings.TrimSpace(it.Output) != "" || len(it.Subagents) > 0
		case "hook_prompt":
			it.HasDetail = strings.TrimSpace(it.Text) != "" || strings.TrimSpace(it.Output) != "" || strings.TrimSpace(it.Query) != ""
		case "plan":
			it.HasDetail = strings.TrimSpace(it.Text) != ""
		}
	}
}

// CompactHistoricalTurnTraces strips heavy collapsed tool outputs, diffs, and
// full thought text from historical turns while marking HasDetail and
// DetailTruncated so expanding any step pulls its full payload on demand.
func CompactHistoricalTurnTraces(turns []agentproto.HydrateTurn) {
	for i := range turns {
		markExpandableItemDetails(turns[i].Items)
		shrinkTurnTraceFields(turns[i].Items, 256, 0, 0, 8)
	}
}

func turnsHaveShrinkableTrace(turns []agentproto.HydrateTurn) bool {
	for i := range turns {
		for j := range turns[i].Items {
			it := &turns[i].Items[j]
			for k := range it.Media {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(it.Media[k].URL)), "data:") && len(it.Media[k].URL) > 1024 {
					return true
				}
			}
			if isPrimaryTurnProseKind(it.Kind) {
				continue
			}
			if it.Kind == agentproto.TurnItemKindNotification {
				if len(it.Text) > 256 || len(it.Output) > maxNotificationBodyBytes {
					return true
				}
				continue
			}
			if len(it.Text) > 256 || it.ThoughtText != "" || len(it.ThoughtSummary) > 160 ||
				it.Output != "" || len(it.Command) > 256 || len(it.Query) > 256 || len(it.Changes) > 4 {
				return true
			}
			for k := range it.Changes {
				if it.Changes[k].Diff != "" {
					return true
				}
			}
		}
	}
	return false
}

const maxNotificationBodyBytes = 4096

// shrinkTurnTraceFields tightens collapsed tool/thought detail payloads while
// leaving user prompts, assistant answers, commentary, plans, and compaction
// dividers untouched.
func shrinkTurnTraceFields(items []agentproto.TurnItem, traceLimit, outputLimit, diffLimit, maxChanges int) {
	for i := range items {
		it := &items[i]
		for j := range it.Media {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(it.Media[j].URL)), "data:") && len(it.Media[j].URL) > 1024 {
				it.Media[j].URL = ""
				it.DetailTruncated = true
			}
		}
		if isPrimaryTurnProseKind(it.Kind) {
			continue
		}
		if it.Kind == agentproto.TurnItemKindNotification {
			titleLimit := 512
			if traceLimit > 0 {
				titleLimit = max(256, traceLimit)
			}
			if len(it.Text) > titleLimit {
				it.Text = truncateUTF8Bytes(it.Text, titleLimit)
				it.DetailTruncated = true
			}
			if len(it.Output) > maxNotificationBodyBytes {
				it.Output = truncateUTF8Bytes(it.Output, maxNotificationBodyBytes)
				it.DetailTruncated = true
			}
			continue
		}
		if len(it.Text) > traceLimit {
			if traceLimit <= 0 {
				it.Text = ""
			} else {
				it.Text = truncateUTF8Bytes(it.Text, traceLimit)
			}
			it.DetailTruncated = true
		}
		if outputLimit <= 0 {
			if it.ThoughtText != "" {
				it.ThoughtText = ""
				it.DetailTruncated = true
			}
			if len(it.ThoughtSummary) > 160 {
				it.ThoughtSummary = truncateUTF8Bytes(it.ThoughtSummary, 160)
				it.DetailTruncated = true
			}
			if it.Output != "" {
				it.Output = ""
				it.DetailTruncated = true
			}
		} else {
			if len(it.ThoughtText) > traceLimit {
				it.ThoughtText = truncateUTF8Bytes(it.ThoughtText, traceLimit)
				it.DetailTruncated = true
			}
			if len(it.ThoughtSummary) > traceLimit {
				it.ThoughtSummary = truncateUTF8Bytes(it.ThoughtSummary, traceLimit)
				it.DetailTruncated = true
			}
			if len(it.Output) > outputLimit {
				it.Output = truncateHeadTailUTF8Bytes(it.Output, outputLimit)
				it.DetailTruncated = true
			}
		}
		if len(it.Command) > max(256, traceLimit) {
			it.Command = truncateUTF8Bytes(it.Command, max(256, traceLimit))
			it.DetailTruncated = true
		}
		if len(it.Query) > max(256, traceLimit) {
			it.Query = truncateUTF8Bytes(it.Query, max(256, traceLimit))
			it.DetailTruncated = true
		}
		if maxChanges > 0 && len(it.Changes) > maxChanges {
			var extraAdd, extraDel int
			for _, dropped := range it.Changes[maxChanges:] {
				extraAdd += dropped.Additions
				extraDel += dropped.Deletions
			}
			it.Changes = it.Changes[:maxChanges]
			if maxChanges > 0 && (extraAdd > 0 || extraDel > 0) {
				it.Changes[maxChanges-1].Additions += extraAdd
				it.Changes[maxChanges-1].Deletions += extraDel
			}
			it.DetailTruncated = true
		}
		for j := range it.Changes {
			if diffLimit <= 0 {
				if it.Changes[j].Diff != "" {
					it.Changes[j].Diff = ""
					it.DetailTruncated = true
				}
			} else if len(it.Changes[j].Diff) > diffLimit {
				it.Changes[j].Diff = truncateUTF8Bytes(it.Changes[j].Diff, diffLimit)
				it.DetailTruncated = true
			}
		}
	}
}

func shrinkTurnProseFields(items []agentproto.TurnItem, textLimit int) {
	for i := range items {
		it := &items[i]
		if !isPrimaryTurnProseKind(it.Kind) {
			continue
		}
		if len(it.Text) > textLimit {
			it.Text = truncateUTF8Bytes(it.Text, textLimit)
			it.DetailTruncated = true
		}
	}
}

func shrinkTurnItemFields(items []agentproto.TurnItem, textLimit, diffLimit, maxChanges int) {
	shrinkTurnTraceFields(items, textLimit, textLimit, diffLimit, maxChanges)
	shrinkTurnProseFields(items, textLimit)
}

func shrinkMultiTurnTracesToFitBudget(res *agentproto.HydrateResult, budget int) bool {
	if res == nil || len(res.Turns) <= 1 {
		return false
	}
	latestIdx := len(res.Turns) - 1
	latest := res.Turns[latestIdx]
	latestIsActive := latest.Status == "running" || (res.ActiveTurnID != "" && latest.TurnID == res.ActiveTurnID)
	checkTurns := res.Turns
	if latestIsActive {
		checkTurns = res.Turns[:latestIdx]
	}
	if !turnsHaveShrinkableTrace(checkTurns) {
		return false
	}
	shrunk := make([]agentproto.HydrateTurn, len(res.Turns))
	for i := range res.Turns {
		shrunk[i] = cloneTurnForBudget(res.Turns[i])
		if !latestIsActive || i < latestIdx {
			markExpandableItemDetails(shrunk[i].Items)
		}
	}
	res.Turns = shrunk

	fits := func() bool {
		sz, ok := fullHydrateResultSize(res)
		return !ok || sz <= budget
	}

	// Phase A: shrink older turns (0 .. n-2) collapsed trace payloads first.
	for i := 0; i < latestIdx; i++ {
		shrinkTurnTraceFields(shrunk[i].Items, 256, 0, 0, 8)
	}
	if fits() {
		return true
	}

	// Phase B: shrink latest completed turn trace ladder while keeping all prose
	// intact. Never strip an actively running latest turn just to keep older turns.
	if !latestIsActive {
		latestPtr := &shrunk[latestIdx]
		traceSteps := []struct {
			traceLimit  int
			outputLimit int
			diffLimit   int
			maxChanges  int
		}{
			{16 * 1024, 16 * 1024, 8 * 1024, 32},
			{4 * 1024, 4 * 1024, 2 * 1024, 16},
			{256, 0, 0, 4},
		}
		for _, st := range traceSteps {
			shrinkTurnTraceFields(latestPtr.Items, st.traceLimit, st.outputLimit, st.diffLimit, st.maxChanges)
			if fits() {
				return true
			}
		}
	}

	// Phase C: tighten older turn change lists if still slightly over budget.
	for i := 0; i < latestIdx; i++ {
		shrinkTurnTraceFields(shrunk[i].Items, 256, 0, 0, 4)
	}
	return fits()
}

func trimHydrateResultToBudget(res *agentproto.HydrateResult, budget int) {
	if res == nil || budget <= 0 {
		return
	}
	if len(res.TurnDiff) > maxTurnDiffBytes {
		res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, maxTurnDiffBytes)
	}
	if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
		return
	}
	if len(res.TurnDiff) > 64*1024 {
		res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, 64*1024)
		if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
			return
		}
	}

	if n := len(res.Turns); n > 1 {
		if shrinkMultiTurnTracesToFitBudget(res, budget) {
			return
		}
		origTurns := res.Turns
		res.Truncated = true
		hasEarlier := true
		res.HasEarlierTurns = &hasEarlier
		res.Turns = origTurns[n-1:]
		res.PreviousTurnID = origTurns[n-2].TurnID
		if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
			lo, hi := 1, n-1
			for lo < hi {
				mid := lo + (hi-lo)/2
				res.Turns = origTurns[mid:]
				if msz, mok := fullHydrateResultSize(res); !mok || msz <= budget {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			res.Turns = origTurns[lo:]
			res.PreviousTurnID = origTurns[lo-1].TurnID
			return
		}
	}

	if len(res.Turns) == 1 {
		if res.HasEarlierTurns == nil {
			noEarlier := false
			res.HasEarlierTurns = &noEarlier
		}
		res.Truncated = true
		single := cloneTurnForBudget(res.Turns[0])
		markExpandableItemDetails(single.Items)
		res.Turns = []agentproto.HydrateTurn{single}

		// Phase 1: shrink and strip collapsed tool/thought payloads first while
		// keeping user prompts, assistant answers, commentary, plans, and
		// compaction dividers completely intact.
		traceSteps := []struct {
			traceLimit  int
			outputLimit int
			diffLimit   int
			maxChanges  int
		}{
			{64 * 1024, 64 * 1024, 32 * 1024, 64},
			{16 * 1024, 16 * 1024, 8 * 1024, 32},
			{4 * 1024, 4 * 1024, 2 * 1024, 16},
			{1024, 1024, 512, 8},
			{256, 0, 0, 4},
		}
		for _, st := range traceSteps {
			shrinkTurnTraceFields(res.Turns[0].Items, st.traceLimit, st.outputLimit, st.diffLimit, st.maxChanges)
			if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
				return
			}
		}

		// Phase 1b: if single oversized prose messages alone exceed a large fraction
		// of the transport budget (e.g., 600 KiB user + 600 KiB assistant), cap
		// only those oversized prose fields before dropping trace step headers.
		if budget >= 8*1024 {
			for _, proseCap := range []int{budget / 2, budget / 3} {
				shrinkTurnProseFields(res.Turns[0].Items, proseCap)
				if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
					return
				}
			}
		}

		// Phase 2: omit oldest middle trace items when item headers themselves
		// exceed budget, recording the omitted count and boundary for pull paging.
		items := res.Turns[0].Items
		prefixEnd := 0
		for prefixEnd < len(items) && items[prefixEnd].Kind == "user" {
			prefixEnd++
		}
		suffixStart := len(items)
		if suffixStart > prefixEnd && items[suffixStart-1].Kind == "assistant" {
			suffixStart--
		}
		mid := items[prefixEnd:suffixStart]
		omitted := res.Turns[0].OmittedItems
		for len(mid) > 0 {
			drop := 1
			if len(mid) > 8 {
				drop = len(mid) / 2
			}
			mid = mid[drop:]
			omitted += drop
			rebuilt := make([]agentproto.TurnItem, 0, prefixEnd+len(mid)+(len(items)-suffixStart))
			rebuilt = append(rebuilt, items[:prefixEnd]...)
			rebuilt = append(rebuilt, mid...)
			rebuilt = append(rebuilt, items[suffixStart:]...)
			res.Turns[0].Items = rebuilt
			res.Turns[0].ItemsTruncated = true
			res.Turns[0].OmittedItems = omitted
			switch {
			case len(mid) > 0:
				res.Turns[0].OmittedBefore = mid[0].ID
			case suffixStart < len(items):
				res.Turns[0].OmittedBefore = items[suffixStart].ID
			default:
				res.Turns[0].OmittedBefore = ""
			}
			if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
				return
			}
		}

		// Phase 3: final prose fallback for tiny budgets (e.g. unit-test 4 KiB pages).
		for _, proseCap := range []int{16 * 1024, 4 * 1024, 1024, 256, 64} {
			shrinkTurnItemFields(res.Turns[0].Items, proseCap, min(32, proseCap/2), 2)
			if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
				return
			}
		}
	}

	// Phase 4: trim auxiliary diff/answered payloads if non-turn fields push over budget.
	for _, diffCap := range []int{16 * 1024, 4 * 1024, 0} {
		if len(res.TurnDiff) > diffCap {
			if diffCap == 0 {
				res.TurnDiff = ""
			} else {
				res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, diffCap)
			}
			if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
				return
			}
		}
	}
	if len(res.AnsweredInputs) > 8 {
		res.AnsweredInputs = res.AnsweredInputs[len(res.AnsweredInputs)-8:]
	}
}

func trimHydrateTurnsToBudget(sess agentproto.Session, activeTurnID string, turns []agentproto.HydrateTurn, budget int) ([]agentproto.HydrateTurn, bool) {
	if len(turns) == 0 || budget <= 0 {
		return turns, false
	}
	res := agentproto.HydrateResult{
		Session:      sess,
		Turns:        turns,
		ActiveTurnID: activeTurnID,
	}
	trimHydrateResultToBudget(&res, budget)
	return res.Turns, res.Truncated
}

func joinNonEmpty(parts []string, sep string) string {
	filtered := parts[:0:0]
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			filtered = append(filtered, p)
		}
	}
	return strings.Join(filtered, sep)
}

func durationFromMsPtrs(startMs, endMs *int64) int64 {
	if startMs == nil || endMs == nil || *endMs <= *startMs {
		return 0
	}
	return *endMs - *startMs
}

// TrimHydrateResultToBudget caps res within byte budget (0 drops turn budget checks).
func TrimHydrateResultToBudget(res *agentproto.HydrateResult, budget int) {
	trimHydrateResultToBudget(res, budget)
}

// TrimHydrateTurnsToBudget trims turns within byte budget, returning the sliced turns and truncation flag.
func TrimHydrateTurnsToBudget(sess agentproto.Session, activeTurnID string, turns []agentproto.HydrateTurn, budget int) ([]agentproto.HydrateTurn, bool) {
	return trimHydrateTurnsToBudget(sess, activeTurnID, turns, budget)
}

// DeriveSessionTitle extracts a normalized placeholder title from a user prompt.
func DeriveSessionTitle(prompt string) string {
	return deriveSessionTitle(prompt)
}

func deriveSessionTitle(prompt string) string {
	if ev, ok := agentproto.ParseSystemEventPrompt(prompt); ok {
		return capSessionTitle(strings.TrimSpace(ev.Title))
	}
	firstLine := prompt
	if idx := strings.IndexAny(firstLine, "\r\n"); idx >= 0 {
		firstLine = firstLine[:idx]
	}
	return capSessionTitle(strings.TrimSpace(firstLine))
}

// capSessionTitle trims a title to the shared rune budget and marks the cut.
// Placeholder titles and generated titles use the same limit.
func capSessionTitle(title string) string {
	if utf8.RuneCountInString(title) <= autoTitleMaxRunes {
		return title
	}
	runes := []rune(title)
	return strings.TrimSpace(string(runes[:autoTitleMaxRunes-1])) + "…"
}
