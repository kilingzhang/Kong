//go:build !ios && !android

package kongd

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"kong/internal/kongproto"
	"kong/internal/lightvideo"
	"kong/internal/transport/meshconn"
)

// handleFSVideo serves a video in pieces lighter than the file
// (kongproto.FSVideoPath). The file itself goes over /api/fs/download.
func (s *Server) handleFSVideo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	f, info, ok := openForReply(w, r)
	if !ok {
		return
	}
	_ = f.Close()
	file := lightvideo.File{Path: f.Name(), Tag: fileTag(info), Bytes: info.Size()}
	look, err := s.deps.Videos.Look(r.Context(), file)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
		return
	}
	sizes := look.Sizes(file.Bytes)

	part := r.URL.Query().Get("part")
	if part == "" {
		out := kongproto.VideoLook{DurationMs: look.Duration.Milliseconds(), Width: look.Width, Height: look.Height}
		for _, size := range sizes {
			out.Light = append(out.Light, kongproto.VideoSize{Name: size.Name, Width: size.Width, Height: size.Height, Bps: size.Bps()})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	if part == kongproto.VideoMasterPart && len(sizes) > 0 {
		line, _ := strconv.Atoi(r.URL.Query().Get("line"))
		sendPlaylist(w, lightvideo.Master(sizes, line))
		return
	}
	name, piece, ok := lightvideo.ParsePart(part)
	at := slices.IndexFunc(sizes, func(size lightvideo.Size) bool { return size.Name == name })
	if !ok || at < 0 {
		http.Error(w, "the video has no such part", http.StatusNotFound)
		return
	}
	if piece < 0 {
		sendPlaylist(w, look.Playlist(sizes[at]))
		return
	}
	w.Header().Set("ETag", file.Tag)
	if r.Header.Get("If-None-Match") == file.Tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data, err := s.deps.Videos.Piece(r.Context(), file, name, piece)
	if err != nil {
		w.Header().Del("ETag")
	}
	switch {
	case errors.Is(err, lightvideo.ErrNoSuchPart):
		http.Error(w, "the video has no such part", http.StatusNotFound)
	case err != nil:
		if r.Context().Err() == nil {
			s.logger.Printf("video piece %s of %s: %v", part, file.Path, err)
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		meshconn.SetRequestLane(r.Context(), kongproto.FileLane(int64(len(data))))
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	}
}

func sendPlaylist(w http.ResponseWriter, list string) {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = w.Write([]byte(list))
}
