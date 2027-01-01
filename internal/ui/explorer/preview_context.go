package explorer

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"kong/internal/client/previewfs"
	"kong/internal/ui/kit"
)

const (
	agentContextMaxFiles = 30
	agentContextMaxBytes = 1 * 1024 * 1024
	skillResourceMax     = 80
	skillResourceDepth   = 2
	// skillResourceReadParallel bounds the reads in flight while a skill
	// folder's token counts are estimated.
	skillResourceReadParallel = 4
)

// agentContextPreview is the instruction stack an agent reads for a
// project: the file opened and the @ files it pulls in, with their size
// and the sections repeated across them.
type agentContextPreview struct {
	RootPath          string
	Files             []agentContextFile
	Missing           []string
	DuplicateSections []string
	TotalTokens       int
}

type agentContextFile struct {
	Path        string
	DisplayPath string
	Tokens      int
	Headings    []string
	Root        bool
}

var agentContextRefPattern = regexp.MustCompile(`(?:^|[\s(\[{])@([~./A-Za-z0-9_-][A-Za-z0-9_./-]*)`)
var skillRefPattern = regexp.MustCompile(`(?:^|[\s` + "`" + `"'\\(])((?:references|scripts|assets)/[A-Za-z0-9_./-]+)`)

func isAgentInstructionFile(path string) bool {
	switch strings.ToLower(kit.RemotePathBase(path)) {
	case "agents.md", "agent.md", "claude.md", "gemini.md":
		return true
	}
	return false
}

func parseAgentContextPreviewFS(pfs previewfs.FS, path, text string) *agentContextPreview {
	if !isAgentInstructionFile(path) {
		return nil
	}
	ctx := &agentContextPreview{RootPath: path}
	seen := make(map[string]bool)
	headingCount := make(map[string]int)
	headingLabel := make(map[string]string)

	// The root's text is already loaded and each @ file was checked by
	// resolveAgentRefFS, so the only request per file is the read itself.
	var addFile func(p string, root bool, depth int)
	addFile = func(p string, root bool, depth int) {
		if p == "" || depth > 5 || len(ctx.Files) >= agentContextMaxFiles {
			return
		}
		abs := ""
		if tgt, ok := kit.ParseFilePreviewTargetWithExists(p, "", nil); ok {
			abs = tgt.Path
		} else {
			var err error
			abs, err = filepath.Abs(p)
			if err != nil {
				return
			}
		}
		if seen[abs] {
			return
		}
		body := text
		if root {
			if len(text) > agentContextMaxBytes {
				return
			}
		} else {
			data, err := pfs.ReadFile(abs, agentContextMaxBytes)
			if err != nil {
				return
			}
			body = string(data)
		}
		seen[abs] = true
		display := strings.ReplaceAll(kit.RemotePathBase(abs), "\\", "/")
		if !root {
			if rel, ok := previewfs.RemoteRelativeSlashPath(kit.RemotePathDir(path), abs); ok {
				display = rel
			} else if rel, err := filepath.Rel(kit.RemotePathDir(path), abs); err == nil {
				display = filepath.ToSlash(rel)
			}
		} else {
			display = strings.ReplaceAll(kit.RemotePathBase(path), "\\", "/")
		}
		entry := agentContextFile{
			Path:        abs,
			DisplayPath: display,
			Tokens:      estimateTextTokens(body),
			Headings:    collectMarkdownHeadings(body),
			Root:        root,
		}
		ctx.Files = append(ctx.Files, entry)
		ctx.TotalTokens += entry.Tokens
		for _, h := range entry.Headings {
			key := strings.ToLower(strings.TrimSpace(h))
			if len([]rune(key)) < 4 {
				continue
			}
			headingCount[key]++
			headingLabel[key] = strings.TrimSpace(h)
		}
		for _, ref := range collectAgentRefs(body) {
			resolved := resolveAgentRefFS(pfs, kit.RemotePathDir(abs), ref)
			if resolved == "" {
				if !containsString(ctx.Missing, ref) {
					ctx.Missing = append(ctx.Missing, ref)
				}
				continue
			}
			addFile(resolved, false, depth+1)
		}
	}
	addFile(path, true, 0)
	for key, count := range headingCount {
		if count > 1 {
			ctx.DuplicateSections = append(ctx.DuplicateSections, headingLabel[key])
		}
	}
	sort.Strings(ctx.DuplicateSections)
	return ctx
}

func collectAgentRefs(text string) []string {
	matches := agentContextRefPattern.FindAllStringSubmatch(text, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		ref := strings.TrimRight(m[1], ".,;:!?)]}\"'")
		if ref == "" || strings.Contains(ref, "://") {
			continue
		}
		if !strings.ContainsAny(ref, "./~") {
			continue
		}
		if !strings.Contains(ref, "/") && !isTokenizablePreviewPath(ref) &&
			!strings.EqualFold(kit.RemotePathExt(ref), ".mdc") {
			continue
		}
		if !containsString(out, ref) {
			out = append(out, ref)
		}
	}
	return out
}

