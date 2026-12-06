//go:build !ios && !android

package agentinspect

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/redact"
)

func runRemoteHost(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("inspect remotehost", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	jsonOut := fs.Bool("json", true, "output JSON")
	if err := fs.Parse(args); err != nil {
		return ErrUsage
	}
	if fs.NArg() > 0 {
		return ErrUsage
	}
	cfg, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	report, err := inspectRemoteHost(ctx, cfg)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(report)
	}
	printRemoteHostSummary(os.Stdout, report)
	return nil
}

func inspectRemoteHost(ctx context.Context, cfg daemonctl.Config) (kongproto.RemoteHostDoctorReport, error) {
	if err := checkContext(ctx); err != nil {
		return kongproto.RemoteHostDoctorReport{}, err
	}
	if rep, ok := tryLiveRemoteHostDoctor(ctx, cfg); ok {
		return sanitizeRemoteHostDoctorReport(rep), nil
	}
	return sanitizeRemoteHostDoctorReport(offlineRemoteHostDoctorReport(cfg.StateDir)), nil
}

func tryLiveRemoteHostDoctor(ctx context.Context, cfg daemonctl.Config) (kongproto.RemoteHostDoctorReport, bool) {
	sock := strings.TrimSpace(cfg.SocketPath)
	if sock == "" {
		return kongproto.RemoteHostDoctorReport{}, false
	}
	if _, err := os.Stat(sock); err != nil {
		return kongproto.RemoteHostDoctorReport{}, false
	}

	probeCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()

	cli, err := kongrpc.ConnectControl(probeCtx, kongrpc.ClientOptions{
		Config:            cfg,
		Endpoint:          "unix://" + sock,
		ClientLabel:       "kong-inspect",
		ClientKind:        "cli",
		KeepAliveInterval: -1,
		AutoStart:         false,
	})
	if err != nil {
		return kongproto.RemoteHostDoctorReport{}, false
	}
	defer cli.Close(context.Background())

	var rep kongproto.RemoteHostDoctorReport
	if _, err := cli.Call(probeCtx, "remotehost.doctor", nil, &rep); err != nil {
		return kongproto.RemoteHostDoctorReport{}, false
	}
	return rep, true
}

func offlineRemoteHostDoctorReport(stateDir string) kongproto.RemoteHostDoctorReport {
	modes := []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyOff}
	if settings, ok := readPersistedRemoteHostSettings(stateDir); ok {
		switch kongproto.RemoteHostPrivacyMode(strings.ToLower(strings.TrimSpace(string(settings.PrivacyAutoMode)))) {
		case kongproto.RemoteHostPrivacyCurtain:
			modes = append(modes, kongproto.RemoteHostPrivacyCurtain)
		case kongproto.RemoteHostPrivacyScreenOff:
			modes = append(modes, kongproto.RemoteHostPrivacyScreenOff)
		}
	}

	guardHealthy := true
	recoveryPath := filepath.Join(stateDir, "privacy-recovery.json")
	if _, err := os.Stat(recoveryPath); err == nil {
		// A leftover privacy-recovery.json while the daemon is stopped indicates an
		// unrecovered display/audio privacy mutation from a crash or hard kill.
		var rawRecovery map[string]any
		_ = readJSONBounded(recoveryPath, maxConfigBytes, &rawRecovery)
		guardHealthy = false
	}

	return kongproto.RemoteHostDoctorReport{
		Platform: runtime.GOOS,
		Backend:  "offline",
		Permissions: map[string]string{
			string(kongproto.RemoteHostPermissionScreenRecording): string(kongproto.RemoteHostPermissionUnknown),
			string(kongproto.RemoteHostPermissionAccessibility):   string(kongproto.RemoteHostPermissionUnknown),
		},
		HardwareEncoder:  "none",
		Capabilities:     kongproto.RemoteHostCapabilities{},
		PrivacyModes:     modes,
		PortForwardReady: false,
		GuardHealthy:     guardHealthy,
		ActiveSessions:   0,
		ActiveLeases:     0,
	}
}

func readPersistedRemoteHostSettings(stateDir string) (kongproto.RemoteHostSettings, bool) {
	var settings kongproto.RemoteHostSettings
	jsonPath := filepath.Join(stateDir, "remotehost.json")
	if err := readJSONBounded(jsonPath, maxConfigBytes, &settings); err == nil {
		return settings, true
	}
	if db, exists, err := kongdb.OpenExistingStateDir(stateDir); err == nil && exists {
		defer func() { _ = db.Close() }()
		if _, ok, gErr := db.GetConfigJSON("remotehost", &settings); gErr == nil && ok {
			return settings, true
		}
	}
	return kongproto.RemoteHostSettings{}, false
}

func sanitizeRemoteHostDoctorReport(rep kongproto.RemoteHostDoctorReport) kongproto.RemoteHostDoctorReport {
	rep.Platform = redact.Line(strings.TrimSpace(rep.Platform))
	if rep.Platform == "" {
		rep.Platform = runtime.GOOS
	}
	rep.Backend = redact.Line(strings.TrimSpace(rep.Backend))
	if rep.Backend == "" {
		rep.Backend = "none"
	}
	rep.HardwareEncoder = redact.Line(strings.TrimSpace(rep.HardwareEncoder))
	if rep.HardwareEncoder == "" {
		rep.HardwareEncoder = "none"
	}
	perms := make(map[string]string, 2)
	for _, key := range []string{
		string(kongproto.RemoteHostPermissionScreenRecording),
		string(kongproto.RemoteHostPermissionAccessibility),
	} {
		val := strings.TrimSpace(rep.Permissions[key])
		if val == "" {
			val = string(kongproto.RemoteHostPermissionUnknown)
		}
		perms[key] = redact.Line(val)
	}
	rep.Permissions = perms
	if len(rep.PrivacyModes) == 0 {
		rep.PrivacyModes = []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyOff}
	} else {
		cleanModes := make([]kongproto.RemoteHostPrivacyMode, 0, len(rep.PrivacyModes))
		for _, m := range rep.PrivacyModes {
			clean := kongproto.RemoteHostPrivacyMode(redact.Line(strings.TrimSpace(string(m))))
			if clean != "" {
				cleanModes = append(cleanModes, clean)
			}
		}
		rep.PrivacyModes = cleanModes
	}
	return rep
}

func printRemoteHostSummary(w io.Writer, rep kongproto.RemoteHostDoctorReport) {
	fmt.Fprintf(w, "Platform: %s\n", rep.Platform)
	fmt.Fprintf(w, "Backend: %s\n", rep.Backend)
	fmt.Fprintf(w, "Hardware Encoder: %s\n", rep.HardwareEncoder)
	fmt.Fprintf(w, "Permissions: screen_recording=%s accessibility=%s\n",
		rep.Permissions[string(kongproto.RemoteHostPermissionScreenRecording)],
		rep.Permissions[string(kongproto.RemoteHostPermissionAccessibility)])
	fmt.Fprintf(w, "Capabilities: hevc=%t 444=%t hdr=%t zero_copy=%t virtual_display=%t\n",
		rep.Capabilities.HEVC, rep.Capabilities.Chroma444, rep.Capabilities.HDR,
		rep.Capabilities.ZeroCopy, rep.Capabilities.VirtualDisplay)
	fmt.Fprintf(w, "PortForwardReady: %t  GuardHealthy: %t  Sessions: %d  Leases: %d\n",
		rep.PortForwardReady, rep.GuardHealthy, rep.ActiveSessions, rep.ActiveLeases)
}
