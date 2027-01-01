package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/pixelart"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// metaParts are what the line under the message box has.
type metaParts struct {
	// Folder and Branch tell where the chat works, and Switch says that its
	// branch can be changed.
	Folder, Branch, Switch bool
	// Model is missing for a new hive, which has one for each member.
	Model bool
}

// metaShape is how they are laid out.
type metaShape struct {
	// Phone is for the box at the lower edge of a phone, and Docked for one at
	// the lower edge of any window.
	Phone, Docked bool
	// Stacks has where the chat works stand above the rest, and Scrolls says
	// that even that is too wide.
	Stacks, Scrolls bool
	// Short leaves the names of some parts out, and Shorter that of the branch.
	Short, Shorter bool
}

func (b composer) metaHeight() float32 { return b.composerMetaControlHeight() }

func (b composer) metaParts() metaParts {
	n, sess := b.now, b.Sess()
	side, begun := sess.ID != "" && sess.IsHiddenChild(), b.sid() != ""
	// The header of a phone tells the computer, the branch and the agent of a
	// chat, and opens Thread Details.
	told := n.View.DockedComposer && n.View.IsCompact() && begun && !side
	talk, _ := b.TalkOf(b.Blk) // a chat about a Workflow changes no files
	branch, repo := b.AgentGitBranchForProject(n.Proj)
	hive := n.Hive.on && !begun
	return metaParts{
		Folder: !side && !told && (n.HasProj || len(b.AgentUserProjects()) > 0 || b.gwMgr.HasRemoteHosts()),
		Branch: !told && !hive && talk.About == "" && (repo && branch != "" || len(n.Proj.TrackedRepos) >= 2),
		Switch: !side && !n.Proj.IsCreation(),
		Model:  !hive,
	}
}

func (b composer) metaShape(parts metaParts) metaShape {
	const oneRow, oneGroup = 420, 320
	w, docked := b.Width(), b.now.View.DockedComposer
	wide := docked || b.Beside || w <= 0 // has room, or makes it by shorter names
	return metaShape{
		Phone: docked && b.now.View.IsCompact(), Docked: docked,
		Stacks: !wide && w < oneRow && (parts.Folder || parts.Branch), Scrolls: !wide && w < oneGroup,
		Short: b.Beside && w < 390, Shorter: b.Beside && w < 280,
	}
}

// metaLine is the line under the message box.
type metaLine struct {
	composer
	metaParts
	metaShape
}

// meta tells where the chat works, and what its agent runs with.
func (b composer) meta() {
	type form struct {
		metaParts
		metaShape
	}
	live.From(func() form { parts := b.metaParts(); return form{parts, b.metaShape(parts)} }, func(f form) {
		d := metaLine{b, f.metaParts, f.metaShape}
		switch {
		case d.Phone:
			// The line scrolls sideways when its names are long. The button that
			// puts the keyboard away stays in sight at the edge.
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
				d.scrolls(func(strip ui.Element) { strip.Style(s.Grow(1), s.Basis(0)).ScrollbarAxes(false, false) })
				live.Show(func() bool { return b.composerShowsHideKeyboard(b.Pv) }, b.hideKeyboard)
			})
		case d.Scrolls:
			bar := kit.AgentReqScrollbarStyle(b.Tones)
			d.scrolls(func(strip ui.Element) {
				strip.Style(s.PaddingBottom(bar.TrackWidth)).ScrollbarStyle(bar).KeepScrollbars(true)
			})
		default:
			d.line(ui.Row().Style(s.Width(s.Fill), s.MinWidth(0)))
		}
	})
}

// scrolls has the line in a strip that scrolls sideways, which look dresses.
func (d metaLine) scrolls(look func(strip ui.Element)) {
	strip := ui.ScrollView().Key("composer-meta-scroll-"+d.Blk.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.Overflow(s.ScrollX))
	look(strip)
	strip.Children(func() {
		room := kit.Space()
		d.line(ui.Row().Style(s.MinWidth(func() float32 { return room().Width })))
	})
}

