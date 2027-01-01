package archlint

import (
	"testing"
)

func TestRoundDotsAreFlagged(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"internal/ui/feature/view.go": `package feature

type T struct{}

func (t T) Size(w, h float32) T    { return t }
func (t T) Radius(r float32) T     { return t }
func (t T) Shrink(s float32) T     { return t }

func draw(t T) {
	t.Size(6, 6).Radius(3)
	t.Size(7, 7).Shrink(0).Radius(99)
	t.Size(7, 7).Radius(2)
	t.Size(4, 4).Radius(2)
	t.Size(12, 12).Radius(6)
	t.Size(34, 8).Radius(4)
}
`,
	})
	violations, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, v := range violations {
		if v.Code == CodeRoundDot {
			lines = append(lines, v.Line)
		}
	}
	if len(lines) != 2 || lines[0] != 10 || lines[1] != 11 {
		t.Fatalf("round dots found on lines %v, want 10 and 11", lines)
	}
}
