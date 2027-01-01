package toolcards

import (
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

func numbered(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%d: line %d of it\n", i+1, i+1)
	}
	return b.String()
}

func readItem(n int) Item {
	return Item{ID: "read", Kind: "command", Command: "sed -n 1,99p main.go", Output: numbered(n), Completed: true,
		Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: cardProject + "/main.go", Name: "main.go"}}}
}

func changeItem(files int) Item {
	item := Item{ID: "change", Kind: "file_change", Completed: true}
	for i := range files {
		var diff strings.Builder
		fmt.Fprintf(&diff, "@@ -1,20 +1,20 @@\n")
		for j := range 20 {
			fmt.Fprintf(&diff, "+file %d line %d\n", i, j)
		}
		item.Changes = append(item.Changes, agentproto.FileChangeMeta{Path: fmt.Sprintf("%s/f%d.go", cardProject, i), Kind: "update", Diff: diff.String()})
	}
	return item
}

func TestCardOpensAndCloses(t *testing.T) {
	w := showCard(t, readItem(60))
	w.shows("line 7 of it", "more lines")
	w.hides("line 8 of it")
	foot := func(name string) float32 { return w.place(name).Y }
	low := foot("Show 53 more lines")

	w.click("Show 53 more lines")
	if at := foot("Show less"); at > low+1 {
		t.Fatalf("the card jumps open, from %v to %v", low, at)
	}
	w.Advance(60 * time.Millisecond)
	if at := foot("Show less"); at <= low || at >= low+100 {
		t.Fatalf("after a moment the end of the card is at %v, from %v", at, low)
	}
	w.settle()
	w.shows("line 8 of it")
	high := foot("Show less")
	if high < ScrollMaxHeight || high > ScrollMaxHeight+20 {
		t.Fatalf("the opened card ends at %v", high)
	}
	if w.Scroll(ui.Point{X: 200, Y: 100}, 0, 4000); !w.HasText("line 60 of it") {
		t.Fatalf("the last line does not show: %q", w.Texts())
	}

	w.click("Show less")
	w.Advance(60 * time.Millisecond)
	if at := foot("Show 53 more lines"); at >= high || at <= low {
		t.Fatalf("while it closes the end of the card is at %v, between %v and %v", at, low, high)
	}
	w.settle()
	if at := foot("Show 53 more lines"); at != low {
		t.Fatalf("closed, the card ends at %v and not at %v", at, low)
	}
	w.shows("line 1 of it")
	w.hides("line 8 of it", "line 60 of it")
	if w.host.held != 2 {
		t.Fatalf("the card was held %d times as it opened and closed", w.host.held)
	}
}

func TestOpeningACardAsksForTheRestOfIt(t *testing.T) {
	item := readItem(60)
	item.DetailTruncated = true
	w := showCard(t, item)
	w.shows("fetching tool-foot-read")
	w.click("Show 53 more lines")
	w.click("Show less")
	if fmt.Sprint(w.session.pulled) != "[read]" {
		t.Fatalf("asked for %v", w.session.pulled)
	}
	w.change(func() { w.item = Item{ID: "read", Kind: "command", DetailTruncated: true} })
	w.shows("fetching tool-empty-read")
}

func TestReadCardShowsItsPlaceInTheFile(t *testing.T) {
	item := readItem(5)
	item.Output = "41: func main() {\n42: \tstart()\n43: }\n"
	w := showCard(t, item)
	w.shows("41", "start()")
	w.hides("42:", "more")
	if _, ok := w.button("main.go"); ok {
		t.Fatal("a file that may not be there opens")
	}
	w.change(func() { w.host.there[cardProject+"/main.go"] = true })
	w.MoveTo(ui.Point{X: 200, Y: 20})
	w.settle()
	w.click("main.go")
	if len(w.host.opened) != 1 || w.host.opened[0].Path != cardProject+"/main.go" || w.host.opened[0].Line != 41 {
		t.Fatalf("opened %+v", w.host.opened)
	}
}

