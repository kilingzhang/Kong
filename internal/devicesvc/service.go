//go:build !ios && !android

package devicesvc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongdb"
)

const deviceSettingsConfigKey = "device_settings"

type persistedSettings struct {
	Enabled             bool            `json:"enabled"`
	AgentAccessEnabled  bool            `json:"agentAccessEnabled"`
	OnboardingCompleted bool            `json:"onboardingCompleted"`
	SSHHosts            []SSHHostConfig `json:"sshHosts,omitempty"`
}

type ServiceOptions struct {
	StateDir      string
	DB            *kongdb.DB
	Logger        *log.Logger
	BaseEnvFunc   func() []string
	OnStateChange func(ServiceState)
}

type Service struct {
	stateDir      string
	db            *kongdb.DB
	logger        *log.Logger
	toolchain     *Toolchain
	baseEnvFn     func() []string
	onStateChange func(ServiceState)

	lifecycleMu   sync.Mutex
	mu            sync.RWMutex
	settings      persistedSettings
	hosts         map[string]DeviceHost
	hostOrder     []string
	state         ServiceState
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
	s.hosts[LocalHostID] = localHost
	s.hostOrder = []string{LocalHostID}
	for _, cfg := range s.settings.SSHHosts {
		s.registerSSHHostLocked(cfg)
	}

	// Prune any orphaned launchers left behind by a prior server run.
	PruneAgentDeviceLaunchers(opts.StateDir, map[string]struct{}{})

	initCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	initHosts := s.collectHostSummariesLocked(initCtx)
	hostStatus := HostStatusDisabled
	if s.settings.Enabled {
		hostStatus = HostStatusIdle
	}
	s.state = ServiceState{
		SupportsHostRetry:      true,
		SupportsToolUpdate:     true,
		SupportsToolInspection: true,
		Hosts:                  initHosts,
		SSHHosts:               cloneSSHHostConfigs(s.settings.SSHHosts),
		HostStatus:             hostStatus,
		HostStatuses:           map[string]HostStatusEntry{},
		Devices:                []DeviceSummary{},
		Sessions:               []DeviceSession{},
		OnboardingCompleted:    s.settings.OnboardingCompleted,
		AgentAccessEnabled:     s.settings.AgentAccessEnabled,
		HubBasePath:            HubRoutePrefix,
		Revision:               1,
	}
	return s, nil
}

