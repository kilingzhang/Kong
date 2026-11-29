//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongdb"
)

func TestKongThreadReadOmittedRecoveryRunePagingAndLineageAuth(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	projDir := t.TempDir()

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()

	gw, err := ctrlmcp.NewGateway(ctrlmcp.Options{
		DisableHTTP: true,
		SessionLookup: func(sessionID string) (*agentproto.Session, bool) {
			sess, _, ok := svc.FindSessionAny(sessionID)
			if !ok {
				return nil, false
			}
			return &sess, true
		},
	})
	if err != nil {
		t.Fatalf("ctrlmcp.NewGateway: %v", err)
	}
	defer gw.Close()
	if err := gw.SetToolHandler(ctrlmcp.ToolThreadRead, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleThreadReadMCP(ctx, caller.SessionID, args)
		if errors.Is(err, agentsvc.ErrThreadReadDenied) {
			return nil, &ctrlmcp.GatewayError{
				Code:    ctrlmcp.ErrCodeCapabilityDenied,
				Message: err.Error(),
				Tool:    ctrlmcp.ToolThreadRead,
			}
		}
		return res, err
	}); err != nil {
		t.Fatalf("SetToolHandler: %v", err)
	}
	svc.SetMCPGateway(gw)

	proj, _, err := svc.AddProject("thread-read", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Parent Long ACP",
		Engine:    agentproto.EngineOpenCode,
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	unrelated, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Unrelated Session",
		Engine:    agentproto.EngineOpenCode,
	})
	if err != nil {
		t.Fatalf("CreateSession unrelated: %v", err)
	}

	// Default non-forked root session must NOT expose kong_thread_read (zero overhead invariant).
	if tools := gw.VisibleTools(&parent); len(tools) != 0 {
		t.Fatalf("expected 0 tools on ordinary root session, got %+v", tools)
	}

	// Persist 60 turns including a long multi-byte CJK + emoji command output that will be omitted from handoff.
	emojiChunk := strings.Repeat("排查日志🚀测试✅", 600) // ~5400 runes, ~15 KB
	exitZero := int32(0)
	var turns []agentproto.HydrateTurn
	for i := 1; i <= 60; i++ {
		cmdOut := fmt.Sprintf("output-%d %s", i, strings.Repeat("x", 300))
		if i == 15 {
			cmdOut = "OMITTED_TARGET_HEAD " + emojiChunk + " OMITTED_TARGET_TAIL"
		}
		turns = append(turns, agentproto.HydrateTurn{
			TurnID: fmt.Sprintf("turn-%03d", i),
			Status: "completed",
			Items: []agentproto.TurnItem{
				{ID: fmt.Sprintf("u-%03d", i), Kind: "user", Text: fmt.Sprintf("User turn %d", i), Status: "completed"},
				{ID: fmt.Sprintf("c-%03d", i), Kind: "command", Command: fmt.Sprintf("inspect_%d", i), Output: cmdOut, ExitCode: &exitZero, Status: "completed"},
				{ID: fmt.Sprintf("a-%03d", i), Kind: "assistant", Text: fmt.Sprintf("Assistant turn %d", i), Status: "completed"},
			},
		})
	}
	rawDoc, _ := json.Marshal(map[string]any{
		"session_id": parent.ID,
		"turns":      turns,
	})
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("open kongdb: %v", err)
	}
	if err := db.PutEngineSessionState("acp", parent.ID, string(rawDoc), time.Now().UnixMilli()); err != nil {
		_ = db.Close()
		t.Fatalf("write acp session: %v", err)
	}
	_ = db.Close()

	// Fork parent (portable handoff fallback).
	forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{
		SessionID: parent.ID,
		Title:     "Forked With Thread Read",
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.SideChat == nil || !strings.Contains(forked.SideChat.ContextDigest, "kong_thread_read") {
		t.Fatalf("expected handoff coverage to instruct kong_thread_read, got %+v", forked.SideChat)
	}

	// Forked session MUST expose kong_thread_read via ctrlmcp.
	vis := gw.VisibleTools(&forked)
	if len(vis) != 1 || vis[0].Name != ctrlmcp.ToolThreadRead {
		t.Fatalf("expected forked session to expose [%s], got %+v", ctrlmcp.ToolThreadRead, vis)
	}
	if _, _, err := gw.AttachSession(&forked); err != nil {
		t.Fatalf("AttachSession forked: %v", err)
	}

	// 1. Recover omitted item c-015 in full via itemId + textOffset rune paging without splitting emoji/CJK.
	var reconstructed strings.Builder
	offset := 0
	pages := 0
	for {
		pages++
		args, _ := json.Marshal(agentsvc.ThreadReadRequest{
			ThreadID:        parent.ID,
			View:            "activity",
			ItemID:          "c-015",
			TextOffset:      offset,
			MaxCharsPerItem: 1500,
		})
		rawRes, err := gw.CallTool(ctx, forked.ID, ctrlmcp.ToolThreadRead, args)
		if err != nil {
			t.Fatalf("CallTool page %d: %v", pages, err)
		}
		var page agentsvc.ThreadReadResult
		if err := json.Unmarshal(rawRes, &page); err != nil {
			t.Fatalf("unmarshal page %d: %v", pages, err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("expected 1 item on itemId lookup, got %d", len(page.Items))
		}
		it := page.Items[0]
		if !utf8.ValidString(it.Text) {
			t.Fatalf("page %d returned invalid UTF-8", pages)
		}
		reconstructed.WriteString(it.Text)
		if it.NextTextOffset == nil {
			if it.TextTruncated {
				t.Fatal("expected textTruncated=false when nextTextOffset is nil")
			}
			break
		}
		offset = *it.NextTextOffset
		if pages > 20 {
			t.Fatal("too many pages")
		}
	}
	if pages < 3 {
		t.Fatalf("expected multi-page textOffset paging, got %d page(s)", pages)
	}
	full := reconstructed.String()
	if !strings.Contains(full, "OMITTED_TARGET_HEAD") || !strings.Contains(full, "OMITTED_TARGET_TAIL") || !strings.Contains(full, "排查日志🚀测试✅") {
		t.Fatalf("reconstructed item text corrupted; len=%d", len(full))
	}

	// 2. Default newest-first pagination + beforePosition backward paging + afterPosition=-1 forward paging.
	newestArgs, _ := json.Marshal(agentsvc.ThreadReadRequest{
		ThreadID: parent.ID,
		View:     "messages",
		Limit:    10,
	})
	rawNewest, err := gw.CallTool(ctx, forked.ID, ctrlmcp.ToolThreadRead, newestArgs)
	if err != nil {
		t.Fatalf("CallTool newest: %v", err)
	}
	var newestRes agentsvc.ThreadReadResult
	if err := json.Unmarshal(rawNewest, &newestRes); err != nil {
		t.Fatalf("unmarshal newest: %v", err)
	}
	if len(newestRes.Items) != 10 || newestRes.EarlierPosition == nil {
		t.Fatalf("expected 10 newest messages with earlierPosition, got len=%d earlier=%v", len(newestRes.Items), newestRes.EarlierPosition)
	}
	if newestRes.Items[len(newestRes.Items)-1].ItemID != "a-060" {
		t.Fatalf("expected last newest item a-060, got %s", newestRes.Items[len(newestRes.Items)-1].ItemID)
	}

	afterStart := -1
	fwdArgs, _ := json.Marshal(agentsvc.ThreadReadRequest{
		ThreadID:      parent.ID,
		View:          "messages",
		AfterPosition: &afterStart,
		Limit:         4,
	})
	rawFwd, err := gw.CallTool(ctx, forked.ID, ctrlmcp.ToolThreadRead, fwdArgs)
	if err != nil {
		t.Fatalf("CallTool forward: %v", err)
	}
	var fwdRes agentsvc.ThreadReadResult
	_ = json.Unmarshal(rawFwd, &fwdRes)
	if len(fwdRes.Items) != 4 || fwdRes.Items[0].ItemID != "u-001" || !fwdRes.HasMore {
		t.Fatalf("unexpected forward page: items=%+v hasMore=%v", fwdRes.Items, fwdRes.HasMore)
	}

	// 3. Lineage authorization: reading an unrelated session MUST fail with capability_denied.
	deniedArgs, _ := json.Marshal(agentsvc.ThreadReadRequest{ThreadID: unrelated.ID})
	if _, err := gw.CallTool(ctx, forked.ID, ctrlmcp.ToolThreadRead, deniedArgs); !ctrlmcp.IsCapabilityDenied(err) {
		t.Fatalf("expected capability_denied for unrelated session, got %v", err)
	}
}
