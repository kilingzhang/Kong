package creation

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"kong/internal/kongproto"
	"slices"
	"sort"
	"strings"
)

func splitLinesPreserve(s string) []string {
	if s == "" {
		return nil
	}
	// Strip trailing single newline for line operations, tracking presence cleanly.
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func joinLines(lines []string, trailingNewline bool) string {
	if len(lines) == 0 {
		return ""
	}
	out := strings.Join(lines, "\n")
	if trailingNewline {
		out += "\n"
	}
	return out
}

type linePair struct {
	oldIdx int
	newIdx int
}

// lcsPairs computes Myers / LCS line matching between a and b.
// For creation Go/JSON source files (typically a few thousand lines), banded/exact LCS is fast and deterministic.
func lcsPairs(a, b []string) []linePair {
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return nil
	}
	// Trim common prefix and suffix first so large files with localized edits remain O(edited^2).
	prefix := 0
	for prefix < n && prefix < m && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && a[n-1-suffix] == b[m-1-suffix] {
		suffix++
	}

	pairs := make([]linePair, 0, n)
	for i := 0; i < prefix; i++ {
		pairs = append(pairs, linePair{oldIdx: i, newIdx: i})
	}

	an := n - prefix - suffix
	bm := m - prefix - suffix
	if an > 0 && bm > 0 {
		// Fall back safely if middle diff region is huge.
		if an*bm > 4_000_000 {
			for i := 0; i < suffix; i++ {
				pairs = append(pairs, linePair{oldIdx: n - suffix + i, newIdx: m - suffix + i})
			}
			return pairs
		}
		dp := make([]int, (an+1)*(bm+1))
		stride := bm + 1
		for i := an - 1; i >= 0; i-- {
			row := i * stride
			nextRow := (i + 1) * stride
			ai := a[prefix+i]
			for j := bm - 1; j >= 0; j-- {
				if ai == b[prefix+j] {
					dp[row+j] = dp[nextRow+j+1] + 1
				} else {
					down := dp[nextRow+j]
					right := dp[row+j+1]
					if down >= right {
						dp[row+j] = down
					} else {
						dp[row+j] = right
					}
				}
			}
		}
		i, j := 0, 0
		for i < an && j < bm {
			if a[prefix+i] == b[prefix+j] {
				pairs = append(pairs, linePair{oldIdx: prefix + i, newIdx: prefix + j})
				i++
				j++
			} else if dp[(i+1)*stride+j] >= dp[i*stride+j+1] {
				i++
			} else {
				j++
			}
		}
	}

	for i := 0; i < suffix; i++ {
		pairs = append(pairs, linePair{oldIdx: n - suffix + i, newIdx: m - suffix + i})
	}
	return pairs
}

type patchHunk struct {
	baseStart int
	baseEnd   int
	repl      []string
}

func extractHunks(base, target []string) []patchHunk {
	pairs := lcsPairs(base, target)
	var hunks []patchHunk
	bi, ti := 0, 0
	for _, p := range pairs {
		if bi < p.oldIdx || ti < p.newIdx {
			hunks = append(hunks, patchHunk{
				baseStart: bi,
				baseEnd:   p.oldIdx,
				repl:      append([]string(nil), target[ti:p.newIdx]...),
			})
		}
		bi = p.oldIdx + 1
		ti = p.newIdx + 1
	}
	if bi < len(base) || ti < len(target) {
		hunks = append(hunks, patchHunk{
			baseStart: bi,
			baseEnd:   len(base),
			repl:      append([]string(nil), target[ti:]...),
		})
	}
	return hunks
}

func hunksOverlapOrTouch(a, b patchHunk) bool {
	// Two pure insertions at the exact same base index also interact.
	if a.baseStart == a.baseEnd && b.baseStart == b.baseEnd {
		return a.baseStart == b.baseStart
	}
	// Pure insertion strictly inside [start, end) or at boundaries touches.
	if a.baseStart == a.baseEnd {
		return a.baseStart >= b.baseStart && a.baseStart <= b.baseEnd
	}
	if b.baseStart == b.baseEnd {
		return b.baseStart >= a.baseStart && b.baseStart <= a.baseEnd
	}
	return a.baseStart < b.baseEnd && b.baseStart < a.baseEnd
}

