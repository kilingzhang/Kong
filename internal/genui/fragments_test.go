package genui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveFragmentWritesFragment(t *testing.T) {
	stateDir := t.TempDir()
	saved, err := SaveFragment(stateDir, "sess-1", "<div class=\"viz\">42</div>", "  Q4 Revenue  ", "")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Title != "Q4 Revenue" {
		t.Errorf("title = %q", saved.Title)
	}
	if saved.Mode != FragmentModeInline {
		t.Errorf("mode = %q, want %q", saved.Mode, FragmentModeInline)
	}
	if !strings.HasPrefix(saved.Path, filepath.Join(stateDir, "cards")+string(os.PathSeparator)) {
		t.Errorf("path = %q, want under the state dir's cards", saved.Path)
	}
	if !strings.HasSuffix(saved.Path, ".html") || !strings.Contains(filepath.Base(saved.Path), "q4-revenue-") {
		t.Errorf("file name = %q", filepath.Base(saved.Path))
	}
	raw, err := os.ReadFile(saved.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "<div class=\"viz\">42</div>" {
		t.Errorf("saved content = %q", raw)
	}
}

func TestSaveFragmentReusesUnchangedContent(t *testing.T) {
	stateDir := t.TempDir()
	first, err := SaveFragment(stateDir, "sess-1", "<p>same</p>", "Card", FragmentModeWide)
	if err != nil {
		t.Fatal(err)
	}
	second, err := SaveFragment(stateDir, "sess-1", "<p>same</p>", "Card", FragmentModeWide)
	if err != nil {
		t.Fatal(err)
	}
	if first.Path != second.Path {
		t.Errorf("paths differ: %q and %q", first.Path, second.Path)
	}
	if first.Mode != FragmentModeWide {
		t.Errorf("mode = %q, want %q", first.Mode, FragmentModeWide)
	}
}

func TestSaveFragmentSeparatesSessions(t *testing.T) {
	stateDir := t.TempDir()
	one, err := SaveFragment(stateDir, "sess-1", "<p>one</p>", "Card", "")
	if err != nil {
		t.Fatal(err)
	}
	two, err := SaveFragment(stateDir, "sess-2", "<p>one</p>", "Card", "")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(one.Path) == filepath.Dir(two.Path) {
		t.Errorf("both sessions share %q", filepath.Dir(one.Path))
	}
}

func TestSaveFragmentRejectsInvalidFragments(t *testing.T) {
	stateDir := t.TempDir()
	cases := []struct {
		name     string
		fragment string
		want     error
	}{
		{"empty", "   ", ErrFragmentUndefined},
		{"document", "<!doctype html><p>x</p>", ErrFragmentDocument},
		{"html", "<html><body>x</body></html>", ErrFragmentDocument},
		{"oversize", strings.Repeat("x", MaxFragmentBytes+1), ErrFragmentTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := SaveFragment(stateDir, "sess-1", tc.fragment, "", ""); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
	if _, err := SaveFragment("", "sess-1", "<p>x</p>", "", ""); !errors.Is(err, ErrFragmentStore) {
		t.Fatalf("missing state dir err = %v", err)
	}
}

func TestSaveFragmentPrunesOldFragments(t *testing.T) {
	stateDir := t.TempDir()
	var last string
	for i := 0; i < fragmentsPerSession+8; i++ {
		saved, err := SaveFragment(stateDir, "sess-1", fmt.Sprintf("<p>card %d</p>", i), "Card", "")
		if err != nil {
			t.Fatal(err)
		}
		last = saved.Path
	}
	entries, err := os.ReadDir(filepath.Dir(last))
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".html") {
			files++
		}
	}
	if files > fragmentsPerSession {
		t.Errorf("kept %d fragments, want at most %d", files, fragmentsPerSession)
	}
	if _, err := os.Stat(last); err != nil {
		t.Errorf("newest fragment was pruned: %v", err)
	}
}

func TestFragmentSlugKeepsReadableTitle(t *testing.T) {
	cases := map[string]string{
		"Q4 Revenue / Chart": "q4-revenue-chart",
		"收入概览":               "收入概览",
		"  --  ":             "",
		strings.Repeat("a", fragmentSlugRunes+10): strings.Repeat("a", fragmentSlugRunes),
	}
	for title, want := range cases {
		if got := fragmentSlug(title); got != want {
			t.Errorf("fragmentSlug(%q) = %q, want %q", title, got, want)
		}
	}
}
