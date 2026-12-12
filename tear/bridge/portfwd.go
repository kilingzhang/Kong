// Port forwarding listener manager target for the Tear model tests.
//
// The bridge owns a real ListenerManager whose tunnel dialer connects to a
// loopback echo server started here, so the model drives real listeners,
// accept loops, stream accounting, and rule teardown. All reply payloads carry
// the full rule list so the model can check ordering and counters after every
// step.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/portfwd"
)

type portfwdAction struct {
	Op         string `json:"op"`
	RuleID     string `json:"ruleId"`
	LocalBind  string `json:"localBind"`
	TargetHost string `json:"targetHost"`
	TargetPort int    `json:"targetPort"`
	Payload    string `json:"payload"`
	FailDials  bool   `json:"failDials"`
	Count      int    `json:"count"`
}

type portfwdRuleView struct {
	RuleID        string `json:"ruleId"`
	LocalAddr     string `json:"localAddr"`
	TargetHost    string `json:"targetHost"`
	TargetPort    int    `json:"targetPort"`
	ActiveStreams int    `json:"activeStreams"`
	TotalStreams  uint64 `json:"totalStreams"`
}

type portfwdReply struct {
	Rules  []portfwdRuleView `json:"rules"`
	Active int               `json:"active"`
	Rule   *portfwdRuleView  `json:"rule,omitempty"`
	Data   string            `json:"data,omitempty"`
	Error  string            `json:"error,omitempty"`
}

type portfwdServer struct {
	mu       sync.Mutex
	manager  *portfwd.ListenerManager
	echoLn   net.Listener
	echoAddr string
	failDial bool
	held     []net.Conn
}

func newPortfwdServer() *portfwdServer {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic("tear portfwd: echo listener: " + err.Error())
	}
	s := &portfwdServer{echoLn: echoLn, echoAddr: echoLn.Addr().String()}
	go s.acceptEcho()
	s.manager = portfwd.NewListenerManager(portfwd.ListenerManagerOptions{
		IdleTimeout:      2 * time.Second,
		DialTimeout:      2 * time.Second,
		MaxActiveStreams: 8,
		DialTunnel: func(ctx context.Context, _ kongproto.PortForwardSpec) (net.Conn, error) {
			s.mu.Lock()
			fail := s.failDial
			s.mu.Unlock()
			if fail {
				return nil, errors.New("tear portfwd: dial failure requested")
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", s.echoAddr)
		},
	})
	return s
}

func (s *portfwdServer) acceptEcho() {
	for {
		conn, err := s.echoLn.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			buf := make([]byte, 4096)
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, rErr := c.Read(buf)
			if rErr != nil {
				return
			}
			_, _ = c.Write(append([]byte("echo:"), buf[:n]...))
		}(conn)
	}
}

func portfwdView(st kongproto.PortForwardRuleStatus) portfwdRuleView {
	return portfwdRuleView{
		RuleID:        st.RuleID,
		LocalAddr:     st.LocalAddr,
		TargetHost:    st.TargetHost,
		TargetPort:    st.TargetPort,
		ActiveStreams: st.ActiveStreams,
		TotalStreams:  st.TotalStreams,
	}
}

func (s *portfwdServer) snapshotLocked() []portfwdRuleView {
	list := s.manager.List()
	out := make([]portfwdRuleView, 0, len(list))
	for _, st := range list {
		out = append(out, portfwdView(st))
	}
	return out
}

func (s *portfwdServer) replyLocked() portfwdReply {
	return portfwdReply{Rules: s.snapshotLocked(), Active: s.manager.ActiveStreamCount()}
}

// settle waits until no forwarded stream remains, so stream counters reported
// to the model never depend on scheduler timing.
func (s *portfwdServer) settle() int {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		n := s.manager.ActiveStreamCount()
		if n == 0 {
			return 0
		}
		time.Sleep(2 * time.Millisecond)
	}
	return s.manager.ActiveStreamCount()
}

func (s *portfwdServer) findRule(ruleID string) (string, bool) {
	for _, st := range s.manager.List() {
		if st.RuleID == ruleID {
			return st.LocalAddr, true
		}
	}
	return "", false
}

func (s *portfwdServer) connect(ruleID, payload string) portfwdReply {
	s.mu.Lock()
	addr, ok := s.findRule(ruleID)
	s.mu.Unlock()
	if !ok {
		s.mu.Lock()
		rep := s.replyLocked()
		s.mu.Unlock()
		rep.Error = "rule not found"
		return rep
	}
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		s.mu.Lock()
		rep := s.replyLocked()
		s.mu.Unlock()
		rep.Error = "dial local listener: " + err.Error()
		return rep
	}
	_, _ = io.WriteString(conn, payload)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	data, _ := io.ReadAll(io.LimitReader(conn, 8192))
	_ = conn.Close()
	active := s.settle()
	s.mu.Lock()
	rep := s.replyLocked()
	s.mu.Unlock()
	rep.Active = active
	rep.Data = string(data)
	return rep
}

func (s *portfwdServer) handle(req request) response {
	var a portfwdAction
	if err := json.Unmarshal(req.Action, &a); err != nil {
		return response{ID: req.ID, Error: err.Error()}
	}
	switch a.Op {
	case "open":
		st, err := s.manager.Open(kongproto.PortForwardSpec{
			RuleID:     a.RuleID,
			LocalBind:  a.LocalBind,
			TargetHost: a.TargetHost,
			TargetPort: a.TargetPort,
		})
		s.mu.Lock()
		rep := s.replyLocked()
		s.mu.Unlock()
		if err != nil {
			rep.Error = err.Error()
			return response{ID: req.ID, OK: true, Result: rep}
		}
		view := portfwdView(st)
		rep.Rule = &view
		return response{ID: req.ID, OK: true, Result: rep}
	case "close":
		err := s.manager.Close(a.RuleID)
		s.mu.Lock()
		rep := s.replyLocked()
		s.mu.Unlock()
		if err != nil {
			rep.Error = err.Error()
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "close_all":
		s.manager.CloseAll()
		s.mu.Lock()
		rep := s.replyLocked()
		s.mu.Unlock()
		return response{ID: req.ID, OK: true, Result: rep}
	case "connect":
		rep := s.connect(a.RuleID, a.Payload)
		return response{ID: req.ID, OK: true, Result: rep}
	case "fail_dials":
		s.mu.Lock()
		s.failDial = a.FailDials
		rep := s.replyLocked()
		s.mu.Unlock()
		return response{ID: req.ID, OK: true, Result: rep}
	case "snapshot":
		s.mu.Lock()
		rep := s.replyLocked()
		s.mu.Unlock()
		return response{ID: req.ID, OK: true, Result: rep}
	default:
		return response{ID: req.ID, Error: fmt.Sprintf("unknown op %q", a.Op)}
	}
}
