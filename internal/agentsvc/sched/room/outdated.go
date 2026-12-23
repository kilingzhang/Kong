//go:build !ios && !android

package room

import (
	"regexp"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// A check that failed is often run again in another form once it is fixed:
// "python3 -m unittest -v", then "python3 -m unittest | tail -3". The first
// failure no longer says anything then, whether the second run passed,
// failed, or hides how it came out (docs/specs/hive.md 4.6).

// checksOn are the checks recorded on a task, or on the whole in the final
// review (task empty).
func (s *State) checksOn(task string) []agentproto.RoomCheck {
	if task == "" {
		return slices.Clone(s.checks)
	}
	t, _ := s.task(task)
	return slices.Clone(t.Checks)
}

// checksIn are the checks on a task among records about to be committed.
func checksIn(recs []agentproto.RoomRecord, task string) []agentproto.RoomCheck {
	var out []agentproto.RoomCheck
	for _, r := range recs {
		if r.Check != nil && r.Check.Task == task {
			out = append(out, *r.Check)
		}
	}
	return out
}

// outdatedChecks marks the failures among checks that no longer stand now
// that run ran. unclear is a run that hides how it came out.
func outdatedChecks(checks []agentproto.RoomCheck, run agentproto.RoomCheck, unclear bool) []agentproto.RoomCheck {
	var out []agentproto.RoomCheck
	for _, c := range agentproto.LatestChecks(checks) {
		same := c.Command == run.Command
		if c.Passed || same && !unclear || !same && !coversCheck(run.Command, c.Command) {
			continue
		}
		out = append(out, agentproto.RoomCheck{Task: run.Task, Member: run.Member, Command: c.Command, Outdated: true, AtMs: run.AtMs})
	}
	return out
}

func failed(c agentproto.RoomCheck) bool { return !c.Passed && !c.Outdated }

// targetRE is a word of a check that narrows it to a file, folder, package,
// or test, and not another check of the same tool, as test is in "make test".
var targetRE = regexp.MustCompile(`[/.:_A-Z]`)

// everything is the target of a run on the whole project.
const everything = "./..."

// coversCheck reports whether running later checks at least what earlier
// did: the same words but for flags and redirects, or earlier's without what
// narrowed it.
func coversCheck(later, earlier string) bool {
	parts := []string{later}
	if !strings.HasPrefix(later, "cd ") {
		parts = append(parts, strings.Split(later, " && ")...)
	}
	e := checkWords(earlier)
	return slices.ContainsFunc(parts, func(part string) bool {
		l := checkWords(part)
		for _, w := range l {
			if w != everything && !slices.Contains(e, w) {
				return false
			}
		}
		for _, w := range e {
			if !slices.Contains(l, w) && (w == everything || !targetRE.MatchString(w)) {
				return false
			}
		}
		return true
	})
}

func checkWords(cmd string) []string {
	return slices.DeleteFunc(strings.Fields(cmd), func(w string) bool {
		return strings.HasPrefix(w, "-") || strings.ContainsAny(w, "<>")
	})
}
