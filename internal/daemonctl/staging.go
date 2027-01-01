//go:build !ios && !android

package daemonctl

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type HelperFile struct {
	path string
	data []byte
	mode os.FileMode
	link string
}

const (
	helperTagNamespace         = "kong-helper-runtime-v2\x00"
	ServerHelperAppResourceDir = "Resources/KongServer"
	ServerHelperAppName        = "Kong Server.app"
)

// helperRuntimeFiles selects native runtime dependencies, excluding application
// artwork, translations, caches, and unrelated UI assets.
func HelperRuntimeFiles(exePath string) ([]HelperFile, error) {
	if filepath.Base(exePath) == "kong" {
		return kongServerRuntimeFiles(exePath)
	}
	contents := filepath.Dir(filepath.Dir(exePath))
	canonicalContents, err := filepath.EvalSymlinks(contents)
	if err != nil {
		return nil, err
	}
	resources := filepath.Join(contents, "Resources")
	entries, err := os.ReadDir(resources)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read native resources: %w", err)
	}
	var files []HelperFile
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".dylib") || strings.HasSuffix(ent.Name(), ".bundle") {
			if err := collectHelperFiles(canonicalContents, filepath.Join(resources, ent.Name()), filepath.Join("Resources", ent.Name()), &files); err != nil {
				return nil, fmt.Errorf("read native resource: %w", err)
			}
		}
	}
	frameworks := filepath.Join(contents, "Frameworks")
	if _, err := os.Stat(frameworks); err == nil {
		if err := collectHelperFiles(canonicalContents, frameworks, "Frameworks", &files); err != nil {
			return nil, fmt.Errorf("read frameworks: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })
	return files, nil
}

func HelperAppIcon(exePaths ...string) (*HelperFile, error) {
	for _, exePath := range exePaths {
		icon, err := helperAppIconFromExecutable(exePath)
		if err != nil {
			return nil, err
		}
		if icon != nil {
			return icon, nil
		}
	}
	return nil, nil
}

func helperAppIconFromExecutable(exePath string) (*HelperFile, error) {
	resolvedExe, err := filepath.EvalSymlinks(exePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	contents := filepath.Dir(filepath.Dir(resolvedExe))
	candidates := []string{
		filepath.Join(contents, "Resources", "AppIcon.icns"),
		filepath.Join(contents, "lib", "AppIcon.icns"),
	}
	for _, candidate := range candidates {
		data, err := os.ReadFile(candidate)
		if err == nil {
			return &HelperFile{
				path: filepath.Join("Resources", "AppIcon.icns"),
				data: data,
				mode: 0644,
			}, nil
		}
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read app icon %s: %w", candidate, err)
		}
	}
	return nil, nil
}

// prebuiltServerHelperApp returns the release-built helper app only when
// exePath is the bundled Helpers/kong binary from the same app, a standalone
// Darwin bin/kong binary, or a relative symlink to Kong Server.app/Contents/MacOS/kong.
// Self-edited slot binaries must continue through the normal staging path.
func PrebuiltServerHelperApp(exePath string) string {
	resolved, err := filepath.EvalSymlinks(exePath)
	if err != nil {
		return ""
	}
	if filepath.Base(resolved) != "kong" {
		return ""
	}
	root := filepath.Dir(filepath.Dir(resolved))
	var candidates []string
	switch filepath.Base(filepath.Dir(resolved)) {
	case "Helpers":
		candidates = append(candidates, filepath.Join(root, filepath.FromSlash(ServerHelperAppResourceDir), ServerHelperAppName))
	case "bin":
		// Standalone install layout: <root>/bin/kong ships beside the signed
		// helper app from the Darwin release archive.
		candidates = append(candidates, filepath.Join(root, ServerHelperAppName))
	case "MacOS":
		// Deduplicated layout: Contents/Helpers/kong or bin/kong is a relative
		// symlink to Kong Server.app/Contents/MacOS/kong.
		if filepath.Base(root) == "Contents" {
			app := filepath.Dir(root)
			if filepath.Base(app) == ServerHelperAppName {
				candidates = append(candidates, app)
			}
		}
	}
	for _, app := range candidates {
		if info, err := os.Stat(app); err == nil && info.IsDir() {
			return app
		}
	}
	return ""
}

func helperBundleFiles(app string) ([]HelperFile, string, error) {
	contents := filepath.Join(app, "Contents")
	canonical, err := filepath.EvalSymlinks(contents)
	if err != nil {
		return nil, "", err
	}
	var files []HelperFile
	err = filepath.WalkDir(canonical, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == canonical || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(canonical, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		f := HelperFile{path: filepath.ToSlash(rel), mode: info.Mode()}
		if info.Mode()&os.ModeSymlink != 0 {
			f.link, err = os.Readlink(path)
			if err != nil {
				return err
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return err
			}
			inside, err := filepath.Rel(canonical, resolved)
			if err != nil || filepath.IsAbs(f.link) || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
				return fmt.Errorf("helper bundle symlink escapes bundle: %s", path)
			}
		} else if info.Mode().IsRegular() {
			f.data, err = os.ReadFile(path)
			if err != nil {
				return err
			}
		} else {
			return fmt.Errorf("unsupported helper bundle file: %s", path)
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })
	return files, helperFilesTag(files), nil
}

func helperFilesTag(files []HelperFile) string {
	h := sha256.New()
	_, _ = h.Write([]byte(helperTagNamespace))
	for _, f := range files {
		sum := sha256.Sum256(f.data)
		fmt.Fprintf(h, "%s\x00%d\x00%s\x00%x\n", f.path, f.mode, f.link, sum)
	}
	return hex.EncodeToString(h.Sum(nil))[:20]
}

func kongServerRuntimeFiles(exePath string) ([]HelperFile, error) {
	resolvedExe := exePath
	if real, err := filepath.EvalSymlinks(exePath); err == nil {
		resolvedExe = real
	}
	candidates := []string{filepath.Dir(filepath.Dir(resolvedExe)), filepath.Dir(filepath.Dir(exePath))}
	if hostExe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(hostExe); err == nil {
			hostExe = real
		}
		if filepath.Base(filepath.Dir(hostExe)) == "MacOS" && filepath.Base(filepath.Dir(filepath.Dir(hostExe))) == "Contents" {
			candidates = append(candidates, filepath.Dir(filepath.Dir(hostExe)))
		}
	}
	for _, contents := range candidates {
		for _, subDir := range []string{"Resources", "lib"} {
			libPath := filepath.Join(contents, subDir, "libghostty-vt.dylib")
			if _, err := os.Lstat(libPath); err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return nil, fmt.Errorf("stat native resource: %w", err)
			}
			canonicalContents, err := filepath.EvalSymlinks(contents)
			if err != nil {
				return nil, err
			}
			var files []HelperFile
			if err := collectHelperFiles(canonicalContents, libPath, filepath.Join("Resources", "libghostty-vt.dylib"), &files); err != nil {
				return nil, fmt.Errorf("read native resource: %w", err)
			}
			return files, nil
		}
	}
	return nil, nil
}

