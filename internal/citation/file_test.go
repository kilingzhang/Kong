package citation

import (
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
			sent := ExpandForProvider(draft)
			if !strings.HasPrefix(sent, "look at [attached-file-1] please") || !strings.Contains(sent, tc.cit.Path) {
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
