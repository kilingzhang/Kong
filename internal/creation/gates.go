package creation

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	machoCodeSigCmd = macho.LoadCmd(0x1d) // LC_CODE_SIGNATURE
	csMagicEmbedded = 0xfade0cc0
	csMagicCodeDir  = 0xfade0c02
	csSlotCodeDir   = 0
)

// VerifyBuildConfig configures Gates 0-2 executed by `kong creation` (never touching Keychain K_host).
type VerifyBuildConfig struct {
	StateDir      string
	BundleVersion string
	BundleSrcSHA  string
	BundleID      string
	TeamID        string
	BuildID       string
	HelpersDir    string
	TestPkgSpec   string
	SkipGate1Test bool
	WithE2E       bool
	OnStage       func(stage string, detail string)
	OnProgress    func(stage string, progress float64, detail string, logChunk string)
}

func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ExtractMachOCDHash parses LC_CODE_SIGNATURE directly in pure Go (zero codesign CLI)
// and computes the SHA-256 CDHash prefix (20 bytes) matching kSecCodeInfoUnique.
func ExtractMachOCDHash(path string) (string, error) {
	mf, err := macho.Open(path)
	if err != nil {
		return "", fmt.Errorf("open mach-o: %w", err)
	}
	defer mf.Close()

	var dataOff, dataSize uint32
	for _, load := range mf.Loads {
		raw := load.Raw()
		if len(raw) < 16 {
			continue
		}
		cmd := macho.LoadCmd(mf.ByteOrder.Uint32(raw[0:4]))
		if cmd == machoCodeSigCmd {
			dataOff = mf.ByteOrder.Uint32(raw[8:12])
			dataSize = mf.ByteOrder.Uint32(raw[12:16])
			break
		}
	}
	if dataOff == 0 || dataSize < 12 {
		return "", errors.New("missing LC_CODE_SIGNATURE")
	}

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	blob := make([]byte, dataSize)
	if _, err := f.ReadAt(blob, int64(dataOff)); err != nil {
		return "", fmt.Errorf("read code signature blob: %w", err)
	}
	if binary.BigEndian.Uint32(blob[0:4]) != csMagicEmbedded {
		return "", errors.New("unexpected SuperBlob magic")
	}
	count := binary.BigEndian.Uint32(blob[8:12])
	for i := uint32(0); i < count; i++ {
		idxOff := 12 + int(i)*8
		if idxOff+8 > len(blob) {
			break
		}
		slotType := binary.BigEndian.Uint32(blob[idxOff : idxOff+4])
		offset := binary.BigEndian.Uint32(blob[idxOff+4 : idxOff+8])
		if slotType != csSlotCodeDir {
			continue
		}
		if int(offset)+16 > len(blob) {
			return "", errors.New("truncated CodeDirectory")
		}
		cdMagic := binary.BigEndian.Uint32(blob[offset : offset+4])
		cdLen := binary.BigEndian.Uint32(blob[offset+4 : offset+8])
		if cdMagic != csMagicCodeDir || int(offset+cdLen) > len(blob) {
			return "", errors.New("invalid CodeDirectory blob")
		}
		sum := sha256.Sum256(blob[offset : offset+cdLen])
		// macOS kSecCodeInfoUnique uses the first 20 bytes of SHA-256(CodeDirectory).
		return hex.EncodeToString(sum[:20]), nil
	}
	return "", errors.New("CodeDirectory slot not found in LC_CODE_SIGNATURE")
}

func runCommandCapture(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func runCommandStream(
	ctx context.Context,
	dir string,
	env []string,
	onTick func(),
	onLine func(line string),
	name string,
	args ...string,
) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return "", err
	}

	var buf bytes.Buffer
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 512*1024)
		for sc.Scan() {
			line := sc.Text()
			buf.WriteString(line)
			buf.WriteByte('\n')
			if onLine != nil {
				onLine(line)
			}
		}
		if rest, err := io.ReadAll(pr); err == nil && len(rest) > 0 {
			buf.Write(rest)
		}
	}()

	waitCh := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = pw.Close()
		<-scanDone
		waitCh <- err
	}()

	var tickCh <-chan time.Time
	if onTick != nil {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		tickCh = ticker.C
	}

	for {
		select {
		case err := <-waitCh:
			return buf.String(), err
		case <-tickCh:
			onTick()
		}
	}
}

// quoteGoEnvPath quotes a single argument or flag token for Go env lists and -ldflags
// (compatible with Go's cmd/internal/quoted.Split).
func quoteGoEnvPath(p string) string {
	switch {
	case !strings.ContainsAny(p, " \t\n\r'\""):
		return p
	case !strings.Contains(p, "'"):
		return "'" + p + "'"
	case !strings.Contains(p, "\""):
		return "\"" + p + "\""
	default:
		return filepath.Base(p)
	}
}