func (d metaLine) line(row ui.Element) {
	row.Key("composer-meta-"+d.Blk.ID).Style(s.Padding(0, 2), s.Gap(6), s.Justify(s.SpaceBetween))
	if d.Stacks {
		row.Style(s.Direction(s.Vertical), s.Gap(2), s.Align(s.Stretch))
	}
	row.Children(func() {
		if d.Folder || d.Branch {
			d.place()
		}
		d.runs()
	})
}

// place tells where the chat works: its folder, its branch and its task.
func (d metaLine) place() {
	row := ui.Row().Style(s.MinWidth(0), s.Shrink(1))
	switch {
	case d.Phone:
		row.Style(s.Gap(4))
	case d.Beside:
		row.Style(s.NoShrink(true))
	case !d.Docked && !d.Stacks:
		row.Style(s.Shrink(1.5))
	}
	row.Children(func() {
		if d.Folder {
			d.where()
		}
		if d.Branch {
			if d.Folder && !d.Phone {
				ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			}
			live.From(func() agentproto.Project { return d.now.Proj }, d.branch)
		}
		live.Show(func() bool { return d.Pv.Issue != nil && d.sid() == "" }, func() {
			d.Host.RenderDraftTask(d.T, d.P, d.Blk, d.metaHeight())
		})
	})
}

// branch is that of proj, which a chat of its own can change.
func (d metaLine) branch(proj agentproto.Project) {
	name := live.Of(func() string { name, _ := d.AgentGitBranchForProject(proj); return name })
	if d.Switch {
		room := func() float32 { return d.PaneW() }
		if d.Beside {
			room = d.Width
		}
		d.Host.WorktreeUI().RenderComposerControls(worktreeui.ControlsArgs{
			Theme: d.T, Palette: d.P, Tones: d.Tones, Surface: d.surf(), Tx: d.Tx, BlockID: d.Blk.ID, SessionID: d.sid(), Picker: &d.Pv.WtPicker,
			Project: proj, CurrentBranch: name, MetaCtrlH: d.metaHeight, AvailableWidth: room, CompactDocked: live.Just(d.Phone),
			SideChatRow: d.Beside, IconOnlyBranch: d.Shorter,
		})
		return
	}
	row := ui.Row().Key("composer-branch-"+d.Blk.ID).Label(name).Tooltip(live.Of(func() string { return d.Tx.AgentGitBranchTooltip(name()) })).
		Style(s.Height(live.Of(d.metaHeight)), s.MinWidth(0), s.Radius(6), s.Padding(0, 4), s.Gap(3), s.Shrink(1))
	most := float32(150)
	if d.Phone || d.Beside {
		most = 62
		row.Style(s.Padding(0, 3), s.Gap(2), s.NoShrink(true))
	}
	row.Children(func() {
		kit.AgentBranchIcon.StandardView(d.Tones.Secondary).Style(s.NoShrink(true))
		if !d.Shorter {
			ui.Text(name).Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(most), s.MinWidth(0))
		}
	})
}

// runs is what the agent runs with: its model, what it may do, and how much of
// its memory is taken.
func (d metaLine) runs() {
	row := ui.Row().Style(s.Gap(4), s.Justify(s.End), s.MinWidth(0))
	alone := d.Phone && !d.Folder && !d.Branch
	switch {
	case alone:
		row.Style(s.Gap(6), s.Grow(1), s.Shrink(1), s.Justify(s.SpaceBetween))
	case d.Docked:
		row.Style(s.NoShrink(true))
	case d.Beside:
		row.Style(s.Grow(1), s.Shrink(1))
	}
	if d.Phone {
		row.Style(s.Gap(6))
	}
	row.Children(func() {
		if d.Model {
			d.model()
		}
		if alone {
			ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(d.limits)
			return
		}
		d.limits()
	})
}