// Merge3 performs pure-Go three-way line merging of (base, ours, theirs).
// When conflicting hunks appear, Merge3 sets clean=false and populates structured Conflicts
// without ever writing conflict markers into merged.
func Merge3(base, ours, theirs string) (merged string, clean bool, conflicts []kongproto.ConflictHunk) {
	if ours == theirs {
		return ours, true, nil
	}
	if base == ours {
		return theirs, true, nil
	}
	if base == theirs {
		return ours, true, nil
	}
	baseLines := splitLinesPreserve(base)
	oursLines := splitLinesPreserve(ours)
	theirsLines := splitLinesPreserve(theirs)

	oursHunks := extractHunks(baseLines, oursLines)
	theirsHunks := extractHunks(baseLines, theirsLines)

	var out []string
	basePos := 0
	oi, ti := 0, 0
	clean = true
	trailingNL := strings.HasSuffix(ours, "\n") || strings.HasSuffix(theirs, "\n")

	for oi < len(oursHunks) || ti < len(theirsHunks) {
		if oi < len(oursHunks) && ti < len(theirsHunks) {
			oh := oursHunks[oi]
			th := theirsHunks[ti]
			if !hunksOverlapOrTouch(oh, th) {
				if oh.baseStart < th.baseStart || (oh.baseStart == th.baseStart && oh.baseEnd < th.baseEnd) {
					out = append(out, baseLines[basePos:oh.baseStart]...)
					out = append(out, oh.repl...)
					basePos = oh.baseEnd
					oi++
				} else {
					out = append(out, baseLines[basePos:th.baseStart]...)
					out = append(out, th.repl...)
					basePos = th.baseEnd
					ti++
				}
				continue
			}

			// Overlapping cluster: expand both iterators across transitive overlaps.
			cStart := min(oh.baseStart, th.baseStart)
			cEnd := max(oh.baseEnd, th.baseEnd)
			oiEnd := oi + 1
			tiEnd := ti + 1
			for {
				extended := false
				for oiEnd < len(oursHunks) && oursHunks[oiEnd].baseStart <= cEnd {
					cEnd = max(cEnd, oursHunks[oiEnd].baseEnd)
					oiEnd++
					extended = true
				}
				for tiEnd < len(theirsHunks) && theirsHunks[tiEnd].baseStart <= cEnd {
					cEnd = max(cEnd, theirsHunks[tiEnd].baseEnd)
					tiEnd++
					extended = true
				}
				if !extended {
					break
				}
			}

			oursCluster := reconstructSlice(baseLines, cStart, cEnd, oursHunks[oi:oiEnd])
			theirsCluster := reconstructSlice(baseLines, cStart, cEnd, theirsHunks[ti:tiEnd])
			out = append(out, baseLines[basePos:cStart]...)
			if slices.Equal(oursCluster, theirsCluster) {
				out = append(out, oursCluster...)
			} else {
				clean = false
				conflicts = append(conflicts, kongproto.ConflictHunk{
					BaseStartLine: cStart + 1,
					BaseLines:     append([]string(nil), baseLines[cStart:cEnd]...),
					OursLines:     oursCluster,
					TheirsLines:   theirsCluster,
				})
				// Keep base lines in merged preview; caller never writes conflict markers to repo.
				out = append(out, baseLines[cStart:cEnd]...)
			}
			basePos = cEnd
			oi = oiEnd
			ti = tiEnd
			continue
		}
		if oi < len(oursHunks) {
			oh := oursHunks[oi]
			out = append(out, baseLines[basePos:oh.baseStart]...)
			out = append(out, oh.repl...)
			basePos = oh.baseEnd
			oi++
			continue
		}
		th := theirsHunks[ti]
		out = append(out, baseLines[basePos:th.baseStart]...)
		out = append(out, th.repl...)
		basePos = th.baseEnd
		ti++
	}
	out = append(out, baseLines[basePos:]...)
	return joinLines(out, trailingNL), clean, conflicts
}

