package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// fileServer sends one file, like a Kong of today or an old one.
type fileServer struct {
	Client
	content []byte
	tag     string
	old     bool // sends whole files only, and says neither size nor version
	// broken are the requests that lose their road after so many bytes.
	broken map[int]int64
	// sending is called before the request with this number is answered.
	sending func(request int)
	asked   []kongrpc.FileAsk
	// pictures counts the small pictures sent.
	pictures int
}

func (*fileServer) Connected() bool { return true }
func (*fileServer) HostID() string  { return "" }

func (s *fileServer) ReadNodeFile(_ context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
	s.asked = append(s.asked, ask)
	request := len(s.asked)
	if s.sending != nil {
		s.sending(request)
	}
	sent := kongrpc.FileSent{Tag: s.tag, Size: int64(len(s.content))}
	part := s.content
	switch {
	case s.old && ask.From > 0:
		return kongrpc.FileSent{Size: -1}, kongrpc.ErrOnlyWhole
	case s.old:
		sent = kongrpc.FileSent{Size: -1}
	case ask.Version != "" && ask.Version != s.tag:
		return sent, kongrpc.ErrFileChanged
	case ask.Known != "" && ask.Known == s.tag:
		sent.Unchanged = true
		return sent, nil
	default:
		part = part[min(ask.From, sent.Size):]
		if ask.First > 0 {
			part = part[:min(ask.First, int64(len(part)))]
		}
	}
	if ask.Begin != nil {
		if err := ask.Begin(sent); err != nil {
			return sent, err
		}
	}
	end, breaks := s.broken[request]
	if breaks {
		part = part[:min(end, int64(len(part)))]
	}
	n, err := io.Copy(dst, bytes.NewReader(part))
	sent.Written = n
	if err == nil && breaks {
		err = kongproto.ErrLinkLost("the road broke")
	}
	return sent, err
}

func (s *fileServer) DownloadImagePreview(_ context.Context, ask kongrpc.ImageAsk, dst io.Writer) (kongrpc.ImagePreviewMeta, bool, error) {
	if ask.Known == s.tag {
		return kongrpc.ImagePreviewMeta{Tag: s.tag, Unchanged: true}, false, nil
	}
	s.pictures++
	_, err := dst.Write(s.content)
	return kongrpc.ImagePreviewMeta{Tag: s.tag, OrigWidth: 40}, false, err
}

type fileHost struct {
	Host
	dir string
}

func (h *fileHost) RemoteMediaCacheDir() string { return h.dir }
func (h *fileHost) IsDesktopPlatform() bool     { return false }

func fileManager(t *testing.T, srv Client) *Manager {
	t.Helper()
	rt := NewRuntime()
	rt.Client = srv
	return NewManager(ManagerConfig{RT: &rt, Host: &fileHost{dir: t.TempDir()}})
}

func numbers(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i % 251)
	}
	return data
}

