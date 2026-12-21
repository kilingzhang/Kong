//go:build !ios && !android

package daemonctl

import (
	"encoding/xml"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// resolveOwnerBundleID returns the app bundle that owns this server process.
// The desktop app runs as .../Kong.app/Contents/MacOS/Kong, while a CLI can
// run as .../Kong.app/Contents/Helpers/kong. Both must name the outer Kong app,
// never the nested Kong Server helper.
func resolveOwnerBundleID(explicit string) string {
	if id := validOwnerBundleID(explicit); id != "" {
		return id
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return ownerBundleIDFromExecutable(exe)
}

func validOwnerBundleID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\r\n") || id == kongproto.ServerBundleID {
		return ""
	}
	return id
}

func ownerBundleIDFromExecutable(exe string) string {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	for dir := filepath.Dir(exe); ; dir = filepath.Dir(dir) {
		if isAppBundle(dir) {
			if id := bundleIdentifierAtApp(dir); id != "" && id != kongproto.ServerBundleID {
				return id
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
	}
}

// ownerAppBundleForHelper returns the enclosing host app for a nested helper.
// A standalone helper archive has no host app and therefore returns empty.
func ownerAppBundleForHelper(helperApp string) string {
	helperApp = strings.TrimSpace(helperApp)
	if helperApp == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(helperApp); err == nil {
		helperApp = resolved
	}
	for dir := filepath.Dir(helperApp); ; dir = filepath.Dir(dir) {
		if isAppBundle(dir) && dir != helperApp {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
	}
}

func (c Config) associatedBundleIdentifiers() []string {
	if id := validOwnerBundleID(c.OwnerBundleID); id != "" {
		return []string{id}
	}
	return nil
}

const (
	fskitExtensionBundleName = "KongFSKitExtension.appex"
	winfspMSIFileName        = "winfsp.msi"
	// appExeName is the Windows app, installed beside KongServer.exe.
	appExeName = "Kong.exe"
)

// ownerMountComponentEnv names the per-OS component the remote workspace mount
// needs and the launcher can find: the file system extension in the Kong.app on
// macOS and the WinFsp installer next to KongServer.exe on Windows.
func ownerMountComponentEnv(exePath string) map[string]string {
	env := ownerFSKitAppexEnv(exePath)
	for name, value := range ownerWinFspMSIEnv(exePath) {
		if env == nil {
			env = make(map[string]string, 1)
		}
		env[name] = value
	}
	return env
}

// ownerAppExecutableEnv names the executable of the Kong app that holds
// exePath: Contents/MacOS/<CFBundleExecutable> of the Kong.app holding the
// app's code (libKongCore.dylib) on macOS, Kong.exe beside KongServer.exe on
// Windows. The server starts it headless to draw kong-ui previews. A server
// that is not part of an app, as a bare build or a Linux install, gets
// nothing and previews without a screenshot.
func ownerAppExecutableEnv(exePath string) map[string]string {
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	if app := ownerAppExecutable(runtime.GOOS, exePath); app != "" {
		return map[string]string{kongproto.EnvAppExecutable: app}
	}
	return nil
}

func ownerAppExecutable(goos, exePath string) string {
	if goos == "windows" {
		app := filepath.Join(filepath.Dir(exePath), appExeName)
		if isRegularFile(app) {
			return app
		}
		return ""
	}
	for dir := filepath.Dir(exePath); ; dir = filepath.Dir(dir) {
		if isAppBundle(dir) && isRegularFile(filepath.Join(dir, "Contents", "Frameworks", "libKongCore.dylib")) {
			name, _ := parsePlistRoot(readFileOrNil(filepath.Join(dir, "Contents", "Info.plist")))["CFBundleExecutable"].(string)
			if name = strings.TrimSpace(name); name != "" && !strings.ContainsAny(name, `/\`) {
				if app := filepath.Join(dir, "Contents", "MacOS", name); isRegularFile(app) {
					return app
				}
			}
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
	}
}

func readFileOrNil(path string) []byte {
	raw, _ := os.ReadFile(path)
	return raw
}

// ownerWinFspMSIEnv names the WinFsp installer in the install directory that
// holds exePath. The staged helper runs from the state directory and could not
// find it by looking beside itself. Builds without the installer return nothing.
func ownerWinFspMSIEnv(exePath string) map[string]string {
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return nil
	}
	msi := filepath.Join(filepath.Dir(exePath), "drivers", "winfsp", winfspMSIFileName)
	if info, err := os.Stat(msi); err == nil && !info.IsDir() {
		return map[string]string{kongproto.EnvWinFspMSIPath: msi}
	}
	return nil
}

// ownerFSKitAppexEnv names the file system extension shipped in the Kong.app
// that owns exePath. The server helper runs from a staged copy under the state
// directory, where walking up from its own executable never reaches the host
// app, so the launcher hands the extension path over in the environment.
// Builds without the extension return no variables.
func ownerFSKitAppexEnv(exePath string) map[string]string {
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	for dir := filepath.Dir(exePath); ; dir = filepath.Dir(dir) {
		if isAppBundle(dir) {
			appex := filepath.Join(dir, "Contents", "Extensions", fskitExtensionBundleName)
			if info, err := os.Stat(appex); err == nil && info.IsDir() {
				return map[string]string{kongproto.EnvFSKitAppexPath: appex}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
	}
}

func isAppBundle(path string) bool {
	if !strings.HasSuffix(path, ".app") {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func bundleIdentifierAtApp(app string) string {
	raw, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	value, _ := parsePlistRoot(raw)["CFBundleIdentifier"].(string)
	return strings.TrimSpace(value)
}

type plistStringArray struct {
	Values []string `xml:"string"`
}

// parsePlistRoot extracts the top-level scalar and string-array values used by
// Kong's Info.plist and entitlement checks. It intentionally ignores nested
// dictionaries; binary plists are not produced by any Kong build path.
func parsePlistRoot(raw []byte) map[string]any {
	out := make(map[string]any)
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	inRoot := false
	pendingKey := ""
	for {
		token, err := dec.Token()
		if err != nil {
			return out
		}
		switch value := token.(type) {
		case xml.StartElement:
			switch value.Name.Local {
			case "dict":
				if inRoot {
					_ = dec.Skip()
					pendingKey = ""
					continue
				}
				inRoot = true
			case "key":
				if !inRoot {
					continue
				}
				var key string
				if dec.DecodeElement(&key, &value) == nil {
					pendingKey = strings.TrimSpace(key)
				}
			case "string", "integer":
				if !inRoot || pendingKey == "" {
					continue
				}
				var text string
				if dec.DecodeElement(&text, &value) == nil {
					out[pendingKey] = strings.TrimSpace(text)
				}
				pendingKey = ""
			case "true", "false":
				if !inRoot || pendingKey == "" {
					continue
				}
				out[pendingKey] = value.Name.Local == "true"
				pendingKey = ""
			case "array":
				if !inRoot || pendingKey == "" {
					continue
				}
				var values plistStringArray
				if dec.DecodeElement(&values, &value) == nil {
					out[pendingKey] = values.Values
				}
				pendingKey = ""
			default:
				if inRoot && pendingKey != "" {
					_ = dec.Skip()
					pendingKey = ""
				}
			}
		case xml.EndElement:
			if value.Name.Local == "dict" && inRoot {
				inRoot = false
				pendingKey = ""
			}
		}
	}
}
