package answerview

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/style"

	"kong/internal/genui"
)

func TestPlanTable(t *testing.T) {
	cols := []genui.UITableColumn{{Label: "Region"}, {Label: "Requests"}, {Label: "Notes"}}
	rows := [][]string{
		{"ap-east-1 (Hong Kong)", "12,400", "Steady traffic through the week"},
		{"us-west-2", "8,100", "Spike on Friday after the release"},
	}
	wide := planTable(cols, rows, 900, 10, 1, false)
	if wide.scroll {
		t.Fatal("a table that fits must not scroll")
	}
	sum := float32(0)
	for _, w := range wide.widths {
		sum += w
	}
	if sum < 899 || sum > 901 {
		t.Fatalf("columns should fill the card: sum %v", sum)
	}
	if !wide.numeric[1] || wide.numeric[0] || wide.numeric[2] {
		t.Fatalf("numeric columns = %v, want only Requests", wide.numeric)
	}

	// A phone wraps the columns of words before it scrolls.
	phone := planTable(cols, rows, 340, 8, 1, false)
	if phone.scroll {
		t.Fatalf("three short columns should fit a phone by wrapping: %+v", phone)
	}
	if phone.widths[1] < textWidth("12,400", tableCellSize)+16 {
		t.Fatalf("a figure column must keep its figures whole: %v", phone.widths)
	}
	// Larger text keeps the figures whole at its own size.
	big := planTable(cols, rows, 340, 8, 1.4, false)
	if big.widths[1] < textWidth("12,400", tableCellSize*1.4)+16 {
		t.Fatalf("a figure column must grow with the text: %v", big.widths)
	}

	many := []genui.UITableColumn{
		{Label: "Region"}, {Label: "P50"}, {Label: "P95"}, {Label: "P99"},
		{Label: "Errors"}, {Label: "Owner"}, {Label: "Notes"},
	}
	manyRows := [][]string{{
		"ap-east-1 (Hong Kong)", "18 ms", "142 ms", "310 ms", "0.4%",
		"platform-infra team", "Steady traffic through the week",
	}}
	scroll := planTable(many, manyRows, 340, 8, 1, true)
	if !scroll.scroll {
		t.Fatal("seven columns on a phone should scroll sideways")
	}
	if scroll.widths[0] > 340*0.4+0.5 {
		t.Fatalf("the pinned first column should leave room: %v", scroll.widths[0])
	}
}

