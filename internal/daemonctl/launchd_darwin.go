//go:build darwin && !ios && !android

package daemonctl

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"kong/internal/fdlimit"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

type LaunchdJob struct {
	Label                       string
	ProgramArguments            []string
	AssociatedBundleIdentifiers []string
	WorkingDirectory            string
	StandardOutPath             string
	StandardErrorPath           string
	EnvironmentVariables        map[string]string
	// LimitLoadToSessionTypes optionally restricts or expands launchd session
	// domains (e.g. ["LoginWindow", "Aqua"] for pre-login remote unlock).
	LimitLoadToSessionTypes []string
	// KeepAlive restarts the job after an abnormal exit (crash or signal).
	// A clean exit, which is what a deliberate `kong server stop` produces,
	// leaves it stopped.
	KeepAlive bool
}

func launchdDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

func launchdJobLabel(endpoint string) string {
	return "app.kong.server." + kongproto.EndpointHash(endpoint)
}

func (j LaunchdJob) Plist() ([]byte, error) {
	if strings.TrimSpace(j.Label) == "" {
		return nil, errors.New("launchd job label is required")
	}
	if len(j.ProgramArguments) == 0 {
		return nil, errors.New("launchd program arguments are required")
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")
	writePlistKey(&b, "Label")
	writePlistString(&b, j.Label)
	writePlistKey(&b, "ProgramArguments")
	b.WriteString("\t<array>\n")
	for _, arg := range j.ProgramArguments {
		b.WriteString("\t")
		writePlistString(&b, arg)
	}
	b.WriteString("\t</array>\n")
	if len(j.AssociatedBundleIdentifiers) > 0 {
		writePlistKey(&b, "AssociatedBundleIdentifiers")
		b.WriteString("\t<array>\n")
		for _, identifier := range j.AssociatedBundleIdentifiers {
			b.WriteString("\t")
			writePlistString(&b, identifier)
		}
		b.WriteString("\t</array>\n")
	}
	if j.WorkingDirectory != "" {
		writePlistKey(&b, "WorkingDirectory")
		writePlistString(&b, j.WorkingDirectory)
	}
	if j.StandardOutPath != "" {
		writePlistKey(&b, "StandardOutPath")
		writePlistString(&b, j.StandardOutPath)
	}
	if j.StandardErrorPath != "" {
		writePlistKey(&b, "StandardErrorPath")
		writePlistString(&b, j.StandardErrorPath)
	}
	if len(j.EnvironmentVariables) > 0 {
		writePlistKey(&b, "EnvironmentVariables")
		b.WriteString("\t<dict>\n")
		keys := make([]string, 0, len(j.EnvironmentVariables))
		for k := range j.EnvironmentVariables {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("\t")
			writePlistKey(&b, k)
			b.WriteString("\t")
			writePlistString(&b, j.EnvironmentVariables[k])
		}
		b.WriteString("\t</dict>\n")
	}
	if len(j.LimitLoadToSessionTypes) > 0 {
		writePlistKey(&b, "LimitLoadToSessionType")
		b.WriteString("\t<array>\n")
		for _, st := range j.LimitLoadToSessionTypes {
			b.WriteString("\t")
			writePlistString(&b, st)
		}
		b.WriteString("\t</array>\n")
	}
	if j.KeepAlive {
		writePlistKey(&b, "KeepAlive")
		b.WriteString("\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	}
	if maxFiles := fdlimit.MaxOpenFiles(); maxFiles > 0 {
		writePlistKey(&b, "SoftResourceLimits")
		fmt.Fprintf(&b, "\t<dict>\n\t\t<key>NumberOfFiles</key>\n\t\t<integer>%d</integer>\n\t</dict>\n", maxFiles)
	}
	writePlistKey(&b, "ProcessType")
	writePlistString(&b, "Interactive")
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes(), nil
}

// RenderPreLoginLaunchAgentPlist generates an optional macOS LaunchAgent plist
// targeting both LoginWindow and Aqua sessions so a host Mac can remain
// reachable on the login/lock screen when explicitly installed by an admin.
func RenderPreLoginLaunchAgentPlist(label, binPath, stateDir string) ([]byte, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "app.kong.server.prelogin"
	}
	args := []string{strings.TrimSpace(binPath), "server", "run"}
	if strings.TrimSpace(stateDir) != "" {
		args = append(args, "--state-dir", strings.TrimSpace(stateDir))
	}
	job := LaunchdJob{
		Label:                       label,
		ProgramArguments:            args,
		AssociatedBundleIdentifiers: []string{"app.kong"},
		LimitLoadToSessionTypes:     []string{"LoginWindow", "Aqua"},
		KeepAlive:                   true,
	}
	return job.Plist()
}

func writePlistKey(b *bytes.Buffer, key string) {
	b.WriteString("\t<key>")
	_ = xml.EscapeText(b, []byte(key))
	b.WriteString("</key>\n")
}

func writePlistString(b *bytes.Buffer, val string) {
	b.WriteString("\t<string>")
	_ = xml.EscapeText(b, []byte(val))
	b.WriteString("</string>\n")
}

func IsTestProcess() bool {
	return len(os.Args) > 0 && strings.HasSuffix(filepath.Base(os.Args[0]), ".test")
}

// persistentLaunchAgentPath returns ~/Library/LaunchAgents/<label>.plist for a
// permanent, app-owned production daemon serving the default state directory.
// Keeping the plist in ~/Library/LaunchAgents lets launchd and macOS
// background task management honor AssociatedBundleIdentifiers and LWCR.
// Isolated state directories, trial jobs, standalone daemons, and tests never
// touch ~/Library/LaunchAgents.
func persistentLaunchAgentPath(job LaunchdJob) (string, bool) {
	if IsTestProcess() {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", false
	}
	prodStateDir, err := pathfmt.ProductionStateDir()
	if err != nil || strings.TrimSpace(prodStateDir) == "" {
		return "", false
	}
	return persistentLaunchAgentPathFor(job, home, prodStateDir)
}

func persistentLaunchAgentPathFor(job LaunchdJob, homeDir, defaultStateDir string) (string, bool) {
	if !job.KeepAlive || len(job.AssociatedBundleIdentifiers) == 0 {
		return "", false
	}
	if strings.TrimSpace(job.Label) == "" || strings.HasSuffix(job.Label, HelperTrialLabelSuffix) {
		return "", false
	}
	if !pathfmt.SameStateDir(job.WorkingDirectory, defaultStateDir) {
		return "", false
	}
	return filepath.Join(homeDir, "Library", "LaunchAgents", job.Label+".plist"), true
}

func launchctlBootstrap(ctx context.Context, job LaunchdJob, tempDir string) error {
	plistData, err := job.Plist()
	if err != nil {
		return err
	}

	var plistPath string
	persistent := false
	if p, ok := persistentLaunchAgentPath(job); ok {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			return err
		}
		if err := pathfmt.WriteFileAtomic(p, plistData, 0600); err != nil {
			return err
		}
		plistPath = p
		persistent = true
	} else {
		if err := os.MkdirAll(tempDir, 0700); err != nil {
			return err
		}
		plistPath = filepath.Join(tempDir, job.Label+".plist")
		if err := os.WriteFile(plistPath, plistData, 0600); err != nil {
			return err
		}
		defer os.Remove(plistPath)
	}

	domain := launchdDomain()
	target := domain + "/" + job.Label

	// Best-effort clear any leftover stopped service with the same label.
	_ = runLaunchctl(ctx, "bootout", target)

	if err := runLaunchctl(ctx, "bootstrap", domain, plistPath); err != nil {
		if persistent {
			_ = os.Remove(plistPath)
		}
		return err
	}
	_ = runLaunchctl(ctx, "kickstart", target)
	return nil
}

func launchctlBootout(ctx context.Context, endpoint string) error {
	return launchctlBootoutLabel(ctx, launchdJobLabel(endpoint))
}

func launchctlBootoutLabel(ctx context.Context, label string) error {
	target := launchdDomain() + "/" + label
	err := runLaunchctl(ctx, "bootout", target)
	if !IsTestProcess() && strings.HasPrefix(label, "app.kong.server.") && !strings.HasSuffix(label, HelperTrialLabelSuffix) {
		if home, hErr := os.UserHomeDir(); hErr == nil && strings.TrimSpace(home) != "" {
			_ = os.Remove(filepath.Join(home, "Library", "LaunchAgents", label+".plist"))
		}
	}
	return err
}

// launchctlBootoutAndWaitLabel boots out a launchd job and waits for any
// previously running PID owned by that job to fully exit before returning.
// Swapping or deleting a Mach-O bundle directory while a booted-out process is
// still in dyld or exiting triggers Apple Silicon AMFI SIGKILL (Code Signature Invalid).
func launchctlBootoutAndWaitLabel(ctx context.Context, label string) error {
	pid := launchdJobPID(ctx, label)
	err := launchctlBootoutLabel(ctx, label)
	if pid > 0 && pid != os.Getpid() {
		waitProcessExited(ctx, pid)
	}
	return err
}

func launchdJobPID(ctx context.Context, label string) int {
	if strings.TrimSpace(label) == "" {
		return 0
	}
	printCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	target := launchdDomain() + "/" + label
	out, err := exec.CommandContext(printCtx, "/bin/launchctl", "print", target).Output()
	if err != nil {
		return 0
	}
	return ParseLaunchdPrintPID(string(out))
}

func ParseLaunchdPrintPID(out string) int {
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "pid") {
			continue
		}
		_, rhs, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		fields := strings.Fields(rhs)
		if len(fields) == 0 {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSuffix(fields[0], ";")); err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}

func waitProcessExited(ctx context.Context, pid int) {
	if pid <= 0 || pid == os.Getpid() || !ProcessAlive(pid) {
		return
	}
	killAfter := time.Now().Add(2500 * time.Millisecond)
	sentKill := false
	for ProcessAlive(pid) {
		if !sentKill && time.Now().After(killAfter) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			sentKill = true
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func runLaunchctl(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("launchctl %s: %w: %s", args[0], err, msg)
		}
		return fmt.Errorf("launchctl %s: %w", args[0], err)
	}
	return nil
}
