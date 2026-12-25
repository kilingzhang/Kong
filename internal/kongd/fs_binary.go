//go:build !ios && !android

package kongd

import (
	"fmt"
	"io"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// handleFSUploadBinary streams raw binary attachment bytes directly into
// <StateDir>/uploads/<YYYYMMDD>/<uploadID>-<safeName> with zero Base64
// inflation, zero stop-and-wait chunk RPC overhead, and full resumable offset
// support (HEAD queries current offset; POST appends from offset and finalizes
// atomically when final!=0; DELETE throws an unfinished one away).
func (s *Server) handleFSUploadBinary(w http.ResponseWriter, r *http.Request) {
	filename := strings.TrimSpace(r.URL.Query().Get("filename"))
	if filename == "" {
		filename = strings.TrimSpace(r.Header.Get("X-Kong-Filename"))
	}
	safeName := sanitizeUploadFilename(filename)
	uploadID := strings.TrimSpace(r.URL.Query().Get("upload_id"))
	explicitUploadID := uploadID != ""
	if uploadID != "" && !isHexUploadID(uploadID) {
		http.Error(w, "invalid upload_id", http.StatusBadRequest)
		return
	}

	if r.Method == http.MethodHead || r.Method == http.MethodDelete {
		if uploadID == "" {
			http.Error(w, "upload_id is required", http.StatusBadRequest)
			return
		}
		path := filepath.Join(s.uploadsDir(), uploadID[:8], uploadID+"-"+safeName)
		if r.Method == http.MethodDelete {
			_ = os.Remove(path + uploadPartExt)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		st, err := os.Stat(path + uploadPartExt)
		if err != nil {
			st, err = os.Stat(path) // finished
		}
		var off int64
		if err == nil && !st.IsDir() {
			off = st.Size()
		}
		w.Header().Set(kongproto.HeaderUploadOffset, strconv.FormatInt(off, 10))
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
	uploadsDir := filepath.Join(s.uploadsDir(), uploadID[:8])
	if err := os.MkdirAll(uploadsDir, 0700); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	dstPath := filepath.Join(uploadsDir, uploadID+"-"+safeName)
	tmpPath := dstPath + uploadPartExt

	var f *os.File
	var err error
	if reqOffset == 0 {
		go s.dropUnfinishedUploads(time.Now())
		f, err = os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY, 0600)
	} else {
		st, stErr := os.Stat(tmpPath)
		if stErr != nil {
			if done, doneErr := os.Stat(dstPath); doneErr == nil && finalize && done.Size() == reqOffset {
				// The reply that said so did not arrive.
				writeJSON(w, http.StatusOK, kongrpc.FSUploadAttachmentOutput{UploadID: uploadID, Path: dstPath, Size: reqOffset, Completed: true})
				return
			}
			http.Error(w, "resumable upload part not found", http.StatusNotFound)
			return
		}
		if st.Size() != reqOffset {
			w.Header().Set(kongproto.HeaderUploadOffset, strconv.FormatInt(st.Size(), 10))
			http.Error(w, fmt.Sprintf("offset mismatch: expected %d, got %d", st.Size(), reqOffset), http.StatusConflict)
			return
		}
		// A request that broke off may still be writing what it has. Both write
		// the same bytes to the same places, so that does no harm.
		if f, err = os.OpenFile(tmpPath, os.O_WRONLY, 0600); err == nil {
			_, err = f.Seek(reqOffset, io.SeekStart)
		}
	}
	if err != nil {
		_ = f.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	remainingCap := kongproto.MaxUploadTotalBytes - reqOffset
	if remainingCap < 0 {
		_ = f.Close()
		http.Error(w, fmt.Sprintf("attachment exceeds %d MiB limit", kongproto.MaxUploadTotalBytes>>20), http.StatusRequestEntityTooLarge)
		return
	}
	limited := io.LimitReader(r.Body, remainingCap+1)
	n, copyErr := io.Copy(f, limited)
	if copyErr == nil && finalize {
		copyErr = f.Truncate(reqOffset + n)
	}
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		if !explicitUploadID && reqOffset == 0 && finalize {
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
	if totalSize > kongproto.MaxUploadTotalBytes {
		_ = os.Remove(tmpPath)
		http.Error(w, fmt.Sprintf("attachment exceeds %d MiB limit", kongproto.MaxUploadTotalBytes>>20), http.StatusRequestEntityTooLarge)
		return
	}
	outPath := tmpPath
	if finalize {
		if err := os.Rename(tmpPath, dstPath); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		outPath = dstPath
	}
	writeJSON(w, http.StatusOK, kongrpc.FSUploadAttachmentOutput{
		UploadID:  uploadID,
		Path:      outPath,
		Size:      totalSize,
		Completed: finalize,
	})
}

const (
	// uploadPartExt marks a file of which more is to come. Nobody's own files
	// end like this, so none of them is ever taken for an unfinished one.
	uploadPartExt = ".kongpart"
	// unfinishedUploadsKept is how long this computer holds what arrived of a
	// file whose sender neither went on nor finished it: one of a message that
	// was never sent, or of a device that went away.
	unfinishedUploadsKept = 3 * 24 * time.Hour
)

// uploadsDir is where files that other devices send arrive, in a folder a day.
// Finished ones stay: old chats show them.
func (s *Server) uploadsDir() string { return filepath.Join(s.cfg.StateDir, "uploads") }

// dropUnfinishedUploads deletes the uploads nobody finished in time.
func (s *Server) dropUnfinishedUploads(now time.Time) {
	days, _ := os.ReadDir(s.uploadsDir())
	for _, day := range days {
		dir := filepath.Join(s.uploadsDir(), day.Name())
		files, _ := os.ReadDir(dir)
		for _, file := range files {
			if !strings.HasSuffix(file.Name(), uploadPartExt) {
				continue
			}
			if info, err := file.Info(); err == nil && now.Sub(info.ModTime()) > unfinishedUploadsKept {
				_ = os.Remove(filepath.Join(dir, file.Name()))
				_ = os.Remove(dir) // when it was the last one
			}
		}
	}
}

// openForReply opens the file that a request of a direct file route names, or
// answers why it cannot.
func openForReply(w http.ResponseWriter, r *http.Request) (f *os.File, info os.FileInfo, ok bool) {
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		http.Error(w, "path is required", http.StatusBadRequest)
		return nil, nil, false
	}
	path, _, apiErr := resolveFSPathForCaller(principalFromContext(r.Context()), rawPath)
	if apiErr != nil {
		http.Error(w, apiErr.Message, apiErr.Status)
		return nil, nil, false
	}
	info, err := os.Stat(path)
	if err == nil && !info.Mode().IsRegular() {
		// Opening a pipe would wait for whoever writes to it.
		http.Error(w, "not a regular file", http.StatusBadRequest)
		return nil, nil, false
	}
	if err == nil {
		f, err = os.Open(path)
	}
	if err == nil {
		if info, err = f.Stat(); err == nil {
			return f, info, true
		}
		_ = f.Close()
	}
	if os.IsNotExist(err) {
		http.Error(w, "file not found", http.StatusNotFound)
	} else {
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
	return nil, nil, false
}

// fileTag names a version of a file: a file with the same tag is the same.
func fileTag(info os.FileInfo) string {
	return fmt.Sprintf(`"%x-%x"`, info.Size(), info.ModTime().UnixNano())
}

// askedPart is the part of a file of size bytes that a request asks for with
// from and first: first bytes after the first from. Without them it is the
// whole file.
func askedPart(q url.Values, size int64) (from, length int64) {
	number := func(name string) int64 {
		n, _ := strconv.ParseInt(q.Get(name), 10, 64)
		return max(n, 0)
	}
	from = min(number("from"), size)
	length = size - from
	if first := number("first"); first > 0 {
		length = min(length, first)
	}
	return from, length
}

// handleFSDownloadBinary streams a file as raw bytes: the whole, the part that
// a Range header names, or the one askedPart does. Text goes compressed to a
// caller that offers it, unless it asks for a range. A caller that has this
// version of the file already is told so instead (If-None-Match), and so is one
// that wants no other version than it names (If-Match).
func (s *Server) handleFSDownloadBinary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	f, info, ok := openForReply(w, r)
	if !ok {
		return
	}
	defer f.Close()
	tag := fileTag(info)
	w.Header().Set("ETag", tag)
	w.Header().Set(kongproto.HeaderFileSize, strconv.FormatInt(info.Size(), 10))
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if want := r.Header.Get("If-Match"); want != "" && want != tag {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	from, length := askedPart(r.URL.Query(), info.Size())
	var part io.ReadSeeker = f
	if length < info.Size() {
		part = io.NewSectionReader(f, from, length)
	}
	meshconn.SetRequestLane(r.Context(), kongproto.FileLane(length))
	w.Header().Set("Content-Type", pathfmt.ContentType(f.Name()))
	if done, err := kongrpc.WriteTextFile(w, r, part, length); done {
		if err != nil {
			// The reply has begun; ending it here cuts it short.
			panic(http.ErrAbortHandler)
		}
		return
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), part)
}
