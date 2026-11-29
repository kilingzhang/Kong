package creation

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"kong/internal/workshopslot"
	"os"
)

// ErrCLIUsage indicates invalid CLI arguments or missing subcommand.
var ErrCLIUsage = errors.New("invalid creation CLI arguments")

// RunCLI executes Creation Mode maintenance commands used by
// `kong creation`.
func RunCLI(ctx context.Context, args []string) error {
	if len(args) == 0 {
		printCLIUsage(os.Stderr)
		return ErrCLIUsage
	}
	switch args[0] {
	case "-h", "--help", "help":
		printCLIUsage(os.Stdout)
		return nil
	case "pack-source":
		return runPackSourceCLI(args[1:])
	case "bootstrap":
		return runBootstrapCLI(ctx, args[1:])
	case "toolchain-setup":
		return runToolchainSetupCLI(ctx, args[1:])
	case "verify-and-build":
		return runVerifyAndBuildCLI(ctx, args[1:])
	case "status":
		return runStatusCLI(args[1:])
	default:
		printCLIUsage(os.Stderr)
		return ErrCLIUsage
	}
}

func printCLIUsage(w *os.File) {
	fmt.Fprintln(w, "Usage: kong creation <pack-source|bootstrap|toolchain-setup|verify-and-build|status> [flags]")
}

func writeJSONStdout(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func runPackSourceCLI(args []string) error {
	fs := flag.NewFlagSet("pack-source", flag.ContinueOnError)
	srcDir := fs.String("src", ".", "source directory to archive")
	outPath := fs.String("out", "", "output .tar.zst path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *outPath == "" {
		return errors.New("--out is required")
	}
	sum, err := PackSourceTarZst(*srcDir, *outPath)
	if err != nil {
		return err
	}
	return writeJSONStdout(map[string]string{
		"src_sha256": sum,
		"out":        *outPath,
	})
}

func runBootstrapCLI(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	version := fs.String("version", "", "official baseline version")
	srcSHA := fs.String("src-sha", "", "expected bundle source SHA-256")
	archiveSHA := fs.String("archive-sha256", "", "expected compressed archive SHA-256")
	archivePath := fs.String("archive", "", "path to src.tar.zst")
	sourceURL := fs.String("source-url", "", "URL to download src.tar.zst on demand")
	bundleID := fs.String("bundle-id", "app.kong", "bundle identifier")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" || (*archivePath == "" && *sourceURL == "") {
		return errors.New("--state-dir and (--archive or --source-url) are required")
	}
	base, report, err := EnsureSourceBaseline(ctx, SourceBootstrapOptions{
		StateDir:           *stateDir,
		BundleID:           *bundleID,
		BundleVersion:      *version,
		ExpectedSrcSHA:     *srcSHA,
		ExpectedArchiveSHA: *archiveSHA,
		ArchivePath:        *archivePath,
		SourceURL:          *sourceURL,
		Force:              true,
	})
	if err != nil {
		return err
	}
	return writeJSONStdout(map[string]any{
		"baseline_version": base.Version,
		"src_sha256":       base.SrcSHA256,
		"file_count":       len(base.Files),
		"migration_report": report,
	})
}

func runToolchainSetupCLI(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("toolchain-setup", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" {
		return errors.New("--state-dir is required")
	}
	tc, err := EnsureToolchain(ctx, *stateDir, func(stage string, frac float64) {
		fmt.Fprintf(os.Stderr, "[toolchain] %s %.0f%%\n", stage, frac*100)
	})
	if err != nil {
		return err
	}
	return writeJSONStdout(tc)
}

func runVerifyAndBuildCLI(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("verify-and-build", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	helpersDir := fs.String("helpers-dir", "", "bundle Helpers directory")
	bundleVersion := fs.String("bundle-version", "", "official bundle version")
	bundleSrcSHA := fs.String("bundle-src-sha", "", "official bundle source SHA-256")
	bundleID := fs.String("bundle-id", "app.kong", "bundle identifier")
	teamID := fs.String("team-id", "", "signing TeamID")
	buildID := fs.String("build-id", "", "optional explicit core build id")
	testPkg := fs.String("test-pkg", "./...", "Go package spec for Gate 1 tests")
	skipTests := fs.Bool("skip-tests", false, "skip Gate 1 tests (diagnostics only)")
	withE2E := fs.Bool("e2e", false, "build libKongCore.dylib with -tags kong_core,e2e")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" {
		return errors.New("--state-dir is required")
	}
	receipt, _, err := RunVerifyAndBuild(ctx, VerifyBuildConfig{
		StateDir:      *stateDir,
		HelpersDir:    *helpersDir,
		BundleVersion: *bundleVersion,
		BundleSrcSHA:  *bundleSrcSHA,
		BundleID:      *bundleID,
		TeamID:        *teamID,
		BuildID:       *buildID,
		TestPkgSpec:   *testPkg,
		SkipGate1Test: *skipTests,
		WithE2E:       *withE2E,
		OnStage: func(stage, detail string) {
			if detail != "" {
				fmt.Fprintf(os.Stderr, "[%s] %s\n", stage, detail)
			}
		},
	})
	if err != nil {
		return err
	}
	return writeJSONStdout(receipt)
}

func runStatusCLI(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" {
		return errors.New("--state-dir is required")
	}
	active, _ := workshopslot.ReadActiveSlotState(*stateDir)
	tc := ResolveToolchain(*stateDir)
	features, _ := workshopslot.ListFeatures(*stateDir)
	base, _ := workshopslot.LoadActiveBaseline(*stateDir)
	baseVer := ""
	if base != nil {
		baseVer = base.Version
	}
	return writeJSONStdout(map[string]any{
		"root_dir":         workshopslot.RootDir(*stateDir),
		"active":           active,
		"toolchain":        tc,
		"baseline_version": baseVer,
		"feature_count":    len(features),
	})
}
