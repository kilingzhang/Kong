package translation

import (
	"fmt"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// replyScreen shows a reply whose translation a test writes.
type replyScreen struct {
	*ui.Tester
	host      *fakeTranslationHost
	window    *ui.Context
	item      ItemSnapshot
	streaming bool
	made      int
}

func showReply(t *testing.T, text string, mode kit.MotionMode) *replyScreen {
	t.Helper()
	x := &replyScreen{host: newFakeTranslationHost(), item: ItemSnapshot{ID: "reply", Kind: "assistant", Status: "completed", Completed: true, Text: text}}
	ctrl := NewController(x.host)
	x.Tester = ui.NewTester(func() {
		x.window = ui.Current()
		kit.InLook(func() { kit.SetMotionContext(mode) }, func() {
			p := kit.Colors(kit.IsDark())
			ui.Column().Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
				ctrl.RenderReply(ReplyOpts{
					P: p, Secondary: p.Text.Alpha(.8), Tertiary: p.Text.Alpha(.6), MdOpts: &markdown.Options{Theme: markdown.DefaultTheme(kit.Theme()), Around: nil},
					Text: func() string { return x.item.Text }, Streaming: func() bool { return x.streaming }, Reading: func() Reading { return ctrl.ItemReading(x.item) },
				})
			})
		})
	}, 720, 900)
	t.Cleanup(x.Close)
	x.Frame()
	return x
}

// translate has the translation of the reply be ov.
func (x *replyScreen) translate(status, text string, phrases ...string) {
	x.window.Do(func() {
		ov := &agentproto.TurnItemOverlay{PluginID: PluginID, Kind: "assistant_translation", Status: status, Translated: text, ReadingText: text}
		for _, p := range phrases {
			ov.Phrases = append(ov.Phrases, agentproto.TranslationPhrase{Expression: p, Meaning: p})
		}
		x.item.ExtensionOverlays = WithOverlay(x.item.ExtensionOverlays, PluginID, ov)
		live.Changed()
	})
	x.Frame()
}

func (x *replyScreen) set(change func()) {
	x.window.Do(func() {
		change()
		live.Changed()
	})
	x.Frame()
}

// top is where words stand, by a part of them.
func (x *replyScreen) top(words string) (float32, bool) {
	n, ok := x.words(words)
	return n.Bounds.Y, ok
}

// words is the smallest thing that says words.
func (x *replyScreen) words(words string) (found ui.AccessInfo, ok bool) {
	for _, n := range x.AccessAll() {
		if n.Name == words {
			return n, true
		}
		if strings.Contains(n.Name, words) && (!ok || n.Bounds.H < found.Bounds.H) {
			found, ok = n, true
		}
	}
	return found, ok
}

// order fails unless words stand below one another.
func (x *replyScreen) order(t *testing.T, words ...string) {
	t.Helper()
	last := float32(-1)
	for _, w := range words {
		y, ok := x.top(w)
		if !ok || y <= last {
			t.Fatalf("%q stands at %v (%v), above what should come before: %q", w, y, ok, x.Texts())
		}
		last = y
	}
}

const (
	sayReply = "Mark one: the build **works** again, and the failing test was reading a file that is gone.\n\n## Heading two\n\nMark three says why it happened. It goes on for a while, to have two sentences.\n\n- Mark four is an item\n- Mark five is an item\n\n```go\nfunc marked() int { return 7 }\n```\n\nMark six closes the reply."
	sayAgain = "第一处：构建已经**恢复正常**，失败的测试读取了一个不存在的文件。\n\n## 第二个标题\n\n第三处说明了原因。它继续了一会儿，好有两句话。\n\n- 第四处是一项\n- 第五处是一项\n\n```go\nfunc marked() int { return 7 }\n```\n\n第六处结束了回复。"
)

func TestEachParagraphGetsItsTranslation(t *testing.T) {
	x := showReply(t, sayReply, kit.MotionOff)
	x.translate("ready", sayAgain)
	x.order(t, "Mark one", "第一处", "Heading two", "第二个标题", "Mark three", "第三处", "Mark four", "第四处", "Mark five", "第五处", "func marked", "Mark six", "第六处")

	x.set(func() { x.host.prefs.ReadingMode = prefs.TranslationModeChinese })
	x.order(t, "第一处", "第二个标题", "第三处", "第四处", "第五处", "func marked", "第六处")
	if x.HasText("Mark one") || x.HasText("Mark five") {
		t.Fatalf("the original still shows: %q", x.Texts())
	}

	x.set(func() { x.host.prefs.ReadingMode = prefs.TranslationModeEnglish })
	if x.HasText("第一处") || !x.HasText("Mark one") {
		t.Fatalf("English alone shows %q", x.Texts())
	}
}

