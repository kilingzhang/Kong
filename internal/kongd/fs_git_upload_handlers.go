//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func (s *Server) handleFSGitInfo(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitInfoInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	st, err := os.Stat(targetPath)
	if err != nil {
		return kongrpc.FSGitInfoOutput{IsRepo: false}, nil
	}
	dir := targetPath
	if !st.IsDir() {
		dir = filepath.Dir(targetPath)
	}
	if in.BranchOnly {
		root, branch, isRepo := resolveGitBranchFast(dir)
		return kongrpc.FSGitInfoOutput{
			IsRepo: isRepo,
			Root:   root,
			Branch: branch,
		}, nil
	}
	file := ""
	if !st.IsDir() {
		file = filepath.Base(targetPath)
	}
	out, err := gitFileStates.get(ctx, dir+"\x00"+file, func(ctx context.Context) (kongrpc.FSGitInfoOutput, error) {
		return GitFileStates(ctx, dir, file)
	})
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return out, nil
}

func (s *Server) handleFSGitDiff(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitDiffInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	in.Path = targetPath
	out, err := GitDiff(ctx, in)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return out, nil
}

func (s *Server) handleFSGitSummary(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitSummaryInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	out, err := gitSummaries.get(ctx, targetPath+"\x00"+strings.TrimSpace(in.BaseRef), func(ctx context.Context) (kongrpc.FSGitSummaryOutput, error) {
		return GitSummary(ctx, targetPath, in.BaseRef)
	})
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return out, nil
}

func (s *Server) handleFSGitBranches(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitBranchesInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	out, err := GitBranches(ctx, targetPath)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return out, nil
}

func (s *Server) handleFSGitCheckoutPR(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitCheckoutPRInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.PRRef) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path and pr_ref are required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	if sid := strings.TrimSpace(in.SessionID); sid != "" && s.agent != nil && s.agent.SessionHasActiveWork(sid) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "cannot switch session to PR worktree while a turn is running")
	}
	in.Path = targetPath
	pass, apiErr := takeGitTurn(ctx, targetPath)
	if apiErr != nil {
		return nil, apiErr
	}
	defer pass()
	out, err := s.checkoutPR(ctx, in)
	if err != nil {
		return nil, gitRPCError(err)
	}
	if sid := strings.TrimSpace(in.SessionID); sid != "" && s.agent != nil && out.WorktreePath != "" {
		wt := out.WorktreePath
		br := out.Branch
		if _, _, err := s.agent.UpdateSessionWorkspace(sid, agentproto.SessionWorkspacePatch{
			WorktreePath: &wt,
			Branch:       &br,
		}); err != nil {
			return nil, mapAgentError(err)
		}
	}
	return out, nil
}

func (s *Server) handleFSGitAction(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitActionInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	in.Path = targetPath
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action != "generate_message" {
		pass, apiErr := takeGitTurn(ctx, targetPath)
		if apiErr != nil {
			return nil, apiErr
		}
		defer pass()
	}
	// A feature-branch commit runs git checkout -b, so it needs the same busy guard as a branch switch.
	if in.FeatureBranch && (action == "commit" || action == "commit_push") {
		if apiErr := s.assertCheckoutIdle(ctx, targetPath); apiErr != nil {
			return nil, apiErr
		}
	}
	out, err := GitAction(ctx, in, nil)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if s.agent != nil && (out.CommitSHA != "" || strings.Contains(action, "push") || action == "create_pr") {
		s.agent.LookForCode()
	}
	return out, nil
}

func gitRPCError(err error) *kongproto.APIError {
	if apiErr, ok := err.(*kongproto.APIError); ok {
		return apiErr
	}
	return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
}

func (s *Server) handleFSGitPRs(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitPullRequestsInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	out, err := GitPullRequests(ctx, targetPath)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if s.agent != nil && out.CurrentPR != nil && strings.EqualFold(out.CurrentPR.State, "MERGED") && strings.TrimSpace(out.CurrentPR.HeadRefName) != "" {
		go func(headBranch, dir string) {
			snap := s.agent.Index()
			for _, proj := range snap.Projects {
				if strings.TrimSpace(proj.RootPath) != "" && (filepath.Clean(proj.RootPath) == filepath.Clean(dir) || strings.HasPrefix(filepath.Clean(dir), filepath.Clean(proj.RootPath)+string(filepath.Separator))) {
					agentsvc.NewWorktreeCleanupService(s.agent).OnPRMerged(context.Background(), proj.ID, headBranch)
					break
				}
			}
		}(out.CurrentPR.HeadRefName, targetPath)
	}
	return out, nil
}

func (s *Server) handleFSMkdir(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSMkdirInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	if err := os.MkdirAll(targetPath, 0755); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return map[string]any{"path": targetPath, "created": true}, nil
}
