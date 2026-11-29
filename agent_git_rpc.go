package main

import (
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

type localGitTestOps struct {
	summary  func(ctx context.Context, root, baseRef string) (kongrpc.FSGitSummaryOutput, error)
	branches func(ctx context.Context, root string) (kongrpc.FSGitBranchesOutput, error)
	checkout func(ctx context.Context, in kongrpc.FSGitCheckoutInput) (kongrpc.FSGitCheckoutOutput, error)
	action   func(ctx context.Context, in kongrpc.FSGitActionInput) (kongrpc.FSGitActionOutput, error)
	diff     func(ctx context.Context, in kongrpc.FSGitDiffInput) (kongrpc.FSGitDiffOutput, error)
}

var testLocalGitOps *localGitTestOps

const (
	gitSummaryCacheTTL       = 5 * time.Second
	remoteGitSummaryCacheTTL = 30 * time.Second
)

func gitSummaryCacheKey(serverID, rootPath, baseRef string) string {
	sid := normalizeServerID(serverID)
	base := strings.TrimSpace(baseRef)
	if base == "" {
		base = "HEAD"
	}
	return qualifyServerEntityID(sid, filepath.Clean(rootPath)) + "::" + base
}

func (a *app) invalidateGitSummaryCache(serverID, rootPath string) {
	if a == nil || a.agent.statCaches.gitSummaryCache == nil {
		return
	}
	clean := strings.TrimSpace(rootPath)
	if clean == "" {
		clear(a.agent.statCaches.gitSummaryCache)
		return
	}
	prefix := qualifyServerEntityID(normalizeServerID(serverID), filepath.Clean(clean)) + "::"
	for k := range a.agent.statCaches.gitSummaryCache {
		if strings.HasPrefix(k, prefix) {
			delete(a.agent.statCaches.gitSummaryCache, k)
		}
	}
}

func (a *app) invalidateGitStateForRepo(serverID, rootPath string) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	clean := strings.TrimSpace(rootPath)
	if clean != "" && a.agent.statCaches.gitBranchCache != nil {
		delete(a.agent.statCaches.gitBranchCache, qualifyServerEntityID(sid, filepath.Clean(clean)))
	}
	a.invalidateGitSummaryCache(sid, clean)
	a.gitPanel().InvalidateRepo(sid, clean)
	a.invalidateAllWindows()
}

func (a *app) refreshGitStateAfterTurn(sessionID string) {
	if a == nil || sessionID == "" {
		return
	}
	sess, ok := a.agentFindSession(sessionID)
	if !ok {
		return
	}
	proj, hasProj := a.agentFindProject(sess.ProjectID)
	if !hasProj || strings.TrimSpace(proj.RootPath) == "" {
		return
	}
	sid, _ := splitServerEntityID(proj.ID)
	sid = normalizeServerID(sid)
	cleanRoot := filepath.Clean(proj.RootPath)

	a.invalidateGitSummaryCache(sid, cleanRoot)
	if a.agent.statCaches.gitBranchCache != nil {
		delete(a.agent.statCaches.gitBranchCache, qualifyServerEntityID(sid, cleanRoot))
	}

	// Only trigger network/subprocess refreshes when an open Changes panel or open Workspace popover watches this repo.
	a.gitPanel().InvalidateRepo(sid, cleanRoot)
	if a.layout != nil {
		for blockID, pv := range a.agent.panes {
			if pv == nil || (!pv.wsGitA.WorkspacePopoverOpen && !a.prefs.Interface.ThreadDetailsOpen) {
				continue
			}
			blk := a.layout.Blocks[blockID]
			if blk == nil {
				continue
			}
			bSID, bRoot, _, _ := a.wsCtrl().AgentBlockEffectiveServerAndRoot(blk)
			if bSID == sid && bRoot != "" && filepath.Clean(bRoot) == cleanRoot {
				a.agentGitSummaryForServer(bSID, bRoot, "HEAD", true)
			}
		}
	}
}

