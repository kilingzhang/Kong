package main

import (
	chat "kong/internal/ui/chat"
	"context"

	"kong/internal/kongd"
	"kong/internal/kongrpc"
)

func init() {
	chat.TestLocalGitOps = &chat.LocalGitTestOps{
		Summary:  kongd.GitSummary,
		Branches: kongd.GitBranches,
		Checkout: kongd.GitCheckout,
		Action: func(ctx context.Context, in kongrpc.FSGitActionInput) (kongrpc.FSGitActionOutput, error) {
			return kongd.GitAction(ctx, in, nil)
		},
		Diff: kongd.GitDiff,
	}
}
