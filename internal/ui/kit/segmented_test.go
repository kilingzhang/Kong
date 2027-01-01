package kit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// A long label is whole while there is room for it beside the short ones.
func TestSegmentsKeepTheirWholeLabels(t *testing.T) {
	labels := []string{"Fixed time", "Once", "Every interval", "On webhook"}
	for _, tc := range []struct {
		name   string
		width  float32 // 0: as wide as it wants to be
		labels []string
		equal  bool
	}{
		{"roomy", 600, labels, true},
		{"phone sheet", 352, labels, false},
		{"tight", 306, labels, false},
		{"natural", 0, []string{"By model", "By day"}, false},
	} {
		value := 0
		tt := ui.NewTesterWith(func(c *ui.Context) {
			ui.Column(c).Padding(20).AlignItems(ui.Start).Children(func() {
				seg := SegmentedControlBase(c, "seg", ui.Animation{}, 10, tc.width > 0, &value, tc.labels...)
				if tc.width > 0 {
					seg.Width(tc.width)
				}
			})
		}, 700, 200, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
		for range 3 {
			tt.Frame()
		}
		var first, last ui.Rect
		for i, label := range tc.labels {
			node, ok := tt.AccessByRole(ui.RoleRadio, label)
			if !ok {
				t.Fatalf("%s: no segment %q", tc.name, label)
			}
			var need float32
			ui.NewTesterWith(func(c *ui.Context) {
				need, _ = c.MeasureText(0, ui.Span{Text: label, Size: FontBody, Weight: WeightMedium})
			}, 100, 100, ui.TesterOptions{}).Frame()
			if node.Bounds.W < need {
				t.Errorf("%s: %q has %.1f, needs %.1f", tc.name, label, node.Bounds.W, need)
			}
			if i == 0 {
				first = node.Bounds
			}
			last = node.Bounds
			if tc.equal && node.Bounds.W != first.W {
				t.Errorf("%s: %q is %.1f wide, the first %.1f", tc.name, label, node.Bounds.W, first.W)
			}
		}
		if tc.width > 0 && last.X+last.W > 20+tc.width {
			t.Errorf("%s: the last segment ends at %.1f, the control at %.1f", tc.name, last.X+last.W, 20+tc.width)
		}
	}
}
