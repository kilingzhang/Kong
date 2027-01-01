//go:build unix && !ios && !android

package kongd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// TestOthersLearnWhenOpenFilesRunLow: a computer that nearly used up its open
// files says so to the others while it still can, and says when it is over.
func TestOthersLearnWhenOpenFilesRunLow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	cliA, cliB := dialLocalControl(t, ctx, dirA), dialLocalControl(t, ctx, dirB)
	linkTestServers(t, ctx, srvA, srvB, cliA, cliB, cardA, cardB)

	nodes := func() []kongrpc.MeshNodeSummary {
		var out kongrpc.MeshNodesListOutput
		if err := cliA.Call(ctx, "mesh.nodes.list", nil, &out); err != nil {
			t.Fatal(err)
		}
		return out.Nodes
	}
	known := func() bool {
		for _, node := range nodes() {
			if node.NodeCard != nil && node.NodeCard.HostID == cardB.HostID {
				return node.NodeCard.Capabilities.OpenFilesLow
			}
		}
		return false
	}
	eventually(t, "A to know B's card", func() bool {
		for _, node := range nodes() {
			if node.NodeCard != nil && node.NodeCard.HostID == cardB.HostID {
				return true
			}
		}
		return false
	})
	if known() {
		t.Fatal("a computer with files to spare counts as low")
	}
	used := new(atomic.Uint64)
	srvB.meshSync.openFiles.inUse = func() (uint64, uint64) { return used.Load(), 1000 }
	used.Store(800)
	srvB.checkOpenFiles()
	eventually(t, "A to learn that B's open files run low", known)
	used.Store(100)
	srvB.checkOpenFiles()
	eventually(t, "A to learn that B has files to spare again", func() bool { return !known() })
}

// The warning does not come and go while the number moves around the mark.
func TestOpenFilesWarningIsSteady(t *testing.T) {
	srv := managementServer(t)
	used := uint64(0)
	limit := uint64(1000)
	srv.meshSync.openFiles.inUse = func() (uint64, uint64) { return used, limit }
	for _, step := range []struct {
		used uint64
		low  bool
	}{{799, false}, {800, true}, {790, true}, {700, true}, {699, false}, {790, false}, {1000, true}} {
		used = step.used
		srv.checkOpenFiles()
		if got := srv.nodeCapabilities().OpenFilesLow; got != step.low {
			t.Fatalf("%d of 1000 open: low = %v", step.used, got)
		}
	}
	// A system that cannot tell changes nothing.
	used, limit = 0, 0
	srv.checkOpenFiles()
	if !srv.nodeCapabilities().OpenFilesLow {
		t.Fatal("an unknown count took the warning away")
	}
}

// TestAFullComputerStillRunsCommandsFromOthers fills up a server process of its
// own: with no file left to open, another device can still look into it.
func TestAFullComputerStillRunsCommandsFromOthers(t *testing.T) {
	if os.Getenv("KONG_OPEN_FILES_FULL") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestAFullComputerStillRunsCommandsFromOthers$", "-test.v")
		cmd.Env = append(os.Environ(), "KONG_OPEN_FILES_FULL=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "RAN 5") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	srv := managementServer(t)
	lim := syscall.Rlimit{}
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	lim.Cur = 512
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	srv.checkOpenFiles()
	if srv.nodeCapabilities().OpenFilesLow {
		t.Fatal("low before it is full")
	}
	var fds []int
	for {
		fd, err := syscall.Open(os.DevNull, syscall.O_RDONLY, 0)
		if err != nil {
			break
		}
		fds = append(fds, fd)
	}
	defer func() {
		for _, fd := range fds {
			_ = syscall.Close(fd)
		}
	}()
	srv.checkOpenFiles()
	if !srv.nodeCapabilities().OpenFilesLow {
		t.Fatal("a full server does not say so")
	}
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"/bin/echo", "still here"}
	})
	ran := 0
	for range 5 {
		out, apiErr := srv.runRemoteExecHere(context.Background(), remoteExecCaller{}, resolved, nil)
		if apiErr != nil || !strings.Contains(out.Stdout, "still here") {
			t.Fatalf("run %d: %+v %v", ran, out, apiErr)
		}
		ran++
	}
	fmt.Println("RAN", ran)
}
