package sshconfig

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	termGuardBegin = "# BEGIN KONG TERM GUARD"
	termGuardEnd   = "# END KONG TERM GUARD"
)

// DiscoveredHost describes a concrete host alias parsed from ~/.ssh/config (+ Include files).
type DiscoveredHost struct {
	Alias         string `json:"alias"`
	HostName      string `json:"hostname,omitempty"`
	User          string `json:"user,omitempty"`
	Port          int    `json:"port,omitempty"`
	IdentityAgent string `json:"identity_agent,omitempty"`
	ProxyJump     string `json:"proxy_jump,omitempty"`
	SourceFile    string `json:"source_file,omitempty"`
	Endpoint      string `json:"endpoint"` // "ssh://<alias>"
}

// ClientCapabilities reports local OpenSSH binary version and `SetEnv` support.
type ClientCapabilities struct {
	Available       bool   `json:"available"`
	BinaryPath      string `json:"binary_path,omitempty"`
	VersionRaw      string `json:"version_raw,omitempty"`
	Major           int    `json:"major,omitempty"`
	Minor           int    `json:"minor,omitempty"`
	SupportsSetEnv  bool   `json:"supports_setenv"`
	TermGuardActive bool   `json:"term_guard_active"`
}

// DetectClientCapabilities inspects `ssh -V` and checks whether the Kong TERM guard is enabled.
func DetectClientCapabilities(ctx context.Context, sshConfigPath string) ClientCapabilities {
	var caps ClientCapabilities
	if sshConfigPath == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			sshConfigPath = filepath.Join(home, ".ssh", "config")
		}
	}
	if sshConfigPath != "" {
		if data, err := os.ReadFile(sshConfigPath); err == nil {
			caps.TermGuardActive = strings.Contains(string(data), termGuardBegin)
		}
	}
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return caps
	}
	caps.Available = true
	caps.BinaryPath = sshBin

	vCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	vCmd := exec.CommandContext(vCtx, sshBin, "-V")
	hideCmdWindow(vCmd)
	out, _ := vCmd.CombinedOutput()
	caps.VersionRaw = strings.TrimSpace(string(out))
	maj, min, ok := ParseOpenSSHVersion(caps.VersionRaw)
	if ok {
		caps.Major = maj
		caps.Minor = min
		caps.SupportsSetEnv = maj > 7 || (maj == 7 && min >= 8)
	}
	return caps
}

// ParseOpenSSHVersion extracts major and minor numbers from e.g. "OpenSSH_9.8p1, LibreSSL 3.3.6".
func ParseOpenSSHVersion(raw string) (major, minor int, ok bool) {
	idx := strings.Index(raw, "OpenSSH_")
	if idx < 0 {
		return 0, 0, false
	}
	rest := raw[idx+len("OpenSSH_"):]
	end := 0
	for end < len(rest) && ((rest[end] >= '0' && rest[end] <= '9') || rest[end] == '.') {
		end++
	}
	parts := strings.Split(rest[:end], ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return maj, min, true
}

// DiscoverHosts parses `configPath` (default `~/.ssh/config`) and recursive `Include` directives,
// resolving concrete host aliases via `ssh -G` when available.
func DiscoverHosts(ctx context.Context, configPath string) ([]DiscoveredHost, error) {
	home, _ := os.UserHomeDir()
	if strings.TrimSpace(configPath) == "" {
		if home == "" {
			return nil, nil
		}
		configPath = filepath.Join(home, ".ssh", "config")
	}
	sshDir := filepath.Dir(configPath)

	type rawAlias struct {
		alias      string
		sourceFile string
	}
	var collected []rawAlias
	seenAlias := make(map[string]struct{})
	visitedFiles := make(map[string]struct{})

	var walkFile func(path string, depth int)
	walkFile = func(path string, depth int) {
		if depth > 6 {
			return
		}
		clean := filepath.Clean(path)
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			clean = resolved
		}
		if _, seen := visitedFiles[clean]; seen {
			return
		}
		visitedFiles[clean] = struct{}{}

		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()

		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := stripSSHComment(scanner.Text())
			if line == "" {
				continue
			}
			key, val := splitSSHDirective(line)
			switch strings.ToLower(key) {
			case "include":
				for _, pat := range splitSSHPatterns(val) {
					expanded := expandSSHPath(pat, home, sshDir)
					matches, gErr := filepath.Glob(expanded)
					if gErr != nil {
						continue
					}
					sort.Strings(matches)
					for _, m := range matches {
						walkFile(m, depth+1)
					}
				}
			case "host":
				for _, pat := range splitSSHPatterns(val) {
					if !isConcreteHostAlias(pat) {
						continue
					}
					if _, dup := seenAlias[pat]; dup {
						continue
					}
					seenAlias[pat] = struct{}{}
					collected = append(collected, rawAlias{alias: pat, sourceFile: path})
				}
			}
		}
	}

	walkFile(configPath, 0)

	sshBin, _ := exec.LookPath("ssh")
	out := make([]DiscoveredHost, 0, len(collected))
	for _, item := range collected {
		dh := DiscoveredHost{
			Alias:      item.alias,
			SourceFile: item.sourceFile,
			Endpoint:   "ssh://" + item.alias,
		}
		if sshBin != "" && ctx.Err() == nil {
			resolveHostWithSSHG(ctx, sshBin, configPath, &dh)
		}
		out = append(out, dh)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Alias) < strings.ToLower(out[j].Alias)
	})
	return out, nil
}

