package toolcards

import (
	"bytes"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"kong/internal/citation"
	"pgregory.net/rapid"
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
	srcOpts := &markdown.Options{
		Theme:     markdown.DefaultTheme(&ui.Theme{}),
		LinkColor: func(string) (ui.Color, bool) { return ui.RGB(10, 20, 30), true },
	}
	cloned := CloneMarkdownOptions(srcOpts)
	if cloned.LinkColor == nil {
		t.Fatal("CloneMarkdownOptions dropped LinkColor")
	}
	if c, ok := cloned.LinkColor("file:///a.go"); !ok || c != ui.RGB(10, 20, 30) {
		t.Fatalf("cloned LinkColor = (%+v, %v)", c, ok)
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

// markdownProbeAlphabet mixes plain text with every byte that can start
// Markdown syntax, so random lines exercise both sides of plainMarkdownLine.
var markdownProbeAlphabet = []string{
	"a", "b", "w", "g", "h", "G", "H", "x", "1", "9", " ", "  ", "-", "+", "=", ".", ")",
	":", "/", "#", "@", "`", "*", "_", "[", "]", "(", "!", "<", ">", "&", "~", "$", "|", "\\",
	"^", "\t", "\n", "\x00", "www.", "://", "http", "GH-", "&amp;", "中", "é", "…", " ",
}

func TestPlainMarkdownLineMatchesParser(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		// Half the lines draw only from bytes the shortcut accepts, so plain
		// lines are common enough to test the claim, not just the rejections.
		alphabet := markdownProbeAlphabet
		if rapid.Bool().Draw(rt, "plainish") {
			alphabet = []string{"a", "w", "g", "h", "G", "1", " ", "-", "+", "=", ".", ")", ":", "/", "中", "é", "…"}
		}
		parts := rapid.SliceOfN(rapid.SampledFrom(alphabet), 1, 12).Draw(rt, "parts")
		prefix := rapid.SampledFrom([]string{"", "# ", "## ", "###### ", "####### ", "#"}).Draw(rt, "prefix")
		src := prefix + strings.Join(parts, "")
		text, level, ok := plainMarkdownLine(src)
		if !ok {
			return
		}
		for _, streaming := range []bool{false, true} {
			doc := parser.New(parser.Default | parser.ExtDollarMath)
			doc.SetStreaming(streaming)
			doc.Set(src)
			if doc.Len() != 2 {
				rt.Fatalf("plain %q parsed to %d blocks (streaming=%v)", src, doc.Len()-1, streaming)
			}
			blk := doc.Block(1)
			wantKind := parser.Paragraph
			if level > 0 {
				wantKind = parser.Heading
			}
			if blk.Kind != wantKind || (level > 0 && blk.Level != level) {
				rt.Fatalf("plain %q parsed as kind %v level %d, want level %d (streaming=%v)", src, blk.Kind, blk.Level, level, streaming)
			}
			inl := doc.Inlines(1)
			if len(inl) != 1 || inl[0].Kind != parser.Text || inl[0].Text != text {
				rt.Fatalf("plain %q parsed to inlines %+v, want one text %q (streaming=%v)", src, inl, text, streaming)
			}
		}
	})
}

func TestPlainMarkdownLineSendsSyntaxToTheParser(t *testing.T) {
	for _, src := range []string{
		"# **Ship** notes", "# see https://example.com", "# www.example.com", "# fix GH-12",
		"# ping @kong", "# issue #4", "# a | b", "# x &amp; y", "# trailing #", "#nospace",
		"- item", "1. item", "+ item", "=== ", "# ", "",
	} {
		if _, _, ok := plainMarkdownLine(src); ok {
			t.Errorf("plainMarkdownLine(%q) = plain, want the parser", src)
		}
	}
	for _, src := range []string{"# Fix the login page", "Release 0.2.61: notes", "## 中文标题 and more", "# ship-it"} {
		if _, _, ok := plainMarkdownLine(src); !ok {
			t.Errorf("plainMarkdownLine(%q) = syntax, want plain", src)
		}
	}
}

// TestSingleLineShortcutsDrawLikeTheFullPath draws each title three ways and
// requires identical pixels, at a width that fits the title and one that cuts
// it with an ellipsis: through the parser, through RenderAgentMarkdownElement
// with a tone override, and through RenderSingleLineMarkdown with the tone
// already in the theme. Plain titles take the no-parse shortcut in the last
// two; titles with syntax take the cached parse.
func TestSingleLineShortcutsDrawLikeTheFullPath(t *testing.T) {
	tone := ui.Hex("#2a5db0")
	for _, title := range []string{
		"Fix the login page",
		"Release 0.2.61: notes for the beta build",
		"中文标题 with mixed text and a long tail to cut",
		"**Ship** `v2` notes",
		"Scale topic #00042",
		"Fix GH-12 for @kong",
	} {
		for _, width := range []float32{360, 120} {
			draw := func(way int) []byte {
				tester := ui.NewTester(func(c *ui.Context) {
					ui.Row(c).Width(width).Height(20).AlignItems(ui.Center).Children(func() {
						th := *markdown.DefaultTheme(c.Theme())
						th.FontSize = 13
						th.Headings[0].Size, th.Headings[0].Weight = 1, 600
						toned := th
						ApplyMarkdownTone(&toned, tone)
						var ok bool
						switch way {
						case 0:
							_, ok = renderParsedSingleLine(c, "# "+title, &markdown.Options{Theme: &toned}, true)
						case 1:
							RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
								Source: "# " + title, Opts: &markdown.Options{Theme: &th},
								Tone: tone, ToneOverride: true, MaxLines: 1, Streaming: true,
							})
							ok = true
						case 2:
							_, ok = RenderSingleLineMarkdown(c, "# "+title, &toned, true)
						}
						if !ok {
							t.Fatalf("title %q took the full renderer (way %d)", title, way)
						}
					})
				}, int(width)+20, 40)
				tester.Frame()
				return tester.Image().Pix
			}
			parsed := draw(0)
			if bytes.Count(parsed, parsed[:4]) == len(parsed)/4 {
				t.Fatalf("title %q at width %v drew nothing", title, width)
			}
			for way := 1; way <= 2; way++ {
				if !bytes.Equal(parsed, draw(way)) {
					t.Errorf("title %q at width %v draws differently (way %d)", title, width, way)
				}
			}
		}
	}
}
