package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// A Bot's tool gets the files its work on another computer names, and the
// work gets what the Bot's browser downloaded.
func TestFilesTravelWithABotsTool(t *testing.T) {
	env := newBotEnv(t, nil)
	_, proj, _ := env.svc.store.FindSession(env.work.ID)
	report := filepath.Join(env.svc.resolveSessionCwd(env.work, proj), "report.txt")
	if err := os.WriteFile(report, []byte("a report in two parts"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The work's computer names in full the files it has.
	args, files := env.svc.namedFiles(env.work, proj, "home", agentproto.CtrlMCPToolBrowser, json.RawMessage(`{"action":"upload","ref":"e1","files":["report.txt","not here.txt"]}`))
	if len(files) != 1 || files[0] != report || !strings.Contains(string(args), "not here.txt") {
		t.Fatalf("files = %v in %s", files, args)
	}
	call, named := env.svc.namedFiles(env.work, proj, "home", "app_call", json.RawMessage(`{"tool":"send","arguments":{"id":12345678901234567890,"attachments":[{"content":{"$file":"report.txt"}}]}}`))
	if len(named) != 1 || !strings.Contains(string(call), "12345678901234567890") {
		t.Fatalf("files = %v in %s", named, call)
	}

	// The Bot's computer copies them, part by part, always to the same place.
	env.svc.SetSessionDirectory(SessionDirectory{Self: "here", ReadFile: func(_ context.Context, device, path string, offset int64) ([]byte, int64, error) {
		raw, err := os.ReadFile(path)
		if err != nil || device != "laptop" {
			return nil, 0, errors.New("no such file")
		}
		return raw[offset:min(int64(len(raw)), offset+8)], int64(len(raw)), nil
	}})
	fetch := func(in agentproto.SessionToolInput) string {
		t.Helper()
		in.Caller.Device = "laptop"
		out, err := env.svc.FetchToolFiles(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	first := fetch(agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolBrowser, Args: args, Files: files})
	var step struct{ Files []string }
	if err := json.Unmarshal([]byte(first), &step); err != nil || len(step.Files) != 2 || step.Files[1] != "not here.txt" || filepath.Base(step.Files[0]) != "report.txt" {
		t.Fatalf("%s: %v", first, err)
	}
	if raw, err := os.ReadFile(step.Files[0]); err != nil || string(raw) != "a report in two parts" || step.Files[0] == report {
		t.Fatalf("copy %s = %q, %v", step.Files[0], raw, err)
	}
	if again := fetch(agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolBrowser, Args: args, Files: files}); again != first {
		t.Fatalf("a second copy went elsewhere: %s", again)
	}
	if out := fetch(agentproto.SessionToolInput{Tool: "app_call", Args: call, Files: named}); !strings.Contains(out, filepath.Base(filepath.Dir(step.Files[0]))) {
		t.Fatalf("app call = %s", out)
	}

	// What the browser downloaded comes back the same way.
	answer, _ := json.Marshal(map[string]any{"text": "Downloaded " + report + "\nThe page", "files": []string{report}})
	out := string(env.svc.fetchDownloads(t.Context(), "laptop", answer))
	if strings.Contains(out, report) || !strings.Contains(out, step.Files[0]) || strings.Contains(out, `"files"`) {
		t.Fatalf("answer = %s", out)
	}
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}
	if out := string(env.svc.fetchDownloads(t.Context(), "laptop", answer)); !strings.Contains(out, "could not be copied") {
		t.Fatalf("answer = %s", out)
	}
}
