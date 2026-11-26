//go:build !ios && !android

package devicesvc

import (
	"context"
	"time"
)

type RunOptions struct {
	Timeout        time.Duration
	Stdin          string
	MaxOutputBytes int
}

type RunResult struct {
	Stdout string
	Stderr string
	Code   int
}

type RunFunc func(ctx context.Context, command string, args []string, opts RunOptions) RunResult

type HostHelpers struct {
	ServeSimAxSettings string
	ServeSimCLI        string
}

type AgentEndpoint struct {
	BaseURL   string
	Token     string
	EntryPath string
}

type HostDevice struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Platform Platform `json:"platform"`
	Booted   bool     `json:"booted"`
	Physical bool     `json:"physical"`
}

type ListDevicesResult struct {
	Devices                    []HostDevice
	Detail                     string
	AndroidDiscoveryIncomplete bool
	IncompletePlatforms        []Platform
}

type DeviceOperations interface {
	List(ctx context.Context) (ListDevicesResult, error)
	Boot(ctx context.Context, device HostDevice) (string, error)
	Attach(ctx context.Context, device HostDevice) error
	Shutdown(ctx context.Context, deviceID string, platform Platform) error
	Screenshot(ctx context.Context, device HostDevice) ([]byte, error)
}

type HostReady struct {
	HostID              string
	NodePath            string
	HubOrigin           string
	Devices             DeviceOperations
	Run                 RunFunc
	Helpers             HostHelpers
	AgentDevice         *AgentEndpoint
	ReleaseAgentSession func(ctx context.Context, session string) error
}

type PhaseCallback func(phase HostStatus, detail string)

type DeviceHost interface {
	ID() string
	Label() string
	Kind() HostKind
	Summary(ctx context.Context) HostSummary
	Inspect(ctx context.Context) (HostSummary, error)
	PlatformAvailability(ctx context.Context, platform Platform) PlatformAvailability
	EnsureReady(ctx context.Context, onPhase PhaseCallback) (*HostReady, error)
	EnsureAgentReady(ctx context.Context, onPhase PhaseCallback) (*HostReady, error)
	Current() *HostReady
	StopAgent(ctx context.Context)
	Stop(ctx context.Context)
}
