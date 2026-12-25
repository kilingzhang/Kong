package creation

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ulikunitz/xz"
	"kong/internal/kongproto"
	"kong/internal/silence"
	"kong/internal/workshopslot"
)

const (
	DefaultGoVersion  = "1.27.5"
	DefaultGoURL      = "https://go.dev/dl/go1.27.5.darwin-arm64.tar.gz"
	DefaultGoSHA256   = "fc3e42ad253316ca380b8c79650e5949a2070035240bcba14020400eef19d2b0"
	DefaultZigVersion = "0.14.1"
	DefaultZigURL     = "https://ziglang.org/download/0.14.1/zig-aarch64-macos-0.14.1.tar.xz"
	DefaultZigSHA256  = "39f3dc5e79c22088ce878edc821dedb4ca5a1cd9f5ef915e9b3cc3053e8faefa"
)

// ResolvedToolchain describes the hermetic CLT-free toolchain paths.
type ResolvedToolchain struct {
	Dir        string `json:"dir"`
	GoBin      string `json:"go_bin"`
	ZigBin     string `json:"zig_bin"`
	CCWrap     string `json:"cc_wrap"`
	Sysroot    string `json:"sysroot"`
	GoVersion  string `json:"go_version"`
	ZigVersion string `json:"zig_version"`
	Ready      bool   `json:"ready"`
}

// ResolveToolchain inspects the installed portable toolchain (or KONG_CREATION_TOOLCHAIN_DIR override).
func ResolveToolchain(stateDir string) ResolvedToolchain {
	dir := strings.TrimSpace(os.Getenv("KONG_CREATION_TOOLCHAIN_DIR"))
	if dir == "" {
		dir = workshopslot.ToolchainDir(stateDir)
	}
	tc := ResolvedToolchain{
		Dir:        dir,
		GoBin:      filepath.Join(dir, "go", "bin", "go"),
		ZigBin:     filepath.Join(dir, "zig", "zig-aarch64-macos-0.14.1", "zig"),
		CCWrap:     filepath.Join(dir, "cc-wrap"),
		Sysroot:    filepath.Join(dir, "sysroot"),
		GoVersion:  DefaultGoVersion,
		ZigVersion: DefaultZigVersion,
	}
	if _, err := os.Stat(tc.GoBin); err != nil {
		return tc
	}
	if _, err := os.Stat(tc.ZigBin); err != nil {
		return tc
	}
	if _, err := os.Stat(tc.CCWrap); err != nil {
		if _, wErr := WriteSysrootAndCCWrap(dir); wErr != nil {
			return tc
		}
	}
	tc.Ready = true
	return tc
}

// archiveSilence is how long the download of an archive may go without data
// before it fails. The whole of it takes as long as the line needs.
const archiveSilence = time.Minute

type progressReader struct {
	r     io.Reader
	total int64
	read  int64
	cb    func(frac float64)
	last  time.Time
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	p.read += int64(n)
	if p.cb != nil && p.total > 0 && time.Since(p.last) > 120*time.Millisecond {
		p.last = time.Now()
		f := float64(p.read) / float64(p.total)
		if f > 1 {
			f = 1
		}
		p.cb(f)
	}
	return n, err
}

func obtainVerifiedArchive(ctx context.Context, envOverride, url, expectedSHA, tmpDir, label string, progress func(frac float64)) (string, bool, error) {
	return obtainVerifiedArchiveWithClient(ctx, verifiedArchiveFetchParams{
		envOverride: envOverride,
		url:         url,
		expectedSHA: expectedSHA,
		tmpDir:      tmpDir,
		label:       label,
		progress:    progress,
	})
}

type verifiedArchiveFetchParams struct {
	client      *http.Client
	envOverride string
	url         string
	expectedSHA string
	maxBytes    int64
	tmpDir      string
	label       string
	progress    func(frac float64)
}

type archiveDownloadError struct {
	err error
}

func (e *archiveDownloadError) Error() string { return e.err.Error() }
func (e *archiveDownloadError) Unwrap() error { return e.err }

