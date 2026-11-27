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
