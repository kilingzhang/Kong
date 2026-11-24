//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongnet/session"
)

// handleFSUploadBinary streams raw binary attachment bytes directly into
// <StateDir>/uploads/<YYYYMMDD>/<uploadID>-<safeName> with zero Base64
// inflation, zero stop-and-wait chunk RPC overhead, and full resumable offset
// support (HEAD queries current offset; POST appends from offset and finalizes
// atomically when final!=0).
func (s *Server) handleFSUploadBinary(w http.ResponseWriter, r *http.Request) {
	filename := strings.TrimSpace(r.URL.Query().Get("filename"))
	if filename == "" {
		filename = strings.TrimSpace(r.Header.Get("X-Kong-Filename"))
	}
	safeName := sanitizeUploadFilename(filename)
	uploadID := strings.TrimSpace(r.URL.Query().Get("upload_id"))
	if uploadID != "" && !isHexUploadID(uploadID) {
		http.Error(w, "invalid upload_id", http.StatusBadRequest)
		return
	}

	if r.Method == http.MethodHead {
		if uploadID == "" {
			http.Error(w, "upload_id is required", http.StatusBadRequest)
			return
		}
		dayBucket := uploadID[:8]
		partPath := filepath.Join(s.cfg.StateDir, "uploads", dayBucket, uploadID+"-"+safeName+".part")
		var off int64
		if st, err := os.Stat(partPath); err == nil && !st.IsDir() {
			off = st.Size()
		}
		w.Header().Set("X-Kong-Upload-Offset", strconv.FormatInt(off, 10))
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var reqOffset int64
	if rawOff := strings.TrimSpace(r.URL.Query().Get("offset")); rawOff != "" {
		parsed, pErr := strconv.ParseInt(rawOff, 10, 64)
		if pErr != nil || parsed < 0 {
			http.Error(w, "invalid offset", http.StatusBadRequest)
			return
		}
		reqOffset = parsed
	}
	finalize := true
	if rawFinal := strings.TrimSpace(r.URL.Query().Get("final")); rawFinal == "0" || strings.EqualFold(rawFinal, "false") {
		finalize = false
	}

	if uploadID == "" {
		if reqOffset > 0 {
			http.Error(w, "upload_id is required when offset > 0", http.StatusBadRequest)
			return
		}
		uploadID = time.Now().UTC().Format("20060102") + randomHex(12)
	}
	dayBucket := uploadID[:8]
	uploadsDir := filepath.Join(s.cfg.StateDir, "uploads", dayBucket)
	if err := os.MkdirAll(uploadsDir, 0700); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	dstPath := filepath.Join(uploadsDir, uploadID+"-"+safeName)
	tmpPath := dstPath + ".part"

	var f *os.File
	var err error
	if reqOffset == 0 {
		f, err = os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	} else {
		st, stErr := os.Stat(tmpPath)
		if stErr != nil {
			http.Error(w, "resumable upload part not found", http.StatusNotFound)
			return
		}
		if st.Size() != reqOffset {
			w.Header().Set("X-Kong-Upload-Offset", strconv.FormatInt(st.Size(), 10))
			http.Error(w, fmt.Sprintf("offset mismatch: expected %d, got %d", st.Size(), reqOffset), http.StatusConflict)
			return
		}
		f, err = os.OpenFile(tmpPath, os.O_APPEND|os.O_WRONLY, 0600)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	remainingCap := maxUploadTotalBytes - reqOffset
	if remainingCap < 0 {
		_ = f.Close()
		http.Error(w, fmt.Sprintf("attachment exceeds %d MiB limit", maxUploadTotalBytes>>20), http.StatusRequestEntityTooLarge)
		return
	}
	limited := io.LimitReader(r.Body, remainingCap+1)
	n, copyErr := io.Copy(f, limited)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		if reqOffset == 0 && finalize {
			_ = os.Remove(tmpPath)
		}
		if copyErr != nil {
			http.Error(w, copyErr.Error(), http.StatusBadRequest)
		} else {
			http.Error(w, closeErr.Error(), http.StatusInternalServerError)
		}
		return
	}
	totalSize := reqOffset + n
	if totalSize > maxUploadTotalBytes {
		_ = os.Remove(tmpPath)
		http.Error(w, fmt.Sprintf("attachment exceeds %d MiB limit", maxUploadTotalBytes>>20), http.StatusRequestEntityTooLarge)
		return
	}
	outPath := tmpPath
	if finalize {
		if err := os.Rename(tmpPath, dstPath); err != nil {
			_ = os.Remove(tmpPath)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		outPath = dstPath
	}
	writeJSON(w, http.StatusOK, FSUploadAttachmentOutput{
		UploadID:  uploadID,
		Path:      outPath,
		Size:      totalSize,
		Completed: finalize,
	})
}

// handleFSDownloadBinary streams a workspace file directly as raw binary bytes
// (with HTTP Range support via http.ServeContent and zero Base64 expansion).
func (s *Server) handleFSDownloadBinary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		http.Error(w, "path is required", http.StatusBadRequest)
		return
	}
	targetPath, _, err := resolveFSPath(rawPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f, err := os.Open(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.Error(w, "not a regular file", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", fsMediaContentType(targetPath))
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

// RegisterFSBinarySessionHandlers mounts P4 raw binary upload & download
// handlers onto a KongNet multiplexed session (zero Base64, progress timeout).
func (s *Server) RegisterFSBinarySessionHandlers(sess *session.Session) {
	if s == nil || sess == nil {
		return
	}
	sess.RegisterHandler("fs.upload_binary", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		var meta struct {
			Filename string `json:"filename"`
		}
		_ = json.Unmarshal(req.Header.Meta, &meta)
		uploadID := time.Now().UTC().Format("20060102") + randomHex(12)
		uploadsDir := filepath.Join(s.cfg.StateDir, "uploads", uploadID[:8])
		if err := os.MkdirAll(uploadsDir, 0700); err != nil {
			return session.ResponseResult{Status: 500, ErrorCode: ErrCodeInternal, ErrorMessage: err.Error()}
		}
		dstPath := filepath.Join(uploadsDir, uploadID+"-"+sanitizeUploadFilename(meta.Filename))
		tmpPath := dstPath + ".part"
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			return session.ResponseResult{Status: 500, ErrorCode: ErrCodeInternal, ErrorMessage: err.Error()}
		}
		n, copyErr := io.Copy(f, io.LimitReader(req.Body, maxUploadTotalBytes+1))
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tmpPath)
			msg := "upload failed"
			if copyErr != nil {
				msg = copyErr.Error()
			} else if closeErr != nil {
				msg = closeErr.Error()
			}
			return session.ResponseResult{Status: 500, ErrorCode: ErrCodeInternal, ErrorMessage: msg}
		}
		if n > maxUploadTotalBytes {
			_ = os.Remove(tmpPath)
			return session.ResponseResult{Status: 413, ErrorCode: ErrCodeTooLarge, ErrorMessage: "attachment exceeds limit"}
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			_ = os.Remove(tmpPath)
			return session.ResponseResult{Status: 500, ErrorCode: ErrCodeInternal, ErrorMessage: err.Error()}
		}
		outMeta, _ := json.Marshal(FSUploadAttachmentOutput{
			UploadID:  uploadID,
			Path:      dstPath,
			Size:      n,
			Completed: true,
		})
		return session.ResponseResult{Status: 200, Meta: outMeta}
	})
}
