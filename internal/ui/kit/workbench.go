package kit

import (
	"path/filepath"
	"strings"
)

const (
	WorkbenchModeDir  = "dir"
	WorkbenchModeHost = "host"
)

// CleanWorkbenchRoot normalizes a directory root for stable standalone workbench keys.
func CleanWorkbenchRoot(serverID, rootPath string) string {
	trimmed := strings.TrimSpace(rootPath)
	if trimmed == "" || trimmed == "~" {
		return trimmed
	}
	if NormalizeServerID(serverID) == LocalServerID {
		return filepath.Clean(trimmed)
	}
	return CleanRemoteOrLocalPath(trimmed)
}

// WorkbenchKeyForDir returns the canonical identity key for a directory workbench.
func WorkbenchKeyForDir(serverID, rootPath string) string {
	sid := NormalizeServerID(serverID)
	clean := CleanWorkbenchRoot(sid, rootPath)
	if clean == "" {
		return ""
	}
	return "wb:dir:" + sid + ":" + clean
}

// WorkbenchKeyForHost returns the canonical identity key for a host/device workbench.
func WorkbenchKeyForHost(serverID string) string {
	sid := NormalizeServerID(serverID)
	return "wb:host:" + sid
}

// IsStandaloneWorkbenchBlock reports whether blk is the primary RightPanel surface of a standalone workbench.
func IsStandaloneWorkbenchBlock(blk *UIBlock) bool {
	return blk != nil && blk.Kind == BlockKindRightPanel && blk.WorkbenchKey != ""
}

// IsWorkbenchDockedChatBlock reports whether blk is the on-demand docked AI pane of a standalone workbench.
func IsWorkbenchDockedChatBlock(blk *UIBlock) bool {
	return blk != nil && blk.Kind == BlockKindAgentChat && blk.WorkbenchKey != ""
}