func collectHelperFiles(canonicalContents, root, relative string, files *[]HelperFile) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && d.Name() == "libKongCore.dylib" {
			return nil
		}
		rel, e := filepath.Rel(root, path)
		if e != nil {
			return e
		}
		dst := filepath.Join(relative, rel)
		info, e := d.Info()
		if e != nil {
			return e
		}
		f := HelperFile{path: dst, mode: info.Mode()}
		if info.Mode()&os.ModeSymlink != 0 {
			f.link, e = os.Readlink(path)
			if e != nil {
				return e
			}
			resolved, e := filepath.EvalSymlinks(path)
			if e != nil {
				return e
			}
			inside, e := filepath.Rel(canonicalContents, resolved)
			if e != nil || filepath.IsAbs(f.link) || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
				return fmt.Errorf("native dependency symlink escapes bundle: %s", path)
			}
		} else if info.Mode().IsRegular() {
			f.data, e = os.ReadFile(path)
			if e != nil {
				return e
			}
		} else if !info.IsDir() {
			return fmt.Errorf("unsupported native dependency file: %s", path)
		}
		*files = append(*files, f)
		return nil
	})
}

func stagedServerBinaryName() string {
	if runtime.GOOS == "windows" {
		return "kong.exe"
	}
	return "kong"
}

