//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"time"
)

func trimSpace(s string) string { return strings.TrimSpace(s) }

func (d *Driver) sampleThreadHandoff(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	threadID string,
	prompt string,
) (string, error) {
	d.agy.rt.mu.Lock()
	client := d.antigravityClientForThreadLocked(threadID)
	d.agy.rt.mu.Unlock()
	if client == nil {
		var err error
		client, err = d.ensureAntigravityClientForMode(ctx, proj.RootPath, false)
		if err != nil || client == nil {
			return "", fmt.Errorf("antigravity client unavailable: %w", err)
		}
	}
	if _, _, _, resolvedClient, err := d.ensureAntigravitySession(ctx, antigravitySessionSetupParams{
		client: client, sess: sess, proj: proj,
	}); err != nil {
		return "", err
	} else if resolvedClient != nil {
		client = resolvedClient
	}
	var (
		mu  sync.Mutex
		buf strings.Builder
	)
	ts := &agyActiveTurnState{
		sessionID: sess.ID,
		threadID:  threadID,
		turnID:    "handoff-sample",
		doneCh:    make(chan struct{}),
		silentCollector: func(delta string) {
			mu.Lock()
			buf.WriteString(delta)
			mu.Unlock()
		},
	}
	d.agy.rt.mu.Lock()
	if d.agy.rt.activeTurns == nil {
		d.agy.rt.activeTurns = make(map[string]*agyActiveTurnState)
	}
	if d.agy.rt.activeTurns[threadID] != nil {
		d.agy.rt.mu.Unlock()
		return "", errors.New("antigravity thread already busy")
	}
	d.agy.rt.activeTurns[threadID] = ts
	d.agy.rt.mu.Unlock()
	defer func() {
		d.agy.rt.mu.Lock()
		if d.agy.rt.activeTurns[threadID] == ts {
			delete(d.agy.rt.activeTurns, threadID)
		}
		d.agy.rt.mu.Unlock()
		close(ts.doneCh)
	}()

	blocks := []map[string]any{{"type": "text", "text": prompt}}
	_, promptErr := client.SessionPrompt(ctx, threadID, blocks)
	time.Sleep(15 * time.Millisecond)
	if promptErr != nil {
		return "", promptErr
	}
	mu.Lock()
	out := strings.TrimSpace(buf.String())
	mu.Unlock()
	if out == "" {
		return "", errors.New("empty antigravity handoff response")
	}
	return out, nil
}
