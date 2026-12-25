//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"encoding/json"

	"kong/internal/kongproto"
	"kong/internal/lightvideo"
)

type fakeVideoMaker struct{ err error }

func (m fakeVideoMaker) Look(context.Context, string) (lightvideo.Look, error) {
	return lightvideo.Look{Duration: 10 * time.Second, Width: 1920, Height: 1080, FPS: 30}, m.err
}

func (m fakeVideoMaker) Make(context.Context, string, lightvideo.Piece) (lightvideo.Made, error) {
	return lightvideo.Made{}, errors.New("the encoder is busy")
}

func TestFSVideoTellsWhatItOffers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "film.mp4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(20 << 20); err != nil {
		t.Fatal(err)
	}
	f.Close()
	server := func(m fakeVideoMaker) *Server {
		return &Server{
			logger: log.New(io.Discard, "", 0),
			deps:   ServerDeps{Videos: lightvideo.New(func() (lightvideo.Maker, error) { return m, nil })},
		}
	}
	uid := os.Getuid()
	caller := kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", UID: &uid}
	known := ""
	ask := func(s *Server, path string, more ...string) *httptest.ResponseRecorder {
		q := url.Values{"path": {path}}
		for i := 0; i < len(more); i += 2 {
			q.Set(more[i], more[i+1])
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, kongproto.FSVideoPath+"?"+q.Encode(), nil)
		if known != "" {
			req.Header.Set("If-None-Match", known)
		}
		s.handleFSVideo(rec, req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, caller)))
		return rec
	}
	s := server(fakeVideoMaker{})
	var look kongproto.VideoLook
	if rec := ask(s, path); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &look) != nil {
		t.Fatalf("look: %d %s", rec.Code, rec.Body)
	}
	if look.DurationMs != 10_000 || len(look.Light) != 2 || look.Light[0].Width != 1280 {
		t.Fatalf("look: %+v", look)
	}
	list := ask(s, path, "part", kongproto.VideoMasterPart, "line", "500000").Body.String()
	if at := strings.Index(list, "360p.m3u8"); at < 0 || at > strings.Index(list, "720p.m3u8") {
		t.Fatalf("a slow line does not start small:\n%s", list)
	}
	for _, tc := range []struct {
		name, path, part string
		want             int
	}{
		{"playlist", path, "720p.m3u8", http.StatusOK},
		{"no such size", path, "4k.m3u8", http.StatusNotFound},
		{"behind the end", path, "720p-3.ts", http.StatusNotFound},
		{"nonsense", path, "../film.mp4", http.StatusNotFound},
		{"encoder fails", path, "720p-0.ts", http.StatusInternalServerError},
		{"no such file", path + "x", "720p.m3u8", http.StatusNotFound},
	} {
		if got := ask(s, tc.path, "part", tc.part).Code; got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	known = fileTag(info)
	if rec := ask(s, path, "part", "720p-0.ts"); rec.Code != http.StatusNotModified || rec.Header().Get("ETag") != known {
		t.Errorf("a piece that the caller has: %d", rec.Code)
	}
	known = ""
	if got := ask(server(fakeVideoMaker{err: errors.New("no video")}), path).Code; got != http.StatusUnsupportedMediaType {
		t.Errorf("a file the system cannot read: %d", got)
	}
	caller = kongproto.Principal{}
	if got := ask(s, path).Code; got != http.StatusForbidden {
		t.Errorf("a stranger gets %d", got)
	}
}
