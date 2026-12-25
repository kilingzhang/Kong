package explorer

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

// folderServer is another computer with a project at /p. Names that end in a
// slash are folders.
type folderServer struct {
	holds map[string][]string
	asked []string // "fs.list /p"
	// answering runs while a question is on its way.
	answering func(method, dir string)
	failure   error
}

func (s *folderServer) entries(dir string) []kongrpc.FSEntry {
	var out []kongrpc.FSEntry
	for _, name := range s.holds[dir] {
		name, isDir := strings.CutSuffix(name, "/")
		out = append(out, kongrpc.FSEntry{Name: name, Path: path.Join(dir, name), IsDir: isDir})
	}
	return out
}

func (s *folderServer) call(_ context.Context, _, method string, in, out any) error {
	var dir string
	switch in := in.(type) {
	case kongrpc.FSListInput:
		dir = in.Path
	case kongrpc.FSListAheadInput:
		dir = strings.Join(in.Folders, " ")
	case kongrpc.FSGitInfoInput:
		dir = in.Path
	}
	s.asked = append(s.asked, method+" "+dir)
	if s.answering != nil {
		s.answering(method, dir)
	}
	if s.failure != nil {
		return s.failure
	}
	switch out := out.(type) {
	case *kongrpc.FSListOutput:
		if s.holds[dir] == nil {
			return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "directory does not exist")
		}
		*out = kongrpc.FSListOutput{Path: dir, Entries: s.entries(dir)}
	case *kongrpc.FSListAheadOutput:
		for _, folder := range in.(kongrpc.FSListAheadInput).Folders {
			if s.holds[folder] != nil {
				out.Folders = append(out.Folders, kongrpc.FSFolder{Path: folder, Entries: s.entries(folder)})
			}
		}
	case *kongrpc.FSGitInfoOutput:
		*out = kongrpc.FSGitInfoOutput{IsRepo: true, Root: "/p", Branch: "main", Files: map[string]string{"main.go": "M"}}
	}
	return nil
}

// questions returns what was asked since the last call.
func (s *folderServer) questions(method string) []string {
	var dirs []string
	for _, q := range s.asked {
		if dir, ok := strings.CutPrefix(q, method+" "); ok {
			dirs = append(dirs, dir)
		}
	}
	s.asked = nil
	slices.Sort(dirs)
	return dirs
}

func newFolderTest(t *testing.T) (*folderServer, *fakeHost, *Controller, func(id string) *testpreview.Tester) {
	t.Helper()
	server := &folderServer{holds: map[string][]string{
		"/p":              {"docs/", "src/", ".git/", "main.go", "readme.md"},
		"/p/docs":         {"guide.md"},
		"/p/src":          {"ui/", "app.go"},
		"/p/src/ui":       {"icons/", "view.go"},
		"/p/src/ui/icons": {"a.svg"},
	}}
	h, ex, blk := newExplorerTestHarness("/p")
	h.usesGateway = true // another computer
	h.callServerFn = server.call
	open := func(id string) *testpreview.Tester {
		if _, ok := h.blocks[id]; !ok {
			other := blk
			other.ID, other.ExplorerExpanded = id, map[string]bool{}
			h.blocks[id] = other
		}
		tt := testpreview.NewTester(t, func(c *ui.Context) {
			ex.RenderExplorerBlock(c, RenderExplorerOpts{Theme: c.Theme(), Palette: kit.Colors(false), BlockID: id, PaneW: 380})
		}, 380, 620)
		tt.Frame()
		return tt
	}
	return server, h, ex, open
}

func wantTexts(t *testing.T, tt *testpreview.Tester, want ...string) {
	t.Helper()
	for _, text := range want {
		if !tt.HasText(text) {
			t.Fatalf("%q is not on screen: %v", text, tt.Texts())
		}
	}
}

func wantQuestions(t *testing.T, server *folderServer, method string, want ...string) {
	t.Helper()
	if got := server.questions(method); !slices.Equal(got, want) {
		t.Fatalf("%s asked for %q, want %q", method, got, want)
	}
}

