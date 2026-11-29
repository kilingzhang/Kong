//go:build !ios && !android

package devicesvc

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/kongproto"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	iosTextSizes = map[string]string{
		"small":       "small",
		"default":     "large",
		"large":       "extra-extra-large",
		"extra-large": "accessibility-large",
	}
	androidTextSizes = map[string]string{
		"small":       "0.85",
		"default":     "1.0",
		"large":       "1.15",
		"extra-large": "1.3",
	}
	iosToggleOptions = map[string]string{
		"reduceMotion":       "reduce-motion",
		"increaseContrast":   "increase-contrast",
		"reduceTransparency": "reduce-transparency",
		"showBorders":        "show-borders",
		"voiceOver":          "voiceover",
	}
	iosTCCServices = map[string]string{
		"camera":        "camera",
		"microphone":    "microphone",
		"photos":        "photos",
		"contacts":      "contacts",
		"calendar":      "calendar",
		"reminders":     "reminders",
		"location":      "location",
		"motion":        "motion",
		"media-library": "media-library",
		"faceid":        "faceid",
	}
	androidPermissions = map[string][]string{
		"camera":        {"android.permission.CAMERA"},
		"microphone":    {"android.permission.RECORD_AUDIO"},
		"photos":        {"android.permission.READ_MEDIA_IMAGES", "android.permission.READ_EXTERNAL_STORAGE"},
		"contacts":      {"android.permission.READ_CONTACTS", "android.permission.WRITE_CONTACTS"},
		"calendar":      {"android.permission.READ_CALENDAR", "android.permission.WRITE_CALENDAR"},
		"location":      {"android.permission.ACCESS_FINE_LOCATION", "android.permission.ACCESS_COARSE_LOCATION"},
		"notifications": {"android.permission.POST_NOTIFICATIONS"},
		"motion":        {"android.permission.ACTIVITY_RECOGNITION"},
	}
	androidGravity = map[string]string{
		"portrait":             "0:9.81:0",
		"landscape_left":       "9.81:0:0",
		"portrait_upside_down": "0:-9.81:0",
		"landscape_right":      "-9.81:0:0",
	}
	androidRotation = map[string]string{
		"portrait":             "0",
		"landscape_left":       "1",
		"portrait_upside_down": "2",
		"landscape_right":      "3",
	}
	androidLandscapeNativeRotation = map[string]string{
		"portrait":             "landscape_right",
		"landscape_left":       "portrait",
		"portrait_upside_down": "landscape_left",
		"landscape_right":      "portrait_upside_down",
	}
	reAndroidShellSafe = regexp.MustCompile(`^[\w@%+=:,./-]+$`)
	reWMSize           = regexp.MustCompile(`size: (\d+)x(\d+)`)
	reAndroidFocus     = regexp.MustCompile(`m(?:CurrentFocus|FocusedApp)=\w+\{[^ ]+ u\d+ ([^/ ]+)/`)
)

func textSizeFromIOS(category string) string {
	for k, v := range iosTextSizes {
		if v == category {
			return k
		}
	}
	if strings.HasPrefix(category, "accessibility") {
		return "extra-large"
	}
	if category == "extra-small" || category == "small" || category == "medium" {
		return "small"
	}
	if strings.Contains(category, "extra") {
		return "large"
	}
	return "default"
}

func textSizeFromAndroid(scale float64) string {
	if scale <= 0.9 {
		return "small"
	}
	if scale >= 1.25 {
		return "extra-large"
	}
	if scale >= 1.1 {
		return "large"
	}
	return "default"
}

