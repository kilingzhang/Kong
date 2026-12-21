package answerui

import (
	"regexp"
	"strings"
	"testing"
)

func TestGuidanceNamesEveryComponent(t *testing.T) {
	for _, c := range Components {
		if !regexp.MustCompile(`\b` + c.Name + `\b`).MatchString(Guidance) {
			t.Errorf("the guidance does not mention %s", c.Name)
		}
	}
	if strings.Contains(Guidance, "render_ui") {
		t.Error("the guidance still mentions the retired render_ui tool")
	}
}

func TestGuidanceExampleRunsAndReacts(t *testing.T) {
	const open = "```kong-ui\n"
	start := strings.Index(Guidance, open)
	end := strings.Index(Guidance[start+len(open):], "```")
	if start < 0 || end < 0 {
		t.Fatal("the guidance has no kong-ui example")
	}
	src := Guidance[start+len(open) : start+len(open)+end]

	s := NewSession(newFakeHost(), testBudgets)
	defer s.Close()
	s.Update(src, false)
	if got := metric(t, s); got != "10" {
		t.Fatalf("first render = %s", got)
	}
	press(t, s, "Button")
	if got := metric(t, s); got != "11" {
		t.Fatalf("after a press = %s", got)
	}
	if find(mustRender(t, s).Nodes, "Card") == nil {
		t.Fatal("the example draws no Card")
	}
}