func (s *Service) registerSSHHostLocked(cfg SSHHostConfig) {
	c := normalizeSSHHostConfig(cfg)
	h := NewSSHHost(s.stateDir, c, s.logger, func(st HostStatus, detail string) {
		s.setHostStatus(c.ID, HostStatusEntry{Status: st, Detail: detail})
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

func cloneSSHHostConfigs(in []SSHHostConfig) []SSHHostConfig {
	if len(in) == 0 {
		return nil
	}
	out := make([]SSHHostConfig, len(in))
	copy(out, in)
	return out
}

func cloneServiceState(st ServiceState) ServiceState {
	out := st
	out.Hosts = slices.Clone(st.Hosts)
	out.SSHHosts = cloneSSHHostConfigs(st.SSHHosts)
	out.Devices = slices.Clone(st.Devices)
	out.Sessions = slices.Clone(st.Sessions)
	out.BootingDevices = slices.Clone(st.BootingDevices)
	out.HostStatuses = make(map[string]HostStatusEntry, len(st.HostStatuses))
	for k, v := range st.HostStatuses {
		v.IncompletePlatforms = slices.Clone(v.IncompletePlatforms)
		out.HostStatuses[k] = v
	}
	return out
}

func (s *Service) State() ServiceState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneServiceState(s.state)
}

func (s *Service) AgentAccessEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.Enabled && s.settings.AgentAccessEnabled
}

func (s *Service) publish(fn func(st *ServiceState)) ServiceState {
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

func (s *Service) pruneLaunchers(sessions []DeviceSession) {
	live := make(map[string]struct{}, len(sessions))
	for _, sess := range sessions {
		live[AgentDeviceSessionName(sess.ThreadID, sess.HostID, sess.DeviceID)] = struct{}{}
	}
	PruneAgentDeviceLaunchers(s.stateDir, live)
}

func (s *Service) collectHostSummariesLocked(ctx context.Context) []HostSummary {
	out := make([]HostSummary, 0, len(s.hostOrder))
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
		if id == LocalHostID {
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
		id = LocalHostID
	}
	s.mu.RLock()
	h, ok := s.hosts[id]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown device host %q", id)
	}
	return h, nil
}

func (s *Service) setHostStatus(hostID string, entry HostStatusEntry) ServiceState {
	return s.publish(func(st *ServiceState) {
		prev := st.HostStatuses[hostID]
		detail := entry.Detail
		if detail == "" && entry.Status == HostStatusReady && (len(prev.IncompletePlatforms) > 0 || prev.AndroidDiscoveryIncomplete) {
			detail = s.discDetails[hostID]
		}
		merged := HostStatusEntry{
			Status:                     entry.Status,
			Detail:                     detail,
			AndroidDiscoveryIncomplete: entry.AndroidDiscoveryIncomplete || prev.AndroidDiscoveryIncomplete,
			IncompletePlatforms:        entry.IncompletePlatforms,
		}
		if len(merged.IncompletePlatforms) == 0 && len(prev.IncompletePlatforms) > 0 && entry.Status != HostStatusReady {
			merged.IncompletePlatforms = prev.IncompletePlatforms
		}
		if entry.Status == HostStatusReady && len(entry.IncompletePlatforms) == 0 && !entry.AndroidDiscoveryIncomplete && entry.Detail == "" {
			merged.AndroidDiscoveryIncomplete = false
			merged.IncompletePlatforms = nil
		}
		st.HostStatuses[hostID] = merged
		if hostID == LocalHostID {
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
	ready, err := h.EnsureReady(ctx, func(phase HostStatus, detail string) {
		s.setHostStatus(h.ID(), HostStatusEntry{Status: phase, Detail: detail})
	})
	if err != nil {
		s.setHostStatus(h.ID(), HostStatusEntry{Status: HostStatusFailed, Detail: err.Error()})
		return nil, fmt.Errorf("%s is unavailable: %w", h.Label(), err)
	}
	s.mu.RLock()
	curStatus := s.state.HostStatuses[h.ID()].Status
	s.mu.RUnlock()
	if curStatus != HostStatusReady {
		s.setHostStatus(h.ID(), HostStatusEntry{Status: HostStatusReady})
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
	if h.Kind() == HostKindLocal {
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
	if h.Kind() == HostKindLocal {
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
	ready, err := h.EnsureAgentReady(ctx, func(phase HostStatus, detail string) {
		s.setHostStatus(h.ID(), HostStatusEntry{Status: phase, Detail: detail})
	})
	if err != nil {
		s.setHostStatus(h.ID(), HostStatusEntry{Status: HostStatusFailed, Detail: err.Error()})
		return nil, fmt.Errorf("%s is unavailable: %w", h.Label(), err)
	}
	summaries := s.collectAllHostSummaries(ctx)
	s.publish(func(st *ServiceState) {
		st.Hosts = summaries
		st.HostStatuses[h.ID()] = HostStatusEntry{Status: HostStatusReady}
		if h.ID() == LocalHostID {
			st.HostStatus = HostStatusReady
			st.HostStatusDetail = ""
		}
	})
	return ready, nil
}

func (s *Service) collectAllHostSummaries(ctx context.Context) []HostSummary {
	hosts := s.allHosts()
	out := make([]HostSummary, len(hosts))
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

func (s *Service) refreshHost(ctx context.Context, ready *HostReady) (ServiceState, error) {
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

	snap := s.publish(func(st *ServiceState) {
		st.Hosts = summaries
		if ready.HostID == LocalHostID {
			st.HostStatus = HostStatusReady
			st.HostStatusDetail = listed.Detail
		}
		kept := make([]DeviceSummary, 0, len(st.Devices)+len(listed.Devices))
		for _, d := range st.Devices {
			if d.HostID != ready.HostID || slices.Contains(listed.IncompletePlatforms, d.Platform) {
				kept = append(kept, d)
			}
		}
		for _, d := range listed.Devices {
			if !slices.Contains(listed.IncompletePlatforms, d.Platform) {
				kept = append(kept, DeviceSummary{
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
		st.HostStatuses[ready.HostID] = HostStatusEntry{
			Status:                     HostStatusReady,
			Detail:                     listed.Detail,
			AndroidDiscoveryIncomplete: listed.AndroidDiscoveryIncomplete,
			IncompletePlatforms:        listed.IncompletePlatforms,
		}
	})
	return snap, nil
}

func (s *Service) List(ctx context.Context, in ListInput) (ServiceState, error) {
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
		return s.publish(func(st *ServiceState) {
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
				s.setHostStatus(host.ID(), HostStatusEntry{Status: HostStatusFailed, Detail: err.Error()})
				return
			}
			if ready == nil {
				summaries := s.collectAllHostSummaries(ctx)
				s.publish(func(st *ServiceState) {
					st.Hosts = summaries
				})
				return
			}
			if _, rErr := s.refreshHost(ctx, ready); rErr != nil {
				s.setHostStatus(host.ID(), HostStatusEntry{Status: HostStatusFailed, Detail: rErr.Error()})
			}
		}(h)
	}
	wg.Wait()
	return s.State(), nil
}

func (s *Service) Inspect(ctx context.Context) ServiceState {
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
				s.publish(func(st *ServiceState) {
					for i := range st.Hosts {
						if st.Hosts[i].ID == host.ID() {
							st.Hosts[i].ToolInspectionError = "Cannot check versions. Reconnect the host and check again. Installed tools have not been changed."
						}
					}
				})
				return
			}
			s.publish(func(st *ServiceState) {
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

func (s *Service) UpdateTool(ctx context.Context, tool string) (ServiceState, error) {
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

func (s *Service) RetryHost(ctx context.Context, hostID string) (ServiceState, error) {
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
		s.setHostStatus(hostID, HostStatusEntry{Status: HostStatusFailed, Detail: err.Error()})
		return s.State(), nil
	}
	if ready != nil {
		if _, rErr := s.refreshHost(ctx, ready); rErr != nil {
			s.setHostStatus(hostID, HostStatusEntry{Status: HostStatusFailed, Detail: rErr.Error()})
		}
	}
	return s.State(), nil
}

func (s *Service) Configure(ctx context.Context, in ConfigureInput) (ServiceState, error) {
	s.lifecycleMu.Lock()
	s.mu.Lock()
	nextEnabled := s.settings.Enabled
	if in.Enabled != nil {
		nextEnabled = *in.Enabled
	}
	nextAgent := s.settings.AgentAccessEnabled
	if in.AgentAccessEnabled != nil {
		nextAgent = *in.AgentAccessEnabled
	}
	if !nextEnabled {
		nextAgent = false
	}
	nextOnboard := s.settings.OnboardingCompleted
	if in.OnboardingCompleted != nil {
		nextOnboard = *in.OnboardingCompleted
	}
	s.settings.Enabled = nextEnabled
	s.settings.AgentAccessEnabled = nextAgent
	s.settings.OnboardingCompleted = nextOnboard
	saveErr := s.saveSettingsLocked()
	s.mu.Unlock()

	if saveErr != nil {
		s.lifecycleMu.Unlock()
		return s.State(), fmt.Errorf("saving device settings: %w", saveErr)
	}

	hosts := s.allHosts()
	if !nextEnabled {
		for _, h := range hosts {
			h.Stop(ctx)
		}
	} else if in.AgentAccessEnabled != nil && !*in.AgentAccessEnabled {
		for _, h := range hosts {
			h.StopAgent(ctx)
		}
	}

	s.publish(func(st *ServiceState) {
		if nextEnabled {
			if st.HostStatus == HostStatusDisabled {
				st.HostStatus = HostStatusIdle
			}
		} else {
			st.HostStatus = HostStatusDisabled
			st.HostStatusDetail = ""
			st.HostStatuses = map[string]HostStatusEntry{}
			st.Devices = []DeviceSummary{}
			st.Sessions = []DeviceSession{}
			st.BootingDevices = nil
		}
		st.AgentAccessEnabled = nextAgent
		st.OnboardingCompleted = nextOnboard
	})
	s.lifecycleMu.Unlock()

	if nextEnabled && nextAgent && in.AgentAccessEnabled != nil && *in.AgentAccessEnabled {
		if _, err := s.agentReadinessIfSupported(ctx, LocalHostID); err != nil {
			return s.State(), err
		}
	}
	return s.List(ctx, ListInput{})
}

func (s *Service) findDevice(hostID, deviceID string) (DeviceSummary, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.state.Devices {
		if d.HostID == hostID && d.ID == deviceID {
			return d, true
		}
	}
	return DeviceSummary{}, false
}

func (s *Service) Open(ctx context.Context, in OpenInput) (DeviceSession, error) {
	h, err := s.resolveHost(in.HostID)
	if err != nil {
		return DeviceSession{}, err
	}
	avail := h.PlatformAvailability(ctx, in.Platform)
	if !avail.Available {
		return DeviceSession{}, fmt.Errorf("%s devices are unavailable on %s: %s", in.Platform, h.Label(), avail.Reason)
	}
	ready, err := s.readiness(ctx, h.ID())
	if err != nil {
		return DeviceSession{}, err
	}
	if _, err := s.refreshHost(ctx, ready); err != nil {
		return DeviceSession{}, err
	}
	dev, ok := s.findDevice(h.ID(), in.DeviceID)
	if !ok {
		return DeviceSession{}, fmt.Errorf("device %s was not found on %s", in.DeviceID, h.Label())
	}
	if dev.Platform == PlatformAndroid && !dev.Physical {
		if err := CheckAndroidFFmpegLibx264(ctx, ready.NodePath, ready.Run); err != nil {
			return DeviceSession{}, err
		}
	}

	shouldBoot := in.Boot == nil || *in.Boot
	if !dev.Booted && shouldBoot {
		bootEntry := BootingDevice{DeviceSummary: dev, ThreadID: in.ThreadID}
		s.publish(func(st *ServiceState) {
			filtered := st.BootingDevices[:0]
			for _, b := range st.BootingDevices {
				if b.HostID != bootEntry.HostID || b.ID != bootEntry.ID {
					filtered = append(filtered, b)
				}
			}
			st.BootingDevices = append(filtered, bootEntry)
		})
		bootedID, bootErr := ready.Devices.Boot(ctx, HostDevice{
			ID:       dev.ID,
			Name:     dev.Name,
			Version:  dev.Version,
			Platform: dev.Platform,
			Booted:   dev.Booted,
			Physical: dev.Physical,
		})
		s.publish(func(st *ServiceState) {
			filtered := st.BootingDevices[:0]
			for _, b := range st.BootingDevices {
				if b.HostID != bootEntry.HostID || b.ID != bootEntry.ID {
					filtered = append(filtered, b)
				}
			}
			st.BootingDevices = filtered
		})
		if bootErr != nil {
			return DeviceSession{}, bootErr
		}
		if _, err := s.refreshHost(ctx, ready); err != nil {
			return DeviceSession{}, err
		}
		if updated, found := s.findDevice(h.ID(), bootedID); found {
			dev = updated
		} else if updated, found := s.findDevice(h.ID(), dev.ID); found {
			dev = updated
		} else {
			return DeviceSession{}, fmt.Errorf("device %s was not found after boot", bootedID)
		}
	} else if dev.Booted {
		if err := ready.Devices.Attach(ctx, HostDevice{
			ID:       dev.ID,
			Name:     dev.Name,
			Version:  dev.Version,
			Platform: dev.Platform,
			Booted:   dev.Booted,
			Physical: dev.Physical,
		}); err != nil {
			return DeviceSession{}, err
		}
	}

	sess := DeviceSession{
		ThreadID:      in.ThreadID,
		HostID:        h.ID(),
		DeviceID:      dev.ID,
		Platform:      dev.Platform,
		OpenedAt:      time.Now().UTC().Format(time.RFC3339Nano),
		OpenedByAgent: in.OpenedByAgent,
	}
	s.lifecycleMu.Lock()
	s.mu.RLock()
	enabled := s.settings.Enabled
	s.mu.RUnlock()
	if !enabled {
		s.lifecycleMu.Unlock()
		return DeviceSession{}, errors.New("device support was turned off while opening the device")
	}
	s.publish(func(st *ServiceState) {
		kept := make([]DeviceSession, 0, len(st.Sessions)+1)
		for _, ex := range st.Sessions {
			if ex.ThreadID == sess.ThreadID && ex.HostID == sess.HostID && ex.DeviceID == sess.DeviceID {
				continue
			}
			kept = append(kept, ex)
		}
		st.Sessions = append(kept, sess)
	})
	s.lifecycleMu.Unlock()
	return sess, nil
}

func (s *Service) Close(ctx context.Context, in CloseInput) error {
	s.lifecycleMu.Lock()
	st := s.State()
	var closing []DeviceSession
	for _, sess := range st.Sessions {
		if sess.ThreadID != in.ThreadID {
			continue
		}
		if in.HostID != "" && sess.HostID != in.HostID {
			continue
		}
		if in.DeviceID != "" && sess.DeviceID != in.DeviceID {
			continue
		}
		closing = append(closing, sess)
	}
	ending := closing
	if in.Shutdown {
		ending = nil
		for _, sess := range st.Sessions {
			for _, c := range closing {
				if sess.HostID == c.HostID && sess.DeviceID == c.DeviceID {
					ending = append(ending, sess)
					break
				}
			}
		}
	}
	for _, sess := range ending {
		if h, err := s.resolveHost(sess.HostID); err == nil {
			if ready := h.Current(); ready != nil && ready.ReleaseAgentSession != nil {
				_ = ready.ReleaseAgentSession(ctx, AgentDeviceSessionName(sess.ThreadID, sess.HostID, sess.DeviceID))
			}
		}
	}
	if in.Shutdown {
		for _, sess := range closing {
			h, err := s.resolveHost(sess.HostID)
			if err != nil {
				s.lifecycleMu.Unlock()
				return err
			}
			ready := h.Current()
			if ready == nil {
				s.lifecycleMu.Unlock()
				return fmt.Errorf("device host %s is not running", h.Label())
			}
			if err := ready.Devices.Shutdown(ctx, sess.DeviceID, sess.Platform); err != nil {
				s.lifecycleMu.Unlock()
				return err
			}
		}
	}
	s.publish(func(cur *ServiceState) {
		kept := make([]DeviceSession, 0, len(cur.Sessions))
		for _, sess := range cur.Sessions {
			removed := false
			for _, e := range ending {
				if sess.ThreadID == e.ThreadID && sess.HostID == e.HostID && sess.DeviceID == e.DeviceID {
					removed = true
					break
				}
			}
			if !removed {
				kept = append(kept, sess)
			}
		}
		cur.Sessions = kept
		if in.Shutdown {
			for i := range cur.Devices {
				for _, c := range closing {
					if cur.Devices[i].HostID == c.HostID && cur.Devices[i].ID == c.DeviceID {
						cur.Devices[i].Booted = false
					}
				}
			}
		}
	})
	s.lifecycleMu.Unlock()

	if in.Shutdown {
		for _, sess := range closing {
			if h, err := s.resolveHost(sess.HostID); err == nil {
				if ready := h.Current(); ready != nil {
					_, _ = s.refreshHost(ctx, ready)
				}
			}
		}
	}
	return nil
}

func (s *Service) Shutdown(ctx context.Context, in ShutdownInput) error {
	h, err := s.resolveHost(in.HostID)
	if err != nil {
		return err
	}
	s.publish(func(cur *ServiceState) {
		kept := make([]DeviceSession, 0, len(cur.Sessions))
		for _, sess := range cur.Sessions {
			if sess.HostID == h.ID() && sess.DeviceID == in.DeviceID {
				continue
			}
			kept = append(kept, sess)
		}
		cur.Sessions = kept
	})
	ready, err := s.readiness(ctx, h.ID())
	if err != nil {
		return err
	}
	if err := ready.Devices.Shutdown(ctx, in.DeviceID, in.Platform); err != nil {
		return err
	}
	s.publish(func(cur *ServiceState) {
		for i := range cur.Devices {
			if cur.Devices[i].HostID == h.ID() && cur.Devices[i].ID == in.DeviceID {
				cur.Devices[i].Booted = false
			}
		}
	})
	_, _ = s.refreshHost(ctx, ready)
	return nil
}

func (s *Service) resolveDevice(ctx context.Context, hostID, deviceID string) (*HostReady, DeviceSummary, error) {
	h, err := s.resolveHost(hostID)
	if err != nil {
		return nil, DeviceSummary{}, err
	}
	ready, err := s.readiness(ctx, h.ID())
	if err != nil {
		return nil, DeviceSummary{}, err
	}
	dev, ok := s.findDevice(h.ID(), deviceID)
	if !ok {
		if _, rErr := s.refreshHost(ctx, ready); rErr == nil {
			dev, ok = s.findDevice(h.ID(), deviceID)
		}
	}
	if !ok {
		return nil, DeviceSummary{}, fmt.Errorf("device %s was not found on %s", deviceID, h.Label())
	}
	return ready, dev, nil
}

func (s *Service) Detail(ctx context.Context, in DetailInput) (DeviceDetail, error) {
	ready, dev, err := s.resolveDevice(ctx, in.HostID, in.DeviceID)
	if err != nil {
		return DeviceDetail{}, err
	}
	settings, fg := ReadDeviceDetail(ctx, ready, dev.Platform, dev.ID)
	return DeviceDetail{
		HostID:        ready.HostID,
		DeviceID:      dev.ID,
		Settings:      settings,
		ForegroundApp: fg,
		ReadAt:        time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *Service) Action(ctx context.Context, in ActionInput) (DeviceDetail, error) {
	ready, dev, err := s.resolveDevice(ctx, in.HostID, in.DeviceID)
	if err != nil {
		return DeviceDetail{}, err
	}
	if err := RunDeviceAction(ctx, ready, dev.Platform, in); err != nil {
		return DeviceDetail{}, err
	}
	return s.Detail(ctx, DetailInput{HostID: ready.HostID, DeviceID: dev.ID})
}

func (s *Service) ScreenshotRaw(ctx context.Context, in ScreenshotInput) (DeviceSummary, []byte, int, int, error) {
	ready, dev, err := s.resolveDevice(ctx, in.HostID, in.DeviceID)
	if err != nil {
		return DeviceSummary{}, nil, 0, 0, err
	}
	raw, err := ready.Devices.Screenshot(ctx, HostDevice{
		ID:       dev.ID,
		Name:     dev.Name,
		Version:  dev.Version,
		Platform: dev.Platform,
		Booted:   dev.Booted,
		Physical: dev.Physical,
	})
	if err != nil {
		return DeviceSummary{}, nil, 0, 0, err
	}
	pngBytes, w, h, ok := ExtractPNG(raw)
	if !ok {
		return DeviceSummary{}, nil, 0, 0, fmt.Errorf("hub returned %d bytes without a complete PNG", len(raw))
	}
	return dev, pngBytes, w, h, nil
}

func (s *Service) Screenshot(ctx context.Context, in ScreenshotInput) (ScreenshotOutput, error) {
	dev, pngBytes, w, h, err := s.ScreenshotRaw(ctx, in)
	if err != nil {
		return ScreenshotOutput{}, err
	}
	return ScreenshotOutput{
		Device:   dev,
		MimeType: "image/png",
		Data:     base64.StdEncoding.EncodeToString(pngBytes),
		Width:    w,
		Height:   h,
	}, nil
}

// AgentOpen boots/opens a device for an agent session and returns a bound agent-device launcher & quickStart.
func (s *Service) AgentOpen(ctx context.Context, threadID, hostID, deviceID string, platform Platform) (AgentOpenResult, error) {
	st, err := s.List(ctx, ListInput{})
	if err != nil {
		return AgentOpenResult{}, err
	}
	if st.HostStatus == HostStatusDisabled {
		return AgentOpenResult{}, errors.New("Device support is off. Ask the user to enable it in the Device panel.")
	}
	if !s.AgentAccessEnabled() {
		return AgentOpenResult{}, errors.New("Agent device access is turned off. Ask the user to enable Agent device access in Settings → Integrations → Mobile Devices.")
	}
	resolvedHostID := s.resolveHostIDOrLabel(st.Hosts, hostID)
	target, err := s.pickAgentDevice(st, resolvedHostID, deviceID, platform)
	if err != nil {
		return AgentOpenResult{}, err
	}
	ready, err := s.agentReadinessIfSupported(ctx, target.HostID)
	if err != nil {
		return AgentOpenResult{}, err
	}
	if ready == nil || ready.AgentDevice == nil {
		return AgentOpenResult{}, errors.New("Agent device access requires enabled device support, agent access, and an available simulator platform on this host.")
	}
	sess, err := s.Open(ctx, OpenInput{
		ThreadID:      threadID,
		HostID:        target.HostID,
		DeviceID:      target.ID,
		Platform:      target.Platform,
		OpenedByAgent: true,
	})
	if err != nil {
		return AgentOpenResult{}, err
	}
	dev, ok := s.findDevice(sess.HostID, sess.DeviceID)
	if !ok {
		dev = target
		dev.ID = sess.DeviceID
		dev.Booted = true
	}

	// Ensure agent-device config & local CLI entry point exist.
	cfgPath := AgentDeviceConfigPath(s.stateDir, sess.HostID)
	if err := WriteAgentDeviceConfig(cfgPath, *ready.AgentDevice); err != nil {
		return AgentOpenResult{}, fmt.Errorf("writing agent-device config: %w", err)
	}
	localEnv := BuildHostEnvironment(s.baseEnvFn(), "", "", "")
	localNode, err := ResolveNodeExecutable(localEnv)
	if err != nil {
		return AgentOpenResult{}, err
	}
	localEnv = BuildHostEnvironment(s.baseEnvFn(), "", "", localNode)
	agentTool, err := s.toolchain.EnsureAgentDevice(ctx, localEnv)
	if err != nil {
		return AgentOpenResult{}, err
	}
	sessionName := AgentDeviceSessionName(threadID, sess.HostID, sess.DeviceID)
	targetArgs := append(AgentDeviceTargetArgs(dev), "--config", cfgPath, "--session", sessionName)
	launcherCmd, err := BindAgentDeviceLauncher(s.stateDir, localNode, agentTool.EntryPath, sessionName, targetArgs)
	if err != nil {
		return AgentOpenResult{}, fmt.Errorf("binding agent-device launcher: %w", err)
	}
	return AgentOpenResult{
		Device: dev,
		AgentDevice: AgentDeviceCLIInfo{
			Command:    launcherCmd,
			TargetArgs: targetArgs,
			Session:    sessionName,
		},
		QuickStart: AgentDeviceQuickStart(dev, launcherCmd),
	}, nil
}

func (s *Service) resolveHostIDOrLabel(hosts []HostSummary, selector string) string {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return ""
	}
	for _, h := range hosts {
		if h.ID == sel {
			return h.ID
		}
	}
	for _, h := range hosts {
		if strings.EqualFold(h.Label, sel) {
			return h.ID
		}
	}
	return sel
}

func (s *Service) pickAgentDevice(st ServiceState, hostID, deviceID string, platform Platform) (DeviceSummary, error) {
	if strings.TrimSpace(deviceID) != "" {
		var matches []DeviceSummary
		for _, d := range st.Devices {
			if d.ID == deviceID && (hostID == "" || d.HostID == hostID) {
				matches = append(matches, d)
			}
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return DeviceSummary{}, fmt.Errorf("device %s exists on multiple hosts; pass hostId", deviceID)
		}
		return DeviceSummary{}, fmt.Errorf("no device %s found. Call device_list for current ids", deviceID)
	}
	targetHost := hostID
	if targetHost == "" {
		targetHost = LocalHostID
	}
	var cands []DeviceSummary
	platforms := map[Platform]struct{}{}
	for _, d := range st.Devices {
		if d.HostID != targetHost {
			continue
		}
		if platform != "" && d.Platform != platform {
			continue
		}
		cands = append(cands, d)
		platforms[d.Platform] = struct{}{}
	}
	if len(cands) == 0 {
		if entry, ok := st.HostStatuses[targetHost]; ok && entry.Status == HostStatusFailed && entry.Detail != "" {
			return DeviceSummary{}, errors.New(entry.Detail)
		}
		return DeviceSummary{}, errors.New("No simulators or emulators were found. Call device_list to see why.")
	}
	if platform == "" && len(platforms) > 1 {
		return DeviceSummary{}, errors.New("Both iOS and Android devices are available; pass platform or deviceId.")
	}
	for _, d := range cands {
		if d.Booted {
			return d, nil
		}
	}
	return cands[0], nil
}

func (s *Service) SessionsForThread(threadID string) []DeviceSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []DeviceSession
	for _, sess := range s.state.Sessions {
		if sess.ThreadID == threadID {
			out = append(out, sess)
		}
	}
	return out
}

func (s *Service) CurrentReadiness(hostID string) *HostReady {
	h, err := s.resolveHost(hostID)
	if err != nil {
		return nil
	}
	return h.Current()
}

func (s *Service) TestSSHHost(ctx context.Context, cfg SSHHostConfig) (HostSummary, error) {
	c := normalizeSSHHostConfig(cfg)
	if err := ValidateSSHHostConfig(c); err != nil {
		return HostSummary{}, err
	}
	return ProbeSSHHost(ctx, s.stateDir, c)
}

func (s *Service) SaveSSHHosts(ctx context.Context, cfgs []SSHHostConfig) (ServiceState, error) {
	seen := map[string]struct{}{}
	cleaned := make([]SSHHostConfig, 0, len(cfgs))
	for _, raw := range cfgs {
		c := normalizeSSHHostConfig(raw)
		if err := ValidateSSHHostConfig(c); err != nil {
			return s.State(), err
		}
		if _, dup := seen[c.ID]; dup {
			return s.State(), fmt.Errorf("duplicate SSH host id %q", c.ID)
		}
		seen[c.ID] = struct{}{}
		cleaned = append(cleaned, c)
	}

	s.lifecycleMu.Lock()
	var removed []DeviceHost
	s.mu.Lock()
	for id, h := range s.hosts {
		if id == LocalHostID {
			continue
		}
		if _, stillPresent := seen[id]; !stillPresent {
			removed = append(removed, h)
			delete(s.hosts, id)
		}
	}
	s.hostOrder = []string{LocalHostID}
	for id := range s.localSSHCache {
		if _, stillPresent := seen[id]; !stillPresent {
			delete(s.localSSHCache, id)
		}
	}
	for _, c := range cleaned {
		if existing, ok := s.hosts[c.ID]; ok {
			// Replace if config changed.
			if sh, okSSH := existing.(*SSHHost); okSSH && sh.cfg != c {
				removed = append(removed, existing)
				delete(s.hosts, c.ID)
				delete(s.localSSHCache, c.ID)
				s.registerSSHHostLocked(c)
			} else {
				s.hostOrder = append(s.hostOrder, c.ID)
			}
		} else {
			delete(s.localSSHCache, c.ID)
			s.registerSSHHostLocked(c)
		}
	}
	s.settings.SSHHosts = cleaned
	saveErr := s.saveSettingsLocked()
	s.mu.Unlock()
	s.lifecycleMu.Unlock()

	if saveErr != nil {
		return s.State(), saveErr
	}
	for _, h := range removed {
		h.Stop(ctx)
	}
	summaries := s.collectAllHostSummaries(ctx)
	s.publish(func(st *ServiceState) {
		st.Hosts = summaries
		st.SSHHosts = cloneSSHHostConfigs(cleaned)
		// Drop sessions & devices belonging to removed hosts.
		keptDevs := st.Devices[:0]
		for _, d := range st.Devices {
			if d.HostID == LocalHostID {
				keptDevs = append(keptDevs, d)
			} else if _, ok := seen[d.HostID]; ok {
				keptDevs = append(keptDevs, d)
			}
		}
		st.Devices = keptDevs
		keptSess := st.Sessions[:0]
		for _, sess := range st.Sessions {
			if sess.HostID == LocalHostID {
				keptSess = append(keptSess, sess)
			} else if _, ok := seen[sess.HostID]; ok {
				keptSess = append(keptSess, sess)
			}
		}
		st.Sessions = keptSess
		for k := range st.HostStatuses {
			if k != LocalHostID {
				if _, ok := seen[k]; !ok {
					delete(st.HostStatuses, k)
				}
			}
		}
	})
	if s.State().HostStatus != HostStatusDisabled {
		return s.List(ctx, ListInput{})
	}
	return s.State(), nil
}

func (s *Service) CloseAll(ctx context.Context) {
	for _, h := range s.allHosts() {
		h.Stop(ctx)
	}
}
