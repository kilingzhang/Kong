package threaddetails

import (
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
	"kong/locales"
)

type branchListData struct {
	qTrim        string
	exactLocal   bool
	localList    []kongrpc.FSGitBranchItem
	remoteList   []kongrpc.FSGitBranchItem
	hasAnyRemote bool
}

func collectBranchLists(branches []kongrpc.FSGitBranchItem, query string) branchListData {
	qTrim := strings.TrimSpace(query)
	ql := strings.ToLower(qTrim)
	out := branchListData{qTrim: qTrim}
	for _, br := range branches {
		if br.Remote {
			out.hasAnyRemote = true
		}
		if !br.Remote && strings.EqualFold(br.Name, qTrim) {
			out.exactLocal = true
		}
		if ql != "" && !strings.Contains(strings.ToLower(br.Name), ql) {
			continue
		}
		if br.Remote {
			out.remoteList = append(out.remoteList, br)
		} else {
			out.localList = append(out.localList, br)
		}
	}
	return out
}

func (ctrl *Controller) renderBranchPickerHeader(
	args ctrlArgs, lists func() branchListData, doCheckout func(string, bool, string),
) {
	live.View(func() {
		t := args.t
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		sid := args.sid
		root := live.Of(args.root)
		sum := live.Of(args.sum)
		inBox := ui.Row().Key("ws-branch-search-box-"+blk().ID).Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(8), s.Align(s.Center), s.Gap(6))
		kit.AgentTrayFieldSurface(inBox, t.Dark, p, tones)
		inBox.Children(func() {
			kit.SearchIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
			in := kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &st.Branch.BranchQuery })))
			in.
				Placeholder(tx.TdBranchSearchRefs()).Key("ws-branch-search-in-"+blk().ID).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary)).Label(tx.WorkspaceBranchesTitle())
			in.AutoFocus()
			inBox.Style(s.When(in.Focused, s.BorderWidth(1), s.BorderColor(surf.ComposerFocusEdge)))
			in.OnSubmit(func() {
				if lists().qTrim == "" {
					return
				}
				for _, br := range st.Branch.Branches {
					if !br.Remote && strings.EqualFold(br.Name, lists().qTrim) {
						doCheckout(br.Name, false, "")
						return
					}
				}
				if len(lists().localList) > 0 {
					doCheckout(lists().localList[0].Name, false, "")
					return
				}
				if len(lists().remoteList) > 0 {
					br := lists().remoteList[0]
					doCheckout(strings.TrimPrefix(br.Name, "origin/"), true, br.Name)
					return
				}
				if !strings.Contains(lists().qTrim, " ") {
					startPt := ""
					if st.MenusB.StartFromRemote && sum().DefaultBranch != "" {
						startPt = "origin/" + sum().DefaultBranch
					}
					doCheckout(lists().qTrim, true, startPt)
				}
			})
		})

		live.Show(func() bool { return st.Branch.BranchesErr != "" }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(5, 8), s.Radius(7), s.Gap(6), s.Align(s.Center), s.Background(p.DangerContainer.Alpha(0.75))).Children(func() {
				kit.StatusErrorIcon.StandardView(p.Danger).Style(s.NoShrink(true))
				ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(st.Branch.BranchesErr) })).Style(s.FontSize(kit.FontCaption), s.TextColor(p.DangerOnContainer), s.Grow(1), s.MinWidth(0)).Selectable()
			})
		})
		live.Show(func() bool { return lists().qTrim != "" }, func() {
			live.View(func() {
				if prNum, ok := live.Pair(func() (int, bool) { return pathfmt.ParsePRReference(lists().qTrim) }); ok {
					prLbl := tx.WtBranchCheckoutPRFmt(strconv.Itoa(prNum))
					prBtn := ui.ButtonBase().Key("ws-branch-pr-"+blk().ID).
						Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(7), s.Gap(8), s.Align(s.Center)).
						Label(prLbl).Disabled(live.Of(func() bool { return st.Branch.CheckoutBusy }))
					prBtn.Style(s.Hover(s.Background(surf.RowHover)))
					prBtn.Children(func() {
						kit.AgentBranchIcon.StandardView(p.Accent).Style(s.NoShrink(true))
						ui.Text(prLbl).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1))
					})
					prBtn.OnClick(func() {
						st.CloseAllMenus()
						ctrl.host.CheckoutPRInWorktree(blk().ID, sid, root(), blk().ProjectID, blk().SessionID, lists().qTrim)
					})
				}
			})
		})
		live.Show(func() bool {
			return lists().qTrim != "" && !lists().exactLocal && !strings.Contains(lists().qTrim, " ")
		}, func() {
			createLbl := live.Of(func() string { return tx.WorkspaceCreateBranch(lists().qTrim) })
			createBtn := ui.ButtonBase().Key("ws-branch-create-"+blk().ID).
				Style(s.Width(s.Fill), s.Height(29), s.Padding(0, 8), s.Radius(7), s.Gap(8), s.Align(s.Center)).
				Label(createLbl).Disabled(live.Of(func() bool { return st.Branch.CheckoutBusy }))
			createBtn.Style(s.Hover(s.Background(surf.RowHover)))
			createBtn.Children(func() {
				kit.NewTabIcon.StandardView(p.Accent).Style(s.NoShrink(true))
				ui.Text(createLbl).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1))
			})
			createBtn.OnClick(func() {
				startPt := ""
				if st.MenusB.StartFromRemote && sum().DefaultBranch != "" {
					startPt = "origin/" + sum().DefaultBranch
				}
				doCheckout(lists().qTrim, true, startPt)
			})
		})
	})
}