func resolveAgentRefFS(pfs previewfs.FS, dir, ref string) string {
	var p string
	if tgt, ok := kit.ParseFilePreviewTargetWithExists(ref, "", nil); ok {
		p = tgt.Path
	} else {
		expanded := kit.ExpandHomePath(ref)
		if expanded != ref {
			p = kit.CleanRemoteOrLocalPath(expanded)
		} else {
			p = kit.CleanRemoteOrLocalPath(previewfs.JoinRemotePath(dir, strings.TrimSpace(ref)))
		}
	}
	info, err := pfs.Stat(p)
	if err != nil || !info.Exists || info.IsDir || info.Size > agentContextMaxBytes {
		return ""
	}
	return p
}

func collectMarkdownHeadings(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "## ") && !strings.HasPrefix(trimmed, "### ") {
			continue
		}
		h := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		if h != "" && !containsString(out, h) {
			out = append(out, h)
		}
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// scanSkillPackage lists the files that make up a skill directory and
// finds resources the SKILL.md names but that are not there.
func scanSkillPackage(pfs previewfs.FS, skillPath, body string) (resources []skillResource, missing []string, totalTokens int) {
	root := kit.RemotePathDir(skillPath)
	existing := make(map[string]bool)
	referenced := make(map[string]bool)
	for _, m := range skillRefPattern.FindAllStringSubmatch(body, -1) {
		if len(m) >= 2 {
			referenced[strings.ReplaceAll(strings.TrimRight(m[1], ".,;:!?)]}\"'"), "\\", "/")] = true
		}
	}

	var tokenize []int
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > skillResourceDepth || len(resources) >= skillResourceMax {
			return
		}
		entries, err := pfs.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if len(resources) >= skillResourceMax {
				return
			}
			name := entry.Name
			if strings.HasPrefix(name, ".") {
				continue
			}
			abs := previewfs.JoinRemotePath(dir, name)
			if entry.IsSymlink {
				continue
			}
			if entry.IsDir {
				walk(abs, depth+1)
				continue
			}
			rel, ok := previewfs.RemoteRelativeSlashPath(root, abs)
			if !ok {
				continue
			}
			if rel == "SKILL.md" {
				continue
			}
			res := skillResource{
				RelPath:    rel,
				AbsPath:    abs,
				Size:       entry.Size,
				Referenced: referenced[rel],
			}
			if entry.Size <= agentContextMaxBytes && isTokenizablePreviewPath(abs) {
				tokenize = append(tokenize, len(resources))
			}
			existing[rel] = true
			resources = append(resources, res)
		}
	}
	walk(root, 0)
	// On a remote host every read is a round trip, so count tokens for
	// several files at once rather than one after another.
	sem := make(chan struct{}, skillResourceReadParallel)
	var wg sync.WaitGroup
	for _, i := range tokenize {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if data, err := pfs.ReadFile(resources[i].AbsPath, agentContextMaxBytes); err == nil {
				resources[i].Tokens = estimateTextTokens(string(data))
			}
		}()
	}
	wg.Wait()
	for _, res := range resources {
		totalTokens += res.Tokens
	}
	for ref := range referenced {
		if existing[ref] {
			continue
		}
		// The walk lists plain files only, so a folder or a symlinked file it
		// skipped may still exist. Ask the filesystem before calling the
		// reference missing, so a failed listing never turns into a warning
		// about a file that is actually there.
		if info, err := pfs.Stat(kit.CleanRemoteOrLocalPath(previewfs.JoinRemotePath(root, ref))); err == nil && info.Exists {
			continue
		}
		missing = append(missing, ref)
	}
	sort.Slice(resources, func(i, j int) bool {
		if resources[i].Referenced != resources[j].Referenced {
			return resources[i].Referenced
		}
		return resources[i].RelPath < resources[j].RelPath
	})
	sort.Strings(missing)
	totalTokens += estimateTextTokens(body)
	return resources, missing, totalTokens
}

func isTokenizablePreviewPath(path string) bool {
	switch strings.ToLower(kit.RemotePathExt(path)) {
	case ".md", ".markdown", ".mdx", ".txt", ".go", ".py", ".js", ".ts", ".tsx", ".jsx",
		".swift", ".rs", ".zig", ".sh", ".bash", ".zsh", ".json", ".jsonl", ".yaml", ".yml",
		".toml", ".csv", ".html", ".css", ".sql":
		return true
	}
	return false
}
