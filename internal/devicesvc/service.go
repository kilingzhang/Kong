//go:build !ios && !android

package devicesvc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const deviceSettingsConfigKey = "device_settings"

type persistedSettings struct {
	Enabled             bool                      `json:"enabled"`
	AgentAccessEnabled  bool                      `json:"agentAccessEnabled"`
	OnboardingCompleted bool                      `json:"onboardingCompleted"`
	SSHHosts            []kongproto.SSHHostConfig `json:"sshHosts,omitempty"`
}

type ServiceOptions struct {
	StateDir      string
	DB            *kongdb.DB
	Logger        *log.Logger
	BaseEnvFunc   func() []string
	OnStateChange func(kongproto.ServiceState)
}

type Service struct {
	stateDir      string
	db            *kongdb.DB
	logger        *log.Logger
	toolchain     *Toolchain
	baseEnvFn     func() []string
	onStateChange func(kongproto.ServiceState)

	lifecycleMu   sync.Mutex
	mu            sync.RWMutex
	settings      persistedSettings
	hosts         map[string]DeviceHost
	hostOrder     []string
	state         kongproto.ServiceState
	discDetails   map[string]string
	localSSHCache map[string]bool // ssh host ID -> resolves to local machine (evaluated lazily when enabled)
}

func NewService(opts ServiceOptions) (*Service, error) {
	if strings.TrimSpace(opts.StateDir) == "" {
		return nil, errors.New("devicesvc: StateDir is required")
	}
	if opts.Logger == nil {
		opts.Logger = log.New(io.Discard, "", 0)
	}
	if opts.BaseEnvFunc == nil {
		opts.BaseEnvFunc = os.Environ
	}
	var db *kongdb.DB
	if opts.DB != nil {
		db = opts.DB.Clone()
	} else {
		db, _ = kongdb.OpenStateDir(opts.StateDir)
	}
	tc := NewToolchain(opts.StateDir)
	s := &Service{
		stateDir:      opts.StateDir,
		db:            db,
		logger:        opts.Logger,
		toolchain:     tc,
		baseEnvFn:     opts.BaseEnvFunc,
		onStateChange: opts.OnStateChange,
		hosts:         make(map[string]DeviceHost),
		discDetails:   make(map[string]string),
		localSSHCache: make(map[string]bool),
	}
	s.loadSettings()

	localHost := NewLocalHost(opts.StateDir, tc, opts.Logger, opts.BaseEnvFunc)
	s.hosts[kongproto.LocalHostID] = localHost
	s.hostOrder = []string{kongproto.LocalHostID}
	for _, cfg := range s.settings.SSHHosts {
		s.registerSSHHostLocked(cfg)
	}

	// Prune any orphaned launchers left behind by a prior server run.
	PruneAgentDeviceLaunchers(opts.StateDir, map[string]struct{}{})

	initCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	initHosts := s.collectHostSummariesLocked(initCtx)
	hostStatus := kongproto.HostStatusDisabled
	if s.settings.Enabled {
		hostStatus = kongproto.HostStatusIdle
	}
	s.state = kongproto.ServiceState{
		SupportsHostRetry:      true,
		SupportsToolUpdate:     true,
		SupportsToolInspection: true,
		Hosts:                  initHosts,
		SSHHosts:               cloneSSHHostConfigs(s.settings.SSHHosts),
		HostStatus:             hostStatus,
		HostStatuses:           map[string]kongproto.HostStatusEntry{},
		Devices:                []kongproto.DeviceSummary{},
		Sessions:               []kongproto.DeviceSession{},
		OnboardingCompleted:    s.settings.OnboardingCompleted,
		AgentAccessEnabled:     s.settings.AgentAccessEnabled,
		HubBasePath:            kongproto.HubRoutePrefix,
		Revision:               1,
	}
	return s, nil
}

func (s *Service) registerSSHHostLocked(cfg kongproto.SSHHostConfig) {
	c := normalizeSSHHostConfig(cfg)
	h := NewSSHHost(s.stateDir, c, s.logger, func(st kongproto.HostStatus, detail string) {
		s.setHostStatus(c.ID, kongproto.HostStatusEntry{Status: st, Detail: detail})
	})
	s.hosts[c.ID] = h
	if !slices.Contains(s.hostOrder, c.ID) {
		s.hostOrder = append(s.hostOrder, c.ID)
	}
}

