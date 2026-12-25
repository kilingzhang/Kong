package explorer

import (
	"context"
	"strings"
	"time"

	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// knownGitTrees bounds the projects whose Git marks a new tab shows at once.
const knownGitTrees = 32

type explorerGitState struct {
	explorerGitMarks
	loading     bool
	loaded      bool
	onlyChanged bool
	// outdated marks are asked for again, and stay until the answer is there.
	outdated bool
	// unanswered is set while the computer could not be asked.
	unanswered bool
	asked      time.Time
	root       string
	gen        uint64
	rev        uint64
}

// explorerGitMarks is what Git says about the files of a tree.
type explorerGitMarks struct {
	repoRoot string
	branch   string
	files    map[string]string
	dirDirty map[string]bool
}

func normalizeExplorerGitStatus(raw string) string {
	s := strings.TrimSpace(raw)
	switch s {
	case "?", "??", "U":
		return "U"
	case "A":
		return "A"
	case "D":
		return "D"
	case "R":
		return "R"
	case "M", "T", "MM":
		return "M"
	}
	if strings.Contains(s, "U") {
		return "U"
	}
	if strings.Contains(s, "A") {
		return "A"
	}
	if strings.Contains(s, "D") {
		return "D"
	}
	if strings.Contains(s, "R") {
		return "R"
	}
	if s != "" {
		return "M"
	}
	return ""
}

// ensureGitInfo shows the Git marks of the tree below root: those known at
// once, and the computer's answer behind them.
func (ep *explorerPane) ensureGitInfo(ex *Controller, root string) {
	server := kit.NormalizeServerID(ep.serverID)
	if root == "" || !ex.host.HasControlBackendFor(server) {
		return
	}
	at := pathAt{server, root}
	if ep.git.root != root {
		ep.git = explorerGitState{root: root, gen: ep.git.gen + 1, rev: ep.git.rev + 1, onlyChanged: ep.git.onlyChanged}
		ep.git.explorerGitMarks = ex.knownGit[at]
	}
	if ep.git.loading || ep.git.loaded && !ep.git.outdated {
		return
	}
	ep.git.loading, ep.git.outdated = true, false
	ep.git.asked = time.Now()
	gen, gitGen := ep.gen, ep.git.gen
	ex.offMain(func() func() {
		var out kongrpc.FSGitInfoOutput
		err := ex.host.CallServerNode(context.Background(), server, "fs.git_info", kongrpc.FSGitInfoInput{Path: root}, &out)
		var marks explorerGitMarks
		if err == nil {
			marks = readGitMarks(out)
		}
		return func() {
			if ep.gen != gen || ep.git.gen != gitGen {
				return
			}
			ep.git.loading, ep.git.loaded = false, true
			// Without an answer, the marks are the last ones known.
			ep.git.unanswered = err != nil
			if err == nil {
				ep.git.explorerGitMarks = marks
				ex.keepGitMarks(at, marks)
				if len(marks.files) == 0 {
					ep.git.onlyChanged = false
				}
			}
			ep.git.rev++
			ex.host.InvalidateAllWindows()
		}
	})
}

func (ex *Controller) keepGitMarks(at pathAt, marks explorerGitMarks) {
	if _, known := ex.knownGit[at]; !known && len(ex.knownGit) >= knownGitTrees {
		for other := range ex.knownGit {
			delete(ex.knownGit, other)
			break
		}
	}
	ex.knownGit[at] = marks
}

func readGitMarks(out kongrpc.FSGitInfoOutput) explorerGitMarks {
	if !out.IsRepo || out.Root == "" {
		return explorerGitMarks{}
	}
	marks := explorerGitMarks{
		repoRoot: out.Root,
		branch:   strings.TrimSpace(out.Branch),
		files:    make(map[string]string, len(out.Files)),
		dirDirty: make(map[string]bool, len(out.Files)*2),
	}
	for rel, rawSt := range out.Files {
		normRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"), "./")
		st := normalizeExplorerGitStatus(rawSt)
		if normRel == "" || st == "" {
			continue
		}
		marks.files[normRel] = st
		cur := normRel
		for {
			idx := strings.LastIndexByte(cur, '/')
			if idx <= 0 {
				marks.dirDirty[""] = true
				break
			}
			cur = cur[:idx]
			marks.dirDirty[cur] = true
		}
	}
	return marks
}

func (ep *explorerPane) gitEntryStatus(entryPath string, isDir bool) (status string, dirDirty bool) {
	if ep == nil || ep.git.repoRoot == "" {
		return "", false
	}
	slashRel, ok := previewfs.RemoteRelativeSlashPath(ep.git.repoRoot, entryPath)
	if !ok {
		return "", false
	}
	if isDir {
		return "", ep.git.dirDirty[slashRel]
	}
	return ep.git.files[slashRel], false
}
