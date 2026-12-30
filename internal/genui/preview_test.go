package genui

import (
	"strings"
	"testing"
)

// The preview named a missing picture without saying that no address of that
// website would ever load.
func TestPreviewSaysWhichPicturesTheCardBlocks(t *testing.T) {
	got := blockedPictures([]string{
		"https://pictures.test/a.png",
		"https://cdn.jsdelivr.net/npm/gone.png",
		"data:image/png;base64,AAAA",
		"a.png",
	})
	if len(got) != 1 || !strings.Contains(got[0], "https://pictures.test/a.png") || !strings.Contains(got[0], "Image component") {
		t.Fatalf("warnings %q", got)
	}
}
