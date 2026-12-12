//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/mcpapp"
)

func TestParseCodexServerVersionAndProfile(t *testing.T) {
	cases := []struct {
		name              string
		userAgent         string
		cliOut            string
		wantRaw           string
		wantKnown         bool
		wantMode          string
		wantPromptSuggest bool
	}{
		{
			name:              "userAgent 0.169.0 ignores OS and client versions",
			userAgent:         "kong/0.169.0 (Mac OS 27.0.0; arm64) dumb (kong; 0.2.2)",
			cliOut:            "",
			wantRaw:           "0.169.0",
			wantKnown:         true,
			wantMode:          agentsvc.ProtocolModeV2,
			wantPromptSuggest: true,
		},
		{
			name:              "cli output fallback",
			userAgent:         "",
			cliOut:            "codex-cli 0.169.0\n",
			wantRaw:           "0.169.0",
			wantKnown:         true,
			wantMode:          agentsvc.ProtocolModeV2,
			wantPromptSuggest: true,
		},
		{
			name:              "minimum prompt suggestion boundary 0.165.0",
			userAgent:         "codex_cli_rs/0.165.0 (Darwin; arm64)",
			wantRaw:           "0.165.0",
			wantKnown:         true,
			wantMode:          agentsvc.ProtocolModeV2,
			wantPromptSuggest: true,
		},
		{
			name:              "pre-suggestion v2 0.164.9",
			userAgent:         "codex_cli_rs/0.164.9 (Darwin; arm64)",
			wantRaw:           "0.164.9",
			wantKnown:         true,
			wantMode:          agentsvc.ProtocolModeV2,
			wantPromptSuggest: false,
		},
		{
			name:              "legacy boundary 0.114.2",
			userAgent:         "codex_cli_rs/0.114.2 (Linux 6.8; x86_64)",
			wantRaw:           "0.114.2",
			wantKnown:         true,
			wantMode:          agentsvc.ProtocolModeLegacy,
			wantPromptSuggest: false,
		},
		{
			name:              "prerelease tag stripped cleanly",
			userAgent:         "codex/v1.2.0-rc.1 (Darwin)",
			wantRaw:           "1.2.0",
			wantKnown:         true,
			wantMode:          agentsvc.ProtocolModeV2,
			wantPromptSuggest: true,
		},
		{
			name:              "unknown defaults to latest v2",
			userAgent:         "custom-wrapper (unknown)",
			wantRaw:           "",
			wantKnown:         false,
			wantMode:          agentsvc.ProtocolModeV2,
			wantPromptSuggest: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sv := agentproto.ParseCodexServerVersion(tc.userAgent, tc.cliOut)
			if sv.Known != tc.wantKnown || sv.Raw != tc.wantRaw {
				t.Fatalf("ParseCodexServerVersion(%q, %q) = %+v, want raw=%q known=%v", tc.userAgent, tc.cliOut, sv, tc.wantRaw, tc.wantKnown)
			}
			prof := agentsvc.BuildProtocolProfile(sv)
			if prof.Mode != tc.wantMode {
				t.Fatalf("BuildProtocolProfile mode=%q, want %q", prof.Mode, tc.wantMode)
			}
			if prof.SupportsPromptSuggestion != tc.wantPromptSuggest {
				t.Fatalf("BuildProtocolProfile SupportsPromptSuggestion=%v, want %v", prof.SupportsPromptSuggestion, tc.wantPromptSuggest)
			}
			wantPreserves := sv.Known && sv.AtLeast(0, 171, 0)
			if prof.PreservesDevInstrAcrossCompaction != wantPreserves {
				t.Fatalf("BuildProtocolProfile PreservesDevInstrAcrossCompaction=%v, want %v", prof.PreservesDevInstrAcrossCompaction, wantPreserves)
			}
			initParams := BuildInitializeParams("0.2.2", sv)
			if tc.wantMode == agentsvc.ProtocolModeV2 {
				if initParams.Capabilities == nil || !initParams.Capabilities.ExperimentalAPI {
					t.Fatalf("expected v2 capabilities set, got %+v", initParams.Capabilities)
				}
				if initParams.Capabilities.RequestAttestation {
					t.Fatalf("Kong has no client attestation provider and must not opt into attestation/generate, got %+v", initParams.Capabilities)
				}
				if len(initParams.Capabilities.Extensions) != 1 {
					t.Fatalf("expected only the MCP Apps UI extension declared, got %v", initParams.Capabilities.Extensions)
				}
				if got := string(initParams.Capabilities.Extensions[mcpapp.ExtensionID]); got != `{"mimeTypes":["text/html;profile=mcp-app"]}` {
					t.Fatalf("unexpected MCP Apps extension settings: %s", got)
				}
				if !slices.Equal(initParams.Capabilities.OptOutNotificationMethods, []string{protocol.NotifyTurnDiffUpdated}) {
					t.Fatalf("expected only turn/diff/updated opted out like T3 Code, got %v", initParams.Capabilities.OptOutNotificationMethods)
				}
			} else if initParams.Capabilities != nil {
				t.Fatalf("expected legacy initialize capabilities omitted, got %+v", initParams.Capabilities)
			}
		})
	}
}