// branchRow is a row of the list of branches: a branch, or the title over some.
type branchRow struct {
	title string
	kongrpc.FSGitBranchItem
}

func (r branchRow) key() string {
	if r.Remote {
		return "remote " + r.title + r.Name
	}
	return "local " + r.title + r.Name
}

func (l branchListData) rows(tx locales.Messages) []branchRow {
	var rows []branchRow
	add := func(title string, remote bool, branches []kongrpc.FSGitBranchItem) {
		if len(branches) == 0 {
			return
		}
		rows = append(rows, branchRow{title: title, FSGitBranchItem: kongrpc.FSGitBranchItem{Remote: remote}})
		for _, br := range branches {
			rows = append(rows, branchRow{FSGitBranchItem: br})
		}
	}
	add(tx.TdBranchLocalSection(), false, l.localList)
	add(tx.TdBranchRemoteSection(), true, l.remoteList)
	return rows
}

func (ctrl *Controller) renderBranchChoice(args ctrlArgs, br branchRow, doCheckout func(string, bool, string)) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	if br.title != "" {
		top := float32(3)
		if br.Remote {
			top = 5
		}
		ui.Text(br.title).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.Padding(top, 8, 1, 8))
		return
	}
	badge := func(label string, ground, color s.Color) {
		ui.Box().Style(s.Padding(1, 5), s.Radius(4), s.Background(ground)).Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontMicro), s.TextColor(color), s.SingleLine(true))
		})
	}
	name := br.Name
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Radius(6), s.Align(s.Center)).Label(name)
	if br.Remote {
		row.Style(s.Gap(8), s.Hover(s.Background(surf.RowHover))).Children(func() {
			kit.AgentBranchIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
			ui.Text(name).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			badge(tx.WtBadgeRemote(), surf.SegmentTrackBg, tones.Tertiary)
		})
		row.OnClick(func() {
			local := name
			if _, after, ok := strings.Cut(name, "/"); ok && after != "" {
				local = after
			}
			doCheckout(local, true, name)
		})
		return
	}
	st := args.st()
	current := live.Read(func() bool { return br.Current || name == args.sum().Branch })
	elsewhere := live.Read(func() bool {
		return strings.TrimSpace(br.WorktreePath) != "" && kit.CleanRemoteOrLocalPath(br.WorktreePath) != kit.CleanRemoteOrLocalPath(args.root())
	})
	row.Style(s.Gap(6), s.Hover(s.Background(surf.RowHover)))
	if current {
		row.Style(s.Background(surf.RowSelected), s.Hover(s.Background(surf.RowSelected)))
	}
	row.Children(func() {
		kit.AgentBranchIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
		ui.Text(name).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
		if current {
			badge(tx.WtBadgeCurrent(), p.Accent.Alpha(0.14), p.Accent)
		}
		if elsewhere {
			badge(tx.WtBadgeWorktree(), surf.SegmentTrackBg, tones.Secondary)
		}
		if br.IsDefault {
			badge(tx.WtBadgeDefault(), surf.SegmentTrackBg, tones.Tertiary)
		}
		if current {
			kit.CheckIcon.StandardView(p.Accent).Style(s.NoShrink(true))
		}
	})
	row.OnClick(func() {
		blk := args.blk()
		switch {
		case current:
			st.CloseAllMenus()
		case elsewhere:
			if sess, ok := ctrl.host.FindSession(blk.SessionID); ok && blk.SessionID != "" && sess.HasActiveWork() {
				ctrl.host.QueueToast("warning", tx.WtBranchReuseBusyToast(), "")
				return
			}
			ctrl.host.RebindSessionToWorktree(blk.ID, blk.SessionID, br.WorktreePath, name)
		default:
			st.Branch.BranchHold, st.Branch.BranchHoldUntil = name, time.Now().Add(4*time.Second)
			doCheckout(name, false, "")
		}
	})
}