func buildCoreLDFlags(repo, buildID, bundleID, bundleVersion string) string {
	flags := []string{"-s", "-w", "-X", quoteGoEnvPath("main.CoreBuildID=" + buildID)}
	if readRepoMygoVersion(repo) == "" {
		return strings.Join(flags, " ")
	}
	flags = append(flags, "-X", "github.com/egoist/mygo.production=1")

	var cfg struct {
		Name       string `json:"name"`
		Identifier string `json:"identifier"`
		Version    string `json:"version"`
		Updates    *struct {
			PublicKey string `json:"publicKey"`
			Github    string `json:"github"`
			TagPrefix string `json:"tagPrefix"`
			URL       string `json:"url"`
		} `json:"updates"`
	}
	if raw, err := os.ReadFile(filepath.Join(repo, "mygo.json")); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}

	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = "Kong"
	}
	ver := strings.TrimSpace(bundleVersion)
	if ver == "" {
		ver = strings.TrimSpace(cfg.Version)
	}
	id := strings.TrimSpace(bundleID)
	if id == "" {
		id = strings.TrimSpace(cfg.Identifier)
	}

	flags = append(flags, "-X", quoteGoEnvPath("github.com/egoist/mygo.packageName="+name))
	if ver != "" {
		flags = append(flags, "-X", quoteGoEnvPath("github.com/egoist/mygo.packageVersion="+ver))
	}
	if id != "" {
		flags = append(flags, "-X", quoteGoEnvPath("github.com/egoist/mygo.packageIdentifier="+id))
	}
	if cfg.Updates != nil {
		pub := strings.TrimSpace(cfg.Updates.PublicKey)
		gh := strings.TrimSpace(cfg.Updates.Github)
		prefix := strings.TrimSpace(cfg.Updates.TagPrefix)
		rawURL := strings.TrimRight(strings.TrimSpace(cfg.Updates.URL), "/")
		var feed string
		if gh != "" {
			if prefix != "" && prefix != "v" {
				feed = fmt.Sprintf("github:%s@%s:update-darwin-arm64.json", gh, prefix)
			} else {
				feed = fmt.Sprintf("https://github.com/%s/releases/latest/download/update-darwin-arm64.json", gh)
			}
		} else if rawURL != "" {
			feed = rawURL + "/update-darwin-arm64.json"
		}
		if feed != "" && pub != "" {
			flags = append(flags, "-X", quoteGoEnvPath("github.com/egoist/mygo.packageUpdateFeed="+feed))
			flags = append(flags, "-X", quoteGoEnvPath("github.com/egoist/mygo.packageUpdateKey="+pub))
		}
	}
	return strings.Join(flags, " ")
}

func buildCreationEnv(stateDir string, tc ResolvedToolchain, extra ...string) []string {
	cacheRoot := filepath.Join(RootDir(stateDir), "cache")
	_ = EnsurePrivateDir(cacheRoot)
	goCache := filepath.Join(cacheRoot, "gocache")
	goPath := filepath.Join(cacheRoot, "gopath")
	zigCache := filepath.Join(cacheRoot, "zigcache")
	_ = os.MkdirAll(goCache, 0700)
	_ = os.MkdirAll(goPath, 0700)
	_ = os.MkdirAll(zigCache, 0700)

	var pathEntries []string
	if tc.GoBin != "" {
		pathEntries = append(pathEntries, filepath.Dir(tc.GoBin))
	}
	if tc.CCWrap != "" {
		if wrapDir := filepath.Dir(tc.CCWrap); wrapDir != "" {
			pathEntries = append(pathEntries, wrapDir)
		}
	}
	pathEntries = append(pathEntries, "/usr/bin", "/bin")
	env := []string{
		"HOME=" + os.Getenv("HOME"),
		"PATH=" + strings.Join(pathEntries, string(os.PathListSeparator)),
		"TMPDIR=" + os.TempDir(),
		"GOCACHE=" + goCache,
		"GOPATH=" + goPath,
		"ZIG_GLOBAL_CACHE_DIR=" + zigCache,
		"ZIG_LOCAL_CACHE_DIR=" + zigCache,
		"GO111MODULE=on",
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		"GOFLAGS=-mod=vendor -buildvcs=false",
		"DEVELOPER_DIR=/nonexistent",
	}
	env = append(env, extra...)
	return env
}