// A tree keeps showing what it knew while the computer answers, and shows
// what is new in place.
func TestTreeStaysWhileItRefreshes(t *testing.T) {
	server, h, ex, open := newFolderTest(t)
	tt := open("exp-1")
	testClick(t, tt, "src")
	tt.Frame()
	wantTexts(t, tt, "main.go", "app.go", "ui")

	ep := ex.ensureExplorerPane("exp-1")
	blk := h.blocks["exp-1"]
	var shown []string
	server.answering = func(method, _ string) {
		if method == "fs.list" {
			shown = shown[:0]
			for _, row := range ex.explorerRows(&blk, ep) {
				shown = append(shown, row.Name)
			}
		}
	}
	server.holds["/p"] = []string{"docs/", "src/", "main.go", "new.go", "readme.md"}
	server.asked = nil
	ex.RefreshExplorerPane("exp-1")
	if !slices.Contains(shown, "main.go") || !slices.Contains(shown, "app.go") {
		t.Fatalf("while it asked, the tree showed %v", shown)
	}
	wantQuestions(t, server, "fs.list", "/p", "/p/src")
	tt.Frame()
	wantTexts(t, tt, "main.go", "app.go", "new.go")
}

// A computer that cannot be asked takes nothing off the screen. The tab says
// so, and catches up once the computer is back.
func TestUnreachableComputerKeepsTheTree(t *testing.T) {
	server, _, ex, open := newFolderTest(t)
	tt := open("exp-1")
	notice := locales.In("en").AgentSessionRefreshFailed()

	server.failure = kongproto.ErrDeadlineExceeded("no answer")
	server.holds["/p"] = append(server.holds["/p"], "new.go")
	ex.RefreshExplorerPane("exp-1")
	tt.Frame()
	wantTexts(t, tt, "main.go", "src", notice)
	saveUpgradeSnapshot(t, "explorer-out-of-date", tt)
	server.asked = nil
	tt.Frame()
	wantQuestions(t, server, "fs.list") // not in every frame

	server.failure = nil
	ex.RetryDisconnectedExplorers(kit.LocalServerID)
	tt.Frame()
	wantTexts(t, tt, "main.go", "new.go")
	if tt.HasText(notice) {
		t.Fatal("the tab still says that it could not ask")
	}

	// Another tab shows what this one knows. Where nothing is known, the error
	// stands in the middle until the computer is back.
	server.failure = errors.New("no road")
	wantTexts(t, open("exp-2"), "new.go")
	ex.known = newSeen[knownFolder](knownEntries)
	third := open("exp-3")
	wantTexts(t, third, locales.In("en").ExplorerError())
	server.failure = nil
	ex.RetryAllDisconnectedExplorers()
	third.Frame()
	wantTexts(t, third, "new.go")
}

// A folder that is gone leaves with the listing of the one that had it.
func TestFolderThatIsGone(t *testing.T) {
	server, _, ex, open := newFolderTest(t)
	tt := open("exp-1")
	testClick(t, tt, "docs")
	tt.Frame()
	wantTexts(t, tt, "guide.md")

	delete(server.holds, "/p/docs")
	server.holds["/p"] = []string{"src/", "main.go"}
	// An agent took the file away, and the folder with it.
	ex.SyncExplorersAfterFileChange("s1", []agentproto.FileChangeMeta{{Path: "/p/docs/guide.md", Kind: "delete"}}, true)
	tt.Frame()
	tt.Frame()
	var names []string
	for _, row := range ex.ensureExplorerPane("exp-1").cachedRows {
		names = append(names, row.Name)
	}
	if !slices.Equal(names, []string{"src", "main.go"}) {
		t.Fatalf("after its folder went: %q", names)
	}
}

// What an agent changes asks about the folders that differ by it, not about
// the whole way down to them.
func TestAgentChangeAsksForItsFolder(t *testing.T) {
	server, h, ex, open := newFolderTest(t)
	tt := open("exp-1")
	testClick(t, tt, "src")
	tt.Frame()
	testClick(t, tt, "ui")
	tt.Frame()
	server.asked = nil

	changed := func(p string) {
		ex.SyncExplorersAfterFileChange("s1", []agentproto.FileChangeMeta{{Path: p, Kind: "add"}}, true)
		tt.Frame()
	}
	server.holds["/p/src/ui"] = []string{"icons/", "view.go", "button.go"}
	changed("/p/src/ui/button.go")
	wantQuestions(t, server, "fs.list", "/p/src/ui")
	wantTexts(t, tt, "button.go")

	// The way to this file is new.
	server.holds["/p/src"] = []string{"ui/", "net/", "app.go"}
	server.holds["/p/src/net"] = []string{"link.go"}
	changed("/p/src/net/link.go")
	wantQuestions(t, server, "fs.list", "/p/src")
	wantTexts(t, tt, "net")

	changed("/elsewhere/x.go")
	wantQuestions(t, server, "fs.list")

	// A closed folder is asked about when it opens again.
	ep, blk := ex.ensureExplorerPane("exp-1"), h.blocks["exp-1"]
	toggleSrc := func() {
		rows := ep.cachedRows
		ex.activateExplorerRow(nil, explorerActivateArgs{blk: &blk, ep: ep, root: "/p", rows: rows, index: explorerFindRowIndex(rows, "/p/src")})
		tt.Frame()
	}
	toggleSrc()
	server.asked = nil
	server.holds["/p/src/ui"] = append(server.holds["/p/src/ui"], "late.go")
	changed("/p/src/ui/late.go")
	wantQuestions(t, server, "fs.list")
	toggleSrc()
	wantTexts(t, tt, "late.go")
}

