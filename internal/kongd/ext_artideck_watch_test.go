//go:build unix && !ios && !android

package kongd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestArtideckInProcessWatchHubDispatchesAndUnsubscribesWithoutProcesses(t *testing.T) {
	ctx := t.Context()
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	projRoot := t.TempDir()
	proj, _, err := srv.agent.AddProject("Artideck Watch", projRoot)
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessB, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["artideck"] = kongrpc.ExtensionRecord{
		ID:                 "artideck",
		Name:               "Artideck",
		Source:             "official_catalog",
		Enabled:            true,
		State:              kongrpc.ExtStateActive,
		RuntimeVersion:     "1.105.3",
		GrantedPermissions: []string{kongrpc.ExtPermServiceLocalHTTP, kongrpc.ExtPermFSProjectDotDirPfx + ".ryugi", kongrpc.ExtPermSessionReviewWake, kongrpc.ExtPermHookBeforeTurnStart},
	}
	srv.extMgr.mu.Unlock()
	srv.extMgr.hasActive.Store(true)

	// Short socket path under /tmp so macOS 104-byte sun_path limit is never exceeded even under long TMPDIR.
	sockDir, err := os.MkdirTemp("/tmp", "kong-artideck-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	_ = os.Chmod(sockDir, 0700)
	sockPath := filepath.Join(sockDir, "hub.sock")
	srv.extMgr.artideck.watch.setSocketOverride(sockPath)

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var (
		mu           sync.Mutex
		helloSession string
		ackedRawIDs  []string
		unsubscribed bool
	)
	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			var msg struct {
				T       string          `json:"t"`
				ID      json.RawMessage `json:"id"`
				Host    string          `json:"host"`
				Session string          `json:"session"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) != nil {
				continue
			}
			switch msg.T {
			case "hello":
				mu.Lock()
				helloSession = msg.Session
				mu.Unlock()
				_, _ = conn.Write([]byte(`{"t":"welcome"}` + "\n"))
				// Real Ryugi Hub (server.cjs Rn) assigns numeric batch IDs (1, 2, ...) and
				// ignores "delivered" ACKs unless typeof id === "number".
				ev := map[string]any{
					"t":  "event",
					"id": 1,
					"event": map[string]any{
						"type":     "ryugi-comments",
						"project":  projRoot,
						"artifact": "document/design-v1",
						"unread":   1,
						"threads": []map[string]any{
							{
								"thread": "th-1",
								"status": "open",
								"messages": []map[string]any{
									{"id": "m-1", "name": "Dev", "at": "2026-11-25T00:30:00Z", "text": "Tighten section 2"},
								},
							},
						},
					},
				}
				raw, _ := json.Marshal(ev)
				_, _ = conn.Write(append(raw, '\n'))
			case "delivered":
				mu.Lock()
				ackedRawIDs = append(ackedRawIDs, strings.TrimSpace(string(msg.ID)))
				mu.Unlock()
			case "unsubscribe":
				mu.Lock()
				unsubscribed = true
				mu.Unlock()
				return
			}
		}
	}()

	// Ordinary coding session (sessB) never created an artifact -> must NOT register a monitor.
	if srv.extMgr.HasSessionMonitor(sessB.ID) {
		t.Fatal("unrelated session must not have an Artideck monitor")
	}

	// NotifyArtifact for sessA registers the in-process monitor (0 external OS processes),
	// receives the comment event over the Unix socket, and ACKs delivery with numeric ID 1.
	if _, err := srv.extMgr.NotifyArtifact(ctx, srv.agent, agentproto.NotifyArtifactInput{
		PluginID:    "artideck",
		SessionID:   sessA.ID,
		ProjectRoot: projRoot,
		Artifact: agentproto.ArtifactCardMeta{
			Kind: "document",
			Slug: "design-v1",
		},
	}); err != nil {
		t.Fatalf("NotifyArtifact: %v", err)
	}

	waitForCondition(t, 3*time.Second, "hub socket hello + numeric event ACK", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return helloSession == sessA.ID && len(ackedRawIDs) == 1 && ackedRawIDs[0] == "1"
	})

	// Settling sessA immediately sends {"t":"unsubscribe"} and tears down the monitor.
	settleReq, _ := json.Marshal(map[string]any{"session_id": sessA.ID, "settled": true})
	if _, apiErr := srv.dispatchMethod(ctx, nil, kongproto.Principal{Kind: "internal", Transport: "internal"}, "agent.session.settle", settleReq); apiErr != nil {
		t.Fatalf("agent.session.settle: %v", apiErr)
	}
	waitForCondition(t, 2*time.Second, "hub socket unsubscribe on session settle", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return unsubscribed && !srv.extMgr.HasSessionMonitor(sessA.ID)
	})
}

func TestArtideckSelectionContextSessionIsolationDedupAndHTTPFlush(t *testing.T) {
	ctx := t.Context()
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	projRoot := t.TempDir()
	proj, _, err := srv.agent.AddProject("Isolation", projRoot)
	if err != nil {
		t.Fatal(err)
	}
	sessOwner, _, _ := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex})
	sessOther, _, _ := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex})

	// Record document/session-resource-review ONLY on sessOwner.
	_, err = srv.agent.NotifyExtensionArtifact(ctx, agentproto.NotifyArtifactInput{
		PluginID:    "artideck",
		SessionID:   sessOwner.ID,
		ProjectRoot: projRoot,
		Artifact:    agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "document", Slug: "session-resource-review"},
	}, "timeline_card_only")
	if err != nil {
		t.Fatal(err)
	}

	rawHookOut := strings.Join([]string{
		"Artboard home-v1, open in the viewer (updated 2026-11-25T00:00:00Z):\nSelected nodes:\n- board#2 <button> \"Save\"\nFull selection and node map: .ryugi/artifacts/.state/artboard/home-v1/selection.json",
		`Unread comment evidence: document/session-resource-review (1), document/other-doc (2).` + "\n" + fmt.Sprintf(`List them with `+"`"+`ryugi comment list --section threads --detail --format brief --project-dir %q --artifact document/<id>`+"`"+`.`, projRoot),
	}, "\n\n")

	// 1. Unrelated session (sessOther) keeps active canvas selection ONLY and strips ALL other sessions' unread comments!
	gotOther := filterArtideckSelectionContextForSession(rawHookOut, projRoot, srv.extMgr.sessionArtifactRefs(sessOther.ID, "artideck"))
	if !strings.Contains(gotOther, "Selected nodes:") || strings.Contains(gotOther, "Unread comment evidence") {
		t.Fatalf("unrelated session leaked unread comment reminder:\n%s", gotOther)
	}

	// When there is NO canvas selection, unrelated session gets empty string (0 injection)!
	onlyComments := `Unread comment evidence: document/session-resource-review (1).` + "\n" + `List them with ` + "`ryugi comment list`"
	if got := filterArtideckSelectionContextForSession(onlyComments, projRoot, srv.extMgr.sessionArtifactRefs(sessOther.ID, "artideck")); got != "" {
		t.Fatalf("expected empty context for unrelated session with no canvas selection, got %q", got)
	}

	// 2. Owning session (sessOwner) keeps ONLY its own artifact (document/session-resource-review), filtering out document/other-doc!
	gotOwner := filterArtideckSelectionContextForSession(rawHookOut, projRoot, srv.extMgr.sessionArtifactRefs(sessOwner.ID, "artideck"))
	if !strings.Contains(gotOwner, "document/session-resource-review (1)") || strings.Contains(gotOwner, "document/other-doc") {
		t.Fatalf("owning session did not scope unread comments to owned artifacts:\n%s", gotOwner)
	}

	// 3. Per-session deduplication: identical selection_context fires once, skips repeat, and re-arms after compaction!
	if !srv.extMgr.recordSelectionContextChanged(sessOwner.ID, "artideck", gotOwner) {
		t.Fatal("first delivery should report changed=true")
	}
	if srv.extMgr.recordSelectionContextChanged(sessOwner.ID, "artideck", gotOwner) {
		t.Fatal("identical second delivery must be deduplicated (changed=false)")
	}
	srv.extMgr.resetSelectionDedupForSession(sessOwner.ID)
	if !srv.extMgr.recordSelectionContextChanged(sessOwner.ID, "artideck", gotOwner) {
		t.Fatal("compaction reset must allow re-delivery")
	}

	// 4. Pure-HTTP NotifyTurnSettled: ordinary session triggers 0 HTTP requests; owning session posts Stop + /api/cloud/flush over HTTP.
	var (
		httpMu sync.Mutex
		paths  []string
	)
	hubHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpMu.Lock()
		paths = append(paths, r.URL.Path)
		httpMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hubHTTP.Close()

	stateDir := filepath.Join(projRoot, ".ryugi", "artifacts", ".state")
	_ = os.MkdirAll(stateDir, 0700)
	_ = os.WriteFile(filepath.Join(stateDir, "server-info"), []byte(fmt.Sprintf(`{"url":%q}`, hubHTTP.URL+"/?key=k1")), 0600)

	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["artideck"] = kongrpc.ExtensionRecord{ID: "artideck", Enabled: true, State: kongrpc.ExtStateActive}
	srv.extMgr.manifests["artideck"] = &kongrpc.ExtensionManifest{ID: "artideck", Name: "Artideck"}
	srv.extMgr.mu.Unlock()
	srv.extMgr.hasActive.Store(true)

	srv.extMgr.NotifyTurnSettled(agentsvc.ExtensionSettledInput{SessionID: sessOther.ID, ProjectID: proj.ID, ProjectRoot: projRoot})
	time.Sleep(80 * time.Millisecond)
	httpMu.Lock()
	if len(paths) != 0 {
		httpMu.Unlock()
		t.Fatalf("expected 0 HTTP calls for session without Artideck artifacts, got %v", paths)
	}
	httpMu.Unlock()

	srv.extMgr.NotifyTurnSettled(agentsvc.ExtensionSettledInput{SessionID: sessOwner.ID, ProjectID: proj.ID, ProjectRoot: projRoot})
	waitForCondition(t, 2*time.Second, "pure-HTTP Stop + /api/cloud/flush on owning session settle", func() bool {
		httpMu.Lock()
		defer httpMu.Unlock()
		return len(paths) == 2 && paths[0] == "/api/agent-event" && paths[1] == "/api/cloud/flush"
	})
}

func TestArtideckNotifyArtifactProviderThreadResolutionAndAutoSubscribe(t *testing.T) {
	ctx := t.Context()
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	projRoot := t.TempDir()
	docDir := filepath.Join(projRoot, ".ryugi", "artifacts", "document", "unified-mesh")
	if err := os.MkdirAll(docDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docDir, "doc.xml"), []byte("<doc><h1>Unified Mesh</h1></doc>"), 0600); err != nil {
		t.Fatal(err)
	}

	var subMu sync.Mutex
	var subscribedHost, subscribedSession, subscribedArtifact string
	hubHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent/subscribe" {
			var body struct {
				Host     string `json:"host"`
				Session  string `json:"session"`
				Artifact string `json:"artifact"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			subMu.Lock()
			subscribedHost = body.Host
			subscribedSession = body.Session
			subscribedArtifact = body.Artifact
			subMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"subscribed":true}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hubHTTP.Close()

	stateDir := filepath.Join(projRoot, ".ryugi", "artifacts", ".state")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "server-info"), []byte(fmt.Sprintf(`{"url":%q}`, hubHTTP.URL+"/?key=k1")), 0600); err != nil {
		t.Fatal(err)
	}

	proj, _, err := srv.agent.AddProject("Concurrent Agy", projRoot)
	if err != nil {
		t.Fatal(err)
	}
	sess1, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	sess2, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	// Mark both sessions running with distinct Antigravity conversation IDs so cwd-only resolution would be ambiguous.
	if _, err := srv.agent.UpdateSession(sess1.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "da7e1e87-2ba3-4ca7-b638-a0cf6239c28c", 1)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.agent.UpdateSession(sess2.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "b79966e1-164b-4801-be71-9eb4dc1ed125", 1)
	}); err != nil {
		t.Fatal(err)
	}

	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["artideck"] = kongrpc.ExtensionRecord{
		ID:                 "artideck",
		Name:               "Artideck",
		Enabled:            true,
		State:              kongrpc.ExtStateActive,
		GrantedPermissions: []string{kongrpc.ExtPermServiceLocalHTTP, kongrpc.ExtPermFSProjectDotDirPfx + ".ryugi", kongrpc.ExtPermSessionReviewWake},
	}
	srv.extMgr.mu.Unlock()
	srv.extMgr.hasActive.Store(true)

	// NotifyArtifact without SessionID (as happens in Antigravity ACP) resolves sess1 via ProviderThreadID
	// and immediately registers ("kong", sess1.ID, "document/unified-mesh") with the Artideck Hub!
	out, err := srv.extMgr.NotifyArtifact(ctx, srv.agent, agentproto.NotifyArtifactInput{
		PluginID:         "artideck",
		ProviderThreadID: "da7e1e87-2ba3-4ca7-b638-a0cf6239c28c",
		ProjectRoot:      projRoot,
		Artifact:         agentproto.ArtifactCardMeta{Kind: "document", Slug: "unified-mesh"},
	})
	if err != nil {
		t.Fatalf("NotifyArtifact: %v", err)
	}
	if out.SessionID != sess1.ID {
		t.Fatalf("NotifyArtifact SessionID = %q, want %q", out.SessionID, sess1.ID)
	}

	subMu.Lock()
	gotHost, gotSess, gotArt := subscribedHost, subscribedSession, subscribedArtifact
	subMu.Unlock()
	if gotHost != "kong" || gotSess != sess1.ID || gotArt != "document/unified-mesh" {
		t.Fatalf("expected auto-subscribe (kong, %s, document/unified-mesh), got (%q, %q, %q)", sess1.ID, gotHost, gotSess, gotArt)
	}
}