// syncLocalesCatalogGen regenerates locales/catalog_gen.go using mygo generate inside
// an isolated scratch app with zero Swift native modules so it never touches Xcode/CLT.
func syncLocalesCatalogGen(ctx context.Context, stateDir, repo, mygoBin string, tc ResolvedToolchain) (string, error) {
	localesDir := filepath.Join(repo, "locales")
	if info, err := os.Stat(localesDir); err != nil || !info.IsDir() {
		return "", nil
	}

	workDir := filepath.Join(RootDir(stateDir), "cache", "i18ngen-work")
	_ = os.RemoveAll(workDir)
	workLocales := filepath.Join(workDir, "locales")
	if err := os.MkdirAll(workLocales, 0700); err != nil {
		return "", err
	}
	defer os.RemoveAll(workDir)

	if err := os.WriteFile(filepath.Join(workDir, "go.mod"), []byte("module kongi18n\n\ngo 1.24\n"), 0600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(workDir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(workDir, "mygo.json"), []byte(`{"name":"Kong","id":"app.kong.desktop","i18n":{"dir":"locales","source":"en"}}`), 0600); err != nil {
		return "", err
	}

	entries, err := os.ReadDir(localesDir)
	if err != nil {
		return "", err
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".go") {
			continue
		}
		data, rErr := os.ReadFile(filepath.Join(localesDir, name))
		if rErr != nil {
			return "", rErr
		}
		if wErr := os.WriteFile(filepath.Join(workLocales, name), data, 0600); wErr != nil {
			return "", wErr
		}
	}

	genEnv := buildCreationEnv(stateDir, tc, "CGO_ENABLED=0", "CI=true", "CC=false", "GOFLAGS=-buildvcs=false")
	out, err := runCommandCapture(ctx, workDir, genEnv, mygoBin, "generate", ".")
	if err != nil {
		return out, err
	}

	genPath := filepath.Join(workLocales, "catalog_gen.go")
	genBytes, err := os.ReadFile(genPath)
	if err != nil {
		return out, err
	}
	dstCatalog := filepath.Join(localesDir, "catalog_gen.go")
	oldBytes, oldErr := os.ReadFile(dstCatalog)
	if oldErr != nil || !bytes.Equal(oldBytes, genBytes) {
		if wErr := WriteBytesAtomic(dstCatalog, genBytes, 0644); wErr != nil {
			return out, wErr
		}
	}
	return out, nil
}

func readRepoMygoVersion(repo string) string {
	data, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "github.com/egoist/mygo" {
			return fields[1]
		}
		if len(fields) >= 3 && fields[0] == "require" && fields[1] == "github.com/egoist/mygo" {
			return fields[2]
		}
	}
	return ""
}

func ensureMygoBin(ctx context.Context, stateDir, repo, helpersDir string, tc ResolvedToolchain, emit func(stage, msg string)) string {
	if helpersDir != "" {
		cand := filepath.Join(helpersDir, "mygo")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if tc.Dir != "" {
		cachedBin := filepath.Join(tc.Dir, "bin", "mygo")
		stampPath := cachedBin + ".version"
		wantVer := readRepoMygoVersion(repo)
		if info, err := os.Stat(cachedBin); err == nil && !info.IsDir() {
			stamp, _ := os.ReadFile(stampPath)
			if wantVer == "" || strings.TrimSpace(string(stamp)) == wantVer {
				return cachedBin
			}
		}
		vendorCmd := filepath.Join(repo, "vendor", "github.com", "egoist", "mygo", "cmd", "mygo")
		if info, err := os.Stat(vendorCmd); err == nil && info.IsDir() && tc.GoBin != "" {
			if emit != nil {
				emit("gate1_static", "Building local mygo tool from vendored source...")
			}
			_ = os.MkdirAll(filepath.Dir(cachedBin), 0700)
			tmpBin := cachedBin + ".tmp"
			_ = os.Remove(tmpBin)
			buildEnv := buildCreationEnv(stateDir, tc, "CGO_ENABLED=0", "CC=false")
			out, err := runCommandCapture(ctx, repo, buildEnv, tc.GoBin,
				"build", "-mod=vendor", "-buildvcs=false", "-trimpath", "-ldflags", "-s -w",
				"-o", tmpBin, "github.com/egoist/mygo/cmd/mygo")
			if err == nil {
				_ = os.Chmod(tmpBin, 0700)
				if os.Rename(tmpBin, cachedBin) == nil {
					if wantVer != "" {
						_ = os.WriteFile(stampPath, []byte(wantVer+"\n"), 0600)
					}
					return cachedBin
				}
			} else if emit != nil && out != "" {
				emit("gate1_static", out)
			}
			_ = os.Remove(tmpBin)
		}
	}
	if p, err := exec.LookPath("mygo"); err == nil {
		return p
	}
	return ""
}

type gate1TestPlan struct {
	skip      bool
	explicit  bool
	packages  []string
	rootRegex string
	summary   string
}

var testFuncDeclRe = regexp.MustCompile(`(?m)^func\s+(Test[A-Za-z0-9_]+)\s*\(`)

func dirHasGoTests(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), "_test.go") {
			return true
		}
	}
	return false
}

func nearestGoPackageWithTests(repo, rel string) (string, bool) {
	dir := filepath.ToSlash(filepath.Dir(rel))
	for dir != "." && dir != "" && dir != "/" {
		abs := filepath.Join(repo, filepath.FromSlash(dir))
		if dirHasGoTests(abs) {
			return "./" + dir, true
		}
		parent := filepath.ToSlash(filepath.Dir(dir))
		if parent == dir || parent == "internal" || parent == "cmd" || parent == "." {
			break
		}
		dir = parent
	}
	return "", false
}

