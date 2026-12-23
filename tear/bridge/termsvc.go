// Bridge target termsvc drives a real termsvc.Service with /bin/sh children.
// The model observes session creation, resize, restart (including spawn
// failures), agent binding, close-by-project/agent, bounded closed-history
// retention, and service shutdown.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/termsvc"
)

type termAction struct {
	Op             string `json:"op"`
	ID             string `json:"id"`
	ProjectID      string `json:"projectId"`
	AgentSessionID string `json:"agentSessionId"`
	Command        string `json:"command"`
	Cwd            string `json:"cwd"`
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
	Marker         string `json:"marker"`
	TimeoutMs      int    `json:"timeoutMs"`
	Count          int    `json:"count"`
}

type termView struct {
	ID             string `json:"id"`
	ProjectID      string `json:"projectId,omitempty"`
	AgentSessionID string `json:"agentSessionId,omitempty"`
	Title          string `json:"title"`
	Cwd            string `json:"cwd"`
	Shell          string `json:"shell"`
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
	Exited         bool   `json:"exited"`
	ExitCode       int    `json:"exitCode"`
	CreatedAtMicro int64  `json:"createdAtMicro"`
}

type termEventView struct {
	TerminalID string `json:"terminalId"`
	Kind       string `json:"kind"`
	ExitCode   int    `json:"exitCode,omitempty"`
}

type termsvcServer struct {
	mu         sync.Mutex
	svc        *termsvc.Service
	workDir    string
	indexCalls int
	events     []termEventView
	closed     bool
}

func newTermsvcServer() *termsvcServer {
	ensureTerminalLibEnv()
	s := &termsvcServer{}
	dir, err := os.MkdirTemp("", "kong-tear-termsvc-")
	if err != nil {
		panic(err)
	}
	s.workDir = dir
	s.svc = termsvc.NewService(func([]kongproto.SessionInfo) {
		s.mu.Lock()
		s.indexCalls++
		s.mu.Unlock()
	}, func(ev kongproto.Event) {
		s.mu.Lock()
		if len(s.events) < 200 {
			s.events = append(s.events, termEventView{
				TerminalID: ev.TerminalID,
				Kind:       ev.Kind,
				ExitCode:   ev.ExitCode,
			})
		}
		s.mu.Unlock()
	})
	return s
}

// ensureTerminalLibEnv points MYGO_GHOSTTY_VT at a local runtime library when
// the caller did not provide one, so the bridge works from a plain checkout.
func ensureTerminalLibEnv() {
	if os.Getenv("MYGO_GHOSTTY_VT") != "" {
		return
	}
	candidates := []string{}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "..", "build", "darwin-arm64", "Kong.app", "Contents", "Resources", "libghostty-vt.dylib"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		pattern := filepath.Join(home, "Library", "Application Support", "Kong", "servers", "*", "Kong Server.app", "Contents", "Resources", "libghostty-vt.dylib")
		if matches, err := filepath.Glob(pattern); err == nil {
			candidates = append(candidates, matches...)
		}
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			_ = os.Setenv("MYGO_GHOSTTY_VT", cand)
			return
		}
	}
}

func (s *termsvcServer) view(info kongproto.SessionInfo) termView {
	cwd := info.Cwd
	if cwd == s.workDir {
		cwd = "$WORK"
	}
	return termView{
		ID:             info.ID,
		ProjectID:      info.ProjectID,
		AgentSessionID: info.AgentSessionID,
		Title:          info.Title,
		Cwd:            cwd,
		Shell:          info.Shell,
		Cols:           info.Cols,
		Rows:           info.Rows,
		Exited:         info.Exited,
		ExitCode:       info.ExitCode,
		CreatedAtMicro: info.CreatedAt.UnixMicro(),
	}
}

func (s *termsvcServer) views() []termView {
	list := s.svc.List()
	out := make([]termView, 0, len(list))
	for _, info := range list {
		out = append(out, s.view(info))
	}
	return out
}

func termCommand(kind string) []string {
	switch kind {
	case "long":
		return []string{"/bin/sh", "-c", "sleep 8"}
	case "echoer":
		return []string{"/bin/sh", "-c", `while IFS= read -r line; do printf 'got:%s\n' "$line"; done`}
	case "exit3":
		return []string{"/bin/sh", "-c", "exit 3"}
	case "invalid":
		return []string{"/nonexistent-tear-binary"}
	default:
		return nil
	}
}

func (s *termsvcServer) missingDir() string {
	return filepath.Join(s.workDir, "missing-dir")
}

func (s *termsvcServer) createCwd(kind string) string {
	if kind == "bad" {
		return s.missingDir()
	}
	return s.workDir
}

func (s *termsvcServer) restartCwd(kind string) string {
	switch kind {
	case "bad":
		return s.missingDir()
	case "temp":
		return s.workDir
	default:
		return ""
	}
}

func termErrKind(err error) string {
	switch {
	case errors.Is(err, termsvc.ErrServiceClosed):
		return "closed"
	case errors.Is(err, termsvc.ErrSessionExists):
		return "exists"
	case errors.Is(err, termsvc.ErrSessionNotFound):
		return "not_found"
	case errors.Is(err, termsvc.ErrInvalidParams):
		return "invalid_params"
	default:
		return "spawn"
	}
}

func putTermErr(result map[string]any, err error) {
	result["error"] = err.Error()
	result["errorKind"] = termErrKind(err)
}

func termTail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[len(s)-limit:]
}

