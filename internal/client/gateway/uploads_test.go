package gateway

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/kongrpc"
)

const (
	fileTravels = 20 * time.Second // a whole file
	fileTrip    = time.Second      // to finish one or to drop it
)

// uploadServer takes files like another computer far away.
type uploadServer struct {
	Client
	mu      sync.Mutex
	arrived map[*kongrpc.FileUpload]time.Duration // how long each has travelled
	nodes   map[string]string                     // which computer each file went to
	dropped []string
	now     int // files on their way
	most    int
	broken  bool // no file gets through
}

func (*uploadServer) Connected() bool { return true }
func (*uploadServer) HostID() string  { return "entry" }

func (s *uploadServer) SendUpload(ctx context.Context, up *kongrpc.FileUpload, finish bool) (string, error) {
	s.mu.Lock()
	broken, left, began := s.broken, fileTravels-s.arrived[up], time.Now()
	s.now++
	s.most = max(s.most, s.now)
	s.mu.Unlock()
	if finish {
		left = max(left, fileTrip)
	}
	if broken {
		left = fileTrip
	}
	select {
	case <-time.After(left):
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now--
	switch {
	case broken:
		return "", errors.New("the road is broken")
	case ctx.Err() != nil:
		s.arrived[up] += time.Since(began)
		return "", ctx.Err()
	}
	s.arrived[up], s.nodes[up.Name] = fileTravels, up.Node
	return "/there/" + up.Name, nil
}

func (s *uploadServer) DropUpload(_ context.Context, up *kongrpc.FileUpload) error {
	time.Sleep(fileTrip)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropped = append(s.dropped, up.Name)
	return nil
}

func (s *uploadServer) state() (started int, dropped []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.arrived), slices.Clone(s.dropped)
}

type desktopHost struct{ Host }

func (desktopHost) IsDesktopPlatform() bool { return true }

type uploadTest struct {
	*Manager
	srv *uploadServer
	dir string
}

func newUploadTest(t *testing.T) uploadTest {
	srv := &uploadServer{arrived: map[*kongrpc.FileUpload]time.Duration{}, nodes: map[string]string{}}
	rt := NewRuntime()
	rt.Client = srv
	return uploadTest{NewManager(ManagerConfig{RT: &rt, Host: desktopHost{}}), srv, t.TempDir()}
}

func (u uploadTest) files(t *testing.T, names ...string) (media []agentproto.MediaInput) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(u.dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		media = append(media, agentproto.MediaInput{Kind: agentproto.MediaKindLocalImage, Path: path})
	}
	return media
}

func (u uploadTest) kept() int {
	u.Manager.files.mu.Lock()
	defer u.Manager.files.mu.Unlock()
	return len(u.Manager.files.files)
}

// send sends a message with files and returns how long they kept it.
func (u uploadTest) send(t *testing.T, media []agentproto.MediaInput) time.Duration {
	t.Helper()
	began := time.Now()
	_, _, sent, err := u.StageRemoteTurnAttachments(t.Context(), "box", "", nil, media)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range media {
		if want := "/there/" + filepath.Base(m.Path); sent[i].Path != want {
			t.Fatalf("%s arrived as %q", want, sent[i].Path)
		}
	}
	return time.Since(began)
}