func matchRootTestFiles(repo, rel string) []string {
	if strings.HasSuffix(rel, "_test.go") {
		p := filepath.Join(repo, rel)
		if _, err := os.Stat(p); err == nil {
			return []string{p}
		}
		return nil
	}
	entries, err := os.ReadDir(repo)
	if err != nil {
		return nil
	}
	var rootTests []string
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), "_test.go") {
			rootTests = append(rootTests, ent.Name())
		}
	}
	sort.Strings(rootTests)

	stem := strings.TrimSuffix(rel, ".go")
	exact := stem + "_test.go"
	var matched []string
	seen := make(map[string]struct{})
	addFile := func(name string) {
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			matched = append(matched, filepath.Join(repo, name))
		}
	}
	for _, name := range rootTests {
		if name == exact || strings.HasPrefix(name, stem+"_") {
			addFile(name)
		}
	}
	parts := strings.Split(stem, "_")
	for k := len(parts) - 1; k >= 1 && len(matched) == 0; k-- {
		prefix := strings.Join(parts[:k], "_")
		for _, name := range rootTests {
			if name == prefix+"_test.go" || strings.HasPrefix(name, prefix+"_") {
				addFile(name)
			}
		}
	}
	return matched
}

func collectTestFuncNames(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	matches := testFuncDeclRe.FindAllSubmatch(raw, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) >= 2 {
			out = append(out, string(m[1]))
		}
	}
	return out
}

func planGate1Tests(repo string, changedFiles []string, explicitPkgSpec string) gate1TestPlan {
	if spec := strings.TrimSpace(explicitPkgSpec); spec != "" {
		return gate1TestPlan{
			explicit: true,
			packages: strings.Fields(spec),
		}
	}
	if len(changedFiles) == 0 {
		return gate1TestPlan{
			skip:    true,
			summary: "No modified files relative to baseline; static checks passed.",
		}
	}

	pkgSet := make(map[string]struct{})
	needRoot := false
	rootPatterns := make(map[string]struct{})
	addRootSmoke := func() {
		rootPatterns["TestI18n.*"] = struct{}{}
	}
	addLocalePatterns := func() {
		rootPatterns["TestI18n.*"] = struct{}{}
		rootPatterns["TestLocale.*"] = struct{}{}
		rootPatterns["TestCatalog.*"] = struct{}{}
		rootPatterns["TestShortcut.*"] = struct{}{}
	}

	const maxRootTests = 24
	exactNames := make([]string, 0, 8)
	exactSeen := make(map[string]struct{})

	for _, rawRel := range changedFiles {
		rel := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(rawRel), "./"))
		if rel == "" {
			continue
		}
		switch {
		case strings.HasPrefix(rel, "internal/") || strings.HasPrefix(rel, "cmd/"):
			if pkg, ok := nearestGoPackageWithTests(repo, rel); ok {
				pkgSet[pkg] = struct{}{}
			}
		case strings.HasPrefix(rel, "locales/") || strings.HasPrefix(rel, "resources/"):
			needRoot = true
			addLocalePatterns()
		case !strings.Contains(rel, "/") && strings.HasSuffix(rel, ".go"):
			needRoot = true
			addRootSmoke()
			for _, testFile := range matchRootTestFiles(repo, rel) {
				for _, fn := range collectTestFuncNames(testFile) {
					if _, dup := exactSeen[fn]; !dup {
						exactSeen[fn] = struct{}{}
						exactNames = append(exactNames, fn)
					}
				}
			}
		default:
			needRoot = true
			addRootSmoke()
		}
	}

	sort.Strings(exactNames)
	if len(exactNames) > maxRootTests {
		exactNames = exactNames[:maxRootTests]
	}
	for _, fn := range exactNames {
		rootPatterns[fn] = struct{}{}
	}

	pkgs := make([]string, 0, len(pkgSet))
	for pkg := range pkgSet {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)

	var rootRegex string
	if needRoot {
		if len(rootPatterns) == 0 {
			addRootSmoke()
		}
		pats := make([]string, 0, len(rootPatterns))
		for p := range rootPatterns {
			pats = append(pats, p)
		}
		sort.Strings(pats)
		rootRegex = "^(" + strings.Join(pats, "|") + ")$"
	}

	if len(pkgs) == 0 && !needRoot {
		return gate1TestPlan{
			skip:    true,
			summary: "Modified packages contain no Go tests; static checks passed.",
		}
	}

	return gate1TestPlan{
		packages:  pkgs,
		rootRegex: rootRegex,
	}
}

func isBuildVerbosePkgLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return false
	}
	if strings.ContainsAny(trimmed, " \t:()") {
		return false
	}
	return trimmed == "kong" || strings.Contains(trimmed, "/") || !strings.Contains(trimmed, ".")
}

