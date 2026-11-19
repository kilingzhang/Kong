package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// markdownFrontMatter is the YAML header of a Markdown file, as agent
// skills, subagent definitions and static site pages write it.
type markdownFrontMatter struct {
	Fields       []frontMatterField
	Metadata     []frontMatterField
	Body         string
	IsSkill      bool
	Title        string
	Name         string
	Description  string
	WhenToUse    string
	License      string
	Resources    []skillResource
	MissingRefs  []string
	FolderTokens int
}

type skillResource struct {
	RelPath    string
	AbsPath    string
	Size       int64
	Tokens     int
	Referenced bool
}

type frontMatterField struct {
	Key   string
	Value string
}

func (f *markdownFrontMatter) field(key string) string {
	for _, item := range f.Fields {
		if strings.EqualFold(item.Key, key) {
			return item.Value
		}
	}
	return ""
}

func (f *markdownFrontMatter) metadataField(key string) string {
	for _, item := range f.Metadata {
		if strings.EqualFold(item.Key, key) {
			return item.Value
		}
	}
	return ""
}

// skillFrontMatterChips are the compact secondary values shown beside a
// skill's title: its license, version, date and other short settings.
func (f *markdownFrontMatter) chips(tx locales.Messages) []frontMatterField {
	out := make([]frontMatterField, 0, min(len(f.Metadata)+len(f.Fields), 8))
	seen := make(map[string]bool)
	add := func(key, value, shownKey string) {
		value = strings.TrimSpace(value)
		if value == "" || len(value) > 80 {
			return
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" || seen[key] || len(out) >= 8 {
			return
		}
		seen[key] = true
		out = append(out, frontMatterField{Key: shownKey, Value: value})
	}
	add("license", f.License, tx.FilePreviewSkillLicense())
	for _, item := range f.Metadata {
		key := strings.ToLower(strings.TrimSpace(item.Key))
		shown := prettifyFrontMatterKey(item.Key)
		switch key {
		case "display_name", "description", "description_zh", "description_en":
			continue
		case "version":
			shown = tx.FilePreviewSkillVersion()
		case "date":
			shown = tx.FilePreviewSkillDate()
		}
		add(key, item.Value, shown)
	}
	for _, item := range f.Fields {
		switch strings.ToLower(strings.TrimSpace(item.Key)) {
		case "name", "title", "description", "when_to_use", "license", "metadata":
			continue
		}
		add(item.Key, item.Value, prettifyFrontMatterKey(item.Key))
	}
	return out
}

func prettifyFrontMatterKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	key = strings.ReplaceAll(key, "_", " ")
	key = strings.ReplaceAll(key, "-", " ")
	runes := []rune(key)
	if len(runes) > 0 {
		runes[0] = unicode.ToUpper(runes[0])
	}
	return string(runes)
}

// parseMarkdownFrontMatter reads a leading YAML block and returns the
// Markdown after it. It accepts the subset agent skills and site pages
// use: top-level keys, quoted or folded values, and a metadata map.
func parseMarkdownFrontMatter(path, text string) *markdownFrontMatter {
	return parseMarkdownFrontMatterFS(localPreviewFS{}, path, text)
}

// parseMarkdownFrontMatterFS reads the header and checks a skill's package
// through pfs, so a SKILL.md opened from a remote host lists and validates
// its own references instead of this Mac's copy.
func parseMarkdownFrontMatterFS(pfs previewFS, path, text string) *markdownFrontMatter {
	text = strings.TrimPrefix(text, "\uFEFF")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "---" || trimmed == "..." {
			end = i
			break
		}
	}
	if end < 0 {
		return nil
	}

	fm := parseFrontMatterLines(lines[1:end])
	fm.Body = strings.TrimLeft(strings.Join(lines[end+1:], "\n"), "\n")
	fm.IsSkill = strings.EqualFold(filepath.Base(path), "SKILL.md")
	fm.Name = strings.TrimSpace(fm.field("name"))
	fm.Description = strings.TrimSpace(fm.field("description"))
	fm.WhenToUse = strings.TrimSpace(fm.field("when_to_use"))
	fm.License = strings.TrimSpace(fm.field("license"))
	fm.Title = strings.TrimSpace(fm.metadataField("display_name"))
	if fm.Title == "" {
		fm.Title = strings.TrimSpace(fm.field("title"))
	}
	if fm.Title == "" {
		fm.Title = fm.Name
	}
	if fm.Title == "" {
		fm.Title = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if fm.IsSkill {
		fm.Resources, fm.MissingRefs, fm.FolderTokens = scanSkillPackage(pfs, path, fm.Body)
	}
	return fm
}

func parseFrontMatterLines(lines []string) *markdownFrontMatter {
	fm := &markdownFrontMatter{}
	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			i++
			continue
		}
		if leadingSpace(line) > 0 {
			i++
			continue
		}
		key, raw, ok := splitFrontMatterLine(line)
		if !ok {
			i++
			continue
		}

		value := raw
		if value == "" {
			// A nested map or a list follows indented lines.
			nested := make([]string, 0, 8)
			j := i + 1
			for j < len(lines) {
				if strings.TrimSpace(lines[j]) == "" {
					j++
					continue
				}
				if leadingSpace(lines[j]) == 0 {
					break
				}
				nested = append(nested, lines[j])
				j++
			}
			i = j
			if strings.EqualFold(key, "metadata") {
				fm.Metadata = parseFrontMatterMap(nested)
				continue
			}
			value = joinFrontMatterList(nested)
		} else if value == "|" || value == "|-" || value == ">" || value == ">-" {
			nested := make([]string, 0, 8)
			j := i + 1
			for j < len(lines) {
				if strings.TrimSpace(lines[j]) == "" {
					nested = append(nested, "")
					j++
					continue
				}
				if leadingSpace(lines[j]) == 0 {
					break
				}
				nested = append(nested, strings.TrimSpace(lines[j]))
				j++
			}
			i = j
			sep := " "
			if value[0] == '|' {
				sep = "\n"
			}
			value = strings.TrimSpace(strings.Join(nested, sep))
		} else if startsUnclosedQuote(value) {
			// YAML folds a quoted value that runs past the line.
			j := i + 1
			for j < len(lines) && leadingSpace(lines[j]) > 0 {
				value += " " + strings.TrimSpace(lines[j])
				j++
			}
			i = j
		} else {
			i++
		}
		fm.Fields = append(fm.Fields, frontMatterField{Key: key, Value: unquoteFrontMatterValue(value)})
	}
	return fm
}