func (s *Service) loadSettings() {
	if s.db == nil {
		return
	}
	var cfg persistedSettings
	if _, ok, err := s.db.GetConfigJSON(deviceSettingsConfigKey, &cfg); err == nil && ok {
		for i := range cfg.SSHHosts {
			cfg.SSHHosts[i] = normalizeSSHHostConfig(cfg.SSHHosts[i])
		}
		s.settings = cfg
	}
}

func (s *Service) saveSettingsLocked() error {
	if s.db == nil {
		return nil
	}
	return s.db.PutConfigJSON(deviceSettingsConfigKey, 1, "", time.Now().UnixMilli(), s.settings)
}

func cloneSSHHostConfigs(in []kongproto.SSHHostConfig) []kongproto.SSHHostConfig {
	if len(in) == 0 {
		return nil
	}
	out := make([]kongproto.SSHHostConfig, len(in))
	copy(out, in)
	return out
}

func cloneServiceState(st kongproto.ServiceState) kongproto.ServiceState {
	out := st
	out.Hosts = slices.Clone(st.Hosts)
	out.SSHHosts = cloneSSHHostConfigs(st.SSHHosts)
	out.Devices = slices.Clone(st.Devices)
	out.Sessions = slices.Clone(st.Sessions)
	out.BootingDevices = slices.Clone(st.BootingDevices)
	out.HostStatuses = make(map[string]kongproto.HostStatusEntry, len(st.HostStatuses))
	for k, v := range st.HostStatuses {
		v.IncompletePlatforms = slices.Clone(v.IncompletePlatforms)
		out.HostStatuses[k] = v
	}
	return out
}

func (s *Service) State() kongproto.ServiceState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneServiceState(s.state)
}

func (s *Service) AgentAccessEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.Enabled && s.settings.AgentAccessEnabled
}

func (s *Service) publish(fn func(st *kongproto.ServiceState)) kongproto.ServiceState {
	s.mu.Lock()
	prevSessions := slices.Clone(s.state.Sessions)
	fn(&s.state)
	s.state.Revision++
	snap := cloneServiceState(s.state)
	s.mu.Unlock()

	if len(prevSessions) > len(snap.Sessions) {
		s.pruneLaunchers(snap.Sessions)
	}
	if s.onStateChange != nil {
		s.onStateChange(snap)
	}
	return snap
}

func (s *Service) pruneLaunchers(sessions []kongproto.DeviceSession) {
	live := make(map[string]struct{}, len(sessions))
	for _, sess := range sessions {
		live[AgentDeviceSessionName(sess.ThreadID, sess.HostID, sess.DeviceID)] = struct{}{}
	}
	PruneAgentDeviceLaunchers(s.stateDir, live)
}

func (s *Service) collectHostSummariesLocked(ctx context.Context) []kongproto.HostSummary {
	out := make([]kongproto.HostSummary, 0, len(s.hostOrder))
	for _, id := range s.hostOrder {
		if h, ok := s.hosts[id]; ok {
			out = append(out, h.Summary(ctx))
		}
	}
	return out
}

func (s *Service) allHosts() []DeviceHost {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]DeviceHost, 0, len(s.hostOrder))
	for _, id := range s.hostOrder {
		if s.localSSHCache[id] {
			continue
		}
		if h, ok := s.hosts[id]; ok {
			out = append(out, h)
		}
	}
	return out
}

// filterSelfPointingSSHHosts lazily evaluates IsLocalSSHHost for SSH hosts only
// when device support is active (zero subprocesses while disabled), deduplicating
// any SSH host that resolves directly to this machine so we never open a duplicate
// loopback tunnel to ourselves.
func (s *Service) filterSelfPointingSSHHosts(ctx context.Context) {
	s.mu.RLock()
	var toCheck []*SSHHost
	for _, id := range s.hostOrder {
		if id == kongproto.LocalHostID {
			continue
		}
		if _, known := s.localSSHCache[id]; known {
			continue
		}
		if sh, ok := s.hosts[id].(*SSHHost); ok {
			toCheck = append(toCheck, sh)
		}
	}
	s.mu.RUnlock()
	if len(toCheck) == 0 {
		return
	}
	results := make(map[string]bool, len(toCheck))
	var resMu sync.Mutex
	var wg sync.WaitGroup
	for _, sh := range toCheck {
		wg.Add(1)
		go func(h *SSHHost) {
			defer wg.Done()
			isSelf := IsLocalSSHHost(ctx, h.cfg)
			resMu.Lock()
			results[h.ID()] = isSelf
			resMu.Unlock()
		}(sh)
	}
	wg.Wait()
	s.mu.Lock()
	for id, isSelf := range results {
		s.localSSHCache[id] = isSelf
	}
	s.mu.Unlock()
}

