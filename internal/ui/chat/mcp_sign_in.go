package chat

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// claudeMCPAuthPromptState is an MCP server that a chat needs the user to sign
// in to.
type claudeMCPAuthPromptState struct {
	SessionID  string
	ServerName string
	// AuthURL is the page to sign in on, once the agent named it.
	AuthURL string
	// callbackURL is where that page ended, which the user pastes.
	callbackURL string
	busy        bool
	errMsg      string
}

type claudeSessionPromptsState struct {
	dismissedCompact map[string]int64                     // sessionID -> session.UpdatedAt dismissed
	McpAuthPrompts   map[string]*claudeMCPAuthPromptState // sessionID+"\x00"+serverName -> pending external MCP OAuth prompt
}

func ClaudeMCPAuthPromptKey(sessionID, serverName string) string {
	return strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(serverName)
}

func (a *Controller) ClaudeMCPAuthPromptsForSession(sessionID string) []*claudeMCPAuthPromptState {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || len(a.State.ClaudePrompts.McpAuthPrompts) == 0 {
		return nil
	}
	var out []*claudeMCPAuthPromptState
	for _, p := range a.State.ClaudePrompts.McpAuthPrompts {
		if p != nil && p.SessionID == sid {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].ServerName) < strings.ToLower(out[j].ServerName)
	})
	return out
}

func (a *Controller) RecordClaudeMCPAuthRequired(sessionID, serverName string) {
	sid := strings.TrimSpace(sessionID)
	srv := strings.TrimSpace(serverName)
	if sid == "" || srv == "" {
		return
	}
	if a.State.ClaudePrompts.McpAuthPrompts == nil {
		a.State.ClaudePrompts.McpAuthPrompts = make(map[string]*claudeMCPAuthPromptState)
	}
	k := ClaudeMCPAuthPromptKey(sid, srv)
	if a.State.ClaudePrompts.McpAuthPrompts[k] == nil {
		a.State.ClaudePrompts.McpAuthPrompts[k] = &claudeMCPAuthPromptState{SessionID: sid, ServerName: srv}
	}
}

func (a *Controller) sessionDriver(sessionID string) string {
	if sess, ok := a.AgentFindSession(sessionID); ok {
		if eff := strings.TrimSpace(sess.EffectiveEngine()); eff != "" {
			return eff
		}
	}
	return agentproto.EngineClaude
}

// mcpAsk asks the computer of a chat about the sign-in to one of its MCP
// servers, and runs done with the page to sign in on if that is the answer.
func (a *Controller) mcpAsk(serverID string, prompt *claudeMCPAuthPromptState, method string, more map[string]any, done func(sid, link string)) {
	home, rawSessionID := kit.SplitServerEntityID(prompt.SessionID)
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID && home != gateway.LocalServerID {
		sid = home
	}
	k := ClaudeMCPAuthPromptKey(prompt.SessionID, prompt.ServerName)
	prompt.busy, prompt.errMsg = true, ""

	finish := func(link string, err error) {
		a.Host.RunOnCodexBinaryMain(func() {
			if p := a.State.ClaudePrompts.McpAuthPrompts[k]; p != nil {
				p.busy = false
				if err != nil {
					p.errMsg = err.Error()
				} else {
					done(sid, strings.TrimSpace(link))
				}
			}
			a.Host.InvalidateAllWindows()
		})
	}
	if !a.gwMgr.HasControlBackendFor(sid) {
		finish("", errors.New(a.Host.Tx().ServerDisconnected()))
		return
	}
	params := map[string]any{"driver": a.sessionDriver(prompt.SessionID), "session_id": rawSessionID, "server_name": prompt.ServerName}
	for name, v := range more {
		params[name] = v
	}
	go func() {
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		err := a.gwMgr.CallServerNode(context.Background(), sid, "provider.mcp."+method, params, &out)
		finish(out.AuthURL, err)
	}()
}

func (a *Controller) forgetMCPPrompt(prompt *claudeMCPAuthPromptState) {
	delete(a.State.ClaudePrompts.McpAuthPrompts, ClaudeMCPAuthPromptKey(prompt.SessionID, prompt.ServerName))
}

func (a *Controller) StopClaudeTaskForSession(blockID, taskID string) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || strings.TrimSpace(blk.SessionID) == "" || strings.TrimSpace(taskID) == "" {
		return
	}
	sid, rawSessionID := kit.SplitServerEntityID(blk.SessionID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		a.Host.QueueToast("error", a.Host.Tx().ServerDisconnected(), "")
		return
	}
	driver := a.sessionDriver(blk.SessionID)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := a.chatPort().StopTask(ctx, sid, driver, rawSessionID, taskID); err != nil {
			a.AgentRunMain(func() {
				a.Host.QueueErrorToast(err)
				a.Host.InvalidateAllWindows()
			})
		}
	})
}

