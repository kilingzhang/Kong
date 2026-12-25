//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/projectsetup"
	"kong/internal/transport/meshconn"
	"kong/internal/wsfs"
	"kong/internal/wsfsmount"
)

type wsfsModule struct {
	srv   *Server
	store *wsfs.LeaseStore
}

func newWSFSModule(srv *Server) *wsfsModule {
	return &wsfsModule{
		srv:   srv,
		store: wsfs.NewLeaseStore(),
	}
}

func (m *wsfsModule) Name() string { return "wsfs" }

func (m *wsfsModule) Register(s *Server) error {
	m.srv = s
	if m.store == nil {
		m.store = wsfs.NewLeaseStore()
	}
	s.registerWSFSMethods()
	s.registerWorkspaceExecMethods()
	s.registerProjectProgramMethods()
	s.registerChatHomeMethods()
	return nil
}

func (m *wsfsModule) Close() error {
	if m.store != nil {
		m.store.CloseAll()
	}
	return nil
}

// takeBackFolder ends what a chat on another computer has from this one, which
// unmounts it there.
func (s *Server) takeBackFolder(sessionID string) {
	if s.transports.wsfs != nil && s.transports.wsfs.store != nil {
		s.transports.wsfs.store.ReleaseBySession(sessionID)
	}
}

func (s *Server) wsfsStore() (*wsfs.LeaseStore, *kongproto.APIError) {
	if s == nil || s.transports.wsfs == nil || s.transports.wsfs.store == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "wsfs service unavailable")
	}
	return s.transports.wsfs.store, nil
}

func mapWSFSError(err error) *kongproto.APIError {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, wsfs.ErrUnauthorized), errors.Is(err, wsfs.ErrLeaseExpired), errors.Is(err, os.ErrPermission):
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
	case errors.Is(err, wsfs.ErrLeaseNotFound), errors.Is(err, os.ErrNotExist):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, os.ErrExist):
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	case errors.Is(err, wsfs.ErrInvalidPath), errors.Is(err, wsfs.ErrSymlinkEscape):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	default:
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
}

func (s *Server) registerWSFSMethods() {
	s.registerWSFSReadMethods()
	s.registerWSFSWriteAndLeaseMethods()
}

// wsfsMethod is the part every wsfs method shares: only an authenticated
// owner or a paired device may call it, and the store's error becomes the
// error the caller sees.
func wsfsMethod[In any, Out any](s *Server, call func(store *wsfs.LeaseStore, in In) (Out, error)) MethodHandler {
	return func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in In
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := call(store, in)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	}
}

func (s *Server) registerWSFSReadMethods() {
	s.RegisterMethod("wsfs.stat", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSStatInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := store.Stat(in)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	})

	s.RegisterMethod("wsfs.readdir_plus", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSReaddirPlusInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := store.ReaddirPlus(in)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	})

	s.RegisterMethod("wsfs.tree", wsfsMethod(s, (*wsfs.LeaseStore).Tree))
	s.RegisterMethod("wsfs.read_files", wsfsMethod(s, func(store *wsfs.LeaseStore, in kongproto.WSFSReadFilesInput) (kongproto.WSFSReadFilesOutput, error) {
		if in.AtStart {
			lease, err := store.Authorize(in.AttachmentID, in.CapabilityToken)
			if err != nil {
				return kongproto.WSFSReadFilesOutput{}, err
			}
			in.Paths = projectsetup.ReadAtStart(lease.RootPath)
		}
		return store.ReadFiles(in)
	}))

	s.RegisterMethod("wsfs.read", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSReadInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := store.Read(in, false)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	})

	s.RegisterMethod("wsfs.read_bulk", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSReadInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := store.Read(in, true)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	})
}

