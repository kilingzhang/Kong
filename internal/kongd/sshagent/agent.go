package sshagent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// AgentKeySummary describes a public key currently loaded in an SSH agent.
type AgentKeySummary struct {
	KeyType string `json:"key_type"`
	Comment string `json:"comment,omitempty"`
}

// AgentInfo describes a discovered local or third-party SSH agent socket.
type AgentInfo struct {
	Kind       string            `json:"kind"`        // "system", "secretive", "1password", "bitwarden", "yubikey", "gpg", "custom"
	Label      string            `json:"label"`       // Human-readable name
	SocketPath string            `json:"socket_path"` // Absolute Unix socket path
	Available  bool              `json:"available"`   // Socket exists and answered ssh-add -L
	Locked     bool              `json:"locked,omitempty"`
	KeyCount   int               `json:"key_count"`
	Keys       []AgentKeySummary `json:"keys,omitempty"`
	Error      string            `json:"error,omitempty"`
}

type candidateSpec struct {
	kind     string
	label    string
	path     string
	explicit bool
}

// Discover probes well-known SSH agent sockets on demand without background polling.
func Discover(ctx context.Context, extraCustomPaths ...string) []AgentInfo {
	home, _ := os.UserHomeDir()
	var specs []candidateSpec

	if envSock := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK")); envSock != "" {
		label := "System SSH Agent (SSH_AUTH_SOCK)"
		if runtime.GOOS == "darwin" && strings.Contains(envSock, "com.apple.launchd") {
			label = "macOS SSH Agent"
		}
		specs = append(specs, candidateSpec{kind: "system", label: label, path: envSock})
	} else if runtime.GOOS == "windows" {
		specs = append(specs, candidateSpec{
			kind:  "system",
			label: "Windows OpenSSH Agent",
			path:  `\\.\pipe\openssh-ssh-agent`,
		})
	}

	if home != "" {
		// Secretive (macOS Secure Enclave)
		specs = append(specs, candidateSpec{
			kind:  "secretive",
			label: "Secretive",
			path:  filepath.Join(home, "Library", "Containers", "com.maxgoedjen.Secretive.SecretAgent", "Data", "socket.ssh"),
		})
		// 1Password (macOS & Linux)
		specs = append(specs,
			candidateSpec{
				kind:  "1password",
				label: "1Password",
				path:  filepath.Join(home, "Library", "Group Containers", "2BUA8C4S2C.com.1password", "t", "agent.sock"),
			},
			candidateSpec{
				kind:  "1password",
				label: "1Password",
				path:  filepath.Join(home, ".1password", "agent.sock"),
			},
		)
		// Bitwarden (macOS & Linux)
		specs = append(specs,
			candidateSpec{
				kind:  "bitwarden",
				label: "Bitwarden",
				path:  filepath.Join(home, "Library", "Containers", "com.bitwarden.desktop", "Data", ".bitwarden-ssh-agent.sock"),
			},
			candidateSpec{
				kind:  "bitwarden",
				label: "Bitwarden",
				path:  filepath.Join(home, ".bitwarden-ssh-agent.sock"),
			},
		)
		// yubikey-agent
		specs = append(specs,
			candidateSpec{
				kind:  "yubikey",
				label: "yubikey-agent",
				path:  filepath.Join(home, "Library", "Containers", "org.filippo.yubikey-agent", "Data", "socket"),
			},
			candidateSpec{
				kind:  "yubikey",
				label: "yubikey-agent",
				path:  "/opt/homebrew/var/run/yubikey-agent.sock",
			},
			candidateSpec{
				kind:  "yubikey",
				label: "yubikey-agent",
				path:  "/usr/local/var/run/yubikey-agent.sock",
			},
		)
		if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
			specs = append(specs, candidateSpec{
				kind:  "yubikey",
				label: "yubikey-agent",
				path:  filepath.Join(xdg, "yubikey-agent", "yubikey-agent.sock"),
			})
		}
		// GPG Agent
		gpgSock := discoverGPGAgentSocket(ctx, home)
		if gpgSock != "" {
			specs = append(specs, candidateSpec{
				kind:  "gpg",
				label: "GPG Agent",
				path:  gpgSock,
			})
		}
		// Any custom ~/.ssh/agent/*.sock sockets
		if matches, err := filepath.Glob(filepath.Join(home, ".ssh", "agent", "*.sock")); err == nil {
			for _, m := range matches {
				specs = append(specs, candidateSpec{
					kind:  "custom",
					label: filepath.Base(m),
					path:  m,
				})
			}
		}
	}

	for _, custom := range extraCustomPaths {
		p := ExpandPath(custom)
		if p != "" {
			specs = append(specs, candidateSpec{
				kind:     "custom",
				label:    filepath.Base(p),
				path:     p,
				explicit: true,
			})
		}
	}

	seen := make(map[string]struct{}, len(specs))
	var out []AgentInfo
	for _, sp := range specs {
		clean := filepath.Clean(sp.path)
		canon := clean
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			canon = resolved
		}
		if _, dup := seen[canon]; dup {
			continue
		}
		if !sp.explicit {
			if runtime.GOOS == "windows" && strings.HasPrefix(strings.ToLower(clean), `\\.\pipe\`) {
				// Windows OpenSSH uses a named pipe rather than a POSIX Unix socket.
			} else {
				st, err := os.Stat(clean)
				if err != nil || st.Mode()&os.ModeSocket == 0 {
					continue
				}
			}
		}
		seen[canon] = struct{}{}
		out = append(out, InspectSocket(ctx, sp.kind, sp.label, clean))
	}
	return out
}

// InspectSocket probes a single SSH agent Unix domain socket with a bounded timeout.
func InspectSocket(ctx context.Context, kind, label, sockPath string) AgentInfo {
	clean := ExpandPath(sockPath)
	if label == "" {
		label = filepath.Base(clean)
	}
	if kind == "" {
		kind = "custom"
	}
	info := AgentInfo{
		Kind:       kind,
		Label:      label,
		SocketPath: clean,
	}
	isWinPipe := runtime.GOOS == "windows" && strings.HasPrefix(strings.ToLower(clean), `\\.\pipe\`)
	if !isWinPipe {
		st, err := os.Stat(clean)
		if err != nil {
			info.Error = err.Error()
			return info
		}
		if st.Mode()&os.ModeSocket == 0 {
			info.Error = "not a unix domain socket"
			return info
		}
	}

	sshAddBin, err := exec.LookPath("ssh-add")
	if err != nil {
		// Socket exists even if ssh-add CLI is absent on minimal images.
		info.Available = true
		return info
	}

	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, sshAddBin, "-L")
	hideCmdWindow(cmd)
	cmd.Env = withSSHAuthSock(os.Environ(), clean)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	combined := strings.TrimSpace(stdout.String() + "\n" + stderr.String())
	if runErr == nil {
		info.Available = true
		info.Keys = parseSSHAddListOutput(stdout.String())
		info.KeyCount = len(info.Keys)
		return info
	}

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		switch exitErr.ExitCode() {
		case 1:
			// Exit code 1 means the agent is reachable & healthy, just has 0 unlocked identities right now.
			info.Available = true
			if strings.Contains(strings.ToLower(combined), "locked") || strings.Contains(strings.ToLower(combined), "refused") {
				info.Locked = true
			}
			return info
		default:
			info.Error = strings.TrimSpace(stderr.String())
			if info.Error == "" {
				info.Error = runErr.Error()
			}
			return info
		}
	}

	info.Error = runErr.Error()
	return info
}

// ExpandPath expands leading `~/` on an agent socket path.
func ExpandPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return filepath.Clean(home)
			}
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	return filepath.Clean(p)
}

func discoverGPGAgentSocket(ctx context.Context, home string) string {
	if gpgConf, err := exec.LookPath("gpgconf"); err == nil {
		pCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		cmd := exec.CommandContext(pCtx, gpgConf, "--list-dirs", "agent-ssh-socket")
		hideCmdWindow(cmd)
		if out, cErr := cmd.Output(); cErr == nil {
			if p := strings.TrimSpace(string(out)); p != "" {
				return p
			}
		}
	}
	return filepath.Join(home, ".gnupg", "S.gpg-agent.ssh")
}

func withSSHAuthSock(base []string, sock string) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if !strings.HasPrefix(kv, "SSH_AUTH_SOCK=") {
			out = append(out, kv)
		}
	}
	out = append(out, "SSH_AUTH_SOCK="+sock)
	return out
}

func parseSSHAddListOutput(raw string) []AgentKeySummary {
	var keys []AgentKeySummary
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "The agent has no identities") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		comment := ""
		if len(fields) >= 3 {
			comment = strings.Join(fields[2:], " ")
		}
		keys = append(keys, AgentKeySummary{
			KeyType: fields[0],
			Comment: comment,
		})
	}
	return keys
}
