//go:build !ios && !android

package kongd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"kong/internal/childproc"
	"kong/internal/kongproto"
	"kong/internal/mountpath"
	"kong/internal/projectsetup"
	"kong/internal/transport/portfwd"
)

// A tool server of a project runs on the project's computer. An agent on
// another computer talks to it over a stream between the two Kongs, one line
// for each message (docs/specs/chat-home.md, 6.3). This file is the project's
// side.

// toolServer is a running tool server, or a connection to one.
type toolServer interface {
	send(ctx context.Context, line []byte) error
	receive(ctx context.Context) ([]byte, error)
	close()
}

func (s *Server) handleProjectServerHTTP(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !isYourDevice(p) {
		http.Error(w, "tool servers are only for your devices", http.StatusForbidden)
		return
	}
	conn, err := portfwd.ServeUpgrade(w, r)
	if err != nil {
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	lines := bufio.NewReader(conn)
	var open kongproto.ProjectServerOpen
	if err := readFirstLine(conn, lines, &open); err != nil {
		return
	}
	project, apiErr := s.lentProject(ctx, p, open.WSFSAuth, 0, open.MountRoot)
	var server toolServer
	if apiErr == nil {
		server, apiErr = s.openProjectServer(ctx, project.Project, open.Engine, open.Name)
	}
	if err := writeLine(conn, kongproto.ProjectServerOpened{Error: apiErr}); err != nil || apiErr != nil {
		if server != nil {
			server.close()
		}
		return
	}
	defer server.close()

	go func() {
		defer cancel()
		for {
			line, err := lines.ReadBytes('\n')
			if line = bytes.TrimSpace(line); len(line) > 0 {
				if server.send(ctx, movePaths(project.toHost, line)) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	// Each of the two ends a read that waits for the other.
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		server.close()
	})
	defer stop()
	for {
		line, err := server.receive(ctx)
		if line = bytes.TrimSpace(line); len(line) > 0 {
			if _, writeErr := conn.Write(append(movePaths(project.toMount, line), '\n')); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// readFirstLine reads what the other side opens the stream with.
func readFirstLine(conn net.Conn, lines *bufio.Reader, into any) error {
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	line, err := lines.ReadBytes('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, into)
}

func writeLine(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(raw, '\n'))
	return err
}

// movePaths writes the paths in a message as the other computer has them.
func movePaths(r *mountpath.Rewriter, line []byte) []byte {
	if !json.Valid(line) {
		return line
	}
	return mountpath.Value(r, json.RawMessage(line))
}

func (s *Server) openProjectServer(ctx context.Context, project projectsetup.Project, engine, name string) (toolServer, *kongproto.APIError) {
	setup := project.Read(engine)
	server, ok := setup.Server(name)
	if !ok {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("the project has no tool server named %q", name))
	}
	var out toolServer
	var err error
	env := applyRemoteExecEnv(project.Env, setup.Env)
	if server.URL != "" {
		out, err = s.reachToolServer(ctx, project, server, env)
	} else {
		out, err = startToolServer(ctx, s.logger, server, applyRemoteExecEnv(env, server.Env))
	}
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, fmt.Sprintf("tool server %q did not start: %v", name, err))
	}
	return out, nil
}

// startedServer is a server that is a program, which reads and writes lines.
type startedServer struct {
	cmd   *childproc.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
	quiet func() error // ends the reading of out
	ended chan struct{}
	stop  context.CancelFunc
	once  sync.Once
}

func startToolServer(ctx context.Context, logger *log.Logger, server projectsetup.Server, env []string) (*startedServer, error) {
	program, err := remoteExecResolveProgram(server.Command[0], env)
	if err != nil {
		return nil, err
	}
	// The program gets a moment to end by itself after the stream did.
	ctx, stop := context.WithCancel(context.WithoutCancel(ctx))
	cmd := childproc.Command(ctx, program, server.Command[1:]...)
	cmd.Dir, cmd.Env = server.Dir, env
	said := &remoteExecLimitedBuffer{limit: 16 << 10}
	cmd.Stderr = said
	configureRemoteExecProcess(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		stop()
		return nil, err
	}
	read, write := io.Pipe()
	cmd.Stdout = write
	if err := cmd.Start(); err != nil {
		stop()
		return nil, err
	}
	s := &startedServer{cmd: cmd, in: in, out: bufio.NewReader(read), quiet: read.Close, ended: make(chan struct{}), stop: stop}
	go func() {
		err := cmd.Wait()
		_ = write.Close()
		close(s.ended)
		if err != nil && ctx.Err() == nil && logger != nil {
			logger.Printf("project tool server %s ended: %v: %s", server.Name, err, strings.TrimSpace(said.String()))
		}
	}()
	return s, nil
}

func (s *startedServer) send(_ context.Context, line []byte) error {
	_, err := s.in.Write(append(line, '\n'))
	return err
}

func (s *startedServer) receive(context.Context) ([]byte, error) { return s.out.ReadBytes('\n') }

func (s *startedServer) close() {
	s.once.Do(func() {
		_ = s.in.Close()
		_ = s.quiet()
		select {
		case <-s.ended:
		case <-time.After(2 * time.Second):
		}
		// Programs it started may be left in its group.
		_ = s.cmd.Cancel()
		s.stop()
	})
}

// reachedServer is a server at an address that only this computer reaches.
type reachedServer struct {
	conn mcp.Connection
	http *serverHeaders
}

// serverHeaders adds the headers of a server to each request.
type serverHeaders struct {
	headers map[string]string
	version atomic.Value // the protocol version both sides chose
}

func (h *serverHeaders) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for name, value := range h.headers {
		req.Header.Set(name, value)
	}
	if version, _ := h.version.Load().(string); version != "" && req.Header.Get("Mcp-Protocol-Version") == "" {
		req.Header.Set("Mcp-Protocol-Version", version)
	}
	return http.DefaultTransport.RoundTrip(req)
}

func (s *Server) reachToolServer(ctx context.Context, project projectsetup.Project, server projectsetup.Server, env []string) (*reachedServer, error) {
	headers := &serverHeaders{headers: server.Headers}
	if server.HeadersHelper != "" {
		more, err := headersFrom(ctx, project.Root, server.HeadersHelper, env)
		if err != nil {
			return nil, err
		}
		headers.headers = more
		for name, value := range server.Headers {
			if _, set := more[name]; !set {
				more[name] = value
			}
		}
	}
	client := &http.Client{Transport: headers}
	var transport mcp.Transport = &mcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: client, MaxRetries: 2}
	if server.SSE {
		transport = &mcp.SSEClientTransport{Endpoint: server.URL, HTTPClient: client}
	}
	conn, err := transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &reachedServer{conn: conn, http: headers}, nil
}

