//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

// ForkSession forks a Codex native thread and creates a linked Kong child session.
func (d *Driver) ForkSession(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	opts agentproto.ForkSessionOptions,
) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if d.svc == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	nativeSel, _ := agentsvc.ForkSelectionProfiles(sess, opts.Model, opts.ReasoningEffort)
	effModel := nativeSel.Model
	effEffort := nativeSel.Effort
	effEffort = d.effectiveCodexEffort(effModel, effEffort)
	effRuntime := agentproto.NormalizeRuntimeMode(agentsvc.FirstNonEmptyTrimmed(opts.RuntimeMode, sess.RuntimeMode))
	sandboxMode, _, approval := protocolSandboxConfig(effRuntime)

	newThreadID := ""
	upstreamTitle := ""
	srcThreadID := sess.NativeThreadIDForEngine(agentproto.EngineCodex)
	if srcThreadID != "" {
		proc, _, _, err := d.ensureProcess(ctx)
		if err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
		defer cancel()

		_ = d.ensureSessionLoadedProc(rpcCtx, proc, sess, proj)
		params := protocol.ThreadForkParams{
			ThreadID:       srcThreadID,
			Cwd:            protocol.Ptr(proj.RootPath),
			ApprovalPolicy: &approval,
			Sandbox:        &sandboxMode,
		}
		if effModel != "" {
			params.Model = protocol.Ptr(effModel)
		}
		if params.Config, err = d.threadConfig(rpcCtx, proc, sess.ID, effEffort, "", "", d.svc.SessionToolEnvironment(sess.ID)); err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			params.LastTurnID = protocol.Ptr(lastTurn)
		}
		// Only the new thread ID, name, and model are used from the response.
		if opts.ExcludeTurns || d.ProtocolProfile().UsePaginatedHydration {
			params.ExcludeTurns = protocol.Ptr(true)
		}
		params.BaseInstructions = d.baseInstructions(sess)
		if instr, _ := d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, nativeSel); instr != "" {
			params.DeveloperInstructions = &instr
		}
		resp, err := proc.Client.Thread.Fork(rpcCtx, params)
		if err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		newThreadID = resp.Thread.ID
		d.markThreadLoaded(newThreadID)
		if effModel == "" && resp.Model != "" {
			effModel = resp.Model
		}
		if effEffort == "" && resp.ReasoningEffort != nil {
			effEffort = string(*resp.ReasoningEffort)
		}
		if resp.Thread.Name != nil {
			upstreamTitle = strings.TrimSpace(*resp.Thread.Name)
		}
	}

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		base := agentsvc.FirstNonEmptyTrimmed(upstreamTitle, strings.TrimSpace(sess.Title))
		title = agentsvc.ForkPlaceholderTitle(base)
	}
	forked, snap, err := d.svc.CreateForkedSession(sess, newThreadID, title, opts.Model, opts.ReasoningEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if newThreadID != "" && title != "" && title != upstreamTitle && !titleAuto {
		if proc, _, ok := d.currentProc(); ok {
			nameCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.SetName(nameCtx, protocol.ThreadSetNameParams{
				ThreadID: newThreadID,
				Name:     title,
			})
			cancel()
		}
	}
	return forked, snap, nil
}

// CompactSession triggers upstream Codex thread compaction.
func (d *Driver) CompactSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error {
	if d.svc == nil {
		return d.compactStandalone(ctx, sess)
	}
	if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
		return err
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()

	threadID, _, _, err := d.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, sess.RuntimeMode)
	if err != nil {
		return err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		_, _, _ = d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.BindProviderThread(agentproto.DriverCodex, agentsvc.FirstNonEmptyTrimmed(sess.UserSelection.ProviderInstanceID, "codex:default"), threadID, 0)
			return true
		})
	}
	d.svc.NoteCompactionRequested(sess.ID)
	if _, err := proc.Client.Thread.CompactStart(rpcCtx, protocol.ThreadCompactStartParams{
		ThreadID: threadID,
	}); err != nil {
		d.svc.ClearPreCompactionTokens(sess.ID)
		return fmt.Errorf("compact session: %w", err)
	}
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "compacted",
		SessionID: sess.ID,
		ThreadID:  threadID,
		Status:    "running",
	})
	return nil
}

func (d *Driver) compactStandalone(ctx context.Context, sess agentproto.Session) error {
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	if threadID == "" {
		if reg := d.resolveSessionByIDOrThread(sess.ID, ""); reg != nil {
			threadID = strings.TrimSpace(reg.NativeThreadID())
		}
	}
	if threadID == "" {
		return errors.New("codex session has no native thread id")
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if err := d.ensureClientReady(rpcCtx, proc); err != nil {
		return err
	}
	_, err = proc.Client.Thread.CompactStart(rpcCtx, protocol.ThreadCompactStartParams{
		ThreadID: threadID,
	})
	return err
}

func (d *Driver) stopRunningSubagentsBeforeRewind(
	ctx context.Context,
	proc *appserver.Process,
	sess agentproto.Session,
	threadID string,
) error {
	if d.svc == nil {
		return nil
	}
	d.svc.InterruptSubagentDescendants(ctx, sess.ID)
	if proc == nil || proc.Client == nil {
		return nil
	}
	_ = proc.Client.Thread.CleanBackgroundTerminals(ctx, protocol.ThreadBackgroundTerminalsCleanParams{
		ThreadID: threadID,
	})
	childThreads := d.descendantChildThreads(threadID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		activeChildren := d.svc.ActiveProviderSubagentDescendants(sess.ID)
		seenThreads := make(map[string]bool, len(activeChildren)+len(childThreads))
		for _, ch := range activeChildren {
			subTID := strings.TrimSpace(ch.NativeThreadIDForEngine(agentproto.EngineCodex))
			if subTID == "" || subTID == threadID {
				continue
			}
			seenThreads[subTID] = true
			activeTID := strings.TrimSpace(d.svc.ActiveTurnForSession(ch.ID))
			if activeTID != "" {
				intCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_, iErr := proc.Client.Turn.Interrupt(intCtx, protocol.TurnInterruptParams{
					ThreadID: subTID,
					TurnID:   activeTID,
				})
				cancel()
				if iErr != nil && !isInactiveTurnError(iErr) && time.Now().After(deadline) {
					return iErr
				}
			}
			_ = proc.Client.Thread.CleanBackgroundTerminals(ctx, protocol.ThreadBackgroundTerminalsCleanParams{
				ThreadID: subTID,
			})
		}
		for _, subTID := range childThreads {
			if subTID == "" || subTID == threadID || seenThreads[subTID] {
				continue
			}
			_ = proc.Client.Thread.CleanBackgroundTerminals(ctx, protocol.ThreadBackgroundTerminalsCleanParams{
				ThreadID: subTID,
			})
		}
		if len(activeChildren) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out stopping running subagents before rewind")
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
