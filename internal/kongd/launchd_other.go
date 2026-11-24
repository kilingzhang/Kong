//go:build !darwin && !ios && !android

package kongd

import (
	"context"
	"os"
)

func isTestProcess() bool {
	return len(os.Args) > 0 && isTestBinaryName(os.Args[0])
}

type launchdJob struct {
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
	return "app.kong.server." + EndpointHash(endpoint)
}

func launchctlBootstrap(ctx context.Context, job launchdJob, tempDir string) error {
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