func splitFrontMatterLine(line string) (key, value string, ok bool) {
	idx := strings.IndexByte(line, ':')
	if idx <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(line[:idx])
	if key == "" {
		return "", "", false
	}
	value = strings.TrimSpace(line[idx+1:])
	if value != "" && value[0] != '"' && value[0] != '\'' {
		if hash := strings.Index(value, " #"); hash >= 0 {
			value = strings.TrimSpace(value[:hash])
		}
	}
	return key, value, true
}

func parseFrontMatterMap(lines []string) []frontMatterField {
	out := make([]frontMatterField, 0, len(lines))
	for _, line := range lines {
		key, value, ok := splitFrontMatterLine(strings.TrimSpace(line))
		if !ok {
			continue
		}
		value = unquoteFrontMatterValue(value)
		if value == "" {
			continue
		}
		out = append(out, frontMatterField{Key: key, Value: value})
	}
	return out
}

func joinFrontMatterList(lines []string) string {
	items := make([]string, 0, len(lines))
	for _, line := range lines {
		item := strings.TrimSpace(line)
		if item == "" {
			continue
		}
		item = strings.TrimPrefix(item, "- ")
		items = append(items, unquoteFrontMatterValue(item))
	}
	return strings.Join(items, ", ")
}

func startsUnclosedQuote(value string) bool {
	if len(value) == 0 || (value[0] != '"' && value[0] != '\'') {
		return false
	}
	quote := value[0]
	return len(value) < 2 || value[len(value)-1] != quote
}

func unquoteFrontMatterValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		if unquoted, err := strconv.Unquote(value); err == nil {
			return unquoted
		}
		return strings.ReplaceAll(value[1:len(value)-1], `\"`, `"`)
	}
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
	}
	return value
}

func leadingSpace(line string) int {
	n := 0
	for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		n++
	}
	return n
}

// markdownPreviewText is the Markdown body without the YAML header, which
// the card above the body shows instead.
func (fp *filePreviewPane) markdownPreviewText() string {
	if fp.frontMatter != nil {
		return fp.frontMatter.Body
	}
	return fp.textContent
}

// renderMarkdownFrontMatterCard draws a skill or page header above the
// Markdown body: its name, description, usage hint and short settings.
func (a *app) renderMarkdownFrontMatterCard(c *ui.Context, p uiPalette, tx locales.Messages, blockID string, fp *filePreviewPane, fm *markdownFrontMatter) {
	badge := tx.FilePreviewFrontMatterLabel()
	if fm.IsSkill {
		badge = tx.FilePreviewSkillLabel()
	}
	card := ui.Column(c.Key("fp-fm-card-"+blockID)).FillWidth().Padding(16).Gap(12).Radius(12).
		Background(p.SurfaceSubtle).Border(0.5, p.Border)
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(38, 38).Radius(10).Center().Shrink(0).
				Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.24)).
				Children(func() {
					skillIcon.standardView(c, p.AccentOnContainer)
				})
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, fm.Title).FontSize(16).FontWeight(600).TextColor(p.Text)
				ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Padding(2, 7).Radius(5).Background(p.AccentContainer).
						Border(0.5, p.Accent.Alpha(0.22)).Children(func() {
						ui.Text(c, badge).FontSize(10).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
					})
					if fm.Name != "" && !strings.EqualFold(fm.Name, fm.Title) {
						ui.Text(c, fm.Name).Font(a.monoFontFamily()).FontSize(10.5).
							TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
					}
				})
			})
		})

		if fm.Description != "" {
			ui.Text(c, fm.Description).FontSize(12.5).LineHeight(1.55).TextColor(p.Text)
		}

		if fm.WhenToUse != "" {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Stretch).Children(func() {
				ui.Box(c).Width(2.5).Shrink(0).Radius(1.5).Background(p.Accent.Alpha(0.55))
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, tx.FilePreviewSkillWhenToUse()).FontSize(10.5).FontWeight(600).
						TextColor(p.Muted).SingleLine()
					ui.Text(c, fm.WhenToUse).FontSize(12).LineHeight(1.5).TextColor(p.Muted)
				})
			})
		}

		chips := fm.chips(tx)
		if len(chips) > 0 {
			ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				for _, chip := range chips {
					ui.Row(c).Padding(2, 7).Radius(5).Gap(4).AlignItems(ui.Center).
						Background(p.SurfaceRaised).Border(0.5, p.Border).Children(func() {
						if chip.Key != "" {
							ui.Text(c, chip.Key).FontSize(10).TextColor(p.Tertiary).SingleLine()
						}
						ui.Text(c, chip.Value).Font(a.monoFontFamily()).FontSize(10.5).
							FontWeight(500).TextColor(p.Muted).SingleLine().Ellipsis("…")
					})
				}
			})
		}
		if fm.IsSkill {
			a.renderSkillResources(c, p, tx, blockID, fp, fm)
		}
	})
}
