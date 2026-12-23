package chat

import (
	"context"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// WorkbenchSessionSwitcherArgs configures the session/draft switcher popover in docked workbench AI.
type WorkbenchSessionSwitcherArgs struct {
	Theme    *ui.Theme
	Pal      kit.Palette
	Tones    kit.AgentTones
	Tx       locales.Messages
	BlockID  string
	ServerID string
	RootPath string
	ProjID   string
	SessID   string
	Open     *bool
}

// RenderWorkbenchSessionSwitcher renders a session/draft switcher popover for a docked workbench AI pane.
func (a *Controller) RenderWorkbenchSessionSwitcher(c *ui.Context, anchor ui.Element, args WorkbenchSessionSwitcherArgs) {
	if a == nil || args.Open == nil || !*args.Open || !anchor.Valid() {
		return
	}
	p, tones, tx := args.Pal, args.Tones, args.Tx
	surf := a.Host.AgentSurfaces(args.Theme, p)
	blk := a.Host.EnsureLayout().Blocks[args.BlockID]
	if blk == nil {
		return
	}
	sid := kit.NormalizeServerID(args.ServerID)
	projID := strings.TrimSpace(args.ProjID)
	if projID == "" && strings.TrimSpace(args.RootPath) != "" && args.RootPath != "~" {
		if matched, ok := a.AgentMatchProjectByRoot(sid, args.RootPath); ok {
			projID = matched.ID
		}
	}

	var recent []agentproto.Session
	if projID != "" {
		for _, s := range a.AgentVisibleSessions() {
			if s.ArchivedAt != nil || s.IsHiddenChild() || s.ProjectID != projID {
				continue
			}
			recent = append(recent, s)
		}
	} else {
		for _, s := range a.AgentVisibleSessions() {
			if s.ArchivedAt != nil || s.IsHiddenChild() {
				continue
			}
			if sSID, _ := kit.SplitServerEntityID(s.ProjectID); kit.NormalizeServerID(sSID) == sid {
				recent = append(recent, s)
			}
		}
	}
	sort.SliceStable(recent, func(i, j int) bool {
		if recent[i].UpdatedAt != recent[j].UpdatedAt {
			return recent[i].UpdatedAt > recent[j].UpdatedAt
		}
		return recent[i].CreatedAt > recent[j].CreatedAt
	})
	if len(recent) > 12 {
		recent = recent[:12]
	}

	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key:              "wb-dock-sess-pop-" + args.BlockID,
		Open:             args.Open,
		Title:            tx.WorkbenchRecentSessionsHeading(),
		SheetBg:          surf.PopoverBg,
		BorderCol:        surf.PopoverBorder,
		DragHeaderHeight: 48,
	}, func(panel ui.Element, _ bool) {
		panel.Margin(4, 0, 0, 0).Width(264).Padding(5).Gap(2).Radius(11).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.24)).Children(func() {
			draftRow := ui.ButtonBase(c.Key("wb-sess-new-draft-"+args.BlockID)).
				FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).AlignItems(ui.Center).
				Label(tx.WorkbenchNewDraftChat())
			if args.SessID == "" {
				draftRow.Background(surf.RowSelected)
			} else if draftRow.Pressed() {
				draftRow.Background(p.Pressed)
			} else if kit.TouchHover(c, draftRow) {
				draftRow.Background(surf.RowHover)
			}
			draftRow.Children(func() {
				kit.NewTabIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.WorkbenchNewDraftChat()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Grow(1)
			})
			draftRow.OnClick(func() {
				*args.Open = false
				a.SwitchBlockSession(blk, "")
				a.State.EnsurePaneView(blk.ID).CompFocus.ComposerHandle.Focus()
				a.Host.InvalidateAllWindows()
			})

			ui.Text(c, tx.WorkbenchRecentSessionsHeading()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
				TextColor(tones.Tertiary).Padding(4, 8, 2, 8).SingleLine()

			if len(recent) == 0 {
				ui.Text(c, tx.WorkbenchNoMatchingSessions()).FontSize(kit.FontLabel).
					TextColor(tones.Secondary).Padding(6, 8).SingleLine().Ellipsis("…")
				return
			}

			ui.Scroll(c.Key("wb-sess-scroll-" + args.BlockID)).FillWidth().MaxHeight(260).Children(func() {
				ui.Column(c).FillWidth().Gap(1).Children(func() {
					for _, s := range recent {
						sess := s
						title := strings.TrimSpace(citation.PromptDisplayText(sess.Title))
						if title == "" {
							title = tx.AgentUntitledSession()
						}
						row := ui.ButtonBase(c.Key("wb-sess-item-"+args.BlockID+"-"+sess.ID)).
							FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).AlignItems(ui.Center).
							Label(title)
						if sess.ID == args.SessID {
							row.Background(surf.RowSelected)
						} else if row.Pressed() {
							row.Background(p.Pressed)
						} else if kit.TouchHover(c, row) {
							row.Background(surf.RowHover)
						}
						row.Children(func() {
							if sess.HasActiveWork() {
								ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Accent)
							}
							ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						row.OnClick(func() {
							*args.Open = false
							a.SwitchBlockSession(blk, sess.ID)
							a.State.EnsurePaneView(blk.ID).CompFocus.ComposerHandle.Focus()
							a.Host.InvalidateAllWindows()
						})
					}
				})
			})
		})
	})
}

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