func obtainVerifiedArchiveWithClient(ctx context.Context, p verifiedArchiveFetchParams) (string, bool, error) {
	hc, envOverride, url, expectedSHA := p.client, p.envOverride, p.url, p.expectedSHA
	maxBytes, tmpDir, label, progress := p.maxBytes, p.tmpDir, p.label, p.progress
	if envOverride != "" {
		if local := strings.TrimSpace(os.Getenv(envOverride)); local != "" {
			sum, err := workshopslot.FileSHA256(local)
			if err != nil {
				return "", false, fmt.Errorf("read %s (%s): %w", envOverride, local, err)
			}
			if expectedSHA != "" && !strings.EqualFold(sum, expectedSHA) {
				return "", false, fmt.Errorf("%s SHA-256 mismatch: got %s want %s", label, sum, expectedSHA)
			}
			return local, false, nil
		}
	}

	ctx, heard, stop := silence.Watch(ctx, archiveSilence)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", false, &archiveDownloadError{err: err}
	}
	if hc == nil {
		hc = &http.Client{}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", false, &archiveDownloadError{err: fmt.Errorf("download %s: %w", label, err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, &archiveDownloadError{err: fmt.Errorf("download %s: HTTP %d", label, resp.StatusCode)}
	}

	outPath := filepath.Join(tmpDir, label+".archive")
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return "", false, err
	}
	defer f.Close()

	body := silence.Reader(resp.Body, heard)
	if maxBytes > 0 {
		body = io.LimitReader(body, maxBytes+1)
	}
	h := sha256.New()
	pr := &progressReader{r: body, total: resp.ContentLength, cb: progress}
	written, err := io.Copy(io.MultiWriter(f, h), pr)
	if err != nil {
		_ = os.Remove(outPath)
		return "", false, fmt.Errorf("stream %s: %w", label, err)
	}
	if maxBytes > 0 && written > maxBytes {
		_ = os.Remove(outPath)
		return "", false, fmt.Errorf("%s exceeds %d-byte size limit", label, maxBytes)
	}
	if progress != nil {
		progress(1)
	}
	actualSHA := hex.EncodeToString(h.Sum(nil))
	if expectedSHA != "" && !strings.EqualFold(actualSHA, expectedSHA) {
		_ = os.Remove(outPath)
		return "", false, fmt.Errorf("%s SHA-256 mismatch: got %s want %s", label, actualSHA, expectedSHA)
	}
	return outPath, true, nil
}

func extractTarStreamSafe(tr *tar.Reader, destDir, stripTopDir string) error {
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return err
	}
	cleanDest := filepath.Clean(destDir)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./")
		if stripTopDir != "" {
			if rel == stripTopDir || rel == stripTopDir+"/" {
				continue
			}
			rel = strings.TrimPrefix(rel, stripTopDir+"/")
		}
		if rel == "" || rel == "." {
			continue
		}
		cleanRel, err := cleanArchiveRelPath(rel)
		if err != nil {
			return err
		}
		dst := filepath.Join(cleanDest, filepath.FromSlash(cleanRel))
		if !strings.HasPrefix(dst, cleanDest+string(filepath.Separator)) && dst != cleanDest {
			return fmt.Errorf("archive escape path %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(hdr.Linkname) {
				return fmt.Errorf("absolute symlink in archive rejected: %s -> %s", cleanRel, hdr.Linkname)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(dst), filepath.FromSlash(hdr.Linkname)))
			if !strings.HasPrefix(resolved, cleanDest+string(filepath.Separator)) && resolved != cleanDest {
				return fmt.Errorf("escaping symlink in archive rejected: %s -> %s", cleanRel, hdr.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
				return err
			}
			_ = os.Remove(dst)
			if err := os.Symlink(hdr.Linkname, dst); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode & 0777)
			if mode == 0 {
				mode = 0644
			}
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
	}
}

func extractTarGz(archivePath, destDir, stripTopDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gr.Close()
	return extractTarStreamSafe(tar.NewReader(gr), destDir, stripTopDir)
}

func extractTarXz(archivePath, destDir, stripTopDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	xr, err := xz.NewReader(f)
	if err != nil {
		return err
	}
	return extractTarStreamSafe(tar.NewReader(xr), destDir, stripTopDir)
}

