package archlint

import (
	"strings"
	"testing"
)

func TestLooseTextSizesAreFlagged(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"internal/ui/kit/type_scale.go": `package kit

const (
	FontBody     float32 = 13
	WeightMedium         = 500
)

func Smaller(size float32) float32 { return max(10, size-1) }
`,
		"internal/ui/feature/view.go": `package feature

import "kong/internal/ui/kit"

type T struct{}

func (t T) FontSize(float32) T { return t }
func (t T) FontWeight(int) T   { return t }

type Span struct {
	Size   float32
	Weight int
}

func draw(t T, touch bool, tile float32) Span {
	size, weight := float32(12.5), kit.WeightMedium
	if touch {
		size, weight = kit.FontBody, 600
	}
	t.FontSize(size).FontWeight(weight)
	t.FontSize(11)
	t.FontSize(kit.FontBody - 1)
	t.FontSize(kit.Smaller(kit.FontBody)).FontWeight(kit.WeightMedium)
	t.FontSize(tile * .5)
	t.FontSize(112)
	return Span{Size: 12, Weight: kit.WeightMedium}
}
`,
		"internal/kongd/plot.go": `package kongd

type P struct{}

func (p P) FontSize(float32) P { return p }

func plot(p P) { p.FontSize(12) }
`,
	})
	violations, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range violations {
		if v.Code == CodeTypeScale {
			got = append(got, v.File[strings.LastIndex(v.File, "/")+1:]+" "+v.Summary)
		}
	}
	want := []string{
		"view.go Loose text size 12.5", "view.go Loose text weight 600", "view.go Loose text size 11",
		"view.go Loose text size 1", "view.go Loose text size 12",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("flagged:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
