package archlint

import (
	"strings"
	"testing"
)

func TestMethodNamesMustBeDeclared(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		methodTableFile: `package kongproto

var methodTable = []MethodSpec{
	{Name: "fs.read", Lane: LaneNormal},
	{Name: "agent.turn.start", Lane: LaneInteractive},
}
`,
		"internal/client/caller.go": `package client

func use(c interface{ Call(string, string) error }) {
	_ = c.Call("ctx", "fs.read")
	_ = c.Call("ctx", "fs.readd")
	_ = c.Call("ctx", "config.json")
	_ = c.Call("ctx", "ts.example.best")
}
`,
		"internal/kongd/dispatch.go": `package kongd

func dispatchThing(method string) {
	switch method {
	case "agent.turn.start":
	case "agent.turn.gone":
	}
}
`,
		"internal/kongd/other_test.go": `package kongd

func callUnknown(c interface{ Call(string) error }) { _ = c.Call("fs.unknown") }
`,
	})
	table, ok := loadMethodTable(tmp)
	if !ok {
		t.Fatal("method table not loaded")
	}
	pkgs, err := loadRepoPackages(tmp)
	if err != nil {
		t.Fatal(err)
	}
	var vs []Violation
	checkMethodNames(pkgs, table, &vs)
	var got []string
	for _, v := range vs {
		if v.Code != CodeMethod {
			t.Fatalf("unexpected code %s", v.Code)
		}
		got = append(got, v.Summary)
	}
	joined := strings.Join(got, "\n")
	if len(vs) != 2 || !strings.Contains(joined, `"fs.readd"`) || !strings.Contains(joined, `"agent.turn.gone"`) {
		t.Fatalf("want violations for fs.readd and agent.turn.gone only, got:\n%s", joined)
	}
}
