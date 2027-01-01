package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// reviewKinds are what the agent can review.
var reviewKinds = []string{"uncommittedChanges", "baseBranch", "commit", "custom"}

// reviewOf is what a pane asks to have reviewed. It reports false while that
// misses a branch, a commit or the words for it.
func (st *PaneReqDeckInputState) reviewOf() (agentproto.ReviewStartOptions, bool) {
	opts := agentproto.ReviewStartOptions{TargetKind: st.reviewTargetKind}
	said := ""
	switch st.reviewTargetKind {
	case "baseBranch":
		opts.Branch = strings.TrimSpace(st.reviewBranch)
		said = opts.Branch
	case "commit":
		opts.CommitSHA = strings.TrimSpace(st.reviewCommitSHA)
		said = opts.CommitSHA
	case "custom":
		opts.Instructions = strings.TrimSpace(st.reviewInstructions)
		said = opts.Instructions
	default:
		return opts, true
	}
	return opts, said != ""
}

// reviewBase is the branch a review compares with until the user names another:
// the one the project's repository starts from.
func (a *Controller) reviewBase(sess agentproto.Session) string {
	if proj, ok := a.AgentFindProject(sess.ProjectID); ok && strings.TrimSpace(proj.RootPath) != "" {
		sid, _ := kit.SplitServerEntityID(proj.ID)
		sum, _, _ := a.AgentGitSummaryForServer(pathfmt.NormalizeServerID(sid), proj.RootPath, "", false)
		if branch := strings.TrimSpace(sum.DefaultBranch); branch != "" {
			return branch
		}
	}
	return "main"
}

// reviewPopover is where the user says what the agent is to review.
func (cp chatPane) reviewPopover(anchor ui.Element) {
	st, surf, title := &cp.Pv.ReqDeck, cp.surf(), cp.Tx.AgentReviewTitle()
	open := live.Field(func() *bool { return &cp.Pv.ReqDeck.ReviewPopoverOpen })
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: "review-sheet-" + cp.sid(), Open: open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
		OnOpenSheet: func() { cp.Pv.CompFocus.ComposerFocused = false }, Place: sessionPopoverPlace,
	}, func(panel ui.Element, sheet bool) {
		if st.reviewTargetKind == "" {
			st.reviewTargetKind = reviewKinds[0]
		}
		if !sheet {
			cp.sessionPopover(panel, 360)
		}
		ui.Row().Style(s.Gap(6)).Children(func() {
			AgentReviewIcon.StandardView(cp.P.Accent).Style(s.NoShrink(true))
			ui.Text(title).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(cp.P.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		})
		cp.reviewTargets(sheet)
		cp.reviewAsk()
	})
}

// reviewTargets are the kinds to choose from.
func (cp chatPane) reviewTargets(sheet bool) {
	type glides struct{}
	st, surf := &cp.Pv.ReqDeck, cp.surf()
	high := kit.MapBoolFloat(sheet || kit.UsesTouchControls(), 38, 24)
	labels := []string{cp.Tx.AgentReviewUncommitted(), cp.Tx.AgentReviewBaseBranch(), cp.Tx.AgentReviewCommit(), cp.Tx.AgentReviewCustom()}
	kit.HoldSelection(ui.Row().Style(s.Wrap(true), s.Gap(6)), func() {
		for i, kind := range reviewKinds {
			chosen := live.Of(func() bool { return st.reviewTargetKind == kind })
			btn := ui.ButtonBase().Label(labels[i]).AccessSelected(chosen).Style(
				s.Height(high), s.Padding(0, 12), s.Radius(9), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder), s.Background(surf.SegmentTrackBg),
				kit.Hovered(s.Background(surf.RowHover)), s.Pressed(s.Background(cp.P.Pressed)), kit.Holds(chosen, s.Background(s.Transparent), s.BorderColor(s.Transparent)),
			)
			kit.ApplyHoverColorTransition(btn)
			kit.ApplyTouchPressScale(btn, 0.95, kit.MotionContextDisabled())
			kit.HoldSelection(btn, func() {
				ui.Show(chosen, func() {
					glide := ui.Box().Style(s.Position(s.Absolute), s.Insets(0), s.Radius(9), s.Background(surf.SegmentActiveBg), s.BorderWidth(0.5), s.BorderColor(cp.P.Accent.Alpha(0.38))).IgnoreInput(true)
					kit.ApplySharedSelectionMatch(glide, glides{})
				})
				ui.Text(labels[i]).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true), live.Style(func() s.Attr {
					if chosen() {
						return s.TextColor(cp.P.Accent)
					}
					return s.TextColor(cp.Tones.Secondary)
				}))
			}).OnClick(func() {
				kit.PlayTouchHapticSelection()
				st.reviewTargetKind = kind
				if kind == "baseBranch" && strings.TrimSpace(st.reviewBranch) == "" {
					st.reviewBranch = cp.reviewBase(cp.Sess())
				}
			})
		}
	})
}

