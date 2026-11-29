//go:build !ios && !android

package devicesvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	hubBootTimeout       = 3 * time.Minute
	hubScreenshotTimeout = 20 * time.Second
	hubListTimeout       = 40 * time.Second
	hubDefaultTimeout    = 15 * time.Second
)

var (
	reSimListFailed       = regexp.MustCompile(`^\[apple-utils\] (?:Failed to (?:run ` + "`xcrun simctl list devices" + `|parse JSON output:|list devices:)|` + "`xcrun simctl list devices --json`" + ` did not respond within )`)
	reGetpropLine         = regexp.MustCompile(`^\[([^\]]+)\]: \[(.*)\]$`)
	reIOSMajorVersion     = regexp.MustCompile(`^iOS (\d+)`)
	reCoreSimDeletedPlist = regexp.MustCompile(`/CoreSimulator/Devices/[^/]+/device\.plist:$`)
	reCoreSimENOENT       = regexp.MustCompile(`(?:^Error:\s*ENOENT:|\bcode:\s*['"]ENOENT['"])`)
	reDiskSpace           = regexp.MustCompile(`(?i)insufficient.*(?:disk|space)|not enough.*(?:disk|space)|no space left`)
	reTimeout             = regexp.MustCompile(`(?i)timed? out|timeout`)
	reStackFrame          = regexp.MustCompile(`^\s+at `)
	reDigitsOnly          = regexp.MustCompile(`^\d+$`)
)

const (
	avdmanagerListFailedPrefix = "[android-utils] Failed to run `avdmanager list avd`"
	defaultDisplayScreenshotSh = `f=$(mktemp -t kong-screenshot) || exit 1
trap 'rm -f "$f"' 0
xcrun simctl io "$1" screenshot --type=png "$f" >/dev/null && base64 -i "$f"`
)

type hubErrorEntry struct {
	Message string `json:"message"`
	Error   string `json:"error,omitempty"`
}

type hubDeviceListPayload struct {
	Simulators []HostDevice    `json:"simulators"`
	Emulators  []HostDevice    `json:"emulators"`
	Errors     []hubErrorEntry `json:"errors,omitempty"`
}

type hubActionPayload struct {
	OK     bool            `json:"ok"`
	ID     string          `json:"id,omitempty"`
	Serial string          `json:"serial,omitempty"`
	Error  string          `json:"error,omitempty"`
	Errors []hubErrorEntry `json:"errors,omitempty"`
}

type hubOperations struct {
	hostID        string
	origin        string
	httpClient    *http.Client
	run           RunFunc
	platformAvail func(ctx context.Context, platform kongproto.Platform) bool
}

func NewHubOperations(
	hostID, origin string,
	httpClient *http.Client,
	run RunFunc,
	platformAvail func(ctx context.Context, platform kongproto.Platform) bool,
) DeviceOperations {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &hubOperations{
		hostID:        hostID,
		origin:        strings.TrimRight(origin, "/"),
		httpClient:    httpClient,
		run:           run,
		platformAvail: platformAvail,
	}
}

func vendorPrefix(platform kongproto.Platform) string {
	if platform == kongproto.PlatformIOS {
		return "/vendor/serve-sim"
	}
	return "/vendor/serve-emu"
}

func boundDiagnostics(text string) string {
	if len(text) > 2000 {
		return text[:1999] + "…"
	}
	return text
}

func errorHead(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	cut := len(lines)
	for i, line := range lines {
		if reStackFrame.MatchString(line) {
			cut = i
			break
		}
	}
	var kept []string
	for _, line := range lines[:cut] {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, " ")
}

func runsOnXcode26Runtime(version string) bool {
	m := reIOSMajorVersion.FindStringSubmatch(version)
	if len(m) < 2 {
		return false
	}
	v, err := strconv.Atoi(m[1])
	return err == nil && v <= 26
}