// EnsureToolchain installs or verifies the CLT-free portable Go + Zig + clean-room sysroot toolchain.
func EnsureToolchain(ctx context.Context, stateDir string, progress func(stage string, fraction float64)) (ResolvedToolchain, error) {
	report := func(stage string, frac float64) {
		if progress != nil {
			progress(stage, frac)
		}
	}
	if cur := ResolveToolchain(stateDir); cur.Ready {
		report("ready", 1.0)
		return cur, nil
	}

	dir := workshopslot.ToolchainDir(stateDir)
	if err := workshopslot.EnsurePrivateDir(dir); err != nil {
		return ResolvedToolchain{}, err
	}
	tmpDir, err := os.MkdirTemp(dir, ".setup-*")
	if err != nil {
		return ResolvedToolchain{}, err
	}
	defer os.RemoveAll(tmpDir)

	goDst := filepath.Join(dir, "go")
	if _, err := os.Stat(filepath.Join(goDst, "bin", "go")); err != nil {
		report("downloading_go", 0.05)
		arc, removeArc, err := obtainVerifiedArchive(ctx, "KONG_CREATION_GO_ARCHIVE", DefaultGoURL, DefaultGoSHA256, tmpDir, "go", func(f float64) {
			report("downloading_go", 0.05+0.40*f)
		})
		if err != nil {
			return ResolvedToolchain{}, err
		}
		if removeArc {
			defer os.Remove(arc)
		}
		report("extracting_go", 0.48)
		goStage := filepath.Join(tmpDir, "go-stage")
		if err := extractTarGz(arc, goStage, "go"); err != nil {
			return ResolvedToolchain{}, fmt.Errorf("extract Go SDK: %w", err)
		}
		_ = os.RemoveAll(goDst)
		if err := os.Rename(goStage, goDst); err != nil {
			return ResolvedToolchain{}, err
		}
	}

	zigExe := filepath.Join(dir, "zig", "zig-aarch64-macos-0.14.1", "zig")
	if _, err := os.Stat(zigExe); err != nil {
		report("downloading_zig", 0.55)
		arc, removeArc, err := obtainVerifiedArchive(ctx, "KONG_CREATION_ZIG_ARCHIVE", DefaultZigURL, DefaultZigSHA256, tmpDir, "zig", func(f float64) {
			report("downloading_zig", 0.55+0.30*f)
		})
		if err != nil {
			return ResolvedToolchain{}, err
		}
		if removeArc {
			defer os.Remove(arc)
		}
		report("extracting_zig", 0.88)
		zigRoot := filepath.Join(dir, "zig")
		zigStage := filepath.Join(tmpDir, "zig-stage")
		if err := extractTarXz(arc, zigStage, ""); err != nil {
			return ResolvedToolchain{}, fmt.Errorf("extract Zig: %w", err)
		}
		_ = os.RemoveAll(zigRoot)
		if err := os.Rename(zigStage, zigRoot); err != nil {
			return ResolvedToolchain{}, err
		}
	}

	report("writing_sysroot", 0.96)
	if _, err := WriteSysrootAndCCWrap(dir); err != nil {
		return ResolvedToolchain{}, err
	}

	tc := ResolveToolchain(stateDir)
	if !tc.Ready {
		return ResolvedToolchain{}, errors.New("toolchain installation incomplete after extraction")
	}
	_ = workshopslot.WriteJSONAtomic(filepath.Join(dir, "ready.json"), tc)
	report("ready", 1.0)
	return tc, nil
}

// SourceBootstrapOptions configures on-demand source archive retrieval and baseline setup.
type SourceBootstrapOptions struct {
	StateDir           string
	BundleID           string
	BundleVersion      string
	ExpectedSrcSHA     string
	ExpectedArchiveSHA string
	ArchivePath        string
	SourceURL          string
	Force              bool
	HTTPClient         *http.Client
	OnProgress         func(stage string, fraction float64, detail string)
}

func localSourceCacheDirs(bundleID string) []string {
	if override := strings.TrimSpace(os.Getenv("KONG_CREATION_CACHE_DIR")); override != "" {
		return []string{override}
	}
	if os.Getenv("KONG_CREATION_DISABLE_LOCAL_CACHE") == "1" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	id := strings.TrimSpace(bundleID)
	if id == "" {
		id = "app.kong"
	}
	var dirs []string
	dirs = append(dirs, filepath.Join(home, "Library", "Caches", id, "creation"))
	if id != "app.kong" {
		dirs = append(dirs, filepath.Join(home, "Library", "Caches", "app.kong", "creation"))
	}
	return dirs
}

func findLocalCachedSourceArchive(bundleID, expectedArchiveSHA string) (string, bool) {
	want := strings.ToLower(strings.TrimSpace(expectedArchiveSHA))
	if want == "" {
		return "", false
	}
	filename := "src-" + want + ".tar.zst"
	for _, dir := range localSourceCacheDirs(bundleID) {
		cand := filepath.Join(dir, filename)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			if sum, sErr := workshopslot.FileSHA256(cand); sErr == nil && strings.EqualFold(sum, want) {
				return cand, true
			}
		}
	}
	return "", false
}