func TestCopyButtonSaysThatItCopied(t *testing.T) {
	w := showCard(t, readItem(3))
	pixels := func() string { return string(w.Image().Pix) }
	w.MoveTo(ui.Point{X: 200, Y: 20})
	w.settle()
	before := pixels()
	w.click(w.tx().AgentCopyOutput())
	if got := w.Clipboard(); got != "line 1 of it\nline 2 of it\nline 3 of it" {
		t.Fatalf("copied %q", got)
	}
	w.MoveTo(ui.Point{X: 200, Y: 20})
	w.Advance(900 * time.Millisecond)
	if pixels() == before {
		t.Fatal("nothing says that it was copied")
	}
	w.settle()
	if pixels() != before {
		t.Fatal("it still says that it was copied")
	}
}

func TestCommandCardFollowsItsOutput(t *testing.T) {
	item := Item{ID: "run", Kind: "command", Command: "go test ./...", Cwd: "/srv/app"}
	w := showCard(t, item)
	w.shows("/srv/app $ go test ./...")
	w.change(func() { w.item.Output = "ok a\n" })
	w.shows("ok a")
	w.change(func() { w.item.Output += "ok b\n" })
	w.shows("ok a", "ok b")

	// While it runs, the user reads further up.
	w.change(func() { w.item.Output = strings.Repeat("a line of it\n", 300) + "the end\n" })
	w.settle()
	w.Scroll(ui.Point{X: 200, Y: 120}, 0, 600)
	st := &w.session.ToolCard("run").scroll
	at := float32(0)
	w.ctx.Do(func() { at = st.Y() })
	w.change(func() { w.item.Output += "one more\n" })
	w.ctx.Do(func() {
		if at == 0 || st.Y() != at {
			t.Errorf("a new line moves the output from %v to %v", at, st.Y())
		}
	})
	w.change(func() {
		w.item.Output, w.item.Completed = "FAIL\tapp\n", true
		code := int32(1)
		w.item.ExitCode = &code
	})
	w.shows("FAIL")
	w.hides("one more")
}

func TestLongOutputLeavesOutItsMiddle(t *testing.T) {
	var out strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&out, "row %d.\n", i)
	}
	w := showCard(t, Item{ID: "run", Kind: "command", Command: "seq", Output: out.String(), Completed: true})
	w.shows("row 0.")
	w.Scroll(ui.Point{X: 200, Y: 120}, 0, 1e6)
	w.settle()
	w.Scroll(ui.Point{X: 200, Y: 120}, 0, 1e6)
	w.shows("row 2999.")
	if n := len(w.Texts()); n > 120 {
		t.Fatalf("%d lines are made at once", n)
	}
}

func TestSearchCardOpensItsMatches(t *testing.T) {
	var out strings.Builder
	for i := range 9 {
		fmt.Fprintf(&out, "a.go:%d:one %d\n", i+1, i)
	}
	fmt.Fprintf(&out, "b.go:7:other\n")
	item := Item{ID: "search", Kind: "command", Command: "rg -n one", Output: out.String(), Completed: true,
		Actions: []agentproto.CommandActionMeta{{Kind: "search", Query: "one"}}}
	w := showCard(t, item, func(w *cardWindow) { w.host.there[cardProject+"/b.go"] = true })
	w.shows("a.go", "b.go", "one 0", "other")
	w.hides("one 6")
	w.click("b.go:7")
	if len(w.host.opened) != 1 || w.host.opened[0].Path != cardProject+"/b.go" || w.host.opened[0].Line != 7 {
		t.Fatalf("opened %+v", w.host.opened)
	}
	w.click("Show 3 more lines")
	w.settle()
	w.shows("one 6", "1/2")
}

func TestChangesCardJumpsToAFile(t *testing.T) {
	w := showCard(t, changeItem(3))
	w.shows("f0.go", "f2.go", "file 0 line 1")
	w.hides("file 1 line 1", "1/3")
	w.click("Show 55 more lines")
	w.settle()
	st := &w.session.ToolCard("change").scroll
	w.click("Jump to file 1/3")
	w.settle()
	at := w.options("f2.go")
	if len(at) != 2 {
		t.Fatalf("the file is not in the menu and above its lines: %+v", at)
	}
	w.ClickAt(at[1])
	w.settle()
	w.shows("file 2 line 0")
	w.ctx.Do(func() {
		if st.Y() < 500 {
			t.Errorf("it went to %v", st.Y())
		}
	})
	// The header of the file stays in view.
	w.Scroll(ui.Point{X: 200, Y: 120}, 0, -60)
	if at := w.place("f1.go"); at.Y > 40 {
		t.Fatalf("the header of the file is at %v", at.Y)
	}
}

