package gitpanel

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// Picking a long file draws the rows in view, also in the first frame, when the
// height of the view is not known yet.
func TestALongDiffDrawsOnlyWhatIsInView(t *testing.T) {
	for _, wrap := range []bool{false, true} {
		fh := newFakeHost()
		fh.targets["b1"] = &fakeTarget{serverID: localServerID, rootPath: "/repo", baseRef: "HEAD"}
		files := []kongrpc.FSGitFileChange{{Path: "a.go", Status: "M"}, {Path: "b.go", Status: "M"}}
		fh.summaryFn = func(_, root, _ string, _ bool) (kongrpc.FSGitSummaryOutput, bool, string) {
			return kongrpc.FSGitSummaryOutput{IsRepo: true, Root: root, Files: files}, false, ""
		}
		ctrl := New(fh)
		ctrl.RefreshPane("b1", false)
		gp := ctrl.Pane("b1")
		gp.SoftWrap = wrap
		for _, f := range files {
			rows := []kit.DiffRow{{Kind: "hunk", Raw: "@@ -1,2 +1,2 @@"}}
			for i := range 2000 {
				rows = append(rows, kit.DiffRow{Kind: "add", Raw: fmt.Sprintf("row%05d of %s", i, f.Path), NewLine: i + 1})
			}
			gp.FileDiffs[f.Path] = &FileDiffCache{Data: &kit.PatchPreviewData{Files: []kit.PatchFilePreview{{HasHunks: true, Rows: rows}}}}
		}
		tt := ui.NewTesterWith(func() {
			c := ui.Current()
			ctrl.RenderBlock(c.Theme(), kit.Colors(c.Theme().Dark), "b1", live.Just[float32](700))
		}, 700, 700, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		for _, f := range files {
			gp.SelectedPath = f.Path
			for frame := range 3 {
				tt.Frame()
				n := 0
				for _, s := range tt.Texts() {
					if strings.HasPrefix(s, "row") {
						n++
					}
				}
				if n == 0 || n > 200 {
					t.Errorf("wrap %v, %s, frame %d: %d of 2000 rows drawn", wrap, f.Path, frame, n)
				}
			}
		}
	}
}
