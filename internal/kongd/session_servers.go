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
	"net"
	"net/http"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/portfwd"
)

// This file connects an agent here to the tool servers of a project on another
// computer. The project's side is in project_servers.go.

const (
	// toolServerPatience is how long a message waits for the project's
	// computer to be reachable again.
	toolServerPatience = 30 * time.Second
	toolServerRetry    = time.Second
)

func (s *Server) handleSessionServerHTTP(w http.ResponseWriter, r *http.Request) {
	if !isPrincipalLocal(principalFromContext(r.Context())) {
		http.Error(w, "a session's tool servers are only for its own computer", http.StatusForbidden)
		return
	}
	agent, err := portfwd.ServeUpgrade(w, r)
	if err != nil {
		return
	}
	defer agent.Close()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	lines := bufio.NewReader(agent)
	var open kongproto.SessionServerOpen
	if err := readFirstLine(agent, lines, &open); err != nil {
		return
	}
	link := &toolServerLink{
		agent:   agent,
		dial:    func(ctx context.Context) (net.Conn, error) { return s.dialProjectServer(ctx, open) },
		waiting: make(map[string]json.RawMessage),
	}
	defer link.close()
	if err := link.connect(ctx, 0); err != nil {
		apiErr, ok := kongproto.AsAPIError(err)
		if !ok {
			apiErr = kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, err.Error())
		}
		_ = writeLine(agent, kongproto.ProjectServerOpened{Error: apiErr})
		return
	}
	if writeLine(agent, kongproto.ProjectServerOpened{}) != nil {
		return
	}
	for {
		line, err := lines.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			link.send(ctx, line)
		}
		if err != nil {
			return
		}
	}
}

func (s *Server) dialProjectServer(ctx context.Context, open kongproto.SessionServerOpen) (net.Conn, error) {
	mountRoot, client, err := s.runnerWorkspace(open.SessionID)
	if err != nil {
		return nil, err
	}
	sess, _, ok := s.agent.FindSessionAny(open.SessionID)
	if !ok || sess.ProjectHost == "" {
		return nil, fmt.Errorf("session %q does not work in a project of another computer", open.SessionID)
	}
	var conn net.Conn
	err = client.With(ctx, func(auth kongproto.WSFSAuth, _ uint64) error {
		peer, ok := s.transports.peerHub.PeerClient(sess.ProjectHost)
		if !ok {
			return errors.New("the project's computer cannot be reached")
		}
		conn, err = peer.OpenToolServer(ctx, kongproto.ProjectServerPath, kongproto.ProjectServerOpen{
			WSFSAuth: auth, Engine: sess.ActiveEngine(), Name: open.Name, MountRoot: mountRoot,
		})
		return err
	})
	return conn, err
}

// toolServerLink carries the messages between an agent and one tool server.
// The agent keeps its end for as long as it runs. When the connection to the
// project's computer is lost, the calls that wait get an error, and the next
// message starts the server again.
type toolServerLink struct {
	agent net.Conn
	dial  func(ctx context.Context) (net.Conn, error)

	// greeting is what the agent opened the conversation with. A server that
	// was started again gets it from here.
	greeting [][]byte

	mu      sync.Mutex
	project net.Conn // nil while there is no connection
	// waiting are the calls the server has not answered.
	waiting map[string]json.RawMessage
}

// connect starts the server, and tries again for as long as patience says.
func (l *toolServerLink) connect(ctx context.Context, patience time.Duration) error {
	until := time.Now().Add(patience)
	for {
		attempt, cancel := context.WithTimeout(ctx, max(patience, 30*time.Second))
		conn, err := l.dial(attempt)
		cancel()
		if err == nil {
			lines := bufio.NewReader(conn)
			if err = l.greet(conn, lines); err == nil {
				l.mu.Lock()
				l.project = conn
				l.mu.Unlock()
				go l.receive(conn, lines)
				return nil
			}
			_ = conn.Close()
		}
		// What the project's computer refuses, it refuses the next time too.
		if apiErr, ok := kongproto.AsAPIError(err); ok && apiErr.Status == http.StatusNotFound || !time.Now().Before(until) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(toolServerRetry):
		}
	}
}

// greet repeats the start of the conversation for a server that was started
// again. The agent has the answer to it already.
func (l *toolServerLink) greet(conn net.Conn, lines *bufio.Reader) error {
	for i, line := range l.greeting {
		if _, err := conn.Write(append(bytes.Clone(line), '\n')); err != nil {
			return err
		}
		if i > 0 {
			continue
		}
		_ = conn.SetReadDeadline(time.Now().Add(toolServerPatience))
		if _, err := lines.ReadBytes('\n'); err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Time{})
	}
	return nil
}

type toolMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

func (m toolMessage) call() bool { return m.Method != "" && len(m.ID) > 0 }

// send passes a message of the agent on.
func (l *toolServerLink) send(ctx context.Context, line []byte) {
	var msg toolMessage
	_ = json.Unmarshal(line, &msg)
	l.mu.Lock()
	conn := l.project
	l.mu.Unlock()
	if conn == nil {
		if !msg.call() {
			return
		}
		if err := l.connect(ctx, toolServerPatience); err != nil {
			l.refuse(msg.ID, "The project's computer cannot be reached: "+err.Error())
			return
		}
	}
	l.mu.Lock()
	conn = l.project
	if conn != nil && msg.call() {
		l.waiting[string(msg.ID)] = msg.ID
	}
	l.mu.Unlock()
	if conn == nil {
		l.refuse(msg.ID, lostToolServer)
		return
	}
	if msg.Method == "initialize" {
		l.greeting = [][]byte{bytes.Clone(line)}
	} else if msg.Method == "notifications/initialized" && len(l.greeting) == 1 {
		l.greeting = append(l.greeting, bytes.Clone(line))
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		l.lost(conn)
	}
}

// receive passes the server's messages to the agent until the connection ends.
func (l *toolServerLink) receive(conn net.Conn, lines *bufio.Reader) {
	defer l.lost(conn)
	for {
		line, err := lines.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var msg toolMessage
			_ = json.Unmarshal(line, &msg)
			l.mu.Lock()
			if msg.Method == "" {
				delete(l.waiting, string(msg.ID))
			}
			_, writeErr := l.agent.Write(append(line, '\n'))
			l.mu.Unlock()
			if writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

const lostToolServer = "The connection to this tool server was lost while the call ran. It may have finished there. Check before you call it again."

// lost ends a connection, and answers the calls that wait on it.
func (l *toolServerLink) lost(conn net.Conn) {
	_ = conn.Close()
	l.mu.Lock()
	if l.project != conn {
		l.mu.Unlock()
		return
	}
	l.project = nil
	waiting := l.waiting
	l.waiting = make(map[string]json.RawMessage)
	l.mu.Unlock()
	for _, id := range waiting {
		l.refuse(id, lostToolServer)
	}
}

func (l *toolServerLink) refuse(id json.RawMessage, message string) {
	if len(id) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = writeLine(io.Writer(l.agent), map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32000, "message": message},
	})
}

func (l *toolServerLink) close() {
	l.mu.Lock()
	conn := l.project
	l.project, l.waiting = nil, nil
	l.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}