func resolveHostWithSSHG(ctx context.Context, sshBin, configPath string, dh *DiscoveredHost) {
	rCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()

	args := []string{"-G"}
	if configPath != "" {
		args = append(args, "-F", configPath)
	}
	args = append(args, dh.Alias)

	cmd := exec.CommandContext(rCtx, sshBin, args...)
	hideCmdWindow(cmd)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return
	}
	scanner := bufio.NewScanner(&stdout)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		k, v := splitSSHDirective(line)
		switch strings.ToLower(k) {
		case "hostname":
			dh.HostName = v
		case "user":
			dh.User = v
		case "port":
			if p, err := strconv.Atoi(v); err == nil && p > 0 {
				dh.Port = p
			}
		case "identityagent":
			if strings.ToLower(v) != "none" {
				dh.IdentityAgent = v
			}
		case "proxyjump":
			if strings.ToLower(v) != "none" {
				dh.ProxyJump = v
			}
		}
	}
}

// SetTermFallbackGuard manages an opt-in `# BEGIN KONG TERM GUARD` block inside
// `configPath` (default `~/.ssh/config`) so `TERM=xterm-ghostty` sessions export
// `TERM=xterm-256color` on remote SSH hosts lacking Ghostty terminfo.
func SetTermFallbackGuard(configPath string, enabled bool) error {
	if strings.TrimSpace(configPath) == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return fmt.Errorf("resolve home directory: %w", err)
		}
		configPath = filepath.Join(home, ".ssh", "config")
	}
	sshDir := filepath.Dir(configPath)
	if err := os.MkdirAll(sshDir, 0700); err != nil {
		return err
	}

	existingBytes, err := os.ReadFile(configPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	cleaned := removeTermGuardBlock(string(existingBytes))
	if !enabled {
		if os.IsNotExist(err) {
			return nil
		}
		return writeSSHConfigAtomic(configPath, []byte(cleaned))
	}

	guardBlock := termGuardBlockForOS(runtime.GOOS)

	var updated string
	if strings.TrimSpace(cleaned) == "" {
		updated = guardBlock
	} else {
		// Prepend Match/Host-safe guard at the end? Wait: in OpenSSH config, first match wins AND a `Match` block
		// scopes subsequent directives until the next `Host`/`Match`! Placing the `Match` block at the VERY END
		// (or followed by `Host *`) prevents shadowing top-level global options before the first `Host`!
		updated = strings.TrimRight(cleaned, "\n") + "\n\n" + guardBlock
	}
	return writeSSHConfigAtomic(configPath, []byte(updated))
}

func termGuardBlockForOS(goos string) string {
	execLine := `Match host * exec "test \"$TERM\" = xterm-ghostty"`
	if goos == "windows" {
		execLine = `Match host * exec "cmd /c if \"%TERM%\"==\"xterm-ghostty\" (exit 0) else (exit 1)"`
	}
	return strings.Join([]string{
		termGuardBegin,
		execLine,
		"    SetEnv TERM=xterm-256color",
		termGuardEnd,
		"",
	}, "\n")
}

func removeTermGuardBlock(src string) string {
	for {
		start := strings.Index(src, termGuardBegin)
		if start < 0 {
			break
		}
		end := strings.Index(src[start:], termGuardEnd)
		if end < 0 {
			src = src[:start]
			break
		}
		after := start + end + len(termGuardEnd)
		for after < len(src) && (src[after] == '\r' || src[after] == '\n') {
			after++
		}
		src = src[:start] + src[after:]
	}
	return src
}

func writeSSHConfigAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".kong-sshcfg-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func stripSSHComment(line string) string {
	inQuote := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuote = !inQuote
		case '#':
			if !inQuote {
				return strings.TrimSpace(line[:i])
			}
		}
	}
	return strings.TrimSpace(line)
}

func splitSSHDirective(line string) (string, string) {
	line = strings.TrimSpace(line)
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' || line[i] == '\t' || line[i] == '=' {
			key := strings.TrimSpace(line[:i])
			rest := strings.TrimSpace(line[i:])
			rest = strings.TrimSpace(strings.TrimPrefix(rest, "="))
			return key, rest
		}
	}
	return line, ""
}

func splitSSHPatterns(raw string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		switch {
		case ch == '"':
			inQuote = !inQuote
		case (ch == ' ' || ch == '\t') && !inQuote:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func isConcreteHostAlias(pat string) bool {
	if pat == "" || strings.HasPrefix(pat, "!") {
		return false
	}
	if strings.ContainsAny(pat, "*?") {
		return false
	}
	if strings.EqualFold(pat, "localhost") {
		return false
	}
	return true
}

func expandSSHPath(pat, home, sshDir string) string {
	if strings.HasPrefix(pat, "~/") && home != "" {
		return filepath.Join(home, strings.TrimPrefix(pat, "~/"))
	}
	if !filepath.IsAbs(pat) {
		return filepath.Join(sshDir, pat)
	}
	return pat
}
