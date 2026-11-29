//go:build !ios && !android

package devicesvc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"strings"
	"time"
)

func (s *Service) Configure(ctx context.Context, in kongproto.ConfigureInput) (kongproto.ServiceState, error) {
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

	s.publish(func(st *kongproto.ServiceState) {
		if nextEnabled {
			if st.HostStatus == kongproto.HostStatusDisabled {
				st.HostStatus = kongproto.HostStatusIdle
			}
		} else {
			st.HostStatus = kongproto.HostStatusDisabled
			st.HostStatusDetail = ""
			st.HostStatuses = map[string]kongproto.HostStatusEntry{}
			st.Devices = []kongproto.DeviceSummary{}
			st.Sessions = []kongproto.DeviceSession{}
			st.BootingDevices = nil
		}
		st.AgentAccessEnabled = nextAgent
		st.OnboardingCompleted = nextOnboard
	})
	s.lifecycleMu.Unlock()

	if nextEnabled && nextAgent && in.AgentAccessEnabled != nil && *in.AgentAccessEnabled {
		if _, err := s.agentReadinessIfSupported(ctx, kongproto.LocalHostID); err != nil {
			return s.State(), err
		}
	}
	return s.List(ctx, kongproto.ListInput{})
}

func (s *Service) findDevice(hostID, deviceID string) (kongproto.DeviceSummary, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.state.Devices {
		if d.HostID == hostID && d.ID == deviceID {
			return d, true
		}
	}
	return kongproto.DeviceSummary{}, false
}

