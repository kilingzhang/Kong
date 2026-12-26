//go:build !ios && !android

package devicesvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/childproc"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
)

const (
	DeviceHubPackage   = "expo-device-hub"
	DeviceHubVersion   = "0.26.1"
	AgentDevicePackage = "agent-device"
	AgentDeviceVersion = "0.21.41"

	toolInstallTimeout = 10 * time.Minute
)

type ToolPaths struct {
	InstallDir   string
	EntryPath    string
	SentinelPath string
}

type toolSpec struct {
	name    string
	version string
	entry   []string
}

var (
	hubSpec = toolSpec{
		name:    DeviceHubPackage,
		version: DeviceHubVersion,
		entry:   []string{"dist", "server", "cli.mjs"},
	}
	agentDeviceSpec = toolSpec{
		name:    AgentDevicePackage,
		version: AgentDeviceVersion,
		entry:   []string{"bin", "agent-device.mjs"},
	}
	semverRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$`)
)

type Toolchain struct {
	baseDir string
	mu      sync.Mutex
}

func NewToolchain(baseDir string) *Toolchain {
	return &Toolchain{baseDir: baseDir}
}

func (tc *Toolchain) toolPaths(spec toolSpec) ToolPaths {
	installDir := filepath.Join(tc.baseDir, "device", "tools", spec.name, spec.version)
	entryParts := append([]string{installDir, "node_modules", spec.name}, spec.entry...)
	return ToolPaths{
		InstallDir:   installDir,
		EntryPath:    filepath.Join(entryParts...),
		SentinelPath: filepath.Join(installDir, ".install-complete"),
	}
}

func isToolSpecInstalled(paths ToolPaths, version string) bool {
	if _, err := os.Stat(paths.EntryPath); err != nil {
		return false
	}
	raw, err := os.ReadFile(paths.SentinelPath)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(raw)) == version
}

func (tc *Toolchain) IsDeviceHubInstalled() bool {
	return isToolSpecInstalled(tc.toolPaths(hubSpec), hubSpec.version)
}

func (tc *Toolchain) IsAgentDeviceInstalled() bool {
	return isToolSpecInstalled(tc.toolPaths(agentDeviceSpec), agentDeviceSpec.version)
}

func (tc *Toolchain) InstalledAgentDeviceEntry(versions []string) string {
	for _, v := range versions {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		spec := agentDeviceSpec
		spec.version = v
		p := tc.toolPaths(spec)
		if isToolSpecInstalled(p, v) {
			return p.EntryPath
		}
	}
	return ""
}

func (tc *Toolchain) InspectVersions(runningHub, runningAgent string) *kongproto.ToolVersions {
	inspect := func(spec toolSpec, running string) kongproto.ToolVersion {
		dir := filepath.Join(tc.baseDir, "device", "tools", spec.name)
		entries, err := os.ReadDir(dir)
		var installed []string
		if err == nil {
			for _, ent := range entries {
				name := ent.Name()
				if !semverRE.MatchString(name) {
					continue
				}
				s := spec
				s.version = name
				if isToolSpecInstalled(tc.toolPaths(s), name) {
					installed = append(installed, name)
				}
			}
		}
		sort.Strings(installed)
		if installed == nil {
			installed = []string{}
		}
		return kongproto.ToolVersion{
			RequiredVersion:   spec.version,
			InstalledVersions: installed,
			RunningVersion:    running,
		}
	}
	return &kongproto.ToolVersions{
		Hub:   inspect(hubSpec, runningHub),
		Agent: inspect(agentDeviceSpec, runningAgent),
	}
}

func (tc *Toolchain) EnsureDeviceHub(ctx context.Context, env []string) (ToolPaths, error) {
	return tc.ensureTool(ctx, hubSpec, env)
}

func (tc *Toolchain) EnsureAgentDevice(ctx context.Context, env []string) (ToolPaths, error) {
	return tc.ensureTool(ctx, agentDeviceSpec, env)
}

func (tc *Toolchain) ensureTool(ctx context.Context, spec toolSpec, env []string) (ToolPaths, error) {
	tc.mu.Lock()
	defer tc.mu.Unlock()

	paths := tc.toolPaths(spec)
	if isToolSpecInstalled(paths, spec.version) {
		return paths, nil
	}

	parentDir := filepath.Dir(paths.InstallDir)
	_ = os.RemoveAll(paths.InstallDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return ToolPaths{}, fmt.Errorf("installing %s failed while preparing install directory: %w", spec.name, err)
	}
	stagingDir, err := os.MkdirTemp(parentDir, ".staging-")
	if err != nil {
		return ToolPaths{}, fmt.Errorf("installing %s failed while creating staging directory: %w", spec.name, err)
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	installArgs := []string{
		"install",
		"--prefix", stagingDir,
		"--no-fund",
		"--no-audit",
		fmt.Sprintf("%s@%s", spec.name, spec.version),
	}

	runCtx, cancel := context.WithTimeout(ctx, toolInstallTimeout)
	defer cancel()

	npmPath := resolveCommandInEnv("npm", env)
	var cmd *childproc.Cmd
	if npmPath != "" {
		cmd = childproc.Command(runCtx, npmPath, installArgs...)
	} else if pnpmPath := resolveCommandInEnv("pnpm", env); pnpmPath != "" {
		args := append([]string{"--package=npm@11", "dlx", "npm"}, installArgs...)
		cmd = childproc.Command(runCtx, pnpmPath, args...)
	} else {
		return ToolPaths{}, errors.New("Device support needs npm, which is not on Kong server's PATH. Install npm (it comes with Node.js from nodejs.org), restart Kong Server, then retry.")
	}
	cmd.Env = withNodeExtraCACerts(env)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		if msg != "" {
			return ToolPaths{}, fmt.Errorf("installing %s failed while running npm install: %w (%s)", spec.name, err, msg)
		}
		return ToolPaths{}, fmt.Errorf("installing %s failed while running npm install: %w", spec.name, err)
	}

	stagedEntryParts := append([]string{stagingDir, "node_modules", spec.name}, spec.entry...)
	stagedEntry := filepath.Join(stagedEntryParts...)
	if _, err := os.Stat(stagedEntry); err != nil {
		return ToolPaths{}, fmt.Errorf("installing %s failed while verifying entry point %s", spec.name, stagedEntry)
	}
	if err := os.WriteFile(filepath.Join(stagingDir, ".install-complete"), []byte(spec.version+"\n"), 0o644); err != nil {
		return ToolPaths{}, fmt.Errorf("installing %s failed while writing install sentinel: %w", spec.name, err)
	}
	if err := os.Rename(stagingDir, paths.InstallDir); err != nil {
		if !isToolSpecInstalled(paths, spec.version) {
			return ToolPaths{}, fmt.Errorf("installing %s failed while publishing install: %w", spec.name, err)
		}
	}
	tc.pruneOldVersionsLocked(spec)
	return paths, nil
}

var listRunningProcessCommands = defaultListRunningProcessCommands

func defaultListRunningProcessCommands() (string, bool) {
	if runtime.GOOS == "windows" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := childproc.Command(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			"[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); Get-CimInstance Win32_Process | Select-Object -ExpandProperty CommandLine")
		out, err := cmd.Output()
		if err != nil {
			return "", false
		}
		s := string(out)
		return s, strings.TrimSpace(s) != ""
	}
	rows, err := resourcediag.SnapshotProcessTable(true)
	if err != nil || len(rows) == 0 {
		return "", false
	}
	lines := make([]string, 0, len(rows))
	for _, r := range rows {
		line := strings.TrimSpace(r.Command)
		if line == "" {
			line = strings.TrimSpace(r.Comm)
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	joined := strings.Join(lines, "\n")
	return joined, joined != ""
}

func compareSemverDesc(a, b string) int {
	pa := strings.Split(strings.SplitN(a, "-", 2)[0], ".")
	pb := strings.Split(strings.SplitN(b, "-", 2)[0], ".")
	for i := 0; i < 3; i++ {
		var ai, bi int
		if i < len(pa) {
			ai, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			bi, _ = strconv.Atoi(pb[i])
		}
		if ai != bi {
			if ai > bi {
				return -1
			}
			return 1
		}
	}
	if a > b {
		return -1
	}
	if a < b {
		return 1
	}
	return 0
}

func (tc *Toolchain) pruneOldVersionsLocked(spec toolSpec) {
	dir := filepath.Join(tc.baseDir, "device", "tools", spec.name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type installedVer struct {
		version  string
		dir      string
		modified time.Time
	}
	var completed []installedVer
	hasRequired := false
	for _, ent := range entries {
		name := ent.Name()
		if !semverRE.MatchString(name) {
			continue
		}
		s := spec
		s.version = name
		paths := tc.toolPaths(s)
		if !isToolSpecInstalled(paths, name) {
			continue
		}
		info, err := os.Stat(paths.SentinelPath)
		if err != nil {
			continue
		}
		if name == spec.version {
			hasRequired = true
		}
		completed = append(completed, installedVer{
			version:  name,
			dir:      paths.InstallDir,
			modified: info.ModTime(),
		})
	}
	// Never prune until the required install has completed.
	if !hasRequired {
		return
	}
	// Retain the most recent previous successful install alongside the required version.
	others := make([]installedVer, 0, len(completed))
	for _, item := range completed {
		if item.version != spec.version {
			others = append(others, item)
		}
	}
	if len(others) <= 1 {
		return
	}
	sort.Slice(others, func(i, j int) bool {
		if !others[i].modified.Equal(others[j].modified) {
			return others[i].modified.After(others[j].modified)
		}
		return compareSemverDesc(others[i].version, others[j].version) < 0
	})
	keepPrevious := others[0].version

	// Keep any version directory still referenced by a running helper process.
	runningCmds, ok := listRunningProcessCommands()
	if !ok {
		return
	}
	sep := string(filepath.Separator)
	for _, item := range others[1:] {
		if item.version == keepPrevious {
			continue
		}
		if strings.Contains(runningCmds, item.dir+sep) {
			continue
		}
		_ = os.RemoveAll(item.dir)
	}
}

// ResolveNodeExecutable locates Node >= 22.12 on PATH or standard install locations.
func ResolveNodeExecutable(env []string) (string, error) {
	candidates := collectNodeCandidates(env)
	var foundOlder string
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if info, err := os.Stat(cand); err != nil || info.IsDir() {
			continue
		}
		major, minor, ok := probeNodeVersion(cand)
		if !ok {
			continue
		}
		if major > 22 || (major == 22 && minor >= 12) {
			return cand, nil
		}
		if foundOlder == "" {
			foundOlder = fmt.Sprintf("%s (v%d.%d)", cand, major, minor)
		}
	}
	if foundOlder != "" {
		return "", fmt.Errorf("Device support requires Node.js 22.12 or newer (found %s). Install Node.js 22.12+ and retry.", foundOlder)
	}
	return "", errors.New("Device support requires Node.js 22.12 or newer, which was not found on PATH. Install Node.js from nodejs.org and retry.")
}

func probeNodeVersion(nodePath string) (int, int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := childproc.Command(ctx, nodePath, "-p", "process.versions.node").Output()
	if err != nil {
		return 0, 0, false
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return major, minor, true
}

func collectNodeCandidates(env []string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	binName := "node"
	if runtime.GOOS == "windows" {
		binName = "node.exe"
	}
	if p := resolveCommandInEnv(binName, env); p != "" {
		add(p)
	}
	home := envValue(env, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	commonDirs := []string{
		filepath.Join(home, ".n", "bin"),
		filepath.Join(home, ".volta", "bin"),
		filepath.Join(home, ".local", "share", "mise", "shims"),
		filepath.Join(home, ".asdf", "shims"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
		filepath.Join(home, ".local", "bin"),
	}
	for _, dir := range commonDirs {
		if dir != "" {
			add(filepath.Join(dir, binName))
		}
	}
	// Check nvm installed versions (newest first).
	if home != "" {
		nvmRoot := filepath.Join(home, ".nvm", "versions", "node")
		if ents, err := os.ReadDir(nvmRoot); err == nil {
			names := make([]string, 0, len(ents))
			for _, e := range ents {
				if e.IsDir() {
					names = append(names, e.Name())
				}
			}
			sort.Sort(sort.Reverse(sort.StringSlice(names)))
			for _, n := range names {
				add(filepath.Join(nvmRoot, n, "bin", binName))
			}
		}
	}
	return out
}

func resolveCommandInEnv(name string, env []string) string {
	pathVal := envValue(env, "PATH")
	if pathVal == "" && runtime.GOOS == "windows" {
		pathVal = envValue(env, "Path")
	}
	if pathVal == "" {
		p, err := exec.LookPath(name)
		if err == nil {
			return p
		}
		return ""
	}
	exts := []string{""}
	if runtime.GOOS == "windows" && !strings.Contains(name, ".") {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, name+ext)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				if runtime.GOOS == "windows" || info.Mode()&0o111 != 0 {
					return cand
				}
			}
		}
	}
	return ""
}

func withNodeExtraCACerts(env []string) []string {
	if strings.TrimSpace(envValue(env, "NODE_EXTRA_CA_CERTS")) != "" {
		return env
	}
	caBundle := resolveSystemCABundlePath(env)
	if caBundle == "" {
		return env
	}
	return setEnvValue(env, "NODE_EXTRA_CA_CERTS", caBundle)
}

func resolveSystemCABundlePath(env []string) string {
	candidates := []string{
		strings.TrimSpace(envValue(env, "SSL_CERT_FILE")),
		strings.TrimSpace(envValue(env, "NIX_SSL_CERT_FILE")),
	}
	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates,
			"/etc/ssl/cert.pem",
			"/opt/homebrew/etc/ca-certificates/cert.pem",
			"/usr/local/etc/ca-certificates/cert.pem",
		)
	case "linux":
		candidates = append(candidates,
			"/etc/ssl/certs/ca-certificates.crt",
			"/etc/pki/tls/certs/ca-bundle.crt",
			"/etc/ssl/certs/ca-bundle.crt",
			"/etc/ssl/cert.pem",
		)
	}
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func envValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(env[i], "=")
		if !ok {
			continue
		}
		if runtime.GOOS == "windows" {
			if strings.EqualFold(k, key) {
				return v
			}
		} else if k == key {
			return v
		}
	}
	return ""
}

func setEnvValue(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if ok && ((runtime.GOOS == "windows" && strings.EqualFold(k, key)) || k == key) {
			if !replaced {
				out = append(out, key+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}

func deleteEnvValue(env []string, keys ...string) []string {
	drop := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if runtime.GOOS == "windows" {
			drop[strings.ToLower(k)] = struct{}{}
		} else {
			drop[k] = struct{}{}
		}
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			check := k
			if runtime.GOOS == "windows" {
				check = strings.ToLower(k)
			}
			if _, shouldDrop := drop[check]; shouldDrop {
				continue
			}
		}
		out = append(out, entry)
	}
	return out
}