// mcpPrompts are the MCP servers of the chat that wait for the user to sign in,
// unless the agent asks about one on its own.
func (u setup) mcpPrompts() []*claudeMCPAuthPromptState {
	prompts := u.ClaudeMCPAuthPromptsForSession(u.sid())
	if len(prompts) == 0 {
		return nil
	}
	if driver := u.driver(); driver != agentproto.EngineClaude && !u.Host.ProviderCapabilitiesForServer(u.server(), driver).SupportsMCPOAuth {
		return nil
	}
	if sv := u.Sv; sv != nil && len(sv.PendingRequests) > 0 && ResolvePendingRequestItemFallback(sv, sv.PendingRequests[0]).Kind == agentproto.PendingRequestMcpElicitation {
		return nil
	}
	return prompts
}

func (u setup) mcpSignIns() {
	live.Each(func() []*claudeMCPAuthPromptState {
		if u.driver() == agentproto.EngineClaude && u.claude(u.server()).Text != "" {
			return nil
		}
		return u.mcpPrompts()
	}, func(p *claudeMCPAuthPromptState) string { return p.ServerName }, func(name string, _ func() *claudeMCPAuthPromptState) {
		k := ClaudeMCPAuthPromptKey(u.sid(), name)
		if prompt := live.Which(func() *claudeMCPAuthPromptState { return u.State.ClaudePrompts.McpAuthPrompts[k] }); prompt != nil {
			u.mcpSignIn(prompt)
		}
	})
}

// mcpSignIn asks the user to sign in to one server, and then for the address
// the page to sign in on ends on.
func (u setup) mcpSignIn(prompt *claudeMCPAuthPromptState) {
	name, chat := "mcp-"+prompt.ServerName, u.paneChatServerID(u.Blk)
	busy := func() bool { return prompt.busy }
	act := func(label string, variant kit.NoticeActionVariant, off func() bool, run func()) {
		live.From(off, func(off bool) { u.noticeButton(name, noticeAction{Label: label, Variant: variant, Off: off, Run: run}) })
	}
	words := func() {
		kit.AgentMcpIcon.StandardView(u.P.Accent).Style(s.NoShrink(true))
		ui.Text(live.Of(func() string {
			text := u.Tx.ClaudeBannerMCPAuthFmt(prompt.ServerName)
			if prompt.errMsg != "" {
				text += " · " + prompt.errMsg
			}
			return text
		})).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(u.P.Text), s.Grow(1), s.MinWidth(0))
	}
	dismiss := func() {
		u.noticeButton(name, noticeAction{Label: u.Tx.ClaudeBannerDismissAction(), Run: func() { u.forgetMCPPrompt(prompt) }})
	}
	starts := func() {
		act(u.Tx.ClaudeBannerMCPAuthSignIn(), kit.NoticeActionAccentTint, busy, func() {
			u.mcpAsk(chat, prompt, "authenticate", nil, func(sid, link string) {
				prompt.AuthURL = link
				if link != "" && u.Host.RuntimeReady() {
					u.AgentOpenInternalURL(u.Blk.ID, sid, link)
				}
			})
		})
		act(u.Tx.ClaudeBannerMCPReconnectAction(), kit.NoticeActionNeutral, busy, func() {
			u.mcpAsk(chat, prompt, "reconnect", nil, func(string, string) { u.forgetMCPPrompt(prompt) })
		})
	}
	finishes := func() {
		finish := func() {
			if at := strings.TrimSpace(prompt.callbackURL); at != "" {
				u.mcpAsk(chat, prompt, "oauth_callback", map[string]any{"callback_url": at}, func(string, string) { u.forgetMCPPrompt(prompt) })
			}
		}
		high := kit.MapBoolFloat(kit.UsesTouchControls(), 28, 24)
		kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &prompt.callbackURL }))).
			Placeholder(u.Tx.ClaudeBannerMCPAuthCallbackPlaceholder()).OnSubmit(finish).Label(u.Tx.ClaudeBannerMCPAuthFinish()).
			Style(s.Grow(1), s.MinWidth(120), s.Height(high), s.PaddingX(10), s.Radius(high/2), s.FontSize(kit.FontLabel), s.TextColor(u.P.Text),
				s.PlaceholderColor(u.P.Muted), s.Background(u.P.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(u.Tones.CardBorder))
		u.noticeButton(name, noticeAction{Label: u.Tx.AgyBannerOpenLinkAction(), Run: func() { u.AgentOpenInternalURL(u.Blk.ID, chat, prompt.AuthURL) }})
		act(u.Tx.ClaudeBannerMCPAuthFinish(), kit.NoticeActionAccentTint, func() bool { return prompt.busy || strings.TrimSpace(prompt.callbackURL) == "" }, finish)
	}
	type shape struct{ linked, stacked bool }
	live.From(func() shape {
		linked := prompt.AuthURL != ""
		return shape{linked, linked || u.noticesStack()}
	}, func(now shape) {
		box, _ := u.noticeBox(kit.NoticeToneNeutral, now.stacked)
		if !now.stacked {
			box.Style(s.PaddingRight(6)).Children(func() {
				words()
				starts()
				dismiss()
			})
			return
		}
		box.Style(s.Padding(6, 8, 7, 12), s.Gap(6)).Children(func() {
			ui.Row().Style(s.MinWidth(0), s.Gap(7)).Children(func() {
				words()
				dismiss()
			})
			if now.linked {
				ui.Row().Style(s.MinWidth(0), s.Gap(6), s.Wrap(true)).Children(finishes)
			} else {
				u.noticeActs(starts)
			}
		})
	})
}