func (d metaLine) limits() {
	live.Show(func() bool { return d.now.Sandbox != agentproto.RuntimeModeReviewed }, func() {
		btn := d.RenderSandboxSelect(SandboxSelect{
			Key: d.Blk.ID, Server: func() string { return d.now.Server }, Engine: func() string { return d.now.Agent },
			Cwd: func() string {
				if d.agentAwayServerID(d.Blk, d.Pv) != "" {
					return "" // the path means nothing on the computer that runs the agent
				}
				return d.now.Proj.RootPath
			},
			Mode: func() string { return d.now.Sandbox }, IconOnly: d.Short,
			Pick: d.keeps(func(mode string) { d.Pv.PickerUI.SandboxOverride = mode }),
		}).KeepFocus()
		if d.Docked {
			btn.Style(s.NoShrink(false), s.Shrink(1))
		}
	})
	d.contextRing()
	if !d.Phone {
		live.Show(func() bool { return d.composerShowsHideKeyboard(d.Pv) }, d.hideKeyboard)
	}
}

// keeps is set, which takes what the user picked for the chat, and then
// remembers it.
func (b composer) keeps(set func(string)) func(string) {
	return func(value string) {
		set(value)
		b.remembers()
	}
}

func (b composer) remembers() {
	b.AgentRememberComposerSelection(b.Blk, b.Pv)
	b.agentSyncSessionSelectionIfEligible(b.Blk, b.Pv)
}

// hideKeyboard puts the keyboard of a phone away.
func (b composer) hideKeyboard() {
	vp := b.Host.Viewport()
	phone := vp.DockedComposer && vp.IsCompact()
	high := live.Of(b.metaHeight)
	btn := ui.ButtonBase().Key("composer-dismiss-kb-"+b.Blk.ID).Label(b.Tx.AgentHideKeyboard()).Tooltip(b.Tx.AgentHideKeyboard()).KeepFocus().Style(
		s.Height(high), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Hover(s.Background(b.surf().RowHover)), s.Pressed(s.Background(b.P.Pressed)),
		s.Width(live.Of(func() float32 {
			if phone {
				return max(36, high())
			}
			return high()
		})))
	if phone {
		btn.Style(s.Background(b.P.SurfaceSubtle))
	}
	btn.Children(func() { kit.RenderDisclosureChevron(12, 1, 90, b.Tones.Secondary) })
	btn.OnClick(b.Host.BlurFocusedInputs)
}

// model is the button with the model and its effort, which opens the picker.
func (d metaLine) model() {
	n, pick := d.now, &d.Pv.PickerUI.Models
	model := live.Of(func() string { return d.agentComposerModelDisplayLabel(d.Tx, n.Server, n.Agent, n.Model) })
	effort := live.Of(func() string { return kit.AgentEffortLabel(d.Tx, n.Effort) })
	label := live.Of(func() string {
		if effort() == "" {
			return model()
		}
		return model() + " · " + effort()
	})
	open, ultra := live.Of(func() bool { return pick.Open }), live.Of(func() bool { return n.Ultra })
	padX, gap := float32(7), float32(4)
	switch {
	case d.Short:
		padX, gap = 4, 3
	case d.Phone:
		padX = 8
	}
	btn := ui.ButtonBase().Key("composer-model-effort-"+d.Blk.ID).Label(label).AccessSelected(open).KeepFocus().Style(
		s.Height(live.Of(d.metaHeight)), s.Padding(0, padX), s.Radius(8), s.Gap(gap), s.Align(s.Center), s.MinWidth(kit.WorkspaceControlSize(0)), s.Shrink(1))
	if d.Phone {
		btn.Style(s.Background(d.P.SurfaceSubtle))
	}
	btn.Style(s.When(ultra, s.Background(d.P.AccentContainer.Alpha(.75)), s.BorderWidth(.75), s.BorderColor(d.P.Accent.Alpha(.38))),
		s.Hover(s.Background(d.surf().RowHover)), kit.Holds(open, s.Background(d.surf().RowSelected)), s.Pressed(s.Background(d.P.Pressed)))
	if !d.Docked {
		btn.Tooltip(label)
	}
	kit.ApplySmoothWidthTransition(btn)
	kit.ApplyTouchPressScale(btn, .97, kit.MotionContextDisabled())
	btn.Children(func() {
		type sign struct {
			Agent       string
			Fast, Ultra bool
		}
		live.From(func() sign {
			return sign{n.Agent, d.AgentPaneFastMode(d.Blk, d.Pv) && d.Host.ModelSupportsFastForEngine(n.Server, n.Agent, n.Model), n.Ultra}
		}, func(of sign) {
			icon, color := kit.EngineBrandIcon(of.Agent), d.Tones.Secondary
			if of.Ultra {
				color = d.P.Accent
			}
			if of.Fast {
				kit.AgentBoltIcon.StandardView(d.P.Accent).Style(s.NoShrink(true))
				return
			}
			icon.DrawView(13, color, 0, false).Style(s.NoShrink(true))
		})
		ui.Text(model).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(d.P.Text), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
			s.MaxWidth(live.Of(func() float32 {
				switch {
				case !d.Phone:
					return 260
				case n.View.KeyboardOpen:
					return 180
				}
				return 220
			})))
		if d.Short {
			return
		}
		live.Show(func() bool { return effort() != "" }, func() {
			live.From(ultra, func(ultra bool) {
				color := d.Tones.Secondary
				if ultra {
					color = d.P.Accent
				}
				ui.Row().Style(s.Gap(gap), s.NoShrink(true)).Children(func() {
					ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
					kit.RenderHD2DStaggeredText(pixelart.StaggeredTextSpec{
						Key: "composer-effort-lbl-" + d.Blk.ID, Text: effort, FontSize: kit.FontLabel, Weight: int(kit.WeightRegular), Color: color, DisableMotion: kit.MotionContextDisabled(),
					})
				})
			})
		})
	})
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		pick.Open, pick.ListOpen, pick.Query = !pick.Open, false, ""
		if pick.Open {
			if kit.IsPhoneWorkspace() {
				d.Host.BlurFocusedInputs()
			}
			d.EnsureModelCatalogsForServerAsync(n.Server)
		}
	})
	d.RenderModelPicker(btn, d.picker())
}

