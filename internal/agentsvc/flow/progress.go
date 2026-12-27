//go:build !ios && !android

package flow

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
)

// Sign is what stands open after a round, as one short word: the same open
// findings give the same sign, in whatever order they came. A flow that
// shows a sign it showed before stands where it stood before, which is no
// progress (docs/specs/workflows.md 6.2).
func Sign(findings []agentproto.FlowFinding) string {
	var keys []string
	for _, f := range findings {
		if f.Remark {
			continue
		}
		keys = append(keys, orText(f.Key, Digest(f.Text)))
	}
	if len(keys) == 0 {
		return ""
	}
	slices.Sort(keys)
	return short(strings.Join(slices.Compact(keys), "\n"))
}

func short(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

var (
	failLine = regexp.MustCompile(`(?i)\b(fail(ed|ure|s)?|errors?|panic|fatal|not ok|undefined|cannot|exception|traceback|assert(ion)?)\b|✗|✘|×`)
	// What differs from run to run without meaning anything: times, sizes,
	// addresses, temporary folders, line and column numbers.
	noise = regexp.MustCompile(`0x[0-9a-fA-F]+|\b[0-9a-fA-F]{12,}\b|\d+(\.\d+)?\s?(ns|µs|us|ms|s|m|h|KB|MB|GB|B|%)\b|\d+`)
	tmp   = regexp.MustCompile(`(/private)?/(tmp|var/folders)/[^\s:"']+`)
	space = regexp.MustCompile(`\s+`)
)

// Digest tells one failure from another by what it says, not by how a
// command worded it this time: only the lines that speak of a failure
// count, without their numbers, times, and temporary paths.
func Digest(output string) string {
	clean := func(line string) string {
		line = tmp.ReplaceAllString(line, "<tmp>")
		line = noise.ReplaceAllString(line, "#")
		return strings.TrimSpace(space.ReplaceAllString(line, " "))
	}
	var lines, all []string
	for line := range strings.Lines(output) {
		c := clean(line)
		if c == "" {
			continue
		}
		all = append(all, c)
		if failLine.MatchString(line) {
			lines = append(lines, c)
		}
	}
	if len(lines) == 0 {
		// Nothing speaks of a failure: the end of the output stands for it.
		lines = all[max(0, len(all)-5):]
	}
	slices.Sort(lines)
	return short(strings.Join(slices.Compact(lines), "\n"))
}

// FactFinding is the finding of a condition that does not hold.
func FactFinding(node agentproto.FlowNode, cond int, f agentproto.FlowFact) agentproto.FlowFinding {
	text := "A condition does not hold."
	if cond >= 0 && cond < len(node.Holds) {
		c := node.Holds[cond]
		switch {
		case c.Words != "":
			text = c.Words + ": does not hold."
		case c.Command != "":
			text = "`" + c.Command + "` fails."
		}
	}
	return agentproto.FlowFinding{
		Key:    "fact:" + node.ID + ":" + strconv.Itoa(cond) + ":" + Digest(f.Output),
		Node:   node.ID,
		Text:   text,
		Output: f.Output,
		Fact:   true,
		Cond:   cond,
	}
}
