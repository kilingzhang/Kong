//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

const codexLoginRPCTimeout = 30 * time.Second

func (d *Driver) ConfigureAuth(_ context.Context, _ json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	return d.codexProviderStatus(), agentsvc.ErrUnsupportedCapability
}

// StartLogin begins a ChatGPT device-code sign-in through the shared Codex app-server.
func (d *Driver) StartLogin(ctx context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	d.mu.Lock()
	if phase := d.authState.Phase; phase == agentproto.CodexAuthPhaseStarting || phase == agentproto.CodexAuthPhaseWaiting {
		d.mu.Unlock()
		return d.codexProviderStatus(), nil
	}
	d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseStarting}
	d.mu.Unlock()
	d.broadcastCachedCodexStatus()

	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		d.setCodexAuthFailure(err)
		return d.codexProviderStatus(), err
	}

	rpcCtx, cancel := context.WithTimeout(ctx, codexLoginRPCTimeout)
	defer cancel()
	resp, err := proc.Client.Account.Login(rpcCtx, &protocol.ChatgptDeviceCodeLoginAccountParams{Type: "chatgptDeviceCode"})
	if err != nil {
		d.setCodexAuthFailure(err)
		return d.codexProviderStatus(), err
	}
	device, ok := resp.(*protocol.ChatgptDeviceCodeLoginAccountResponse)
	if !ok {
		err := fmt.Errorf("unexpected codex login response %T", resp)
		d.setCodexAuthFailure(err)
		return d.codexProviderStatus(), err
	}

	d.mu.Lock()
	d.authState = agentproto.CodexAuthState{
		Phase:           agentproto.CodexAuthPhaseWaiting,
		FlowID:          device.LoginID,
		VerificationURL: device.VerificationURL,
		UserCode:        device.UserCode,
	}
	d.mu.Unlock()
	d.broadcastCachedCodexStatus()
	return d.codexProviderStatus(), nil
}

func (d *Driver) SubmitAuthCallback(_ context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	return d.codexProviderStatus(), agentsvc.ErrUnsupportedCapability
}

// CancelLogin aborts an in-flight device-code sign-in.
func (d *Driver) CancelLogin(_ context.Context) (agentproto.ProviderStatusSnapshot, error) {
	d.mu.Lock()
	flowID := d.authState.FlowID
	d.authState = agentproto.CodexAuthState{
		Phase:  agentproto.CodexAuthPhaseCancelled,
		FlowID: flowID,
	}
	var proc *appserver.Process
	if d.procState.proc != nil && !d.closed {
		proc = d.procState.proc
	}
	d.mu.Unlock()
	d.broadcastCachedCodexStatus()

	if flowID != "" && proc != nil && proc.Client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = proc.Client.Account.CancelLogin(ctx, protocol.CancelLoginAccountParams{LoginId: flowID})
		cancel()
	}
	return d.codexProviderStatus(), nil
}

// Logout clears the Codex account credentials and refreshes status.
func (d *Driver) Logout(ctx context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return d.codexProviderStatus(), err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, err = proc.Client.Account.Logout(rpcCtx)
	cancel()
	if err != nil {
		return d.codexProviderStatus(), err
	}

	d.mu.Lock()
	d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseIdle}
	d.catalog.lastAccount = agentproto.AccountStatus{RequiresOpenaiAuth: true}
	d.catalog.loginExpired = false
	d.mu.Unlock()
	if d.svc != nil {
		d.svc.ReportCodexAuthFailure("authentication required: signed out")
	}

	refreshCtx, refreshCancel := context.WithTimeout(context.Background(), 15*time.Second)
	st := d.DaemonStatus(refreshCtx)
	refreshCancel()
	return agentproto.BuildCodexProviderStatusSnapshot(st), nil
}

func (d *Driver) onAccountLoginCompleted(n protocol.AccountLoginCompletedNotification) {
	d.mu.Lock()
	if n.LoginId != nil && d.authState.FlowID != "" && *n.LoginId != d.authState.FlowID {
		d.mu.Unlock()
		return
	}
	if n.Success {
		d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseIdle}
		if d.svc != nil {
			d.svc.ClearCodexAuthFailure()
		}
	} else {
		// Cancelling the flow is authoritative. The app-server may still report
		// the aborted attempt afterwards; do not turn that into a failed sign-in.
		if d.authState.Phase == agentproto.CodexAuthPhaseCancelled {
			d.mu.Unlock()
			return
		}
		message := ""
		if n.Error != nil {
			message = strings.TrimSpace(*n.Error)
		}
		d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseFailed, Message: message}
	}
	d.mu.Unlock()
	d.broadcastCachedCodexStatus()
	go d.refreshCodexAccountAsync()
}

// onAccountUpdated rereads account and model state after the app-server reports
// a change. The notification is a snapshot trigger without account identity. The
// app-server sends it once workspace routing is ready for a saved or new login
// and after a logout or a workspace switch, and expects clients to reread
// `account/read`. A read that ran before routing was ready can fail, so this
// reread is what makes a stored sign-in visible on the connection that
// initialized first. Login and logout also invalidate the app-server's model
// catalog, so the reread refreshes the model list as well.
func (d *Driver) onAccountUpdated(protocol.AccountUpdatedNotification) {
	go d.refreshCodexAccountAsync()
}

func (d *Driver) refreshCodexAccountAsync() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = d.DaemonStatus(ctx)
}

// settleSignedInAuthState clears a terminal cancelled or failed sign-in phase
// once the app-server reports a signed-in account. A sign-in completed outside
// the in-app flow, for example from a terminal, must not leave a stale retry
// prompt behind.
func (d *Driver) settleSignedInAuthState() agentproto.CodexAuthState {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch d.authState.Phase {
	case agentproto.CodexAuthPhaseCancelled, agentproto.CodexAuthPhaseFailed:
		d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseIdle}
	}
	return d.authState
}

func (d *Driver) setCodexAuthFailure(err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	d.mu.Lock()
	d.authState = agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseFailed, Message: message}
	d.mu.Unlock()
	d.broadcastCachedCodexStatus()
}

func (d *Driver) codexProviderStatus() agentproto.ProviderStatusSnapshot {
	return agentproto.BuildCodexProviderStatusSnapshot(d.CachedDaemonStatus())
}

func (d *Driver) broadcastCachedCodexStatus() {
	if d.svc == nil {
		return
	}
	d.svc.MaybeBroadcastCodexStatus(d.CachedDaemonStatus())
}
