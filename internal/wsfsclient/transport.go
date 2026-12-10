//go:build !ios && !android

package wsfsclient

import (
	"context"
	"io"
	"strings"
)

const (
	// VirtualNoIndexFile marks the mount root to suppress Spotlight indexing.
	VirtualNoIndexFile = ".metadata_never_index"
	// VirtualExtraDir projects authorized host ExtraRoots under the workspace root.
	VirtualExtraDir = ".kong-extra"
)

// Transport abstracts kong.control.v1 RPC and streaming requests to Workspace Host A
// so wsfsclient stays L0-clean without importing kongrpc.
type Transport interface {
	Call(ctx context.Context, method string, in any, out any) error
	OpenChangesStream(ctx context.Context, attachmentID, capabilityToken string) (io.ReadCloser, error)
}

// ParseVirtualPath resolves a mount-relative slash path into either:
// - special ("no_index", "extra_dir")
// - (rootAlias, remoteRelPath) for Host A wsfs.* RPCs.
func ParseVirtualPath(rel string) (rootAlias string, remotePath string, special string) {
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/"), "/")
	if clean == "" || clean == "." {
		return "", ".", ""
	}
	if clean == VirtualNoIndexFile {
		return "", VirtualNoIndexFile, "no_index"
	}
	if clean == VirtualExtraDir {
		return "", VirtualExtraDir, "extra_dir"
	}
	if rest, ok := strings.CutPrefix(clean, VirtualExtraDir+"/"); ok {
		alias, sub, hasSub := strings.Cut(rest, "/")
		if alias == "" {
			return "", VirtualExtraDir, "extra_dir"
		}
		if !hasSub || sub == "" {
			return alias, ".", ""
		}
		return alias, sub, ""
	}
	return "", clean, ""
}
