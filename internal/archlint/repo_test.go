package archlint

import (
	"path/filepath"
	"testing"
)

func TestRepoArchitectureFitness(t *testing.T) {
	repoRoot := filepath.Clean("../..")
	baselinePath := filepath.Join(repoRoot, ".arch-baseline.json")

	base, err := LoadBaseline(baselinePath)
	if err != nil {
		t.Fatalf("load %s: %v (run `go run ./script/archlint --init-baseline` only when initializing)", baselinePath, err)
	}

	violations, err := CheckRepo(Options{
		RootDir:  repoRoot,
		Baseline: base,
	})
	if err != nil {
		t.Fatalf("CheckRepo failed: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("repository architectural fitness check failed:\n\n%s", FormatViolations(violations))
	}
}
