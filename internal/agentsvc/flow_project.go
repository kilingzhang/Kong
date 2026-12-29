//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/gitfacts"
)

// What a model reads of a project before it names one of its commands
// (docs/specs/workflows.md 4.5): the names that lie in its folder, the commands
// it has under a name, and the beginning of what it tells agents of itself.

const (
	// flowProjectNames bounds each list, flowProjectRead how much of a file is
	// looked at, flowProjectSays what is taken from the notes for agents,
	// flowProjectPaths how many files are counted into folders, and
	// flowProjectFolders about how many of those are named.
	flowProjectNames   = 60
	flowProjectRead    = 64 << 10
	flowProjectSays    = 3000
	flowProjectPaths   = 200_000
	flowProjectFolders = 120
)

var makeTarget = regexp.MustCompile(`(?m)^([A-Za-z0-9][A-Za-z0-9_./-]*)\s*:([^=]|$)`)

// flowProjectFacts says it for a project, "" for one that says nothing.
func flowProjectFacts(proj agentproto.Project) string {
	root := proj.RootPath
	var b strings.Builder
	list := func(title string, names []string) {
		if len(names) == 0 {
			return
		}
		more := ""
		if len(names) > flowProjectNames {
			names, more = names[:flowProjectNames], ", and more"
		}
		fmt.Fprintf(&b, "%s: %s%s\n", title, strings.Join(names, ", "), more)
	}
	list("In its folder", folderNames(root))
	var named []string
	for _, sc := range proj.Scripts {
		named = append(named, fmt.Sprintf("%s (%s)", sc.Command, sc.Name))
	}
	list("The person's own commands for it", named)
	for _, dir := range []string{"script", "scripts", "bin"} {
		var names []string
		for _, name := range folderNames(filepath.Join(root, dir)) {
			names = append(names, "./"+dir+"/"+name)
		}
		list("In "+dir, names)
	}
	var targets []string
	for _, m := range makeTarget.FindAllStringSubmatch(headOf(filepath.Join(root, "Makefile")), -1) {
		if name := "make " + m[1]; !slices.Contains(targets, name) {
			targets = append(targets, name)
		}
	}
	list("Its make targets", targets)
	list("Its package scripts", packageScripts(root))
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if text := strings.TrimSpace(headOf(filepath.Join(root, name))); text != "" {
			fmt.Fprintf(&b, "What it tells agents of itself (%s, its beginning):\n\"\"\"\n%s\n\"\"\"\n", name, agentproto.TruncateRunes(text, flowProjectSays))
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// folderNames are the names in a folder that are not hidden, folders with a
// slash.
func folderNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		switch name := e.Name(); {
		case strings.HasPrefix(name, "."):
		case e.IsDir():
			out = append(out, name+"/")
		default:
			out = append(out, name)
		}
	}
	return out
}

// headOf is the beginning of a file, "" where there is none.
func headOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, _ := io.ReadAll(io.LimitReader(f, flowProjectRead))
	return string(raw)
}

// packageScripts are the scripts of a package.json as they are called, each
// with what it does.
func packageScripts(root string) []string {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal([]byte(headOf(filepath.Join(root, "package.json"))), &pkg) != nil {
		return nil
	}
	run := "npm run "
	for _, lock := range []struct{ file, run string }{{"pnpm-lock.yaml", "pnpm "}, {"yarn.lock", "yarn "}, {"bun.lock", "bun run "}, {"bun.lockb", "bun run "}} {
		if _, err := os.Stat(filepath.Join(root, lock.file)); err == nil {
			run = lock.run
			break
		}
	}
	var out []string
	for name, does := range pkg.Scripts {
		out = append(out, fmt.Sprintf("%s%s (%s)", run, name, agentproto.TruncateRunes(does, 60)))
	}
	slices.Sort(out)
	return out
}

// flowProjectFiles says where the files of a project are, for a rule that is to
// tell them apart by their paths: its folders, the biggest ones opened, each
// with how many files of which endings lie in it. "" outside a repository.
func flowProjectFiles(ctx context.Context, root string) string {
	// An empty word is in every path.
	paths, err := gitfacts.FilesNamed(ctx, root, []string{""}, flowProjectPaths)
	if err != nil || len(paths) == 0 {
		return ""
	}
	type folder struct {
		path string // with a slash behind it, "" for the top
		in   []string
	}
	// split opens a folder into those in it, the files beside them staying.
	split := func(f folder) (out []folder, beside []string) {
		at := map[string]int{}
		for _, p := range f.in {
			name, _, deeper := strings.Cut(p[len(f.path):], "/")
			if !deeper {
				beside = append(beside, p)
				continue
			}
			i, ok := at[name]
			if !ok {
				i, at[name] = len(out), len(out)
				out = append(out, folder{path: f.path + name + "/"})
			}
			out[i].in = append(out[i].in, p)
		}
		return out, beside
	}
	bySize := func(a, b folder) int { return len(b.in) - len(a.in) }
	open := []folder{{in: paths}}
	var done []folder
	for len(open) > 0 {
		slices.SortStableFunc(open, bySize)
		f := open[0]
		inside, beside := split(f)
		room := flowProjectFolders - len(open) - len(done)
		if len(inside) == 0 || f.path != "" && (room <= 0 || len(f.in) < len(paths)/100) {
			done, open = append(done, f), open[1:]
			continue
		}
		// The small ones of a folder with many count as what lies beside them.
		slices.SortStableFunc(inside, bySize)
		for len(inside) > max(room, 1) {
			beside = append(beside, inside[len(inside)-1].in...)
			inside = inside[:len(inside)-1]
		}
		if open = append(open[1:], inside...); len(beside) > 0 {
			done = append(done, folder{path: f.path, in: beside})
		}
	}
	slices.SortFunc(done, func(a, b folder) int { return cmp.Compare(a.path, b.path) })
	var b strings.Builder
	for _, f := range done {
		count := map[string]int{}
		for _, p := range f.in {
			count[cmp.Or(filepath.Ext(p), filepath.Base(p))]++
		}
		ends := slices.SortedFunc(maps.Keys(count), func(a, b string) int {
			return cmp.Or(count[b]-count[a], cmp.Compare(a, b))
		})
		fmt.Fprintf(&b, "%s: %d files, %s\n", cmp.Or(f.path, "at the top"), len(f.in), strings.Join(ends[:min(3, len(ends))], " "))
	}
	return strings.TrimSpace(b.String())
}
