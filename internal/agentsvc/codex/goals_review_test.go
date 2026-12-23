//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// oneToolGateway is a gateway with one tool, which every session sees.
type oneToolGateway struct{ agentsvc.MCPGateway }

func (oneToolGateway) AttachSession(sess *agentproto.Session) (string, string, error) {
	return "http://127.0.0.1:1/mcp", "key-of-" + sess.ID, nil
}

func (oneToolGateway) VisibleTools(*agentproto.Session) []agentproto.ToolDescriptor {
	return []agentproto.ToolDescriptor{{Name: agentproto.CtrlMCPToolWorkspaceGit}}
}

func (oneToolGateway) NotifyToolsChanged(string) {}

func (oneToolGateway) RevokeSession(string) {}

// The reviewer has the tools of the chat. In a chat whose project is on another
// computer it sees the changes only through them.
func TestAReviewHasKongsTools(t *testing.T) {
	c := newCodexBranchChat(t)
	c.svc.SetMCPGateway(oneToolGateway{})
	tools := make(map[string]bool) // by thread, whether it was opened with Kong's tools
	before := c.tr.onSend
	c.tr.mu.Lock()
	c.tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		res, err := before(ctx, req)
		var out struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		}
		_ = json.Unmarshal(res.Result, &out)
		c.mu.Lock()
		defer c.mu.Unlock()
		switch req.Method {
		case "thread/start", "thread/resume":
			tools[out.Thread.ID] = strings.Contains(string(req.Params), "key-of-"+c.sess.ID)
		case "review/start":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			time.AfterFunc(5*time.Millisecond, func() { c.finish(in.ThreadID, "review-1", "completed") })
			res.Result = json.RawMessage(`{"reviewThreadId":"` + in.ThreadID + `","turn":{"id":"review-1","status":"inProgress","items":[]}}`)
		}
		return res, err
	}
	c.tr.mu.Unlock()

	review := func(when string) {
		t.Helper()
		sess, _, err := c.svc.StartReview(context.Background(), agentproto.ReviewStartOptions{SessionID: c.sess.ID})
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		c.await("the review "+when, func() bool { return !c.svc.IsTurnActive(c.sess.ID) })
		c.mu.Lock()
		defer c.mu.Unlock()
		if !tools[sess.ActiveNativeThreadID()] {
			t.Fatalf("%s the reviewer has no tools of Kong: %v", when, tools)
		}
	}
	c.say("hello")
	review("after a turn")
	c.svc.ClearAllSharedMCPAttachments() // as after a restart of Codex
	review("after a restart")
}
