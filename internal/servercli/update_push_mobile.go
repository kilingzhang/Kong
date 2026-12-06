//go:build !ios && !android

package servercli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

type iosDeviceInfo struct {
	UDID          string `json:"udid"`
	Name          string `json:"name"`
	Model         string `json:"model,omitempty"`
	TransportType string `json:"transport_type,omitempty"`
	TunnelState   string `json:"tunnel_state,omitempty"`
}

type iosMeshPushResult struct {
	UDID          string `json:"udid"`
	DeviceName    string `json:"device_name"`
	Model         string `json:"model,omitempty"`
	ViaHost       string `json:"via_host"`
	ViaEndpoint   string `json:"via_endpoint,omitempty"`
	TransportType string `json:"transport_type,omitempty"`
	Status        string `json:"status"` // "installed" | "error"
	BytesUploaded int64  `json:"bytes_uploaded,omitempty"`
	DurationMs    int64  `json:"duration_ms,omitempty"`
	Error         string `json:"error,omitempty"`
}

type iosMeshPushReport struct {
	AppPath      string              `json:"app_path"`
	BundleID     string              `json:"bundle_id,omitempty"`
	Version      string              `json:"version,omitempty"`
	BuildVersion string              `json:"build_version,omitempty"`
	ArchiveBytes int64               `json:"archive_bytes"`
	HostsProbed  []string            `json:"hosts_probed,omitempty"`
	Results      []iosMeshPushResult `json:"results"`
}

type iosArchivePayload struct {
	Data         []byte
	SHA256       string
	IsIPA        bool
	BundleBase   string
	BundleID     string
	Version      string
	BuildVersion string
	AppPath      string
}

type discoveredIOSRoute struct {
	Device    iosDeviceInfo
	IsLocal   bool
	HostLabel string
	HostID    string
	Endpoint  string
	StateDir  string
	Client    *kongrpc.Client
	ProbeErr  string
}

