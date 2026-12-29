//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const portHelperEnv = "KONG_TEST_WORKSPACE_PORT_HELPER"

// runPortHelper is a dev server of a chat; "stubborn" ignores a polite end.
func runPortHelper(mode string) {
	if mode == "stubborn" {
		signal.Ignore(syscall.SIGTERM)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(2)
	}
	fmt.Println(ln.Addr().(*net.TCPAddr).Port)
	time.Sleep(time.Minute)
}

func TestWorkspacePortsBelongToOneChat(t *testing.T) {
	if mode := os.Getenv(portHelperEnv); mode != "" {
		runPortHelper(mode)
		return
	}
	root := t.TempDir()
	start := func(session, mode string) (pid, port int) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestWorkspacePortsBelongToOneChat$")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), portHelperEnv+"="+mode, "KONG_SESSION_ID="+session)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		if _, err := fmt.Fscan(out, &port); err != nil {
			t.Fatal(err)
		}
		return cmd.Process.Pid, port
	}
	aPID, aPort := start("chat-a", "polite")
	bPID, bPort := start("chat-b", "stubborn")

	srv := &Server{goMethods: make(map[string]goMethodEntry)}
	srv.registerWorkspacePortMethods()
	me := kongproto.Principal{Admission: kongproto.AdmissionDevice}
	call := func(method string, in any) (any, *kongproto.APIError) {
		payload, _ := json.Marshal(in)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.goMethods[method].handler(ctx, me, payload)
	}
	has := func(session string, port int) bool {
		t.Helper()
		out, apiErr := call("workspace.ports.list", kongrpc.WorkspacePortsListInput{RootPath: root, SessionID: session})
		if apiErr != nil {
			t.Fatal(apiErr)
		}
		for _, entry := range out.(kongrpc.WorkspacePortsListOutput).Ports {
			if entry.Port == port {
				return true
			}
		}
		return false
	}
	if !has("chat-a", aPort) || has("chat-a", bPort) || !has("chat-b", bPort) || has("chat-b", aPort) {
		t.Fatal("a chat does not list exactly its own server")
	}
	if !has("", aPort) || !has("", bPort) {
		t.Fatal("the folder does not list both servers")
	}

	if _, apiErr := call("workspace.ports.stop", kongrpc.WorkspacePortStopInput{RootPath: root, SessionID: "chat-a", PID: bPID}); apiErr == nil || apiErr.Status != 404 {
		t.Fatalf("chat a stopped the server of chat b: %v", apiErr)
	}
	for session, pid := range map[string]int{"chat-a": aPID, "chat-b": bPID} {
		if _, apiErr := call("workspace.ports.stop", kongrpc.WorkspacePortStopInput{RootPath: root, SessionID: session, PID: pid}); apiErr != nil {
			t.Fatalf("stop the server of %s: %v", session, apiErr)
		}
	}
	// The answer comes once the server is gone, so nothing is left to wait for.
	if has("chat-a", aPort) || has("chat-b", bPort) {
		t.Fatal("a stopped server is still listed")
	}
}