// RenderBranchPickerPopover renders the branch picker popover anchored to anchor.
func (ctrl *Controller) RenderBranchPickerPopover(args BranchPickerArgs, anchor ui.Element) {
	if ctrl == nil || ctrl.host == nil || !args.State.Valid() {
		return
	}
	ctrl.renderBranchPickerPopover(ctrlArgs{
		t: args.Theme, p: args.Palette, tones: args.Tones, surf: args.Surface,
		tx: args.Tx, blk: live.Just(args.Block), st: live.Just(args.State), sid: args.SID, root: live.Just(args.Root), sum: live.Just(args.Summary),
	}.known(), anchor)
}

func (ctrl *Controller) renderBranchPickerPopover(args ctrlArgs, anchor ui.Element) {
	live.View(func() {
		t := args.t
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		sid := args.sid
		root := live.Of(args.root)
		disableMotion := kit.MotionContextDisabled()
		// What went wrong stays to be read; opening the picker again asks again.
		live.Sync(func() {
			if !st.Branch.BranchesLoading && st.Branch.BranchesErr == "" && st.Branch.BranchesRoot != root() {
				ctrl.LoadWorkspacePopoverBranches(blk().ID, st, sid, root())
			}
		})

		doCheckout := func(branchName string, create bool, startPoint string) {
			if st.Branch.CheckoutBusy || strings.TrimSpace(branchName) == "" {
				return
			}
			st.Branch.CheckoutBusy = true
			st.Branch.BranchesErr = ""
			ctrl.host.CheckoutGitBranchForServer(sid, kongrpc.FSGitCheckoutInput{
				Path:       root(),
				Branch:     strings.TrimSpace(branchName),
				Create:     create,
				StartPoint: strings.TrimSpace(startPoint),
			}, func(out kongrpc.FSGitCheckoutOutput, err error) {
				cur := ctrl.host.PaneState(blk().ID, false)
				if cur.Branch == nil {
					return
				}
				cur.Branch.CheckoutBusy = false
				if err != nil {
					cur.Branch.BranchesErr = err.Error()
				} else {
					cur.Branch.BranchesErr = ""
					cur.Branch.BranchQuery = ""
					cur.Branch.BranchesRoot = ""
					cur.CloseAllMenus()
					ctrl.host.QueueToast("success", tx.WorkspaceBranchSwitchedTitle(), out.Branch)
				}
				ctrl.host.InvalidateAllWindows()
			})
		}

		kit.AnchoredPopover(live.Read(func() string { return "td-branch-pop-" + blk().ID }), anchor, live.Field(func() *bool { return &st.MenusA.BranchMenuOpen }), 288, surf, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				lists := live.Memo(func() branchListData { return collectBranchLists(st.Branch.Branches, st.Branch.BranchQuery) })
				ctrl.renderBranchPickerHeader(args, lists, doCheckout)

				waiting := live.Of(func() string {
					switch {
					case st.Branch.CheckoutBusy:
						return tx.WorkspaceSwitchingBranch()
					case st.Branch.BranchesLoading:
						return tx.GitChangesLoading()
					}
					return ""
				})
				// Branches of the folder already listed stay in place, with the
				// notice over them, so that the popover keeps its height.
				listed := live.Of(func() bool {
					return len(lists().localList)+len(lists().remoteList) > 0 &&
						(st.Branch.BranchesRoot == root() || st.Branch.BranchesRoot == "")
				})
				live.Show(func() bool { return waiting() != "" && !listed() }, func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
						kit.RenderPixelOrbitSpinner(13, t.Dark, p, disableMotion)
						ui.Text(waiting).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary))
					})
				}, func() {
					ui.Box().Key("ws-branch-body-" + blk().ID).Style(s.Width(s.Fill)).Children(func() {
						body := ui.Column().Key("ws-branch-choices").Style(s.Width(s.Fill), s.Gap(4)).IgnoreInput(live.Of(func() bool { return waiting() != "" }))
						body.Style(s.When(kit.LoadingLasts(live.Of(func() bool { return waiting() != "" })), s.Opacity(0.45)))
						body.Children(func() {
							ctrl.renderBranchChoices(args, lists, doCheckout)
						})
						live.Show(func() bool { return waiting() != "" }, func() {
							live.View(func() {
								kit.RenderWaitingOver("ws-branch-waiting", live.Of(waiting))
							})
						})
					})
				})
			})
		})
	})
}

