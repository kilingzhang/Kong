package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

"kong/internal/kongproto"
	"kong/internal/testpreview"
)

func TestTerminalHeaderHidesDuplicateCwdChip(t *testing.T) {
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	tt.Frame()

	blkID := a.openNewTerminalInWorkspace("tab", "")
	if blkID == "" {
		t.Fatal("expected a new terminal block")
	}
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	if blk == nil {
		t.Fatal("expected terminal block in layout")
	}
	blk.TerminalID = "term-header-cwd-dup"
	tt.Frame()

	a.term.HandleEvent(kongproto.Event{TerminalID: blk.TerminalID, Kind: "title", Title: "dev@dev:~/sample-corner-store"})
	a.term.HandleEvent(kongproto.Event{TerminalID: blk.TerminalID, Kind: "cwd", Cwd: "/sample-corner-store"})
	tt.Frame()

	if !hasAccessContaining(tt, "dev@dev:~/sample-corner-store") {
		t.Fatalf("expected terminal title in header, access=%v", tt.AccessAll())
	}
	if hasExactAccessName(tt, "/sample-corner-store") {
		t.Fatalf("expected cwd chip hidden when the title already shows the cwd, access=%v", tt.AccessAll())
	}
	saveTerminalHeaderSnapshot(t, tt, "title-shows-cwd")

	a.term.HandleEvent(kongproto.Event{TerminalID: blk.TerminalID, Kind: "title", Title: "npm run dev"})
	tt.Frame()
	if !hasExactAccessName(tt, "/sample-corner-store") {
		t.Fatalf("expected cwd chip when the title does not show the cwd, access=%v", tt.AccessAll())
	}
	saveTerminalHeaderSnapshot(t, tt, "title-without-cwd")
}

func saveTerminalHeaderSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "terminal-header-"+name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func hasExactAccessName(tt *testpreview.Tester, name string) bool {
	for _, info := range tt.AccessAll() {
		if info.Name == name {
			return true
		}
	}
	return false
}