func (s *Service) resolveHost(hostID string) (DeviceHost, error) {
	id := strings.TrimSpace(hostID)
	if id == "" {
		id = kongproto.LocalHostID
	}
	s.mu.RLock()
	h, ok := s.hosts[id]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown device host %q", id)
	}
	return h, nil
}

func (s *Service) setHostStatus(hostID string, entry kongproto.HostStatusEntry) kongproto.ServiceState {
	return s.publish(func(st *kongproto.ServiceState) {
		prev := st.HostStatuses[hostID]
		detail := entry.Detail
		if detail == "" && entry.Status == kongproto.HostStatusReady && (len(prev.IncompletePlatforms) > 0 || prev.AndroidDiscoveryIncomplete) {
			detail = s.discDetails[hostID]
		}
		merged := kongproto.HostStatusEntry{
			Status:                     entry.Status,
			Detail:                     detail,
			AndroidDiscoveryIncomplete: entry.AndroidDiscoveryIncomplete || prev.AndroidDiscoveryIncomplete,
			IncompletePlatforms:        entry.IncompletePlatforms,
		}
		if len(merged.IncompletePlatforms) == 0 && len(prev.IncompletePlatforms) > 0 && entry.Status != kongproto.HostStatusReady {
			merged.IncompletePlatforms = prev.IncompletePlatforms
		}
		if entry.Status == kongproto.HostStatusReady && len(entry.IncompletePlatforms) == 0 && !entry.AndroidDiscoveryIncomplete && entry.Detail == "" {
			merged.AndroidDiscoveryIncomplete = false
			merged.IncompletePlatforms = nil
		}
		st.HostStatuses[hostID] = merged
		if hostID == kongproto.LocalHostID {
			st.HostStatus = merged.Status
			st.HostStatusDetail = merged.Detail
		}
	})
}

func (s *Service) readiness(ctx context.Context, hostID string) (*HostReady, error) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	h, err := s.resolveHost(hostID)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	enabled := s.settings.Enabled
	s.mu.RUnlock()
	if !enabled {
		return nil, fmt.Errorf("%s is unavailable: Device support is off. Enable it in the Device panel before starting device tools.", h.Label())
	}
	ready, err := h.EnsureReady(ctx, func(phase kongproto.HostStatus, detail string) {
		s.setHostStatus(h.ID(), kongproto.HostStatusEntry{Status: phase, Detail: detail})
	})
	if err != nil {
		s.setHostStatus(h.ID(), kongproto.HostStatusEntry{Status: kongproto.HostStatusFailed, Detail: err.Error()})
		return nil, fmt.Errorf("%s is unavailable: %w", h.Label(), err)
	}
	s.mu.RLock()
	curStatus := s.state.HostStatuses[h.ID()].Status
	s.mu.RUnlock()
	if curStatus != kongproto.HostStatusReady {
		s.setHostStatus(h.ID(), kongproto.HostStatusEntry{Status: kongproto.HostStatusReady})
	}
	return ready, nil
}

func (s *Service) readinessIfSupported(ctx context.Context, hostID string) (*HostReady, error) {
	s.mu.RLock()
	enabled := s.settings.Enabled
	s.mu.RUnlock()
	if !enabled {
		return nil, nil
	}
	h, err := s.resolveHost(hostID)
	if err != nil {
		return nil, err
	}
	if h.Kind() == kongproto.HostKindLocal {
		sum := h.Summary(ctx)
		anyAvail := false
		for _, p := range sum.Platforms {
			if p.Available {
				anyAvail = true
				break
			}
		}
		if !anyAvail {
			return nil, nil
		}
	}
	return s.readiness(ctx, h.ID())
}