// renderBranchChoices lists the branches to switch to, and where a new one
// starts from.
func (ctrl *Controller) renderBranchChoices(
	args ctrlArgs, lists func() branchListData, doCheckout func(string, bool, string),
) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		live.List(func() []branchRow { return lists().rows(tx) }, branchRow.key, func(br branchRow, _ ui.ListRow) {
			ctrl.renderBranchChoice(args, br, doCheckout)
		}).EstimatedRowHeight(28).TrackScroll(live.Read(func() *ui.ScrollState { return &st.Layout.BranchScroll })).ScrollbarAxes(false, true).
			Key(live.Read(func() string { return "ws-branch-list-" + blk().ID })).Style(s.Width(s.Fill), s.MaxHeight(220), s.Gap(1))
		live.Show(func() bool { return len(lists().localList) == 0 && len(lists().remoteList) == 0 && lists().qTrim == "" }, func() {
			ui.Text(tx.WorkspaceBranchesEmpty()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.Padding(8))
		})

		live.Show(func() bool { return lists().hasAnyRemote }, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(2, 0), s.Background(surf.PopoverBorder))
			remToggle := ui.ButtonBase().Key("td-br-from-remote-"+blk().ID).
				Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Radius(6), s.Gap(8), s.Align(s.Center)).
				Label(tx.TdBranchStartFromRemote()).AccessSelected(live.Of(func() bool { return st.MenusB.StartFromRemote }))
			remToggle.Style(s.Hover(s.Background(surf.RowHover)))
			remToggle.Children(func() {
				chk := ui.Box().Style(s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
				if live.Read(func() bool { return st.MenusB.StartFromRemote }) {
					chk.Style(s.Background(p.Accent)).Children(func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
				} else {
					chk.Style(s.BorderWidth(1), s.BorderColor(surf.PopoverBorder))
				}
				ui.Text(tx.TdBranchStartFromRemote()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true), s.Grow(1))
			})
			remToggle.OnClick(func() {
				st.MenusB.StartFromRemote = !st.MenusB.StartFromRemote
			})
		})
	})
}

