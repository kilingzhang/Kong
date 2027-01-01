package approvals

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}

// subagentAttributionBadge labels a request with the subagent that raised it.
// A stored subagent title can be a placeholder derived from a prompt, so it
// gets the same display cleanup as any other prompt excerpt.
func subagentAttributionBadge(tx locales.Messages, subagentTitle string) string {
	subTitle := kit.FirstNonEmptyString(strings.TrimSpace(citation.PromptDisplayText(subagentTitle)), tx.AgentSubagentLabel())
	return tx.AgentSubagentAttributionBadge(subTitle)
}

// RequestTitle is what a request is about in a few words.
func RequestTitle(tx locales.Messages, req agentproto.PendingRequest) string {
	if title, ok := controlMCPConfirmationTitle(tx, req); ok {
		return title
	}
	switch req.Kind {
	case agentproto.PendingRequestFileChange:
		return tx.AgentReqFileChangeTitle()
	case agentproto.PendingRequestPermissions:
		return tx.AgentReqPermissionsTitle()
	case agentproto.PendingRequestUserInput:
		return tx.AgentReqUserInputTitle()
	case agentproto.PendingRequestDynamicToolCall:
		return tx.AgentReqDynamicToolTitle()
	case agentproto.PendingRequestMcpElicitation:
		if req.ToolName != "" {
			return tx.AgentReqToolTitle()
		}
	}
	return tx.AgentReqCommandTitle()
}

// request is something the agent asks to be allowed: what it is, and the
// buttons that answer it.
func (cd card) request() {
	req, p, tones, tx := cd.req, cd.p, cd.tones, cd.tx
	title := RequestTitle(tx, req)
	ground := p.Text.Alpha(0.024)
	if cd.dark {
		ground = s.RGB(255, 255, 255).Alpha(0.032)
	}
	box := ui.Column().Key("req-card-"+req.ID).Focusable().Role(ui.RoleRegion).Label(title).Style(s.Width(s.Fill), s.MinWidth(0))
	ui.Watch(cd.queue, func(_, _ int) { box.Repaint() })
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		beside := float32(0)
		if ui.Untrack(cd.queue) > 1 {
			beside = 64
		}
		kit.DrawTrayPixelBackgroundAndHeader(pt, r, ground, 34, beside, cd.dark, p)
	})
	var yes, no func()
	box.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14, 5, 14), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.Shrink(1), s.MinWidth(120)).Children(func() {
				kit.RenderPixelPendingBeacon(14, kit.WaitingColor(cd.dark))
				ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text.Alpha(0.90)),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
			})
			namespace := ""
			if req.Kind == agentproto.PendingRequestDynamicToolCall {
				namespace = strings.TrimSpace(req.ToolNamespace)
			}
			live.Show(func() bool {
				return cd.fromHelper() || namespace != "" || req.ForwardedToDispatcher || cd.queue() > 1
			}, func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
					cd.helper()
					if namespace != "" {
						kit.AgentReqPillBadge(cd.surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, req.ToolNamespace, false)
					}
					if req.ForwardedToDispatcher {
						kit.AgentReqPillBadge(p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, tx.AgentReqForwardedDispatcher(), false)
					}
					cd.count()
				})
			})
		})

		switch {
		case isControlMCPConfirmation(req):
			yes, no = cd.confirm()
		case req.Kind == agentproto.PendingRequestCommandExecution:
			yes, no = cd.command()
		case req.Kind == agentproto.PendingRequestFileChange:
			yes, no = cd.fileChange()
		case req.Kind == agentproto.PendingRequestPermissions:
			yes, no = cd.permissions()
		case req.Kind == agentproto.PendingRequestUserInput:
			yes, no = cd.nothingToAnswer()
		case req.Kind == agentproto.PendingRequestDynamicToolCall:
			yes, no = cd.toolCall()
		}

		ui.Box().Style(s.Height(0.5), s.Width(s.Fill), s.Background(tones.CardBorder))
	})
	if yes != nil {
		cd.keys(box, yes, no)
	}
}

