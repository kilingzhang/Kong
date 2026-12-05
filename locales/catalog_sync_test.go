package locales

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"unicode"
)

func TestLocaleCatalogsAndGeneratedAccessorsInSync(t *testing.T) {
	enMap := readLocaleMap(t, "en.json")
	genRaw, err := os.ReadFile("catalog_gen.go")
	if err != nil {
		t.Fatalf("read catalog_gen.go: %v", err)
	}
	genText := string(genRaw)
	if !strings.HasPrefix(genText, "// Code generated") {
		t.Fatalf("catalog_gen.go must retain generated header")
	}

	var missingGen []string
	for k := range enMap {
		if !strings.Contains(genText, `"`+k+`"`) {
			missingGen = append(missingGen, k)
		}
	}
	if len(missingGen) > 0 {
		sort.Strings(missingGen)
		t.Fatalf("catalog_gen.go is out of date (run `go tool mygo generate .`); missing %d keys, e.g. %v", len(missingGen), missingGen[:min(5, len(missingGen))])
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || filepath.Ext(name) != ".json" || name == "en.json" {
			continue
		}
		locMap := readLocaleMap(t, name)
		for k, enVal := range enMap {
			locVal, ok := locMap[k]
			if !ok {
				t.Errorf("%s is missing key %q present in en.json", name, k)
				continue
			}
			enVars := extractICUPlaceholders(enVal)
			locVars := extractICUPlaceholders(locVal)
			if !slices.Equal(enVars, locVars) {
				t.Errorf("%s key %q placeholder mismatch: en=%v %s=%v", name, k, enVars, name, locVars)
			}
		}
		for k := range locMap {
			if _, ok := enMap[k]; !ok {
				t.Errorf("%s has extra key %q missing from en.json", name, k)
			}
		}
	}

	actionsRaw, err := os.ReadFile(filepath.Join("..", "resources", "ui", "shortcuts-actions.json"))
	if err != nil {
		t.Fatalf("read shortcuts-actions.json: %v", err)
	}
	var actions []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(actionsRaw, &actions); err != nil {
		t.Fatalf("parse shortcuts-actions.json: %v", err)
	}
	for _, act := range actions {
		key := "shortcutAction_" + strings.ReplaceAll(act.ID, ".", "_")
		if _, ok := enMap[key]; !ok {
			t.Errorf("en.json missing shortcut key %q for action %q", key, act.ID)
		}
	}
}

func readLocaleMap(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var rawObj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawObj); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	out := make(map[string]string, len(rawObj))
	for k, v := range rawObj {
		if strings.HasPrefix(k, "@") {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			t.Fatalf("%s key %q is not a string: %v", path, k, err)
		}
		out[k] = s
	}
	return out
}

// extractICUPlaceholders extracts {name} / {name, type, ...} placeholder
// variable names while ignoring ICU plural/select branch bodies such as
// `=0 {None}` or `other {# archived}`.
func extractICUPlaceholders(msg string) []string {
	seen := make(map[string]bool)
	type frame struct {
		isSelectArg bool
		inBranch    bool
	}
	var stack []frame
	for i := 0; i < len(msg); i++ {
		switch msg[i] {
		case '\'':
			if i+1 < len(msg) && msg[i+1] == '\'' {
				i++
			}
		case '{':
			inSelectOptions := len(stack) > 0 && stack[len(stack)-1].isSelectArg
			if inSelectOptions {
				// Direct child `{...}` of a plural/select header is a branch body, not a placeholder.
				stack = append(stack, frame{isSelectArg: false, inBranch: true})
				continue
			}
			j := i + 1
			for j < len(msg) && (unicode.IsLetter(rune(msg[j])) || unicode.IsDigit(rune(msg[j])) || msg[j] == '_') {
				j++
			}
			isSelect := false
			if j > i+1 && j < len(msg) && (msg[j] == '}' || msg[j] == ',') {
				seen[msg[i+1:j]] = true
				if msg[j] == ',' {
					rest := msg[j+1:]
					for _, kw := range []string{"plural", "select", "selectordinal"} {
						if strings.HasPrefix(strings.TrimSpace(rest), kw) {
							isSelect = true
							break
						}
					}
				}
			}
			stack = append(stack, frame{isSelectArg: isSelect, inBranch: false})
		case '}':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
