package toolcards

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func TestRenderAgentMarkdownElementRendersMarkdownAndKeepsTheme(t *testing.T) {
	var themeBefore, themeAfter ui.Color
	tester := ui.NewTester(func(c *ui.Context) {
		opts := &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())}
		themeBefore = opts.Theme.Text
		RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
			Source:       "**Bold token** and `code token`\n\n- item token",
			Opts:         opts,
			Tone:         ui.RGB(220, 30, 30),
			ToneOverride: true,
		})
		themeAfter = opts.Theme.Text
	}, 520, 240)
	tester.Frame()

	if themeBefore != themeAfter {
		t.Fatalf("tone override mutated shared Markdown theme: before=%v after=%v", themeBefore, themeAfter)
	}
	for _, raw := range []string{"**Bold token**", "`code token`", "- item token"} {
		if tester.HasText(raw) {
			t.Fatalf("raw Markdown %q still shows; texts=%v", raw, tester.Texts())
		}
	}
	for _, rendered := range []string{"Bold token", "code token", "item token"} {
		if !tester.HasText(rendered) {
			t.Fatalf("rendered Markdown %q is missing; texts=%v", rendered, tester.Texts())
		}
	}
}

func TestRenderAgentMarkdownElementPreviewUsesOneLineSource(t *testing.T) {
	tester := ui.NewTester(func(c *ui.Context) {
		RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
			Source:   "## Heading token\n\n**Bold token** and `code token`",
			Opts:     &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())},
			MaxLines: 1,
		})
	}, 520, 120)
	tester.Frame()

	for _, raw := range []string{"## Heading token", "**Bold token**", "`code token`"} {
		if tester.HasText(raw) {
			t.Fatalf("raw Markdown %q still shows; texts=%v", raw, tester.Texts())
		}
	}
	for _, rendered := range []string{"Heading token", "Bold token", "code token"} {
		if !tester.HasText(rendered) {
			t.Fatalf("rendered Markdown %q is missing; texts=%v", rendered, tester.Texts())
		}
	}
}
