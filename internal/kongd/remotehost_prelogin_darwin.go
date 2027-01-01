//go:build darwin && !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/childproc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"strings"
)

const preLoginLaunchAgentPath = "/Library/LaunchAgents/app.kong.server.prelogin.plist"

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isPreLoginAgentInstalled() bool {
	info, err := os.Stat(preLoginLaunchAgentPath)
	return err == nil && !info.IsDir()
}

func resolvePreLoginBinaryPath(serverDir, bundlePath string) (string, error) {
	if sd := strings.TrimSpace(serverDir); sd != "" {
		stable := filepath.Join(sd, daemonctl.ServerHelperAppName, "Contents", "MacOS", "kong")
		if info, err := os.Stat(stable); err == nil && !info.IsDir() {
			return stable, nil
		}
	}
	if bp := strings.TrimSpace(bundlePath); bp != "" && strings.HasSuffix(bp, ".app") {
		cand := filepath.Join(bp, "Contents", "MacOS", "kong")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate Kong Server binary: %w", err)
	}
	return exe, nil
}

func renderPreLoginPlistFile(binPath, stateDir string) (string, error) {
	args := []string{binPath, "server", "run", "--ui"}
	if strings.TrimSpace(stateDir) != "" {
		args = append(args, "--state-dir", strings.TrimSpace(stateDir))
	}
	job := daemonctl.LaunchdJob{
		Label:                       "app.kong.server.prelogin",
		ProgramArguments:            args,
		AssociatedBundleIdentifiers: []string{"app.kong", "app.kong.server"},
		LimitLoadToSessionTypes:     []string{"LoginWindow"},
		KeepAlive:                   true,
	}
	plistData, err := job.Plist()
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "kong-prelogin-*.plist")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(plistData); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

// installPreLoginLaunchAgent installs a system-wide LaunchAgent scoped strictly
// to the LoginWindow session pointing at the stable Kong Server executable.
func installPreLoginLaunchAgent(ctx context.Context, serverDir, bundlePath, stateDir string) error {
	binPath, err := resolvePreLoginBinaryPath(serverDir, bundlePath)
	if err != nil {
		return err
	}
	tmpPath, err := renderPreLoginPlistFile(binPath, stateDir)
	if err != nil {
		return err
	}
	defer os.Remove(tmpPath)

	shellCmd := fmt.Sprintf(
		"mkdir -p %s && install -m 0644 -o root -g wheel %s %s",
		shellQuoteSingle(filepath.Dir(preLoginLaunchAgentPath)),
		shellQuoteSingle(tmpPath),
		shellQuoteSingle(preLoginLaunchAgentPath),
	)
	return runAdminShellScript(ctx, shellCmd)
}

// uninstallPreLoginLaunchAgent removes the LoginWindow LaunchAgent using macOS's
// native administrator authorization dialog.
func uninstallPreLoginLaunchAgent(ctx context.Context) error {
	if !isPreLoginAgentInstalled() {
		return nil
	}
	shellCmd := fmt.Sprintf("rm -f %s", shellQuoteSingle(preLoginLaunchAgentPath))
	return runAdminShellScript(ctx, shellCmd)
}

func runAdminShellScript(ctx context.Context, shellCmd string) error {
	escaped := strings.ReplaceAll(shellCmd, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	script := fmt.Sprintf(`do shell script "%s" with administrator privileges`, escaped)
	out, err := childproc.Command(ctx, "/usr/bin/osascript", "-e", script).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "canceled") || strings.Contains(msg, "-128") {
			return kongproto.RemoteHostAPIError(kongproto.ErrCodeLocalActionRequired, "Administrator authorization was canceled.")
		}
		if msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}
