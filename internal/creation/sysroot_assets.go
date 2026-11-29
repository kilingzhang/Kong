package creation

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
)

// CCWrapScript is the verified Apple CLT-free zig cc wrapper (0700).
const CCWrapScript = `#!/bin/zsh
set -eu
WRAP_ROOT="${0:A:h}"
ZIG_BIN="${KONG_CREATION_ZIG_BIN:-$WRAP_ROOT/zig/zig-aarch64-macos-0.14.1/zig}"
SYSROOT="$WRAP_ROOT/sysroot"

typeset -a out
skip_next=0
for arg in "$@"; do
  if (( skip_next )); then
    skip_next=0
    continue
  fi
  if [[ "$arg" == "-arch" ]]; then
    skip_next=1
    continue
  fi
  out+=("$arg")
done

exec "$ZIG_BIN" cc -target aarch64-macos.13.0 \
  -L"$SYSROOT/usr/lib" \
  -F"$SYSROOT/System/Library/Frameworks" \
  "${out[@]}"
`

const LibResolvTBD = `--- !tapi-tbd
tbd-version:     4
targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
install-name:    '/usr/lib/libresolv.9.dylib'
current-version: 1
exports:
  - targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
    symbols:         [ _res_9_nclose, _res_9_ninit, _res_9_nsearch ]
...
`

const CoreFoundationTBD = `--- !tapi-tbd
tbd-version:     4
targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
install-name:    '/System/Library/Frameworks/CoreFoundation.framework/Versions/A/CoreFoundation'
current-version: 1
exports:
  - targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
    symbols:         [ _CFArrayAppendValue, _CFArrayCreateMutable, _CFArrayGetCount,
                       _CFArrayGetValueAtIndex, _CFDataCreate, _CFDataGetBytePtr,
                       _CFDataGetLength, _CFDateCreate, _CFDictionaryGetValueIfPresent,
                       _CFEqual, _CFErrorCopyDescription, _CFErrorGetCode,
                       _CFNumberGetValue, _CFRelease,
                       _CFStringCreateExternalRepresentation, _CFStringCreateWithBytes ]
...
`

const SecurityTBD = `--- !tapi-tbd
tbd-version:     4
targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
install-name:    '/System/Library/Frameworks/Security.framework/Versions/A/Security'
current-version: 1
exports:
  - targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
    symbols:         [ _SecCertificateCopyData, _SecCertificateCreateWithData,
                       _SecPolicyCreateSSL, _SecTrustCopyCertificateChain,
                       _SecTrustCreateWithCertificates, _SecTrustEvaluate,
                       _SecTrustEvaluateWithError, _SecTrustSetVerifyDate ]
...
`

// WriteSysrootAndCCWrap materializes cc-wrap and the clean-room .tbd v4 stubs under toolchainDir.
func WriteSysrootAndCCWrap(toolchainDir string) (string, error) {
	if err := workshopslot.EnsurePrivateDir(toolchainDir); err != nil {
		return "", err
	}
	usrLib := filepath.Join(toolchainDir, "sysroot", "usr", "lib")
	cfDir := filepath.Join(toolchainDir, "sysroot", "System", "Library", "Frameworks", "CoreFoundation.framework")
	secDir := filepath.Join(toolchainDir, "sysroot", "System", "Library", "Frameworks", "Security.framework")
	for _, d := range []string{usrLib, cfDir, secDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(usrLib, "libresolv.9.tbd"), []byte(LibResolvTBD), 0644); err != nil {
		return "", err
	}
	linkPath := filepath.Join(usrLib, "libresolv.tbd")
	_ = os.Remove(linkPath)
	if err := os.Symlink("libresolv.9.tbd", linkPath); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(cfDir, "CoreFoundation.tbd"), []byte(CoreFoundationTBD), 0644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(secDir, "Security.tbd"), []byte(SecurityTBD), 0644); err != nil {
		return "", err
	}
	ccWrapPath := filepath.Join(toolchainDir, "cc-wrap")
	if err := workshopslot.WriteBytesAtomic(ccWrapPath, []byte(CCWrapScript), 0700); err != nil {
		return "", err
	}
	return ccWrapPath, nil
}

const (
	// MaxSingleSourceFileBytes rejects accidental media, binaries, or dumps inside packed source archives.
	MaxSingleSourceFileBytes = 16 << 20
	// MaxSourceArchiveBytes enforces an upper bound on the compressed src.tar.zst payload.
	MaxSourceArchiveBytes = 100 << 20
)

