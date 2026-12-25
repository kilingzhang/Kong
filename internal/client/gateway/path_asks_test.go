package gateway

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// pathServer answers fs.stat like a computer that has the files /f… and the
// folders /d….
type pathServer struct {
	Client
	old   bool // answers for one path per request
	fail  error
	mu    sync.Mutex
	asked [][]string
}

func (*pathServer) Connected() bool { return true }
func (*pathServer) HostID() string  { return "" }

func (s *pathServer) CallNode(_ context.Context, _, method string, params, out any) error {
	in := params.(kongrpc.FSStatInput)
	s.mu.Lock()
	s.asked = append(s.asked, append([]string{in.Path}, in.Paths...))
	s.mu.Unlock()
	if method != "fs.stat" || s.fail != nil {
		return s.fail
	}
	if strings.HasPrefix(in.Path, "bad") {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path must be absolute")
	}
	kind := func(path string) kongrpc.FSPathKind {
		switch path[:2] {
		case "/f":
			return kongrpc.FSPathKind{Path: path, Kind: "file"}
		case "/d":
			return kongrpc.FSPathKind{Path: path, Kind: "directory"}
		case "/m", "/g":
			return kongrpc.FSPathKind{Path: path, Kind: "missing"}
		}
		return kongrpc.FSPathKind{Kind: "missing"}
	}
	first := kind(in.Path)
	answer := kongrpc.FSStatOutput{Path: first.Path, Exists: first.Kind != "missing", IsDir: first.Kind == "directory", Kind: first.Kind}
	if !s.old {
		for _, path := range in.Paths {
			answer.Paths = append(answer.Paths, kind(path))
		}
	}
	*out.(*kongrpc.FSStatOutput) = answer
	return nil
}

func TestOneQuestionForManyPaths(t *testing.T) {
	lost := kongproto.NewAPIError(kongproto.ErrCodeDeadlineExceeded, 504, "timeout")
	paths := []string{"/f1", "/d1", "/m1", "/f2"}
	want := []pathfmt.PathKind{pathfmt.PathFile, pathfmt.PathDir, pathfmt.PathMissing, pathfmt.PathFile}
	for name, c := range map[string]struct {
		srv      *pathServer
		paths    []string
		want     []pathfmt.PathKind
		requests int
	}{
		"a Kong of today":   {&pathServer{}, paths, want, 1},
		"an older Kong":     {&pathServer{old: true}, paths, want, 4},
		"one path":          {&pathServer{old: true}, paths[:1], want[:1], 1},
		"first is no path":  {&pathServer{old: true}, []string{"bad", "/f1"}, []pathfmt.PathKind{pathfmt.PathMissing, pathfmt.PathFile}, 2},
		"no answer in time": {&pathServer{fail: lost}, paths, make([]pathfmt.PathKind, 4), 1},
	} {
		t.Run(name, func(t *testing.T) {
			rt := NewRuntime()
			rt.Client = c.srv
			answers := NewManager(ManagerConfig{RT: &rt, Host: &pathHost{}}).askAboutPaths(context.Background(), LocalServerID, c.paths)
			if len(c.srv.asked) != c.requests {
				t.Errorf("%d requests, want %d: %v", len(c.srv.asked), c.requests, c.srv.asked)
			}
			for i, answer := range answers {
				if answer.path != c.paths[i] || answer.stat.Kind != c.want[i] {
					t.Errorf("answer %d: %+v, want %s of kind %v", i, answer, c.paths[i], c.want[i])
				}
				if !errors.Is(answer.err, c.srv.fail) && !isTerminalBadStatError(answer.err) {
					t.Errorf("%s: %v", answer.path, answer.err)
				}
			}
		})
	}
}

// pathHost runs what is posted to it when the test says so.
type pathHost struct {
	Host
	posted chan func()
	drawn  int
}

func (*pathHost) IsRuntimeReady() bool                          { return true }
func (h *pathHost) PostHubUIUpdate(fn func())                   { h.posted <- fn }
func (h *pathHost) InvalidateAllWindows()                       { h.drawn++ }
func (*pathHost) InvalidateAgentCodeLinkCachesForServer(string) {}

func TestPathsOfAFrameAreAskedTogether(t *testing.T) {
	srv := &pathServer{}
	rt := NewRuntime()
	rt.Client = srv
	host := &pathHost{posted: make(chan func(), 8)}
	g := NewManager(ManagerConfig{RT: &rt, Host: host})
	paths := []string{"/f1", "/d1", "/m1"}
	for range 2 { // the same frame drawn twice asks once
		for _, path := range paths {
			if _, pending := g.AgentCachedPathForServer(LocalServerID, path); !pending {
				t.Fatalf("%s has an answer before anyone was asked", path)
			}
		}
	}
	(<-host.posted)()
	if len(srv.asked) != 1 || !slices.Equal(srv.asked[0], paths) {
		t.Fatalf("asked %v, want one question for %v", srv.asked, paths)
	}
	if host.drawn != 1 {
		t.Errorf("the windows are drawn %d times for one answer", host.drawn)
	}
	for i, want := range []pathfmt.PathKind{pathfmt.PathFile, pathfmt.PathDir, pathfmt.PathMissing} {
		if stat, pending := g.AgentCachedPathForServer(LocalServerID, paths[i]); pending || stat.Kind != want {
			t.Errorf("%s: %+v, pending %v", paths[i], stat, pending)
		}
	}
}

// A path of another system cannot appear later, so it is asked for once, while
// a file that is missing is looked for again.
func TestAPathThatCannotBeThereIsAskedForOnce(t *testing.T) {
	srv := &pathServer{}
	rt := NewRuntime()
	rt.Client = srv
	host := &pathHost{posted: make(chan func(), 8)}
	cache := &FSCacheState{}
	g := NewManager(ManagerConfig{RT: &rt, Host: host, FSCache: cache})
	const never, later = `C:\work\a.go`, "/gone.txt"
	look := func() {
		g.AgentCachedPathForServer(LocalServerID, never)
		g.AgentCachedPathForServer(LocalServerID, later)
	}
	look()
	(<-host.posted)()
	g.ForgetMissingPaths(LocalServerID)
	look()
	(<-host.posted)()
	if len(srv.asked) != 2 || !slices.Equal(srv.asked[1], []string{later}) {
		t.Fatalf("asked %v, want only %s again", srv.asked, later)
	}
	if stat, pending := g.AgentCachedPathForServer(LocalServerID, never); pending || stat.Kind != pathfmt.PathMissing {
		t.Fatalf("%s: %+v, pending %v", never, stat, pending)
	}
}
