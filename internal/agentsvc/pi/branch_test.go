//go:build !ios && !android

package pi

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
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type memoryPiEntry struct{ id, role, text string }

// memoryPi keeps session files the way Pi 1.11.0 does: each entry has an ID,
// and fork moves to a new file that ends before the named entry.
type memoryPi struct {
	mu     sync.Mutex
	files  map[string][]memoryPiEntry
	seq    int
	noFork bool // answers fork without moving to a new file
}

func (m *memoryPi) next(prefix string) string {
	m.seq++
	return fmt.Sprintf("%s-%d", prefix, m.seq)
}

func (m *memoryPi) factory(_ context.Context, spec SpawnSpec) (StdioPipes, error) {
	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()
	m.mu.Lock()
	file := ""
	if i := slices.Index(spec.Args, "--session"); i >= 0 {
		file = spec.Args[i+1]
	} else {
		file = "/pi/" + m.next("session") + ".jsonl"
	}
	m.mu.Unlock()
	go func() {
		defer serverIn.Close()
		defer serverOut.Close()
		enc := json.NewEncoder(serverOut)
		sc := bufio.NewScanner(serverIn)
		sc.Buffer(nil, 4*1024*1024)
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			typ, _ := cmd["type"].(string)
			ok := func(data any) {
				_ = enc.Encode(map[string]any{"id": cmd["id"], "type": "response", "command": typ, "success": true, "data": data})
			}
			fail := func(msg string) {
				_ = enc.Encode(map[string]any{"id": cmd["id"], "type": "response", "command": typ, "success": false, "error": msg})
			}
			m.mu.Lock()
			switch typ {
			case "get_available_models":
				ok(map[string]any{"models": []any{}})
			case "get_commands":
				ok(map[string]any{"commands": []any{}})
			case "get_state":
				ok(map[string]any{"sessionFile": file})
			case "get_entries":
				entries := m.files[file]
				if since, _ := cmd["since"].(string); since != "" {
					i := slices.IndexFunc(entries, func(e memoryPiEntry) bool { return e.id == since })
					if i < 0 {
						fail("Entry not found: " + since)
						break
					}
					entries = entries[i+1:]
				}
				out := []any{}
				for _, e := range entries {
					out = append(out, map[string]any{"type": "message", "id": e.id, "message": map[string]any{"role": e.role}})
				}
				ok(map[string]any{"entries": out})
			case "fork":
				at, _ := cmd["entryId"].(string)
				i := slices.IndexFunc(m.files[file], func(e memoryPiEntry) bool { return e.id == at && e.role == "user" })
				if i < 0 {
					fail("Invalid entry ID for forking")
					break
				}
				if !m.noFork {
					kept := slices.Clone(m.files[file][:i])
					file = "/pi/" + m.next("fork") + ".jsonl"
					m.files[file] = kept
				}
				ok(map[string]any{"text": "", "cancelled": false})
			case "prompt":
				text, _ := cmd["message"].(string)
				m.files[file] = append(m.files[file],
					memoryPiEntry{m.next("entry"), "user", text}, memoryPiEntry{m.next("entry"), "assistant", "ok"})
				ok(nil)
				_ = enc.Encode(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "word-delta": "ok"}})
				_ = enc.Encode(map[string]any{"type": "agent_end"})
				_ = enc.Encode(map[string]any{"type": "agent_settled"})
			default:
				fail("Unknown command: " + typ)
			}
			m.mu.Unlock()
		}
	}()
	return StdioPipes{
		Stdin: clientOut, Stdout: clientIn, Stderr: io.NopCloser(strings.NewReader("")),
		Wait: func() error { return nil },
		Kill: func() error {
			_ = clientOut.Close()
			_ = serverOut.Close()
			return nil
		},
	}, nil
}

func (m *memoryPi) knows(file, text string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.files[file], func(e memoryPiEntry) bool { return strings.Contains(e.text, text) })
}

func piBranchChat(t *testing.T, m *memoryPi) (*agentsvc.Service, agentproto.Session) {
	t.Helper()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{
		Service:               svc,
		ResolveExecutablePath: func(context.Context) string { return "/opt/custom/pi" },
		TransportFactory:      m.factory,
	})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	proj, _, err := svc.AddProject("proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EnginePi})
	if err != nil {
		t.Fatal(err)
	}
	return svc, sess
}

func piSay(t *testing.T, svc *agentsvc.Service, sessionID, text string) agentproto.Session {
	t.Helper()
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sessionID, text, agentproto.TurnOptions{Engine: agentproto.EnginePi}); err != nil {
		t.Fatalf("StartTurn(%s): %v", text, err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		cur, _, _ := svc.FindSession(sessionID)
		hyd, err := svc.HydrateSession(context.Background(), sessionID)
		if err == nil && cur.Status == "idle" && len(hyd.Turns) > 0 {
			last := hyd.Turns[len(hyd.Turns)-1]
			if last.Status == "completed" && len(last.Items) > 0 && strings.Contains(last.Items[0].Text, text) {
				return cur
			}
		}
	}
	t.Fatalf("turn %q did not finish", text)
	return agentproto.Session{}
}

func TestPiRollbackBranchesTheSessionFile(t *testing.T) {
	m := &memoryPi{files: map[string][]memoryPiEntry{}}
	svc, sess := piBranchChat(t, m)
	piSay(t, svc, sess.ID, "word-alpha")
	piSay(t, svc, sess.ID, "word-bravo")
	old := piSay(t, svc, sess.ID, "word-charlie").ActiveNativeThreadID()

	res, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	branch := res.Session.ActiveNativeThreadID()
	if branch == "" || branch == old {
		t.Fatalf("active thread = %q, want a branch of %q", branch, old)
	}
	if res.Session.SideChat != nil && res.Session.SideChat.ContextDigest != "" {
		t.Fatal("a branch needs no summary")
	}
	piSay(t, svc, sess.ID, "word-delta")
	if !m.knows(branch, "word-alpha") || !m.knows(branch, "word-bravo") || m.knows(branch, "word-charlie") || !m.knows(branch, "word-delta") {
		t.Fatalf("branch knows %+v", m.files[branch])
	}
	if !m.knows(old, "word-charlie") || m.knows(old, "word-delta") {
		t.Fatalf("the original changed: %+v", m.files[old])
	}

	// A branch can be rolled back again, past where it was made.
	res, err = svc.RollbackSession(context.Background(), sess.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	second := res.Session.ActiveNativeThreadID()
	if second == "" || second == branch || second == old {
		t.Fatalf("second branch = %q", second)
	}
	if !m.knows(second, "word-alpha") || m.knows(second, "word-bravo") || m.knows(second, "word-delta") {
		t.Fatalf("second branch knows %+v", m.files[second])
	}
}

func TestPiRollbackRefusesAForkThatStaysInPlace(t *testing.T) {
	m := &memoryPi{files: map[string][]memoryPiEntry{}, noFork: true}
	svc, sess := piBranchChat(t, m)
	piSay(t, svc, sess.ID, "word-alpha")
	piSay(t, svc, sess.ID, "word-bravo")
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
