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
	baselineFlag := flag.String("baseline", "", "Path to .arch-baseline.json (defaults to <root>/.arch-baseline.json)")
	pkgFlag := flag.String("pkg", "", "Optional comma-separated repo-relative package dirs (e.g. .,internal/kongd)")
	updateFlag := flag.Bool("update-baseline", false, "Ratchet .arch-baseline.json strictly downward after cleaning legacy debt")
	summaryFlag := flag.Bool("summary", false, "Print 4-wave legacy architecture debt burn-down table")
	nextFlag := flag.Int("next", 0, "Print the next N highest-priority legacy debt items to clean (ordered Wave 1 -> Wave 4)")
	waveFlag := flag.Int("wave", 0, "Filter --next to a specific cleanup wave (1=dead/wrapper, 2=test-only/ps/tcc/maps, 3=layer/naming, 4=structs/size)")
	skipDirtyFlag := flag.Bool("skip-dirty", false, "With --next or --prune-dead, skip files currently modified in git working tree to avoid concurrent conflicts")
	pruneDeadFlag := flag.Bool("prune-dead", false, "Automatically delete 0-caller ARCH-DEAD symbols (cascading across passes) and strip unused imports")
	relocateTestOnlyFlag := flag.Bool("relocate-test-only", false, "Automatically move ARCH-TEST-ONLY symbols from production .go files into *_test.go files")
	touchedFlag := flag.Bool("strict-touched", false, "Check modified git files without Wave 1 & Wave 2 legacy exemptions (Boy Scout cleanup)")
	initFlag := flag.Bool("init-baseline", false, "Initialize .arch-baseline.json from current repository state")
	forceFlag := flag.Bool("force-rebaseline", false, "Overwrite .arch-baseline.json with current repository state (human-authorized reset only)")
	flag.Parse()

	absRoot, err := filepath.Abs(*rootFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "archlint: resolve root: %v\n", err)
		os.Exit(2)
	}
	baselinePath := *baselineFlag
	if baselinePath == "" {
		baselinePath = filepath.Join(absRoot, ".arch-baseline.json")
	}

	var filters []string
	if strings.TrimSpace(*pkgFlag) != "" {
		for _, p := range strings.Split(*pkgFlag, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				filters = append(filters, trimmed)
			}
		}
	}

	if *initFlag || *forceFlag {
		if !*forceFlag {
			if _, statErr := os.Stat(baselinePath); statErr == nil {
				fmt.Fprintf(os.Stderr, "archlint: %s already exists; use --update-baseline to tighten downward\n", baselinePath)
				os.Exit(2)
			}
		}
		snap, sErr := archlint.ScanSnapshot(absRoot)
		if sErr != nil {
			fmt.Fprintf(os.Stderr, "archlint: scan snapshot: %v\n", sErr)
			os.Exit(2)
		}
		if wErr := archlint.SaveBaseline(baselinePath, snap); wErr != nil {
			fmt.Fprintf(os.Stderr, "archlint: %v\n", wErr)
			os.Exit(2)
		}
		fmt.Printf("archlint: wrote baseline %s\n", baselinePath)
		return
	}

	base, err := archlint.LoadBaseline(baselinePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "archlint: %v\n", err)
		os.Exit(2)
	}

	if *summaryFlag {
		fmt.Println(archlint.FormatSummary(base))
		if *nextFlag <= 0 && !*updateFlag && !*touchedFlag && !*pruneDeadFlag && !*relocateTestOnlyFlag {
			return
		}
		fmt.Println()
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

	if *relocateTestOnlyFlag {
		res, rErr := archlint.RelocateTestOnlySymbols(absRoot, filters)
		if rErr != nil {
			fmt.Fprintf(os.Stderr, "archlint: relocate-test-only failed: %v\n", rErr)
			os.Exit(2)
		}
		fmt.Printf("archlint: relocated %d ARCH-TEST-ONLY symbols, kept %d OS helpers, pruned %d dead (%d passes)\n",
			res.MovedSymbols, res.KeptOSHelpers, res.PrunedDead, res.Passes)
	}

	if *nextFlag > 0 {
		items, total, nErr := archlint.NextBacklogItems(archlint.BacklogQuery{
			RootDir:    absRoot,
			Limit:      *nextFlag,
			Wave:       *waveFlag,
			PkgFilters: filters,
			SkipDirty:  *skipDirtyFlag,
		})
		if nErr != nil {
			fmt.Fprintf(os.Stderr, "archlint: %v\n", nErr)
			os.Exit(2)
		}
		if len(items) == 0 {
			fmt.Println("archlint: 当前筛选条件下剩余历史存量项为 0。")
			return
		}
		fmt.Printf("=== 下一批待清理存量项（展示 %d / 共 %d 项；清理验证后请运行 `go run ./script/archlint --update-baseline` 永久销账）===\n\n", len(items), total)
		for _, item := range items {
			fmt.Printf("[Wave %d] %s\n\n", archlint.RemediationWave(item.Code), item.Format())
		}
		return
	}

	if *touchedFlag {
		vs, tErr := archlint.CheckTouchedWave1And2(absRoot)
		if tErr != nil {
			fmt.Fprintf(os.Stderr, "archlint: %v\n", tErr)
			os.Exit(2)
		}
		if len(vs) > 0 {
			fmt.Fprintln(os.Stderr, "=== 当前修改文件中仍残留以下 Wave 1/2 历史死代码或违规调用，请顺手清理后运行 `--update-baseline` ===")
			fmt.Fprintln(os.Stderr, archlint.FormatViolations(vs))
			os.Exit(1)
		}
	}

	if *updateFlag {
		snap, sErr := archlint.ScanSnapshot(absRoot)
		if sErr != nil {
			fmt.Fprintf(os.Stderr, "archlint: scan snapshot: %v\n", sErr)
			os.Exit(2)
		}
		tightened, changes := archlint.TightenBaseline(base, snap)
		if changes > 0 {
			if wErr := archlint.SaveBaseline(baselinePath, tightened); wErr != nil {
				fmt.Fprintf(os.Stderr, "archlint: %v\n", wErr)
				os.Exit(2)
			}
			fmt.Printf("archlint: ratcheted %s downward (%d legacy entries tightened/removed)\n", baselinePath, changes)
		} else {
			fmt.Printf("archlint: %s is already tight (0 legacy entries changed)\n", baselinePath)
		}
		base = tightened
	}

	violations, err := archlint.CheckRepo(archlint.Options{
		RootDir:    absRoot,
		Baseline:   base,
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
