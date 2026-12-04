package gateway

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"kong/internal/client/prefs"
)

// ClientPreferencesFileName holds this installation's device-local settings
// beside the client cache. The name stays distinct from the retired
// preferences.json so an old stateless-client file is never read or rewritten.
const ClientPreferencesFileName = "client-preferences.json"

// ClientPreferencesPath returns the device-local preferences file path.
func ClientPreferencesPath() string {
	dir := ClientDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, ClientPreferencesFileName)
}

// LoadDevicePreferences reads this installation's device-local settings.
func LoadDevicePreferences() (prefs.DevicePreferences, bool) {
	d, ok, _ := LoadDevicePreferencesChecked()
	return d, ok
}

// LoadDevicePreferencesChecked is LoadDevicePreferences with the read or decode
// error exposed so the caller can report a damaged settings file instead of
// silently replacing it with defaults on the next save.
func LoadDevicePreferencesChecked() (prefs.DevicePreferences, bool, error) {
	path := ClientPreferencesPath()
	if path == "" {
		return prefs.DevicePreferences{}, false, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return prefs.DevicePreferences{}, false, nil
		}
		return prefs.DevicePreferences{}, false, err
	}
	var d prefs.DevicePreferences
	if err := json.Unmarshal(raw, &d); err != nil {
		return prefs.DevicePreferences{}, false, err
	}
	d.Normalize()
	return d, true, nil
}

// SaveDevicePreferences atomically persists this installation's device-local
// settings.
func SaveDevicePreferences(d prefs.DevicePreferences) error {
	path := ClientPreferencesPath()
	if path == "" {
		return errors.New("client preferences path unavailable")
	}
	d.Normalize()
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
