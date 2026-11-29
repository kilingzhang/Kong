package chat

import (
	"kong/internal/ui/kit"
	"kong/internal/pathfmt"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/kongrpc"
	"kong/locales"
)

type LocalGitTestOps struct {
	Summary  func(ctx context.Context, root, baseRef string) (kongrpc.FSGitSummaryOutput, error)
	Branches func(ctx context.Context, root string) (kongrpc.FSGitBranchesOutput, error)
	Checkout func(ctx context.Context, in kongrpc.FSGitCheckoutInput) (kongrpc.FSGitCheckoutOutput, error)
	Action   func(ctx context.Context, in kongrpc.FSGitActionInput) (kongrpc.FSGitActionOutput, error)
	Diff     func(ctx context.Context, in kongrpc.FSGitDiffInput) (kongrpc.FSGitDiffOutput, error)
}

var TestLocalGitOps *LocalGitTestOps

const (
	gitSummaryCacheTTL       = 5 * time.Second
	remoteGitSummaryCacheTTL = 30 * time.Second
)

func GitSummaryCacheKey(serverID, rootPath, baseRef string) string {
	sid := pathfmt.NormalizeServerID(serverID)
	base := strings.TrimSpace(baseRef)
	if base == "" {
		base = "HEAD"
	}
	return kit.QualifyServerEntityID(sid, filepath.Clean(rootPath)) + "::" + base
}

func (a *Controller) invalidateGitSummaryCache(serverID, rootPath string) {
	if a == nil || a.State.StatCaches.GitSummaryCache == nil {
		return
	}
	clean := strings.TrimSpace(rootPath)
	if clean == "" {
		clear(a.State.StatCaches.GitSummaryCache)
		return
	}
	prefix := kit.QualifyServerEntityID(pathfmt.NormalizeServerID(serverID), filepath.Clean(clean)) + "::"
	for k := range a.State.StatCaches.GitSummaryCache {
		if strings.HasPrefix(k, prefix) {
			delete(a.State.StatCaches.GitSummaryCache, k)
		}
	}
}