// A change while a folder is being listed may have come too late for the
// answer: the folder is asked about once more.
func TestChangeWhileAFolderIsListed(t *testing.T) {
	server, _, ex, open := newFolderTest(t)
	tt := open("exp-1")
	ep := ex.ensureExplorerPane("exp-1")
	server.asked = nil
	once := true
	server.answering = func(method, _ string) {
		if method == "fs.list" && once {
			once = false
			ep.outdateAround("/p/second.go")
		}
	}
	ep.outdateAround("/p/first.go")
	tt.Frame()
	tt.Frame()
	wantQuestions(t, server, "fs.list", "/p", "/p")
}

// Closed folders on screen are fetched before anyone opens them. A folder
// opens with what is known of it, and so does a second tab.
func TestFoldersOpenAtOnce(t *testing.T) {
	server, h, ex, open := newFolderTest(t)
	tt := open("exp-1")
	wantQuestions(t, server, "fs.list_ahead", "/p/docs /p/src") // .git stays out
	tt.Frame()
	wantQuestions(t, server, "fs.list_ahead")

	// No answer comes from now on, and still:
	server.failure = kongproto.ErrDeadlineExceeded("no answer")
	testClick(t, tt, "src")
	testClick(t, tt, "docs")
	tt.Frame()
	wantTexts(t, tt, "app.go", "guide.md")
	wantTexts(t, open("exp-2"), "main.go", "src")

	// This computer's folders need no fetching ahead.
	server.failure = nil
	h.usesGateway = false
	ex.known = newSeen[knownFolder](knownEntries)
	server.asked = nil
	open("exp-3")
	wantQuestions(t, server, "fs.list_ahead")

	// An older Kong is asked once.
	h.usesGateway = true
	ex.known = newSeen[knownFolder](knownEntries)
	server.answering = func(method, _ string) {
		server.failure = nil
		if method == "fs.list_ahead" {
			server.failure = kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown method")
		}
	}
	open("exp-4")
	open("exp-5")
	ex.known = newSeen[knownFolder](knownEntries)
	open("exp-6")
	if got := server.questions("fs.list_ahead"); len(got) != 1 {
		t.Fatalf("an older Kong was asked for %q", got)
	}
}

// A tab that comes back on screen asks again behind what it shows: commands
// of agents change files without a word.
func TestTreeThatShowsAgain(t *testing.T) {
	server, _, ex, _ := newFolderTest(t)
	hidden := false
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		if !hidden {
			ex.RenderExplorerBlock(c, RenderExplorerOpts{Theme: c.Theme(), Palette: kit.Colors(false), BlockID: "exp-1", PaneW: 380})
		}
	}, 380, 620)
	tt.Frame()
	server.asked = nil
	comeBack := func(after time.Duration) {
		hidden = true
		tt.Frame()
		for _, f := range ex.ensureExplorerPane("exp-1").folders {
			f.asked = time.Now().Add(-after)
		}
		hidden = false
		tt.Frame()
	}
	comeBack(time.Second)
	wantQuestions(t, server, "fs.list")
	comeBack(time.Minute)
	wantQuestions(t, server, "fs.list", "/p")
}

// The selection and the open file stay as files appear above them.
func TestSelectionStaysOnItsFile(t *testing.T) {
	server, _, ex, open := newFolderTest(t)
	tt := open("exp-1")
	ep := ex.ensureExplorerPane("exp-1")
	testClick(t, tt, "readme.md")
	tt.Frame()
	selected := func() string {
		row, _ := selectedExplorerEntry(ep, ep.cachedRows)
		return row.Name
	}
	server.holds["/p"] = []string{"docs/", "src/", "added.go", "main.go", "readme.md"}
	ex.RefreshExplorerPane("exp-1")
	tt.Frame()
	if got := selected(); got != "readme.md" || ep.previewSelPath != "/p/readme.md" {
		t.Fatalf("after a file came above it, %q is selected", got)
	}
	// A new file that lands on the selected row is chosen, not the old one.
	server.holds["/p"] = []string{"docs/", "src/", "added.go", "main.go", "notes.md", "readme.md"}
	ex.RefreshExplorerPane("exp-1")
	ep.pendingRevealPath = "/p/notes.md"
	tt.Frame()
	if got := selected(); got != "notes.md" {
		t.Fatalf("the new file is not selected but %q", got)
	}
}

