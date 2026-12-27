//go:build !ios && !android

package wsfsmount

import (
	"context"
	"errors"
	"fmt"
	"os"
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
	// StillMounted reports whether the system still has the mount. Nil is a
	// mount only Kong can take away. The system takes one away by itself when
	// the program that answers it is replaced, which an update of Kong.app does
	// to the file system extension on macOS.
	StillMounted func() bool
	// MountAgain puts a mount the system took away back at the same path, for
	// the same client. Nil where StillMounted is.
	MountAgain func(ctx context.Context) error
	unmountFn  func(force bool) error
}

// Mounted reports whether the workspace is still where MountRoot says. A
// folder that is not is empty: the agent finds none of the project's files.
func (h *MountHandle) Mounted() bool {
	return h != nil && (h.StillMounted == nil || h.StillMounted())
}

// Remount puts back a mount that Mounted reports gone.
func (h *MountHandle) Remount(ctx context.Context) error {
	if h == nil || h.MountAgain == nil {
		return errors.New("this mount cannot be made again")
	}
	return h.MountAgain(ctx)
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
	// TargetPath is where a workspace will be mounted. It is known before the
	// workspace is, so a chat can be told where its folder is.
	TargetPath(attachmentID, repoName string) string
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

// removeMountPoint removes the empty folders a mount was made on. It never
// deletes what is in them: while a mount is still there, that is the project
// itself on the other computer.
func removeMountPoint(parentDir, targetPath string) {
	_ = os.Remove(targetPath)
	_ = os.Remove(parentDir)
}

// cleanMountPoints removes the mount points an earlier run left in stateDir.
// unmount lets go of a mount that is still on one.
func cleanMountPoints(stateDir string, unmount func(targetPath string)) {
	wsDir := filepath.Join(strings.TrimSpace(stateDir), "ws")
	attachments, _ := os.ReadDir(wsDir)
	for _, att := range attachments {
		parentDir := filepath.Join(wsDir, att.Name())
		targets, _ := os.ReadDir(parentDir)
		for _, target := range targets {
			targetPath := filepath.Join(parentDir, target.Name())
			unmount(targetPath)
			_ = os.Remove(targetPath)
		}
		_ = os.Remove(parentDir)
	}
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