func (a *Controller) InvalidateGitStateForRepo(serverID, rootPath string) {
	if a == nil {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	clean := strings.TrimSpace(rootPath)
	if clean != "" && a.State.StatCaches.GitBranchCache != nil {
		delete(a.State.StatCaches.GitBranchCache, kit.QualifyServerEntityID(sid, filepath.Clean(clean)))
	}
	a.invalidateGitSummaryCache(sid, clean)
	a.Host.GitPanel().InvalidateRepo(sid, clean)
	a.Host.InvalidateAllWindows()
}

func (a *Controller) refreshGitStateAfterTurn(sessionID string) {
	if a == nil || sessionID == "" {
		return
	}
	sess, ok := a.AgentFindSession(sessionID)
	if !ok {
		return
	}
	proj, hasProj := a.AgentFindProject(sess.ProjectID)
	if !hasProj || strings.TrimSpace(proj.RootPath) == "" {
		return
	}
	sid, _ := kit.SplitServerEntityID(proj.ID)
	sid = pathfmt.NormalizeServerID(sid)
	cleanRoot := filepath.Clean(proj.RootPath)

	a.invalidateGitSummaryCache(sid, cleanRoot)
	if a.State.StatCaches.GitBranchCache != nil {
		delete(a.State.StatCaches.GitBranchCache, kit.QualifyServerEntityID(sid, cleanRoot))
	}

	// Only trigger network/subprocess refreshes when an open Changes panel or open Workspace popover watches this repo.
	a.Host.GitPanel().InvalidateRepo(sid, cleanRoot)
	if a.Host.WorkspaceLayout() != nil {
		for blockID := range a.State.Panes {
			if !a.Host.TDPopoverOpen(blockID) && !a.prefs.Interface.ThreadDetailsOpen {
				continue
			}
			blk := a.Host.WorkspaceLayout().Blocks[blockID]
			if blk == nil {
				continue
			}
			bSID, bRoot, _, _ := a.Host.AgentBlockEffectiveServerAndRoot(blk)
			if bSID == sid && bRoot != "" && filepath.Clean(bRoot) == cleanRoot {
				a.AgentGitSummaryForServer(bSID, bRoot, "HEAD", true)
			}
		}
	}
}

func (a *Controller) AgentGitSummaryForServer(serverID, rootPath, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		return kongrpc.FSGitSummaryOutput{}, false, ""
	}
	sid := pathfmt.NormalizeServerID(serverID)
	base := strings.TrimSpace(baseRef)
	if base == "" {
		base = "HEAD"
	}
	remoteFS := a.gwMgr.UsesGatewayFS(sid)
	if a.State.StatCaches.GitSummaryCache == nil {
		a.State.StatCaches.GitSummaryCache = make(map[string]*agentGitSummaryEntry)
	}
	key := GitSummaryCacheKey(sid, cleanRoot, base)
	entry := a.State.StatCaches.GitSummaryCache[key]
	now := time.Now()
	if !force && entry != nil {
		if !entry.NextCheckAt.IsZero() && now.Before(entry.NextCheckAt) {
			return entry.Summary, entry.loading, entry.Err
		}
		ttl := gitSummaryCacheTTL
		if remoteFS {
			ttl = remoteGitSummaryCacheTTL
		}
		if entry.NextCheckAt.IsZero() && !entry.CheckedAt.IsZero() && now.Sub(entry.CheckedAt) < ttl {
			return entry.Summary, entry.loading, entry.Err
		}
	}
	if !a.Host.RuntimeReady() && !remoteFS && !a.gwMgr.HasControlBackendFor(sid) && TestLocalGitOps != nil && TestLocalGitOps.Summary != nil {
		out, err := TestLocalGitOps.Summary(context.Background(), cleanRoot, base)
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		a.State.StatCaches.GitSummaryCache[key] = &agentGitSummaryEntry{
			Summary:     out,
			CheckedAt:   now,
			NextCheckAt: now.Add(gitSummaryCacheTTL),
			Err:         errMsg,
		}
		return out, false, errMsg
	}
	if !a.gwMgr.HasControlBackendFor(sid) {
		if entry != nil {
			return entry.Summary, false, entry.Err
		}
		return kongrpc.FSGitSummaryOutput{}, false, "host disconnected"
	}
	if entry == nil {
		entry = &agentGitSummaryEntry{}
		a.State.StatCaches.GitSummaryCache[key] = entry
	}
	if !entry.loading {
		entry.loading = true
		entry.gen++
		reqGen := entry.gen
		srvGen := a.gwMgr.ServerGenFor(sid)
		run := func() {
			timeout := 8 * time.Second
			if remoteFS {
				timeout = 12 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var out kongrpc.FSGitSummaryOutput
			var err error
			if a.gwMgr.HasControlBackendFor(sid) {
				_, err = a.gwMgr.CallServerNode(ctx, sid, "fs.git_summary", kongrpc.FSGitSummaryInput{Path: cleanRoot, BaseRef: base}, &out)
			} else {
				err = errors.New("host disconnected")
			}
			finish := func() {
				if remoteFS && a.gwMgr.ServerGenFor(sid) != srvGen {
					if cur := a.State.StatCaches.GitSummaryCache[key]; cur != nil && cur.gen == reqGen {
						cur.loading = false
					}
					return
				}
				cur := a.State.StatCaches.GitSummaryCache[key]
				if cur == nil {
					cur = &agentGitSummaryEntry{}
					a.State.StatCaches.GitSummaryCache[key] = cur
				}
				if cur.gen != 0 && cur.gen != reqGen {
					return
				}
				doneAt := time.Now()
				cur.loading = false
				cur.CheckedAt = doneAt
				if err != nil {
					cur.Err = err.Error()
					if remoteFS {
						cur.FailCount++
						backoff := remoteGitSummaryCacheTTL
						for i := 1; i < cur.FailCount && backoff < 5*time.Minute; i++ {
							backoff *= 2
						}
						if backoff > 5*time.Minute {
							backoff = 5 * time.Minute
						}
						cur.NextCheckAt = doneAt.Add(backoff)
					} else {
						cur.NextCheckAt = doneAt.Add(gitSummaryCacheTTL)
					}
				} else {
					cur.Err = ""
					cur.FailCount = 0
					cur.Summary = out
					ttl := gitSummaryCacheTTL
					branchTTL := 5 * time.Second
					if remoteFS {
						ttl = remoteGitSummaryCacheTTL
						branchTTL = 60 * time.Second
					}
					cur.NextCheckAt = doneAt.Add(ttl)
					// Also keep the branch cache fresh whenever a summary finishes.
					if a.State.StatCaches.GitBranchCache == nil {
						a.State.StatCaches.GitBranchCache = make(map[string]*AgentGitBranchEntry)
					}
					a.State.StatCaches.GitBranchCache[kit.QualifyServerEntityID(sid, filepath.Clean(cleanRoot))] = &AgentGitBranchEntry{
						Branch:      out.Branch,
						IsRepo:      out.IsRepo,
						CheckedAt:   doneAt,
						NextCheckAt: doneAt.Add(branchTTL),
					}
				}
				a.Host.InvalidateAllWindows()
			}
			if a.Host.RuntimeReady() {
				mygo.RunOnMain(finish)
			} else {
				finish()
			}
		}
		if a.Host.RuntimeReady() {
			go run()
		} else {
			run()
		}
	}
	return entry.Summary, entry.loading, entry.Err
}

func (a *Controller) FetchGitBranchesForServer(serverID, rootPath string, done func(kongrpc.FSGitBranchesOutput, error)) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		if done != nil {
			done(kongrpc.FSGitBranchesOutput{}, errors.New("project directory is empty"))
		}
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	remoteFS := a.gwMgr.UsesGatewayFS(sid)
	if !a.Host.RuntimeReady() && !remoteFS && !a.gwMgr.HasControlBackendFor(sid) && TestLocalGitOps != nil && TestLocalGitOps.Branches != nil {
		out, err := TestLocalGitOps.Branches(context.Background(), cleanRoot)
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out kongrpc.FSGitBranchesOutput
		var err error
		if a.gwMgr.HasControlBackendFor(sid) {
			_, err = a.gwMgr.CallServerNode(ctx, sid, "fs.git_branches", kongrpc.FSGitBranchesInput{Path: cleanRoot}, &out)
		} else {
			err = errors.New("host disconnected")
		}
		a.AgentRunMain(func() {
			if remoteFS && a.gwMgr.ServerGenFor(sid) != srvGen {
				return
			}
			if done != nil {
				done(out, err)
			}
		})
	})
}