func TestFileGoesOnWhereTheRoadBroke(t *testing.T) {
	content := numbers(10_000)
	for name, c := range map[string]struct {
		srv      fileServer
		ask      kongrpc.FileAsk
		want     []byte
		requests int
		failed   bool
	}{
		"in one go":             {srv: fileServer{}, want: content, requests: 1},
		"broken twice":          {srv: fileServer{broken: map[int]int64{1: 4000, 2: 100}}, want: content, requests: 3},
		"broken before the end": {srv: fileServer{broken: map[int]int64{1: 10_000}}, want: content, requests: 1},
		"broken in a part":      {srv: fileServer{broken: map[int]int64{1: 500}}, ask: kongrpc.FileAsk{From: 1000, First: 2000}, want: content[1000:3000], requests: 2},
		"broken in the rest":    {srv: fileServer{broken: map[int]int64{1: 500}}, ask: kongrpc.FileAsk{From: 9000}, want: content[9000:], requests: 2},
		"nothing more arrives":  {srv: fileServer{broken: map[int]int64{1: 4000, 2: 0}}, want: content[:4000], requests: 2, failed: true},
		"an older Kong":         {srv: fileServer{old: true, broken: map[int]int64{1: 4000}}, want: content[:4000], requests: 1, failed: true},
	} {
		t.Run(name, func(t *testing.T) {
			c.srv.content, c.srv.tag = content, "v1"
			c.ask.Path, c.ask.Known = "/f", "v0"
			var got bytes.Buffer
			sent, err := fileManager(t, &c.srv).ReadNodeFile(t.Context(), "far", c.ask, &got)
			if (err != nil) != c.failed {
				t.Fatalf("err = %v", err)
			}
			if !bytes.Equal(got.Bytes(), c.want) || sent.Written != int64(len(c.want)) {
				t.Fatalf("%d bytes arrived, said to be %d, want %d", got.Len(), sent.Written, len(c.want))
			}
			if len(c.srv.asked) != c.requests {
				t.Fatalf("%d requests, want %d: %+v", len(c.srv.asked), c.requests, c.srv.asked)
			}
			for _, again := range c.srv.asked[1:] {
				if again.Version != "v1" || again.Known != "" {
					t.Fatalf("the rest was asked for as %+v", again)
				}
			}
		})
	}
}

func TestFileThatChangesOnItsWayIsNotMixed(t *testing.T) {
	srv := &fileServer{content: numbers(10_000), tag: "v1", broken: map[int]int64{1: 4000}}
	srv.sending = func(request int) {
		if request == 2 {
			srv.content, srv.tag = bytes.Repeat([]byte("new"), 3000), "v2"
		}
	}
	var got bytes.Buffer
	if _, err := fileManager(t, srv).ReadNodeFile(t.Context(), "far", kongrpc.FileAsk{Path: "/f"}, &got); !errors.Is(err, kongrpc.ErrFileChanged) {
		t.Fatalf("err = %v", err)
	}
	if got.Len() != 4000 {
		t.Fatalf("%d bytes arrived", got.Len())
	}
}

func TestReadNodeFileBytesUpToALimit(t *testing.T) {
	for _, old := range []bool{false, true} {
		for _, size := range []int{0, 10, 1000, 1001, 5000} {
			srv := &fileServer{content: numbers(size), tag: "v1", old: old}
			raw, total, truncated, err := fileManager(t, srv).ReadNodeFileBytes(t.Context(), "far", "/f", 1000)
			if err != nil {
				t.Fatalf("old %v, %d bytes: %v", old, size, err)
			}
			if want := srv.content[:min(size, 1000)]; !bytes.Equal(raw, want) || truncated != (size > 1000) {
				t.Fatalf("old %v, %d bytes: got %d, truncated %v", old, size, len(raw), truncated)
			}
			if !old && total != int64(size) {
				t.Fatalf("%d bytes are said to be %d", size, total)
			}
		}
	}
	srv := &fileServer{content: numbers(10), broken: map[int]int64{1: 0}}
	if _, _, _, err := fileManager(t, srv).ReadNodeFileBytes(t.Context(), "far", "/f", 1000); err == nil {
		t.Fatal("nothing arrived, and that is no error")
	}
}

