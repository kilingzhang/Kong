package kit

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// MarkdownText shows source as a MarkdownField writes it, with its lines as they
// were typed. It loads nothing: a picture shows as its description, so the text
// may come from outside.
func MarkdownText(c *ui.Context, source string, th *markdown.Theme) ui.Element {
	return markdown.View(c, KeepLines(source, nil), &markdown.Options{Theme: th})
}

// KeepLines keeps the lines of text apart where Markdown would run them
// together: those that apart picks by their text, or every one when it is nil.
func KeepLines(text string, apart func(line string) bool) string {
	if !strings.Contains(text, "\n") {
		return text
	}
	lines := strings.Split(text, "\n")
	fence := false
	for i, line := range lines[:len(lines)-1] {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
			continue
		}
		next := strings.TrimSpace(lines[i+1])
		quote := strings.HasPrefix(t, ">") && strings.HasPrefix(next, ">")
		if fence || t == "" || next == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "|") || StartsMarkdownBlock(next) && !quote {
			continue
		}
		if apart == nil || apart(t) {
			lines[i] = strings.TrimRight(line, " \t\r") + "  "
		}
	}
	return strings.Join(lines, "\n")
}

// StartsMarkdownBlock reports Markdown whose first line is no plain paragraph,
// so nothing can stand before it on that line.
func StartsMarkdownBlock(text string) bool {
	t := strings.TrimSpace(text)
	for _, mark := range []string{"#", "- ", "* ", "+ ", ">", "|", "```", "~~~"} {
		if strings.HasPrefix(t, mark) {
			return true
		}
	}
	num := strings.TrimLeft(t, "0123456789")
	return num != t && (strings.HasPrefix(num, ". ") || strings.HasPrefix(num, ") "))
}
