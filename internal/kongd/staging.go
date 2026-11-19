//go:build !ios && !android

package kongd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type helperFile struct {
	path string
	data []byte
	mode os.FileMode
	link string
}

// helperRuntimeFiles selects native runtime dependencies, excluding application
// artwork, translations, caches, and unrelated UI assets.
func helperRuntimeFiles(exePath string) ([]helperFile, error) {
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
	var files []helperFile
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

func kongServerRuntimeFiles(exePath string) ([]helperFile, error) {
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
			var files []helperFile
			if err := collectHelperFiles(canonicalContents, libPath, filepath.Join("Resources", "libghostty-vt.dylib"), &files); err != nil {
				return nil, fmt.Errorf("read native resource: %w", err)
			}
			return files, nil
		}
	}
	return nil, nil
}

func collectHelperFiles(canonicalContents, root, relative string, files *[]helperFile) error {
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
		f := helperFile{path: dst, mode: info.Mode()}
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

func nonDarwinRuntimeFiles(exePath string) ([]helperFile, error) {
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
		return []helperFile{{path: filepath.Join("lib", libName), data: data, mode: 0644}}, nil
	}
	return nil, nil
}

func helperInputs(exePath string) ([]helperFile, string, error) {
	data, err := os.ReadFile(exePath)
	if err != nil {
		return nil, "", err
	}
	var files []helperFile
	if runtime.GOOS == "darwin" {
		files = []helperFile{
			{path: filepath.Join("MacOS", "kong"), data: data, mode: 0755},
			{path: "Info.plist", data: []byte(helperAppInfoPlist), mode: 0644},
		}
		deps, err := helperRuntimeFiles(exePath)
		if err != nil {
			return nil, "", err
		}
		files = append(files, deps...)
	} else {
		files = []helperFile{{path: "kong", data: data, mode: 0755}}
		deps, err := nonDarwinRuntimeFiles(exePath)
		if err != nil {
			return nil, "", err
		}
		files = append(files, deps...)
	}
	h := sha256.New()
	_, _ = h.Write([]byte("kong-helper-runtime-v2\x00"))
	for _, f := range files {
		sum := sha256.Sum256(f.data)
		fmt.Fprintf(h, "%s\x00%d\x00%s\x00%x\n", f.path, f.mode, f.link, sum)
	}
	return files, hex.EncodeToString(h.Sum(nil))[:20], nil
}

type helperManifest struct {
	Tag   string            `json:"tag"`
	Files map[string]string `json:"files"`
}

func writeHelperManifest(version, tag string, files []helperFile) error {
	m := helperManifest{Tag: tag, Files: make(map[string]string)}
	for _, f := range files {
		if f.mode.IsDir() || f.link != "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(version, "Kong Server.app", "Contents", f.path))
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
func helperMatches(contents, tag string, files []helperFile) error {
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
func stageServerHelperBundle(cfg Config, exePath string) (string, error) {
	if strings.HasSuffix(exePath, ".test") {
		return exePath, nil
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
			if err := writeFileAtomic(filepath.Join(versionDir, f.path), f.data, f.mode.Perm()); err != nil {
				return "", err
			}
		}
		return filepath.Join(versionDir, "kong"), nil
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
				err = writeFileAtomic(path, f.data, f.mode.Perm())
			}
			if err != nil {
				return "", fmt.Errorf("copy helper dependency %s: %w", f.path, err)
			}
		}
		// Signing is part of staging, rather than an optional best-effort action.
		if out, err := exec.Command("/usr/bin/codesign", "--force", "--deep", "--sign", "-", stageApp).CombinedOutput(); err != nil {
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
	current := filepath.Join(versions, "Current")
	tmp, err := os.CreateTemp(versions, ".current-")
	if err != nil {
		return "", err
	}
	link := tmp.Name()
	if err := tmp.Close(); err != nil {
		return "", err
	}
	defer os.Remove(link)
	if err := os.Remove(link); err != nil {
		return "", err
	}
	if err := os.Symlink(filepath.Join(tag, "Kong Server.app"), link); err != nil {
		return "", err
	}
	if err := os.Rename(link, current); err != nil {
		return "", fmt.Errorf("publish current helper: %w", err)
	}
	return filepath.Join(contents, "MacOS", "kong"), nil
}