func TestFilesTravelWhileThePersonWrites(t *testing.T) {
	for name, c := range map[string]struct {
		files  []string
		writes time.Duration // for so long after the files were added
		waits  time.Duration // for the files, once the message is sent
	}{
		"no time to travel":  {[]string{"a"}, 0, fileTravels + fileTrip},
		"half way":           {[]string{"a"}, 8 * time.Second, 12*time.Second + fileTrip},
		"there already":      {[]string{"a", "b"}, 30 * time.Second, fileTrip},
		"some still waiting": {[]string{"a", "b", "c", "d"}, 25 * time.Second, 15*time.Second + fileTrip},
		"others not begun":   {[]string{"a", "b", "c"}, 10 * time.Second, fileTravels},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := newUploadTest(t)
				media := u.files(t, c.files...)
				u.SendFilesAhead("draft", "box", nil, media)
				time.Sleep(c.writes)
				synctest.Wait()
				if u.srv.most > filesAheadAtOnce {
					t.Errorf("%d files travelled at once", u.srv.most)
				}
				if travelling := c.waits > fileTrip; u.SendingFiles() != travelling {
					t.Errorf("says a file is on its way: %v, want %v", !travelling, travelling)
				}
				u.SendFilesAhead("draft", "", nil, nil)
				if waits := u.send(t, media); waits != c.waits {
					t.Errorf("the message waited %s for its files, want %s", waits, c.waits)
				}
				if u.srv.nodes["a"] != "box" {
					t.Errorf("the file went to %q", u.srv.nodes["a"])
				}
				time.Sleep(time.Minute)
				if started, dropped := u.srv.state(); started != len(media) || len(dropped) > 0 {
					t.Errorf("%d uploads for %d files, dropped %v", started, len(media), dropped)
				}
				if u.kept() > 0 {
					t.Error("files of a message that was sent are kept")
				}
			})
		})
	}
}

func TestFileThatLeftItsDraftIsThrownAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := newUploadTest(t)
		media := u.files(t, "a", "b")
		u.SendFilesAhead("draft", "box", nil, media)
		time.Sleep(5 * time.Second)
		u.SendFilesAhead("draft", "box", nil, media[1:])
		time.Sleep(fileAheadGrace / 2)
		u.SendFilesAhead("draft", "box", nil, media) // it is back
		time.Sleep(fileAheadGrace)
		if _, dropped := u.srv.state(); len(dropped) > 0 {
			t.Fatalf("dropped %v, which the draft holds", dropped)
		}
		u.SendFilesAhead("other", "box", nil, media[:1])
		u.SendFilesAhead("draft", "box", nil, media[1:])
		time.Sleep(time.Minute)
		if _, dropped := u.srv.state(); len(dropped) > 0 {
			t.Fatalf("dropped %v, which another draft holds", dropped)
		}
		u.SendFilesAhead("other", "", nil, nil)
		time.Sleep(time.Minute)
		if started, dropped := u.srv.state(); started != 2 || !slices.Equal(dropped, []string{"a"}) {
			t.Fatalf("dropped %v of %d files, want a", dropped, started)
		}

		// Another computer than the one picked first.
		u.SendFilesAhead("draft", "other box", nil, media[1:])
		time.Sleep(time.Minute)
		if _, dropped := u.srv.state(); !slices.Equal(dropped, []string{"a", "b"}) {
			t.Fatalf("dropped %v", dropped)
		}
		if u.srv.nodes["b"] != "other box" {
			t.Fatalf("the file went to %q", u.srv.nodes["b"])
		}
	})
}

func TestFileThatDidNotGetThroughGoesOnLater(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := newUploadTest(t)
		media := u.files(t, "a")
		u.srv.broken = true
		u.SendFilesAhead("draft", "box", nil, media)
		time.Sleep(fileAheadRest / 2)
		synctest.Wait()
		u.srv.broken = false
		u.SendFilesAhead("draft", "box", nil, media)
		synctest.Wait()
		if u.srv.now > 0 {
			t.Fatal("the next letter sent it on its way at once")
		}
		time.Sleep(fileAheadRest)
		u.SendFilesAhead("draft", "box", nil, media)
		time.Sleep(5 * time.Second)

		// The message is sent, fails, and is in the draft again.
		u.SendFilesAhead("draft", "", nil, nil)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, _, _, err := u.StageRemoteTurnAttachments(ctx, "box", "", nil, media); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
		u.SendFilesAhead("draft", "box", nil, media)
		time.Sleep(fileTravels - 10*time.Second)
		if waits := u.send(t, media); waits != fileTrip {
			t.Fatalf("the message waited %s: its file began again", waits)
		}
		if started, dropped := u.srv.state(); started != 1 || len(dropped) > 0 {
			t.Fatalf("%d uploads, dropped %v", started, dropped)
		}
	})
}

