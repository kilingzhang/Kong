//go:build !ios && !android

package acp

import (
	"slices"
	"strings"

	"github.com/kilingzhang/acp-sdk-go/protocol"
)

// sessionGrantKey names what "Allow for session" covers for call: the same
// command in the same folder, edits to the same files, or else the same tool.
// It is empty when the call says too little to recognize it again.
func sessionGrantKey(call protocol.PermissionToolCall, cwd string) string {
	kind := strings.ToLower(strings.TrimSpace(call.Kind))
	if command, dir := protocol.ParseToolRawInput(call.RawInput); command != "" {
		if dir == "" {
			dir = cwd
		}
		return strings.Join([]string{"command", dir, command}, "\x00")
	}
	title := strings.TrimSpace(call.Title)
	switch kind {
	case "execute":
		// The title may be a name every command shares.
		if raw := strings.TrimSpace(string(call.RawInput)); raw != "" && raw != "null" {
			return strings.Join([]string{"execute", title, raw}, "\x00")
		}
		return ""
	case "edit", "write", "file_change", "delete", "move":
		var paths []string
		for _, loc := range call.Locations {
			if p := strings.TrimSpace(loc.Path); p != "" {
				paths = append(paths, p)
			}
		}
		if len(paths) == 0 {
			return ""
		}
		slices.Sort(paths)
		return strings.Join(append([]string{kind}, slices.Compact(paths)...), "\x00")
	}
	if title == "" {
		return ""
	}
	return strings.Join([]string{"tool", kind, title}, "\x00")
}
