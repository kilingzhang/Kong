package chat

import (
	"context"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// registerWorkbenchProjectAndSubmit has the folder of a workbench be a project, and
// begins a chat in it.
func (a *Controller) registerWorkbenchProjectAndSubmit(blk *kit.UIBlock, pv *PaneView, req AgentTurnSubmitRequest) {
	if a == nil || blk == nil || pv == nil {
		return
	}
	sid := kit.NormalizeServerID(kit.ServerIDForBlock(blk))
	rawRoot := strings.TrimSpace(blk.ExplorerRoot)
	if rawRoot == "" {
		rawRoot = "~"
	}
	gen := a.gwMgr.ServerGenFor(sid)
	wbKey := blk.WorkbenchKey

	pv.Creating.CreatingSession = true
	pv.Creating.CreatingModel = req.Model
	pv.Creating.CreatingEffort = req.Effort
	pv.Creating.CreatingSandbox = req.SandboxMode
	a.Host.InvalidateAllWindows()

	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		resolvedRoot := rawRoot
		if resolvedRoot == "~" {
			var fsOut kongrpc.FSListOutput
			if fsErr := a.gwMgr.CallServerNode(ctx, sid, "fs.list", kongrpc.FSListInput{Path: "~"}, &fsOut); fsErr == nil && strings.TrimSpace(fsOut.Path) != "" {
				resolvedRoot = strings.TrimSpace(fsOut.Path)
			}
		}
		cleanRoot := kit.CleanWorkbenchRoot(sid, resolvedRoot)
		name := kit.RemotePathBase(cleanRoot)
		if name == "" || name == "." || name == "/" {
			name = cleanRoot
		}
		var out struct {
			Project agentproto.Project        `json:"project"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.project.add", map[string]any{
			"name":      name,
			"root_path": cleanRoot,
		}, &out)
		a.AgentRunMain(func() {
			pv.Creating.CreatingSession = false
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil || out.Project.ID == "" {
				origPrompt := a.Host.Translation().UserOriginalPromptForSent("", req.BlockID, req.Prompt)
				RestoreAgentFailedDraft(pv, origPrompt, req.Attachments, req.Media, req.Skills, req.Mentions)
				if err != nil {
					a.Host.QueueErrorToast(err)
				}
				a.Host.InvalidateAllWindows()
				return
			}
			if sid == gateway.LocalServerID {
				a.gwMgr.RecordLocalMutationAgentIndex(out.Index)
			} else {
				a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			}
			addedProj := out.Project
			if _, ok := a.AgentFindProject(addedProj.ID); !ok {
				if matched, mOk := a.AgentMatchProjectByRoot(sid, cleanRoot); mOk {
					addedProj = matched
				} else if sid == gateway.LocalServerID {
					a.gw.Mu.Lock()
					a.gw.LocalAgentIndex.Projects = gateway.UpsertAgentProject(a.gw.LocalAgentIndex.Projects, addedProj)
					a.gw.Mu.Unlock()
					a.gwMgr.RebuildMergedAgentIndex()
				}
			}
			blk.ProjectID = addedProj.ID
			blk.ExplorerRoot = addedProj.RootPath
			a.Host.SyncWorkbenchProjectID(wbKey, addedProj.ID)
			req.ProjectID = addedProj.ID
			a.CreateAndSubmitAgentTurn(req)
		})
	})
}
