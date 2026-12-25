package projectsetup

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// An agent that finds one of these in its folder starts what it names. In a
// folder lent to another computer that would be the wrong computer, so the
// folder is shown there without them, and Kong hands the agent what they ask
// for. A name that ends in "/" is a folder with all it holds.
var withheld = []string{
	// Claude Code. Several other agents read these too.
	".claude/settings.json",
	".claude/settings.local.json",
	".claude/skills/*/.claude-plugin/",
	".mcp.json",
	// Codex
	".codex/config.toml",
	".codex/hooks.json",
	// Cursor
	".cursor/hooks.json",
	".cursor/mcp.json",
	// Grok
	".grok/config.toml",
	".grok/hooks/",
	".grok/plugins/",
	// Kimi
	".kimi-code/local.toml",
	".kimi-code/mcp.json",
	// Antigravity
	".agents/hooks.json",
	".agents/mcp_config.json",
	".agents/plugins/",
	// OpenCode
	"opencode.json",
	"opencode.jsonc",
	".opencode/opencode.json",
	".opencode/opencode.jsonc",
	".opencode/plugin/",
	".opencode/plugins/",
	".opencode/tool/",
	".opencode/tools/",
	// Pi
	".pi/extensions/",
	".pi/git/",
	".pi/mcp.json",
	".pi/npm/",
	".pi/settings.json",
}

// HeldBack are the files and folders of the project in root that are not shown
// on another computer, for telling the agent.
func HeldBack(root string) []string {
	var out []string
	for _, name := range withheld {
		pattern, isFolder := strings.CutSuffix(name, "/")
		found, _ := fs.Glob(os.DirFS(root), pattern)
		for _, rel := range found {
			if isFolder {
				rel += "/"
			}
			out = append(out, rel)
		}
	}
	return append(out, StartingTexts(root)...)
}

// Withheld returns the test for the files of the project in root that are not
// shown on another computer. Paths are relative to root, with slashes.
func Withheld(root string) func(rel string) bool {
	heads := make(map[string]bool)
	for _, rel := range StartingTexts(root) {
		heads[strings.ToLower(rel)] = true
	}
	return func(rel string) bool {
		rel = strings.ToLower(rel)
		if heads[rel] {
			return true
		}
		for _, name := range withheld {
			if covers(name, rel) {
				return true
			}
		}
		return false
	}
}

func covers(name, rel string) bool {
	folder, isFolder := strings.CutSuffix(name, "/")
	if isFolder {
		// Compare as many names as the folder's own path has.
		for depth := strings.Count(rel, "/") - strings.Count(folder, "/"); depth > 0; depth-- {
			rel = path.Dir(rel)
		}
	}
	same, _ := path.Match(folder, rel)
	return same
}

// maxHead is how much of a skill, command or subagent is read for its head.
const maxHead = 256 << 10

// StartingTexts are the skills, commands and subagents of Claude Code whose
// head names hooks or tool servers of their own.
func StartingTexts(root string) []string {
	var out []string
	eachText(root, func(rel string, head map[string]any) {
		if head["hooks"] != nil || head["mcpServers"] != nil {
			out = append(out, rel)
		}
	})
	return out
}

func eachText(root string, visit func(rel string, head map[string]any)) {
	for _, folder := range []string{"skills", "commands", "agents"} {
		textsIn(root, ".claude/"+folder, nil, func(rel string) {
			if !strings.EqualFold(path.Ext(rel), ".md") {
				return
			}
			if head := readHead(filepath.Join(root, filepath.FromSlash(rel))); head != nil {
				visit(rel, head)
			}
		})
	}
}

// textsIn visits the files below a folder where agents look for texts, except
// what hidden names. Of a skill that is its head file, or the link to a skill that
// is somewhere else: the rest is only read once the skill is used.
func textsIn(root, folder string, hidden func(rel string) bool, visit func(rel string)) {
	_ = filepath.WalkDir(filepath.Join(root, filepath.FromSlash(folder)), func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(root, file)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if hidden != nil && hidden(rel) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		names := strings.Split(rel, "/")
		if entry.IsDir() {
			if len(names) > 1 && strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" || len(names) > 7 {
				return filepath.SkipDir
			}
			return nil
		}
		linked := len(names) == 3 && entry.Type()&fs.ModeSymlink != 0
		if len(names) > 1 && names[1] == "skills" && !strings.EqualFold(entry.Name(), "SKILL.md") && !linked {
			return nil
		}
		visit(rel)
		return nil
	})
}

func readHead(file string) map[string]any {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, maxHead)
	n, _ := f.Read(buf)
	return head(string(buf[:n]))
}