func TestMediaIsCopiedOnce(t *testing.T) {
	for _, old := range []bool{false, true} {
		srv := &fileServer{content: numbers(9_000), tag: "v1", old: old}
		mgr := fileManager(t, srv)
		var arrived int64
		file := pathfmt.MediaFile{
			ServerID: "far", Path: "/films/a clip.MP4", Size: 9_000, ModTime: time.Unix(1_700_000_000, 5), MaxBytes: 10_000,
			Arrived: func(bytes int64) { arrived = bytes },
		}
		copied, err := mgr.FetchNodeMediaToCache(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(copied); !bytes.Equal(data, srv.content) || arrived != 9_000 || !strings.HasSuffix(copied, ".mp4") {
			t.Fatalf("old %v: %s has %d bytes, %d arrived", old, copied, len(data), arrived)
		}
		requests := len(srv.asked)
		if again, err := mgr.FetchNodeMediaToCache(t.Context(), file); err != nil || again != copied || len(srv.asked) != requests {
			t.Fatalf("old %v: the same version was asked for again: %s, %v", old, again, err)
		}
		file.ModTime = file.ModTime.Add(time.Second)
		srv.content, srv.tag = append(numbers(8_999), 7), "v2"
		again, err := mgr.FetchNodeMediaToCache(t.Context(), file)
		if data, _ := os.ReadFile(again); err != nil || !bytes.Equal(data, srv.content) {
			t.Fatalf("old %v: the new version is not there: %v", old, err)
		}
		file.Path, file.MaxBytes = "/films/long.mp4", 8_000
		if _, err := mgr.FetchNodeMediaToCache(t.Context(), file); err == nil {
			t.Fatal("a file over the limit was copied")
		}
	}
}

// A copy that broke off is not lost: the next try, also after the app started
// anew, asks only for the rest.
func TestMediaGoesOnFromWhatIsHere(t *testing.T) {
	srv := &fileServer{content: numbers(9_000), tag: "v1", broken: map[int]int64{1: 4_000, 2: 0}}
	mgr := fileManager(t, srv)
	file := pathfmt.MediaFile{ServerID: "far", Path: "/a.pdf", Size: 9_000}
	if _, err := mgr.FetchNodeMediaToCache(t.Context(), file); err == nil {
		t.Fatal("the road broke, and that is no error")
	}
	mgr.keptFiles().Flush()
	restarted := NewManager(ManagerConfig{RT: mgr.rt, Host: mgr.host})
	copied, err := restarted.FetchNodeMediaToCache(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(copied); !bytes.Equal(data, srv.content) {
		t.Fatal("the copy is not the file")
	}
	if last := srv.asked[len(srv.asked)-1]; len(srv.asked) != 3 || last.From != 4_000 || last.Version != "v1" {
		t.Fatalf("asked %+v", srv.asked)
	}
}

func TestSmallPictureIsSentOnce(t *testing.T) {
	srv := &fileServer{content: numbers(500), tag: "p1"}
	mgr := fileManager(t, srv)
	ask := kongrpc.ImageAsk{Path: "/a.png", MaxSide: 100}
	for range 2 {
		var got bytes.Buffer
		meta, _, err := mgr.ReadNodeImage(t.Context(), "far", ask, &got)
		if err != nil || meta.Unchanged || meta.OrigWidth != 40 || !bytes.Equal(got.Bytes(), srv.content) {
			t.Fatalf("%+v, %d bytes, %v", meta, got.Len(), err)
		}
	}
	if srv.pictures != 1 {
		t.Fatalf("the picture was sent %d times", srv.pictures)
	}
	if content, meta, ok := mgr.KeptNodeImage("far", ask); !ok || meta.OrigWidth != 40 || !bytes.Equal(content, srv.content) {
		t.Fatal("it is not here for a time without its computer")
	}
	srv.content, srv.tag = numbers(700), "p2"
	var got bytes.Buffer
	if _, _, err := mgr.ReadNodeImage(t.Context(), "far", ask, &got); err != nil || got.Len() != 700 {
		t.Fatalf("the new picture has %d bytes, %v", got.Len(), err)
	}
}

func TestMediaThatChangesOnItsWayStartsOver(t *testing.T) {
	srv := &fileServer{content: numbers(9_000), tag: "v1", broken: map[int]int64{1: 4000}}
	srv.sending = func(request int) {
		if request == 2 {
			srv.content, srv.tag = bytes.Repeat([]byte("new"), 1000), "v2"
		}
	}
	copied, err := fileManager(t, srv).FetchNodeMediaToCache(t.Context(), pathfmt.MediaFile{ServerID: "far", Path: "/a.pdf", Size: 9_000})
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(copied); !bytes.Equal(data, srv.content) {
		t.Fatalf("the copy mixes two versions: %d bytes", len(data))
	}
}
