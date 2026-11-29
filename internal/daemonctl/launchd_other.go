//go:build !darwin && !ios && !android

package daemonctl

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"os"
)

func IsTestProcess() bool {
	return len(os.Args) > 0 && isTestBinaryName(os.Args[0])
}

type LaunchdJob struct {
	Label                       string
	ProgramArguments            []string
	AssociatedBundleIdentifiers []string
	WorkingDirectory            string
	StandardOutPath             string
	StandardErrorPath           string
	EnvironmentVariables        map[string]string
	// KeepAlive is only consumed by the launchd plist on darwin. It stays in
	// the shared job literal so lifecycle.go builds on every server platform.
	KeepAlive bool
}

func launchdJobLabel(endpoint string) string {
	return "app.kong.server." + kongproto.EndpointHash(endpoint)
}

func launchctlBootstrap(ctx context.Context, job LaunchdJob, tempDir string) error {
	return detachSpawn(job)
}

func launchctlBootout(context.Context, string) error {
	return nil
}

func launchctlBootoutLabel(context.Context, string) error {
	return nil
}

func launchctlBootoutAndWaitLabel(context.Context, string) error {
	return nil
}

func RenderPreLoginLaunchAgentPlist(string, string, string) ([]byte, error) {
	return nil, errors.ErrUnsupported
}