func (h *hubOperations) getJSON(ctx context.Context, path string, timeout time.Duration, dst any) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, h.origin+path, nil)
	if err != nil {
		return err
	}
	resp, err := h.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("hub HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}

func (h *hubOperations) postJSON(ctx context.Context, path string, body any, timeout time.Duration, dst any) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, h.origin+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("hub HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}

func (h *hubOperations) attachIOSStream(ctx context.Context, udid string) error {
	var res hubActionPayload
	return h.postJSON(ctx, vendorPrefix(kongproto.PlatformIOS)+"/grid/api/start", map[string]string{"udid": udid}, hubBootTimeout, &res)
}

func (h *hubOperations) listADBDevices(ctx context.Context) ([]HostDevice, bool) {
	listed := h.run(ctx, "adb", []string{"devices", "-l"}, RunOptions{Timeout: 10 * time.Second})
	if listed.Code != 0 {
		return nil, false
	}
	var serials []string
	for _, line := range strings.Split(strings.ReplaceAll(listed.Stdout, "\r\n", "\n"), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && fields[1] == "device" {
			serials = append(serials, fields[0])
		}
	}
	out := make([]HostDevice, 0, len(serials))
	for _, serial := range serials {
		getprop := h.run(ctx, "adb", []string{"-s", serial, "shell", "getprop"}, RunOptions{Timeout: 10 * time.Second})
		props := map[string]string{}
		for _, line := range strings.Split(strings.ReplaceAll(getprop.Stdout, "\r\n", "\n"), "\n") {
			if m := reGetpropLine.FindStringSubmatch(strings.TrimSpace(line)); len(m) == 3 {
				props[m[1]] = m[2]
			}
		}
		isEmulator := props["ro.kernel.qemu"] == "1" || props["ro.boot.qemu"] == "1"
		avdName := ""
		if isEmulator {
			avdOut := h.run(ctx, "adb", []string{"-s", serial, "emu", "avd", "name"}, RunOptions{Timeout: 5 * time.Second})
			for _, line := range strings.Split(strings.ReplaceAll(avdOut.Stdout, "\r\n", "\n"), "\n") {
				t := strings.TrimSpace(line)
				if t != "" && t != "OK" && !strings.HasPrefix(t, "KO") {
					avdName = t
					break
				}
			}
		}
		name := serial
		if isEmulator {
			if avdName != "" {
				name = avdName
			}
		} else if model := strings.TrimSpace(props["ro.product.model"]); model != "" {
			if mfg := strings.TrimSpace(props["ro.product.manufacturer"]); mfg != "" {
				name = mfg + " " + model
			} else {
				name = model
			}
		}
		release := strings.TrimSpace(props["ro.build.version.release"])
		version := "Android"
		if release != "" {
			if reDigitsOnly.MatchString(release) {
				version = "Android " + release + ".0"
			} else {
				version = "Android " + release
			}
		}
		out = append(out, HostDevice{
			ID:       serial,
			Name:     name,
			Platform: kongproto.PlatformAndroid,
			Version:  version,
			Booted:   true,
			Physical: !isEmulator,
		})
	}
	return out, true
}

func (h *hubOperations) List(ctx context.Context) (ListDevicesResult, error) {
	var payload hubDeviceListPayload
	if err := h.getJSON(ctx, "/api/devices", hubListTimeout, &payload); err != nil {
		if ctx.Err() == nil && strings.Contains(err.Error(), "context deadline exceeded") {
			var inc []kongproto.Platform
			for _, p := range []kongproto.Platform{kongproto.PlatformIOS, kongproto.PlatformAndroid} {
				if h.platformAvail != nil && h.platformAvail(ctx, p) {
					inc = append(inc, p)
				}
			}
			return ListDevicesResult{
				Detail:              fmt.Sprintf("The device hub did not answer within %d seconds.", int(hubListTimeout.Seconds())),
				IncompletePlatforms: inc,
			}, nil
		}
		return ListDevicesResult{}, fmt.Errorf("device list failed: %w", err)
	}

	devices := make([]HostDevice, 0, len(payload.Simulators)+len(payload.Emulators))
	devices = append(devices, payload.Simulators...)
	devices = append(devices, payload.Emulators...)

	androidAvail := h.platformAvail != nil && h.platformAvail(ctx, kongproto.PlatformAndroid)
	var details []string
	avdManagerFailed := false
	simListFailed := false
	for _, e := range payload.Errors {
		if strings.HasPrefix(e.Message, avdmanagerListFailedPrefix) {
			avdManagerFailed = true
		}
		if reSimListFailed.MatchString(e.Message) {
			simListFailed = true
		}
		if !androidAvail && strings.HasPrefix(e.Message, "[android-utils] ") {
			continue
		}
		if strings.HasPrefix(e.Message, "[apple-utils] Failed to read CoreSimulator plist at ") &&
			reCoreSimDeletedPlist.MatchString(e.Message) &&
			reCoreSimENOENT.MatchString(e.Error) {
			continue
		}
		head := errorHead(e.Error)
		if head != "" {
			details = append(details, boundDiagnostics(e.Message+" "+head))
		} else {
			details = append(details, boundDiagnostics(e.Message))
		}
	}

	androidIncomplete := false
	if androidAvail {
		if avdManagerFailed {
			adbDevs, ok := h.listADBDevices(ctx)
			if !ok {
				androidIncomplete = true
				details = append(details, "Could not list Android devices (adb devices -l).")
			} else {
				devices = append(devices, adbDevs...)
			}
		}
		avds := h.run(ctx, "emulator", []string{"-list-avds"}, RunOptions{Timeout: 10 * time.Second})
		if avds.Code != 0 {
			androidIncomplete = true
			details = append(details, fmt.Sprintf("Could not list Android virtual devices (emulator -list-avds, exit code %d). Discovered devices remain available.", avds.Code))
		} else {
			for _, line := range strings.Split(strings.ReplaceAll(avds.Stdout, "\r\n", "\n"), "\n") {
				name := strings.TrimSpace(line)
				if name == "" {
					continue
				}
				exists := false
				for _, d := range devices {
					if d.Platform == kongproto.PlatformAndroid && d.Name == name {
						exists = true
						break
					}
				}
				if !exists {
					devices = append(devices, HostDevice{
						ID:       name,
						Name:     name,
						Platform: kongproto.PlatformAndroid,
						Version:  "Android",
						Booted:   false,
						Physical: false,
					})
				}
			}
		}
	}

	var incompletePlatforms []kongproto.Platform
	if len(payload.Simulators) == 0 && simListFailed {
		incompletePlatforms = append(incompletePlatforms, kongproto.PlatformIOS)
	}
	return ListDevicesResult{
		Devices:                    devices,
		Detail:                     strings.Join(details, "\n"),
		AndroidDiscoveryIncomplete: androidIncomplete,
		IncompletePlatforms:        incompletePlatforms,
	}, nil
}

func (h *hubOperations) Boot(ctx context.Context, device HostDevice) (string, error) {
	var res hubActionPayload
	if err := h.postJSON(ctx, "/api/devices/boot", map[string]string{
		"platform": string(device.Platform),
		"id":       device.ID,
		"name":     device.Name,
	}, hubBootTimeout, &res); err != nil {
		return "", fmt.Errorf("device boot failed: %w", err)
	}
	if !res.OK {
		var parts []string
		if t := strings.TrimSpace(res.Error); t != "" {
			parts = append(parts, t)
		}
		for _, e := range res.Errors {
			if t := strings.TrimSpace(e.Message); t != "" {
				parts = append(parts, t)
			}
			if t := strings.TrimSpace(e.Error); t != "" {
				parts = append(parts, t)
			}
		}
		diag := boundDiagnostics(strings.Join(parts, "\n\n"))
		reason := "The simulator or emulator could not start."
		if reDiskSpace.MatchString(diag) {
			reason = "There is not enough free disk space on its device host."
		} else if reTimeout.MatchString(diag) {
			reason = "The device did not become ready in time."
		}
		if diag != "" {
			return "", fmt.Errorf("Device %s failed to boot: %s\n\n%s", device.ID, reason, diag)
		}
		return "", fmt.Errorf("Device %s failed to boot: %s", device.ID, reason)
	}
	if device.Platform == kongproto.PlatformIOS {
		if err := h.attachIOSStream(ctx, device.ID); err != nil {
			return "", fmt.Errorf("attach iOS stream failed: %w", err)
		}
	}
	if res.Serial != "" {
		return res.Serial, nil
	}
	if res.ID != "" {
		return res.ID, nil
	}
	return device.ID, nil
}

func (h *hubOperations) Attach(ctx context.Context, device HostDevice) error {
	if device.Platform != kongproto.PlatformIOS {
		return nil
	}
	return h.attachIOSStream(ctx, device.ID)
}

func (h *hubOperations) Shutdown(ctx context.Context, deviceID string, platform kongproto.Platform) error {
	postShutdown := func(path string, body map[string]string) error {
		var res hubActionPayload
		if err := h.postJSON(ctx, path, body, hubDefaultTimeout, &res); err != nil {
			return err
		}
		if !res.OK {
			return fmt.Errorf("device shutdown rejected: %s", res.Error)
		}
		return nil
	}
	if platform == kongproto.PlatformIOS {
		err := postShutdown(vendorPrefix(kongproto.PlatformIOS)+"/grid/api/shutdown", map[string]string{"udid": deviceID})
		if err != nil {
			listed, lErr := h.List(ctx)
			if lErr == nil {
				for _, d := range listed.Devices {
					if d.ID == deviceID && !d.Booted {
						return nil
					}
				}
			}
			return err
		}
		return nil
	}
	return postShutdown("/api/devices/shutdown", map[string]string{
		"platform": string(platform),
		"id":       deviceID,
	})
}

func (h *hubOperations) defaultDisplayScreenshot(ctx context.Context, udid string) ([]byte, error) {
	res := h.run(ctx, "sh", []string{"-c", defaultDisplayScreenshotSh, "sh", udid}, RunOptions{
		Timeout:        hubScreenshotTimeout,
		MaxOutputBytes: 64 * 1024 * 1024,
	})
	if res.Code != 0 {
		return nil, fmt.Errorf("screenshot failed (exit code %d): %s", res.Code, strings.TrimSpace(res.Stderr))
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(res.Stdout))
	if err != nil {
		return nil, fmt.Errorf("decode screenshot base64: %w", err)
	}
	return decoded, nil
}

func (h *hubOperations) Screenshot(ctx context.Context, device HostDevice) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, hubScreenshotTimeout)
	defer cancel()
	endpoint := fmt.Sprintf("%s%s/api/screenshot?device=%s", h.origin, vendorPrefix(device.Platform), url.QueryEscape(device.ID))
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := h.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("device screenshot request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if device.Platform == kongproto.PlatformIOS && runsOnXcode26Runtime(device.Version) {
			return h.defaultDisplayScreenshot(ctx, device.ID)
		}
		return nil, fmt.Errorf("device screenshot rejected (HTTP %d)", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024*1024))
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// ExtractPNG locates and validates the PNG byte slice from raw output and returns its dimensions.
func ExtractPNG(raw []byte) (pngBytes []byte, width, height int, ok bool) {
	sig := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	idx := bytes.Index(raw, sig)
	if idx < 0 || len(raw)-idx < 24 {
		return nil, 0, 0, false
	}
	data := raw[idx:]
	if string(data[12:16]) != "IHDR" {
		return nil, 0, 0, false
	}
	w := int(binary.BigEndian.Uint32(data[16:20]))
	h := int(binary.BigEndian.Uint32(data[20:24]))
	return data, w, h, true
}
