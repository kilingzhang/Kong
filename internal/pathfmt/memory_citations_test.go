package pathfmt

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReadMemoryCitationSources(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dir := filepath.Join(home, "memories")
	path := filepath.Join(dir, "references", "note.md")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("heading\r\nfirst\r\n\r\nthird\r\nfourth\r\nfifth\r\nsixth"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside.md")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside.md", filepath.Join(dir, "outside-link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("references/note.md", filepath.Join(dir, "inside-link.md")); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		entry agentproto.MemoryCitationEntryMeta
		want  agentproto.MemoryCitationSource
	}{
		{
			entry: agentproto.MemoryCitationEntryMeta{Path: "references/note.md", LineStart: 2, LineEnd: 4},
			want:  agentproto.MemoryCitationSource{Path: path, Excerpt: "first\n\nthird"},
		},
		{
			entry: agentproto.MemoryCitationEntryMeta{Path: "references/note.md", LineStart: 2, LineEnd: 7},
			want:  agentproto.MemoryCitationSource{Path: path, Excerpt: "first\n\nthird\nfourth", Truncated: true},
		},
		{
			entry: agentproto.MemoryCitationEntryMeta{Path: "inside-link.md", LineStart: 7, LineEnd: 7},
			want:  agentproto.MemoryCitationSource{Path: filepath.Join(dir, "inside-link.md"), Excerpt: "sixth"},
		},
		{
			entry: agentproto.MemoryCitationEntryMeta{Path: "references/note.md", LineStart: 7, LineEnd: 8},
			want:  agentproto.MemoryCitationSource{Path: path},
		},
		{
			entry: agentproto.MemoryCitationEntryMeta{Path: "references/note.md", LineStart: 2},
			want:  agentproto.MemoryCitationSource{Path: path, Excerpt: "first"},
		},
		{entry: agentproto.MemoryCitationEntryMeta{Path: "missing.md", LineStart: 1, LineEnd: 1}},
		{entry: agentproto.MemoryCitationEntryMeta{Path: "outside-link.md", LineStart: 1, LineEnd: 1}},
		{entry: agentproto.MemoryCitationEntryMeta{Path: "../outside.md", LineStart: 1, LineEnd: 1}},
		{entry: agentproto.MemoryCitationEntryMeta{Path: "references/../inside-link.md", LineStart: 1, LineEnd: 1}},
		{entry: agentproto.MemoryCitationEntryMeta{Path: path, LineStart: 1, LineEnd: 1}},
		{entry: agentproto.MemoryCitationEntryMeta{Path: "references", LineStart: 1, LineEnd: 1}},
		{},
	}
	entries := make([]agentproto.MemoryCitationEntryMeta, len(tests))
	for i, tt := range tests {
		entries[i] = tt.entry
	}
	got := ReadMemoryCitationSources(context.Background(), entries)
	if len(got) != len(tests) {
		t.Fatalf("got %d results for %d citations", len(got), len(tests))
	}
	for i, tt := range tests {
		if got[i] != tt.want {
			t.Errorf("source %d (%+v) = %+v, want %+v", i, tt.entry, got[i], tt.want)
		}
	}
}

func TestReadMemoryCitationSourcesPreviewLimits(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dir := filepath.Join(home, "memories")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "note.md")
	read := func(contents string) agentproto.MemoryCitationSource {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return ReadMemoryCitationSources(context.Background(), []agentproto.MemoryCitationEntryMeta{
			{Path: "note.md", LineStart: 1, LineEnd: 1},
		})[0]
	}

	if got := read(strings.Repeat("語", memoryCitationPreviewRunes+1)); !got.Truncated || !utf8.ValidString(got.Excerpt) || utf8.RuneCountInString(got.Excerpt) != memoryCitationPreviewRunes {
		t.Errorf("multibyte preview has %d runes, valid %v, truncated %v", utf8.RuneCountInString(got.Excerpt), utf8.ValidString(got.Excerpt), got.Truncated)
	}
	for _, text := range []string{"invalid\xff", "binary\x00", strings.Repeat("x", memoryCitationReadLimit) + "\n"} {
		if got := read(text); got != (agentproto.MemoryCitationSource{Path: path}) {
			t.Errorf("unavailable preview has path %q, excerpt length %d, truncated %v", got.Path, len(got.Excerpt), got.Truncated)
		}
	}
	if got := read("first\n" + strings.Repeat("x", memoryCitationReadLimit)); got != (agentproto.MemoryCitationSource{Path: path, Excerpt: "first"}) {
		t.Errorf("preview from complete line of a capped file = %+v", got)
	}
}
