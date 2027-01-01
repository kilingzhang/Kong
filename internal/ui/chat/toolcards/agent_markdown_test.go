package toolcards

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func plainOptions() *markdown.Options {
	return &markdown.Options{Theme: markdown.DefaultTheme(kit.Theme())}
}

// showsWords checks that a text reads as words, without the marks it was written
// with.
func showsWords(t *testing.T, tt *ui.Tester, words, marks []string) {
	t.Helper()
	for _, raw := range marks {
		if tt.HasText(raw) {
			t.Fatalf("%q still has its marks: %q", raw, tt.Texts())
		}
	}
	for _, word := range words {
		if !tt.HasText(word) {
			t.Fatalf("%q is missing: %q", word, tt.Texts())
		}
	}
}

func TestAgentMarkdownKeepsTheThemeItIsGiven(t *testing.T) {
	var before, after s.Color
	tt := ui.NewTester(func() {
		opts := plainOptions()
		before = opts.Theme.Text
		RenderAgentMarkdownElement(AgentMarkdownElementOpts{
			Source: live.Just("**Bold token** and `code token`\n\n- item token"),
			Opts:   opts, Tone: s.RGB(220, 30, 30), ToneOverride: true,
		})
		after = opts.Theme.Text
	}, 520, 240)
	t.Cleanup(tt.Close)
	tt.Frame()
	if before != after {
		t.Fatalf("the shared theme was changed from %v to %v", before, after)
	}
	showsWords(t, tt, []string{"Bold token", "code token", "item token"}, []string{"**Bold token**", "`code token`", "- item token"})
}

func TestAgentMarkdownPreviewIsOneLine(t *testing.T) {
	tt := ui.NewTester(func() {
		RenderAgentMarkdownElement(AgentMarkdownElementOpts{
			Source: live.Just("## Heading token\n\n**Bold token** and `code token`"), Opts: plainOptions(), MaxLines: 1,
		})
	}, 520, 120)
	t.Cleanup(tt.Close)
	tt.Frame()
	showsWords(t, tt, []string{"Heading token", "Bold token", "code token"}, []string{"## Heading token", "**Bold token**", "`code token`"})
	if at, ok := tt.Find("Heading token"); !ok || at.H > 30 {
		t.Fatalf("the preview is %+v", at)
	}
}

func TestAgentMarkdownFollowsItsText(t *testing.T) {
	var window *ui.Context
	text := "First **answer**"
	tt := ui.NewTester(func() {
		window = ui.Current()
		RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: func() string { return text }, Opts: plainOptions()})
		RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: func() string { return "Title: " + text }, Opts: plainOptions(), MaxLines: 1})
	}, 520, 120)
	t.Cleanup(tt.Close)
	tt.Frame()
	showsWords(t, tt, []string{"First answer", "Title: First answer"}, []string{"**"})
	window.Do(func() {
		text = "Second `answer`"
		live.Changed()
	})
	tt.Frame()
	showsWords(t, tt, []string{"Second answer", "Title: Second answer"}, []string{"`", "First"})
	window.Do(func() {
		text = ""
		live.Changed()
	})
	tt.Frame()
	showsWords(t, tt, []string{"Title:"}, []string{"Second"})
}

// The end of a text that is still being written is not known to be open yet.
func TestAgentMarkdownHidesAnOpenMark(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		tt := ui.NewTester(func() {
			RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just("Fix the **login"), Opts: plainOptions(), MaxLines: 1, Streaming: live.Just(streaming)})
		}, 520, 60)
		tt.Frame()
		if tt.HasText("**") == streaming {
			t.Errorf("streaming %v shows %q", streaming, tt.Texts())
		}
		tt.Close()
	}
}

// The options for more than words are only made for a line that has more.
func TestAgentMarkdownMakesFullOptionsWhenNeeded(t *testing.T) {
	for source, want := range map[string]int{"# Fix the `login` page": 0, "- a list": 1} {
		made := 0
		tt := ui.NewTester(func() {
			RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(source), Opts: plainOptions(), MaxLines: 1, Full: func() *markdown.Options {
				made++
				return plainOptions()
			}})
		}, 520, 60)
		tt.Frame()
		if made != want {
			t.Errorf("%q made them %d times, want %d", source, made, want)
		}
		tt.Close()
	}
}

