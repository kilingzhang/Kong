package markdown

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/ui/kit"
	"kong/locales"
)

func TestResolveMediaCandidates(t *testing.T) {
	base := t.TempDir()
	got := ResolveMediaCandidates("assets/demo%20clip.mp4", base, false, kit.IsVideoPreviewExt)
	if len(got) != 2 {
		t.Fatalf("expected raw + unescaped candidates, got %v", got)
	}
	if !strings.HasSuffix(got[0], filepath.Join("assets", "demo%20clip.mp4")) ||
		!strings.HasSuffix(got[1], filepath.Join("assets", "demo clip.mp4")) {
		t.Fatalf("unexpected resolved candidates: %v", got)
	}
	if remoteGot := ResolveMediaCandidates("~/Library/clip.mp4", base, true, kit.IsVideoPreviewExt); len(remoteGot) != 1 || remoteGot[0] != "~/Library/clip.mp4" {
		t.Fatalf("expected remote tilde path normalized, got %v", remoteGot)
	}
	if netGot := ResolveMediaCandidates("https://example.com/a.mp4", base, false, kit.IsVideoPreviewExt); len(netGot) != 0 {
		t.Fatalf("expected non-file URL filtered out, got %v", netGot)
	}
}

func TestSizeInlineVideoCardAndFormatRelativeTime(t *testing.T) {
	w, h := SizeInlineVideoCard(786, 1704, InlineMarkdownVideoMaxWidth, InlineMarkdownVideoMaxStageHeight)
	if w != InlineMarkdownVideoMinActiveWidth || h != InlineMarkdownVideoMaxStageHeight {
		t.Fatalf("portrait video size = %.0fx%.0f, want %.0fx%.0f", w, h, InlineMarkdownVideoMinActiveWidth, InlineMarkdownVideoMaxStageHeight)
	}
	tx := locales.In("en")
	now := time.Unix(1_700_000_120, 0)
	if got := FormatRelativeTime(now, now.Add(-2*time.Second), tx); got != tx.MdTokenRelativeNow() {
		t.Fatalf("recent timestamp = %q, want %q", got, tx.MdTokenRelativeNow())
	}
	if got := FormatRelativeTime(now, now.Add(-90*time.Second), tx); got != tx.MdTokenRelativeMinutesAgo("1") {
		t.Fatalf("90s ago = %q, want %q", got, tx.MdTokenRelativeMinutesAgo("1"))
	}
}

func TestIsChineseLocaleAndExtractShellCommand(t *testing.T) {
	if !IsChineseLocale("zh-Hans") || IsChineseLocale("en-US") {
		t.Fatal("unexpected IsChineseLocale results")
	}
	cmd, ok := ExtractShellCodeBlockCommand("bash", "$ echo hi\n")
	if !ok || cmd != "echo hi" {
		t.Fatalf("ExtractShellCodeBlockCommand = (%q, %v), want (\"echo hi\", true)", cmd, ok)
	}
}