func (a *Controller) CheckoutGitBranchForServer(serverID string, in kongrpc.FSGitCheckoutInput, done func(kongrpc.FSGitCheckoutOutput, error)) {
	sid := pathfmt.NormalizeServerID(serverID)
	remoteFS := a.gwMgr.UsesGatewayFS(sid)
	if !a.Host.RuntimeReady() && !remoteFS && !a.gwMgr.HasControlBackendFor(sid) && TestLocalGitOps != nil && TestLocalGitOps.Checkout != nil {
		out, err := TestLocalGitOps.Checkout(context.Background(), in)
		if err == nil {
			a.InvalidateGitStateForRepo(sid, in.Path)
		}
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()
		var out kongrpc.FSGitCheckoutOutput
		var err error
		if a.gwMgr.HasControlBackendFor(sid) {
			_, err = a.gwMgr.CallServerNode(ctx, sid, "fs.git_checkout", in, &out)
		} else {
			err = errors.New("host disconnected")
		}
		a.AgentRunMain(func() {
			if remoteFS && a.gwMgr.ServerGenFor(sid) != srvGen {
				return
			}
			if err == nil {
				a.InvalidateGitStateForRepo(sid, in.Path)
			}
			if done != nil {
				done(out, err)
			}
		})
	})
}

func (a *Controller) ExecGitActionForServer(serverID string, in kongrpc.FSGitActionInput, done func(kongrpc.FSGitActionOutput, error)) {
	sid := pathfmt.NormalizeServerID(serverID)
	remoteFS := a.gwMgr.UsesGatewayFS(sid)
	shouldInvalidate := in.Action != "generate_message"
	if !a.Host.RuntimeReady() && !remoteFS && !a.gwMgr.HasControlBackendFor(sid) && TestLocalGitOps != nil && TestLocalGitOps.Action != nil {
		out, err := TestLocalGitOps.Action(context.Background(), in)
		if err == nil && shouldInvalidate {
			a.InvalidateGitStateForRepo(sid, in.Path)
		}
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
		defer cancel()
		var out kongrpc.FSGitActionOutput
		var err error
		if a.gwMgr.HasControlBackendFor(sid) {
			_, err = a.gwMgr.CallServerNode(ctx, sid, "fs.git_action", in, &out)
		} else {
			err = errors.New("host disconnected")
		}
		a.AgentRunMain(func() {
			if remoteFS && a.gwMgr.ServerGenFor(sid) != srvGen {
				return
			}
			if err == nil && shouldInvalidate {
				a.InvalidateGitStateForRepo(sid, in.Path)
			}
			if done != nil {
				done(out, err)
			}
		})
	})
}