func TestAgentMarkdownShowsWhatWasQuoted(t *testing.T) {
	quoted := citation.Citation{Version: citation.Version, EnvironmentID: "local", ThreadID: "thread", MessageID: "message",
		Text: "quoted passage", End: citation.RuneLen("quoted passage")}
	for _, options := range []func() *markdown.Options{plainOptions, func() *markdown.Options { return nil }} {
		tt := ui.NewTester(func() {
			RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just("See " + citation.Serialize(quoted) + " for context."), Opts: options()})
		}, 520, 160)
		tt.Frame()
		showsWords(t, tt, []string{"quoted passage"}, []string{"Assistant quote", "kong-citation://"})
		tt.Close()
	}
}

func TestAgentMarkdownLineInANarrowRow(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(288), s.Height(18)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just("# **Ship** `v2` Notes"), Opts: plainOptions(), MaxLines: 1})
			})
		})
	}, 288, 80)
	t.Cleanup(tt.Close)
	tt.Frame()
	if at, ok := tt.Find("Ship v2 Notes"); !ok || at.W <= 0 || at.H <= 0 {
		t.Fatalf("the line has no size: %+v %q", at, tt.Texts())
	}
}

func TestAgentMarkdownTwoLinesInANarrowColumn(t *testing.T) {
	line := float32(0)
	tt := ui.NewTester(func() {
		line = lineHeight(plainOptions().Theme)
		ui.Column().Style(s.Width(132)).Children(func() {
			RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just("# **Ship** `v2` with a longer title that wraps"), Opts: plainOptions(), MaxLines: 2})
			ui.Text("below")
		})
	}, 160, 160)
	t.Cleanup(tt.Close)
	tt.Frame()
	below, ok := tt.Find("below")
	if !ok || !tt.HasText("Ship v2 with a longer title that wraps") || below.Y <= line || below.Y > 2*line+1 {
		t.Fatalf("two lines of %v end at %+v: %q", line, below, tt.Texts())
	}
}

func TestAgentMarkdownLineStopsBeforeWhatFollows(t *testing.T) {
	const title = "0-IMG_6670.png 第二行水平没对齐 发现了吗 extra words to overflow"
	for _, source := range []string{"# " + title, "- " + title} {
		tt := ui.NewTester(func() {
			ui.Row().Style(s.Width(280), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(source), Opts: plainOptions(), Tone: s.Hex("#111111"), ToneOverride: true, MaxLines: 1})
				})
				ui.Text("1m").Style(s.FontSize(12), s.NoShrink(true))
			})
		}, 300, 60)
		tt.Frame()
		tt.Frame()
		after, ok := tt.Find("1m")
		var words ui.AccessInfo
		for _, at := range tt.AccessAll() {
			if strings.Contains(at.Name, "IMG_6670") {
				words = at
			}
		}
		if !ok || words.Bounds.W <= 0 || words.Bounds.X+words.Bounds.W > after.X+.5 {
			t.Errorf("%q is at %+v, what follows at %+v", source, words.Bounds, after)
		}
		tt.Close()
	}
}

// TestAgentMarkdownLineOfPlainWords: the surface looking for links in the text
// keeps a line without any from being words that end in "…" where it is cut.
func TestAgentMarkdownLineOfPlainWords(t *testing.T) {
	opts := &markdown.Options{Theme: &markdown.Theme{}}
	opts.Find = func(text string) []markdown.Found {
		if at := strings.Index(text, "main.go"); at >= 0 {
			return []markdown.Found{{Start: at, End: at + len("main.go")}}
		}
		return nil
	}
	for source, plain := range map[string]bool{"Refactor **Markdown** cards": true, "Look at main.go": false} {
		if _, _, ok := singleLine(source, opts, false); ok != plain {
			t.Errorf("%q is plain words: %v, want %v", source, ok, plain)
		}
	}
}