// body is what a request card has under its title.
func body(gap float32, content func()) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(5, 14, 10, 14), s.Gap(gap), s.MinWidth(0)).Children(content)
}

// reason is why the agent asks, in its own words. Command text, paths, and JSON
// have dedicated monospace renderers.
func (cd card) reason(size float32) {
	why := live.Of(func() said { return cd.view().said(cd.req.Reason, cd.view().reason()) })
	live.Show(func() bool { return why().Words != "" }, func() {
		live.Show(func() bool { return kit.ApprovalTextNeedsSpecialRender(why().Words) }, func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				live.From(func() string { return why().Words }, func(words string) {
					kit.RenderApprovalText(cd.p, cd.tones, cd.tx, kit.ApprovalTextRenderOpts{
						Key: "reason", Text: words, FontSize: size, TextColor: cd.tones.Secondary,
					}).Style(s.Width(s.Fill))
				})
				cd.rail(textLook{Rail: AgentMarkdownCardStyle, Over: 4}, why)
			})
		}, func() {
			cd.text(textLook{Style: AgentMarkdownCardStyle, Rail: AgentMarkdownCardStyle, Tone: cd.tones.Secondary, Size: size}, why)
		})
	})
}

func (cd card) command() (yes, no func()) {
	req, p, tx := cd.req, cd.p, cd.tx
	rule, ruleText := "", ""
	if req.AllowSessionScope {
		if n := req.NetworkPolicyAmendment; len(req.ExecpolicyAmendment) > 0 {
			rule, ruleText = "acceptWithExecpolicyAmendment", strings.Join(req.ExecpolicyAmendment, " ")
		} else if n != nil && strings.TrimSpace(n.Host) != "" {
			rule = "applyNetworkPolicyAmendment"
			ruleText = kit.FirstNonEmptyString(strings.TrimSpace(n.Action), "allow") + " " + strings.TrimSpace(n.Host)
		}
	}
	body(7, func() {
		cd.reason(cd.host.ScaledDocFont(kit.FontLabel))
		cd.commandDetails()
		if rule != "" {
			row := ui.Row().Style(s.Width(s.Fill), s.Padding(5, 8), s.Radius(7), s.Gap(6), s.Align(s.Center), s.MinWidth(0))
			kit.AgentTrayFieldSurface(row, cd.dark, p, cd.tones)
			row.Children(func() {
				kit.AgentReqPillBadge(p.AccentContainer, p.Accent.Alpha(0.24), p.AccentOnContainer, tx.AgentReqSuggestedRule(), false)
				ui.Text(ruleText).Style(s.Font(cd.mono), s.FontSize(cd.host.ScaledCardMonoFont(kit.FontCaption)), s.TextColor(p.Text),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0))
			})
		}
		if len(req.PushHooks) > 0 {
			cd.warning(tx.AgentReqPushHooksWarningFmt(strings.Join(req.PushHooks, ", ")))
		}
		cd.sessionWarning()
		yes, no = cd.allowOrDecline(rule)
	})
	return yes, no
}

