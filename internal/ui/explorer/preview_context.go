package explorer

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"kong/locales"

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
	walk := func(dir string, depth int) {}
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

func (ex *Controller) openPreviewFileFromCard(c *ui.Context, blockID string, fp *filePreviewPane, path string) {
	if fp == nil || path == "" || path == fp.path {
		return
	}
	ex.followPreviewLink(blockID, fp, kit.FilePreviewTarget{Path: path})
	if c != nil {
		c.Services().Invalidate()
	}
}

func (ex *Controller) renderSkillResources(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane, fm *markdownFrontMatter) {
	if len(fm.Resources) == 0 && len(fm.MissingRefs) == 0 {
		return
	}
	ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx.FilePreviewSkillResources()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine()
		if fm.FolderTokens > 0 {
			ui.Text(c, tx.FilePreviewSkillFolderTokens(formatTokenCount(fm.FolderTokens))).
				FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		}
	})
	maxRows := min(len(fm.Resources), 8)
	for i := 0; i < maxRows; i++ {
		res := fm.Resources[i]
		row := ui.ButtonBase(c.Key("fp-skill-res-"+blockID+"-"+strconv.Itoa(i))).FillWidth().Height(24).
			Padding(0, 6).Radius(5).Gap(6).AlignItems(ui.Center).Label(res.RelPath)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			kit.FilePreviewIconForPath(res.AbsPath).StandardView(c, p.Muted)
			ui.Text(c, res.RelPath).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Text).
				SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
			if res.Referenced {
				ui.Text(c, "•").FontSize(kit.FontCaption).TextColor(p.Accent).SingleLine()
			}
			if res.Tokens > 0 {
				ui.Text(c, tx.FilePreviewStatusTokens(formatTokenCount(res.Tokens))).
					FontSize(kit.FontMicro).TextColor(p.Tertiary).SingleLine()
			}
			ui.Text(c, kit.FormatByteSize(res.Size)).FontSize(kit.FontMicro).TextColor(p.Tertiary).SingleLine()
		})
		row.OnClick(func() { ex.openPreviewFileFromCard(c, blockID, fp, res.AbsPath) })
	}
	if len(fm.Resources) > maxRows {
		ui.Text(c, "+"+strconv.Itoa(len(fm.Resources)-maxRows)).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
	}
	if len(fm.MissingRefs) > 0 {
		ui.Row(c).FillWidth().Padding(4, 8).Radius(6).Gap(6).AlignItems(ui.Center).
			Background(p.DangerContainer).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.DangerOnContainer)
			ui.Text(c, tx.FilePreviewSkillMissingRefs(len(fm.MissingRefs))).
				FontSize(kit.FontCaption).TextColor(p.DangerOnContainer).SingleLine().MinWidth(0).Grow(1)
			ui.Text(c, strings.Join(fm.MissingRefs, ", ")).Font(ex.host.MonoFontFamily()).FontSize(kit.FontMicro).
				TextColor(p.DangerOnContainer).SingleLine().Ellipsis("…").MaxWidthPercent(55)
		})
	}
}

func (ex *Controller) renderAgentContextCard(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane, ctx *agentContextPreview) {
	if ctx == nil {
		return
	}
	card := ui.Column(c.Key("fp-agent-ctx-"+blockID)).FillWidth().Padding(14).Gap(10).Radius(12).
		Background(p.SurfaceSubtle).Border(0.5, p.Border)
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(34, 34).Radius(9).Center().Shrink(0).
				Background(p.InfoContainer).Border(0.5, p.Info.Alpha(0.25)).Children(func() {
				kit.ContextIcon.StandardView(c, p.InfoOnContainer)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, tx.FilePreviewAgentContext()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.FilePreviewAgentContextSummary(len(ctx.Files), formatTokenCount(ctx.TotalTokens))).
					FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			})
		})
		for i, file := range ctx.Files {
			if i >= 8 {
				break
			}
			file := file
			row := ui.ButtonBase(c.Key("fp-agent-ctx-file-"+blockID+"-"+strconv.Itoa(i))).FillWidth().Height(24).
				Padding(0, 6).Radius(5).Gap(6).AlignItems(ui.Center).Label(file.DisplayPath).Tooltip(file.DisplayPath)
			if !file.Root && row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				kit.FilePreviewIconForPath(file.Path).StandardView(c, p.Muted)
				ui.Text(c, file.DisplayPath).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Text).
					SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
				if file.Root {
					ui.Text(c, tx.FilePreviewAgentContextCurrent()).FontSize(kit.FontMicro).TextColor(p.Accent).SingleLine()
				} else {
					ui.Text(c, tx.FilePreviewStatusTokens(formatTokenCount(file.Tokens))).
						FontSize(kit.FontMicro).TextColor(p.Tertiary).SingleLine()
				}
			})
			if !file.Root {
				row.OnClick(func() { ex.openPreviewFileFromCard(c, blockID, fp, file.Path) })
			}
		}
		if len(ctx.Files) > 8 {
			ui.Text(c, "+"+strconv.Itoa(len(ctx.Files)-8)).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		}
		if len(ctx.Missing) > 0 {
			ui.Row(c).FillWidth().Padding(4, 8).Radius(6).Gap(6).AlignItems(ui.Center).
				Background(p.DangerContainer).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.DangerOnContainer)
				ui.Text(c, tx.FilePreviewAgentContextMissing(len(ctx.Missing))).
					FontSize(kit.FontCaption).TextColor(p.DangerOnContainer).SingleLine().MinWidth(0).Grow(1)
				ui.Text(c, strings.Join(ctx.Missing, ", ")).Font(ex.host.MonoFontFamily()).FontSize(kit.FontMicro).
					TextColor(p.DangerOnContainer).SingleLine().Ellipsis("…").MaxWidthPercent(55)
			})
		}
		if len(ctx.DuplicateSections) > 0 {
			tip := strings.Join(ctx.DuplicateSections, "\n")
			ui.Row(c).FillWidth().Padding(4, 8).Radius(6).Gap(6).AlignItems(ui.Center).
				Background(p.WarningContainer).Tooltip(tip).Children(func() {
				kit.StatusBlockedIcon.StandardView(c, p.WarningOnContainer)
				ui.Text(c, tx.FilePreviewAgentContextDuplicates(len(ctx.DuplicateSections))).
					FontSize(kit.FontCaption).TextColor(p.WarningOnContainer).SingleLine().MinWidth(0).Grow(1)
				ui.Text(c, strings.Join(ctx.DuplicateSections, ", ")).Font(ex.host.MonoFontFamily()).FontSize(kit.FontMicro).
					TextColor(p.WarningOnContainer).SingleLine().Ellipsis("…").MaxWidthPercent(55)
			})
		}
	})
}
