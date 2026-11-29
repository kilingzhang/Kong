package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentsvc"
)

// A forked session shows a "Forked from <source>" system line at the top of its
// timeline, and clicking the source title returns to the source session.
func TestAgentForkContextBannerNavigatesToSource(t *testing.T) {
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method != "thread/fork" {
			return agentsvc.MockJSONRPCResponse{}, false, nil
		}
		b, _ := json.Marshal(map[string]any{
			"approvalPolicy":    "on-request",
			"approvalsReviewer": "user",
			"cwd":               h.repoDir,
			"model":             "gpt-5.4",
			"modelProvider":     "openai",
			"sandbox":           map[string]any{"type": "workspaceWrite"},
			"thread":            mockThreadPayload("thr-fork-origin", h.repoDir),
		})
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
	})
	tx := a.msg()
	savePNG := func(name string) {
		dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
		if dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if f, err := os.Create(filepath.Join(dir, name+".png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
	if tt.HasText(tx.AgentForkedFrom()) {
		t.Fatalf("source session should not show a fork origin line, texts=%v", tt.Texts())
	}

	forked, snap, err := h.svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	if forked.Lineage.ForkedFromID != sess.ID {
		t.Fatalf("expected forked_from_id %q, got %q", sess.ID, forked.Lineage.ForkedFromID)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(forked.ID)
	tt.Frame()

	if !tt.HasText(tx.AgentForkedFrom()) {
		t.Fatalf("expected fork origin line in forked session, texts=%v", tt.Texts())
	}
	savePNG("fork-origin-01-banner")

	// The origin line stays pinned above the transcript while the inherited
	// history opens scrolled to the bottom.
	sv := a.chatCtrl().State.EnsureSessionView(forked.ID)
	sv.Hydration.Hydrated = true
	for i := 1; i <= 12; i++ {
		tid := fmt.Sprintf("fork-turn-%d", i)
		sv.Items = append(sv.Items,
			&chat.AgentRenderItem{ID: fmt.Sprintf("fork-u-%d", i), TurnID: tid, Kind: "user",
				Text: fmt.Sprintf("Inherited question %d", i), Status: "completed", Completed: true},
			&chat.AgentRenderItem{ID: fmt.Sprintf("fork-a-%d", i), TurnID: tid, Kind: "assistant",
				Text: fmt.Sprintf("Inherited answer %d", i), Status: "completed", Completed: true},
		)
	}
	sv.ContentSeq++
	tt.Frame()
	if pv := a.chatCtrl().State.EnsurePaneView(blkID); pv == nil || pv.Scroll.Y <= 0 {
		t.Fatalf("expected inherited history to open scrolled to the bottom")
	}
	originBtn := requireButtonByAccessOrText(t, tt, tx.AgentForkedFrom()+" "+sess.Title)
	if originBtn.Y < 0 || originBtn.Y > 120 {
		t.Fatalf("expected the fork origin line pinned near the top, got y=%.1f", originBtn.Y)
	}
	savePNG("fork-origin-02-pinned")
	tt.ClickAt(originBtn.X+originBtn.W/2, originBtn.Y+originBtn.H/2)
	tt.Frame()

	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	if blk == nil || blk.SessionID != sess.ID {
		got := ""
		if blk != nil {
			got = blk.SessionID
		}
		t.Fatalf("expected the fork origin link to open source session %q, got %q", sess.ID, got)
	}

	// An archived source still names itself in the banner and is restored when
	// the user follows the link.
	snap, err = h.svc.ArchiveSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(forked.ID)
	tt.Frame()
	originBtn = requireButtonByAccessOrText(t, tt, tx.AgentForkedFrom()+" "+sess.Title)
	tt.ClickAt(originBtn.X+originBtn.W/2, originBtn.Y+originBtn.H/2)
	tt.Frame()
	if _, ok := a.chatCtrl().AgentFindSession(sess.ID); !ok {
		t.Fatalf("expected the archived source session to reopen")
	}
	blk = a.wsCtrl().EnsureLayout().Blocks[blkID]
	if blk == nil || blk.SessionID != sess.ID {
		got := ""
		if blk != nil {
			got = blk.SessionID
		}
		t.Fatalf("expected the archived source to open in the pane, got %q", got)
	}
}
