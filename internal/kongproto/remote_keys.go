package kongproto

import (
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// RemoteKey is a key in the row of an app in remote control: one that Kong
// brings, by its ID, or one of the user's own, which has a name and a shortcut.
type RemoteKey struct {
	ID   string   `json:"id,omitempty"`
	Name string   `json:"name,omitempty"`
	Key  string   `json:"key,omitempty"`
	Mods []string `json:"mods,omitempty"`
}

const (
	maxRemoteKeyRows    = 100
	maxRemoteKeysPerRow = 40
	maxRemoteKeyName    = 40
)

// remoteKeyMods are the modifiers a key can have, in the order they are written.
var remoteKeyMods = []string{"ctrl", "alt", "shift", "cmd"}

// Clean trims k. It reports false for a key that does nothing.
func (k RemoteKey) Clean() (RemoteKey, bool) {
	if id := strings.TrimSpace(k.ID); id != "" {
		return RemoteKey{ID: id}, true
	}
	out := RemoteKey{Name: strings.Join(strings.Fields(k.Name), " "), Key: strings.ToLower(strings.TrimSpace(k.Key))}
	if utf8.RuneCountInString(out.Name) > maxRemoteKeyName {
		out.Name = string([]rune(out.Name)[:maxRemoteKeyName])
	}
	for _, mod := range remoteKeyMods {
		if slices.Contains(k.Mods, mod) {
			out.Mods = append(out.Mods, mod)
		}
	}
	return out, out.Key != ""
}

// Same reports whether both keys do the same.
func (k RemoteKey) Same(o RemoteKey) bool {
	return k.ID == o.ID && k.Key == o.Key && slices.Equal(k.Mods, o.Mods)
}

// CleanRemoteKeyRows drops what cannot be used from the rows of keys. A row the
// user emptied stays, empty.
func CleanRemoteKeyRows(rows map[string][]RemoteKey) map[string][]RemoteKey {
	out := make(map[string][]RemoteKey, len(rows))
	for _, app := range slices.Sorted(maps.Keys(rows)) {
		name := strings.ToLower(strings.TrimSpace(app))
		if name == "" || len(out) == maxRemoteKeyRows {
			continue
		}
		row := []RemoteKey{}
		for _, k := range rows[app] {
			clean, ok := k.Clean()
			if ok && len(row) < maxRemoteKeysPerRow && !slices.ContainsFunc(row, clean.Same) {
				row = append(row, clean)
			}
		}
		out[name] = row
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