// picker is what the button of the model opens. What is picked holds for the
// chat from the next message on.
func (b composer) picker() ModelPicker {
	pv, blk, pick := b.Pv, b.Blk, &b.Pv.PickerUI
	return ModelPicker{
		Key: blk.ID, UI: &pick.Models, Slider: &pv.EffortSlider, Place: ui.Placement{Side: ui.SideTop, Align: s.End, EdgeMargin: 10},
		Now: func() ModelPicked {
			n := b.now
			now := ModelPicked{
				Server: n.Server, Agent: n.Agent, Model: n.Model, Effort: n.Effort, Fast: b.AgentPaneFastMode(blk, pv), CanSwitch: b.CanSwitchPaneEngine(blk),
				Own: pick.EngineOverride != "" || pick.ModelOverride != "" || pick.EffortOverride != "" || pick.ServiceTierOverride != "" || pick.ContextWindowOverride != "" ||
					pv.AlwaysThinkingOverride != nil || pv.UltracodeOverride != nil || pv.ProviderInstanceOverride != "",
			}
			var thinks *bool
			now.Window, thinks, now.Ultracode, now.Instance = b.agentResolvePaneClaudeExtras(blk, pv)
			now.Thinks = thinks == nil || *thinks
			if b.Host.ProviderCapabilitiesForServer(n.Server, n.Agent).SupportsPromptUltrathink {
				now.Ultrathink = pv.cachedPromptUltrathink()
			}
			return now
		},
		Pick: func(agent, model string, closes bool) {
			b.SelectComposerEngineAndModel(b.Tx, blk, pv, b.now.Server, agent, model, closes)
		},
		PickEffort:   b.keeps(func(effort string) { pick.EffortOverride = effort }),
		PickWindow:   b.keeps(func(window string) { pick.ContextWindowOverride = window }),
		PickInstance: b.keeps(func(instance string) { pv.ProviderInstanceOverride = instance }),
		PickFast: func(on bool) {
			b.AgentSetPaneFastMode(blk, pv, on)
			b.remembers()
		},
		PickThinks: func(on bool) {
			pv.AlwaysThinkingOverride = &on
			b.remembers()
		},
		PickUltracode: func(on bool) {
			pv.UltracodeOverride = &on
			b.remembers()
		},
		Reset: func() {
			if !b.requestAgentResetConfirm(blk, pv) {
				b.applyComposerSelectionReset(blk, pv, false)
			}
		},
	}
}
