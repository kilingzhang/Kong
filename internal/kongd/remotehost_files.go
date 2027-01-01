//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/kongproto"
)

// Files that another device sends to this computer: they arrive as uploads, go
// to the desktop, and from there into the window they were dropped on.

type remoteHostFileDropBackend interface {
	DropFiles(ctx context.Context, paths []string, displayID uint32, x, y float64) (kongproto.RemoteHostFileDrop, error)
}

// DropFiles drops files of this computer on a place of the screen that the
// session controls.
func (m *RemoteHostManager) DropFiles(ctx context.Context, subj remoteHostSubject, in kongproto.RemoteHostFileDropInput) (kongproto.RemoteHostFileDrop, error) {
	sess, _, apiErr := m.controlContext(subj, in.SessionID, in.LeaseID)
	if apiErr != nil {
		return kongproto.RemoteHostFileDrop{}, apiErr
	}
	m.mu.Lock()
	backend, ok := m.env.Backend.(remoteHostFileDropBackend)
	displayID := sess.target.DisplayID
	m.mu.Unlock()
	if !ok || m.env.IsScreenLocked() {
		return kongproto.RemoteHostFileDrop{}, nil
	}
	return backend.DropFiles(ctx, in.Paths, displayID, min(max(in.X, 0), 1), min(max(in.Y, 0), 1))
}

func (s *Server) remoteHostFileDrop(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	// A drop hands the app there any file of this computer.
	if apiErr := yourDeviceRequired(p); apiErr != nil {
		return nil, apiErr
	}
	var in kongproto.RemoteHostFileDropInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if len(in.Paths) == 0 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "paths is required")
	}
	out, err := s.remoteHost.DropFiles(ctx, s.remoteHostSubjectOf(p), in)
	if err != nil {
		return nil, asAPIError(err)
	}
	return out, nil
}

// remoteHostFileSaveDesktop moves an uploaded file to the desktop of this
// computer's user, under a free name. Any of the user's devices may send one;
// others need the control lease of a session.
func (s *Server) remoteHostFileSaveDesktop(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		SessionID  string `json:"session_id"`
		LeaseID    string `json:"lease_id"`
		UploadPath string `json:"upload_path"`
		Filename   string `json:"filename"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if !isYourDevice(p) {
		if s.remoteHost == nil {
			return nil, yourDeviceRequired(p)
		}
		if err := s.remoteHost.ValidateControlLease(s.remoteHostSubjectOf(p), in.SessionID, in.LeaseID); err != nil {
			return nil, asAPIError(err)
		}
	}
	src := filepath.Clean(strings.TrimSpace(in.UploadPath))
	rel, err := filepath.Rel(s.uploadsDir(), src)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "upload_path must reside inside uploads directory")
	}
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "uploaded file not found")
	}
	name := filepath.Base(strings.TrimSpace(in.Filename))
	if name == "." || name == ".." || name == string(os.PathSeparator) {
		name = filepath.Base(src)
	}
	dir, err := desktopDir()
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	dst, err := moveToFreeName(src, dir, name)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	return map[string]any{"path": dst, "name": filepath.Base(dst)}, nil
}

// moveToFreeName moves src into dir as name, or as name-1, name-2 and so on
// where that is taken, and returns the path it has now.
func moveToFreeName(src, dir, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := range 1000 {
		free := name
		if i > 0 {
			free = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		dst := filepath.Join(dir, free)
		// Making the file takes the name, also when two arrive at once.
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := errors.Join(out.Close(), moveFile(src, dst)); err != nil {
			_ = os.Remove(dst)
			return "", err
		}
		return dst, nil
	}
	return "", fmt.Errorf("too many files named %q", name)
}

// moveFile moves src over dst, also from one disk to another.
func moveFile(src, dst string) error {
	if os.Rename(src, dst) == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}