func (s *Service) agentReadinessIfSupported(ctx context.Context, hostID string) (*HostReady, error) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	s.mu.RLock()
	enabled := s.settings.Enabled
	agentEnabled := s.settings.AgentAccessEnabled
	s.mu.RUnlock()
	if !enabled || !agentEnabled {
		return nil, nil
	}
	h, err := s.resolveHost(hostID)
	if err != nil {
		return nil, err
	}
	if h.Kind() == kongproto.HostKindLocal {
		sum := h.Summary(ctx)
		anyAvail := false
		for _, p := range sum.Platforms {
			if p.Available {
				anyAvail = true
				break
			}
		}
		if !anyAvail {
			return nil, nil
		}
	}
	ready, err := h.EnsureAgentReady(ctx, func(phase kongproto.HostStatus, detail string) {
		s.setHostStatus(h.ID(), kongproto.HostStatusEntry{Status: phase, Detail: detail})
	})
	if err != nil {
		s.setHostStatus(h.ID(), kongproto.HostStatusEntry{Status: kongproto.HostStatusFailed, Detail: err.Error()})
		return nil, fmt.Errorf("%s is unavailable: %w", h.Label(), err)
	}
	summaries := s.collectAllHostSummaries(ctx)
	s.publish(func(st *kongproto.ServiceState) {
		st.Hosts = summaries
		st.HostStatuses[h.ID()] = kongproto.HostStatusEntry{Status: kongproto.HostStatusReady}
		if h.ID() == kongproto.LocalHostID {
			st.HostStatus = kongproto.HostStatusReady
			st.HostStatusDetail = ""
		}
	})
	return ready, nil
}

func (s *Service) collectAllHostSummaries(ctx context.Context) []kongproto.HostSummary {
	hosts := s.allHosts()
	out := make([]kongproto.HostSummary, len(hosts))
	var wg sync.WaitGroup
	for i, h := range hosts {
		wg.Add(1)
		go func(idx int, host DeviceHost) {
			defer wg.Done()
			out[idx] = host.Summary(ctx)
		}(i, h)
	}
	wg.Wait()
	return out
}

func (s *Service) refreshHost(ctx context.Context, ready *HostReady) (kongproto.ServiceState, error) {
	listed, err := ready.Devices.List(ctx)
	if err != nil {
		return s.State(), err
	}
	summaries := s.collectAllHostSummaries(ctx)

	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.mu.RLock()
	enabled := s.settings.Enabled
	s.mu.RUnlock()
	if !enabled {
		return s.State(), nil
	}
	if listed.Detail != "" && (len(listed.IncompletePlatforms) > 0 || listed.AndroidDiscoveryIncomplete) {
		s.mu.Lock()
		s.discDetails[ready.HostID] = listed.Detail
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		delete(s.discDetails, ready.HostID)
		s.mu.Unlock()
	}

	snap := s.publish(func(st *kongproto.ServiceState) {
		st.Hosts = summaries
		if ready.HostID == kongproto.LocalHostID {
			st.HostStatus = kongproto.HostStatusReady
			st.HostStatusDetail = listed.Detail
		}
		kept := make([]kongproto.DeviceSummary, 0, len(st.Devices)+len(listed.Devices))
		for _, d := range st.Devices {
			if d.HostID != ready.HostID || slices.Contains(listed.IncompletePlatforms, d.Platform) {
				kept = append(kept, d)
			}
		}
		for _, d := range listed.Devices {
			if !slices.Contains(listed.IncompletePlatforms, d.Platform) {
				kept = append(kept, kongproto.DeviceSummary{
					HostID:   ready.HostID,
					ID:       d.ID,
					Platform: d.Platform,
					Name:     d.Name,
					Version:  d.Version,
					Booted:   d.Booted,
					Physical: d.Physical,
				})
			}
		}
		st.Devices = kept
		st.HostStatuses[ready.HostID] = kongproto.HostStatusEntry{
			Status:                     kongproto.HostStatusReady,
			Detail:                     listed.Detail,
			AndroidDiscoveryIncomplete: listed.AndroidDiscoveryIncomplete,
			IncompletePlatforms:        listed.IncompletePlatforms,
		}
	})
	return snap, nil
}

