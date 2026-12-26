//go:build !ios && !android

package botbrowser

import (
	"archive/zip"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/binmgr"
)

// releasesURL lists Google's builds of Chrome for automation, one per system.
const releasesURL = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json"

const (
	maxArchiveBytes = 600 << 20
	updateEvery     = 24 * time.Hour
)

// Installer keeps the browser in Dir, one folder per version.
type Installer struct {
	Dir    string
	Client *http.Client
	// Releases is where builds are listed, releasesURL when empty.
	Releases string

	mu      sync.Mutex
	checked time.Time
}

// listTimeout ends asking for the list of versions, which is small.
const listTimeout = 30 * time.Second

// platformBuild names this system's build and the browser inside it.
func platformBuild() (name, exe string) {
	const mac = "Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing"
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "mac-arm64", mac
	case "darwin/amd64":
		return "mac-x64", mac
	case "linux/amd64":
		return "linux64", "chrome"
	case "linux/arm64":
		return "linux-arm64", "chrome"
	case "windows/amd64", "windows/arm64":
		return "win64", "chrome.exe"
	}
	return "", ""
}

func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(as), len(bs)) {
		num := func(list []string) int {
			if i >= len(list) {
				return 0
			}
			n, _ := strconv.Atoi(list[i])
			return n
		}
		if c := cmp.Compare(num(as), num(bs)); c != 0 {
			return c
		}
	}
	return 0
}

// Installed returns the newest installed browser, "" when there is none.
func (in *Installer) Installed() (version, exe string) {
	name, inside := platformBuild()
	entries, _ := os.ReadDir(in.Dir)
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(in.Dir, e.Name(), "chrome-"+name, filepath.FromSlash(inside))
		if _, err := os.Stat(path); err == nil && (version == "" || compareVersions(e.Name(), version) > 0) {
			version, exe = e.Name(), path
		}
	}
	return version, exe
}

// Ensure returns the browser, installing it first when there is none.
// progress hears how much of the download is here.
func (in *Installer) Ensure(ctx context.Context, progress func(done, total int64)) (version, exe string, err error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if version, exe = in.Installed(); exe != "" {
		return version, exe, nil
	}
	if err := in.update(ctx, progress); err != nil {
		return "", "", err
	}
	if version, exe = in.Installed(); exe == "" {
		return "", "", errors.New("the browser's archive holds no browser for this computer")
	}
	return version, exe, nil
}

// Update installs the newest version once a day, so a browser that is signed
// in to the user's accounts does not stay behind with known holes. The next
// start of the browser uses it.
func (in *Installer) Update(ctx context.Context) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	if time.Since(in.checked) < updateEvery {
		return nil
	}
	if err := in.update(ctx, nil); err != nil {
		return err
	}
	in.checked = time.Now()
	return nil
}

func (in *Installer) newest(ctx context.Context) (version, url string, err error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	name, _ := platformBuild()
	if name == "" {
		return "", "", errors.New("there is no such browser for this computer")
	}
	from := in.Releases
	if from == "" {
		from = releasesURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := in.Client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("the list of browser versions answered with %s", resp.Status)
	}
	var list struct {
		Channels map[string]struct {
			Version   string `json:"version"`
			Downloads struct {
				Chrome []struct{ Platform, URL string } `json:"chrome"`
			} `json:"downloads"`
		} `json:"channels"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		return "", "", err
	}
	stable := list.Channels["Stable"]
	for _, d := range stable.Downloads.Chrome {
		if d.Platform == name && stable.Version != "" && !strings.ContainsAny(stable.Version, `/\`) {
			return stable.Version, d.URL, nil
		}
	}
	return "", "", errors.New("there is no such browser for this computer")
}

func (in *Installer) update(ctx context.Context, progress func(done, total int64)) error {
	version, url, err := in.newest(ctx)
	if err != nil {
		return err
	}
	have, _ := in.Installed()
	if have != "" && compareVersions(have, version) >= 0 {
		return nil
	}
	if err := os.MkdirAll(in.Dir, 0o755); err != nil {
		return err
	}
	staged, err := os.MkdirTemp(in.Dir, ".new-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	archive := filepath.Join(staged, "browser.zip")
	if err := binmgr.DownloadAndVerify(ctx, binmgr.DownloadSpec{
		Label: "Bot browser", URL: url, DestPath: archive, HTTPClient: in.Client, MaxBytes: maxArchiveBytes, OnProgress: progress,
	}); err != nil {
		return err
	}
	out := filepath.Join(staged, "out")
	if err := unzip(archive, out); err != nil {
		return err
	}
	if err := binmgr.AtomicReplaceDir(in.Dir, out, filepath.Join(in.Dir, version)); err != nil {
		return err
	}
	// A running browser may still be the one before, so that one stays.
	in.prune(version, have)
	return nil
}

func (in *Installer) prune(keep ...string) {
	entries, _ := os.ReadDir(in.Dir)
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !slices.Contains(keep, e.Name()) {
			_ = os.RemoveAll(filepath.Join(in.Dir, e.Name()))
		}
	}
}

// unzip unpacks an archive whose folders and links stay inside dir. The
// archive's checksums are checked on the way.
func unzip(archive, dir string) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	root, err := os.OpenRoot(mkdir(dir))
	if err != nil {
		return err
	}
	defer root.Close()
	for _, f := range zr.File {
		if err := unzipOne(root, f); err != nil {
			return fmt.Errorf("unpack %s: %w", f.Name, err)
		}
	}
	return nil
}

func mkdir(dir string) string {
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func unzipOne(root *os.Root, f *zip.File) error {
	name := filepath.FromSlash(strings.TrimSuffix(f.Name, "/"))
	if f.FileInfo().IsDir() {
		return root.MkdirAll(name, 0o755)
	}
	if dir := filepath.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	if f.Mode()&os.ModeSymlink != 0 {
		target, err := io.ReadAll(io.LimitReader(src, 4096))
		if err != nil {
			return err
		}
		if filepath.IsAbs(string(target)) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), string(target))) {
			return errors.New("a link leads out of the archive")
		}
		return root.Symlink(string(target), name)
	}
	dst, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, f.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}