func reconstructSlice(base []string, start, end int, hunks []patchHunk) []string {
	var out []string
	pos := start
	for _, h := range hunks {
		if h.baseStart > pos {
			out = append(out, base[pos:h.baseStart]...)
		}
		out = append(out, h.repl...)
		pos = h.baseEnd
	}
	if pos < end {
		out = append(out, base[pos:end]...)
	}
	return out
}

// UnifiedDiff formats a standard git-compatible unified diff for one file.
func UnifiedDiff(relPath, oldText, newText string) string {
	if oldText == newText {
		return ""
	}
	oldLines := splitLinesPreserve(oldText)
	newLines := splitLinesPreserve(newText)
	hunks := extractHunks(oldLines, newLines)
	if len(hunks) == 0 {
		return ""
	}

	const ctx = 3
	type viewGroup struct {
		startHunk int
		endHunk   int
	}
	var groups []viewGroup
	curStart := 0
	for i := 1; i < len(hunks); i++ {
		prevEnd := hunks[i-1].baseEnd
		if hunks[i].baseStart-prevEnd <= 2*ctx {
			continue
		}
		groups = append(groups, viewGroup{startHunk: curStart, endHunk: i})
		curStart = i
	}
	groups = append(groups, viewGroup{startHunk: curStart, endHunk: len(hunks)})

	oldName := "a/" + relPath
	newName := "b/" + relPath
	if oldText == "" {
		oldName = "/dev/null"
	}
	if newText == "" {
		newName = "/dev/null"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", oldName, newName)

	// Map hunks to newLines positions sequentially.
	deltaOffset := 0
	hunkNewStart := make([]int, len(hunks))
	for i, h := range hunks {
		hunkNewStart[i] = h.baseStart + deltaOffset
		deltaOffset += len(h.repl) - (h.baseEnd - h.baseStart)
	}

	for _, g := range groups {
		first := hunks[g.startHunk]
		last := hunks[g.endHunk-1]
		oStart := max(0, first.baseStart-ctx)
		oEnd := min(len(oldLines), last.baseEnd+ctx)
		nStart := max(0, hunkNewStart[g.startHunk]-(first.baseStart-oStart))

		var body []string
		oCur := oStart
		for hi := g.startHunk; hi < g.endHunk; hi++ {
			h := hunks[hi]
			for oCur < h.baseStart {
				body = append(body, " "+oldLines[oCur])
				oCur++
			}
			for _, dl := range oldLines[h.baseStart:h.baseEnd] {
				body = append(body, "-"+dl)
			}
			for _, il := range h.repl {
				body = append(body, "+"+il)
			}
			oCur = h.baseEnd
		}
		for oCur < oEnd {
			body = append(body, " "+oldLines[oCur])
			oCur++
		}

		oCount := oEnd - oStart
		nCount := 0
		for _, line := range body {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "+") {
				nCount++
			}
		}
		oHdr := oStart + 1
		if oCount == 0 {
			oHdr = oStart
		}
		nHdr := nStart + 1
		if nCount == 0 {
			nHdr = nStart
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oHdr, oCount, nHdr, nCount)
		for _, line := range body {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// ComputePatchID returns a stable SHA-256 fingerprint across sorted path diffs.
func ComputePatchID(deltas []kongproto.FileDelta) string {
	sorted := append([]kongproto.FileDelta(nil), deltas...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	h := sha256.New()
	for _, d := range sorted {
		fmt.Fprintf(h, "%s\x00%v\x00%s\x00%s\n", d.Path, d.Deleted, d.TargetSHA256, d.Diff)
	}
	return hex.EncodeToString(h.Sum(nil))
}
