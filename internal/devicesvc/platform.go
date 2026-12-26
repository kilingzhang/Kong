//go:build !ios && !android

package devicesvc

import (
	"bytes"
	"context"
	"fmt"
	"kong/internal/childproc"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type AndroidSDKInfo struct {
	Root             string
	ADB              bool
	Emulator         bool
	AVDManager       bool
	LegacyAVDManager bool
}

var (
	reEmulatedWord  = regexp.MustCompile(`\bemulated\b`)
	reImagefileWord = regexp.MustCompile(`\bimagefile\b`)
	reLibx264Line   = regexp.MustCompile(`(?m)^\s*V\S*[ \t]+libx264(?:[ \t]|$)`)
)

// DetectXcodeDeveloperDir resolves a working DEVELOPER_DIR for xcrun simctl on macOS.
// When the active xcode-select path points to CommandLineTools while full Xcode.app is
// installed, it returns the working Xcode Developer directory so simctl and expo-device-hub
// discover iOS Simulators automatically.
func DetectXcodeDeveloperDir(ctx context.Context, baseEnv []string) (developerDir string, ok bool) {
	if runtime.GOOS != "darwin" {
		return "", false
	}
	xcrunBin := resolveCommandInEnv("xcrun", baseEnv)
	if xcrunBin == "" {
		xcrunBin = "/usr/bin/xcrun"
		if _, err := os.Stat(xcrunBin); err != nil {
			return "", false
		}
	}
	if checkSimctlWithEnv(ctx, xcrunBin, baseEnv) {
		return envValue(baseEnv, "DEVELOPER_DIR"), true
	}

	candidates := collectXcodeDeveloperDirs()
	for _, cand := range candidates {
		testEnv := setEnvValue(append([]string(nil), baseEnv...), "DEVELOPER_DIR", cand)
		if checkSimctlWithEnv(ctx, xcrunBin, testEnv) {
			return cand, true
		}
	}
	return "", false
}

func checkSimctlWithEnv(ctx context.Context, xcrunBin string, env []string) bool {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := childproc.Command(cctx, xcrunBin, "simctl", "help")
	cmd.Env = env
	return cmd.Run() == nil
}

func collectXcodeDeveloperDirs() []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(dir string) {
		if _, ok := seen[dir]; ok {
			return
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			if _, sErr := os.Stat(filepath.Join(dir, "usr", "bin", "simctl")); sErr == nil {
				seen[dir] = struct{}{}
				out = append(out, dir)
			}
		}
	}
	add("/Applications/Xcode.app/Contents/Developer")
	if entries, err := os.ReadDir("/Applications"); err == nil {
		var xcodes []string
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasPrefix(name, "Xcode") && strings.HasSuffix(name, ".app") {
				xcodes = append(xcodes, filepath.Join("/Applications", name, "Contents", "Developer"))
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(xcodes)))
		for _, p := range xcodes {
			add(p)
		}
	}
	return out
}