func (a *Controller) FetchGitDiffForServer(serverID string, in kongrpc.FSGitDiffInput, done func(kongrpc.FSGitDiffOutput, error)) {
	sid := pathfmt.NormalizeServerID(serverID)
	remoteFS := a.gwMgr.UsesGatewayFS(sid)
	if !a.Host.RuntimeReady() && !remoteFS && !a.gwMgr.HasControlBackendFor(sid) && TestLocalGitOps != nil && TestLocalGitOps.Diff != nil {
		out, err := TestLocalGitOps.Diff(context.Background(), in)
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out kongrpc.FSGitDiffOutput
		var err error
		if a.gwMgr.HasControlBackendFor(sid) {
			_, err = a.gwMgr.CallServerNode(ctx, sid, "fs.git_diff", in, &out)
		} else {
			err = errors.New("host disconnected")
		}
		a.AgentRunMain(func() {
			if remoteFS && a.gwMgr.ServerGenFor(sid) != srvGen {
				return
			}
			if done != nil {
				done(out, err)
			}
		})
	})
}

func (a *Controller) ToastGitActionSuccess(out kongrpc.FSGitActionOutput, tx locales.Messages) {
	if a == nil {
		return
	}
	title := tx.WorkspaceGitActionDoneTitle()
	body := out.Summary
	if out.PRURL != "" {
		title = tx.WorkspaceGitPRCreatedTitle()
		body = out.PRURL
	} else if out.CommitSHA != "" && out.Action == "commit" {
		title = tx.WorkspaceGitCommittedTitle(out.CommitSHA)
		body = out.Branch
	} else if out.Action == "commit_push" {
		title = tx.WorkspaceGitCommittedPushedTitle()
		if out.CommitSHA != "" {
			body = fmt.Sprintf("%s · %s", out.CommitSHA, out.Branch)
		}
	} else if out.Action == "push" {
		title = tx.WorkspaceGitPushedTitle()
		body = out.Branch
	} else if out.Action == "pull" {
		title = tx.WorkspaceGitPulledTitle()
		body = out.Branch
	} else if out.Action == "fetch" {
		title = tx.WorkspaceGitFetchedTitle()
		body = out.Branch
	}
	a.Host.QueueToast("success", title, body)
}
