// Active spec: docs/specs/architecture-harness.md
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/archlint"
)

func main() {
	rootFlag := flag.String("root", ".", "Repository root directory")
	pkgFlag := flag.String("pkg", "", "Optional comma-separated repo-relative package dirs (e.g. .,internal/kongd)")
	pruneDeadFlag := flag.Bool("prune-dead", false, "Automatically delete 0-caller ARCH-DEAD symbols (cascading across passes) and strip unused imports")
	skipDirtyFlag := flag.Bool("skip-dirty", false, "With --prune-dead, skip files currently modified in git working tree to avoid concurrent conflicts")
	gcReportFlag := flag.Bool("gc-report", false, "Print architectural entropy & garbage-collection hotspots report")
	flag.Parse()

	absRoot, err := filepath.Abs(*rootFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "archlint: resolve root: %v\n", err)
		os.Exit(2)
	}

	var filters []string
	if strings.TrimSpace(*pkgFlag) != "" {
		for _, p := range strings.Split(*pkgFlag, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				filters = append(filters, trimmed)
			}
		}
	}

	if *pruneDeadFlag {
		res, pErr := archlint.PruneDeadSymbols(absRoot, filters, *skipDirtyFlag)
		if pErr != nil {
			fmt.Fprintf(os.Stderr, "archlint: prune-dead failed: %v\n", pErr)
			os.Exit(2)
		}
		fmt.Printf("archlint: pruned %d ARCH-DEAD symbols across %d files (%d passes)\n",
			res.RemovedSymbols, res.TouchedFiles, res.Passes)
	}

	if *gcReportFlag {
		rep, gErr := archlint.BuildGCReport(absRoot)
		if gErr != nil {
			fmt.Fprintf(os.Stderr, "archlint: gc-report failed: %v\n", gErr)
			os.Exit(2)
		}
		fmt.Println(archlint.FormatGCReport(rep))
	}

	violations, err := archlint.CheckRepo(archlint.Options{
		RootDir:    absRoot,
		PkgFilters: filters,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "archlint: %v\n", err)
		os.Exit(2)
	}
	if len(violations) > 0 {
		fmt.Fprintln(os.Stderr, archlint.FormatViolations(violations))
		os.Exit(1)
	}
}
