//go:build !ios && !android

package daemonctl

import (
	"encoding/xml"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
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
