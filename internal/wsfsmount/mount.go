//go:build !ios && !android

package wsfsmount

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

// ErrMountUnavailable is returned when the Runner OS lacks the required
// virtual filesystem capability (macOS FSKit disabled, Linux /dev/fuse missing,
// or Windows WinFsp not installed). Never silently fall back to non-mount modes.
var ErrMountUnavailable = errors.New(kongproto.ErrCodeMountUnavailable)

// ErrMountSetupCanceled is returned by OpenMountSetup when the user declines
// the system prompt that starts the setup, such as the UAC prompt for WinFsp.
var ErrMountSetupCanceled = errors.New("mount setup canceled")

var unsafeNameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// MountHandle represents one active mounted workspace on the Agent Runner.
type MountHandle struct {
	AttachmentID string
	MountRoot    string
	Client       *wsfsclient.Client
	unmountFn    func(force bool) error
}

// Unmount tears down the OS mount point and wipes in-memory VFS caches.
func (h *MountHandle) Unmount(force bool) error {
	if h == nil {
		return nil
	}
	var err error
	if h.unmountFn != nil {
		err = h.unmountFn(force)
	}
	if h.Client != nil {
		h.Client.Close(true)
	}
	return err
}

// Mounter abstracts platform virtual workspace mounting across macOS FSKit,
// Linux FUSE3, and Windows WinFsp.
type Mounter interface {
	CheckAvailable() (ready bool, status string)
	Mount(ctx context.Context, client *wsfsclient.Client, repoName string) (*MountHandle, error)
}

// NewMounter returns the platform Mounter for the current OS.
func NewMounter(stateDir string) Mounter {
	return newPlatformMounter(strings.TrimSpace(stateDir))
}

func mountTargetPath(stateDir, attachmentID, repoName string) (parentDir string, targetPath string) {
	base := strings.TrimSpace(stateDir)
	if base == "" {
		base = "."
	}
	attSafe := sanitizeSegment(attachmentID, "att")
	repoSafe := sanitizeSegment(repoName, "workspace")
	parentDir = filepath.Join(base, "ws", attSafe)
	return parentDir, filepath.Join(parentDir, repoSafe)
}

func sanitizeSegment(raw, fallback string) string {
	clean := strings.Trim(unsafeNameRe.ReplaceAllString(strings.TrimSpace(raw), "-"), ".-")
	if clean == "" {
		return fallback
	}
	return clean
}

func wrapUnavailable(status, detail string) error {
	return fmt.Errorf("%w (%s): %s", ErrMountUnavailable, status, detail)
}
