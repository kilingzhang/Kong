package toolcards

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/citation"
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

func TestRenderAgentMarkdownElementShowsReadableCitationLabels(t *testing.T) {
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      "thread",
		MessageID:     "message",
		Text:          "quoted passage",
		Start:         0,
		End:           citation.RuneLen("quoted passage"),
	}
	tester := ui.NewTester(func(c *ui.Context) {
		RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
			Source: "See " + citation.Serialize(cit) + " for context.",
			Opts:   &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())},
		})
	}, 520, 160)
	tester.Frame()

	if tester.HasText("Assistant quote") {
		t.Fatalf("agent Markdown kept the wire label: %v", tester.Texts())
	}
	if !tester.HasText("quoted passage") {
		t.Fatalf("agent Markdown did not show the quoted text: %v", tester.Texts())
	}
}

func TestRenderAgentMarkdownElementPlainFallbackHidesCitationMarkup(t *testing.T) {
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      "thread",
		MessageID:     "message",
		Text:          "quoted passage",
		Start:         0,
		End:           citation.RuneLen("quoted passage"),
	}
	tester := ui.NewTester(func(c *ui.Context) {
		RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
			Source: "See " + citation.Serialize(cit) + " for context.",
		})
	}, 520, 80)
	tester.Frame()

	if tester.HasText("kong-citation://") || tester.HasText("Assistant quote") {
		t.Fatalf("plain fallback exposed citation markup: %v", tester.Texts())
	}
	if !tester.HasText("quoted passage") {
		t.Fatalf("plain fallback did not show the quoted text: %v", tester.Texts())
	}
}

func TestRenderAgentMarkdownElementOneLineInShrinkRow(t *testing.T) {
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Width(288).Height(18).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
					Source:   "# **Ship** `v2` Notes",
					Opts:     &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())},
					MaxLines: 1,
				}).Shrink(1).MinWidth(0)
			})
		})
	}, 288, 80)
	tester.Frame()

	v, ok := tester.Find("Ship v2 Notes")
	if !ok || v.W <= 0 || v.H <= 0 {
		t.Fatalf("one-line Markdown has no visible bounds in a shrink row; texts=%v", tester.Texts())
	}
}

func TestRenderAgentMarkdownElementTwoLinesInNarrowColumn(t *testing.T) {
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(132).Children(func() {
			RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
				Source:   "# **Ship** `v2` with a longer title that wraps",
				Opts:     &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())},
				MaxLines: 2,
			}).Shrink(1).MinWidth(0)
		})
	}, 160, 80)
	tester.Frame()

	v, ok := tester.Find("Ship v2 with a longer title that wraps")
	if !ok || v.W <= 0 || v.H <= 0 {
		t.Fatalf("two-line Markdown has no visible bounds in a narrow column; texts=%v", tester.Texts())
	}
}

func TestRenderAgentMarkdownElementOneLineInColumnDoesNotOverflow(t *testing.T) {
	const longTitle = "0-IMG_6670.png 第二行水平没对齐 发现了吗 extra words to overflow"
	var elBounds ui.Rect
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Width(280).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				el := RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
					Source:       "# " + longTitle,
					Opts:         &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())},
					Tone:         ui.Hex("#111111"),
					ToneOverride: true,
					MaxLines:     1,
				})
				elBounds = el.LayoutBounds()
			})
			ui.Text(c, "1m").FontSize(12).Shrink(0)
		})
	}, 300, 60)
	tester.Frame()
	tester.Frame()

	dur, ok := tester.Find("1m")
	if !ok {
		t.Fatalf("missing trailing duration label; texts=%v", tester.Texts())
	}
	if elBounds.W <= 0 || elBounds.X+elBounds.W > dur.X+0.5 {
		t.Fatalf("one-line Markdown in Column overflowed into trailing text: el=%+v dur=%+v", elBounds, dur)
	}
}