// headersFrom runs the project's command that prints the headers of a server.
func headersFrom(ctx context.Context, dir, command string, env []string) (map[string]string, error) {
	out, err := runRemoteExec(ctx, kongproto.ResolvedRemoteExec{
		Command: []string{command}, Shell: kongproto.RemoteExecDefaultShell, Cwd: dir,
		Timeout: 10 * time.Second, MaxOutputBytes: 64 << 10,
	}, env, nil)
	if err != nil {
		return nil, err
	}
	if out.ExitCode != 0 {
		return nil, fmt.Errorf("the command for its headers failed: %s", strings.TrimSpace(out.Stderr))
	}
	headers := make(map[string]string)
	if err := json.Unmarshal([]byte(out.Stdout), &headers); err != nil {
		return nil, errors.New("the command for its headers did not print a JSON object")
	}
	return headers, nil
}

func (s *reachedServer) send(ctx context.Context, line []byte) error {
	msg, err := jsonrpc.DecodeMessage(line)
	if err != nil {
		return err
	}
	// A call takes until its answer comes, and others must not wait for it.
	if call, ok := msg.(*jsonrpc.Request); ok && call.IsCall() && call.Method != "initialize" {
		go func() {
			if s.conn.Write(ctx, msg) != nil {
				_ = s.conn.Close()
			}
		}()
		return nil
	}
	return s.conn.Write(ctx, msg)
}

func (s *reachedServer) receive(ctx context.Context) ([]byte, error) {
	msg, err := s.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if answer, ok := msg.(*jsonrpc.Response); ok && s.http.version.Load() == nil {
		var result struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(answer.Result, &result) == nil && result.ProtocolVersion != "" {
			s.http.version.Store(result.ProtocolVersion)
		}
	}
	return jsonrpc.EncodeMessage(msg)
}

func (s *reachedServer) close() { _ = s.conn.Close() }