func (s *Service) Open(ctx context.Context, in kongproto.OpenInput) (kongproto.DeviceSession, error) {
	h, err := s.resolveHost(in.HostID)
	if err != nil {
		return kongproto.DeviceSession{}, err
	}
	avail := h.PlatformAvailability(ctx, in.Platform)
	if !avail.Available {
		return kongproto.DeviceSession{}, fmt.Errorf("%s devices are unavailable on %s: %s", in.Platform, h.Label(), avail.Reason)
	}
	ready, err := s.readiness(ctx, h.ID())
	if err != nil {
		return kongproto.DeviceSession{}, err
	}
	if _, err := s.refreshHost(ctx, ready); err != nil {
		return kongproto.DeviceSession{}, err
	}
	dev, ok := s.findDevice(h.ID(), in.DeviceID)
	if !ok {
		return kongproto.DeviceSession{}, fmt.Errorf("device %s was not found on %s", in.DeviceID, h.Label())
	}
	if dev.Platform == kongproto.PlatformAndroid && !dev.Physical {
		if err := CheckAndroidFFmpegLibx264(ctx, ready.NodePath, ready.Run); err != nil {
			return kongproto.DeviceSession{}, err
		}
	}

	shouldBoot := in.Boot == nil || *in.Boot
	if !dev.Booted && shouldBoot {
		bootEntry := kongproto.BootingDevice{DeviceSummary: dev, ThreadID: in.ThreadID}
		s.publish(func(st *kongproto.ServiceState) {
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
		s.publish(func(st *kongproto.ServiceState) {
			filtered := st.BootingDevices[:0]
			for _, b := range st.BootingDevices {
				if b.HostID != bootEntry.HostID || b.ID != bootEntry.ID {
					filtered = append(filtered, b)
				}
			}
			st.BootingDevices = filtered
		})
		if bootErr != nil {
			return kongproto.DeviceSession{}, bootErr
		}
		if _, err := s.refreshHost(ctx, ready); err != nil {
			return kongproto.DeviceSession{}, err
		}
		if updated, found := s.findDevice(h.ID(), bootedID); found {
			dev = updated
		} else if updated, found := s.findDevice(h.ID(), dev.ID); found {
			dev = updated
		} else {
			return kongproto.DeviceSession{}, fmt.Errorf("device %s was not found after boot", bootedID)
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
			return kongproto.DeviceSession{}, err
		}
	}

	sess := kongproto.DeviceSession{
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
		return kongproto.DeviceSession{}, errors.New("device support was turned off while opening the device")
	}
	s.publish(func(st *kongproto.ServiceState) {
		kept := make([]kongproto.DeviceSession, 0, len(st.Sessions)+1)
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

func (s *Service) Close(ctx context.Context, in kongproto.CloseInput) error {
	s.lifecycleMu.Lock()
	st := s.State()
	var closing []kongproto.DeviceSession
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
	s.publish(func(cur *kongproto.ServiceState) {
		kept := make([]kongproto.DeviceSession, 0, len(cur.Sessions))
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

func (s *Service) Shutdown(ctx context.Context, in kongproto.ShutdownInput) error {
	h, err := s.resolveHost(in.HostID)
	if err != nil {
		return err
	}
	s.publish(func(cur *kongproto.ServiceState) {
		kept := make([]kongproto.DeviceSession, 0, len(cur.Sessions))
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
	s.publish(func(cur *kongproto.ServiceState) {
		for i := range cur.Devices {
			if cur.Devices[i].HostID == h.ID() && cur.Devices[i].ID == in.DeviceID {
				cur.Devices[i].Booted = false
			}
		}
	})
	_, _ = s.refreshHost(ctx, ready)
	return nil
}

func (s *Service) resolveDevice(ctx context.Context, hostID, deviceID string) (*HostReady, kongproto.DeviceSummary, error) {
	h, err := s.resolveHost(hostID)
	if err != nil {
		return nil, kongproto.DeviceSummary{}, err
	}
	ready, err := s.readiness(ctx, h.ID())
	if err != nil {
		return nil, kongproto.DeviceSummary{}, err
	}
	dev, ok := s.findDevice(h.ID(), deviceID)
	if !ok {
		if _, rErr := s.refreshHost(ctx, ready); rErr == nil {
			dev, ok = s.findDevice(h.ID(), deviceID)
		}
	}
	if !ok {
		return nil, kongproto.DeviceSummary{}, fmt.Errorf("device %s was not found on %s", deviceID, h.Label())
	}
	return ready, dev, nil
}

func (s *Service) Detail(ctx context.Context, in kongproto.DetailInput) (kongproto.DeviceDetail, error) {
	ready, dev, err := s.resolveDevice(ctx, in.HostID, in.DeviceID)
	if err != nil {
		return kongproto.DeviceDetail{}, err
	}
	settings, fg := ReadDeviceDetail(ctx, ready, dev.Platform, dev.ID)
	return kongproto.DeviceDetail{
		HostID:        ready.HostID,
		DeviceID:      dev.ID,
		Settings:      settings,
		ForegroundApp: fg,
		ReadAt:        time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *Service) Action(ctx context.Context, in kongproto.ActionInput) (kongproto.DeviceDetail, error) {
	ready, dev, err := s.resolveDevice(ctx, in.HostID, in.DeviceID)
	if err != nil {
		return kongproto.DeviceDetail{}, err
	}
	if err := RunDeviceAction(ctx, ready, dev.Platform, in); err != nil {
		return kongproto.DeviceDetail{}, err
	}
	return s.Detail(ctx, kongproto.DetailInput{HostID: ready.HostID, DeviceID: dev.ID})
}

func (s *Service) ScreenshotRaw(ctx context.Context, in kongproto.ScreenshotInput) (kongproto.DeviceSummary, []byte, int, int, error) {
	ready, dev, err := s.resolveDevice(ctx, in.HostID, in.DeviceID)
	if err != nil {
		return kongproto.DeviceSummary{}, nil, 0, 0, err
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
		return kongproto.DeviceSummary{}, nil, 0, 0, err
	}
	pngBytes, w, h, ok := ExtractPNG(raw)
	if !ok {
		return kongproto.DeviceSummary{}, nil, 0, 0, fmt.Errorf("hub returned %d bytes without a complete PNG", len(raw))
	}
	return dev, pngBytes, w, h, nil
}

func (s *Service) Screenshot(ctx context.Context, in kongproto.ScreenshotInput) (kongproto.ScreenshotOutput, error) {
	dev, pngBytes, w, h, err := s.ScreenshotRaw(ctx, in)
	if err != nil {
		return kongproto.ScreenshotOutput{}, err
	}
	return kongproto.ScreenshotOutput{
		Device:   dev,
		MimeType: "image/png",
		Data:     base64.StdEncoding.EncodeToString(pngBytes),
		Width:    w,
		Height:   h,
	}, nil
}

// AgentOpen boots/opens a device for an agent session and returns a bound agent-device launcher & quickStart.
func (s *Service) AgentOpen(ctx context.Context, threadID, hostID, deviceID string, platform kongproto.Platform) (kongproto.AgentOpenResult, error) {
	st, err := s.List(ctx, kongproto.ListInput{})
	if err != nil {
		return kongproto.AgentOpenResult{}, err
	}
	if st.HostStatus == kongproto.HostStatusDisabled {
		return kongproto.AgentOpenResult{}, errors.New("Device support is off. Ask the user to enable it in the Device panel.")
	}
	if !s.AgentAccessEnabled() {
		return kongproto.AgentOpenResult{}, errors.New("Agent device access is turned off. Ask the user to enable Agent device access in Settings → Integrations → Mobile Devices.")
	}
	resolvedHostID := s.resolveHostIDOrLabel(st.Hosts, hostID)
	target, err := s.pickAgentDevice(st, resolvedHostID, deviceID, platform)
	if err != nil {
		return kongproto.AgentOpenResult{}, err
	}
	ready, err := s.agentReadinessIfSupported(ctx, target.HostID)
	if err != nil {
		return kongproto.AgentOpenResult{}, err
	}
	if ready == nil || ready.AgentDevice == nil {
		return kongproto.AgentOpenResult{}, errors.New("Agent device access requires enabled device support, agent access, and an available simulator platform on this host.")
	}
	sess, err := s.Open(ctx, kongproto.OpenInput{
		ThreadID:      threadID,
		HostID:        target.HostID,
		DeviceID:      target.ID,
		Platform:      target.Platform,
		OpenedByAgent: true,
	})
	if err != nil {
		return kongproto.AgentOpenResult{}, err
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
		return kongproto.AgentOpenResult{}, fmt.Errorf("writing agent-device config: %w", err)
	}
	localEnv := BuildHostEnvironment(s.baseEnvFn(), "", "", "")
	localNode, err := ResolveNodeExecutable(localEnv)
	if err != nil {
		return kongproto.AgentOpenResult{}, err
	}
	localEnv = BuildHostEnvironment(s.baseEnvFn(), "", "", localNode)
	agentTool, err := s.toolchain.EnsureAgentDevice(ctx, localEnv)
	if err != nil {
		return kongproto.AgentOpenResult{}, err
	}
	sessionName := AgentDeviceSessionName(threadID, sess.HostID, sess.DeviceID)
	targetArgs := append(AgentDeviceTargetArgs(dev), "--config", cfgPath, "--session", sessionName)
	launcherCmd, err := BindAgentDeviceLauncher(s.stateDir, localNode, agentTool.EntryPath, sessionName, targetArgs)
	if err != nil {
		return kongproto.AgentOpenResult{}, fmt.Errorf("binding agent-device launcher: %w", err)
	}
	return kongproto.AgentOpenResult{
		Device: dev,
		AgentDevice: kongproto.AgentDeviceCLIInfo{
			Command:    launcherCmd,
			TargetArgs: targetArgs,
			Session:    sessionName,
		},
		QuickStart: AgentDeviceQuickStart(dev, launcherCmd),
	}, nil
}

func (s *Service) resolveHostIDOrLabel(hosts []kongproto.HostSummary, selector string) string {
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

func (s *Service) pickAgentDevice(st kongproto.ServiceState, hostID, deviceID string, platform kongproto.Platform) (kongproto.DeviceSummary, error) {
	if strings.TrimSpace(deviceID) != "" {
		var matches []kongproto.DeviceSummary
		for _, d := range st.Devices {
			if d.ID == deviceID && (hostID == "" || d.HostID == hostID) {
				matches = append(matches, d)
			}
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return kongproto.DeviceSummary{}, fmt.Errorf("device %s exists on multiple hosts; pass hostId", deviceID)
		}
		return kongproto.DeviceSummary{}, fmt.Errorf("no device %s found. Call device_list for current ids", deviceID)
	}
	targetHost := hostID
	if targetHost == "" {
		targetHost = kongproto.LocalHostID
	}
	var cands []kongproto.DeviceSummary
	platforms := map[kongproto.Platform]struct{}{}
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
		if entry, ok := st.HostStatuses[targetHost]; ok && entry.Status == kongproto.HostStatusFailed && entry.Detail != "" {
			return kongproto.DeviceSummary{}, errors.New(entry.Detail)
		}
		return kongproto.DeviceSummary{}, errors.New("No simulators or emulators were found. Call device_list to see why.")
	}
	if platform == "" && len(platforms) > 1 {
		return kongproto.DeviceSummary{}, errors.New("Both iOS and Android devices are available; pass platform or deviceId.")
	}
	for _, d := range cands {
		if d.Booted {
			return d, nil
		}
	}
	return cands[0], nil
}

func (s *Service) SessionsForThread(threadID string) []kongproto.DeviceSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []kongproto.DeviceSession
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

func (s *Service) TestSSHHost(ctx context.Context, cfg kongproto.SSHHostConfig) (kongproto.HostSummary, error) {
	c := normalizeSSHHostConfig(cfg)
	if err := ValidateSSHHostConfig(c); err != nil {
		return kongproto.HostSummary{}, err
	}
	return ProbeSSHHost(ctx, s.stateDir, c)
}

func (s *Service) SaveSSHHosts(ctx context.Context, cfgs []kongproto.SSHHostConfig) (kongproto.ServiceState, error) {
	seen := map[string]struct{}{}
	cleaned := make([]kongproto.SSHHostConfig, 0, len(cfgs))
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
		if id == kongproto.LocalHostID {
			continue
		}
		if _, stillPresent := seen[id]; !stillPresent {
			removed = append(removed, h)
			delete(s.hosts, id)
		}
	}
	s.hostOrder = []string{kongproto.LocalHostID}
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
	s.publish(func(st *kongproto.ServiceState) {
		st.Hosts = summaries
		st.SSHHosts = cloneSSHHostConfigs(cleaned)
		// Drop sessions & devices belonging to removed hosts.
		keptDevs := st.Devices[:0]
		for _, d := range st.Devices {
			if d.HostID == kongproto.LocalHostID {
				keptDevs = append(keptDevs, d)
			} else if _, ok := seen[d.HostID]; ok {
				keptDevs = append(keptDevs, d)
			}
		}
		st.Devices = keptDevs
		keptSess := st.Sessions[:0]
		for _, sess := range st.Sessions {
			if sess.HostID == kongproto.LocalHostID {
				keptSess = append(keptSess, sess)
			} else if _, ok := seen[sess.HostID]; ok {
				keptSess = append(keptSess, sess)
			}
		}
		st.Sessions = keptSess
		for k := range st.HostStatuses {
			if k != kongproto.LocalHostID {
				if _, ok := seen[k]; !ok {
					delete(st.HostStatuses, k)
				}
			}
		}
	})
	if s.State().HostStatus != kongproto.HostStatusDisabled {
		return s.List(ctx, kongproto.ListInput{})
	}
	return s.State(), nil
}

func (s *Service) CloseAll(ctx context.Context) {
	for _, h := range s.allHosts() {
		h.Stop(ctx)
	}
}