func DetectAndroidSDK(baseEnv []string) AndroidSDKInfo {
	windows := runtime.GOOS == "windows"
	home := envValue(baseEnv, "HOME")
	if home == "" {
		home = envValue(baseEnv, "USERPROFILE")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	adbBin := "adb"
	emuBin := "emulator"
	avdBin := "avdmanager"
	if windows {
		adbBin = "adb.exe"
		emuBin = "emulator.exe"
		avdBin = "avdmanager.bat"
	}
	exists := func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}
	inspect := func(root string) AndroidSDKInfo {
		adb := exists(filepath.Join(root, "platform-tools", adbBin))
		emu := exists(filepath.Join(root, "emulator", emuBin))
		avd := exists(filepath.Join(root, "cmdline-tools", "latest", "bin", avdBin))
		legacy := !avd && exists(filepath.Join(root, "tools", "bin", avdBin))
		return AndroidSDKInfo{
			Root:             root,
			ADB:              adb,
			Emulator:         emu,
			AVDManager:       avd,
			LegacyAVDManager: legacy,
		}
	}

	var explicit []string
	for _, k := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := strings.TrimSpace(envValue(baseEnv, k)); v != "" {
			explicit = append(explicit, v)
		}
	}
	candidates := append([]string(nil), explicit...)
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, "Library", "Android", "sdk"),
			filepath.Join(home, "Android", "Sdk"),
		)
	}
	localAppData := envValue(baseEnv, "LOCALAPPDATA")
	if localAppData == "" && home != "" {
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	if localAppData != "" {
		candidates = append(candidates, filepath.Join(localAppData, "Android", "Sdk"))
	}

	for _, root := range candidates {
		sdk := inspect(root)
		if sdk.ADB || sdk.Emulator {
			return sdk
		}
	}
	// Consult PATH entries only after standard SDK locations miss.
	pathVal := envValue(baseEnv, "PATH")
	if pathVal == "" && windows {
		pathVal = envValue(baseEnv, "Path")
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			continue
		}
		adbPath := filepath.Join(dir, adbBin)
		if !exists(adbPath) {
			continue
		}
		resolved := adbPath
		if r, err := filepath.EvalSymlinks(adbPath); err == nil && r != "" {
			resolved = r
		}
		root := filepath.Dir(filepath.Dir(resolved))
		sdk := inspect(root)
		if sdk.ADB || sdk.Emulator {
			return sdk
		}
	}
	if len(explicit) > 0 {
		return inspect(explicit[0])
	}
	return AndroidSDKInfo{}
}

func LocalPlatformAvailability(ctx context.Context, baseEnv []string, platform kongproto.Platform) kongproto.PlatformAvailability {
	if platform == kongproto.PlatformIOS {
		if runtime.GOOS != "darwin" {
			return kongproto.PlatformAvailability{
				Platform:  kongproto.PlatformIOS,
				Available: false,
				Reason:    "iOS Simulators need macOS with Xcode.",
			}
		}
		if _, ok := DetectXcodeDeveloperDir(ctx, baseEnv); !ok {
			if resolveCommandInEnv("xcrun", baseEnv) == "" {
				return kongproto.PlatformAvailability{
					Platform:  kongproto.PlatformIOS,
					Available: false,
					Reason:    "Xcode command line tools were not found.",
				}
			}
			return kongproto.PlatformAvailability{
				Platform:  kongproto.PlatformIOS,
				Available: false,
				Reason:    "Xcode with simctl was not found. Install Xcode from the App Store or run xcode-select.",
			}
		}
		return kongproto.PlatformAvailability{Platform: kongproto.PlatformIOS, Available: true}
	}

	sdk := DetectAndroidSDK(baseEnv)
	if sdk.Root == "" {
		return kongproto.PlatformAvailability{
			Platform:  kongproto.PlatformAndroid,
			Available: false,
			Reason:    "Android SDK was not found. Install it with Android Studio or set ANDROID_HOME to your SDK directory.",
		}
	}
	if !sdk.ADB {
		return kongproto.PlatformAvailability{
			Platform:  kongproto.PlatformAndroid,
			Available: false,
			Reason:    fmt.Sprintf("Android SDK Platform-Tools are missing from %s. Install them in Android Studio's SDK Manager.", sdk.Root),
		}
	}
	if !sdk.Emulator {
		return kongproto.PlatformAvailability{
			Platform:  kongproto.PlatformAndroid,
			Available: false,
			Reason:    fmt.Sprintf("Android Emulator is missing from %s. Install them in Android Studio's SDK Manager.", sdk.Root),
		}
	}
	if !sdk.AVDManager {
		if sdk.LegacyAVDManager {
			return kongproto.PlatformAvailability{
				Platform:  kongproto.PlatformAndroid,
				Available: false,
				Reason:    fmt.Sprintf("The Android SDK command-line tools in %s appear to be an older, unsupported version. Install Android SDK Command-line Tools (latest) in Android Studio's SDK Manager under SDK Tools.", sdk.Root),
			}
		}
		return kongproto.PlatformAvailability{
			Platform:  kongproto.PlatformAndroid,
			Available: false,
			Reason:    fmt.Sprintf("Android SDK Command-line Tools (latest) are missing from %s. Install them in Android Studio's SDK Manager.", sdk.Root),
		}
	}
	return kongproto.PlatformAvailability{Platform: kongproto.PlatformAndroid, Available: true}
}

