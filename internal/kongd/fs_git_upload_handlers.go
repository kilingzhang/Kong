//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

func (s *Server) handleFSGitInfo(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitInfoInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, err := resolveFSPath(in.Path)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
	topRaw, _, err := runBoundedGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return kongrpc.FSGitInfoOutput{IsRepo: false}, nil
	}
	root := strings.TrimSpace(string(topRaw))
	if root == "" {
		return kongrpc.FSGitInfoOutput{IsRepo: false}, nil
	}
	porcelain, _, err := runBoundedGit(ctx, root, "status", "--porcelain=v1", "-b", "-uall")
	if err != nil {
		return kongrpc.FSGitInfoOutput{IsRepo: true, Root: root}, nil
	}
	branch, files := parseGitStatusPorcelain(string(porcelain))
	return kongrpc.FSGitInfoOutput{
		IsRepo: true,
		Root:   root,
		Branch: branch,
		Files:  files,
	}, nil
}

func (s *Server) handleFSGitDiff(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitDiffInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, err := resolveFSPath(in.Path)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	in.Path = targetPath
	out, err := GitDiff(ctx, in)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return out, nil
}

func (s *Server) handleFSGitSummary(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitSummaryInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, err := resolveFSPath(in.Path)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	out, err := GitSummary(ctx, targetPath, in.BaseRef)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return out, nil
}

func (s *Server) handleFSGitBranches(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitBranchesInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, err := resolveFSPath(in.Path)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	out, err := GitBranches(ctx, targetPath)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return out, nil
}

func (s *Server) handleFSGitCheckoutPR(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitCheckoutPRInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.PRRef) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path and pr_ref are required")
	}
	targetPath, _, err := resolveFSPath(in.Path)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if sid := strings.TrimSpace(in.SessionID); sid != "" && s.agent != nil {
		if sess, _, ok := s.agent.FindSession(sid); ok && sess.HasActiveWork() {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "cannot switch session to PR worktree while a turn is running")
		}
	}
	if !in.CreateWorktree {
		if apiErr := s.assertCheckoutIdle(ctx, targetPath); apiErr != nil {
			return nil, apiErr
		}
	} else if prNum, ok := pathfmt.ParsePRReference(in.PRRef); ok {
		if root, _, isRepo := findGitRepoRoot(ctx, targetPath); isRepo {
			if existingWT := mapWorktreesByBranch(ctx, root)[fmt.Sprintf("pr/%d", prNum)]; existingWT != "" {
				if apiErr := s.assertCheckoutIdle(ctx, existingWT); apiErr != nil {
					return nil, apiErr
				}
			}
		}
	}
	in.Path = targetPath
	var wtMgr agentsvc.WorktreeManager
	if s.agent != nil {
		wtMgr = s.agent.Worktrees()
	}
	out, err := GitCheckoutPR(ctx, in, wtMgr)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if sid := strings.TrimSpace(in.SessionID); sid != "" && s.agent != nil && out.WorktreePath != "" {
		wt := out.WorktreePath
		br := out.Branch
		_, _, _ = s.agent.UpdateSessionWorkspace(sid, agentproto.SessionWorkspacePatch{
			WorktreePath: &wt,
			Branch:       &br,
		})
	}
	return out, nil
}

func (s *Server) handleFSGitAction(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitActionInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, err := resolveFSPath(in.Path)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	in.Path = targetPath
	out, err := GitAction(ctx, in, nil)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return out, nil
}

func (s *Server) handleFSGitPRs(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitPullRequestsInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, err := resolveFSPath(in.Path)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	out, err := GitPullRequests(ctx, targetPath)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if s.agent != nil && out.CurrentPR != nil && strings.EqualFold(out.CurrentPR.State, "MERGED") && strings.TrimSpace(out.CurrentPR.HeadRefName) != "" {
		go func(headBranch, dir string) {
			snap := s.agent.Index()
			for _, p := range snap.Projects {
				if strings.TrimSpace(p.RootPath) != "" && (filepath.Clean(p.RootPath) == filepath.Clean(dir) || strings.HasPrefix(filepath.Clean(dir), filepath.Clean(p.RootPath)+string(filepath.Separator))) {
					agentsvc.NewWorktreeCleanupService(s.agent).OnPRMerged(context.Background(), p.ID, headBranch)
					break
				}
			}
		}(out.CurrentPR.HeadRefName, targetPath)
	}
	return out, nil
}

func (s *Server) handleFSUploadAttachment(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSUploadAttachmentInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid fs.upload_attachment payload")
	}
	if in.Offset < 0 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "offset must be >= 0")
	}
	rawBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.DataB64))
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid base64 data")
	}
	if len(rawBytes) > kongrpc.MaxUploadChunkBytes {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeTooLarge, 413, fmt.Sprintf("chunk exceeds %d bytes", kongrpc.MaxUploadChunkBytes))
	}
	if in.Offset+int64(len(rawBytes)) > kongrpc.MaxUploadTotalBytes {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeTooLarge, 413, fmt.Sprintf("attachment exceeds %d MiB limit", kongrpc.MaxUploadTotalBytes>>20))
	}

	uploadID := strings.TrimSpace(in.UploadID)
	if uploadID == "" {
		if in.Offset != 0 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "upload_id is required when offset > 0")
		}
		uploadID = time.Now().UTC().Format("20060102") + randomHex(12)
	} else if !isHexUploadID(uploadID) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid upload_id")
	}

	dayBucket := uploadID[:8]
	uploadsDir := filepath.Join(s.cfg.StateDir, "uploads", dayBucket)
	if err := os.MkdirAll(uploadsDir, 0700); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	safeName := sanitizeUploadFilename(in.Filename)
	dstPath := filepath.Join(uploadsDir, uploadID+"-"+safeName)

	var f *os.File
	if in.Offset == 0 {
		f, err = os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	} else {
		st, stErr := os.Stat(dstPath)
		if stErr != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "upload session not found")
		}
		if st.Size() != in.Offset {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, fmt.Sprintf("offset mismatch: expected %d, got %d", st.Size(), in.Offset))
		}
		f, err = os.OpenFile(dstPath, os.O_APPEND|os.O_WRONLY, 0600)
	}
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	_, writeErr := f.Write(rawBytes)
	closeErr := f.Close()
	if writeErr != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, writeErr.Error())
	}
	if closeErr != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, closeErr.Error())
	}

	totalSize := in.Offset + int64(len(rawBytes))
	return kongrpc.FSUploadAttachmentOutput{
		UploadID:  uploadID,
		Path:      dstPath,
		Size:      totalSize,
		Completed: in.EOF,
	}, nil
}

func (s *Server) handleFSMkdir(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSMkdirInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, err := resolveFSPath(in.Path)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := os.MkdirAll(targetPath, 0755); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return map[string]any{"path": targetPath, "created": true}, nil
}