// RunVerifyAndBuild executes Gate 0 (protected boundary), Gate 1 (i18n/generate/vet/test),
// and Gate 2 (CLT-free libKongCore.dylib + conditional kong) into builds/pending/.
func RunVerifyAndBuild(ctx context.Context, cfg VerifyBuildConfig) (*GateReceipt, string, error) {
	var (
		emitMu      sync.Mutex
		logBuf      bytes.Buffer
		curProgress float64
		curStage    string
		curDetail   string
	)
	emitProgress := func(stage string, progress float64, detail string, msg string) {
		emitMu.Lock()
		defer emitMu.Unlock()
		if stage != "" {
			curStage = stage
		}
		if progress > curProgress {
			if progress > 1 {
				progress = 1
			}
			curProgress = progress
		}
		if detail != "" {
			curDetail = detail
		}
		if msg != "" {
			logBuf.WriteString(msg)
			if !strings.HasSuffix(msg, "\n") {
				logBuf.WriteByte('\n')
			}
		}
		if cfg.OnStage != nil && (msg != "" || (stage != "" && stage == curStage)) {
			cfg.OnStage(curStage, msg)
		}
		if cfg.OnProgress != nil {
			cfg.OnProgress(curStage, curProgress, curDetail, msg)
		}
	}
	logSnapshot := func() string {
		emitMu.Lock()
		defer emitMu.Unlock()
		return logBuf.String()
	}
	legacyEmit := func(stage, msg string) {
		emitProgress(stage, curProgress, "", msg)
	}

	repo := RepoDir(cfg.StateDir)
	if _, err := os.Stat(filepath.Join(repo, "go.mod")); err != nil {
		return nil, "", fmt.Errorf("creation repo not bootstrapped: %w", err)
	}

	var steps []GateStepStatus
	buildID := strings.TrimSpace(cfg.BuildID)
	if buildID == "" {
		buildID = fmt.Sprintf("sd-%s-%s", time.Now().UTC().Format("20060102-150405"), randomHex8())
	}
	defer func() {
		persistBuildLog(cfg.StateDir, buildID, logSnapshot())
	}()

	// Gate 0: Diff & protected file boundary check across active stack + uncommitted worktree deltas.
	emitProgress("gate0_boundary", 0.03, "", "== Gate 0: Boundary check ==")
	t0 := time.Now()
	deltas, err := WorktreeDiff(cfg.StateDir)
	if err != nil {
		emitProgress("gate0_boundary", 0.03, "", err.Error())
		return nil, logSnapshot(), fmt.Errorf("gate 0 boundary check: %w", err)
	}
	seenChanged := make(map[string]struct{}, len(deltas))
	changedFiles := make([]string, 0, len(deltas))
	serverChanged := false
	recordChanged := func(rel string) error {
		if IsForbiddenRepoPath(rel) {
			return fmt.Errorf("protected file modification blocked: %s", rel)
		}
		if MatchesServerDomain(rel) {
			serverChanged = true
		}
		if _, exists := seenChanged[rel]; !exists {
			seenChanged[rel] = struct{}{}
			changedFiles = append(changedFiles, rel)
		}
		return nil
	}
	if wv, wErr := ActiveWorkingVersion(cfg.StateDir); wErr == nil && wv != nil {
		for _, fd := range wv.Files {
			if err := recordChanged(fd.Path); err != nil {
				emitProgress("gate0_boundary", 0.05, "", err.Error())
				return nil, logSnapshot(), fmt.Errorf("gate 0 boundary check: %w", err)
			}
		}
	}
	if features, fErr := ListFeatures(cfg.StateDir); fErr == nil {
		for _, fp := range features {
			if !fp.Enabled || fp.Status != FeatureStatusActive {
				continue
			}
			for _, fd := range fp.Files {
				if err := recordChanged(fd.Path); err != nil {
					emitProgress("gate0_boundary", 0.05, "", err.Error())
					return nil, logSnapshot(), fmt.Errorf("gate 0 boundary check: %w", err)
				}
			}
		}
	}
	for _, d := range deltas {
		if err := recordChanged(d.Path); err != nil {
			emitProgress("gate0_boundary", 0.05, "", err.Error())
			return nil, logSnapshot(), fmt.Errorf("gate 0 boundary check: %w", err)
		}
	}
	emitProgress("gate0_boundary", 0.10, fmt.Sprintf("%d file(s)", len(changedFiles)), "")
	steps = append(steps, GateStepStatus{
		Name:       "gate0_boundary",
		Passed:     true,
		DurationMS: time.Since(t0).Milliseconds(),
		Summary:    fmt.Sprintf("%d modified files", len(changedFiles)),
	})

	// Resolve hermetic toolchain.
	tc := ResolveToolchain(cfg.StateDir)
	if !tc.Ready {
		if os.Getenv("KONG_CREATION_ALLOW_HOST_GO") == "1" {
			if hostGo, gErr := exec.LookPath("go"); gErr == nil {
				tc.GoBin = hostGo
			}
		}
	}
	if tc.GoBin == "" {
		return nil, logSnapshot(), errors.New("portable Go toolchain is not installed")
	}

	// Gate 1: Static checks (mygo i18n check, generate, vet) & incremental tests.
	emitProgress("gate1_static", 0.12, "mygo", "== Gate 1: i18n, generate & static checks ==")
	t1 := time.Now()
	mygoBin := ensureMygoBin(ctx, cfg.StateDir, repo, cfg.HelpersDir, tc, legacyEmit)
	baseEnv := buildCreationEnv(cfg.StateDir, tc, "CGO_ENABLED=0", "CI=true", "CC=false")
	if mygoBin != "" {
		emitProgress("gate1_static", 0.16, "i18n", "")
		out, err := runCommandCapture(ctx, repo, baseEnv, mygoBin, "i18n", "check", ".")
		if out != "" {
			emitProgress("gate1_static", 0.21, "i18n", out)
		}
		if err != nil {
			return nil, logSnapshot(), fmt.Errorf("gate 1 (i18n check .): %w", err)
		}

		emitProgress("gate1_static", 0.23, "locales", "")
		genOut, err := syncLocalesCatalogGen(ctx, cfg.StateDir, repo, mygoBin, tc)
		if genOut != "" {
			emitProgress("gate1_static", 0.27, "locales", genOut)
		}
		if err != nil {
			return nil, logSnapshot(), fmt.Errorf("gate 1 (generate .): %w", err)
		}

		emitProgress("gate1_static", 0.29, "vet", "")
		vetFrac := 0.29
		out, err = runCommandStream(ctx, repo, baseEnv, func() {
			if vetFrac < 0.35 {
				vetFrac += 0.01
				emitProgress("gate1_static", vetFrac, "vet", "")
			}
		}, func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				emitProgress("gate1_static", vetFrac, "vet", line)
			}
		}, mygoBin, "vet", ".")
		if err != nil {
			if strings.TrimSpace(out) != "" && logSnapshot() == "" {
				emitProgress("gate1_static", vetFrac, "vet", out)
			}
			return nil, logSnapshot(), fmt.Errorf("gate 1 (vet .): %w", err)
		}
	} else {
		emitProgress("gate1_static", 0.24, "vet", "")
		vetFrac := 0.24
		out, err := runCommandStream(ctx, repo, baseEnv, func() {
			if vetFrac < 0.35 {
				vetFrac += 0.015
				emitProgress("gate1_static", vetFrac, "vet", "")
			}
		}, func(line string) {
			if strings.TrimSpace(line) != "" {
				emitProgress("gate1_static", vetFrac, "vet", line)
			}
		}, tc.GoBin, "vet", "-mod=vendor", "-buildvcs=false", "./...")
		if err != nil {
			if strings.TrimSpace(out) != "" && logSnapshot() == "" {
				emitProgress("gate1_static", vetFrac, "vet", out)
			}
			return nil, logSnapshot(), fmt.Errorf("gate 1 (go vet): %w", err)
		}
	}

	if !cfg.SkipGate1Test {
		plan := planGate1Tests(repo, changedFiles, cfg.TestPkgSpec)
		if plan.skip {
			emitProgress("gate1_tests", 0.64, "skipped", plan.summary)
		} else {
			doneCount := 0
			testFrac := 0.36
			runTestInvocation := func(desc string, args ...string) error {
				emitProgress("gate1_tests", testFrac, desc, desc)
				_, err := runCommandStream(ctx, repo, baseEnv, func() {
					if testFrac < 0.62 {
						testFrac += 0.008
						emitProgress("gate1_tests", testFrac, "", "")
					}
				}, func(line string) {
					trimmed := strings.TrimSpace(line)
					if trimmed == "" {
						return
					}
					if !strings.HasPrefix(line, " ") && strings.HasPrefix(line, "=== RUN   ") {
						name := strings.TrimSpace(strings.TrimPrefix(line, "=== RUN   "))
						emitProgress("gate1_tests", testFrac, name, "")
						return
					}
					if strings.HasPrefix(line, "=== ") || strings.HasPrefix(line, "    --- PASS:") || strings.HasPrefix(line, "    --- SKIP:") {
						return
					}
					if strings.HasPrefix(line, "--- PASS:") || strings.HasPrefix(line, "--- SKIP:") || strings.HasPrefix(line, "ok  \t") || strings.HasPrefix(line, "ok ") {
						doneCount++
						target := 0.36 + 0.27*(1-1/(1+0.18*float64(doneCount)))
						if target > testFrac {
							testFrac = target
						}
					}
					emitProgress("gate1_tests", testFrac, "", line)
				}, tc.GoBin, args...)
				return err
			}

			if plan.explicit {
				args := append([]string{"test", "-mod=vendor", "-buildvcs=false", "-v"}, plan.packages...)
				if err := runTestInvocation("Running Go tests ("+strings.Join(plan.packages, " ")+")...", args...); err != nil {
					return nil, logSnapshot(), fmt.Errorf("gate 1 tests failed: %w", err)
				}
			} else {
				if len(plan.packages) > 0 {
					args := append([]string{"test", "-mod=vendor", "-buildvcs=false", "-short", "-v"}, plan.packages...)
					if err := runTestInvocation("Running package tests: "+strings.Join(plan.packages, " "), args...); err != nil {
						return nil, logSnapshot(), fmt.Errorf("gate 1 tests failed: %w", err)
					}
				}
				if plan.rootRegex != "" {
					if err := runTestInvocation("Running targeted root tests...", "test", "-mod=vendor", "-buildvcs=false", "-short", "-v", "-run", plan.rootRegex, "."); err != nil {
						return nil, logSnapshot(), fmt.Errorf("gate 1 tests failed: %w", err)
					}
				}
			}
			emitProgress("gate1_tests", 0.64, "", "")
		}
	} else {
		emitProgress("gate1_tests", 0.64, "skipped", "")
	}
	steps = append(steps, GateStepStatus{
		Name:       "gate1_verify",
		Passed:     true,
		DurationMS: time.Since(t1).Milliseconds(),
		Summary:    "i18n, vet & tests passed",
	})

	// Gate 2: Build libKongCore.dylib (+ kong if needed) into builds/pending/.
	if tc.ZigBin == "" || !tc.Ready {
		if _, sErr := os.Stat(tc.CCWrap); sErr != nil {
			return nil, logSnapshot(), errors.New("portable Zig + sysroot compiler is not ready")
		}
	}
	buildEnd := 0.94
	if serverChanged {
		buildEnd = 0.88
	}
	emitProgress("gate2_build", 0.65, "libKongCore.dylib", "== Gate 2: Building libKongCore.dylib (CLT-free) ==")
	t2 := time.Now()

	pendingDir := SlotDir(cfg.StateDir, SlotPending)
	_ = os.RemoveAll(pendingDir)
	if err := EnsurePrivateDir(pendingDir); err != nil {
		return nil, logSnapshot(), err
	}

	baseVer := cfg.BundleVersion
	srcSHA := cfg.BundleSrcSHA
	if base, bErr := LoadActiveBaseline(cfg.StateDir); bErr == nil {
		if baseVer == "" {
			baseVer = base.Version
		}
		if srcSHA == "" {
			srcSHA = base.SrcSHA256
		}
	}

	tags := "kong_core"
	if cfg.WithE2E {
		tags = "kong_core,e2e"
	}
	dylibOut := filepath.Join(pendingDir, "libKongCore.dylib")
	ldFlags := buildCoreLDFlags(repo, buildID, cfg.BundleID, baseVer)
	cgoEnv := buildCreationEnv(cfg.StateDir, tc,
		"CGO_ENABLED=1",
		"GOOS=darwin",
		"GOARCH=arm64",
		"CC="+quoteGoEnvPath(tc.CCWrap),
		"KONG_CREATION_ZIG_BIN="+tc.ZigBin,
	)

	pkgCount := 0
	buildFrac := 0.65
	var buildDiag strings.Builder
	rawBuildOut, err := runCommandStream(ctx, repo, cgoEnv, func() {
		if buildFrac < buildEnd-0.02 {
			buildFrac += 0.008
			emitProgress("gate2_build", buildFrac, "", "")
		}
	}, func(line string) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return
		}
		if isBuildVerbosePkgLine(trimmed) {
			pkgCount++
			target := 0.65 + (buildEnd-0.67)*(1-1/(1+0.025*float64(pkgCount)))
			if target > buildFrac {
				buildFrac = target
			}
			emitProgress("gate2_build", buildFrac, trimmed, "")
			return
		}
		buildDiag.WriteString(line)
		buildDiag.WriteByte('\n')
		emitProgress("gate2_build", buildFrac, "", line)
	}, tc.GoBin,
		"build", "-v", "-mod=vendor", "-buildmode=c-shared", "-tags", tags, "-buildvcs=false", "-trimpath",
		"-ldflags", ldFlags, "-o", dylibOut, ".")
	if err != nil {
		if buildDiag.Len() == 0 && strings.TrimSpace(rawBuildOut) != "" {
			emitProgress("gate2_build", buildFrac, "", rawBuildOut)
		}
		return nil, logSnapshot(), fmt.Errorf("gate 2 build libKongCore.dylib failed: %w", err)
	}
	// Remove C header artifact emitted alongside -buildmode=c-shared.
	_ = os.Remove(filepath.Join(pendingDir, "libKongCore.h"))
	_ = os.Chmod(dylibOut, 0700)
	emitProgress("gate2_build", buildEnd, "libKongCore.dylib", "")

	dylibSHA, err := FileSHA256(dylibOut)
	if err != nil {
		return nil, logSnapshot(), err
	}
	dylibCDHash, err := ExtractMachOCDHash(dylibOut)
	if err != nil {
		return nil, logSnapshot(), fmt.Errorf("extract CDHash: %w", err)
	}

	var serverSHA string
	finalStage := "gate2_build"
	if serverChanged {
		finalStage = "gate2_server"
		srvFrac := 0.88
		emitProgress("gate2_server", srvFrac, "kong", "Server domain changed; rebuilding pure-Go kong...")
		serverOut := filepath.Join(pendingDir, "kong")
		srvEnv := buildCreationEnv(cfg.StateDir, tc, "CGO_ENABLED=0", "GOOS=darwin", "GOARCH=arm64")
		srvPkgs := 0
		var srvDiag strings.Builder
		sOut, err := runCommandStream(ctx, repo, srvEnv, func() {
			if srvFrac < 0.96 {
				srvFrac += 0.01
				emitProgress("gate2_server", srvFrac, "kong", "")
			}
		}, func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			if isBuildVerbosePkgLine(trimmed) {
				srvPkgs++
				target := 0.88 + 0.08*(1-1/(1+0.04*float64(srvPkgs)))
				if target > srvFrac {
					srvFrac = target
				}
				emitProgress("gate2_server", srvFrac, trimmed, "")
				return
			}
			srvDiag.WriteString(line)
			srvDiag.WriteByte('\n')
			emitProgress("gate2_server", srvFrac, "", line)
		}, tc.GoBin,
			"build", "-v", "-mod=vendor", "-buildvcs=false", "-trimpath",
			"-ldflags", "-s -w", "-o", serverOut, "./cmd/kong")
		if err != nil {
			if srvDiag.Len() == 0 && strings.TrimSpace(sOut) != "" {
				emitProgress("gate2_server", srvFrac, "", sOut)
			}
			return nil, logSnapshot(), fmt.Errorf("gate 2 build kong failed: %w", err)
		}
		_ = os.Chmod(serverOut, 0700)
		serverSHA, err = FileSHA256(serverOut)
		if err != nil {
			return nil, logSnapshot(), err
		}
	}

	emitProgress(finalStage, 0.98, "receipt", "")
	steps = append(steps, GateStepStatus{
		Name:       "gate2_build",
		Passed:     true,
		DurationMS: time.Since(t2).Milliseconds(),
		Summary:    "dylib built & linker-signed",
	})

	receipt := &GateReceipt{
		V:             1,
		BuildID:       buildID,
		BaseVersion:   baseVer,
		SrcSHA256:     srcSHA,
		DylibSHA256:   dylibSHA,
		DylibCDHash:   dylibCDHash,
		ServerSHA:     serverSHA,
		ServerChanged: serverChanged,
		BundleID:      cfg.BundleID,
		TeamID:        cfg.TeamID,
		ChangedFiles:  changedFiles,
		Steps:         steps,
		BuiltAt:       time.Now().UTC().Format(time.RFC3339),
	}
	if err := WriteJSONAtomic(filepath.Join(pendingDir, "receipt.json"), receipt); err != nil {
		return nil, logSnapshot(), err
	}
	if baseDeltas, dErr := DiffWorktreeAgainstBaseline(cfg.StateDir); dErr == nil {
		_ = WriteJSONAtomic(SlotSourceDeltasPath(cfg.StateDir, SlotPending), baseDeltas)
	}
	emitProgress(finalStage, 1.0, buildID, fmt.Sprintf("== Verification & build complete (%s) ==", buildID))
	return receipt, logSnapshot(), nil
}

