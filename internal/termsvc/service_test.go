//go:build !ios && !android

package termsvc

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestServiceCreateListGetCloseAndValidation(t *testing.T) {
	var (
		mu      sync.Mutex
		indexes [][]kongproto.SessionInfo
	)
	svc := NewService(func(list []kongproto.SessionInfo) {
		mu.Lock()
		indexes = append(indexes, list)
		mu.Unlock()
	}, nil)
	defer svc.Close()

	dir := t.TempDir()
	if _, err := svc.Create(kongproto.CreateParams{Cwd: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("expected error for missing cwd")
	}

	info1, err := svc.Create(kongproto.CreateParams{
		ID:        "t1",
		ProjectID: "proj-1",
		Cwd:       dir,
		Command:   []string{"/bin/sh", "-c", "sleep 5"},
		Cols:      90,
		Rows:      28,
		Cursor:    "bar",
		NoBlink:   true,
	})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if info1.ID != "t1" || info1.ProjectID != "proj-1" || info1.Cwd != dir || info1.InitialCwd != dir {
		t.Fatalf("unexpected SessionInfo: %+v", info1)
	}
	if info1.Cols != 90 || info1.Rows != 28 || info1.Exited {
		t.Fatalf("unexpected geometry/exit state: %+v", info1)
	}

	if _, err := svc.Create(kongproto.CreateParams{ID: "t1", Cwd: dir, Command: []string{"/bin/sh", "-c", "true"}}); !errors.Is(err, ErrSessionExists) {
		t.Fatalf("expected ErrSessionExists, got %v", err)
	}

	info2, err := svc.Create(kongproto.CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh", "-c", "trap '' HUP; sleep 30"},
	})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}

	list := svc.List()
	if len(list) != 2 || list[0].ID != "t1" || list[1].ID != info2.ID {
		t.Fatalf("unexpected list: %+v", list)
	}
	got, ok := svc.Get("t1")
	if !ok || got.ID != "t1" {
		t.Fatalf("Get(t1) failed: ok=%v got=%+v", ok, got)
	}
	if _, ok := svc.Get("nonexistent"); ok {
		t.Fatal("expected Get(nonexistent) == false")
	}

	// Closing a SIGHUP-trapping process must complete quickly via kill fallback without hanging.
	start := time.Now()
	if !svc.CloseSession(info2.ID) {
		t.Fatalf("expected CloseSession(%s) true", info2.ID)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("CloseSession took too long: %s", time.Since(start))
	}
	if svc.CloseSession(info2.ID) {
		t.Fatal("expected second CloseSession false")
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := svc.Create(kongproto.CreateParams{Cwd: dir, Command: []string{"/bin/sh", "-c", "true"}}); !errors.Is(err, ErrServiceClosed) {
		t.Fatalf("expected ErrServiceClosed after Close, got %v", err)
	}

	mu.Lock()
	idxCount := len(indexes)
	mu.Unlock()
	if idxCount < 3 {
		t.Fatalf("expected onIndex on create/create/close, got %d calls", idxCount)
	}
}

func TestAgentSessionMetadataBindAndScopedCleanup(t *testing.T) {
	svc := NewService(nil, nil)
	defer svc.Close()

	dir := t.TempDir()
	t1, err := svc.Create(kongproto.CreateParams{
		ProjectID:      "proj-1",
		AgentSessionID: "sess-a",
		Cwd:            dir,
		Command:        []string{"/bin/sh", "-c", "sleep 10"},
	})
	if err != nil {
		t.Fatalf("Create t1: %v", err)
	}
	if t1.AgentSessionID != "sess-a" {
		t.Fatalf("expected AgentSessionID=sess-a, got %q", t1.AgentSessionID)
	}
	if got, ok := svc.Get(t1.ID); !ok || got.AgentSessionID != "sess-a" {
		t.Fatalf("Get t1 mismatch: ok=%v info=%+v", ok, got)
	}
	if list := svc.List(); len(list) != 1 || list[0].AgentSessionID != "sess-a" {
		t.Fatalf("List mismatch: %+v", list)
	}

	t2, err := svc.Create(kongproto.CreateParams{
		ProjectID: "proj-1",
		Cwd:       dir,
		Command:   []string{"/bin/sh", "-c", "sleep 10"},
	})
	if err != nil {
		t.Fatalf("Create t2: %v", err)
	}
	if t2.AgentSessionID != "" {
		t.Fatalf("expected unbound AgentSessionID on t2, got %q", t2.AgentSessionID)
	}
	bound, err := svc.BindAgentSession(kongproto.BindSessionParams{TerminalID: t2.ID, AgentSessionID: "sess-b"})
	if err != nil || bound.AgentSessionID != "sess-b" {
		t.Fatalf("BindAgentSession t2: bound=%+v err=%v", bound, err)
	}
	if _, err := svc.BindAgentSession(kongproto.BindSessionParams{TerminalID: "missing-id", AgentSessionID: "sess-b"}); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for missing BindAgentSession, got %v", err)
	}

	t3, err := svc.Create(kongproto.CreateParams{
		ProjectID:      "proj-2",
		AgentSessionID: "sess-c",
		Cwd:            dir,
		Command:        []string{"/bin/sh", "-c", "sleep 10"},
	})
	if err != nil {
		t.Fatalf("Create t3: %v", err)
	}

	if closed := svc.CloseByAgentSession("sess-a"); closed != 1 {
		t.Fatalf("expected CloseByAgentSession(sess-a)=1, got %d", closed)
	}
	if _, ok := svc.Get(t1.ID); ok {
		t.Fatalf("expected t1 closed after CloseByAgentSession")
	}
	if _, ok := svc.Get(t2.ID); !ok {
		t.Fatalf("expected t2 still alive")
	}

	if closed := svc.CloseByProject("proj-1"); closed != 1 {
		t.Fatalf("expected CloseByProject(proj-1)=1, got %d", closed)
	}
	if _, ok := svc.Get(t2.ID); ok {
		t.Fatalf("expected t2 closed after CloseByProject")
	}
	if _, ok := svc.Get(t3.ID); !ok {
		t.Fatalf("expected t3 (proj-2) still alive")
	}
}