func TestTableCellNumeric(t *testing.T) {
	for s, want := range map[string]bool{
		"1,234": true, "-3.5%": true, "$12": true, "120 ms": true, "+4": true, "0.4%": true,
		"Q4": false, "2024-01-05": false, "gateway": false, "": false, "v1.2": false,
	} {
		if got := tableCellNumeric(s); got != want {
			t.Errorf("tableCellNumeric(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestChartTicksAndNumbers(t *testing.T) {
	ticks, step := chartTicks(0, 1600, 4)
	if step != 500 || ticks[0] != 0 || ticks[len(ticks)-1] != 2000 {
		t.Fatalf("ticks = %v step %v", ticks, step)
	}
	ticks, _ = chartTicks(-30, 80, 4)
	if ticks[0] > -30 || ticks[len(ticks)-1] < 80 {
		t.Fatalf("ticks %v must cover -30..80", ticks)
	}
	hasZero := false
	for _, v := range ticks {
		hasZero = hasZero || v == 0
	}
	if !hasZero {
		t.Fatalf("ticks %v must include the zero line", ticks)
	}
	for _, tc := range []struct {
		v    float64
		unit string
		want string
	}{
		{1234567.5, "", "1,234,567.5"},
		{3.5, "%", "3.5%"},
		{142, "ms", "142 ms"},
		{-0.001, "", "0"},
		{-1200, "", "-1,200"},
	} {
		if got := formatChartNumber(tc.v, tc.unit); got != tc.want {
			t.Errorf("formatChartNumber(%v, %q) = %q, want %q", tc.v, tc.unit, got, tc.want)
		}
	}
	for _, tc := range []struct {
		v, step float64
		unit    string
		want    string
	}{
		{12000, 2000, "", "12k"},
		{1500, 500, "", "1,500"},
		{0.25, 0.25, "%", "0.25%"},
		{2500000, 500000, "", "2.5M"},
	} {
		if got := formatChartAxisNumber(tc.v, tc.step, tc.unit); got != tc.want {
			t.Errorf("formatChartAxisNumber(%v, %v) = %q, want %q", tc.v, tc.step, got, tc.want)
		}
	}
}

func TestChartRangeBarsFromZeroLinesNearTheirValues(t *testing.T) {
	series := []genui.UIChartSeries{{Values: []float64{180, 150, 142, 160, 118}}}
	if _, lo, hi := chartRange(genui.UIBlock{Kind: "bar", Series: series}); lo != 0 || hi != 180 {
		t.Fatalf("bars span %v..%v, want 0..180", lo, hi)
	}
	if _, lo, hi := chartRange(genui.UIBlock{Kind: "line", Series: series}); lo != 118 || hi != 180 {
		t.Fatalf("a line far from zero spans %v..%v, want 118..180", lo, hi)
	}
	near := []genui.UIChartSeries{{Values: []float64{20, 180}}}
	if _, lo, _ := chartRange(genui.UIBlock{Kind: "line", Series: near}); lo != 0 {
		t.Fatalf("a line reaching toward zero keeps zero, got lo %v", lo)
	}
	neg := []genui.UIChartSeries{{Values: []float64{-120, -150}}}
	if _, lo, hi := chartRange(genui.UIBlock{Kind: "line", Series: neg}); lo != -150 || hi != -120 {
		t.Fatalf("a negative line spans %v..%v, want -150..-120", lo, hi)
	}
}

func TestChartTickLabelsCarryTheUnitOnce(t *testing.T) {
	ticks := []float64{0, 500, 1000}
	if got := chartTickLabels(ticks, 500, "k"); strings.Join(got, "|") != "0|500|1,000 k" {
		t.Fatalf("labels = %v, want the unit on the top value only", got)
	}
	if got := chartTickLabels([]float64{0, 50, 100}, 50, "%"); strings.Join(got, "|") != "0%|50%|100%" {
		t.Fatalf("labels = %v, want a percent sign on every value", got)
	}
	for unit, want := range map[string]string{"/10": "10/10", "°C": "10°C", "ms": "10 ms"} {
		if got := withChartUnit("10", unit); got != want {
			t.Errorf("withChartUnit(10, %q) = %q, want %q", unit, got, want)
		}
	}
}

func TestChartXLabelsKeepARegularRhythm(t *testing.T) {
	// Twelve labels about 52 wide, as "Mon 12/08", under plots from a
	// phone's to a wide desktop's.
	widths := make([]float32, 12)
	for i := range widths {
		widths[i] = 52
	}
	for _, w := range []float32{220, 280, 420, 640, 900} {
		for _, bar := range []bool{true, false} {
			picked := chartXLabels(bar, widths, 12, w)
			if len(picked) < 2 || picked[0] != 0 {
				t.Fatalf("w=%v bar=%v picked %v, want the first and more", w, bar, picked)
			}
			// Every step is the same, but for the last point joining at
			// the end.
			step := picked[1] - picked[0]
			for k := 2; k < len(picked); k++ {
				if d := picked[k] - picked[k-1]; d != step && !(k == len(picked)-1 && picked[k] == 11 && d < step) {
					t.Fatalf("w=%v bar=%v picked %v, want a regular step", w, bar, picked)
				}
			}
			// The labels as drawn, kept inside the plot at its edges,
			// never touch.
			prevRight := float32(-1000)
			for _, i := range picked {
				left := chartLabelLeft(chartPointX(bar, i, 12, w), widths[i], w)
				if left < prevRight+chartLabelGap {
					t.Fatalf("w=%v bar=%v labels %v overlap at %d", w, bar, picked, i)
				}
				prevRight = left + widths[i]
			}
		}
	}
	if got := chartXLabels(true, widths, 12, 900); len(got) != 12 {
		t.Fatalf("a wide plot shows every label: %v", got)
	}
	if got := chartXLabels(true, widths[:3], 3, 280); len(got) != 3 {
		t.Fatalf("few labels should all show: %v", got)
	}
}

func TestAlignReadsCSSNames(t *testing.T) {
	for in, want := range map[string]style.Alignment{
		"between": style.SpaceBetween, "space-between": style.SpaceBetween, "flex-start": style.Start,
		"flex-end": style.End, "Center": style.Center, "space-around": style.SpaceAround, "": style.Stretch,
	} {
		if got := alignOf(in, style.Stretch); got != want {
			t.Errorf("alignOf(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestSliderValueGroupsLargeNumbers(t *testing.T) {
	for _, tc := range []struct {
		value, step float64
		want        string
	}{
		{25000, 500, "25,000"},
		{2024, 1, "2024"},
		{6.5, 0.1, "6.5"},
		{-12500.25, 0.25, "-12,500.25"},
	} {
		if got := formatSliderValue(tc.value, tc.step); got != tc.want {
			t.Errorf("formatSliderValue(%v, %v) = %q, want %q", tc.value, tc.step, got, tc.want)
		}
	}
}