func (ctrl *Controller) renderGitActionsPopover(
	args ctrlArgs, splitWrap ui.Element, runDirectGitOp func(string),
) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		sid := args.sid
		root := live.Of(args.root)
		sum := live.Of(args.sum)
		kit.AnchoredPopover(live.Read(func() string { return "td-git-actions-pop-" + blk().ID }), splitWrap, live.Field(func() *bool { return &st.MenusA.GitActionsMenuOpen }), 232, surf, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				addMenuAction := func(key string, icon kit.IconRef, label string, enabled bool, reason string, isDefault bool, run func()) {
					live.View(func() {
						row := ui.ButtonBase().Key(key).
							Style(s.Width(s.Fill), s.Height(29), s.Padding(0, 9), s.Radius(7), s.Gap(9), s.Align(s.Center)).
							Label(label).Disabled(live.Of(func() bool { return !enabled || st.Commit.GitBusy }))
						if !enabled && reason != "" {
							row.Tooltip(reason)
						}
						if live.Read(func() bool { return enabled && !st.Commit.GitBusy }) {
							row.Style(s.Hover(s.Background(surf.RowHover)))
						} else {
							row.Style(s.Opacity(0.48))
						}
						row.Children(func() {
							icon.StandardView(tones.Secondary).Style(s.NoShrink(true))
							ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1))
							if isDefault {
								kit.CheckIcon.StandardView(p.Accent).Style(s.NoShrink(true))
							}
						})
						row.OnClick(func() {
							if enabled && !st.Commit.GitBusy {
								run()
							}
						})
					})
				}

				curDef := live.Of(func() string { return prefs.NormalizeDefaultGitAction(ctrl.host.DefaultGitAction()) })
				hasDirty := live.Of(func() bool { return sum().ChangedFiles > 0 })

				live.View(func() {
					addMenuAction(live.Read(func() string { return "ws-gm-commit-" + blk().ID }), kit.WSCommitIcon, tx.WorkspaceGitActionCommit(),
						live.Read(hasDirty), tx.TdGitReasonClean(), live.Read(func() bool { return curDef() == "commit" }), func() {
							ctrl.host.SetDefaultGitAction("commit")
							ctrl.openCommitModal(blk().ID, st, "commit", sid, root(), sum())
						})
				})

				canCommitPush := live.Of(func() bool { return sum().HasRemote && (hasDirty() || sum().Ahead > 0 || sum().Upstream == "") })
				cpReason := live.Of(func() string {
					if !sum().HasRemote {
						return tx.TdGitReasonNoRemote()
					}
					return tx.TdGitReasonClean()
				})
				live.View(func() {
					addMenuAction(live.Read(func() string { return "ws-gm-cp-" + blk().ID }), kit.WSCloudUploadIcon, tx.WorkspaceGitActionCommitPush(),
						live.Read(canCommitPush), live.Read(cpReason), live.Read(func() bool { return curDef() == "commit_push" }), func() {
							ctrl.host.SetDefaultGitAction("commit_push")
							ctrl.openCommitModal(blk().ID, st, "commit_push", sid, root(), sum())
						})
				})

				canPush := live.Of(func() bool { return sum().HasRemote && (sum().Ahead > 0 || sum().Upstream == "") })
				pushReason := live.Of(func() string {
					if !sum().HasRemote {
						return tx.TdGitReasonNoRemote()
					}
					return tx.TdGitReasonUpToDate()
				})
				live.View(func() {
					addMenuAction(live.Read(func() string { return "ws-gm-push-" + blk().ID }), kit.WSCloudUploadIcon, tx.TdGitActionPush(),
						live.Read(canPush), live.Read(pushReason), false, func() {
							runDirectGitOp("push")
						})
					addMenuAction(live.Read(func() string { return "ws-gm-pr-" + blk().ID }), kit.WSPullRequestIcon, live.Read(func() string { return tx.WorkspaceGitActionCreatePR(sum().CodeHost) }),
						live.Read(func() bool { return sum().HasRemote && sum().HasHostTool }), live.Read(func() string { return tx.WorkspaceGitHostToolMissing(sum().CodeHost) }), live.Read(func() bool { return curDef() == "create_pr" }), func() {
							ctrl.host.SetDefaultGitAction("create_pr")
							ctrl.openCommitModal(blk().ID, st, "create_pr", sid, root(), sum())
						})
				})

				ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(3, 0), s.Background(surf.PopoverBorder))

				live.View(func() {
					addMenuAction(live.Read(func() string { return "ws-gm-pull-" + blk().ID }), kit.RefreshIcon, tx.WorkspaceGitActionPull(),
						live.Read(func() bool { return sum().Upstream != "" }), tx.TdGitReasonNoUpstream(), false, func() {
							runDirectGitOp("pull")
						})
					addMenuAction(live.Read(func() string { return "ws-gm-fetch-" + blk().ID }), kit.RefreshIcon, tx.WorkspaceGitActionFetch(),
						live.Read(func() bool { return sum().HasRemote }), tx.TdGitReasonNoRemote(), false, func() {
							runDirectGitOp("fetch")
						})
				})
			})
		})
	})
}