// parseDevicectlDevicesJSON extracts reachable paired physical iOS devices from
// `xcrun devicectl list devices --json-output -`.
func parseDevicectlDevicesJSON(raw []byte, explicit []string) ([]iosDeviceInfo, error) {
	var payload struct {
		Result struct {
			Devices []struct {
				Identifier         string `json:"identifier"`
				HardwareProperties struct {
					Reality       string `json:"reality"`
					Platform      string `json:"platform"`
					UDID          string `json:"udid"`
					MarketingName string `json:"marketingName"`
				} `json:"hardwareProperties"`
				ConnectionProperties struct {
					PairingState  string `json:"pairingState"`
					TransportType string `json:"transportType"`
					TunnelState   string `json:"tunnelState"`
				} `json:"connectionProperties"`
				DeviceProperties struct {
					Name string `json:"name"`
				} `json:"deviceProperties"`
			} `json:"devices"`
		} `json:"result"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	// Strip any non-JSON preamble emitted before the opening brace.
	if idx := bytes.IndexByte(trimmed, '{'); idx > 0 {
		trimmed = trimmed[idx:]
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, fmt.Errorf("parse devicectl json: %w", err)
	}

	wanted := make(map[string]bool, len(explicit))
	for _, item := range explicit {
		if s := strings.ToLower(strings.TrimSpace(item)); s != "" {
			wanted[s] = true
		}
	}

	var out []iosDeviceInfo
	for _, dev := range payload.Result.Devices {
		hp := dev.HardwareProperties
		cp := dev.ConnectionProperties
		dp := dev.DeviceProperties
		// Older iPadOS builds omit hardwareProperties.reality for physical devices,
		// so exclude simulators explicitly instead of requiring "physical".
		if hp.Platform != "iOS" || hp.Reality == "simulated" || cp.TransportType == "sameMachine" {
			continue
		}
		if cp.PairingState != "paired" {
			continue
		}
		if cp.TunnelState != "connected" && cp.TunnelState != "available" &&
			cp.TransportType != "wired" && cp.TransportType != "localNetwork" {
			continue
		}
		udid := strings.TrimSpace(hp.UDID)
		if udid == "" {
			udid = strings.TrimSpace(dev.Identifier)
		}
		if udid == "" {
			continue
		}
		name := strings.TrimSpace(dp.Name)
		if name == "" {
			name = strings.TrimSpace(hp.MarketingName)
		}
		if name == "" {
			name = udid
		}
		if len(wanted) > 0 && !wanted[strings.ToLower(udid)] && !wanted[strings.ToLower(name)] {
			continue
		}
		out = append(out, iosDeviceInfo{
			UDID:          udid,
			Name:          name,
			Model:         strings.TrimSpace(hp.MarketingName),
			TransportType: strings.TrimSpace(cp.TransportType),
			TunnelState:   strings.TrimSpace(cp.TunnelState),
		})
	}
	return out, nil
}

// selectBestIOSRoutes deduplicates devices by UDID, preferring:
// local > remote, wired > localNetwork > other, connected tunnel > available > other.
func selectBestIOSRoutes(candidates []discoveredIOSRoute) []discoveredIOSRoute {
	bestByUDID := make(map[string]discoveredIOSRoute, len(candidates))
	rank := func(r discoveredIOSRoute) int {
		score := 0
		if r.IsLocal {
			score += 100
		}
		switch r.Device.TransportType {
		case "wired":
			score += 30
		case "localNetwork":
			score += 20
		}
		switch r.Device.TunnelState {
		case "connected":
			score += 10
		case "available":
			score += 5
		}
		return score
	}
	for _, cand := range candidates {
		key := strings.ToLower(strings.TrimSpace(cand.Device.UDID))
		if key == "" {
			continue
		}
		prev, exists := bestByUDID[key]
		if !exists || rank(cand) > rank(prev) || (rank(cand) == rank(prev) && cand.HostLabel < prev.HostLabel) {
			bestByUDID[key] = cand
		}
	}
	out := make([]discoveredIOSRoute, 0, len(bestByUDID))
	for _, r := range bestByUDID {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Device.Name != out[j].Device.Name {
			return out[i].Device.Name < out[j].Device.Name
		}
		return out[i].Device.UDID < out[j].Device.UDID
	})
	return out
}

func devicectlEnv(base []string) []string {
	for _, kv := range base {
		if strings.HasPrefix(kv, "DEVELOPER_DIR=") && len(kv) > len("DEVELOPER_DIR=") {
			return base
		}
	}
	// If active developer dir is CommandLineTools, devicectl is missing; point to Xcode.app when present.
	if err := exec.Command("/usr/bin/xcrun", "--find", "devicectl").Run(); err == nil {
		return base
	}
	for _, cand := range []string{
		"/Applications/Xcode.app/Contents/Developer",
		"/Applications/Xcode-beta.app/Contents/Developer",
	} {
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			out := append([]string(nil), base...)
			return append(out, "DEVELOPER_DIR="+cand)
		}
	}
	return base
}

func probeLocalIOSDevices(explicit []string) ([]iosDeviceInfo, error) {
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	tmp, err := os.CreateTemp("", "kong-devicectl-*.json")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/xcrun", "devicectl", "list", "devices", "--json-output", tmpPath)
	cmd.Env = devicectlEnv(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("local devicectl list: %w: %s", err, strings.TrimSpace(string(out)))
	}
	raw, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, err
	}
	return parseDevicectlDevicesJSON(raw, explicit)
}

func packIOSArchivePayload(appOrIPA string) (iosArchivePayload, error) {
	abs, err := filepath.Abs(strings.TrimSpace(appOrIPA))
	if err != nil {
		return iosArchivePayload{}, fmt.Errorf("resolve ios package: %w", err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return iosArchivePayload{}, fmt.Errorf("stat %s: %w", abs, err)
	}
	res := iosArchivePayload{AppPath: abs, BundleBase: filepath.Base(abs)}

	if !st.IsDir() {
		if !strings.EqualFold(filepath.Ext(abs), ".ipa") {
			return iosArchivePayload{}, fmt.Errorf("%s must be a signed iOS .app directory or .ipa archive", abs)
		}
		raw, err := os.ReadFile(abs)
		if err != nil {
			return iosArchivePayload{}, fmt.Errorf("read ipa: %w", err)
		}
		// Inspect Info.plist inside Payload/*.app to validate and extract metadata.
		tmpDir, err := os.MkdirTemp("", "kong-ios-inspect-*")
		if err != nil {
			return iosArchivePayload{}, err
		}
		defer os.RemoveAll(tmpDir)
		if out, err := exec.Command("/usr/bin/ditto", "-x", "-k", abs, tmpDir).CombinedOutput(); err != nil {
			return iosArchivePayload{}, fmt.Errorf("unpack ipa %s: %w: %s", abs, err, strings.TrimSpace(string(out)))
		}
		matches, _ := filepath.Glob(filepath.Join(tmpDir, "Payload", "*.app"))
		if len(matches) == 0 {
			return iosArchivePayload{}, fmt.Errorf("%s does not contain Payload/*.app", abs)
		}
		infoPlist := filepath.Join(matches[0], "Info.plist")
		res.BundleID = plistValue(infoPlist, "CFBundleIdentifier")
		res.Version = plistValue(infoPlist, "CFBundleShortVersionString")
		res.BuildVersion = plistValue(infoPlist, "CFBundleVersion")
		if res.BundleID == "" {
			return iosArchivePayload{}, fmt.Errorf("%s is missing CFBundleIdentifier in Payload/*.app/Info.plist", abs)
		}
		sum := sha256.Sum256(raw)
		res.Data = raw
		res.SHA256 = hex.EncodeToString(sum[:])
		res.IsIPA = true
		return res, nil
	}

	infoPlist := filepath.Join(abs, "Info.plist")
	if _, err := os.Stat(infoPlist); err != nil {
		return iosArchivePayload{}, fmt.Errorf("%s is not an iOS .app bundle (missing Info.plist)", abs)
	}
	res.BundleID = plistValue(infoPlist, "CFBundleIdentifier")
	res.Version = plistValue(infoPlist, "CFBundleShortVersionString")
	res.BuildVersion = plistValue(infoPlist, "CFBundleVersion")
	if res.BundleID == "" {
		return iosArchivePayload{}, fmt.Errorf("%s is missing CFBundleIdentifier", abs)
	}

	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd := exec.Command("/usr/bin/tar", "-C", filepath.Dir(abs), "-czf", "-", filepath.Base(abs))
	cmd.Env = append(os.Environ(), "COPYFILE_DISABLE=1", "GZIP=-1")
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return iosArchivePayload{}, fmt.Errorf("tar ios app: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	raw := out.Bytes()
	sum := sha256.Sum256(raw)
	res.Data = raw
	res.SHA256 = hex.EncodeToString(sum[:])
	res.IsIPA = false
	return res, nil
}

func buildRemoteDevicectlListScript(resultPath, errPath string) string {
	return fmt.Sprintf(`set -eu
exec 2>%s
if ! /usr/bin/xcrun --find devicectl >/dev/null 2>&1; then
  for d in /Applications/Xcode.app/Contents/Developer /Applications/Xcode-beta.app/Contents/Developer; do
    if [ -d "$d" ]; then
      export DEVELOPER_DIR="$d"
      break
    fi
  done
fi
/usr/bin/xcrun devicectl list devices --json-output %s >/dev/null
`, shellQuote(errPath), shellQuote(resultPath))
}

type remoteIOSInstallParams struct {
	Parts          []string
	ExpectedSHA256 string
	IsIPA          bool
	BundleBase     string
	DeviceUDID     string
	OutPath        string
	ErrPath        string
}

func buildRemoteIOSInstallScript(p remoteIOSInstallParams) string {
	quotedParts := make([]string, len(p.Parts))
	for i, part := range p.Parts {
		quotedParts[i] = shellQuote(part)
	}
	partsArg := strings.Join(quotedParts, " ")

	archiveFile := "bundle.tar.gz"
	extractCmd := fmt.Sprintf(`/usr/bin/tar -xzf "$WORK/%s" -C "$WORK"
APP_BUNDLE="$WORK/%s"`, archiveFile, p.BundleBase)
	if p.IsIPA {
		archiveFile = "bundle.ipa"
		extractCmd = fmt.Sprintf(`/usr/bin/ditto -x -k "$WORK/%s" "$WORK/unpacked"
APP_BUNDLE=$(find "$WORK/unpacked/Payload" -maxdepth 1 -name '*.app' -print -quit)
if [ -z "$APP_BUNDLE" ]; then
  echo "no Payload/*.app found inside ipa" >&2
  exit 12
fi`, archiveFile)
	}

	return fmt.Sprintf(`set -eu
exec 2>%s
WORK=$(mktemp -d /tmp/kong-mesh-ios.XXXXXX)
cleanup() {
  rm -rf "$WORK" %s
}
trap cleanup EXIT
if ! /usr/bin/xcrun --find devicectl >/dev/null 2>&1; then
  for d in /Applications/Xcode.app/Contents/Developer /Applications/Xcode-beta.app/Contents/Developer; do
    if [ -d "$d" ]; then
      export DEVELOPER_DIR="$d"
      break
    fi
  done
fi
cat %s > "$WORK/%s"
GOT_SHA=$(/usr/bin/shasum -a 256 "$WORK/%s" | awk '{print $1}')
if [ "$GOT_SHA" != %s ]; then
  echo "archive sha256 mismatch: got $GOT_SHA want %s" >&2
  exit 11
fi
%s
/usr/bin/xcrun devicectl device install app --device %s "$APP_BUNDLE" > %s
`,
		shellQuote(p.ErrPath),
		partsArg,
		partsArg,
		archiveFile,
		archiveFile,
		shellQuote(p.ExpectedSHA256),
		p.ExpectedSHA256,
		extractCmd,
		shellQuote(p.DeviceUDID),
		shellQuote(p.OutPath),
	)
}

func installIOSLocally(payload iosArchivePayload, device iosDeviceInfo) iosMeshPushResult {
	started := time.Now()
	res := iosMeshPushResult{
		UDID:          device.UDID,
		DeviceName:    device.Name,
		Model:         device.Model,
		ViaHost:       "local",
		TransportType: device.TransportType,
	}
	finish := func(r iosMeshPushResult) iosMeshPushResult {
		r.DurationMs = time.Since(started).Milliseconds()
		return r
	}

	appPath := payload.AppPath
	if payload.IsIPA {
		tmpDir, err := os.MkdirTemp("", "kong-local-ios-*")
		if err != nil {
			res.Status = "error"
			res.Error = err.Error()
			return finish(res)
		}
		defer os.RemoveAll(tmpDir)
		if out, err := exec.Command("/usr/bin/ditto", "-x", "-k", payload.AppPath, tmpDir).CombinedOutput(); err != nil {
			res.Status = "error"
			res.Error = fmt.Sprintf("extract ipa: %v: %s", err, strings.TrimSpace(string(out)))
			return finish(res)
		}
		matches, _ := filepath.Glob(filepath.Join(tmpDir, "Payload", "*.app"))
		if len(matches) == 0 {
			res.Status = "error"
			res.Error = "no Payload/*.app found inside ipa"
			return finish(res)
		}
		appPath = matches[0]
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/xcrun", "devicectl", "device", "install", "app", "--device", device.UDID, appPath)
	cmd.Env = devicectlEnv(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		res.Status = "error"
		res.Error = fmt.Sprintf("devicectl install: %v: %s", err, strings.TrimSpace(string(out)))
		return finish(res)
	}
	res.Status = "installed"
	return finish(res)
}

func installIOSViaRemoteHost(route discoveredIOSRoute, payload iosArchivePayload) iosMeshPushResult {
	started := time.Now()
	res := iosMeshPushResult{
		UDID:          route.Device.UDID,
		DeviceName:    route.Device.Name,
		Model:         route.Device.Model,
		ViaHost:       route.HostLabel,
		ViaEndpoint:   route.Endpoint,
		TransportType: route.Device.TransportType,
	}
	finish := func(r iosMeshPushResult) iosMeshPushResult {
		r.DurationMs = time.Since(started).Milliseconds()
		return r
	}

	parts := splitArchiveParts(payload.Data, meshUpdatePartBytes)
	tag := randomShortTag()
	remoteParts := make([]string, 0, len(parts))
	var uploaded int64
	for i, part := range parts {
		upCtx, cancelUp := context.WithTimeout(context.Background(), 3*time.Minute)
		partName := fmt.Sprintf("kong-mesh-ios-%s.part%02d", tag, i)
		remotePath, upErr := route.Client.UploadAttachmentBytes(upCtx, partName, "application/octet-stream", part)
		cancelUp()
		if upErr != nil {
			res.Status = "error"
			res.Error = fmt.Sprintf("upload part %d/%d: %v", i+1, len(parts), upErr)
			return finish(res)
		}
		remoteParts = append(remoteParts, remotePath)
		uploaded += int64(len(part))
	}
	res.BytesUploaded = uploaded

	outPath := filepath.Join(filepath.Dir(remoteParts[0]), fmt.Sprintf("kong-mesh-ios-out-%s.log", tag))
	errPath := filepath.Join(filepath.Dir(remoteParts[0]), fmt.Sprintf("kong-mesh-ios-err-%s.log", tag))
	script := buildRemoteIOSInstallScript(remoteIOSInstallParams{
		Parts:          remoteParts,
		ExpectedSHA256: payload.SHA256,
		IsIPA:          payload.IsIPA,
		BundleBase:     payload.BundleBase,
		DeviceUDID:     route.Device.UDID,
		OutPath:        outPath,
		ErrPath:        errPath,
	})

	exitCode, runErr := runRemoteEphemeralCommand(route.Client, script, 4*time.Minute)
	if runErr != nil {
		res.Status = "error"
		res.Error = fmt.Sprintf("remote ios install execution: %v", runErr)
		return finish(res)
	}

	readCtx, cancelRead := context.WithTimeout(context.Background(), 10*time.Second)
	outFile, _ := route.Client.FSRead(readCtx, kongrpc.FSReadInput{Path: outPath, Limit: 64 << 10})
	errFile, _ := route.Client.FSRead(readCtx, kongrpc.FSReadInput{Path: errPath, Limit: 64 << 10})
	cancelRead()

	cleanupScript := fmt.Sprintf("rm -f %s %s", shellQuote(outPath), shellQuote(errPath))
	_, _ = runRemoteEphemeralCommand(route.Client, cleanupScript, 10*time.Second)

	if exitCode != 0 {
		msg := strings.TrimSpace(errFile.Content)
		if msg == "" {
			msg = strings.TrimSpace(outFile.Content)
		}
		if msg == "" {
			msg = fmt.Sprintf("remote devicectl exited with code %d", exitCode)
		}
		res.Status = "error"
		res.Error = msg
		return finish(res)
	}
	res.Status = "installed"
	return finish(res)
}

func pushIOSAcrossMesh(
	stateDir string,
	localHostID string,
	selectors []string,
	explicitHosts bool,
	iosAppPath string,
	explicitDevices []string,
) (iosMeshPushReport, error) {
	payload, err := packIOSArchivePayload(iosAppPath)
	if err != nil {
		return iosMeshPushReport{}, err
	}
	report := iosMeshPushReport{
		AppPath:      payload.AppPath,
		BundleID:     payload.BundleID,
		Version:      payload.Version,
		BuildVersion: payload.BuildVersion,
		ArchiveBytes: int64(len(payload.Data)),
		Results:      []iosMeshPushResult{},
	}

	type hostConn struct {
		label  string
		client *kongrpc.Client
	}
	var (
		mu         sync.Mutex
		discovered []discoveredIOSRoute
		probed     []string
		openConns  []hostConn
	)
	defer func() {
		for _, hc := range openConns {
			if hc.client != nil {
				hc.client.Close(context.Background())
			}
		}
	}()

	var wg sync.WaitGroup
	// Probe local Mac unless the caller explicitly restricted targets to specific remote --host values.
	if runtime.GOOS == "darwin" && !explicitHosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			devs, lErr := probeLocalIOSDevices(explicitDevices)
			mu.Lock()
			probed = append(probed, "local")
			if lErr == nil {
				for _, d := range devs {
					discovered = append(discovered, discoveredIOSRoute{
						Device:    d,
						IsLocal:   true,
						HostLabel: "local",
					})
				}
			}
			mu.Unlock()
		}()
	}

	for _, sel := range selectors {
		wg.Add(1)
		go func(selector string) {
			defer wg.Done()
			candidates, rErr := resolveClientCandidates(stateDir, selector)
			if rErr != nil {
				return
			}
			dialCtx, cancelDial := context.WithTimeout(context.Background(), 20*time.Second)
			client, chosen, dErr := connectControlCandidates(dialCtx, candidates)
			cancelDial()
			if dErr != nil {
				return
			}
			statusCtx, cancelStatus := context.WithTimeout(context.Background(), 12*time.Second)
			status, sErr := client.ServerStatus(statusCtx)
			cancelStatus()
			if sErr != nil {
				client.Close(context.Background())
				return
			}
			if (localHostID != "" && strings.TrimSpace(status.HostID) == localHostID) || !looksLikeMacOSHost(status) {
				client.Close(context.Background())
				return
			}
			label := pathfmt.DisplayHostLabel(status.HostLabel)
			if label == "" {
				label = selector
			}

			tag := randomShortTag()
			tmpBase := "/tmp"
			resPath := filepath.Join(tmpBase, fmt.Sprintf("kong-devicectl-list-%s.json", tag))
			errPath := filepath.Join(tmpBase, fmt.Sprintf("kong-devicectl-err-%s.log", tag))
			script := buildRemoteDevicectlListScript(resPath, errPath)
			exitCode, runErr := runRemoteEphemeralCommand(client, script, 25*time.Second)
			var devs []iosDeviceInfo
			if runErr == nil && exitCode == 0 {
				readCtx, cancelRead := context.WithTimeout(context.Background(), 10*time.Second)
				resFile, rfErr := client.FSRead(readCtx, kongrpc.FSReadInput{Path: resPath, Limit: 2 << 20})
				cancelRead()
				if rfErr == nil && resFile.Content != "" {
					devs, _ = parseDevicectlDevicesJSON([]byte(resFile.Content), explicitDevices)
				}
			}
			_, _ = runRemoteEphemeralCommand(client, fmt.Sprintf("rm -f %s %s", shellQuote(resPath), shellQuote(errPath)), 10*time.Second)

			mu.Lock()
			probed = append(probed, label)
			if len(devs) == 0 {
				mu.Unlock()
				client.Close(context.Background())
				return
			}
			openConns = append(openConns, hostConn{label: label, client: client})
			for _, d := range devs {
				discovered = append(discovered, discoveredIOSRoute{
					Device:    d,
					IsLocal:   false,
					HostLabel: label,
					HostID:    strings.TrimSpace(status.HostID),
					Endpoint:  chosen.Endpoint,
					StateDir:  status.StateDir,
					Client:    client,
				})
			}
			mu.Unlock()
		}(sel)
	}
	wg.Wait()

	sort.Strings(probed)
	report.HostsProbed = probed
	routes := selectBestIOSRoutes(discovered)
	if len(routes) == 0 {
		return report, nil
	}

	results := make([]iosMeshPushResult, len(routes))
	var installWG sync.WaitGroup
	for i, route := range routes {
		installWG.Add(1)
		go func(idx int, r discoveredIOSRoute) {
			defer installWG.Done()
			if r.IsLocal {
				results[idx] = installIOSLocally(payload, r.Device)
			} else {
				results[idx] = installIOSViaRemoteHost(r, payload)
			}
		}(i, route)
	}
	installWG.Wait()
	report.Results = results
	return report, nil
}