func TestPlanCardListsItsSteps(t *testing.T) {
	var body strings.Builder
	for i := range 9 {
		fmt.Fprintf(&body, "- [ ] Step **%d**\n", i+1)
	}
	w := showCard(t, Item{ID: "plan", Kind: "plan", Text: body.String()})
	w.shows("Step 1", "Step 6")
	w.hides("Step 7", "**")
	w.click("Show 3 more lines")
	w.settle()
	w.shows("Step 9")
}

func TestToolCardShowsWhatItGotAndGave(t *testing.T) {
	w := showCard(t, Item{ID: "mcp", Kind: "mcp_tool", Query: `{"id": 4}`, Output: `{"name": "Kong"}`, Completed: true})
	w.shows(`{"id": 4}`, `{"name": "Kong"}`)
	w.change(func() { w.item.Output = "## Found\n**two** pages" })
	w.shows("Found", "two pages")
	w.hides("##", "**")
	w.change(func() { w.item.Status = "failed" })
	w.shows("## Found")
}

func TestAnsweredSecretIsNotRepeated(t *testing.T) {
	w := showCard(t, Item{ID: "ask", Kind: "user_input", Text: "hunter2", ApprovalOutcome: "answered", HandlerAttribution: "user"})
	w.shows("Answered")
	w.hides("hunter2")
}

func TestHostDrawsTheOtherCards(t *testing.T) {
	w := showCard(t, Item{ID: "hook", Kind: "hook", Output: "one\ntwo"}, func(w *cardWindow) {
		w.host.prep = func(args TraceStepCardArgs) (CardPrep, bool) {
			return CardPrep{RenderBody: func(bool) { ui.Text("the hook of " + args.Item.ID) }}, args.Item.Kind == "hook"
		}
	})
	w.shows("the hook of hook")
	w.change(func() { w.item.Kind = "other" })
	w.shows("one", "two")
}

func TestPictureCardShowsThePicture(t *testing.T) {
	w := showCard(t, Item{ID: "look", Kind: "image_view", Query: cardProject + "/shot.png"}, func(w *cardWindow) {
		w.image = func(ctrl *Controller) *ImageView {
			return ctrl.LoadImageView("pane", cardProject, cardProject+"/shot.png", func() bool { return true })
		}
	})
	w.shows("shot.png")
	picture := &ThumbEntry{Loaded: true, OK: true, W: 40, H: 20, Size: 2048, CheckedAt: time.Now()}
	picture.Src = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 40, 20)))
	w = showCard(t, w.item, func(next *cardWindow) {
		next.host.ready = true
		next.image = func(ctrl *Controller) *ImageView {
			ctrl.SeedThumb([]string{cardProject + "/shot.png"}, picture)
			return ctrl.LoadImageView("pane", cardProject, cardProject+"/shot.png", func() bool { return true })
		}
	})
	w.shows("40×20")
	if info, ok := w.button(w.tx().AgentPreviewFileTooltip("shot.png")); !ok || info.Bounds.W != 40 {
		t.Fatalf("the picture is %+v", info)
	}
}

// Pictures a command made are below what it printed.
func TestCommandShowsThePicturesItMade(t *testing.T) {
	item := Item{ID: "run", Kind: "command", Command: "make", Output: "/tmp/none/a.png\nsome text\n/tmp/none/b.mp3\n", Completed: true}
	w := showCard(t, item)
	w.shows("a.png", "b.mp3")
	w.click(w.tx().AgentPreviewFileTooltip("a.png"))
	if len(w.host.opened) != 1 || w.host.opened[0].Path != "/tmp/none/a.png" {
		t.Fatalf("opened %+v", w.host.opened)
	}
	w.change(func() { w.item.Status = "failed" })
	if _, ok := w.button(w.tx().AgentPreviewFileTooltip("a.png")); ok {
		t.Fatal("a command that failed shows pictures")
	}
}