func androidShellWord(value string) string {
	if reAndroidShellSafe.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func isLandscapeNative(wmSize string) bool {
	matches := reWMSize.FindAllStringSubmatch(wmSize, -1)
	if len(matches) == 0 {
		return false
	}
	last := matches[len(matches)-1]
	w, _ := strconv.Atoi(last[1])
	h, _ := strconv.Atoi(last[2])
	return w > h
}

func checkRunOK(res RunResult, op string) (string, error) {
	if res.Code == 0 {
		return res.Stdout, nil
	}
	detail := strings.TrimSpace(res.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(res.Stdout)
	}
	if detail != "" {
		return "", fmt.Errorf("device %s failed (exit code %d): %s", op, res.Code, detail)
	}
	return "", fmt.Errorf("device %s failed (exit code %d)", op, res.Code)
}

func runSimctl(ctx context.Context, run RunFunc, udid string, args []string, op string) (string, error) {
	full := make([]string, 0, len(args)+2)
	full = append(full, "simctl")
	if len(args) > 0 {
		full = append(full, args[0], udid)
		full = append(full, args[1:]...)
	}
	return checkRunOK(run(ctx, "xcrun", full, RunOptions{Timeout: 20 * time.Second}), op)
}

func runAXSettings(ctx context.Context, ready *HostReady, udid string, args []string) (string, error) {
	if ready.Helpers.ServeSimAxSettings == "" {
		return "", fmt.Errorf("device accessibility requires a helper missing from this install")
	}
	full := append([]string{"simctl", "spawn", udid, ready.Helpers.ServeSimAxSettings}, args...)
	return checkRunOK(ready.Run(ctx, "xcrun", full, RunOptions{Timeout: 15 * time.Second}), "accessibility")
}

func RunDeviceAction(ctx context.Context, ready *HostReady, platform kongproto.Platform, input kongproto.ActionInput) error {
	if platform == kongproto.PlatformIOS {
		return runIOSAction(ctx, ready, input)
	}
	return runAndroidAction(ctx, ready.Run, input)
}

func runIOSAction(ctx context.Context, ready *HostReady, input kongproto.ActionInput) error {
	udid := input.DeviceID
	run := ready.Run
	switch input.Type {
	case "setAppearance":
		if input.Value != "light" && input.Value != "dark" {
			return fmt.Errorf("invalid appearance %q", input.Value)
		}
		_, err := runSimctl(ctx, run, udid, []string{"ui", "appearance", input.Value}, "appearance")
		return err
	case "setTextSize":
		mapped, ok := iosTextSizes[input.Value]
		if !ok {
			return fmt.Errorf("invalid text size %q", input.Value)
		}
		_, err := runSimctl(ctx, run, udid, []string{"ui", "content_size", mapped}, "text size")
		return err
	case "setToggle":
		val := false
		if input.BoolValue != nil {
			val = *input.BoolValue
		} else {
			val = strings.EqualFold(input.Value, "true") || strings.EqualFold(input.Value, "on")
		}
		if input.Setting == "increaseContrast" {
			state := "disabled"
			if val {
				state = "enabled"
			}
			_, err := runSimctl(ctx, run, udid, []string{"ui", "increase_contrast", state}, "increase contrast")
			return err
		}
		opt, ok := iosToggleOptions[input.Setting]
		if !ok {
			return fmt.Errorf("toggle %q is not supported on ios", input.Setting)
		}
		onOff := "off"
		if val {
			onOff = "on"
		}
		_, err := runAXSettings(ctx, ready, udid, []string{"set", opt, onOff})
		return err
	case "setLiquidGlass":
		if input.Value != "clear" && input.Value != "tinted" {
			return fmt.Errorf("invalid liquidGlass value %q", input.Value)
		}
		_, err := runAXSettings(ctx, ready, udid, []string{"set", "liquid-glass", input.Value})
		return err
	case "setColorFilter":
		switch input.Value {
		case "none", "grayscale", "red-green", "green-red", "blue-yellow":
		default:
			return fmt.Errorf("invalid colorFilter %q", input.Value)
		}
		_, err := runAXSettings(ctx, ready, udid, []string{"set", "color-filter", input.Value})
		return err
	case "setLocation":
		if input.Latitude < -90 || input.Latitude > 90 || input.Longitude < -180 || input.Longitude > 180 {
			return fmt.Errorf("coordinates out of range")
		}
		_, err := runSimctl(ctx, run, udid, []string{"location", "set", fmt.Sprintf("%v,%v", input.Latitude, input.Longitude)}, "location")
		return err
	case "clearLocation":
		_, err := runSimctl(ctx, run, udid, []string{"location", "clear"}, "location")
		return err
	case "setPermission":
		if input.Decision != "grant" && input.Decision != "revoke" && input.Decision != "reset" {
			return fmt.Errorf("invalid permission decision %q", input.Decision)
		}
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		if input.Permission == "notifications" {
			if ready.Helpers.ServeSimCLI == "" {
				return fmt.Errorf("notification permissions require serve-sim CLI helper")
			}
			_, err := checkRunOK(run(ctx, ready.NodePath, []string{
				ready.Helpers.ServeSimCLI,
				"permissions", input.Decision, input.Permission, input.AppID, "-d", udid,
			}, RunOptions{Timeout: 15 * time.Second}), "permission")
			return err
		}
		svc, ok := iosTCCServices[input.Permission]
		if !ok {
			return fmt.Errorf("permission %q is not supported on ios", input.Permission)
		}
		_, err := runSimctl(ctx, run, udid, []string{"privacy", input.Decision, svc, input.AppID}, "permission")
		return err
	case "openUrl":
		if strings.TrimSpace(input.URL) == "" {
			return fmt.Errorf("url is required")
		}
		_, err := runSimctl(ctx, run, udid, []string{"openurl", strings.TrimSpace(input.URL)}, "open url")
		return err
	case "launchApp":
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		_, err := runSimctl(ctx, run, udid, []string{"launch", strings.TrimSpace(input.AppID)}, "launch")
		return err
	case "terminateApp":
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		_, err := runSimctl(ctx, run, udid, []string{"terminate", strings.TrimSpace(input.AppID)}, "terminate")
		return err
	case "relaunchApp":
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		appID := strings.TrimSpace(input.AppID)
		_, _ = runSimctl(ctx, run, udid, []string{"terminate", appID}, "terminate")
		_, err := runSimctl(ctx, run, udid, []string{"launch", appID}, "launch")
		return err
	case "sendPush":
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		var payloadObj any
		switch p := input.Payload.(type) {
		case string:
			payloadObj = map[string]any{"aps": map[string]any{"alert": p}}
		case nil:
			payloadObj = map[string]any{"aps": map[string]any{"alert": input.Value}}
		default:
			payloadObj = p
		}
		raw, err := json.Marshal(payloadObj)
		if err != nil {
			return fmt.Errorf("encode push payload: %w", err)
		}
		_, err = checkRunOK(run(ctx, "xcrun", []string{"simctl", "push", udid, strings.TrimSpace(input.AppID), "-"}, RunOptions{
			Timeout: 15 * time.Second,
			Stdin:   string(raw),
		}), "push")
		return err
	default:
		return fmt.Errorf("device action %q is not supported on ios", input.Type)
	}
}

func runAndroidAction(ctx context.Context, run RunFunc, input kongproto.ActionInput) error {
	serial := input.DeviceID
	adb := func(args []string, op string) (string, error) {
		full := append([]string{"-s", serial}, args...)
		return checkRunOK(run(ctx, "adb", full, RunOptions{Timeout: 20 * time.Second}), op)
	}
	shell := func(args []string, op string) (string, error) {
		escaped := make([]string, 0, len(args)+1)
		escaped = append(escaped, "shell")
		for _, a := range args {
			escaped = append(escaped, androidShellWord(a))
		}
		return adb(escaped, op)
	}

	switch input.Type {
	case "setAppearance":
		night := "no"
		if input.Value == "dark" {
			night = "yes"
		}
		_, err := shell([]string{"cmd", "uimode", "night", night}, "appearance")
		return err
	case "setTextSize":
		scale, ok := androidTextSizes[input.Value]
		if !ok {
			return fmt.Errorf("invalid text size %q", input.Value)
		}
		_, err := shell([]string{"settings", "put", "system", "font_scale", scale}, "text size")
		return err
	case "setToggle":
		val := false
		if input.BoolValue != nil {
			val = *input.BoolValue
		} else {
			val = strings.EqualFold(input.Value, "true") || strings.EqualFold(input.Value, "on")
		}
		if input.Setting == "networkEnabled" {
			state := "disable"
			if val {
				state = "enable"
			}
			if _, err := shell([]string{"svc", "wifi", state}, "network"); err != nil {
				return err
			}
			_, err := shell([]string{"svc", "data", state}, "network")
			return err
		}
		if input.Setting == "reduceMotion" {
			scale := "1"
			if val {
				scale = "0"
			}
			for _, key := range []string{"animator_duration_scale", "transition_animation_scale", "window_animation_scale"} {
				if _, err := shell([]string{"settings", "put", "global", key, scale}, "reduce motion"); err != nil {
					return err
				}
			}
			return nil
		}
		return fmt.Errorf("toggle %q is not supported on android", input.Setting)
	case "setOrientation":
		if _, ok := androidRotation[input.Value]; !ok {
			return fmt.Errorf("invalid orientation %q", input.Value)
		}
		wmSize, _ := shell([]string{"wm", "size"}, "orientation")
		rot := input.Value
		if isLandscapeNative(wmSize) {
			rot = androidLandscapeNativeRotation[input.Value]
		}
		if strings.HasPrefix(serial, "emulator-") {
			if _, err := shell([]string{"settings", "put", "system", "accelerometer_rotation", "1"}, "orientation"); err != nil {
				return err
			}
			if _, err := shell([]string{"cmd", "window", "user-rotation", "free"}, "orientation"); err != nil {
				return err
			}
			_, err := adb([]string{"emu", "sensor", "set", "acceleration", androidGravity[rot]}, "orientation")
			return err
		}
		_, err := shell([]string{"cmd", "window", "user-rotation", "lock", androidRotation[rot]}, "orientation")
		return err
	case "setLocation":
		if input.Latitude < -90 || input.Latitude > 90 || input.Longitude < -180 || input.Longitude > 180 {
			return fmt.Errorf("coordinates out of range")
		}
		_, err := adb([]string{"emu", "geo", "fix", strconv.FormatFloat(input.Longitude, 'f', -1, 64), strconv.FormatFloat(input.Latitude, 'f', -1, 64)}, "location")
		return err
	case "clearLocation":
		return nil
	case "setPermission":
		perms, ok := androidPermissions[input.Permission]
		if !ok {
			return fmt.Errorf("permission %q is not supported on android", input.Permission)
		}
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		verb := "revoke"
		if input.Decision == "grant" {
			verb = "grant"
		}
		var firstErr error
		anyOK := false
		for _, perm := range perms {
			if _, err := shell([]string{"pm", verb, strings.TrimSpace(input.AppID), perm}, "permission"); err == nil {
				anyOK = true
			} else if firstErr == nil {
				firstErr = err
			}
		}
		if !anyOK && firstErr != nil {
			return firstErr
		}
		return nil
	case "openUrl":
		if strings.TrimSpace(input.URL) == "" {
			return fmt.Errorf("url is required")
		}
		_, err := shell([]string{"am", "start", "-a", "android.intent.action.VIEW", "-d", strings.TrimSpace(input.URL)}, "open url")
		return err
	case "launchApp":
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		_, err := shell([]string{"monkey", "-p", strings.TrimSpace(input.AppID), "-c", "android.intent.category.LAUNCHER", "1"}, "launch")
		return err
	case "terminateApp":
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		_, err := shell([]string{"am", "force-stop", strings.TrimSpace(input.AppID)}, "terminate")
		return err
	case "relaunchApp":
		if strings.TrimSpace(input.AppID) == "" {
			return fmt.Errorf("appId is required")
		}
		appID := strings.TrimSpace(input.AppID)
		_, _ = shell([]string{"am", "force-stop", appID}, "terminate")
		_, err := shell([]string{"monkey", "-p", appID, "-c", "android.intent.category.LAUNCHER", "1"}, "launch")
		return err
	default:
		return fmt.Errorf("device action %q is not supported on android", input.Type)
	}
}

func ReadDeviceDetail(ctx context.Context, ready *HostReady, platform kongproto.Platform, deviceID string) (kongproto.DeviceSettings, *kongproto.ForegroundApp) {
	if platform == kongproto.PlatformIOS {
		return readIOSDetail(ctx, ready, deviceID)
	}
	return readAndroidDetail(ctx, ready.Run, deviceID)
}

func boolPtr(v bool) *bool { return &v }

func parseOnOff(v string) *bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on":
		return boolPtr(true)
	case "off":
		return boolPtr(false)
	default:
		return nil
	}
}