// commandDetails shows where a command runs and the command itself.
func (cd card) commandDetails() {
	req, p, tones := cd.req, cd.p, cd.tones
	small, code := cd.host.ScaledCardMonoFont(kit.FontCaption), cd.host.ScaledCardMonoFont(kit.FontLabel)
	folder, net := strings.TrimSpace(req.Cwd), req.NetworkHost
	if req.NetworkProtocol != "" && net != "" {
		net = req.NetworkProtocol + " · " + net
	} else if net == "" {
		net = req.NetworkProtocol
	}
	if folder != "" || net != "" {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			if folder != "" {
				row := ui.Row().Style(s.Padding(3, 7), s.Radius(5), s.Gap(5), s.Align(s.Center), s.MaxWidth(s.Percent(100)), s.MinWidth(0))
				kit.AgentTrayFieldSurface(row, cd.dark, p, tones)
				row.Children(func() {
					kit.AgentFolderIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
					ui.Text(pathfmt.ShortenHome(folder)).Style(s.Font(cd.mono), s.FontSize(small), s.TextColor(tones.Secondary),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
				})
			}
			if net != "" {
				ui.Row().Style(s.Padding(3, 7), s.Radius(5), s.Gap(4), s.Align(s.Center), s.NoShrink(true),
					s.Background(p.AccentContainer), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.24))).Children(func() {
					kit.GlobeIcon.StandardView(p.AccentOnContainer).Style(s.NoShrink(true))
					ui.Text(net).Style(s.Font(cd.mono), s.FontSize(small), s.FontWeight(kit.WeightMedium), s.TextColor(p.AccentOnContainer), s.SingleLine(true))
				})
			}
		})
	}
	if text := strings.TrimSpace(req.Command); text != "" {
		box := cd.scroll(108)
		kit.AgentPixelBracketSurface(box, cd.dark, p, tones, false)
		box.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(7), s.Align(s.Start), s.MinWidth(0)).Children(func() {
				ui.Text("$").Style(s.Font(cd.mono), s.FontSize(code), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true), s.NoShrink(true))
				kit.RenderApprovalText(p, tones, cd.tx, kit.ApprovalTextRenderOpts{Key: "command", Text: text, Font: cd.mono, FontSize: code, TextColor: p.Text})
			})
		})
	}
}

// scroll is a part of a card that scrolls once it is higher than most.
func (cd card) scroll(most float32) ui.Element {
	return ui.ScrollView().ScrollbarAxes(false, true).ScrollbarStyle(kit.AgentReqScrollbarStyle(cd.tones)).
		Style(s.Width(s.Fill), s.MaxHeight(most), s.MinWidth(0))
}

// sessionWarning says what it means to allow the request for the session.
func (cd card) sessionWarning() {
	if w := strings.TrimSpace(cd.req.SessionScopeWarning); cd.req.AllowSessionScope && w != "" {
		cd.warning(w)
	}
}

func (cd card) warning(words string) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(7), s.Gap(7), s.Align(s.Start), s.MinWidth(0),
		s.Background(cd.p.WarningContainer), s.BorderWidth(0.5), s.BorderColor(cd.p.Warning.Alpha(0.32))).Children(func() {
		kit.InfoIcon.StandardView(cd.p.WarningOnContainer).Style(s.Margin(1, 0, 0, 0), s.NoShrink(true))
		ui.Text(words).Style(s.FontSize(kit.FontLabel), s.TextColor(cd.p.WarningOnContainer), s.Grow(1), s.MinWidth(0)).Selectable()
	})
}

// button is one of the answers on a card. Its label is what it shows beside
// what more has.
type button struct {
	label           string
	primary, danger bool
	tip             string
	do              func()
	more            func()
}

func (cd card) button(b button, busy bool) ui.Element {
	btn := kit.AgentReqActionButton(kit.AgentReqButtonOpts{
		Palette: cd.p, Tones: cd.tones, Surface: cd.surf, Label: b.label,
		Primary: b.primary, Danger: b.danger, Disabled: busy, OnClick: b.do,
	})
	if b.tip != "" {
		btn.Tooltip(b.tip)
	}
	btn.Children(func() {
		label := ui.Text(b.label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(cd.p.Text), s.SingleLine(true))
		switch {
		case b.primary:
			label.Style(s.FontWeight(kit.WeightStrong), s.TextColor(cd.p.AccentOnSolid))
		case b.danger:
			label.Style(s.TextColor(cd.tones.Secondary))
			if !busy {
				btn.Group()
				label.Style(s.GroupHover(s.TextColor(cd.p.DangerOnContainer)), s.GroupPressed(s.TextColor(cd.p.DangerOnContainer)))
			}
		}
		if b.more != nil {
			b.more()
		}
	})
	return btn
}