func BuildHostEnvironment(baseEnv []string, developerDir, sdkRoot string, nodePath string) []string {
	env := append([]string(nil), baseEnv...)
	pathParts := []string{}
	if sdkRoot != "" {
		env = setEnvValue(env, "ANDROID_HOME", sdkRoot)
		pathParts = append(pathParts,
			filepath.Join(sdkRoot, "platform-tools"),
			filepath.Join(sdkRoot, "emulator"),
		)
	}
	if nodePath != "" {
		pathParts = append(pathParts, filepath.Dir(nodePath))
	}
	curPath := envValue(env, "PATH")
	if curPath != "" {
		pathParts = append(pathParts, curPath)
	}
	if runtime.GOOS == "darwin" {
		if developerDir != "" {
			env = setEnvValue(env, "DEVELOPER_DIR", developerDir)
		}
		pathParts = append(pathParts, "/opt/homebrew/bin", "/usr/local/bin")
	}
	if len(pathParts) > 0 {
		env = setEnvValue(env, "PATH", strings.Join(pathParts, string(os.PathListSeparator)))
	}
	return env
}

func BuildHubEnvironment(ctx context.Context, hostEnv []string) []string {
	env := append([]string(nil), hostEnv...)
	env = setEnvValue(env, "FORCE_COLOR", "0")
	env = setEnvValue(env, "NO_COLOR", "1")
	if sdkRoot := envValue(env, "ANDROID_HOME"); sdkRoot != "" {
		emuBin := "emulator"
		if runtime.GOOS == "windows" {
			emuBin = "emulator.exe"
		}
		emulatorPath := filepath.Join(sdkRoot, "emulator", emuBin)
		var overrides []string
		for _, facing := range []string{"front", "back"} {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			//archlint:allow ARCH-SUBPROC fixed 2-facing (front/back) emulator camera probe
			cmd := childproc.Command(cctx, emulatorPath, "-help-camera-"+facing)
			cmd.Env = env
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			err := cmd.Run()
			cancel()
			text := out.String()
			if err == nil && reEmulatedWord.MatchString(text) && !reImagefileWord.MatchString(text) {
				overrides = append(overrides, "-camera-"+facing+" emulated")
			}
		}
		if len(overrides) > 0 {
			existing := strings.TrimSpace(envValue(env, "EXPO_DEVICE_HUB_EMULATOR_EXTRA_ARGS"))
			joined := strings.Join(overrides, " ")
			if existing != "" {
				joined = joined + " " + existing
			}
			env = setEnvValue(env, "EXPO_DEVICE_HUB_EMULATOR_EXTRA_ARGS", joined)
		}
	}
	if runtime.GOOS == "linux" && envValue(env, "XDG_RUNTIME_DIR") == "" {
		uid := os.Getuid()
		if uid >= 0 {
			runtimeDir := "/run/user/" + strconv.Itoa(uid)
			if info, err := os.Stat(runtimeDir); err == nil && info.IsDir() {
				env = setEnvValue(env, "XDG_RUNTIME_DIR", runtimeDir)
			}
		}
	}
	return env
}

func CheckAndroidFFmpegLibx264(ctx context.Context, nodePath string, run RunFunc) error {
	script := `const { spawnSync } = require("node:child_process");
const result = spawnSync(process.env.SERVE_EMU_FFMPEG?.trim() || "ffmpeg", ["-hide_banner", "-encoders"], {
  stdio: "inherit", timeout: 10000, killSignal: "SIGKILL",
});
process.exitCode = result.error ? 1 : (result.status ?? 1);`
	res := run(ctx, nodePath, []string{"-e", script}, RunOptions{Timeout: 12 * time.Second})
	if res.Code != 0 {
		return fmt.Errorf("Android emulator video needs working ffmpeg with the libx264 encoder. Install it on the device host's PATH or set SERVE_EMU_FFMPEG there, then retry opening the emulator.")
	}
	if !reLibx264Line.MatchString(res.Stdout + "\n" + res.Stderr) {
		return fmt.Errorf("Android emulator video needs the libx264 encoder. Install an ffmpeg build that includes libx264 on the device host, then retry opening the emulator.")
	}
	return nil
}