func readIOSDetail(ctx context.Context, ready *HostReady, udid string) (kongproto.DeviceSettings, *kongproto.ForegroundApp) {
	var (
		wg          sync.WaitGroup
		appearance  string
		contentSize string
		contrast    string
		axStatus    map[string]string
	)
	wg.Add(4)
	go func() {
		defer wg.Done()
		if out, err := runSimctl(ctx, ready.Run, udid, []string{"ui", "appearance"}, "appearance"); err == nil {
			appearance = strings.ToLower(strings.TrimSpace(out))
		}
	}()
	go func() {
		defer wg.Done()
		if out, err := runSimctl(ctx, ready.Run, udid, []string{"ui", "content_size"}, "content_size"); err == nil {
			contentSize = strings.ToLower(strings.TrimSpace(out))
		}
	}()
	go func() {
		defer wg.Done()
		if out, err := runSimctl(ctx, ready.Run, udid, []string{"ui", "increase_contrast"}, "increase_contrast"); err == nil {
			contrast = strings.ToLower(strings.TrimSpace(out))
		}
	}()
	go func() {
		defer wg.Done()
		if out, err := runAXSettings(ctx, ready, udid, []string{"status"}); err == nil {
			var parsed map[string]string
			if json.Unmarshal([]byte(out), &parsed) == nil {
				axStatus = parsed
			}
		}
	}()
	wg.Wait()

	var s kongproto.DeviceSettings
	if appearance == "light" || appearance == "dark" {
		s.Appearance = appearance
	}
	if contentSize != "" {
		s.TextSize = textSizeFromIOS(contentSize)
	}
	if contrast != "" {
		s.IncreaseContrast = boolPtr(contrast == "enabled")
	}
	if axStatus != nil {
		s.ReduceMotion = parseOnOff(axStatus["reduce-motion"])
		s.ReduceTransparency = parseOnOff(axStatus["reduce-transparency"])
		s.ShowBorders = parseOnOff(axStatus["show-borders"])
		s.VoiceOver = parseOnOff(axStatus["voiceover"])
		if lg := axStatus["liquid-glass"]; lg == "clear" || lg == "tinted" {
			s.LiquidGlass = lg
		}
		switch cf := axStatus["color-filter"]; cf {
		case "none", "grayscale", "red-green", "green-red", "blue-yellow":
			s.ColorFilter = cf
		}
	}
	return s, nil
}