// footer is the row of a card's answers: no on the left, and the ways to say
// yes on the right.
func (cd card) footer(no func(), yes func(busy bool)) {
	live.From(live.Of(cd.busy), func(busy bool) {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
			cd.button(button{label: cd.tx.AgentReqDecline(), danger: true, do: no, more: cd.escapeKey}, busy).Style(s.Margin(0, 0, 0, -7))
			ui.Box().Style(s.Grow(1), s.MinWidth(4))
			ui.Row().Style(s.Wrap(true), s.Gap(6), s.Align(s.Center), s.Justify(s.End), s.Shrink(1), s.MinWidth(0)).Children(func() { yes(busy) })
		})
	})
}

func (cd card) escapeKey() { kit.AgentRenderKeycap(cd.dark, cd.p, cd.tones, "Esc", false) }

func (cd card) decline() { cd.answer(agentproto.RequestDecision{Action: "decline"}) }

// allowOrDecline are the answers to a request: yes for once, for the session,
// or always by the rule the agent suggests, and no.
func (cd card) allowOrDecline(rule string) (yes, no func()) {
	once := func() { cd.allow(agentproto.RequestDecision{Action: "accept"}) }
	cd.footer(cd.decline, func(busy bool) {
		if cd.req.AllowSessionScope {
			if rule != "" {
				cd.button(button{label: cd.tx.AgentReqAllowAlwaysRule(), do: func() {
					cd.answer(agentproto.RequestDecision{Action: rule, GrantScope: "session"})
				}}, busy)
			}
			cd.button(button{label: cd.tx.AgentReqAllowSession(), tip: strings.TrimSpace(cd.req.SessionScopeWarning), do: func() {
				cd.answer(agentproto.RequestDecision{Action: "acceptForSession", GrantScope: "session"})
			}}, busy)
		}
		cd.isPrimary(cd.button(button{label: cd.tx.AgentReqAllowOnce(), primary: true, do: once, more: cd.returnKey}, busy))
	})
	return once, cd.decline
}

// permissionDetails shows the folders, hosts and system rights a request wants.
func (cd card) permissionDetails() {
	wants, p, tones := cd.req.Permissions, cd.p, cd.tones
	if wants == nil || len(wants.ReadRoots)+len(wants.WriteRoots)+len(wants.NetworkHosts)+len(wants.MacOSSummary) == 0 {
		return
	}
	size := cd.host.ScaledCardMonoFont(kit.FontCaption)
	chip := func(icon kit.IconRef, ink, ground, edge, words s.Color, text string, font s.Attr) {
		ui.Row().Style(s.Padding(3, 8), s.Radius(6), s.Gap(5), s.Align(s.Center), s.MaxWidth(s.Percent(100)), s.MinWidth(0),
			s.Background(ground), s.BorderWidth(0.5), s.BorderColor(edge)).Children(func() {
			icon.StandardView(ink).Style(s.NoShrink(true))
			ui.Text(text).Style(font, s.FontSize(size), s.FontWeight(kit.WeightMedium), s.TextColor(words),
				s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
		})
	}
	mono := s.Font(cd.mono)
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
		for _, root := range wants.ReadRoots {
			chip(kit.FileDocIcon, p.InfoOnContainer, p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, pathfmt.ShortenHome(root), mono)
		}
		for _, root := range wants.WriteRoots {
			chip(kit.DiffIcon, p.AccentOnContainer, p.AccentContainer, p.Accent.Alpha(0.26), p.AccentOnContainer, pathfmt.ShortenHome(root), mono)
		}
		for _, host := range wants.NetworkHosts {
			chip(kit.GlobeIcon, p.AccentOnContainer, p.AccentContainer, p.Accent.Alpha(0.28), p.AccentOnContainer, host, mono)
		}
		for _, note := range wants.MacOSSummary {
			chip(kit.InfoIcon, tones.Secondary, cd.surf.SegmentTrackBg, tones.CardBorder, p.Text, note, s.Of())
		}
	})
}

