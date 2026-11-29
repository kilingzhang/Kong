//go:build ios || android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongrpc"
)

// GitCommitMessageGenerator optionally produces a commit message using an available runtime.
type GitCommitMessageGenerator func(ctx context.Context, root, stat, diffSample string) string

func GitSummary(context.Context, string, string) (kongrpc.FSGitSummaryOutput, error) {
	return kongrpc.FSGitSummaryOutput{}, errors.ErrUnsupported
}

func GitBranches(context.Context, string) (kongrpc.FSGitBranchesOutput, error) {
	return kongrpc.FSGitBranchesOutput{}, errors.ErrUnsupported
}

func GitCheckout(context.Context, kongrpc.FSGitCheckoutInput) (kongrpc.FSGitCheckoutOutput, error) {
	return kongrpc.FSGitCheckoutOutput{}, errors.ErrUnsupported
}

func GitDiff(context.Context, kongrpc.FSGitDiffInput) (kongrpc.FSGitDiffOutput, error) {
	return kongrpc.FSGitDiffOutput{}, errors.ErrUnsupported
}

func GitAction(context.Context, kongrpc.FSGitActionInput, GitCommitMessageGenerator) (kongrpc.FSGitActionOutput, error) {
	return kongrpc.FSGitActionOutput{}, errors.ErrUnsupported
}

func BuildDeterministicCommitMessage(kongrpc.FSGitSummaryOutput, string) string {
	return ""
}

func DiscoverWorkspaceFileScripts(string) []kongrpc.FSFileScriptItem {
	return nil
}

func GitPullRequests(context.Context, string) (kongrpc.FSGitPullRequestsOutput, error) {
	return kongrpc.FSGitPullRequestsOutput{}, errors.ErrUnsupported
}
