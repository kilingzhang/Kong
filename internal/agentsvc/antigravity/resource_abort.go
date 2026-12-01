//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func (d *Driver) AbortSessionResources(ctx context.Context, sessionID, threadID, _ string) error {
	if d == nil || d.svc == nil {
		return agentsvc.ErrDriverClosed
	}
	if threadID == "" {
		return errors.New("Antigravity session identity unavailable")
	}
	_, starting := d.svc.ActiveOrRequestInterrupt(sessionID)
	d.agy.rt.mu.Lock()
	ts := d.agy.rt.activeTurns[threadID]
	client := d.antigravityClientForThreadLocked(threadID)
	if meta, ok := d.agy.rt.loadedSessions[threadID]; ok {
		meta.clearPendingWakeup()
		d.agy.rt.loadedSessions[threadID] = meta
	}
	d.agy.rt.mu.Unlock()
	if ts != nil {
		if ts.isOutOfTurn {
			ts.requestOutOfTurnFinish("interrupted")
		}
		if ts.cancelPrompt != nil {
			ts.cancelPrompt()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ts.doneCh:
		}
	} else if client != nil && !starting {
		if err := client.SessionCancel(threadID); err != nil {
			return err
		}
	}
	if err := d.svc.WaitForResourceTurnStop(ctx, sessionID); err != nil {
		return err
	}
	if client != nil {
		err := client.SessionClose(ctx, threadID)
		if err == nil {
			d.agy.rt.mu.Lock()
			if d.agy.rt.loadedSessions[threadID].client == client {
				delete(d.agy.rt.loadedSessions, threadID)
			}
			d.agy.rt.mu.Unlock()
		} else if !isAntigravityMethodNotFound(err) || (ts != nil && ts.resourceCancelForced.Load()) {
			return err
		}
	}
	d.settleAntigravityDetachedTools(threadID, "interrupted")
	d.svc.NotifyBackgroundWorkChanged()
	return nil
}

func (d *Driver) VerifyThreadResumable(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error {
	if d == nil {
		return agentsvc.ErrDriverClosed
	}
	mode := agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
	client, err := d.ensureAntigravityClientForMode(ctx, proj.RootPath, mode == agentproto.RuntimeModeFullAccess && agentsvc.AllSchedulersNil(&sess))
	if err != nil {
		return err
	}
	_, _, _, _, err = d.ensureAntigravitySession(ctx, antigravitySessionSetupParams{
		client:              client,
		sess:                sess,
		proj:                proj,
		wantModel:           sess.UserSelection.Model,
		wantEffort:          sess.UserSelection.Effort,
		wantRuntimeMode:     mode,
		wantSkipPermissions: mode == agentproto.RuntimeModeFullAccess && agentsvc.AllSchedulersNil(&sess),
		requireOriginal:     true,
	})
	return err
}
