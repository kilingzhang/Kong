//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

var (
	_ agentsvc.SessionBranchDriver = (*Driver)(nil)
	_ agentsvc.RollbackStopDriver  = (*Driver)(nil)
)

const agyInvalidParams = -32602

// forkPointMeta names the message a fork ends after. agy ignores any other
// shape and then copies the whole conversation.
func forkPointMeta(messageID string) map[string]any {
	return map[string]any{"jetbrains": map[string]any{"air": map[string]any{"fork": map[string]any{"messageId": messageID}}}}
}

// BranchAt forks the conversation after the last kept answer (agy 1.5.28 or
// later). An agy that does not know the fork point would hand back everything,
// removed turns included, so it first has to refuse a message that cannot exist.
func (d *Driver) BranchAt(ctx context.Context, sess agentproto.Session, proj agentproto.Project, at agentsvc.BranchPoint) (string, error) {
	if at.Keep.End == "" {
		return "", agentsvc.ErrUnsupportedCapability
	}
	d.agy.rt.mu.Lock()
	client := d.antigravityClientForThreadLocked(at.ThreadID)
	d.agy.rt.mu.Unlock()
	if client == nil {
		c, err := d.ensureAntigravityClient(ctx, proj.RootPath)
		if err != nil {
			return "", err
		}
		client = c
	}
	if client == nil || !client.SupportsFork() {
		return "", agentsvc.ErrUnsupportedCapability
	}
	var dirs []string
	if mediaDir := d.antigravitySessionMediaDir(sess.ID); mediaDir != "" {
		dirs = append(dirs, mediaDir)
	}
	cwd := d.svc.ResolveSessionCwd(sess, proj)
	probe, err := client.SessionFork(ctx, at.ThreadID, cwd, dirs, nil, forkPointMeta("kong-no-such-message"))
	if err == nil {
		_ = client.SessionClose(ctx, probe.SessionID)
		return "", agentsvc.ErrUnsupportedCapability
	}
	var rpcErr *agyRPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != agyInvalidParams {
		return "", err
	}
	res, err := client.SessionFork(ctx, at.ThreadID, cwd, dirs, nil, forkPointMeta(at.Keep.End))
	if err != nil {
		return "", fmt.Errorf("antigravity fork at %s: %w", at.Keep.End, err)
	}
	id := strings.TrimSpace(res.SessionID)
	d.svc.BindAntigravityResourceMarker(sess.ID, id)
	return id, nil
}

// StopForRollback ends a running turn and waits until its answer is saved.
func (d *Driver) StopForRollback(ctx context.Context, sess agentproto.Session, _ agentproto.Project) error {
	_ = d.interruptAntigravityTurn(ctx, sess)
	d.waitAntigravityTurnFinish(sess.NativeThreadIDForEngine(agentproto.EngineAntigravity))
	return nil
}
