//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

var (
	_ agentsvc.SessionRewindDriver = (*Driver)(nil)
	_ agentsvc.SessionBranchDriver = (*Driver)(nil)
	_ agentsvc.RollbackStopDriver  = (*Driver)(nil)
	_ agentsvc.ThreadRetirer       = (*Driver)(nil)
)

// RewindTo removes the first dropped turn and everything after it from the
// thread itself.
func (d *Driver) RewindTo(ctx context.Context, sess agentproto.Session, proj agentproto.Project, at agentsvc.BranchPoint) error {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	if err := d.ensureSessionLoadedProc(ctx, proc, sess, proj); err != nil {
		return err
	}
	if _, err := proc.Client.Thread.Revert(ctx, protocol.ThreadRevertParams{ThreadID: at.ThreadID, BeforeTurnID: at.Drop.Start}); err != nil {
		return err
	}
	newest, err := newestCodexTurn(ctx, proc.Client, at.ThreadID)
	if err != nil {
		return err
	}
	if at.Keep.End != "" && newest != at.Keep.End {
		return errors.New("codex revert does not end at the kept message")
	}
	return nil
}

// BranchAt forks the thread after the last kept turn. The branch keeps the
// turn IDs of the thread it came from.
func (d *Driver) BranchAt(ctx context.Context, sess agentproto.Session, proj agentproto.Project, at agentsvc.BranchPoint) (string, error) {
	if at.Keep.End == "" {
		return "", agentsvc.ErrUnsupportedCapability
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	if err := d.ensureSessionLoadedProc(ctx, proc, sess, proj); err != nil {
		return "", err
	}
	sandboxMode, _, approval := protocolSandboxConfig(agentproto.NormalizeRuntimeMode(sess.RuntimeMode))
	params := protocol.ThreadForkParams{
		ThreadID:       at.ThreadID,
		LastTurnID:     protocol.Ptr(at.Keep.End),
		ExcludeTurns:   protocol.Ptr(true),
		Cwd:            protocol.Ptr(d.svc.ResolveSessionCwd(sess, proj)),
		ApprovalPolicy: &approval,
		Sandbox:        &sandboxMode,
	}
	if model := strings.TrimSpace(sess.UserSelection.Model); model != "" && sess.EffectiveEngine() == agentproto.EngineCodex {
		params.Model = protocol.Ptr(model)
	}
	effort := d.effectiveCodexEffort(sess.UserSelection.Model, sess.UserSelection.Effort)
	if params.Config, err = d.threadConfig(ctx, proc, sess.ID, effort, "", "", d.svc.SessionToolEnvironment(sess.ID)); err != nil {
		return "", err
	}
	if instr, _ := d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, sess.UserSelection); instr != "" {
		params.DeveloperInstructions = &instr
	}
	resp, err := proc.Client.Thread.Fork(ctx, params)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(resp.Thread.ID)
	// A Codex that does not know lastTurnId copies the whole thread.
	newest, err := newestCodexTurn(ctx, proc.Client, id)
	if err != nil {
		return "", err
	}
	if newest != at.Keep.End {
		return "", errors.New("codex fork does not end at the kept message")
	}
	d.markThreadLoaded(id)
	return id, nil
}

func newestCodexTurn(ctx context.Context, client *protocol.Client, threadID string) (string, error) {
	limit, desc, view := uint32(1), protocol.SortDirectionDesc, protocol.TurnItemsViewSummary
	resp, err := client.Thread.TurnsList(ctx, protocol.ThreadTurnsListParams{ThreadID: threadID, Limit: &limit, SortDirection: &desc, ItemsView: &view})
	if err != nil {
		return "", err
	}
	if len(resp.Data) == 0 {
		return "", errors.New("codex thread is empty")
	}
	return resp.Data[0].ID, nil
}

// StopForRollback stops the subagents and background terminals of the thread.
func (d *Driver) StopForRollback(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error {
	threadID := strings.TrimSpace(sess.NativeThreadIDForEngine(agentproto.EngineCodex))
	if threadID == "" {
		return nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	if err := d.ensureSessionLoadedProc(ctx, proc, sess, proj); err != nil {
		return err
	}
	return d.stopRunningSubagentsBeforeRewind(ctx, proc, sess, threadID)
}

// RetireThread archives a thread its chat replaced. Codex keeps an archived
// thread readable for the branches that refer to it.
func (d *Driver) RetireThread(ctx context.Context, threadID string) {
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil || strings.TrimSpace(threadID) == "" {
		return
	}
	d.unmarkThreadLoaded(threadID)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = proc.Client.Thread.Archive(ctx, protocol.ThreadArchiveParams{ThreadID: threadID})
}