func nonDarwinRuntimeFiles(exePath string) ([]HelperFile, error) {
	realExe := exePath
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		realExe = resolved
	}
	exeDir := filepath.Dir(realExe)
	parentDir := filepath.Dir(exeDir)
	libName := "libghostty-vt.so"
	if runtime.GOOS == "windows" {
		libName = "ghostty-vt.dll"
	}
	var out []HelperFile
	for _, cand := range []string{
		filepath.Join(exeDir, "lib", libName),
		filepath.Join(exeDir, libName),
		filepath.Join(parentDir, "lib", libName),
	} {
		info, err := os.Stat(cand)
		if err != nil || info.IsDir() {
			continue
		}
		data, err := os.ReadFile(cand)
		if err != nil {
			return nil, fmt.Errorf("read native dependency %s: %w", cand, err)
		}
		out = append(out, HelperFile{path: filepath.Join("lib", libName), data: data, mode: 0644})
		break
	}
	if runtime.GOOS == "windows" {
		for _, dllName := range []string{"Irohp2p.dll", "Winhost.dll", "Kong Helper.exe"} {
			for _, cand := range []string{
				filepath.Join(exeDir, dllName),
				filepath.Join(exeDir, "lib", dllName),
				filepath.Join(parentDir, "lib", dllName),
			} {
				info, err := os.Stat(cand)
				if err != nil || info.IsDir() {
					continue
				}
				data, err := os.ReadFile(cand)
				if err != nil {
					return nil, fmt.Errorf("read native dependency %s: %w", cand, err)
				}
				out = append(out, HelperFile{path: filepath.Join("lib", dllName), data: data, mode: 0644})
				break
			}
		}
	}
	return out, nil
}

func helperInputs(exePath string) ([]HelperFile, string, error) {
	data, err := os.ReadFile(exePath)
	if err != nil {
		return nil, "", err
	}
	var files []HelperFile
	if runtime.GOOS == "darwin" {
		// Non-prebuilt executables (bare CLI builds or Creation server-domain
		// slots) are ad-hoc signed. Keep them under ServerDevBundleID so they
		// never overwrite or collide with the Developer ID app.kong.server TCC
		// and Local Network Privacy identity.
		files = []HelperFile{
			{path: filepath.Join("MacOS", "kong"), data: data, mode: 0755},
			{path: "Info.plist", data: []byte(helperAppInfoPlistFor(kongproto.ServerDevBundleID)), mode: 0644},
		}
		deps, err := HelperRuntimeFiles(exePath)
		if err != nil {
			return nil, "", err
		}
		files = append(files, deps...)
		hostExe, _ := os.Executable()
		icon, err := HelperAppIcon(exePath, hostExe)
		if err != nil {
			return nil, "", err
		}
		if icon != nil {
			files = append(files, *icon)
		}
	} else {
		files = []HelperFile{{path: stagedServerBinaryName(), data: data, mode: 0755}}
		deps, err := nonDarwinRuntimeFiles(exePath)
		if err != nil {
			return nil, "", err
		}
		files = append(files, deps...)
	}
	return files, helperFilesTag(files), nil
}

type helperManifest struct {
	Tag   string            `json:"tag"`
	Files map[string]string `json:"files"`
}

