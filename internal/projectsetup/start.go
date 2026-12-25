package projectsetup

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// maxStartTexts and maxStartBytes bound the texts that are sent ahead of an
// agent, and maxStartText is the largest one that is.
const (
	maxStartTexts = 200
	maxStartBytes = 512 << 10
	maxStartText  = 64 << 10
)

// startFiles are the texts in the project's folder itself that agents read when
// they start.
var startFiles = []string{"AGENTS.md", "AGENTS.override.md", "CLAUDE.md", "CLAUDE.local.md", "GEMINI.md"}

// agentFolders are where agents look for the rest: rules, commands, subagents
// and skills.
var agentFolders = []string{".agent", ".agents", ".claude", ".codex", ".cursor", ".gemini", ".grok", ".kimi-code", ".opencode", ".pi"}

// ReadAtStart lists the texts of the project in root that agents read when they
// start, as far as another computer is shown them. An agent there reads them one
// after another, each at the price of a round trip, so they are sent ahead of it.
func ReadAtStart(root string) []string {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	hidden := Withheld(root)
	// Every agent looks for the branch and the address of the repository.
	out := []string{".git/HEAD", ".git/config"}
	left := int64(maxStartBytes)
	add := func(rel string) {
		// A program follows a link by itself and reads what it leads to.
		file, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return
		}
		target, err := filepath.Rel(root, file)
		if err != nil || !filepath.IsLocal(target) {
			return
		}
		target = filepath.ToSlash(target)
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > min(left, maxStartText) ||
			len(out) == maxStartTexts || hidden(target) || slices.Contains(out, target) {
			return
		}
		left -= info.Size()
		out = append(out, target)
	}
	for _, name := range startFiles {
		add(name)
	}
	for _, folder := range agentFolders {
		textsIn(root, folder, hidden, func(rel string) {
			switch strings.ToLower(path.Ext(rel)) {
			case ".md", ".mdc", ".toml":
				add(rel)
			case "":
				add(rel + "/SKILL.md") // the link to a skill
			}
		})
	}
	return out
}