func (ctrl *Controller) renderGitActionsRow(args ctrlArgs) {
	live.View(func() {
		t := args.t
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		sid := args.sid
		root := live.Of(args.root)
		sum := live.Of(args.sum)
		disableMotion := kit.MotionContextDisabled()

		primaryMode := live.Of(func() string {
			prefMode := prefs.NormalizeDefaultGitAction(ctrl.host.DefaultGitAction())
			if prefMode == "commit_push" && !sum().HasRemote {
				prefMode = "commit"
			}
			primaryMode := prefMode
			switch {
			case sum().ChangedFiles > 0:
				primaryMode = prefMode
				if primaryMode == "create_pr" && !sum().HasHostTool {
					primaryMode = "commit"
				}
			case sum().Ahead > 0 && sum().HasRemote:
				primaryMode = "push"
			case sum().Behind > 0 && sum().Upstream != "":
				primaryMode = "pull"
			default:
			}
			return primaryMode
		})
		primaryEnabled := live.Of(func() bool {
			primaryEnabled := true
			switch {
			case sum().ChangedFiles > 0:
			case sum().Ahead > 0 && sum().HasRemote:
			case sum().Behind > 0 && sum().Upstream != "":
			default:
				primaryEnabled = false
			}
			return primaryEnabled
		})
		disabledReason := live.Of(func() string {
			disabledReason := ""
			switch {
			case sum().ChangedFiles > 0:
			case sum().Ahead > 0 && sum().HasRemote:
			case sum().Behind > 0 && sum().Upstream != "":
			default:
				disabledReason = tx.TdGitReasonClean()
			}
			return disabledReason
		})

		runDirectGitOp := func(op string) {
			if st.Commit.GitBusy {
				return
			}
			st.Commit.GitBusy = true
			st.Commit.GitErr = ""
			st.CloseAllMenus()
			ctrl.host.ExecGitActionForServer(sid, kongrpc.FSGitActionInput{
				Path:   root(),
				Action: op,
			}, func(out kongrpc.FSGitActionOutput, err error) {
				cur := ctrl.host.PaneState(blk().ID, false)
				if cur.Commit != nil {
					cur.Commit.GitBusy = false
				}
				if err != nil {
					ctrl.host.QueueErrorToast(err)
				} else {
					ctrl.host.ToastGitActionSuccess(out, ctrl.host.Tx())
				}
				ctrl.host.InvalidateAllWindows()
			})
		}

		actLbl := live.Of(func() string { return GitActionLabel(tx, primaryMode(), sum().CodeHost) })
		actIcon := live.Read(func() kit.IconRef { return GitActionIcon(primaryMode()) })
		menuOpen := live.Of(func() bool { return st.MenusA.GitActionsMenuOpen })

		rowH := kit.WorkspaceControlSize(32)
		moreW := kit.WorkspaceControlSize(28)
		splitWrap := ui.Row().Key("ws-row-git-wrap-"+blk().ID).Style(s.Width(s.Fill), s.Height(rowH), s.Radius(8), s.Align(s.Center))
		splitWrap.Children(func() {
			mainBtn := ui.ButtonBase().Key("ws-row-git-main-"+blk().ID).Style(s.Grow(1), s.MinWidth(0), s.Height(rowH), s.Padding(0, 6, 0, 10), s.Radius(8), s.Gap(10), s.Align(s.Center)).
				Label(actLbl).Disabled(live.Of(func() bool { return !primaryEnabled() || st.Commit.GitBusy }))
			if live.Read(func() bool { return !primaryEnabled() && disabledReason() != "" }) {
				mainBtn.Tooltip(disabledReason)
			}
			if live.Read(func() bool { return primaryEnabled() && !st.Commit.GitBusy }) {
				mainBtn.Style(s.Hover(s.Background(surf.RowHover)))
				mainBtn.Style(s.Pressed(s.Background(p.Pressed)))
			} else {
				mainBtn.Style(s.Opacity(0.5))
			}
			mainBtn.Children(func() {
				live.Show(func() bool { return st.Commit.GitBusy }, func() {
					kit.RenderPixelOrbitSpinner(13, t.Dark, p, disableMotion)
				}, func() {
					actIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
				})
				ui.Text(actLbl).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			})
			mainBtn.OnClick(func() {
				if !primaryEnabled() || st.Commit.GitBusy {
					return
				}
				switch primaryMode() {
				case "push", "pull":
					runDirectGitOp(primaryMode())
				default:
					ctrl.openCommitModal(blk().ID, st, primaryMode(), sid, root(), sum())
				}
			})

			moreBtn := ui.ButtonBase().Key("ws-row-git-more-"+blk().ID).Style(s.Width(moreW), s.Height(rowH), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.WorkspaceGitMenuMore()).Tooltip(tx.WorkspaceGitMenuMore())
			moreBtn.Style(s.When(menuOpen, s.Background(surf.RowSelected)))
			moreBtn.Style(s.When(live.Of(func() bool { return !menuOpen() }), s.Hover(s.Background(surf.RowHover))))
			moreBtn.Style(s.When(live.Of(func() bool { return !menuOpen() }), s.Pressed(s.Background(p.Pressed))))
			moreBtn.Children(func() {
				kit.WSChevronDownIcon.StandardView(tones.Tertiary)
			})
			moreBtn.OnClick(func() {
				next := !st.MenusA.GitActionsMenuOpen
				st.CloseAllMenus()
				st.MenusA.GitActionsMenuOpen = next
			})
		})

		ctrl.renderGitActionsPopover(args, splitWrap, runDirectGitOp)
	})
}