// Git marks stay while Git cannot be asked, with the filter by them, and a new
// tab shows them at once.
func TestGitMarksStay(t *testing.T) {
	server, h, ex, open := newFolderTest(t)
	tt := open("exp-1")
	ep := ex.ensureExplorerPane("exp-1")
	ep.git.onlyChanged = true
	tt.Frame()

	server.failure = kongproto.ErrDeadlineExceeded("no answer")
	ex.SyncExplorersAfterFileChange("s1", []agentproto.FileChangeMeta{{Path: "/p/main.go", Kind: "update"}}, true)
	tt.Frame()
	if ep.git.files["main.go"] != "M" || !ep.git.onlyChanged || ep.git.branch != "main" {
		t.Fatalf("after a look that failed: %+v", ep.git)
	}
	server.asked = nil
	tt.Frame()
	wantQuestions(t, server, "fs.git_info")
	open("exp-2")
	if ex.ensureExplorerPane("exp-2").git.files["main.go"] != "M" {
		t.Fatal("a new tab does not show the marks that are known")
	}
	server.failure = nil
	server.asked = nil
	h.blocks["exp-2"] = BlockRef{}
	ex.RetryDisconnectedExplorers(kit.LocalServerID)
	tt.Frame()
	if got := server.questions("fs.git_info"); len(got) != 1 {
		t.Fatalf("Git was asked %d times once the computer was back", len(got))
	}
}

// Typing on ends the search for what was typed before, whose answer counts no
// more.
func TestTypingOnEndsTheSearch(t *testing.T) {
	server, h, ex, _ := newFolderTest(t)
	blk := h.blocks["exp-1"]
	ep := ex.ensureExplorerPane("exp-1")
	ep.reset("/p")
	var first context.Context
	h.callServerFn = func(ctx context.Context, id, method string, in, out any) error {
		search, ok := in.(kongrpc.FSSearchInput)
		if !ok {
			return server.call(ctx, id, method, in, out)
		}
		if search.Query == "ma" {
			first = ctx
			ep.triggerSearch(ex, &blk, "/p", kit.LocalServerID, "main")
		}
		out.(*kongrpc.FSSearchOutput).Entries = []kongrpc.FSSearchEntry{{Name: search.Query}}
		return nil
	}
	ep.triggerSearch(ex, &blk, "/p", kit.LocalServerID, "ma")
	if first == nil || first.Err() == nil {
		t.Fatal("the first search still runs")
	}
	if len(ep.search.entries) != 1 || ep.search.entries[0].Name != "main" || ep.search.searching {
		t.Fatalf("the search shows %+v", ep.search.entries)
	}
}

func TestWhatWasSeenStaysBounded(t *testing.T) {
	const limit = 1000
	known := newSeen[int](limit)
	at := func(n int) pathAt { return pathAt{"s", fmt.Sprintf("/d%d", n)} }
	for i := range 100 {
		known.keep(at(i), i, 50)
		known.look(at(0))
		if known.weight > limit {
			t.Fatalf("what is kept weighs %d", known.weight)
		}
	}
	if what, ok := known.look(at(0)); !ok || what != 0 {
		t.Fatal("what was looked at most went first")
	}
	if !known.has(at(99)) || known.has(at(1)) {
		t.Fatal("the newest went before the oldest")
	}
	if known.weight < limit/2 {
		t.Fatalf("only %d of %d are left", known.weight, limit)
	}
	known.keep(at(0), 7, 50)
	if what, _ := known.look(at(0)); what != 7 {
		t.Fatalf("the older one is still there: %d", what)
	}
	known.keep(at(200), 200, 3*limit)
	if !known.has(at(200)) || len(known.at) != 1 {
		t.Fatalf("a huge one shares its place with %d others", len(known.at)-1)
	}
	known.forgetIf(func(at pathAt, what int) bool { return at.server == "s" && what == 200 })
	if known.weight != 0 || len(known.at) != 0 {
		t.Fatalf("%d is left of nothing", known.weight)
	}
}
