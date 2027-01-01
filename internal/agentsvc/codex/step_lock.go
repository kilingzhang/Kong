//go:build !ios && !android

package codex

import (
	"runtime"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/steplock"
)

var _ agentsvc.StepHolder = (*Driver)(nil)

// HoldsSteps reports that Codex can hold a step of a bot's own work to its
// folders: it runs every command in a sandbox of its own, and only Codex itself
// stays outside. On other systems than macOS nobody has proven it.
func (d *Driver) HoldsSteps() (ok, whole bool) { return runtime.GOOS == "darwin", false }

// stepPolicy lets commands write in the folders of the lock only. They reach
// the network, which looking things up needs.
func stepPolicy(lock *steplock.Lock) protocol.SandboxPolicy {
	return protocol.SandboxPolicyWorkspaceWrite{WritableRoots: lock.Writable(), NetworkAccess: protocol.Ptr(true), ExcludeSlashTmp: protocol.Ptr(true)}
}

// threadPolicies are the sandbox and approvals a thread begins with. Every turn
// names its own again.
func (d *Driver) threadPolicies(sessionID, runtimeMode string) (protocol.SandboxMode, protocol.AskForApproval) {
	if d.svc.StepLock(sessionID) != nil {
		return protocol.SandboxModeWorkspaceWrite, protocol.AskForApproval(protocol.ApprovalPolicyNever)
	}
	mode, _, approval := ProtocolPoliciesForRuntimeMode(runtimeMode)
	return mode, approval
}