// A translation comes in under a reply, piece by piece, with every line of the
// reply staying on screen and going one way in small steps.
func TestTranslationsOpenSoftly(t *testing.T) {
	marks := []string{"Mark one", "Heading two", "Mark three", "Mark four", "Mark five", "Mark six"}
	for name, said := range map[string]string{
		"equal": sayAgain,
		"split": strings.Replace(sayAgain, "，失败的测试", "。\n\n失败的测试", 1),
	} {
		t.Run(name, func(t *testing.T) {
			x := showReply(t, sayReply, kit.MotionSnappy)
			at, way := map[string]float32{}, map[string]float32{}
			look := func(when string) {
				t.Helper()
				for _, w := range marks {
					y, ok := x.top(w)
					was, seen := at[w]
					if !ok {
						t.Fatalf("%s: %q is gone", when, w)
					}
					at[w] = y
					if by := y - was; seen && (by > 26 || by < -26) {
						t.Errorf("%s: %q went %.1f at once", when, w, by)
					} else if seen && (by > .2 || by < -.2) {
						if by*way[w] < 0 {
							t.Errorf("%s: %q went back by %.1f", when, w, by)
						}
						way[w] = by
					}
				}
			}
			look("at first")
			way = map[string]float32{}
			send := func(status, text string) {
				x.translate(status, text)
				for range 6 {
					look(fmt.Sprintf("%s %d", status, len(text)))
					x.Advance(16 * time.Millisecond)
				}
			}
			send("translating", "")
			runes := []rune(said)
			for i := 12; i < len(runes); i += 12 {
				send("translating", string(runes[:i]))
			}
			if !x.HasText("第四处") {
				t.Error("nothing of the list showed before the translation was done")
			}
			send("ready", said)
			for range 30 {
				x.Advance(16 * time.Millisecond)
				look("at the end")
			}
			x.order(t, "Mark one", "第一处", "Heading two", "第二个标题", "Mark three", "第三处", "Mark four", "第四处", "Mark five", "第五处", "Mark six", "第六处")
		})
	}
}

func TestTranslationStaysWhileItIsBegunAnew(t *testing.T) {
	x := showReply(t, sayReply, kit.MotionOff)
	x.translate("ready", sayAgain)
	x.translate("translating", "")
	x.order(t, "Mark one", "第一处", "Mark six", "第六处")
	x.translate("translating", "头一处：构建已经好了。\n\n## 第二个标题\n\n第三处说明了原因。它继续了一会儿，好有两句话。\n\n")
	if !x.HasText("头一处") || x.HasText("第一处") || !x.HasText("第六处") {
		t.Fatalf("begun anew, it shows %q", x.Texts())
	}
	x.translate("error", "")
	x.order(t, "Mark one", "头一处", "Mark six", "第六处")
}

// A translation with other lists than the reply stands in its place as it was
// written.
func TestTranslationWithOtherListsShowsWhole(t *testing.T) {
	x := showReply(t, "One line.\n\n- First\n- Second", kit.MotionOff)
	x.set(func() { x.host.prefs.ReadingMode = prefs.TranslationModeChinese })
	x.translate("ready", "一行。\n\n- 第一\n- 第二\n- 第三")
	x.order(t, "一行", "第一", "第二", "第三")
	if x.HasText("First") {
		t.Fatalf("the original still shows: %q", x.Texts())
	}
}

func TestReplyIsNotTranslatedWhileItIsWritten(t *testing.T) {
	x := showReply(t, sayReply, kit.MotionOff)
	x.set(func() { x.streaming, x.item.Completed, x.item.Status = true, false, "running" })
	x.translate("ready", sayAgain)
	if x.HasText("第一处") {
		t.Fatalf("a reply under way shows %q", x.Texts())
	}
	x.set(func() { x.streaming, x.item.Completed, x.item.Status = false, true, "completed" })
	x.Advance(3 * time.Second)
	x.order(t, "Mark one", "第一处", "Mark six", "第六处")
}

// Expressions to learn are pointed out in the text, but not in titles.
func TestExpressionsArePointedOut(t *testing.T) {
	x := showReply(t, "## Ship it\n\nWe will Ship it on Monday.", kit.MotionOff)
	plain := x.Image()
	x.set(func() { x.host.prefs.LearningEnabled, x.host.prefs.ReadingMode = true, prefs.TranslationModeEnglish })
	x.translate("ready", "", "ship it")
	marked := x.Image()
	changed := func(words string) bool {
		n, _ := x.words(words)
		at := n.Bounds
		for py := int(at.Y); py < int(at.Y+at.H); py++ {
			for px := int(at.X); px < int(at.X+at.W); px++ {
				if plain.At(px, py) != marked.At(px, py) {
					return true
				}
			}
		}
		return false
	}
	if !changed("on Monday") {
		t.Error("the expression is not pointed out")
	}
	if changed("Ship it") {
		t.Error("the title is marked")
	}
}

func TestBilingualMarkdownShowsReadableCitationLabels(t *testing.T) {
	const quoted = "quoted passage"
	link := citation.Serialize(citation.Citation{
		Version: citation.Version, EnvironmentID: "local", ThreadID: "thread", MessageID: "message",
		Text: quoted, Start: 0, End: citation.RuneLen(quoted),
	})
	x := showReply(t, "See "+link+" for context.", kit.MotionOff)
	x.translate("ready", "查看 "+link+" 了解上下文。")
	if x.HasText("Assistant quote") {
		t.Fatalf("bilingual citation kept the wire label: %v", x.Texts())
	}
	x.order(t, "See ", "查看 ")
	if !x.HasText(quoted) {
		t.Fatalf("bilingual citation did not show the quoted text: %v", x.Texts())
	}
}

func TestTranslatedTextByItself(t *testing.T) {
	var window *ui.Context
	text := ""
	tt := ui.NewTester(func() {
		window = ui.Current()
		p := kit.Colors(false)
		NewController(newFakeTranslationHost()).RenderTranslatedText(TranslatedTextOpts{
			P: p, Secondary: p.Text, Tertiary: p.Muted, Text: func() string { return text }, MdOpts: &markdown.Options{Theme: markdown.DefaultTheme(kit.Theme())},
		})
	}, 400, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	if len(tt.Texts()) != 0 {
		t.Fatalf("nothing to translate shows %q", tt.Texts())
	}
	window.Do(func() { text = "是否**继续**？"; live.Changed() })
	tt.Frame()
	if !tt.HasText("是否继续？") {
		t.Fatalf("it shows %q", tt.Texts())
	}
}