// permissions asks for rights, for this turn or for the whole session.
func (cd card) permissions() (yes, no func()) {
	req, tx := cd.req, cd.tx
	whole := live.Of(func() bool { return req.AllowSessionScope && cd.draft().scopeSession() })
	yes = func() {
		scope := "turn"
		if whole() {
			scope = "session"
		}
		cd.allow(agentproto.RequestDecision{Action: "accept", GrantScope: scope})
	}
	body(8, func() {
		cd.reason(kit.FontLabel)
		cd.permissionDetails()
		ui.Box().Style(s.Width(s.Fill), s.Margin(3, 0, 0, 0)).Children(func() {
			cd.footer(cd.decline, func(busy bool) {
				if req.AllowSessionScope {
					cd.scope(whole, busy)
				}
				live.From(whole, func(whole bool) {
					label := tx.AgentReqAllowOnce()
					if whole {
						label = tx.AgentReqAllowSession()
					}
					cd.isPrimary(cd.button(button{label: label, primary: true, do: yes, more: cd.returnKey}, busy))
				})
			})
		})
	})
	return yes, cd.decline
}

// scope chooses between this turn and the whole session.
func (cd card) scope(whole func() bool, busy bool) {
	height, inner := float32(26), float32(22)
	if kit.UsesTouchControls() {
		height, inner = 40, 36
	}
	box := ui.Row().Style(s.Height(height), s.Padding(2), s.Radius(9), s.Gap(2), s.Align(s.Center), s.NoShrink(true))
	kit.AgentTrayFieldSurface(box, cd.dark, cd.p, cd.tones)
	picked := s.Of(s.Background(cd.surf.SegmentActiveBg))
	if cd.dark {
		picked = s.Of(s.Background(s.RGB(255, 255, 255).Alpha(0.14)), s.BorderWidth(0.5), s.BorderColor(s.RGB(255, 255, 255).Alpha(0.16)))
	}
	part := func(label string, session bool) {
		on, off := func() bool { return whole() == session }, func() bool { return whole() != session }
		btn := ui.ButtonBase().Label(label).AccessSelected(on).Disabled(busy).
			OnClick(func() {
				kit.PlayTouchHapticSelection()
				cd.draft().setScopeSession(session)
			}).
			Style(s.Height(inner), s.Padding(0, 10), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
				s.When(on, picked), s.When(off, kit.Hovered(s.Background(cd.surf.RowHover)), s.Pressed(s.Background(cd.p.Pressed)))).
			Children(func() {
				ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true),
					s.TextColor(cd.tones.Secondary), s.When(on, s.TextColor(cd.surf.SegmentActiveFg)))
			})
		if !busy {
			kit.ApplyTouchPressScale(btn, 0.95, false)
		}
	}
	box.Children(func() {
		part(cd.tx.AgentReqScopeTurn(), false)
		part(cd.tx.AgentReqScopeSession(), true)
	})
}

// toolArguments shows what a tool call gets.
func (cd card) toolArguments() {
	if text := strings.TrimSpace(cd.req.ToolArguments); text != "" {
		box := ui.Box().Style(s.Width(s.Fill), s.Padding(7, 10))
		kit.AgentPixelBracketSurface(box, cd.dark, cd.p, cd.tones, false)
		box.Children(func() {
			kit.RenderApprovalText(cd.p, cd.tones, cd.tx, kit.ApprovalTextRenderOpts{
				Key: "arguments", Text: text, Font: cd.mono, FontSize: kit.FontLabel, TextColor: cd.tones.Secondary,
			}).Style(s.Width(s.Fill))
		})
	}
}

// toolCall asks to use a tool, or has the user do what the tool should and tell
// what came of it.
func (cd card) toolCall() (yes, no func()) {
	req, p := cd.req, cd.p
	name := strings.TrimSpace(req.ToolName)
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 14, 10, 14), s.Gap(8)).Children(func() {
		if name != "" {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.ExtensionIcon.StandardView(p.Accent).Style(s.NoShrink(true))
				ui.Text(req.ToolName).Style(s.Font(cd.mono), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
			})
		}
		cd.reason(kit.FontLabel)
		cd.toolArguments()
		if strings.HasPrefix(name, "mcp__") || strings.TrimSpace(req.Reason) != "" {
			cd.sessionWarning()
			yes, no = cd.allowOrDecline("")
			return
		}
		run := func() {
			cd.allow(agentproto.RequestDecision{Action: "accept", Answers: BuildDynamicToolAnswers(cd.draft())})
		}
		cd.field(field{key: "output", tray: true, hint: cd.tx.AgentReqDynamicToolOutputPlaceholder(), label: cd.tx.AgentReqDynamicToolTitle(), done: run})
		cd.footer(cd.decline, func(busy bool) {
			cd.isPrimary(cd.button(button{label: cd.tx.AgentReqDynamicToolRunAllow(), primary: true, do: run, more: cd.returnKey}, busy))
		})
		yes, no = run, cd.decline
	})
	return yes, no
}

