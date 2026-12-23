//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
	"sync"

	"kong/internal/binmgr"
)

func newExtCLIRuntimeState(opts Options) extCLIRuntimeState {
	return extCLIRuntimeState{
		npmRegistryURL:    strings.TrimSpace(opts.NPMRegistryURL),
		claudeReleasesURL: strings.TrimSpace(opts.ClaudeReleasesURL),
		installCmds:       opts.ExternalInstallCommands,
		onStateChanged:    opts.OnExternalCLIBinaryStateChanged,
		runtimes:          make(map[string]*extCLIRuntimeEntry),
		dedup:             &binmgr.BroadcastDedup{},
		auto:              &binmgr.AutoCheckScheduler{},
		probes:            binmgr.NewProbeCache(externalCLIMaxPersistedKeys),
	}
}

func newKongCLIState(opts Options) kongCLIState {
	return kongCLIState{
		onStateChange: opts.OnKongCLIStateChanged,
		homeDir:       strings.TrimSpace(opts.KongCLIHomeDir),
		bundledExe:    strings.TrimSpace(opts.KongCLIBundledExecutable),
	}
}

// extCLIRuntimeState groups external CLI runtime discovery, update, and model-cache state.
type extCLIRuntimeState struct {
	npmRegistryURL    string
	claudeReleasesURL string
	installCmds       map[string][]string
	onStateChanged    func(agentproto.ProviderBinaryState)
	mu                sync.Mutex
	runtimes          map[string]*extCLIRuntimeEntry
	updatePolicy      string
	checkIntervalHrs  float64
	auto              *binmgr.AutoCheckScheduler
	dedup             *binmgr.BroadcastDedup
	probes            *binmgr.ProbeCache
	modelsMu          sync.Mutex
	modelsCache       map[string]cachedExtEngineModels
	modelsDiskLoaded  bool
}

// kongCLIState groups Kong CLI wrapper installation state.
type kongCLIState struct {
	mu            sync.Mutex
	homeDir       string
	bundledExe    string
	onStateChange func(agentproto.KongCLICommandState)
	lastBroadcast string
	errKind       string
	errPath       string
	errDetail     string
}
