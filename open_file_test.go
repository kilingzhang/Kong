package main

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// A file that another app of the phone shares with Kong asks for the computer
// it goes to.
func TestSharedFileAsksWhichComputerItGoesTo(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	a.winLifecycle.runtimeReady = false
	path := filepath.Join(t.TempDir(), "My notes 50%.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Kong may start for it, and iOS names the file by its URL.
	a.handleOpenFile((&url.URL{Path: path}).EscapedPath())
	if a.subsystems.devices.SendFiles.Open {
		t.Fatal("asked before Kong was ready")
	}
	a.winLifecycle.runtimeReady = true
	a.drainPendingOpenFiles()

	tt := ui.NewTesterWith(func() { a.renderGlobalRemoteModals(kit.Colors(false), false) }, 402, 700,
		ui.TesterOptions{Now: time.Now(), Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	t.Cleanup(tt.Close)
	tt.Frame()
	tx := a.tx()
	if want := "My notes 50%.txt · 5 B"; !tt.HasText(tx.SendFilesTitle()) || !tt.HasText(want) {
		t.Fatalf("the phone shows %v, want %q", tt.Texts(), want)
	}
}

func TestPicturesKeepTheNamesOfTheLibrary(t *testing.T) {
	dir := t.TempDir()
	var picked, want []string
	for _, file := range [][2]string{{"0-IMG_1.jpeg", "0/IMG_1.jpeg"}, {"1-IMG_1.jpeg", "1/IMG_1.jpeg"}, {"2-2026-12-31.mp4", "2/2026-12-31.mp4"}, {"IMG-3.png", "IMG-3.png"}} {
		picked, want = append(picked, filepath.Join(dir, file[0])), append(want, filepath.Join(dir, file[1]))
		if err := os.WriteFile(picked[len(picked)-1], nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := libraryNames(picked)
	if !slices.Equal(got, want) {
		t.Fatalf("names are %v, want %v", got, want)
	}
	for _, path := range got {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}
