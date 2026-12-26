//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const maxFSWriteBytes = 2 << 20

func decodeFSWriteBytes(content, encoding string) ([]byte, *kongproto.APIError) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "utf8", "utf-8":
		if !utf8.ValidString(content) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "content is not valid UTF-8")
		}
		return []byte(content), nil
	case "base64":
		raw, err := base64.StdEncoding.DecodeString(content)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid base64 content")
		}
		return raw, nil
	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "unsupported encoding: "+encoding)
	}
}

func (s *Server) handleFSWrite(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSWriteInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	data, apiErr := decodeFSWriteBytes(in.Content, in.Encoding)
	if apiErr != nil {
		return nil, apiErr
	}
	if len(data) > maxFSWriteBytes {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeTooLarge, 413, fmt.Sprintf("content exceeds %d bytes", maxFSWriteBytes))
	}

	mode := os.FileMode(0o644)
	if st, statErr := os.Stat(targetPath); statErr == nil {
		if st.IsDir() {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "cannot write to a directory")
		}
		if in.CreateOnly {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "file already exists")
		}
		if perm := st.Mode().Perm(); perm != 0 {
			mode = perm
		}
	}

	parentDir := filepath.Dir(targetPath)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}

	if in.CreateOnly {
		f, openErr := os.OpenFile(targetPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if openErr != nil {
			if os.IsExist(openErr) {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "file already exists")
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, openErr.Error())
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(targetPath)
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, writeErr.Error())
		}
		if closeErr != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, closeErr.Error())
		}
	} else {
		if err := writeFileAtomicFS(targetPath, data, mode); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
	}

	st, err := os.Stat(targetPath)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	return kongrpc.FSWriteOutput{
		Path:    targetPath,
		Size:    st.Size(),
		ModTime: st.ModTime().UTC().Format(time.RFC3339Nano),
		Tag:     fileTag(st),
	}, nil
}

func writeFileAtomicFS(targetPath string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".kong-write-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isProtectedFSPath(targetPath, home string) bool {
	clean := filepath.Clean(targetPath)
	if clean == "/" || clean == "." || filepath.Dir(clean) == clean {
		return true
	}
	if home != "" && clean == filepath.Clean(home) {
		return true
	}
	return false
}

func (s *Server) handleFSRename(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSRenameInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.OldPath) == "" || strings.TrimSpace(in.NewPath) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "old_path and new_path are required")
	}
	oldPath, home, apiErr := resolveFSPathForCaller(p, in.OldPath)
	if apiErr != nil {
		return nil, apiErr
	}
	newPath, _, apiErr := resolveFSPathForCaller(p, in.NewPath)
	if apiErr != nil {
		return nil, apiErr
	}
	if isProtectedFSPath(oldPath, home) || isProtectedFSPath(newPath, home) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "cannot rename filesystem root or home directory")
	}
	if oldPath == newPath {
		return kongrpc.FSRenameOutput{OldPath: oldPath, NewPath: newPath}, nil
	}
	if _, err := os.Lstat(oldPath); err != nil {
		if os.IsNotExist(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("path does not exist: %s", oldPath))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if !strings.EqualFold(oldPath, newPath) {
		if _, err := os.Lstat(newPath); err == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "destination already exists")
		} else if !errors.Is(err, os.ErrNotExist) && !isFSStatMissingErr(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return kongrpc.FSRenameOutput{OldPath: oldPath, NewPath: newPath}, nil
}

func (s *Server) handleFSDelete(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSDeleteInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, home, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	if isProtectedFSPath(targetPath, home) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "cannot delete filesystem root or home directory")
	}
	if _, err := os.Lstat(targetPath); err != nil {
		if os.IsNotExist(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("path does not exist: %s", targetPath))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	var err error
	if in.Recursive {
		err = os.RemoveAll(targetPath)
	} else {
		err = os.Remove(targetPath)
	}
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return kongrpc.FSDeleteOutput{Path: targetPath, Deleted: true}, nil
}