// field is a text the user fills in, kept in the draft as the answer to key.
type field struct {
	key, hint, label string
	secret           bool
	// tray gives it the ground of the card's other boxes, for one that is no
	// field of a form.
	tray bool
	// wrong tells that the text will not do.
	wrong func() bool
	done  func()
}

func (cd card) field(f field) {
	live.Else(&f.wrong, false)
	text := live.Copy(func() string {
		if v := cd.draft().answersFor(f.key); len(v) > 0 {
			return v[0]
		}
		return ""
	})
	box := ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.MinWidth(0), s.Radius(8))
	if !f.tray {
		ground := s.RGB(255, 255, 255).Alpha(0.92)
		if cd.dark {
			ground = s.RGB(255, 255, 255).Alpha(0.055)
		}
		box.Style(s.MinHeight(34), s.Padding(6, 10), s.Background(ground), s.BorderWidth(0.75), s.BorderColor(cd.tones.CardBorder))
	} else {
		box.Style(s.Padding(6, 9))
		kit.AgentTrayFieldSurface(box, cd.dark, cd.p, cd.tones)
	}
	box.Style(s.FocusWithin(s.BorderWidth(1), s.BorderColor(cd.surf.ComposerFocusEdge)),
		s.When(live.Of(f.wrong), s.FocusWithin(s.BorderWidth(1), s.BorderColor(cd.p.Danger.Alpha(0.75))), s.BorderWidth(1), s.BorderColor(cd.p.Danger.Alpha(0.75))))
	box.Children(func() {
		in := ui.TextInputBase(text).Placeholder(f.hint).OnChange(func() {
			if v := text.Peek(); v != "" {
				cd.draft().setAnswers(f.key, []string{v})
			} else {
				cd.draft().deleteAnswers(f.key)
			}
		}).OnSubmit(f.done).OnTextKey(cd.escapes)
		if f.secret {
			in.Password(true)
		}
		in.Label(f.label).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(cd.p.Text), s.PlaceholderColor(cd.tones.Tertiary))
	})
}

// escapes has Escape in a field go back to the message box.
func (cd card) escapes(k ui.TextKey) bool {
	if k.Key != ui.KeyEscape {
		return false
	}
	cd.host.FocusComposer(cd.blockID)
	return true
}

// nothingToAnswer is a question without one, which can only be sent back.
func (cd card) nothingToAnswer() (yes, no func()) {
	send := func() {
		cd.allow(agentproto.RequestDecision{Action: "accept", Answers: map[string][]string{}})
	}
	cancel := func() { cd.answer(agentproto.RequestDecision{Action: "cancel"}) }
	body(8, func() {
		live.From(live.Of(cd.busy), func(busy bool) {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				kit.AgentReqGhostButton(kit.AgentReqButtonOpts{
					Palette: cd.p, Surface: cd.surf, Label: cd.tx.AgentReqCancel(), Disabled: busy, OnClick: cancel,
				}).Style(s.Margin(0, 0, 0, -7)).Children(func() {
					ui.Text(cd.tx.AgentReqCancel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(cd.tones.Secondary), s.SingleLine(true))
					cd.escapeKey()
				})
				cd.isPrimary(cd.button(button{label: cd.tx.AgentReqSubmit(), primary: true, do: send, more: cd.returnKey}, busy))
			})
		})
	})
	return send, cancel
}
