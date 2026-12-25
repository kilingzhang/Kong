package archlint

import (
	"fmt"
	"go/ast"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const incidentsDir = "docs/incidents"

var (
	incidentNameRe = regexp.MustCompile(`^20\d\d-[01]\d-[0-3]\d-[a-z0-9]+(-[a-z0-9]+)*\.md$`)
	incidentTestRe = regexp.MustCompile("`(Test[A-Z0-9_]\\w*)`")
	// incidentGuardNoneRe is a guard that says why no test can be one.
	incidentGuardNoneRe = regexp.MustCompile(`(?m)^None: \S+ \S+`)

	incidentSections = []string{
		"What happened", "Cause", "Why the tests missed it", "Fix", "Guard", "Not covered", "Lesson",
	}
)

// checkIncidents holds the notes in docs/incidents to their form, and to tests
// that exist: a lesson nothing guards is forgotten with the next rewrite.
func checkIncidents(rootDir string, pkgs []*parsedPkg, violations *[]Violation) {
	entries, err := os.ReadDir(filepath.Join(rootDir, filepath.FromSlash(incidentsDir)))
	if err != nil {
		return // a copy of the source without its docs
	}
	tests := declaredTests(pkgs)
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || filepath.Ext(name) != ".md" || name == "README.md" {
			continue
		}
		rel := incidentsDir + "/" + name
		if !incidentNameRe.MatchString(name) {
			*violations = append(*violations, incidentViolation(rel, 1, "the file name is not YYYY-MM-DD-what-happened.md"))
		}
		raw, rErr := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(rel)))
		if rErr != nil {
			*violations = append(*violations, incidentViolation(rel, 1, "the note cannot be read: "+rErr.Error()))
			continue
		}
		checkIncidentNote(rel, string(raw), tests, violations)
	}
}

func checkIncidentNote(rel, content string, tests map[string]bool, violations *[]Violation) {
	sections, lines := incidentBodies(content)
	for _, want := range incidentSections {
		if strings.TrimSpace(sections[want]) == "" {
			*violations = append(*violations, incidentViolation(rel, 1, fmt.Sprintf("section %q is missing or empty", "## "+want)))
		}
	}
	guard := sections["Guard"]
	if strings.TrimSpace(guard) == "" {
		return
	}
	named := incidentTestRe.FindAllStringSubmatch(guard, -1)
	if len(named) == 0 && !incidentGuardNoneRe.MatchString(guard) {
		*violations = append(*violations, incidentViolation(rel, lines["Guard"], "the guard names no test, and does not say why with \"None: ...\""))
	}
	for _, m := range named {
		if !tests[m[1]] {
			*violations = append(*violations, incidentViolation(rel, lines["Guard"], fmt.Sprintf("the guard names %s, which does not exist", m[1])))
		}
	}
}

// incidentBodies splits a note into the text and the line of each section.
func incidentBodies(content string) (map[string]string, map[string]int) {
	bodies, lines := map[string]string{}, map[string]int{}
	title := ""
	for i, line := range strings.Split(content, "\n") {
		if head, ok := strings.CutPrefix(line, "## "); ok {
			title = strings.TrimSpace(head)
			lines[title] = i + 1
			continue
		}
		if title != "" {
			bodies[title] += line + "\n"
		}
	}
	return bodies, lines
}

func declaredTests(pkgs []*parsedPkg) map[string]bool {
	tests := map[string]bool{}
	for _, pp := range pkgs {
		for _, pf := range pp.files {
			if !pf.isTest {
				continue
			}
			for _, decl := range pf.astFile.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
					tests[fn.Name.Name] = true
				}
			}
		}
	}
	return tests
}

func incidentViolation(file string, line int, summary string) Violation {
	return Violation{
		File:        file,
		Line:        line,
		Code:        CodeIncident,
		Summary:     summary,
		Rule:        "An incident note has every section of docs/incidents/README.md, and its guard names tests that exist.",
		Remediation: "Complete the note. If a guarding test was renamed or replaced, name the new one; if it was deleted, bring the guard back, or write \"None:\" with the reason.",
	}
}