// echoMarker subscribes to raw output, writes marker into the PTY, and waits
// for the shell to echo it back as "got:<marker>". It is used both by the
// wait_output op and by the history fill loop, so history text is recorded
// deterministically.
func (s *termsvcServer) echoMarker(id, marker string, timeout time.Duration) (string, bool, error) {
	var mu sync.Mutex
	var buf strings.Builder
	done := make(chan struct{})
	var once sync.Once
	unsub, err := s.svc.SubscribeRawOutput(id, func(p []byte) {
		if len(p) == 0 {
			return
		}
		mu.Lock()
		if buf.Len() < 64<<10 {
			buf.Write(p)
		}
		text := buf.String()
		mu.Unlock()
		if strings.Contains(text, "got:"+marker) {
			once.Do(func() { close(done) })
		}
	})
	if err != nil {
		return "", false, err
	}
	defer unsub()
	if err := s.svc.WriteInput(id, []byte(marker+"\n")); err != nil {
		return "", false, err
	}
	select {
	case <-done:
		mu.Lock()
		defer mu.Unlock()
		return termTail(buf.String(), 512), true, nil
	case <-time.After(timeout):
		mu.Lock()
		defer mu.Unlock()
		return termTail(buf.String(), 512), false, nil
	}
}

func (s *termsvcServer) fillHistory(count int) (int, error) {
	if count <= 0 || count > 50 {
		return 0, fmt.Errorf("bad fill count %d", count)
	}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("hist-%d", i)
		if _, err := s.svc.Create(kongproto.CreateParams{
			ID:      id,
			Command: termCommand("echoer"),
			Cwd:     s.workDir,
			Cols:    80,
			Rows:    24,
		}); err != nil {
			return i, err
		}
		if _, ok, err := s.echoMarker(id, "fill-"+id, 3*time.Second); err != nil {
			s.svc.CloseSession(id)
			return i, err
		} else if !ok {
			s.svc.CloseSession(id)
			return i, fmt.Errorf("no echo output for %s", id)
		}
		s.svc.CloseSession(id)
	}
	return count, nil
}

func (s *termsvcServer) handle(req request) response {
	var a termAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	result := map[string]any{}
	switch req.Op {
	case "create":
		info, err := s.svc.Create(kongproto.CreateParams{
			ID:             a.ID,
			ProjectID:      a.ProjectID,
			AgentSessionID: a.AgentSessionID,
			Cwd:            s.createCwd(a.Cwd),
			Command:        termCommand(a.Command),
			Cols:           a.Cols,
			Rows:           a.Rows,
		})
		if err != nil {
			putTermErr(result, err)
		} else {
			result["info"] = s.view(info)
		}
	case "get":
		info, ok := s.svc.Get(a.ID)
		result["found"] = ok
		if ok {
			result["info"] = s.view(info)
		}
	case "resize":
		info, err := s.svc.Resize(kongproto.ResizeParams{TerminalID: a.ID, Cols: a.Cols, Rows: a.Rows})
		if err != nil {
			putTermErr(result, err)
		} else {
			result["info"] = s.view(info)
		}
	case "clear":
		cleared, err := s.svc.Clear(a.ID)
		if err != nil {
			putTermErr(result, err)
		} else {
			result["cleared"] = cleared
		}
	case "restart":
		info, err := s.svc.Restart(kongproto.RestartParams{
			TerminalID: a.ID,
			Cwd:        s.restartCwd(a.Cwd),
			Command:    termCommand(a.Command),
		})
		if err != nil {
			putTermErr(result, err)
		} else {
			result["info"] = s.view(info)
		}
	case "bind":
		info, err := s.svc.BindAgentSession(kongproto.BindSessionParams{TerminalID: a.ID, AgentSessionID: a.AgentSessionID})
		if err != nil {
			putTermErr(result, err)
		} else {
			result["info"] = s.view(info)
		}
	case "close_session":
		result["closed"] = s.svc.CloseSession(a.ID)
	case "close_project":
		result["count"] = s.svc.CloseByProject(a.ProjectID)
	case "close_agent":
		result["count"] = s.svc.CloseByAgentSession(a.AgentSessionID)
	case "closed_history":
		hist, ok := s.svc.ClosedHistory(a.ID)
		result["found"] = ok
		if ok {
			result["text"] = string(hist)
		}
	case "wait_exit":
		timeout := time.Duration(a.TimeoutMs) * time.Millisecond
		if timeout <= 0 {
			timeout = 3 * time.Second
		}
		deadline := time.Now().Add(timeout)
		for {
			info, ok := s.svc.Get(a.ID)
			if !ok {
				result["error"] = "termsvc: session not found"
				result["errorKind"] = "not_found"
				break
			}
			if info.Exited {
				result["exited"] = true
				result["info"] = s.view(info)
				break
			}
			if time.Now().After(deadline) {
				result["exited"] = false
				result["timedOut"] = true
				result["info"] = s.view(info)
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	case "wait_output":
		timeout := time.Duration(a.TimeoutMs) * time.Millisecond
		if timeout <= 0 {
			timeout = 3 * time.Second
		}
		text, matched, err := s.echoMarker(a.ID, a.Marker, timeout)
		if err != nil {
			putTermErr(result, err)
		} else {
			result["matched"] = matched
			result["text"] = text
		}
	case "list":
	case "fill_history":
		filled, err := s.fillHistory(a.Count)
		if err != nil {
			result["filled"] = filled
			putTermErr(result, err)
		} else {
			result["filled"] = filled
		}
	case "service_close":
		_ = s.svc.Close()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		result["closed"] = true
	case "snapshot":
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	result["sessions"] = s.views()
	s.mu.Lock()
	result["indexCalls"] = s.indexCalls
	result["events"] = append([]termEventView(nil), s.events...)
	result["serviceClosed"] = s.closed
	s.mu.Unlock()
	return response{ID: req.ID, OK: true, Result: result}
}