func (s *Server) registerWSFSWriteAndLeaseMethods() {

	s.RegisterMethod("wsfs.write", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSWriteInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := store.Write(in)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	})

	s.RegisterMethod("wsfs.mkdir", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSMkdirInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := store.Mkdir(in)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	})

	s.RegisterMethod("wsfs.rename", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSRenameInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := store.Rename(in)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	})

	s.RegisterMethod("wsfs.remove", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSRemoveInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		out, err := store.Remove(in)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		return out, nil
	})

	s.RegisterMethod("wsfs.symlink", wsfsMethod(s, func(store *wsfs.LeaseStore, in kongproto.WSFSSymlinkInput) (kongproto.WSFSSymlinkOutput, error) {
		return store.Symlink(in)
	}))

	s.RegisterMethod("wsfs.setattr", wsfsMethod(s, func(store *wsfs.LeaseStore, in kongproto.WSFSSetAttrInput) (kongproto.WSFSSetAttrOutput, error) {
		return store.SetAttr(in)
	}))

	s.RegisterMethod("wsfs.sync", wsfsMethod(s, func(store *wsfs.LeaseStore, in kongproto.WSFSSyncInput) (kongproto.WSFSSyncOutput, error) {
		return store.Sync(in)
	}))

	s.RegisterMethod("wsfs.lease.renew", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSLeaseRenewInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		expMs, gen, err := store.Renew(in.AttachmentID, in.CapabilityToken, in.Working)
		if err != nil {
			return nil, mapWSFSError(err)
		}
		if s.agent != nil {
			if lease, err := store.Authorize(in.AttachmentID, in.CapabilityToken); err == nil {
				s.agent.LentWorkspaceSeen(lease.Attachment.SessionID, in.Working)
			}
		}
		return kongproto.WSFSLeaseRenewOutput{ExpiresAtUnixMs: expMs, WorkspaceGen: gen}, nil
	})

	s.RegisterMethod("wsfs.lease.release", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs is only for your devices")
		}
		store, apiErr := s.wsfsStore()
		if apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.WSFSLeaseReleaseInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if _, err := store.Authorize(in.AttachmentID, in.CapabilityToken); err != nil {
			if errors.Is(err, wsfs.ErrLeaseNotFound) || errors.Is(err, wsfs.ErrLeaseExpired) {
				return kongproto.WSFSLeaseReleaseOutput{Released: false}, nil
			}
			return nil, mapWSFSError(err)
		}
		return kongproto.WSFSLeaseReleaseOutput{Released: store.Release(in.AttachmentID)}, nil
	})

	s.RegisterMethod("wsfs.open_settings", func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs.open_settings is only for your devices")
		}
		opened := false
		openErr := ""
		if s.cfg.StateDir == "" || !s.hasCustomWSFSMounter() {
			// The reason is passed on: a click that opens nothing must tell
			// the user why, instead of leaving a button that does nothing.
			switch err := wsfsmount.OpenMountSetup(); {
			case err == nil:
				opened = true
			case errors.Is(err, wsfsmount.ErrMountSetupCanceled):
				// The user turned the system prompt down, which is a choice
				// and not a failure to report.
			default:
				openErr = err.Error()
			}
		}
		access := s.findSystemAccess()
		if opened && !access.files {
			s.awaitFileAccess(fileAccessSetupEvery, fileAccessSetupFor)
		}
		return kongproto.WSFSOpenSettingsOutput{
			Opened:                    opened,
			OpenError:                 openErr,
			SupportsAttachedWorkspace: access.files,
			AttachedWorkspaceStatus:   access.filesStatus,
		}, nil
	})
}

func (s *Server) hasCustomWSFSMounter() bool {
	return s != nil && s.transports.wsfsMounts != nil && s.transports.wsfsMounts.custom
}

// handleWSFSChangesHTTP streams NDJSON `WSFSChangeEvent` invalidation frames
// for a single authorized WorkspaceAttachment over the mesh HTTP stream.
func (s *Server) handleWSFSChangesHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := principalFromContext(r.Context())
	if !isYourDevice(p) {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "wsfs changes stream is only for your devices"))
		return
	}
	store, apiErr := s.wsfsStore()
	if apiErr != nil {
		writeAPIError(w, apiErr)
		return
	}
	attID := strings.TrimSpace(r.URL.Query().Get("attachment_id"))
	tok := strings.TrimSpace(r.Header.Get("X-Kong-WSFS-Token"))
	if tok == "" {
		tok = strings.TrimSpace(r.URL.Query().Get("capability_token"))
	}
	ch, unsub, gen, err := store.Subscribe(attID, tok)
	if err != nil {
		writeAPIError(w, mapWSFSError(err))
		return
	}
	defer unsub()

	// Notices of changed files are small and must not wait behind the files
	// themselves: until one arrives, the other side reads what it kept.
	meshconn.SetRequestLane(r.Context(), kongproto.LaneNormal)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	fw := flushWriter{w: w}
	writeFrame := func(ev kongproto.WSFSChangeEvent) bool {
		line, mErr := json.Marshal(ev)
		if mErr != nil {
			return false
		}
		line = append(line, '\n')
		_, wErr := fw.Write(line)
		return wErr == nil
	}
	if !writeFrame(kongproto.WSFSChangeEvent{
		Type:         "ping",
		AttachmentID: attID,
		WorkspaceGen: gen,
	}) {
		return
	}

	ctxDone := r.Context().Done()

	for {
		select {
		case <-ctxDone:
			return
		case ev, ok := <-ch:
			if !ok {
				_ = writeFrame(kongproto.WSFSChangeEvent{
					Type:         "revoked",
					AttachmentID: attID,
				})
				return
			}
			if !writeFrame(ev) {
				return
			}
			if ev.Type == "revoked" {
				return
			}
		}
	}
}