const (
	maxPersistedBuildLogBytes  = 1 << 20
	maxPersistedBuildLogFiles  = 20
	persistedBuildLogRetention = 7 * 24 * time.Hour
)

// persistBuildLog writes the current build log under diagnostics/builds so a
// failed Gate survives an app restart and can be attached to a diagnostic
// bundle. The newest 20 files and 7 days are retained.
func persistBuildLog(stateDir, buildID, logText string) {
	text := strings.TrimSpace(logText)
	if text == "" {
		return
	}
	if len(text) > maxPersistedBuildLogBytes {
		text = "...\n" + text[len(text)-maxPersistedBuildLogBytes:]
	}
	dir := filepath.Join(stateDir, "diagnostics", "builds")
	if err := EnsurePrivateDir(dir); err != nil {
		return
	}
	path := filepath.Join(dir, sanitizeComponent(buildID)+".log")
	_ = WriteBytesAtomic(path, []byte(text+"\n"), 0600)
	pruneBuildLogs(dir, time.Now())
}

func pruneBuildLogs(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type buildLogFile struct {
		path    string
		modTime time.Time
	}
	files := make([]buildLogFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, buildLogFile{path: filepath.Join(dir, entry.Name()), modTime: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})
	cutoff := now.Add(-persistedBuildLogRetention)
	for i, file := range files {
		if i >= maxPersistedBuildLogFiles || file.modTime.Before(cutoff) {
			_ = os.Remove(file.path)
		}
	}
}
