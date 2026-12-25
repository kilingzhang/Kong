//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func TestFSOpsRPCs(t *testing.T) {
	_, _, stateDir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(stateDir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: stateDir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "fs-ops-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	wsDir := t.TempDir()

	// 1. fs.write CreateOnly + conflict + atomic overwrite + base64
	mainPath := filepath.Join(wsDir, "src", "main.go")
	var wOut kongrpc.FSWriteOutput
	if err := cli.Call(ctx, "fs.write", kongrpc.FSWriteInput{
		Path:       mainPath,
		Content:    "package main\n",
		CreateOnly: true,
	}, &wOut); err != nil {
		t.Fatalf("fs.write create: %v", err)
	}
	if wOut.Path != mainPath || wOut.Size != int64(len("package main\n")) {
		t.Fatalf("unexpected fs.write output: %+v", wOut)
	}

	if err := cli.Call(ctx, "fs.write", kongrpc.FSWriteInput{
		Path:       mainPath,
		Content:    "duplicate\n",
		CreateOnly: true,
	}, &wOut); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected conflict error on duplicate CreateOnly, got: %v", err)
	}

	if err := cli.Call(ctx, "fs.write", kongrpc.FSWriteInput{
		Path:    mainPath,
		Content: "package main\nfunc main() {}\n",
	}, &wOut); err != nil {
		t.Fatalf("fs.write overwrite: %v", err)
	}
	// Whoever wrote it knows the version, and is not sent it again.
	if sent, err := cli.ReadNodeFile(ctx, kongrpc.FileAsk{Path: mainPath, Known: wOut.Tag}, io.Discard); err != nil || wOut.Tag == "" || !sent.Unchanged {
		t.Fatalf("version %q of the file just written: %+v, %v", wOut.Tag, sent, err)
	}
	gotBytes, err := os.ReadFile(mainPath)
	if err != nil || string(gotBytes) != "package main\nfunc main() {}\n" {
		t.Fatalf("overwritten content = %q err=%v", string(gotBytes), err)
	}

	binPath := filepath.Join(wsDir, "bin.dat")
	if err := cli.Call(ctx, "fs.write", kongrpc.FSWriteInput{
		Path:     binPath,
		Content:  base64.StdEncoding.EncodeToString([]byte{1, 2, 3, 4}),
		Encoding: "base64",
	}, &wOut); err != nil {
		t.Fatalf("fs.write base64: %v", err)
	}

	// 2. fs.search ranking, hidden filtering, and skipping heavy dirs
	mustWrite := func(rel, body string) {
		p := filepath.Join(wsDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("src/main_test.go", "package main\n")
	mustWrite("docs/maint.md", "# Maint\n")
	mustWrite(".hidden_main.txt", "secret\n")
	mustWrite("node_modules/pkg/main.js", "module.exports = {}\n")

	var searchOut kongrpc.FSSearchOutput
	if err := cli.Call(ctx, "fs.search", kongrpc.FSSearchInput{
		Path:          wsDir,
		Query:         "main",
		IncludeHidden: false,
	}, &searchOut); err != nil {
		t.Fatalf("fs.search: %v", err)
	}
	if len(searchOut.Entries) < 3 {
		t.Fatalf("expected >= 3 search matches, got %+v", searchOut.Entries)
	}
	if searchOut.Entries[0].Name != "main.go" {
		t.Fatalf("expected prefix match main.go ranked first, got %+v", searchOut.Entries)
	}
	for _, e := range searchOut.Entries {
		if strings.Contains(e.RelPath, "node_modules") || strings.HasPrefix(e.Name, ".") {
			t.Fatalf("unexpected skipped/hidden entry in search: %+v", e)
		}
	}

	if err := cli.Call(ctx, "fs.search", kongrpc.FSSearchInput{
		Path:          wsDir,
		Query:         "hidden_main",
		IncludeHidden: true,
	}, &searchOut); err != nil {
		t.Fatalf("fs.search include_hidden: %v", err)
	}
	if len(searchOut.Entries) == 0 || searchOut.Entries[0].Name != ".hidden_main.txt" {
		t.Fatalf("expected .hidden_main.txt when IncludeHidden=true, got %+v", searchOut.Entries)
	}

	// 3. fs.rename and conflict check
	renamedPath := filepath.Join(wsDir, "src", "app.go")
	var renOut kongrpc.FSRenameOutput
	if err := cli.Call(ctx, "fs.rename", kongrpc.FSRenameInput{
		OldPath: mainPath,
		NewPath: renamedPath,
	}, &renOut); err != nil {
		t.Fatalf("fs.rename: %v", err)
	}
	if _, err := os.Stat(mainPath); !os.IsNotExist(err) {
		t.Fatalf("old path still exists after rename")
	}
	if err := cli.Call(ctx, "fs.rename", kongrpc.FSRenameInput{
		OldPath: renamedPath,
		NewPath: filepath.Join(wsDir, "src", "main_test.go"),
	}, &renOut); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected conflict on rename to existing file, got %v", err)
	}

	// 4. fs.delete file, directory recursive, and root/home guard
	var delOut kongrpc.FSDeleteOutput
	if err := cli.Call(ctx, "fs.delete", kongrpc.FSDeleteInput{Path: binPath}, &delOut); err != nil {
		t.Fatalf("fs.delete file: %v", err)
	}
	if !delOut.Deleted {
		t.Fatalf("expected Deleted=true")
	}
	if err := cli.Call(ctx, "fs.delete", kongrpc.FSDeleteInput{
		Path:      filepath.Join(wsDir, "src"),
		Recursive: true,
	}, &delOut); err != nil {
		t.Fatalf("fs.delete dir recursive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "src")); !os.IsNotExist(err) {
		t.Fatalf("directory still exists after recursive delete")
	}
	if err := cli.Call(ctx, "fs.delete", kongrpc.FSDeleteInput{Path: "/", Recursive: true}, &delOut); err == nil {
		t.Fatal("expected deleting / to be refused")
	}
	if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
		if err := cli.Call(ctx, "fs.delete", kongrpc.FSDeleteInput{Path: home, Recursive: true}, &delOut); err == nil {
			t.Fatal("expected deleting ~ to be refused")
		}
	}
}
