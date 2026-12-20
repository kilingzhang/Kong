package usage

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The usage table's number columns are measured as they draw, with tabular
// figures, so a cost of ones is not cut off at its right edge.
func TestUsageNumWMatchesTabularText(t *testing.T) {
	t.Setenv("CI", "true")
	var measured float32
	tt := ui.NewTester(func(c *ui.Context) {
		measured = usageNumW(c, "$1,111.11", 12)
		ui.Column(c).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "$1,111.11").FontSize(12).FontFeatures("tnum").NoWrap()
		})
	}, 400, 200)
	r, ok := tt.Find("$1,111.11")
	if !ok {
		t.Fatal("no cost text")
	}
	if r.W > measured+0.5 {
		t.Errorf("tabular cost draws %.1f DIPs wide, measured %.1f", r.W, measured)
	}
}
