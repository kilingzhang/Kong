//go:build ios || android

package kongd

import (
	"context"
	"errors"
)

// GitCommitMessageGenerator optionally produces a commit message using an available runtime.
type GitCommitMessageGenerator func(ctx context.Context, root, stat, diffSample string) string

func GitSummary(context.Context, string, string) (FSGitSummaryOutput, error) {
	return FSGitSummaryOutput{}, errors.ErrUnsupported
}

func GitBranches(context.Context, string) (FSGitBranchesOutput, error) {
	return FSGitBranchesOutput{}, errors.ErrUnsupported
}

func GitCheckout(context.Context, FSGitCheckoutInput) (FSGitCheckoutOutput, error) {
	return FSGitCheckoutOutput{}, errors.ErrUnsupported
}

func GitDiff(context.Context, FSGitDiffInput) (FSGitDiffOutput, error) {
	return FSGitDiffOutput{}, errors.ErrUnsupported
}

func GitAction(context.Context, FSGitActionInput, GitCommitMessageGenerator) (FSGitActionOutput, error) {
	return FSGitActionOutput{}, errors.ErrUnsupported
}

func BuildDeterministicCommitMessage(FSGitSummaryOutput, string) string {
	return ""
}

func DiscoverWorkspaceFileScripts(string) []FSFileScriptItem {
	return nil
}

func GitPullRequests(context.Context, string) (FSGitPullRequestsOutput, error) {
	return FSGitPullRequestsOutput{}, errors.ErrUnsupported
}
