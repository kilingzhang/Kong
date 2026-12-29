//go:build !ios && !android

package resourcediag

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestSelectServersKeepsToOneChat(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	table := []ProcEntry{
		{PID: 10, PPID: 1, Started: 1}, // the agent of chat a
		{PID: 11, PPID: 10, Started: 2},
		{PID: 12, PPID: 11, Started: 3}, // a worker that shares the socket
		{PID: 20, PPID: 1, Started: 1},  // detached from the agent of chat b
		{PID: 30, PPID: 1, Started: 1},  // a person's
		{PID: 40, PPID: 1, Started: 1},  // a person's, somewhere else
		{PID: 50, PPID: 1, PGID: 51, Started: 1},
		{PID: 51, PPID: 1, PGID: 51, Started: 1},
		{PID: 60, PPID: 61, Started: 1}, // 61 is a younger process with a used number
		{PID: 61, PPID: 1, Started: 9},
		{PID: 70, PPID: 1, Started: 1}, // known from the sampler alone
		{PID: 80, PPID: 1, Started: 1}, // a managed service
	}
	folders := map[int]string{
		11: elsewhere, 12: elsewhere, 20: root, 30: filepath.Join(root, "web"), 40: elsewhere,
		50: root, 60: root, 70: root, 80: root,
	}
	claims := map[int]processClaim{
		10: {session: "a"}, 20: {session: "b"}, 51: {session: "b"}, 61: {session: "b"},
		80: {session: "a", service: "svc"},
	}
	var listeners []ListeningPort
	for _, pid := range []int{11, 20, 30, 40, 50, 60, 70, 80} {
		listeners = append(listeners, ListeningPort{PID: pid, Port: 3000 + pid, Localhost: true})
	}
	listeners = append(listeners,
		ListeningPort{PID: 12, Port: 3011, Localhost: true},
		ListeningPort{PID: 30, Port: 4000}, // only on another network
	)
	owners := &processOwners{byPID: map[int]ProcEntry{}, known: map[int]string{70: "b"}, env: func(pid int) processClaim { return claims[pid] }}
	for _, entry := range table {
		owners.byPID[entry.PID] = entry
	}
	pids := func(scope ServerScope) []int {
		var out []int
		for _, server := range selectServers(listeners, scope, owners, func(pid int) string { return folders[pid] }) {
			out = append(out, server.PID)
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		scope ServerScope
		want  []int
	}{
		{"chat a", ServerScope{Root: root, SessionID: "a"}, []int{11, 30, 60, 80}},
		{"chat b", ServerScope{Root: root, SessionID: "b"}, []int{20, 30, 50, 60, 70}},
		{"a chat that started nothing", ServerScope{Root: root, SessionID: "c"}, []int{30, 60}},
		{"the folder", ServerScope{Root: root}, []int{20, 30, 50, 60, 70, 80}},
		{"a chat in the home folder", ServerScope{Root: home, SessionID: "a"}, []int{11, 80}},
	} {
		if got := pids(tc.scope); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestParseLsofListeners(t *testing.T) {
	out := "p10\ncnode\nf20\nn*:3000\nf21\nn[::1]:3000\nf22\nn100.64.0.3:3001\np11\nckong\nf3\nn127.0.0.1:4000\np12\ncpy\nf3\nn127.0.0.1:80\n"
	want := []ListeningPort{{PID: 10, Port: 3000, Command: "node", Localhost: true}, {PID: 10, Port: 3001, Command: "node"}}
	if got := parseLsofListeners(out, 1, false); !slices.Equal(got, want) {
		t.Fatalf("listeners = %+v, want %+v", got, want)
	}
	if got := parseLsofListeners(out, 1, true); len(got) != 4 {
		t.Fatalf("the safety probe left listeners out: %+v", got)
	}
}

// A real server that outlived the shell that started it still belongs to its chat.
func TestDiscoverWorkspaceServersFindsTheChatOfADetachedServer(t *testing.T) {
	if os.Getenv(probeListenerHelperEnv) == "1" {
		runProbeListenerHelper()
		return
	}
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDiscoverWorkspaceServersFindsTheChatOfADetachedServer$")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), probeListenerHelperEnv+"=1", "KONG_SESSION_ID=chat-a")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	port := waitForListenerPort(t, stdout)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	find := func(root, session string) *WorkspaceServer {
		for _, server := range DiscoverWorkspaceServers(ctx, ServerScope{Root: root, SessionID: session}) {
			if server.Port == port {
				return &server
			}
		}
		return nil
	}
	for _, folder := range []string{root, t.TempDir()} {
		if got := find(folder, "chat-a"); got == nil || got.PID != cmd.Process.Pid || got.SessionID != "chat-a" || got.Command == "" {
			t.Errorf("its own chat sees %+v on %s", got, runtime.GOOS)
		}
	}
	if got := find(root, "chat-b"); got != nil {
		t.Errorf("another chat in the same folder sees %+v", got)
	}
	if got := find(root, ""); got == nil {
		t.Error("the folder does not have it")
	}
	if got := find(t.TempDir(), ""); got != nil {
		t.Errorf("another folder has %+v", got)
	}
}
