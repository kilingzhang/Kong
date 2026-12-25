//go:build !ios && !android

package acp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/acp"
)

// memoryGrok follows Grok Build's source for rewind/points and session/fork.
// It has not been compared with a running Grok.
type memoryGrok struct {
	mu           sync.Mutex
	threads      map[string][]string
	seq          int
	ignoreTarget bool
	noRewind     bool
	wrongMode    bool // a rewind that would have touched files
	commands     []map[string]any
}

func (m *memoryGrok) handle(method string, params map[string]any) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	str := func(k string) string { s, _ := params[k].(string); return s }
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": 1,
			"agentInfo":       map[string]any{"name": "grok", "version": "1.0.0"},
			"agentCapabilities": map[string]any{
				"loadSession": true, "sessionCapabilities": map[string]any{"resume": map[string]any{}},
			},
		}, true
	case "session/new":
		m.seq++
		id := fmt.Sprintf("grok-%d", m.seq)
		m.threads[id] = nil
		return map[string]any{"sessionId": id}, true
	case "session/resume", "session/load":
		_, ok := m.threads[str("sessionId")]
		return map[string]any{"sessionId": str("sessionId")}, ok
	case "session/prompt":
		raw, _ := json.Marshal(params["prompt"])
		m.threads[str("sessionId")] = append(m.threads[str("sessionId")], string(raw))
		return map[string]any{"stopReason": "end_turn"}, true
	case "_x.ai/rewind/points":
		points := []any{}
		for i := range m.threads[str("sessionId")] {
			points = append(points, map[string]any{"prompt_index": i})
		}
		return map[string]any{"result": map[string]any{"rewind_points": points}}, true
	case "_x.ai/rewind/execute":
		n, _ := params["targetPromptIndex"].(float64)
		thread := m.threads[str("sessionId")]
		m.wrongMode = m.wrongMode || str("mode") != "conversation_only"
		if m.noRewind || int(n) >= len(thread) || params["force"] != true {
			return map[string]any{"result": map[string]any{"success": false, "error": "cannot rewind"}}, true
		}
		m.threads[str("sessionId")] = slices.Clone(thread[:int(n)])
		return map[string]any{"result": map[string]any{"success": true}}, true
	case "_x.ai/session/fork":
		kept := m.threads[str("sourceSessionId")]
		if n, ok := params["targetPromptIndex"].(float64); ok && !m.ignoreTarget {
			kept = kept[:int(n)]
		}
		m.seq++
		id := fmt.Sprintf("grok-%d", m.seq)
		m.threads[id] = slices.Clone(kept)
		return map[string]any{"result": map[string]any{"newSessionId": id}}, true
	case "session/close", "session/set_model", "session/set_config_option", "session/set_mcp_servers", "authenticate":
		return map[string]any{}, true
	}
	return nil, false
}

func (m *memoryGrok) factory(_ context.Context, _ acp.SpawnSpec) (acp.StdioPipes, error) {
	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()
	go func() {
		defer serverIn.Close()
		defer serverOut.Close()
		enc := json.NewEncoder(serverOut)
		sc := bufio.NewScanner(serverIn)
		sc.Buffer(nil, 4*1024*1024)
		for sc.Scan() {
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Method == "" || len(msg.ID) == 0 {
				continue
			}
			res, ok := m.handle(msg.Method, msg.Params)
			if !ok {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
				continue
			}
			if msg.Method == "session/prompt" && len(m.commands) > 0 {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": msg.Params["sessionId"],
					"update":    map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": m.commands},
				}})
			}
			if msg.Method == "session/prompt" {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": msg.Params["sessionId"],
					"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "ok"}},
				}})
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": res})
		}
	}()
	return acp.StdioPipes{
		Stdin: clientOut, Stdout: clientIn, Stderr: io.NopCloser(strings.NewReader("")),
		Wait: func() error { return nil },
		Kill: func() error {
			_ = clientOut.Close()
			_ = serverOut.Close()
			return nil
		},
	}, nil
}

func (m *memoryGrok) knows(threadID, text string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Contains(strings.Join(m.threads[threadID], "\n"), text)
}

func grokBranchChat(t *testing.T, m *memoryGrok, prompts ...string) (*agentsvc.Service, agentproto.Session, func(string) agentproto.Session) {
	t.Helper()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	drv := acp.NewDriver(acp.Options{Service: svc, TransportFactory: m.factory})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	proj, _, err := svc.AddProject("proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineGrok})
	if err != nil {
		t.Fatal(err)
	}
	say := func(text string) agentproto.Session {
		t.Helper()
		if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, text, agentproto.TurnOptions{Engine: agentproto.EngineGrok}); err != nil {
			t.Fatalf("StartTurn(%s): %v", text, err)
		}
		return waitForSessionIdle(t, svc, sess.ID)
	}
	for _, p := range prompts {
		sess = say(p)
	}
	return svc, sess, say
}

func TestGrokRollbackUsesItsOwnRewind(t *testing.T) {
	m := &memoryGrok{threads: map[string][]string{}}
	svc, sess, say := grokBranchChat(t, m, "word-alpha", "word-bravo", "word-charlie")
	id := sess.ActiveNativeThreadID()
	for _, next := range []string{"word-delta", "word-echo"} { // positions stay right after a rewind
		res, err := svc.RollbackSession(context.Background(), sess.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if res.Session.ActiveNativeThreadID() != id || res.Session.Rollback != nil || len(m.threads) != 1 || m.wrongMode {
			t.Fatalf("thread %q (was %q), mark %+v, wrong mode %v", res.Session.ActiveNativeThreadID(), id, res.Session.Rollback, m.wrongMode)
		}
		say(next)
	}
	if !m.knows(id, "word-bravo") || m.knows(id, "word-charlie") || m.knows(id, "word-delta") || !m.knows(id, "word-echo") {
		t.Fatalf("knows %+v", m.threads[id])
	}
}

func TestGrokRollbackBranchesWithoutRewind(t *testing.T) {
	m := &memoryGrok{threads: map[string][]string{}, noRewind: true}
	svc, sess, say := grokBranchChat(t, m, "word-alpha", "word-bravo", "word-charlie")
	old := sess.ActiveNativeThreadID()

	res, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	branch := res.Session.ActiveNativeThreadID()
	if branch == "" || branch == old {
		t.Fatalf("active thread = %q, want a branch of %q", branch, old)
	}
	say("word-delta")
	if !m.knows(branch, "word-alpha") || !m.knows(branch, "word-bravo") || m.knows(branch, "word-charlie") || !m.knows(branch, "word-delta") {
		t.Fatalf("branch knows %+v", m.threads[branch])
	}
	if !m.knows(old, "word-charlie") || m.knows(old, "word-delta") {
		t.Fatalf("the original changed: %+v", m.threads[old])
	}
}

func TestGrokRollbackRefusesABranchThatKeepsEverything(t *testing.T) {
	m := &memoryGrok{threads: map[string][]string{}, noRewind: true, ignoreTarget: true}
	svc, sess, _ := grokBranchChat(t, m, "word-alpha", "word-bravo")
	res, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if id := res.Session.ActiveNativeThreadID(); id != "" {
		t.Fatalf("kept thread %q, which still knows the removed message", id)
	}
	if res.Session.SideChat == nil || !strings.Contains(res.Session.SideChat.ContextDigest, "word-alpha") || strings.Contains(res.Session.SideChat.ContextDigest, "word-bravo") {
		t.Fatalf("summary = %+v", res.Session.SideChat)
	}
}