func TestMessageWhoseFileDoesNotGetThroughFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := newUploadTest(t)
		media := u.files(t, "a", "b", "c")
		u.srv.broken = true
		if _, _, _, err := u.StageRemoteTurnAttachments(t.Context(), "box", "", nil, media); err == nil || !strings.Contains(err.Error(), "the road is broken") {
			t.Fatalf("err = %v", err)
		}
		// Nobody wants the files any more.
		time.Sleep(time.Minute)
		if u.kept() > 0 {
			t.Fatal("files of a message that was given up are kept")
		}
	})
}

func TestMessageNamesItsFilesByTheirPathsThere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := newUploadTest(t)
		here := u.files(t, "a.png", "b c.png")
		cite := func(m agentproto.MediaInput, path string) string {
			return citation.Serialize(citation.Citation{Version: citation.Version, Path: path, MediaKind: agentproto.MediaKindLocalImage, Name: m.Name})
		}
		untidy := filepath.Dir(here[0].Path) + "/./a.png"
		media := []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: " " + untidy + " ", Name: "first.png"},
			{Kind: agentproto.MediaKindImage, URL: (&url.URL{Scheme: "file", Path: here[1].Path}).String()},
			{Kind: agentproto.MediaKindImage, URL: "https://example.com/c.png"},
			{Kind: agentproto.MediaKindLocalImage, Path: "/only/there/d.png"},
		}
		atts := []string{here[0].Path, "/only/there/d.png", u.dir}
		prompt := citation.ExpandForProvider("look at " + cite(media[0], untidy) + " and " + cite(media[3], "/only/there/d.png"))
		text, gotAtts, gotMedia, err := u.StageRemoteTurnAttachments(t.Context(), "box", prompt, atts, media)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"/there/first.png", "/only/there/d.png", u.dir}; !slices.Equal(gotAtts, want) {
			t.Errorf("attachments %q, want %q", gotAtts, want)
		}
		for i, want := range []string{"/there/first.png", "/there/b c.png", "", "/only/there/d.png"} {
			if gotMedia[i].Path != want || want != "" && gotMedia[i].URL != "" {
				t.Errorf("media %d is %+v, want %q", i, gotMedia[i], want)
			}
		}
		if strings.Contains(text, u.dir) || !strings.Contains(text, "/there/first.png") || !strings.Contains(text, "/only/there/d.png") {
			t.Errorf("text %q", text)
		}
		if started, _ := u.srv.state(); started != 2 {
			t.Errorf("%d files travelled, want 2", started)
		}
		if media[0].Path != " "+untidy+" " || atts[0] != here[0].Path {
			t.Error("the draft's own lists changed")
		}

		// This computer has its files already.
		_, gotAtts, _, err = u.StageRemoteTurnAttachments(t.Context(), LocalServerID, prompt, atts, media)
		if err != nil || !slices.Equal(gotAtts, atts) {
			t.Errorf("for this computer: %q, %v", gotAtts, err)
		}
		u.SendFilesAhead("draft", LocalServerID, atts, media)
		time.Sleep(time.Minute)
		if started, _ := u.srv.state(); started != 2 {
			t.Error("a file travelled to the computer it is on")
		}
	})
}

func TestChangedFileTravelsAnew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := newUploadTest(t)
		media := u.files(t, "a")
		u.SendFilesAhead("draft", "box", nil, media)
		time.Sleep(time.Minute)
		if err := os.WriteFile(media[0].Path, []byte("changed since"), 0o600); err != nil {
			t.Fatal(err)
		}
		if waits := u.send(t, media); waits != fileTravels {
			t.Fatalf("the message waited %s for the new version, want %s", waits, fileTravels)
		}
		time.Sleep(time.Minute)
		if started, dropped := u.srv.state(); started != 2 || len(dropped) != 1 {
			t.Fatalf("%d uploads, dropped %v", started, dropped)
		}
	})
}