func TestArtideckFetchReviewSummaryOverHTTPAndProjectOpenMode(t *testing.T) {
	ctx := t.Context()
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	projRoot := t.TempDir()
	proj, _, err := srv.agent.AddProject("HTTP Review", projRoot)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}

	hubHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/v1/document/spec-v1/review":
			_, _ = w.Write([]byte(`{
				"schema": "ryugi.review/v1",
				"sections": {
					"asks": {
						"items": [
							{"id": "auth", "state": "submitted", "choice": "oauth2", "byRecommendation": true},
							{"id": "notes", "state": "submitted", "text": "keep stateless"},
							{"id": "draft-q", "state": "draft", "choice": "ignored"}
						]
					}
				}
			}`))
		case "/api/agent/v1/artboard/nav-v1/review":
			_, _ = w.Write([]byte(`{
				"schema": "ryugi.review/v1",
				"sections": {
					"groups": {
						"items": [
							{"id": "g1", "title": "Navigation", "round": "r1", "choice": "Sidebar"},
							{"id": "g2", "title": "Density", "round": "r2", "choice": "Compact", "byRecommendation": true}
						]
					}
				}
			}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer hubHTTP.Close()

	stateDir := filepath.Join(projRoot, ".ryugi", "artifacts", ".state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "server-info"), []byte(fmt.Sprintf(`{"url":%q}`, hubHTTP.URL+"/?key=k1")), 0o600); err != nil {
		t.Fatal(err)
	}

	ws := &artideckWatchSession{sessionID: sess.ID, projectID: proj.ID, projectRoot: projRoot}
	wakeAns, sumAns := srv.extMgr.formatArtideckWakeMessage(ctx, ws, artideckHubEventPayload{
		Type:      "ryugi-answers",
		Project:   projRoot,
		Artifact:  "document/spec-v1",
		Submit:    "ask-1",
		Questions: 2,
	})
	wantAns := "auth → oauth2 (recommended)\nnotes: keep stateless"
	if sumAns != wantAns {
		t.Fatalf("answers summary = %q, want %q", sumAns, wantAns)
	}
	if strings.Contains(wakeAns, "Comment list:") || strings.Contains(wakeAns, "Settle (") || !strings.Contains(wakeAns, wantAns) {
		t.Fatalf("answers wake message polluted or missing summary:\n%s", wakeAns)
	}

	_, sumChoice := srv.extMgr.formatArtideckWakeMessage(ctx, ws, artideckHubEventPayload{
		Type:     "ryugi-choices",
		Project:  projRoot,
		Artifact: "artboard/nav-v1",
		Round:    "r2",
		Submit:   "sub-2",
		Groups:   1,
	})
	wantChoice := "Density → Compact (recommended)"
	if sumChoice != wantChoice {
		t.Fatalf("choices summary = %q, want %q", sumChoice, wantChoice)
	}

	// Verify NotifyArtifact honors per-project open_mode overrides.
	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["artideck"] = kongrpc.ExtensionRecord{
		ID:      "artideck",
		Name:    "Artideck",
		Enabled: true,
		State:   kongrpc.ExtStateActive,
		Settings: map[string]string{
			"open_mode": "timeline_card_only",
		},
		ProjectOverrides: map[string]kongrpc.ExtensionProjectOverride{
			proj.ID: {
				Settings: map[string]string{"open_mode": "right_panel"},
			},
		},
	}
	srv.extMgr.mu.Unlock()
	srv.extMgr.hasActive.Store(true)

	out, err := srv.extMgr.NotifyArtifact(ctx, srv.agent, agentproto.NotifyArtifactInput{
		PluginID:    "artideck",
		SessionID:   sess.ID,
		ProjectRoot: projRoot,
		Artifact:    agentproto.ArtifactCardMeta{Kind: "document", Slug: "spec-v1"},
	})
	if err != nil {
		t.Fatalf("NotifyArtifact: %v", err)
	}
	if out.OpenMode != "right_panel" {
		t.Fatalf("NotifyArtifact OpenMode = %q, want right_panel", out.OpenMode)
	}
}

func (w *artideckWatchHub) setSocketOverride(sockPath string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.socketOverride = strings.TrimSpace(sockPath)
	w.mu.Unlock()
}