// antigravityCard waits while the user signs in to Antigravity on a page.
func (u setup) antigravityCard(phase, link func() string, shut func()) {
	stat, sid := &u.State.ProviderStat, u.server()
	box, colors := u.noticeBox(kit.NoticeToneNeutral, true)
	type acting struct {
		link    string
		stacked bool
	}
	acts := func(link string) func() {
		return func() {
			if link != "" {
				u.noticeButton("agy", u.opens(u.Tx.AgyBannerOpenLinkAction(), sid, link))
				u.noticeButton("agy", noticeAction{Label: u.Tx.AgyBannerCopyLinkAction(), Run: copies(link)})
			}
			u.noticeButton("agy", noticeAction{Label: u.Tx.CodexBinCancelAction(), Run: u.auth(u.Host.RunAntigravityAuthRPCForServer, sid, agentproto.EngineAntigravity, "cancel", 10*time.Second)})
		}
	}
	box.Style(s.Padding(7, 8, 7, 12), s.Gap(6)).Children(func() {
		live.From(func() acting { return acting{link(), u.noticesStack()} }, func(now acting) {
			ui.Row().Style(s.Gap(7), s.MinWidth(0)).Children(func() {
				kit.RenderPixelOrbitSpinner(11, u.T.Dark, u.P, kit.MotionContextDisabled())
				ui.Text(live.Of(func() string {
					switch phase() {
					case agentproto.AntigravityAuthPhaseStarting:
						return u.Tx.AgyStatusStartingAuth()
					case agentproto.AntigravityAuthPhaseVerifying:
						return u.Tx.AgyStatusVerifyingAuth()
					}
					return u.Tx.AgyStatusWaitingAuth()
				})).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(colors.Text), s.Grow(1), s.MinWidth(0))
				if !now.stacked {
					acts(now.link)()
				}
				kit.NoticeCloseButton(u.P, u.Tx.AgentDismissNotice(), u.Tones.Secondary, shut)
			})
			if now.stacked {
				u.noticeActs(acts(now.link))
			}
		})
		live.Show(func() bool { return phase() == agentproto.AntigravityAuthPhaseWaiting }, func() {
			submit := func() {
				if at := strings.TrimSpace(stat.AntigravityCallbackIn); at != "" {
					u.Host.RunAntigravityAuthRPCForServer(sid, "provider.auth.callback", map[string]any{"driver": agentproto.EngineAntigravity, "callback_url": at}, 15*time.Second)
				}
			}
			ui.Row().Style(s.Gap(6), s.MinWidth(0)).Children(func() {
				hint := u.Tx.AgyBannerCallbackPlaceholder()
				kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &stat.AntigravityCallbackIn }))).Placeholder(hint).OnSubmit(submit).Label(hint).
					Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.PaddingX(8), s.Radius(7), s.FontSize(kit.FontLabel), s.TextColor(u.P.Text),
						s.PlaceholderColor(u.Tones.Tertiary), s.Background(u.P.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(u.P.Border))
				label := u.Tx.AgyBannerSubmitCallbackAction()
				ui.ButtonBase().Label(label).Disabled(live.Of(func() bool {
					return strings.TrimSpace(stat.AntigravityCallbackIn) == "" || stat.AgySettings.Busy
				})).Style(s.Height(26), s.PaddingX(10), s.Radius(7), s.NoShrink(true), s.Background(u.P.Accent)).Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(u.P.AccentOnSolid), s.SingleLine(true))
				}).OnClick(submit)
			})
		})
		problem := live.Of(func() string { return pathfmt.ShortenHomeInText(stat.AgySettings.FeedbackErr) })
		live.Show(func() bool { return problem() != "" }, func() {
			ui.Text(problem).Style(s.FontSize(kit.FontLabel), s.TextColor(u.P.Danger)).Selectable()
		})
	})
}

// copies puts text on the clipboard.
func copies(text string) func() { return func() { ui.Current().WriteClipboard(text) } }