// EnsureSourceBaseline ensures the isolated creation repo/ matches the bundle's baseline
// by reading a local archive, downloading and verifying the remote release archive, or falling
// back to the local build cache for unpublished developer builds.
func EnsureSourceBaseline(ctx context.Context, opts SourceBootstrapOptions) (*kongproto.Baseline, *kongproto.MigrationReport, error) {
	report := func(stage string, frac float64, detail string) {
		if opts.OnProgress != nil {
			opts.OnProgress(stage, frac, detail)
		}
	}
	if strings.TrimSpace(opts.StateDir) == "" {
		return nil, nil, errors.New("state directory is required")
	}

	version := strings.TrimSpace(opts.BundleVersion)
	if version == "" {
		version = "0.0.0"
	}

	if !opts.Force {
		if _, err := os.Stat(filepath.Join(workshopslot.RepoDir(opts.StateDir), "go.mod")); err == nil {
			if base, bErr := workshopslot.LoadActiveBaseline(opts.StateDir); bErr == nil {
				verOK := opts.BundleVersion == "" || base.Version == opts.BundleVersion
				shaOK := opts.ExpectedSrcSHA == "" || strings.EqualFold(base.SrcSHA256, opts.ExpectedSrcSHA)
				if verOK && shaOK {
					report("ready", 1.0, "Source workspace ready")
					return base, nil, nil
				}
			}
		}
	}

	unpackLocal := func(arcPath string) (*kongproto.Baseline, *kongproto.MigrationReport, error) {
		if opts.ExpectedArchiveSHA != "" {
			sum, err := workshopslot.FileSHA256(arcPath)
			if err != nil {
				return nil, nil, fmt.Errorf("read source archive (%s): %w", arcPath, err)
			}
			if !strings.EqualFold(sum, opts.ExpectedArchiveSHA) {
				return nil, nil, fmt.Errorf("source archive SHA-256 mismatch: got %s want %s", sum, opts.ExpectedArchiveSHA)
			}
		}
		report("extracting_source", 0.90, "Unpacking source workspace...")
		base, mig, err := BootstrapBaselineFromArchive(opts.StateDir, version, opts.ExpectedSrcSHA, arcPath)
		if err != nil {
			return nil, nil, err
		}
		report("ready", 1.0, "Source workspace ready")
		return base, mig, nil
	}

	if envArc := strings.TrimSpace(os.Getenv("KONG_CREATION_ARCHIVE_PATH")); envArc != "" {
		return unpackLocal(envArc)
	}
	if localArc := strings.TrimSpace(opts.ArchivePath); localArc != "" {
		if _, err := os.Stat(localArc); err == nil {
			return unpackLocal(localArc)
		} else if strings.TrimSpace(opts.SourceURL) == "" && strings.TrimSpace(os.Getenv("KONG_CREATION_SOURCE_URL")) == "" {
			return nil, nil, fmt.Errorf("source archive missing at %s: %w", localArc, err)
		}
	}

	dlURL := strings.TrimSpace(os.Getenv("KONG_CREATION_SOURCE_URL"))
	if dlURL == "" {
		dlURL = strings.TrimSpace(opts.SourceURL)
	}

	if dlURL == "" {
		if cached, ok := findLocalCachedSourceArchive(opts.BundleID, opts.ExpectedArchiveSHA); ok {
			return unpackLocal(cached)
		}
		return nil, nil, errors.New("source archive URL is not configured")
	}

	dlRoot := filepath.Join(workshopslot.RootDir(opts.StateDir), "downloads")
	if err := workshopslot.EnsurePrivateDir(dlRoot); err != nil {
		return nil, nil, err
	}
	tmpDir, err := os.MkdirTemp(dlRoot, ".src-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmpDir)

	report("downloading_source", 0.05, "Downloading Kong source archive...")
	arcFile, _, dlErr := obtainVerifiedArchiveWithClient(ctx, verifiedArchiveFetchParams{
		client:      opts.HTTPClient,
		url:         dlURL,
		expectedSHA: opts.ExpectedArchiveSHA,
		maxBytes:    MaxSourceArchiveBytes,
		tmpDir:      tmpDir,
		label:       "src",
		progress: func(f float64) {
			report("downloading_source", 0.05+0.80*f, "Downloading Kong source archive...")
		},
	})
	if dlErr != nil {
		var transportErr *archiveDownloadError
		if errors.As(dlErr, &transportErr) && ctx.Err() == nil {
			if cached, ok := findLocalCachedSourceArchive(opts.BundleID, opts.ExpectedArchiveSHA); ok {
				return unpackLocal(cached)
			}
		}
		return nil, nil, dlErr
	}

	report("extracting_source", 0.90, "Unpacking source workspace...")
	base, mig, err := BootstrapBaselineFromArchive(opts.StateDir, version, opts.ExpectedSrcSHA, arcFile)
	if err != nil {
		return nil, nil, err
	}
	report("ready", 1.0, "Source workspace ready")
	return base, mig, nil
}