func readAndroidDetail(ctx context.Context, run RunFunc, serial string) (kongproto.DeviceSettings, *kongproto.ForegroundApp) {
	shellQuiet := func(args ...string) string {
		full := append([]string{"-s", serial, "shell"}, args...)
		res := run(ctx, "adb", full, RunOptions{Timeout: 10 * time.Second})
		if res.Code != 0 {
			return ""
		}
		return strings.TrimSpace(res.Stdout)
	}
	var (
		wg        sync.WaitGroup
		night     string
		fontScale string
		animator  string
		wifi      string
		focusOut  string
	)
	wg.Add(5)
	go func() { defer wg.Done(); night = shellQuiet("cmd", "uimode", "night") }()
	go func() { defer wg.Done(); fontScale = shellQuiet("settings", "get", "system", "font_scale") }()
	go func() { defer wg.Done(); animator = shellQuiet("settings", "get", "global", "animator_duration_scale") }()
	go func() { defer wg.Done(); wifi = shellQuiet("settings", "get", "global", "wifi_on") }()
	go func() { defer wg.Done(); focusOut = shellQuiet("dumpsys", "window") }()
	wg.Wait()

	var s kongproto.DeviceSettings
	if strings.Contains(night, "yes") {
		s.Appearance = "dark"
	} else if strings.Contains(night, "no") {
		s.Appearance = "light"
	}
	if fontScale != "" && fontScale != "null" {
		if f, err := strconv.ParseFloat(fontScale, 64); err == nil {
			s.TextSize = textSizeFromAndroid(f)
		}
	}
	if animator != "" && animator != "null" {
		if f, err := strconv.ParseFloat(animator, 64); err == nil {
			s.ReduceMotion = boolPtr(f == 0)
		}
	}
	if wifi == "1" || wifi == "0" {
		s.NetworkEnabled = boolPtr(wifi == "1")
	}
	var fg *kongproto.ForegroundApp
	if m := reAndroidFocus.FindStringSubmatch(focusOut); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
		fg = &kongproto.ForegroundApp{ID: strings.TrimSpace(m[1])}
	}
	return s, fg
}