var (
	allowedTopLevelDirs = map[string]struct{}{
		".agents":     {},
		"cmd":         {},
		"internal":    {},
		"locales":     {},
		"resources":   {},
		"script":      {},
		"vendor":      {},
		"pkg":         {},
		"plugins":     {},
		"third_party": {},
		"ui":          {},
	}
	allowedTopLevelFiles = map[string]struct{}{
		"go.mod":    {},
		"go.sum":    {},
		"mygo.json": {},
		"AGENTS.md": {},
	}
	skippedArchiveExtensions = []string{
		".mov", ".mp4", ".mkv", ".webm", ".avi",
		".tar", ".gz", ".tgz", ".zst", ".zip", ".dmg", ".pkg", ".iso",
		".test", ".exe", ".pyc", ".png.tmp",
		".db", ".sqlite", ".sqlite3", ".log", ".jsonl",
	}
)

func shouldSkipSourcePath(rel string, isDir bool) bool {
	if rel == "." || rel == "" {
		return false
	}
	slash := filepath.ToSlash(rel)
	parts := strings.Split(slash, "/")
	for i, p := range parts {
		if p == "" {
			continue
		}
		if i == 0 && p == ".agents" {
			continue
		}
		if strings.HasPrefix(p, ".") || p == "__pycache__" || p == "node_modules" {
			return true
		}
	}
	top := parts[0]
	if top == "vendor" {
		for _, p := range parts {
			if p == ".DS_Store" || p == ".git" {
				return true
			}
		}
		return false
	}
	if isDir {
		if _, ok := allowedTopLevelDirs[top]; !ok {
			return true
		}
		last := parts[len(parts)-1]
		for _, suffix := range []string{".app", ".framework", ".dSYM", ".xcarchive"} {
			if strings.HasSuffix(last, suffix) {
				return true
			}
		}
		return false
	}
	if len(parts) == 1 {
		if _, ok := allowedTopLevelFiles[top]; !ok && !strings.HasSuffix(top, ".go") {
			return true
		}
	} else if _, ok := allowedTopLevelDirs[top]; !ok {
		return true
	}
	lower := strings.ToLower(slash)
	for _, ext := range skippedArchiveExtensions {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// PackSourceTarZst archives srcDir deterministically into outPath and returns its canonical SrcSHA256.
func PackSourceTarZst(srcDir, outPath string) (string, error) {
	type srcItem struct {
		rel  string
		abs  string
		mode uint32
	}
	var items []srcItem
	if err := filepath.WalkDir(srcDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if shouldSkipSourcePath(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			// Follow symlinks inside workspace if regular/dir; skip escaping symlinks.
			info, err := os.Stat(path)
			if err != nil {
				return nil
			}
			if info.IsDir() {
				return nil
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			items = append(items, srcItem{rel: filepath.ToSlash(rel), abs: path, mode: uint32(info.Mode().Perm())})
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		items = append(items, srcItem{rel: filepath.ToSlash(rel), abs: path, mode: uint32(info.Mode().Perm())})
		return nil
	}); err != nil {
		return "", err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rel < items[j].rel })

	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(outPath), ".src-pack-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	zw, err := zstd.NewWriter(tmp, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		_ = tmp.Close()
		return "", err
	}
	tw := tar.NewWriter(zw)
	treeHash := sha256.New()

	for _, it := range items {
		data, err := os.ReadFile(it.abs)
		if err != nil {
			_ = tw.Close()
			_ = zw.Close()
			_ = tmp.Close()
			return "", err
		}
		if len(data) > MaxSingleSourceFileBytes {
			_ = tw.Close()
			_ = zw.Close()
			_ = tmp.Close()
			return "", fmt.Errorf("source file %s exceeds %d MiB limit (%d bytes)", it.rel, MaxSingleSourceFileBytes>>20, len(data))
		}
		fileSum := sha256.Sum256(data)
		fmt.Fprintf(treeHash, "%s\x00%04o\x00%x\n", it.rel, it.mode, fileSum)
		hdr := &tar.Header{
			Name:    it.rel,
			Mode:    int64(it.mode),
			Size:    int64(len(data)),
			ModTime: time.Unix(0, 0).UTC(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = zw.Close()
			_ = tmp.Close()
			return "", err
		}
		if _, err := tw.Write(data); err != nil {
			_ = tw.Close()
			_ = zw.Close()
			_ = tmp.Close()
			return "", err
		}
	}
	if err := tw.Close(); err != nil {
		_ = zw.Close()
		_ = tmp.Close()
		return "", err
	}
	if err := zw.Close(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Chmod(0644); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	st, err := os.Stat(tmpName)
	if err != nil {
		return "", err
	}
	if st.Size() > MaxSourceArchiveBytes {
		return "", fmt.Errorf("packed source archive exceeds %d MiB ceiling (%d bytes)", MaxSourceArchiveBytes>>20, st.Size())
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		return "", err
	}
	return hex.EncodeToString(treeHash.Sum(nil)), nil
}

func cleanArchiveRelPath(name string) (string, error) {
	slash := strings.TrimPrefix(filepath.ToSlash(name), "./")
	clean := filepath.Clean(filepath.FromSlash(slash))
	if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe archive path %q", name)
	}
	return filepath.ToSlash(clean), nil
}

// storeObject writes immutable content into objects/<sha256> and returns the hex digest.
func storeObject(stateDir string, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	objPath := filepath.Join(workshopslot.ObjectsDir(stateDir), hexSum)
	if _, err := os.Stat(objPath); err == nil {
		return hexSum, nil
	}
	if err := os.MkdirAll(workshopslot.ObjectsDir(stateDir), 0700); err != nil {
		return "", err
	}
	if err := workshopslot.WriteBytesAtomicNoSync(objPath, data, 0600); err != nil {
		return "", err
	}
	return hexSum, nil
}

func readObject(stateDir, hexSum string) ([]byte, error) {
	if hexSum == "" {
		return nil, nil
	}
	return os.ReadFile(filepath.Join(workshopslot.ObjectsDir(stateDir), hexSum))
}

// BootstrapBaselineFromArchive unpacks src.tar.zst purely in Go (zero git CLI) into
// objects/<sha256> and baselines/<version>.json, then materializes repo/ cleanly.
func BootstrapBaselineFromArchive(stateDir, version, expectedSrcSHA, archivePath string) (*kongproto.Baseline, *kongproto.MigrationReport, error) {
	if version == "" {
		return nil, nil, errors.New("baseline version is required")
	}
	for _, dir := range []string{workshopslot.RootDir(stateDir), workshopslot.ObjectsDir(stateDir), workshopslot.BaselinesDir(stateDir), workshopslot.FeaturesDir(stateDir), workshopslot.BuildsDir(stateDir), workshopslot.VersionsDir(stateDir), workshopslot.ExportsDir(stateDir)} {
		if err := workshopslot.EnsurePrivateDir(dir); err != nil {
			return nil, nil, err
		}
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	zr, err := zstd.NewReader(f)
	if err != nil {
		return nil, nil, err
	}
	defer zr.Close()

	tr := tar.NewReader(zr)
	files := make(map[string]kongproto.BaselineFileEntry)
	type rawEntry struct {
		rel  string
		mode uint32
		sum  [32]byte
	}
	var entries []rawEntry

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read src archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		rel, err := cleanArchiveRelPath(hdr.Name)
		if err != nil {
			return nil, nil, err
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, nil, err
		}
		hexSum, err := storeObject(stateDir, data)
		if err != nil {
			return nil, nil, err
		}
		mode := uint32(hdr.Mode & 0777)
		if mode == 0 {
			mode = 0644
		}
		files[rel] = kongproto.BaselineFileEntry{SHA256: hexSum, Mode: mode}
		var bSum [32]byte
		decoded, _ := hex.DecodeString(hexSum)
		copy(bSum[:], decoded)
		entries = append(entries, rawEntry{rel: rel, mode: mode, sum: bSum})
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	treeHash := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(treeHash, "%s\x00%04o\x00%x\n", e.rel, e.mode, e.sum)
	}
	actualSrcSHA := hex.EncodeToString(treeHash.Sum(nil))
	if expectedSrcSHA != "" && !strings.EqualFold(expectedSrcSHA, actualSrcSHA) {
		return nil, nil, fmt.Errorf("source archive checksum mismatch: got %s want %s", actualSrcSHA, expectedSrcSHA)
	}

	newBase := &kongproto.Baseline{
		Version:   version,
		SrcSHA256: actualSrcSHA,
		Files:     files,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := workshopslot.WriteJSONAtomic(workshopslot.BaselinePath(stateDir, version), newBase); err != nil {
		return nil, nil, err
	}

	idx, _ := workshopslot.LoadFeatureIndex(stateDir)
	var oldBase *kongproto.Baseline
	if idx.Base != "" && (idx.Base != version || idx.SrcSHA != actualSrcSHA) {
		var prev kongproto.Baseline
		if err := workshopslot.ReadJSONFile(workshopslot.BaselinePath(stateDir, idx.Base), &prev); err == nil {
			oldBase = &prev
		}
	}

	var report *kongproto.MigrationReport
	if oldBase != nil {
		report, err = MigrateStackToBaseline(stateDir, oldBase, newBase)
		if err != nil {
			return nil, nil, err
		}
	} else {
		idx.V = 1
		idx.Base = version
		idx.SrcSHA = actualSrcSHA
		if err := workshopslot.WriteJSONAtomic(workshopslot.FeaturesIndexPath(stateDir), idx); err != nil {
			return nil, nil, err
		}
		if err := MaterializeRepo(stateDir); err != nil {
			return nil, nil, err
		}
	}

	return newBase, report, nil
}
