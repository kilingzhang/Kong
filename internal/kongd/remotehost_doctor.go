//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func (s *Server) remoteHostDoctor(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if s == nil || s.remoteHost == nil {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Remote host is unavailable.")
	}
	subj := s.remoteHostSubjectOf(p)
	if !sameUserManagement(p) {
		if err := s.remoteHost.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
			return nil, err
		}
	}
	return s.buildRemoteHostDoctorReport(subj), nil
}

func (s *Server) buildRemoteHostDoctorReport(subj remoteHostSubject) kongproto.RemoteHostDoctorReport {
	st := s.remoteHost.Status(subj)
	platform := strings.ToLower(strings.TrimSpace(st.Platform))
	if platform == "" {
		platform = runtime.GOOS
	}

	hasNative := false
	backendName := "none"
	if s.remoteHost.env.Backend != nil {
		if _, unsupported := s.remoteHost.env.Backend.(remoteHostUnsupportedBackend); !unsupported {
			hasNative = true
			switch platform {
			case "darwin", "windows", "linux":
				backendName = platform
			default:
				backendName = runtime.GOOS
			}
		}
	}

	perms := map[string]string{
		string(kongproto.RemoteHostPermissionScreenRecording): string(s.remoteHost.PermissionState(kongproto.RemoteHostPermissionScreenRecording)),
		string(kongproto.RemoteHostPermissionAccessibility):   string(s.remoteHost.PermissionState(kongproto.RemoteHostPermissionAccessibility)),
	}

	hwEncoder, caps := s.remoteHostDoctorCapabilities(hasNative, backendName)

	ps := privacyStateFor(s.remoteHost)
	ps.opMu.Lock()
	pb := privacyBackendOf(s.remoteHost.env.Backend)
	privSnap := ps.snapshotLocked(pb)
	guardHealthy := isPrivacyGuardHealthy(s.remoteHost.stateDir, ps, privSnap.GuardActive)
	ps.opMu.Unlock()

	activeSessions, activeLeases := s.remoteHost.doctorSessionLeaseCounts()

	return kongproto.RemoteHostDoctorReport{
		Platform:         platform,
		Backend:          backendName,
		Permissions:      perms,
		HardwareEncoder:  hwEncoder,
		Capabilities:     caps,
		PrivacyModes:     privSnap.SupportedModes,
		PortForwardReady: s.isPortForwardReady(),
		GuardHealthy:     guardHealthy,
		ActiveSessions:   activeSessions,
		ActiveLeases:     activeLeases,
	}
}

func (s *Server) remoteHostDoctorCapabilities(hasNative bool, backendName string) (string, kongproto.RemoteHostCapabilities) {
	_, hasVD := s.remoteHost.env.Backend.(remoteHostVirtualDisplayBackend)
	if !hasNative {
		return "none", kongproto.RemoteHostCapabilities{VirtualDisplay: hasVD}
	}

	var gpu string
	if s.meshSync.device.hardware != nil {
		gpu = strings.TrimSpace(s.meshSync.device.hardware.GPU)
	}
	gpuLower := strings.ToLower(gpu)

	var (
		hwEncoder string
		caps      kongproto.RemoteHostCapabilities
	)
	caps.VirtualDisplay = hasVD

	switch backendName {
	case "darwin":
		hwEncoder = "videotoolbox"
		caps.HEVC = true
		caps.Chroma444 = true
		caps.HDR = true
		caps.ZeroCopy = true
	case "windows":
		if strings.Contains(gpuLower, "nvidia") {
			hwEncoder = "nvenc"
			caps.HEVC = true
			caps.Chroma444 = true
			caps.HDR = true
			caps.ZeroCopy = true
		} else {
			hwEncoder = "mf-d3d11"
			caps.HEVC = true
			caps.ZeroCopy = true
		}
	case "linux":
		switch {
		case strings.Contains(gpuLower, "nvidia") || strings.Contains(gpuLower, "10de"):
			hwEncoder = "nvenc"
			caps.HEVC = true
			caps.Chroma444 = true
			caps.ZeroCopy = true
		case strings.Contains(gpuLower, "amd") || strings.Contains(gpuLower, "radeon") ||
			strings.Contains(gpuLower, "intel") || strings.Contains(gpuLower, "1002") || strings.Contains(gpuLower, "8086"):
			hwEncoder = "vaapi"
			caps.HEVC = true
			caps.ZeroCopy = true
		default:
			hwEncoder = "software"
		}
	default:
		hwEncoder = "none"
	}

	if caps.HEVC || caps.Chroma444 || caps.HDR {
		probe := kongproto.RemoteHostCaptureOptions{
			Codec:     kongproto.RemoteHostCodecH264,
			Chroma444: caps.Chroma444,
			HDR:       caps.HDR,
		}
		if caps.HEVC {
			probe.Codec = kongproto.RemoteHostCodecHEVC
		}
		clamped := DefaultRemoteHostCompatPolicy().Apply(probe, RemoteHostDeviceProfile{
			Role:     "host",
			Platform: kongproto.PlatformSlugForGOOS(backendName),
			GPU:      gpu,
		})
		caps.HEVC = clamped.Codec == kongproto.RemoteHostCodecHEVC
		caps.Chroma444 = clamped.Chroma444
		caps.HDR = clamped.HDR
	}

	return hwEncoder, caps
}

func (s *Server) isPortForwardReady() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	stopping := s.lifecycle.stopping
	var pm *portfwdModule
	for _, mod := range s.modules {
		if m, ok := mod.(*portfwdModule); ok {
			pm = m
			break
		}
	}
	s.mu.Unlock()
	if stopping {
		return false
	}
	if pm != nil {
		pm.mu.Lock()
		closed := pm.closed
		pm.mu.Unlock()
		if closed {
			return false
		}
	}
	return true
}

func (m *RemoteHostManager) doctorSessionLeaseCounts() (sessions, leases int) {
	if m == nil {
		return 0, 0
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	for _, sess := range m.sessions {
		if sess.state != remoteHostStateClosed {
			sessions++
		}
	}
	leases = len(m.leases)
	m.mu.Unlock()
	return sessions, leases
}

func isPrivacyGuardHealthy(stateDir string, ps *remoteHostPrivacyState, guardActive bool) bool {
	if ps == nil || ps.guard == nil {
		return false
	}
	if guardActive {
		return ps.guard.GuardPID() > 0
	}
	if strings.TrimSpace(stateDir) != "" {
		if _, err := os.Stat(filepath.Join(stateDir, "privacy-recovery.json")); err == nil {
			return false
		}
	}
	return true
}
