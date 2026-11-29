package main

import (
	"context"

	"kong/internal/kongd"
	"kong/internal/kongrpc"
)

func init() {
	testLocalGitOps = &localGitTestOps{
		summary:  kongd.GitSummary,
		branches: kongd.GitBranches,
		checkout: kongd.GitCheckout,
		action: func(ctx context.Context, in kongrpc.FSGitActionInput) (kongrpc.FSGitActionOutput, error) {
			return kongd.GitAction(ctx, in, nil)
		},
		diff: kongd.GitDiff,
	}
}
