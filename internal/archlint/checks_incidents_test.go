package archlint

import (
	"strings"
	"testing"
)

func incidentNote(guard string) string {
	var b strings.Builder
	b.WriteString("# Something broke\n")
	for _, s := range incidentSections {
		body := "Words."
		if s == "Guard" {
			body = guard
		}
		b.WriteString("\n## " + s + "\n\n" + body + "\n")
	}
	return b.String()
}

func TestIncidentNotesNameTestsThatExist(t *testing.T) {
	const file = "2026-01-02-it-broke.md"
	for name, c := range map[string]struct {
		file, note, want string // want "" is a note without fault
	}{
		"a test that exists":   {file, incidentNote("- `TestReal`: holds"), ""},
		"no test, and why":     {file, incidentNote("None: only a real line shows it."), ""},
		"the guide itself":     {"README.md", "# Incidents", ""},
		"a test that is gone":  {file, incidentNote("- `TestReal`\n- `TestGone`"), "TestGone, which does not exist"},
		"a helper is no test":  {file, incidentNote("`TestInProduction`"), "does not exist"},
		"no test, and silence": {file, incidentNote("We will be careful."), "names no test"},
		"none without a why":   {file, incidentNote("None:"), "names no test"},
		"a section is missing": {file, strings.Replace(incidentNote("`TestReal`"), "## Lesson", "## Other", 1), `"## Lesson"`},
		"a section is empty":   {file, incidentNote(""), `"## Guard"`},
		"a name without a day": {"it-broke.md", incidentNote("`TestReal`"), "file name"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{
				incidentsDir + "/" + c.file: c.note,
				"internal/a/a.go":           "package a\n\nfunc TestInProduction() {}\n",
				"internal/a/a_test.go":      "package a\n\nimport \"testing\"\n\nfunc TestReal(t *testing.T) {}\n",
			})
			pkgs, err := loadRepoPackages(root)
			if err != nil {
				t.Fatal(err)
			}
			var vs []Violation
			checkIncidents(root, pkgs, &vs)
			if c.want == "" {
				if len(vs) != 0 {
					t.Fatalf("unexpected: %s", FormatViolations(vs))
				}
				return
			}
			if len(vs) != 1 || vs[0].Code != CodeIncident || !strings.Contains(vs[0].Summary, c.want) {
				t.Fatalf("want one violation with %q, got %+v", c.want, vs)
			}
		})
	}
}

func TestSourceWithoutDocsHasNoIncidentsToCheck(t *testing.T) {
	var vs []Violation
	checkIncidents(t.TempDir(), nil, &vs)
	if len(vs) != 0 {
		t.Fatalf("unexpected: %+v", vs)
	}
}
