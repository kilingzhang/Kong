package archlint

import (
	"slices"
	"testing"
)

func TestDragsOfAFingerAreClaimed(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"internal/ui/feature/view.go": `package feature

func follows(el E, v V) {
	el.OnPointer(func(ev Event) {
		if ev.Kind == ui.PointerMove {
			v.to(ev.X)
		}
	})
	el.OnPointer(func(ev Event) { v.pointer(ev) })
	el.OnPointer(func(ev Event) { v.pressed = ev.Kind == ui.PointerPress })
}

func says(el E, v V) {
	el.DragAxis(s.Horizontal).OnPointer(func(ev Event) { v.pointer(ev) })
}

func moves(el E, v V) {
	el.Draggable(v.at, Options{}).OnPointer(func(ev Event) { v.pointer(ev) })
}
`,
	})
	violations, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, v := range violations {
		if v.Code == CodeFingerDrag {
			lines = append(lines, v.Line)
		}
	}
	if !slices.Equal(lines, []int{4, 9}) {
		t.Fatalf("drags found on lines %v, want 4 and 9", lines)
	}
}
