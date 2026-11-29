//go:build !ios && !android

package main

import (
	"fmt"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func buildLargeMarkdownFixtureRoot() string {
	var b strings.Builder
	b.WriteString("# Architecture Spec\n\n")
	b.WriteString("Overview paragraph referencing [ref-link][arch-ref] and `ext_view_bridge.go`.\n\n")
	b.WriteString("```mermaid\ngraph LR\n  A[Client] --> B[Gateway]\n  B --> C[Node]\n```\n\n")
	for g := 1; g <= 26; g++ {
		fmt.Fprintf(&b, "## Group %d: Section Heading %d\n\n", g, g)
		fmt.Fprintf(&b, "Summary for group %d with `/proc/net/tcp`, `/api/control`, and `127.0.0.1:<port>`.\n\n", g)
		for i := 1; i <= 10; i++ {
			fmt.Fprintf(&b, "%d. Ordered item %d.%d describing streaming behavior and `workspace.ports.list`.\n", i, g, i)
		}
		b.WriteString("\n```go\nfunc handler() error {\n\treturn nil\n}\n```\n\n")
	}
	b.WriteString("[arch-ref]: https://example.com/spec\n")
	return b.String()
}

func TestFilePreviewMarkdownVirtualScrollAndCodeLinkCache(t *testing.T) {
	a, proj, _, chatBlk, _ := seedDesktopFPSApp(t, 20, 4, 0)
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.FadeInactive = "Surface & Content"

	mdPath := filepath.Join(proj.RootPath, "large_spec.md")
	if err := os.WriteFile(mdPath, []byte(buildLargeMarkdownFixtureRoot()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj.RootPath, "ext_view_bridge.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatBlk.ID, proj.RootPath, kit.FilePreviewTarget{Path: mdPath})
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	fpID := win.FocusedBlockID
	win.FocusedBlockID = chatBlk.ID

	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 1440, 900, ui.TesterOptions{Preferences: prefs, Dark: false})
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tt.SetVibrancy(true)
	for range 10 {
		tt.Advance(40 * time.Millisecond)
		tt.Frame()
	}

	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Group 8: Section Heading 8") {
			t.Fatalf("expected offscreen Group 8 heading not to be mounted at scrollY=0")
		}
	}

	bounds := wl.Blocks[fpID].LastBounds
	cx, cy := bounds.X+bounds.W*0.5, bounds.Y+bounds.H*0.5
	for range 18 {
		tt.Scroll(cx, cy, 0, 120)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	foundMoved := false
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Architecture Spec") {
			foundMoved = true
			break
		}
	}
	if foundMoved {
		t.Fatalf("expected scrolling down in virtual markdown to move top heading offscreen")
	}

	for range 25 {
		tt.Scroll(cx, cy, 0, -400)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	foundArch := false
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Architecture Spec") {
			foundArch = true
			break
		}
	}
	if !foundArch {
		t.Fatalf("expected scrolling back to top to mount Architecture Spec heading")
	}
}
