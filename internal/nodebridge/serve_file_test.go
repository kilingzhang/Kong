package nodebridge

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestServeFileAnswersAPlayer(t *testing.T) {
	const content = "abcdefghijklmnopqrstuvwxyz"
	tag := `"v1"`
	var asked []kongrpc.FileAsk
	read := func(ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
		asked = append(asked, ask)
		sent := kongrpc.FileSent{Tag: tag, Size: int64(len(content))}
		if ask.Version != "" && ask.Version != tag {
			return sent, kongrpc.ErrFileChanged
		}
		if tag != "" && ask.Known == tag {
			sent.Unchanged = true
			return sent, nil
		}
		if err := ask.Begin(sent); err != nil {
			return sent, err
		}
		part := content[min(int(ask.From), len(content)):]
		if ask.First > 0 {
			part = part[:min(int(ask.First), len(part))]
		}
		_, err := io.WriteString(dst, part)
		return sent, err
	}
	var seen seenVersions
	get := func(header, value string) (*httptest.ResponseRecorder, bool) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if header != "" {
			r.Header.Set(header, value)
		}
		w := httptest.NewRecorder()
		answered, err := serveFile(w, r, kongrpc.FileAsk{Node: "n", Path: "/a.mp4"}, &seen, nil, read)
		if err != nil {
			t.Fatal(err)
		}
		return w, answered
	}
	for _, c := range []struct {
		header, value     string
		status            int
		body, whereabouts string
	}{
		{"", "", 200, content, ""},
		{"Range", "bytes=0-1", 206, "ab", "bytes 0-1/26"},
		{"Range", "bytes=3-7", 206, "defgh", "bytes 3-7/26"},
		{"Range", "bytes=20-", 206, "uvwxyz", "bytes 20-25/26"},
		{"Range", "bytes=20-900", 206, "uvwxyz", "bytes 20-25/26"},
		{"Range", "bytes=26-", 416, "", "bytes */26"},
		{"If-None-Match", tag, 304, "", ""},
	} {
		w, answered := get(c.header, c.value)
		if !answered || w.Code != c.status || w.Body.String() != c.body || w.Header().Get("Content-Range") != c.whereabouts || w.Header().Get("ETag") != tag {
			t.Errorf("%s %s: %d %q %v", c.header, c.value, w.Code, w.Body, w.Header())
		}
	}
	if asked[1].Version != tag {
		t.Error("a player that moves asks each time whether the file changed")
	}
	tag = `"v2"`
	if w, _ := get("Range", "bytes=0-1"); w.Code != 206 || w.Header().Get("ETag") != tag {
		t.Errorf("a file that changed: %d %v", w.Code, w.Header())
	}
	for _, value := range []string{"bytes=-5", "bytes=1-2,5-6", "bytes=9-3"} {
		if _, answered := get("Range", value); answered {
			t.Errorf("%s is not for here", value)
		}
	}
	tag = ""
	if _, answered := get("", ""); answered {
		t.Error("an older Kong names no version, and its files are not for here")
	}
}

func TestServeFileSaysWhyNothingComes(t *testing.T) {
	w := httptest.NewRecorder()
	answered, err := ServeFile(w, httptest.NewRequest(http.MethodGet, "/", nil), kongrpc.FileAsk{Path: "/a"}, func(kongrpc.FileAsk, io.Writer) (kongrpc.FileSent, error) {
		return kongrpc.FileSent{}, kongproto.NewAPIError(kongproto.ErrCodeNotFound, http.StatusNotFound, "file not found")
	})
	if !answered || err == nil || w.Code != http.StatusNotFound {
		t.Fatalf("%v %v %d", answered, err, w.Code)
	}
}