func (s *Service) List(ctx context.Context, in kongproto.ListInput) (kongproto.ServiceState, error) {
	if in.InspectOnly {
		return s.Inspect(ctx), nil
	}
	if in.UpdateTool == "hub" || in.UpdateTool == "agent" {
		return s.UpdateTool(ctx, in.UpdateTool)
	}
	if strings.TrimSpace(in.RetryHostID) != "" {
		return s.RetryHost(ctx, strings.TrimSpace(in.RetryHostID))
	}

	s.mu.RLock()
	enabled := s.settings.Enabled
	s.mu.RUnlock()
	if !enabled {
		summaries := s.collectAllHostSummaries(ctx)
		return s.publish(func(st *kongproto.ServiceState) {
			st.Hosts = summaries
		}), nil
	}

	s.filterSelfPointingSSHHosts(ctx)
	hosts := s.allHosts()
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		go func(host DeviceHost) {
			defer wg.Done()
			ready, err := s.readinessIfSupported(ctx, host.ID())
			if err != nil {
				s.setHostStatus(host.ID(), kongproto.HostStatusEntry{Status: kongproto.HostStatusFailed, Detail: err.Error()})
				return
			}
			if ready == nil {
				summaries := s.collectAllHostSummaries(ctx)
				s.publish(func(st *kongproto.ServiceState) {
					st.Hosts = summaries
				})
				return
			}
			if _, rErr := s.refreshHost(ctx, ready); rErr != nil {
				s.setHostStatus(host.ID(), kongproto.HostStatusEntry{Status: kongproto.HostStatusFailed, Detail: rErr.Error()})
			}
		}(h)
	}
	wg.Wait()
	return s.State(), nil
}

func (s *Service) Inspect(ctx context.Context) kongproto.ServiceState {
	s.mu.RLock()
	enabled := s.settings.Enabled
	s.mu.RUnlock()
	if enabled {
		s.filterSelfPointingSSHHosts(ctx)
	}
	hosts := s.allHosts()
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		go func(host DeviceHost) {
			defer wg.Done()
			sum, err := host.Inspect(ctx)
			if err != nil {
				s.publish(func(st *kongproto.ServiceState) {
					for i := range st.Hosts {
						if st.Hosts[i].ID == host.ID() {
							st.Hosts[i].ToolInspectionError = "Cannot check versions. Reconnect the host and check again. Installed tools have not been changed."
						}
					}
				})
				return
			}
			s.publish(func(st *kongproto.ServiceState) {
				replaced := false
				for i := range st.Hosts {
					if st.Hosts[i].ID == host.ID() {
						st.Hosts[i] = sum
						replaced = true
						break
					}
				}
				if !replaced {
					st.Hosts = append(st.Hosts, sum)
				}
			})
		}(h)
	}
	wg.Wait()
	return s.State()
}

func (s *Service) UpdateTool(ctx context.Context, tool string) (kongproto.ServiceState, error) {
	s.lifecycleMu.Lock()
	env := BuildHostEnvironment(s.baseEnvFn(), "", DetectAndroidSDK(s.baseEnvFn()).Root, "")
	if nodePath, err := ResolveNodeExecutable(env); err == nil {
		env = BuildHostEnvironment(s.baseEnvFn(), "", DetectAndroidSDK(s.baseEnvFn()).Root, nodePath)
	}
	var err error
	if tool == "hub" {
		_, err = s.toolchain.EnsureDeviceHub(ctx, env)
	} else {
		_, err = s.toolchain.EnsureAgentDevice(ctx, env)
	}
	s.lifecycleMu.Unlock()
	if err != nil {
		return s.State(), err
	}
	return s.Inspect(ctx), nil
}

func (s *Service) RetryHost(ctx context.Context, hostID string) (kongproto.ServiceState, error) {
	if _, err := s.resolveHost(hostID); err != nil {
		return s.State(), err
	}
	s.mu.RLock()
	enabled := s.settings.Enabled
	s.mu.RUnlock()
	if !enabled {
		return s.State(), nil
	}
	ready, err := s.agentReadinessIfSupported(ctx, hostID)
	if err == nil && ready == nil {
		ready, err = s.readinessIfSupported(ctx, hostID)
	}
	if err != nil {
		s.setHostStatus(hostID, kongproto.HostStatusEntry{Status: kongproto.HostStatusFailed, Detail: err.Error()})
		return s.State(), nil
	}
	if ready != nil {
		if _, rErr := s.refreshHost(ctx, ready); rErr != nil {
			s.setHostStatus(hostID, kongproto.HostStatusEntry{Status: kongproto.HostStatusFailed, Detail: rErr.Error()})
		}
	}
	return s.State(), nil
}