func TestV2ProtocolGateMockEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "claude-config"))
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}

	var (
		mu             sync.Mutex
		readInclude    []bool
		resumeExcludes []bool
		itemsListCalls int
		events         []agentproto.SessionEvent
	)
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/read":
			var p struct {
				ThreadID     string `json:"threadId"`
				IncludeTurns *bool  `json:"includeTurns"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			readInclude = append(readInclude, p.IncludeTurns != nil && *p.IncludeTurns)
			mu.Unlock()
			th := m2ThreadWire(p.ThreadID, repoDir, []any{})
			th["historyMode"] = "paginated"
			b, _ := json.Marshal(map[string]any{"thread": th})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/resume":
			var p struct {
				ThreadID     string `json:"threadId"`
				ExcludeTurns *bool  `json:"excludeTurns"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			resumeExcludes = append(resumeExcludes, p.ExcludeTurns != nil && *p.ExcludeTurns)
			mu.Unlock()
			th := m2ThreadWire(p.ThreadID, repoDir, []any{})
			th["historyMode"] = "paginated"
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            th,
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":        "turn-v2-1",
						"status":    "completed",
						"itemsView": "full",
						"items": []any{
							map[string]any{
								"type":    "userMessage",
								"id":      "u-v2-1",
								"content": []any{map[string]any{"type": "text", "text": "v2 check"}},
							},
						},
					},
					map[string]any{
						"id":        "turn-v2-empty",
						"status":    "completed",
						"itemsView": "full",
						"items":     []any{},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/items/list":
			mu.Lock()
			itemsListCalls++
			mu.Unlock()
			return protocol.Response{
				ID:    req.ID,
				Error: &protocol.Error{Code: -32601, Message: "thread/items/list not needed"},
			}, true, nil

		case "skills/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"cwd":    repoDir,
						"errors": []any{},
						"skills": []any{
							map[string]any{
								"name":             "ui-check",
								"description":      "Full description",
								"shortDescription": "Legacy SKILL.md summary",
								"path":             filepath.Join(repoDir, "SKILL.md"),
								"scope":            "repo",
								"enabled":          true,
								"interface": map[string]any{
									"shortDescription": "Modern SKILL.json summary",
									"brandColor":       "#0F766E",
								},
							},
						},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	ctx := context.Background()
	st := svc.Status(ctx)
	if !st.Running || st.ProtocolMode != agentsvc.ProtocolModeV2 {
		t.Fatalf("expected v2 DaemonStatus, got %+v", st)
	}

	proj, _, err := svc.AddProject("V2", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "V2", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(s *agentproto.Session) bool {
		s.SetActiveNativeThreadID("thr-v2")
		return true
	}); err != nil {
		t.Fatal(err)
	}

	// Resume on unloaded thread passes excludeTurns: true, HydrateSession omits includeTurns,
	// and turn items delivered inline are not re-fetched through ItemsList, even when empty.
	if _, _, err := svc.StartTurn(ctx, sess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 2 {
		t.Fatalf("expected 2 hydrated turns, got %+v", hyd.Turns)
	}

	mu.Lock()
	if len(resumeExcludes) == 0 || !resumeExcludes[0] {
		mu.Unlock()
		t.Fatalf("expected v2 thread/resume to pass excludeTurns=true, got %v", resumeExcludes)
	}
	if slices.Contains(readInclude, true) {
		mu.Unlock()
		t.Fatalf("expected v2 thread/read never to request includeTurns=true for paginated thread, got %v", readInclude)
	}
	if itemsListCalls != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 thread/items/list calls when turn items are delivered inline, got %d", itemsListCalls)
	}
	mu.Unlock()

	// Deprecated notifications must NOT be registered or emit SessionEvents under v2.
	tr.emitNotify(ctx, "item/fileChange/outputDelta", map[string]any{
		"threadId": "thr-v2", "turnId": "turn-v2-1", "itemId": "fc-x", "delta": "legacy",
	})
	tr.emitNotify(ctx, "thread/compacted", map[string]any{
		"threadId": "thr-v2", "turnId": "turn-v2-1",
	})
	svc.FlushTurn(sess.ID, "turn-v2-1")
	time.Sleep(30 * time.Millisecond)

	mu.Lock()
	for _, ev := range events {
		if ev.Type == "file_change_delta" || ev.Type == "compacted" {
			mu.Unlock()
			t.Fatalf("expected deprecated notification suppressed on v2, saw %+v", ev)
		}
	}
	mu.Unlock()

	// ListSkills prefers modern SKILL.json interface.shortDescription.
	skills, err := svc.ListSkills(ctx, proj.ID, true)
	if err != nil || len(skills) != 1 || skills[0].ShortDescription != "Modern SKILL.json summary" {
		t.Fatalf("expected modern SKILL.json interface.shortDescription, got %+v err=%v", skills, err)
	}
}

func TestLegacyProtocolGateMockEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}

	var (
		mu          sync.Mutex
		readInclude []bool
		events      []agentproto.SessionEvent
	)
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/read":
			var p struct {
				ThreadID     string `json:"threadId"`
				IncludeTurns *bool  `json:"includeTurns"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			readInclude = append(readInclude, p.IncludeTurns != nil && *p.IncludeTurns)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire(p.ThreadID, repoDir, []any{})})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir:      filepath.Join(tmp, "state"),
		ServerVersion: "0.110.0",
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	ctx := context.Background()
	st := svc.Status(ctx)
	if !st.Running || st.ProtocolMode != agentsvc.ProtocolModeLegacy || st.ServerVersion != "0.110.0" {
		t.Fatalf("expected legacy 0.110.0 DaemonStatus, got %+v", st)
	}

	proj, _, err := svc.AddProject("Legacy", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Legacy", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.HydrateSession(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if !slices.Contains(readInclude, true) {
		mu.Unlock()
		t.Fatalf("expected legacy HydrateSession to pass includeTurns=true, got %v", readInclude)
	}
	mu.Unlock()

	tr.emitNotify(ctx, "item/fileChange/outputDelta", map[string]any{
		"threadId": "thr-m2", "turnId": "turn-m2-1", "itemId": "fc-leg", "delta": "patch line",
	})
	tr.emitNotify(ctx, "thread/compacted", map[string]any{
		"threadId": "thr-m2", "turnId": "turn-m2-1",
	})
	svc.FlushTurn(sess.ID, "turn-m2-1")

	deadline := time.Now().Add(2 * time.Second)
	var sawFc, sawComp bool
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, ev := range events {
			if ev.Type == "file_change_delta" && ev.ItemID == "fc-leg" {
				sawFc = true
			}
			if ev.Type == "compacted" && ev.TurnID == "turn-m2-1" {
				sawComp = true
			}
		}
		mu.Unlock()
		if sawFc && sawComp {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawFc || !sawComp {
		t.Fatalf("expected legacy notifications handled under 0.110.0, sawFc=%v sawComp=%v", sawFc, sawComp)
	}
}

func TestRealCodexBinaryHandshakeV2Profile(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex CLI not found in PATH")
	}
	tmp := t.TempDir()
	codexHome := filepath.Join(tmp, "codex-home")
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexHome)

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		Version:  "0.2.2",
	}, nil, "")
	_ = drv

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	st := svc.Status(ctx)
	if !st.Running {
		t.Fatalf("expected real codex app-server running, got %+v", st)
	}
	if st.ProtocolMode != agentsvc.ProtocolModeV2 || st.ServerVersion == "" {
		t.Fatalf("expected v2 mode with detected version, got %+v", st)
	}
	prof := svc.ProtocolProfile()
	if !prof.Version.Known || !prof.Version.AtLeast(0, 115, 0) {
		t.Fatalf("expected version >= 0.115.0, got %+v", prof.Version)
	}

	proc, _, ok := drv.currentProc()
	if !ok {
		t.Fatalf("expected active process after Status")
	}
	initParams, initOK := proc.Client.InitializedParams()
	if !initOK || initParams.Capabilities == nil || !initParams.Capabilities.ExperimentalAPI {
		t.Fatalf("expected initialized v2 capabilities recorded on client, ok=%v params=%+v", initOK, initParams)
	}
	if initParams.Capabilities.RequestAttestation {
		t.Fatalf("expected client attestation to stay opt-out on the wire, got %+v", initParams.Capabilities)
	}
	if len(initParams.Capabilities.Extensions) != 1 {
		t.Fatalf("expected only the MCP Apps UI extension on the wire, got %+v", initParams.Capabilities.Extensions)
	}
	if got := string(initParams.Capabilities.Extensions[mcpapp.ExtensionID]); got != `{"mimeTypes":["text/html;profile=mcp-app"]}` {
		t.Fatalf("unexpected MCP Apps extension settings on the wire: %s", got)
	}
	if !slices.Equal(initParams.Capabilities.OptOutNotificationMethods, []string{protocol.NotifyTurnDiffUpdated}) {
		t.Fatalf("expected only turn/diff/updated opted out on the wire, got %v", initParams.Capabilities.OptOutNotificationMethods)
	}

	proj, _, err := svc.AddProject("RealProbe", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Probe", "", "")
	if err != nil {
		t.Fatal(err)
	}
	thID, _, _, err := drv.ensureThreadForSession(ctx, proc, sess, proj, "", "", agentproto.RuntimeModeReadOnly)
	if err != nil {
		t.Fatalf("ensureThreadForSession: %v", err)
	}
	_, _, _ = svc.UpdateSessionAny(sess.ID, false, func(s *agentproto.Session) bool {
		s.SetActiveNativeThreadID(thID)
		return true
	})
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession on fresh real thread: %v", err)
	}
	if len(hyd.Turns) != 0 {
		t.Fatalf("expected 0 turns on fresh thread, got %+v", hyd.Turns)
	}
}