func (a *app) agentGitSummaryForServer(serverID, rootPath, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		return kongrpc.FSGitSummaryOutput{}, false, ""
	}
	sid := normalizeServerID(serverID)
	base := strings.TrimSpace(baseRef)
	if base == "" {
		base = "HEAD"
	}
	remoteFS := a.gwMgr().UsesGatewayFS(sid)
	if a.agent.statCaches.gitSummaryCache == nil {
		a.agent.statCaches.gitSummaryCache = make(map[string]*agentGitSummaryEntry)
	}
	key := gitSummaryCacheKey(sid, cleanRoot, base)
	entry := a.agent.statCaches.gitSummaryCache[key]
	now := time.Now()
	if !force && entry != nil {
		if !entry.nextCheckAt.IsZero() && now.Before(entry.nextCheckAt) {
			return entry.summary, entry.loading, entry.err
		}
		ttl := gitSummaryCacheTTL
		if remoteFS {
			ttl = remoteGitSummaryCacheTTL
		}
		if entry.nextCheckAt.IsZero() && !entry.checkedAt.IsZero() && now.Sub(entry.checkedAt) < ttl {
			return entry.summary, entry.loading, entry.err
		}
	}
	if !a.winLifecycle.runtimeReady && !remoteFS && !a.gwMgr().HasControlBackendFor(sid) && testLocalGitOps != nil && testLocalGitOps.summary != nil {
		out, err := testLocalGitOps.summary(context.Background(), cleanRoot, base)
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		a.agent.statCaches.gitSummaryCache[key] = &agentGitSummaryEntry{
			summary:     out,
			checkedAt:   now,
			nextCheckAt: now.Add(gitSummaryCacheTTL),
			err:         errMsg,
		}
		return out, false, errMsg
	}
	if !a.gwMgr().HasControlBackendFor(sid) {
		if entry != nil {
			return entry.summary, false, entry.err
		}
		return kongrpc.FSGitSummaryOutput{}, false, "host disconnected"
	}
	if entry == nil {
		entry = &agentGitSummaryEntry{}
		a.agent.statCaches.gitSummaryCache[key] = entry
	}
	if !entry.loading {
		entry.loading = true
		entry.gen++
		reqGen := entry.gen
		srvGen := a.gwMgr().ServerGenFor(sid)
		run := func() {
			timeout := 8 * time.Second
			if remoteFS {
				timeout = 12 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var out kongrpc.FSGitSummaryOutput
			var err error
			if a.gwMgr().HasControlBackendFor(sid) {
				_, err = a.gwMgr().CallServerNode(ctx, sid, "fs.git_summary", kongrpc.FSGitSummaryInput{Path: cleanRoot, BaseRef: base}, &out)
			} else {
				err = errors.New("host disconnected")
			}
			finish := func() {
				if remoteFS && a.gwMgr().ServerGenFor(sid) != srvGen {
					if cur := a.agent.statCaches.gitSummaryCache[key]; cur != nil && cur.gen == reqGen {
						cur.loading = false
					}
					return
				}
				cur := a.agent.statCaches.gitSummaryCache[key]
				if cur == nil {
					cur = &agentGitSummaryEntry{}
					a.agent.statCaches.gitSummaryCache[key] = cur
				}
				if cur.gen != 0 && cur.gen != reqGen {
					return
				}
				doneAt := time.Now()
				cur.loading = false
				cur.checkedAt = doneAt
				if err != nil {
					cur.err = err.Error()
					if remoteFS {
						cur.failCount++
						backoff := remoteGitSummaryCacheTTL
						for i := 1; i < cur.failCount && backoff < 5*time.Minute; i++ {
							backoff *= 2
						}
						if backoff > 5*time.Minute {
							backoff = 5 * time.Minute
						}
						cur.nextCheckAt = doneAt.Add(backoff)
					} else {
						cur.nextCheckAt = doneAt.Add(gitSummaryCacheTTL)
					}
				} else {
					cur.err = ""
					cur.failCount = 0
					cur.summary = out
					ttl := gitSummaryCacheTTL
					branchTTL := 5 * time.Second
					if remoteFS {
						ttl = remoteGitSummaryCacheTTL
						branchTTL = 60 * time.Second
					}
					cur.nextCheckAt = doneAt.Add(ttl)
					// Also keep the branch cache fresh whenever a summary finishes.
					if a.agent.statCaches.gitBranchCache == nil {
						a.agent.statCaches.gitBranchCache = make(map[string]*agentGitBranchEntry)
					}
					a.agent.statCaches.gitBranchCache[qualifyServerEntityID(sid, filepath.Clean(cleanRoot))] = &agentGitBranchEntry{
						branch:      out.Branch,
						isRepo:      out.IsRepo,
						checkedAt:   doneAt,
						nextCheckAt: doneAt.Add(branchTTL),
					}
				}
				a.invalidateAllWindows()
			}
			if a.winLifecycle.runtimeReady {
				mygo.RunOnMain(finish)
			} else {
				finish()
			}
		}
		if a.winLifecycle.runtimeReady {
			go run()
		} else {
			run()
		}
	}
	return entry.summary, entry.loading, entry.err
}

