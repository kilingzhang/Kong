// Active spec: docs/specs/architecture-harness.md
package archlint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoArchitectureFitness(t *testing.T) {
	repoRoot := filepath.Clean("../..")
	baselinePath := filepath.Join(repoRoot, ".arch-baseline.json")
	if _, err := os.Stat(baselinePath); !os.IsNotExist(err) {
		t.Fatalf(".arch-baseline.json must not exist once zero-tolerance enforcement is active (stat err=%v)", err)
	}

	archlintEntries, err := os.ReadDir(filepath.Join(repoRoot, "internal", "archlint"))
	if err != nil {
		t.Fatalf("read internal/archlint: %v", err)
	}
	for _, ent := range archlintEntries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(repoRoot, "internal", "archlint", ent.Name()))
		if rErr != nil {
			t.Fatalf("read internal/archlint/%s: %v", ent.Name(), rErr)
		}
		lines := strings.Count(string(raw), "\n") + 1
		if lines > DefaultMaxFileLines {
			t.Errorf("internal/archlint/%s has %d lines (max %d)", ent.Name(), lines, DefaultMaxFileLines)
		}
	}

	violations, err := CheckRepo(Options{
		RootDir: repoRoot,
	})
	if err != nil {
		t.Fatalf("CheckRepo failed: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("repository architectural fitness check failed:\n\n%s", FormatViolations(violations))
	}
}