func writeHelperManifest(version, tag string, files []HelperFile) error {
	m := helperManifest{Tag: tag, Files: make(map[string]string)}
	for _, f := range files {
		if f.mode.IsDir() || f.link != "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(version, ServerHelperAppName, "Contents", f.path))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		m.Files[f.path] = hex.EncodeToString(sum[:])
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(version, "runtime-manifest.json"), data, 0600)
}
func helperMatches(contents, tag string, files []HelperFile) error {
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(contents)), "runtime-manifest.json"))
	if err != nil {
		return err
	}
	var m helperManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	if m.Tag != tag {
		return fmt.Errorf("runtime manifest version mismatch")
	}

	for _, f := range files {
		path := filepath.Join(contents, f.path)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if f.mode.IsDir() {
			if !info.IsDir() {
				return fmt.Errorf("expected dependency directory: %s", path)
			}
			continue
		}
		if f.link != "" {
			target, err := os.Readlink(path)
			if err != nil || target != f.link {
				return fmt.Errorf("dependency symlink mismatch: %s", path)
			}
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != m.Files[f.path] {
			return fmt.Errorf("dependency content mismatch: %s", path)
		}
	}
	return nil
}

// stageServerHelperBundle publishes an immutable helper version only after all
// native dependencies have been copied and signed successfully.
func StageServerHelperBundle(cfg Config, exePath string) (string, error) {
	if strings.HasSuffix(exePath, ".test") || strings.HasSuffix(exePath, ".test.exe") {
		return exePath, nil
	}
	if runtime.GOOS == "darwin" {
		if app := PrebuiltServerHelperApp(exePath); app != "" {
			return stagePrebuiltServerHelperBundle(cfg, app)
		}
	}
	files, tag, err := helperInputs(exePath)
	if err != nil {
		return "", err
	}
	versions := cfg.HelperVersionsDir()
	if err := os.MkdirAll(versions, 0700); err != nil {
		return "", err
	}
	if runtime.GOOS != "darwin" {
		versionDir := filepath.Join(versions, tag)
		for _, f := range files {
			dst := filepath.Join(versionDir, f.path)
			if existing, readErr := os.ReadFile(dst); readErr == nil && len(existing) == len(f.data) {
				if sha256.Sum256(existing) == sha256.Sum256(f.data) {
					// On Windows, renaming over a running .exe or loaded .dll fails with Access Denied.
					// Since versionDir is content-addressed by tag, identical bytes need no rewrite.
					continue
				}
			}
			if err := pathfmt.WriteFileAtomic(dst, f.data, f.mode.Perm()); err != nil {
				return "", err
			}
		}
		return filepath.Join(versionDir, stagedServerBinaryName()), nil
	}
	version := filepath.Join(versions, tag)
	app := filepath.Join(version, "Kong Server.app")
	contents := filepath.Join(app, "Contents")
	if _, err := os.Stat(version); err == nil {
		if err := helperMatches(contents, tag, files); err != nil {
			return "", fmt.Errorf("existing staged helper is incomplete: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return "", err
	} else {
		temp, err := os.MkdirTemp(versions, ".staging-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(temp)
		stageApp := filepath.Join(temp, "Kong Server.app")
		stageContents := filepath.Join(stageApp, "Contents")
		for _, f := range files {
			path := filepath.Join(stageContents, f.path)
			if f.mode.IsDir() {
				err = os.MkdirAll(path, f.mode.Perm())
			} else if f.link != "" {
				if err = os.MkdirAll(filepath.Dir(path), 0755); err == nil {
					err = os.Symlink(f.link, path)
				}
			} else {
				err = pathfmt.WriteFileAtomic(path, f.data, f.mode.Perm())
			}
			if err != nil {
				return "", fmt.Errorf("copy helper dependency %s: %w", f.path, err)
			}
		}
		// Signing is part of staging, rather than an optional best-effort action.
		// Pin the ad-hoc code identifier to ServerDevBundleID to stay isolated
		// from the production Developer ID app.kong.server identity.
		if out, err := exec.Command("/usr/bin/codesign", "--force", "--deep", "--identifier", kongproto.ServerDevBundleID, "--sign", "-", stageApp).CombinedOutput(); err != nil {
			return "", fmt.Errorf("sign helper bundle: %w: %s", err, strings.TrimSpace(string(out)))
		}
		// Record post-signing hashes outside the app because signing rewrites
		// Mach-O signature bytes and app resources must remain immutable afterward.
		if err := writeHelperManifest(temp, tag, files); err != nil {
			return "", err
		}
		if err := os.Rename(temp, version); err != nil {
			return "", fmt.Errorf("publish helper version: %w", err)
		}
	}
	if err := PublishCurrentHelper(versions, tag); err != nil {
		return "", err
	}
	return filepath.Join(contents, "MacOS", "kong"), nil
}

// stagePrebuiltServerHelperBundle copies a release-signed helper app without
// touching its code signature. Re-signing here would invalidate the stable
// Developer ID identity that TCC uses across server updates.
func stagePrebuiltServerHelperBundle(cfg Config, prebuiltApp string) (string, error) {
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", prebuiltApp).CombinedOutput(); err != nil {
		return "", fmt.Errorf("verify prebuilt helper bundle: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if err := validateHelperAppInfo(prebuiltApp); err != nil {
		return "", fmt.Errorf("prebuilt helper has an invalid Info.plist: %w", err)
	}
	// A bundle that claims the product identifier must also carry the full
	// production identity: Developer ID team, hardened runtime and timestamp.
	if ident, err := describeRemoteHostHelper(prebuiltApp); err != nil {
		return "", err
	} else if !remoteHostHelperIsAdHoc(ident) {
		// Release and daily builds carry a Developer ID; those must also show
		// the hardened runtime, timestamp and designated requirement. Ad-hoc
		// development fixtures are accepted as-is.
		if err := checkRemoteHostHelperIdentity(ident, RemoteHostHelperRequirements{
			BundleID: kongproto.ServerBundleID,
			TeamID:   ExpectedKongTeamID(),
		}); err != nil {
			return "", fmt.Errorf("prebuilt helper is not a trusted production build: %w", err)
		}
		if err := validateReleaseHelperEntitlements(prebuiltApp, ExpectedKongTeamID()); err != nil {
			return "", fmt.Errorf("prebuilt helper entitlements are inconsistent with its owning app: %w", err)
		}
	}
	files, tag, err := helperBundleFiles(prebuiltApp)
	if err != nil {
		return "", err
	}
	versions := cfg.HelperVersionsDir()
	if err := os.MkdirAll(versions, 0700); err != nil {
		return "", err
	}
	version := filepath.Join(versions, tag)
	app := filepath.Join(version, ServerHelperAppName)
	contents := filepath.Join(app, "Contents")
	if _, err := os.Stat(version); err == nil {
		if err := helperMatches(contents, tag, files); err != nil {
			return "", fmt.Errorf("existing staged helper is incomplete: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return "", err
	} else {
		temp, err := os.MkdirTemp(versions, ".staging-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(temp)
		stageApp := filepath.Join(temp, ServerHelperAppName)
		if out, err := exec.Command("/usr/bin/ditto", prebuiltApp, stageApp).CombinedOutput(); err != nil {
			return "", fmt.Errorf("copy prebuilt helper bundle: %w: %s", err, strings.TrimSpace(string(out)))
		}
		if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", stageApp).CombinedOutput(); err != nil {
			return "", fmt.Errorf("verify copied prebuilt helper bundle: %w: %s", err, strings.TrimSpace(string(out)))
		}
		if err := writeHelperManifest(temp, tag, files); err != nil {
			return "", err
		}
		if err := os.Rename(temp, version); err != nil {
			return "", fmt.Errorf("publish helper version: %w", err)
		}
	}
	if err := PublishCurrentHelper(versions, tag); err != nil {
		return "", err
	}
	return filepath.Join(contents, "MacOS", "kong"), nil
}

func PublishCurrentHelper(versions, tag string) error {
	current := filepath.Join(versions, "Current")
	tmp, err := os.CreateTemp(versions, ".current-")
	if err != nil {
		return err
	}
	link := tmp.Name()
	if err := tmp.Close(); err != nil {
		return err
	}
	defer os.Remove(link)
	if err := os.Remove(link); err != nil {
		return err
	}
	if err := os.Symlink(filepath.Join(tag, ServerHelperAppName), link); err != nil {
		return err
	}
	if err := os.Rename(link, current); err != nil {
		return fmt.Errorf("publish current helper: %w", err)
	}
	return nil
}