// reviewAsk is the field of the chosen kind, what went wrong, and the buttons.
func (cp chatPane) reviewAsk() {
	st := &cp.Pv.ReqDeck
	starting := live.Memo(func() bool { return cp.AgentPendingOpActive(AgentPendingOpKey(AgentPendingReview, cp.sid())) })
	can := live.Of(func() bool { _, ok := st.reviewOf(); return ok })
	start := func() {
		opts, ok := st.reviewOf()
		if !ok || starting() {
			return
		}
		st.ReviewError = ""
		cp.agentStartReview(cp.sid(), opts, func(err error) {
			// An error stays where the user acted: the end of the chat may be far
			// from what is on the screen.
			if st.ReviewPopoverOpen = err != nil; err != nil {
				st.ReviewError = err.Error()
			}
			cp.Host.InvalidateAllWindows()
		})
	}
	live.From(live.Of(func() string { return st.reviewTargetKind }), func(kind string) {
		switch kind {
		case "baseBranch":
			cp.reviewField(&st.reviewBranch, cp.Tx.AgentReviewBranchPlaceholder(), start)
		case "commit":
			cp.reviewField(&st.reviewCommitSHA, cp.Tx.AgentReviewCommitPlaceholder(), start)
		case "custom":
			cp.reviewField(&st.reviewInstructions, cp.Tx.AgentReviewPromptPlaceholder(), start)
		}
	})
	live.Show(func() bool { return st.ReviewError != "" && !starting() }, func() {
		row := ui.Row().Style(s.Padding(6, 9), s.Gap(8))
		look := kit.ApplyNoticeSurface(row, kit.NoticeSurfaceOpts{Palette: cp.P, CardBorder: cp.Tones.CardBorder, BaseBg: cp.surf().PopoverBg, Tone: kit.NoticeToneDanger, Radius: 10, Flat: true})
		kit.ApplyCollapseTransition(row).Children(func() {
			kit.StatusErrorIcon.StandardView(cp.P.Danger).Style(s.NoShrink(true))
			ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(st.ReviewError) })).Style(s.FontSize(kit.FontLabel), s.TextColor(look.Text), s.Grow(1), s.MinWidth(0)).Selectable()
		})
	})
	ui.Row().Style(s.Justify(s.End), s.Gap(6)).Children(func() {
		words := func(text string, tone s.Color, weight s.Weight) {
			ui.Text(text).Style(s.FontSize(kit.FontLabel), s.FontWeight(weight), s.TextColor(tone), s.SingleLine(true))
		}
		kit.AgentReqGhostButton(kit.AgentReqButtonOpts{
			Palette: cp.P, Surface: cp.surf(), Label: cp.Tx.AgentReqCancel(), OnClick: func() { st.ReviewPopoverOpen = false },
		}).Children(func() { words(cp.Tx.AgentReqCancel(), cp.Tones.Secondary, kit.WeightMedium) })
		type state struct{ can, busy bool }
		live.From(func() state { return state{can(), starting()} }, func(now state) {
			label := cp.Tx.AgentReviewStartAction()
			if now.busy {
				label = cp.Tx.AgentReviewStartingAction()
			}
			kit.AgentReqActionButton(kit.AgentReqButtonOpts{
				Palette: cp.P, Tones: cp.Tones, Surface: cp.surf(), Label: label, Primary: !now.busy, Disabled: !now.can || now.busy, OnClick: start,
			}).Children(func() {
				if now.busy {
					kit.RenderPixelOrbitSpinner(11, cp.T.Dark, cp.P, kit.MotionContextDisabled())
					words(label, cp.Tones.Secondary, kit.WeightMedium)
					return
				}
				words(label, cp.P.AccentOnSolid, kit.WeightStrong)
			})
		})
	})
}

// reviewField takes the word or words a review needs.
func (cp chatPane) reviewField(value *string, hint string, start func()) {
	box := ui.Row().Style(s.Padding(6, 9), s.Radius(8), s.MinWidth(0))
	kit.AgentTrayFieldSurface(box, cp.T.Dark, cp.P, cp.Tones)
	box.Style(s.FocusWithin(s.BorderWidth(1), s.BorderColor(cp.surf().ComposerFocusEdge)))
	kit.ApplyCollapseTransition(box).Children(func() {
		in := ui.TextInputBase(live.Field(func() *string { return value })).Placeholder(hint).OnSubmit(start)
		in.Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(cp.P.Text), s.PlaceholderColor(cp.Tones.Tertiary)).Label(hint)
		ui.Current().Post(func() { in.Focus() })
	})
}
