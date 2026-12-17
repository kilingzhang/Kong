package citation

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFileCitationRoundTrip(t *testing.T) {
	excerpt := "\tif a < b && c > d {\n\t\treturn \"</assistant_citations> $x @y\"\n\t}"
	for _, tc := range []struct {
		name, label string
		cit         Citation
	}{
		{"whole file", "main.go", Citation{Version: Version, Path: "/repo/main.go"}},
		{"folder", "ui/", Citation{Version: Version, Path: "/repo/ui/"}},
		{"lines", "main.go:3-5", Citation{Version: Version, Path: "/repo/main.go", StartLine: 3, EndLine: 5, Text: excerpt}},
		{"one line", "a b (1).go:7", Citation{Version: Version, Path: "/repo/a b (1).go", StartLine: 7, EndLine: 7}},
		{"windows file lines", "a.py:3-5", Citation{Version: Version, Path: `F:\Game\g0\docs\a.py`, StartLine: 3, EndLine: 5, Text: excerpt}},
		{"windows folder", "docs/", Citation{Version: Version, Path: `F:\Game\g0\docs\`}},
		{"diff excerpt", "main.go · if a < b && c > d { return \"…", Citation{Version: Version, Path: "/repo/main.go", Text: excerpt, Diff: true}},
		{"other machine", "main.go · x", Citation{Version: Version, Path: "/repo/main.go", Text: "x", EnvironmentID: "studio"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Label(tc.cit); got != tc.label {
				t.Fatalf("label = %q, want %q", got, tc.label)
			}
			draft := "look at " + Serialize(tc.cit) + " please"
			matches := Collect(draft)
			if len(matches) != 1 || matches[0].Citation != tc.cit {
				t.Fatalf("collect = %+v, want %+v", matches, tc.cit)
			}
			// Drafts are scanned for $skills and @mentions, which a link must not leak.
			if strings.ContainsAny(matches[0].Source, "$@\n") {
				t.Fatalf("link leaks raw content: %s", matches[0].Source)
			}
			wantPathJSON, err := json.Marshal(tc.cit.Path)
			if err != nil {
				t.Fatalf("marshal path: %v", err)
			}
			sent := ExpandForProvider(draft)
			if !strings.HasPrefix(sent, "look at [attached-file-1] please") || !strings.Contains(sent, string(wantPathJSON)) {
				t.Fatalf("provider prompt = %s", sent)
			}
			if strings.Count(sent, ProviderTagClosed) != 1 || strings.Contains(sent, "environmentId\": \"\"") {
				t.Fatalf("provider block = %s", sent)
			}
			if got := RestoreInPrompt(sent); got != draft {
				t.Fatalf("restore = %q, want %q", got, draft)
			}
			if _, entries, ok := SplitProviderBlock(sent); !ok || len(entries) != 1 || entries[0].Citation != tc.cit {
				t.Fatalf("split = %+v", entries)
			}
		})
	}
}

func TestFileCitationBesideQuoteNumbersSeparately(t *testing.T) {
	quote := Citation{Version: Version, EnvironmentID: "local", ThreadID: "t", MessageID: "m", Text: "quoted", End: 6}
	file := Citation{Version: Version, Path: "/a.go"}
	draft := Serialize(quote) + " " + Serialize(file)
	sent := ExpandForProvider(draft)
	if !strings.HasPrefix(sent, "[assistant-quote-1] [attached-file-1]") {
		t.Fatalf("provider prompt = %s", sent)
	}
	if got := RestoreInPrompt(sent); got != draft {
		t.Fatalf("restore = %q", got)
	}
}

func TestFileCitationCommentRoundTrip(t *testing.T) {
	cit := WithComment(Citation{
		Version: Version, Path: "/repo/main.go", StartLine: 3, EndLine: 5, Text: "if a < b {",
	}, "  Move this into a helper.  ")
	if Comment(cit) != "Move this into a helper." {
		t.Fatalf("comment not trimmed: %q", Comment(cit))
	}
	draft := "Please " + Serialize(cit) + " now"
	matches := Collect(draft)
	if len(matches) != 1 {
		t.Fatalf("collect = %+v", matches)
	}
	if got := Comment(matches[0].Citation); got != "Move this into a helper." {
		t.Fatalf("collected comment = %q", got)
	}
	expanded := ExpandForProvider(draft)
	if !strings.Contains(expanded, `"comment": "Move this into a helper."`) {
		t.Fatalf("provider block lacks comment:\n%s", expanded)
	}
	if got := RestoreInPrompt(expanded); got != draft {
		t.Fatalf("restore = %q, want %q", got, draft)
	}
	if plain := ToPlainText(draft); !strings.Contains(plain, "Comment: Move this into a helper.") {
		t.Fatalf("plain text lacks comment: %q", plain)
	}
	long := cit
	long.Comment = assistantCitationTestPtr(strings.Repeat("x", MaxCommentLength+1))
	if long.Valid() {
		t.Fatal("file citation accepted an oversized comment")
	}
}

func TestFileCitationRejectsBadLinks(t *testing.T) {
	for _, href := range []string{
		HrefPrefix + "file?text=x",
		HrefPrefix + "file?path=/a&line=5&end_line=2",
		HrefPrefix + "file?path=/a&end_line=2",
		HrefPrefix + "file?path=/a&unknown=1",
		HrefPrefix + "file?path=/a&path=/b",
	} {
		if c, ok := ParseHref(href); ok {
			t.Fatalf("accepted %s as %+v", href, c)
		}
	}
}

func TestMediaCitationRoundTripAndExpansion(t *testing.T) {
	items := []Citation{
		{
			Version:   Version,
			Path:      "/tmp/shot.png",
			MediaKind: "localImage",
			Name:      "shot.png",
			Detail:    "auto",
			MimeType:  "image/png",
		},
		{
			Version:   Version,
			Path:      "/tmp/demo.mp4",
			MediaKind: "localVideo",
			Name:      "demo.mp4",
			MimeType:  "video/mp4",
		},
		{
			Version:    Version,
			Path:       "/tmp/voice-1.m4a",
			MediaKind:  "localAudio",
			Name:       "voice-1.m4a",
			DurationMs: 12000,
			MimeType:   "audio/mp4",
		},
		{
			Version:   Version,
			Path:      "/tmp/trace.log",
			MediaKind: "file",
			Name:      "trace.log",
		},
		{
			Version:   Version,
			MediaURL:  "https://example.com/clip.mp4",
			MediaKind: "video",
			Name:      "clip.mp4",
		},
	}

	var parts []string
	for _, want := range items {
		if !want.Valid() || !want.IsFile() || !want.IsMedia() {
			t.Fatalf("expected valid media citation, got %+v", want)
		}
		if Label(want) == "" {
			t.Fatalf("empty label for %+v", want)
		}
		parts = append(parts, Serialize(want))
	}

	draft := "Compare " + parts[0] + " and " + parts[1] + " with " + parts[2] + " / " + parts[3] + " / " + parts[4]
	expanded := ExpandForProvider(draft)
	if strings.Contains(expanded, "[citation:") {
		t.Fatalf("expected expanded prompt without raw citations, got %q", expanded)
	}
	restored := RestoreInPrompt(expanded)
	if restored != draft {
		t.Fatalf("RestoreInPrompt mismatch:\n got: %q\nwant: %q", restored, draft)
	}
	matches := Collect(restored)
	if len(matches) != len(items) {
		t.Fatalf("Collect got %d matches, want %d", len(matches), len(items))
	}
	for i, m := range matches {
		if m.Citation != items[i] {
			t.Fatalf("match %d = %+v, want %+v", i, m.Citation, items[i])
		}
	}
}

func TestRewriteFilePaths(t *testing.T) {
	localImg := "/private/var/mobile/tmp/shot.png"
	remoteImg := "/Users/dev/.kong/uploads/shot.png"
	localVid := "/var/folders/tmp/demo.mp4"
	remoteVid := "/Users/dev/.kong/uploads/demo.mp4"
	keptFile := "/Users/dev/Kong/README.md"

	draft := "Look at " + Serialize(Citation{
		Version: Version, Path: localImg, MediaKind: "localImage", Name: "shot.png",
	}) + " and " + Serialize(Citation{
		Version: Version, Path: localVid, MediaKind: "localVideo", Name: "demo.mp4",
	}) + " beside " + Serialize(Citation{
		Version: Version, Path: keptFile, MediaKind: "file", Name: "README.md",
	})

	uploaded := map[string]string{
		localImg: remoteImg,
		localVid: remoteVid,
	}

	// Rewriting unexpanded draft rewrites inline file citation links cleanly.
	rewrittenDraft := RewriteFilePaths(draft, uploaded)
	matches := Collect(rewrittenDraft)
	if len(matches) != 3 {
		t.Fatalf("expected 3 inline matches, got %d", len(matches))
	}
	if matches[0].Citation.Path != remoteImg || matches[1].Citation.Path != remoteVid || matches[2].Citation.Path != keptFile {
		t.Fatalf("unexpected rewritten inline paths: %+v", []string{matches[0].Citation.Path, matches[1].Citation.Path, matches[2].Citation.Path})
	}

	// Rewriting expanded provider prompt preserves markers/tags while swapping local paths for uploaded remote paths.
	expanded := ExpandForProvider(draft)
	rewrittenExpanded := RewriteFilePaths(expanded, uploaded)
	if strings.Contains(rewrittenExpanded, localImg) || strings.Contains(rewrittenExpanded, localVid) {
		t.Fatalf("expanded prompt still leaks client local path:\n%s", rewrittenExpanded)
	}
	if !strings.Contains(rewrittenExpanded, remoteImg) || !strings.Contains(rewrittenExpanded, remoteVid) {
		t.Fatalf("expanded prompt missing rewritten remote paths:\n%s", rewrittenExpanded)
	}
	_, entries, ok := SplitProviderBlock(rewrittenExpanded)
	if !ok || len(entries) != 3 || entries[0].Citation.Path != remoteImg || entries[1].Citation.Path != remoteVid || entries[2].Citation.Path != keptFile {
		t.Fatalf("unexpected SplitProviderBlock entries after rewrite: ok=%v entries=%+v", ok, entries)
	}
}
