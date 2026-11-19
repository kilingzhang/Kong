//go:build darwin && !ios && !android

package kongd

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
	"strings"

	"kong/internal/fdlimit"
)

type launchdJob struct {
	Label                string
	ProgramArguments     []string
	WorkingDirectory     string
	StandardOutPath      string
	StandardErrorPath    string
	EnvironmentVariables map[string]string
	// KeepAlive restarts the job after an abnormal exit (crash or signal).
	// A clean exit, which is what a deliberate `kong server stop` produces,
	// leaves it stopped.
	KeepAlive bool
}

func launchdDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

func launchdJobLabel(endpoint string) string {
	return "app.kong.server." + EndpointHash(endpoint)
}

func (j launchdJob) plist() ([]byte, error) {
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

func launchctlBootstrap(ctx context.Context, job launchdJob, tempDir string) error {
	plistData, err := job.plist()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(tempDir, 0700); err != nil {
		return err
	}
	plistPath := filepath.Join(tempDir, job.Label+".plist")
	if err := os.WriteFile(plistPath, plistData, 0600); err != nil {
		return err
	}
	defer os.Remove(plistPath)

	domain := launchdDomain()
	target := domain + "/" + job.Label

	// Best-effort clear any leftover stopped service with the same label.
	_ = runLaunchctl(ctx, "bootout", target)

	if err := runLaunchctl(ctx, "bootstrap", domain, plistPath); err != nil {
		return err
	}
	_ = runLaunchctl(ctx, "kickstart", target)
	return nil
}

func launchctlBootout(ctx context.Context, endpoint string) error {
	target := launchdDomain() + "/" + launchdJobLabel(endpoint)
	return runLaunchctl(ctx, "bootout", target)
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