func (ctrl *Controller) renderDiffRow(args ctrlArgs) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		sum := live.Of(args.sum)
		effBase := live.Of(func() string {
			effBase := sum().EffectiveBase
			if effBase == "" {
				effBase = sum().DefaultBranch
			}
			if effBase == "" {
				effBase = "HEAD"
			}
			return effBase
		})
		baseShort := live.Of(func() string {
			if effBase() == "HEAD" {
				return tx.GitChangesBaseHead()
			}
			return effBase()
		})

		changesBtn := ui.ButtonBase().Key("ws-row-changes-" + blk().ID).Style(s.Width(s.Fill)).Label(tx.GitChangesPaneTitle())
		ctrl.styleRow(changesBtn, p, surf, false, false)
		changesBtn.Children(func() {
			kit.RpDiffIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text(tx.GitChangesPaneTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
				ui.Text(live.Of(func() string { return tx.GitChangesBasePrefix(baseShort()) })).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			})
			live.Show(func() bool { return sum().ChangedFiles == 0 && sum().TotalAdditions == 0 && sum().TotalDeletions == 0 }, func() {
				ui.Text(tx.GitChangesCleanShort()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			}, func() {
				ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(live.Of(func() string { return "+" + kit.FormatGitStatCount(sum().TotalAdditions) })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Success), s.FontFeatures("tnum"), s.SingleLine(true))
					ui.Text(live.Of(func() string { return "-" + kit.FormatGitStatCount(sum().TotalDeletions) })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Danger), s.FontFeatures("tnum"), s.SingleLine(true))
				})
			})
		})
		changesBtn.OnClick(func() {
			ctrl.host.PaneState(blk().ID, false).DismissTransient()
			ctrl.host.OpenRightPanelSurface(blk().ID, rpKindDiff, effBase())
		})
	})
}
