//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/gitfacts"
)

// What a rule takes the words for (docs/specs/workflows.md 3.6). "The network
// code" is a folder in one project and three in the next, and a rule that looks
// for the wrong one is silent about it: it never holds. So Kong works a rule out
// for every file of the project, and says which ones it looks at.

const (
	// flowPicksAtOnce files are asked of a rule in one go, which keeps within the
	// time a rule may take, and flowPicksShown places name where they lie.
	flowPicksAtOnce = 400
	flowPicksShown  = 3
	// flowPicksNowhere is a path no rule about files speaks of.
	flowPicksNowhere = "\x01/\x01"
)

// flowPathRule finds what a rule tells paths apart with. One without counts
// files or lines, whichever they are.
var flowPathRule = regexp.MustCompile(`\.(?:test|match|search|includes|startsWith|endsWith|indexOf)\(`)

// flowPicks says which files of a project make a difference to a rule, nil when
// it does not tell files apart, or that cannot be told.
func (s *Service) flowPicks(ctx context.Context, projectID, rule string) *agentproto.FlowPicks {
	engine := s.FlowEngine()
	proj, ok := s.store.FindProject(projectID)
	if !ok || engine == nil || !flowPathRule.MatchString(rule) || !strings.Contains(rule, "files") && !strings.Contains(rule, "changes") {
		return nil
	}
	paths, err := gitfacts.FilesNamed(ctx, proj.RootPath, []string{""}, flowProjectPaths)
	if err != nil || len(paths) == 0 {
		return nil
	}
	// A list counts by how long it is: the files in it always differ.
	code := `((all) => {
const one = (files, changes) => (` + rule + `
);
const of = (f) => { const got = one([f], [{path: f, added: 1, removed: 0, new: false}]); return Array.isArray(got) ? got.length : got; };
const nowhere = of(item);
return all.filter((f) => of(f) !== nowhere);
})(files)`
	var picked []string
	for part := range slices.Chunk(paths, flowPicksAtOnce) {
		got, err := engine.RuleGives(ctx, code, map[string]any{"files": part, "item": flowPicksNowhere})
		list, isList := got.([]any)
		if err != nil || !isList {
			return nil
		}
		for _, p := range list {
			if path, ok := p.(string); ok {
				picked = append(picked, path)
			}
		}
	}
	places, more := flowPickedAt(picked, paths)
	return &agentproto.FlowPicks{Project: proj.Name, Files: len(picked), Places: places, More: more}
}

// flowPickedAt names where files of a project lie: the folders a rule takes whole,
// or nearly, and else what it takes in them, the most first. more says that there
// are others.
func flowPickedAt(picked, all []string) (places []string, more bool) {
	type place struct {
		path string // a folder has a slash behind it
		in   []string
	}
	inside := func(f place) []place {
		at := map[string]int{}
		var out []place
		for _, p := range f.in {
			name, _, deeper := strings.Cut(p[len(f.path):], "/")
			if name = f.path + name; deeper {
				name += "/"
			}
			i, ok := at[name]
			if !ok {
				i, at[name] = len(out), len(out)
				out = append(out, place{path: name})
			}
			out[i].in = append(out[i].in, p)
		}
		return out
	}
	whole := func(f place) bool {
		if !strings.HasSuffix(f.path, "/") {
			return true
		}
		has := 0
		for _, p := range all {
			if strings.HasPrefix(p, f.path) {
				has++
			}
		}
		return len(f.in)*10 >= has*9
	}
	var at []place
	for open := inside(place{in: picked}); len(open) > 0; {
		f := open[0]
		if open = open[1:]; whole(f) {
			at = append(at, f)
		} else {
			open = append(open, inside(f)...)
		}
	}
	slices.SortFunc(at, func(a, b place) int {
		return cmp.Or(cmp.Compare(len(b.in), len(a.in)), cmp.Compare(a.path, b.path))
	})
	for _, p := range at[:min(len(at), flowPicksShown)] {
		places = append(places, p.path)
	}
	return places, len(at) > flowPicksShown
}

// TryFlow says what a rule or a script would do, and of a rule which files of
// the project it looks at.
func (s *Service) TryFlow(ctx context.Context, in agentproto.FlowTry) (agentproto.FlowTried, error) {
	out, err := s.FlowEngine().Try(ctx, in)
	if err == nil && strings.TrimSpace(in.Rule) != "" {
		out.Picks = s.flowPicks(ctx, in.ProjectID, in.Rule)
	}
	return out, err
}