func (a *app) fetchGitBranchesForServer(serverID, rootPath string, done func(kongrpc.FSGitBranchesOutput, error)) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		if done != nil {
			done(kongrpc.FSGitBranchesOutput{}, errors.New("project directory is empty"))
		}
		return
	}
	sid := normalizeServerID(serverID)
	remoteFS := a.gwMgr().UsesGatewayFS(sid)
	if !a.winLifecycle.runtimeReady && !remoteFS && !a.gwMgr().HasControlBackendFor(sid) && testLocalGitOps != nil && testLocalGitOps.branches != nil {
		out, err := testLocalGitOps.branches(context.Background(), cleanRoot)
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out kongrpc.FSGitBranchesOutput
		var err error
		if a.gwMgr().HasControlBackendFor(sid) {
			_, err = a.gwMgr().CallServerNode(ctx, sid, "fs.git_branches", kongrpc.FSGitBranchesInput{Path: cleanRoot}, &out)
		} else {
			err = errors.New("host disconnected")
		}
		a.agentRunMain(func() {
			if remoteFS && a.gwMgr().ServerGenFor(sid) != srvGen {
				return
			}
			if done != nil {
				done(out, err)
			}
		})
	})
}

func (a *app) checkoutGitBranchForServer(serverID string, in kongrpc.FSGitCheckoutInput, done func(kongrpc.FSGitCheckoutOutput, error)) {
	sid := normalizeServerID(serverID)
	remoteFS := a.gwMgr().UsesGatewayFS(sid)
	if !a.winLifecycle.runtimeReady && !remoteFS && !a.gwMgr().HasControlBackendFor(sid) && testLocalGitOps != nil && testLocalGitOps.checkout != nil {
		out, err := testLocalGitOps.checkout(context.Background(), in)
		if err == nil {
			a.invalidateGitStateForRepo(sid, in.Path)
		}
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()
		var out kongrpc.FSGitCheckoutOutput
		var err error
		if a.gwMgr().HasControlBackendFor(sid) {
			_, err = a.gwMgr().CallServerNode(ctx, sid, "fs.git_checkout", in, &out)
		} else {
			err = errors.New("host disconnected")
		}
		a.agentRunMain(func() {
			if remoteFS && a.gwMgr().ServerGenFor(sid) != srvGen {
				return
			}
			if err == nil {
				a.invalidateGitStateForRepo(sid, in.Path)
			}
			if done != nil {
				done(out, err)
			}
		})
	})
}

func (a *app) execGitActionForServer(serverID string, in kongrpc.FSGitActionInput, done func(kongrpc.FSGitActionOutput, error)) {
	sid := normalizeServerID(serverID)
	remoteFS := a.gwMgr().UsesGatewayFS(sid)
	shouldInvalidate := in.Action != "generate_message"
	if !a.winLifecycle.runtimeReady && !remoteFS && !a.gwMgr().HasControlBackendFor(sid) && testLocalGitOps != nil && testLocalGitOps.action != nil {
		out, err := testLocalGitOps.action(context.Background(), in)
		if err == nil && shouldInvalidate {
			a.invalidateGitStateForRepo(sid, in.Path)
		}
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
		defer cancel()
		var out kongrpc.FSGitActionOutput
		var err error
		if a.gwMgr().HasControlBackendFor(sid) {
			_, err = a.gwMgr().CallServerNode(ctx, sid, "fs.git_action", in, &out)
		} else {
			err = errors.New("host disconnected")
		}
		a.agentRunMain(func() {
			if remoteFS && a.gwMgr().ServerGenFor(sid) != srvGen {
				return
			}
			if err == nil && shouldInvalidate {
				a.invalidateGitStateForRepo(sid, in.Path)
			}
			if done != nil {
				done(out, err)
			}
		})
	})
}

func (a *app) fetchGitDiffForServer(serverID string, in kongrpc.FSGitDiffInput, done func(kongrpc.FSGitDiffOutput, error)) {
	sid := normalizeServerID(serverID)
	remoteFS := a.gwMgr().UsesGatewayFS(sid)
	if !a.winLifecycle.runtimeReady && !remoteFS && !a.gwMgr().HasControlBackendFor(sid) && testLocalGitOps != nil && testLocalGitOps.diff != nil {
		out, err := testLocalGitOps.diff(context.Background(), in)
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out kongrpc.FSGitDiffOutput
		var err error
		if a.gwMgr().HasControlBackendFor(sid) {
			_, err = a.gwMgr().CallServerNode(ctx, sid, "fs.git_diff", in, &out)
		} else {
			err = errors.New("host disconnected")
		}
		a.agentRunMain(func() {
			if remoteFS && a.gwMgr().ServerGenFor(sid) != srvGen {
				return
			}
			if done != nil {
				done(out, err)
			}
		})
	})
}

func (a *app) toastGitActionSuccess(out kongrpc.FSGitActionOutput, tx locales.Messages) {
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
	a.shell().QueueToast("success", title, body)
}
