package main

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/hostsys"
	"kong/internal/transport/sshaskpass"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

var (
	reKeygenRemoveTarget = regexp.MustCompile(`ssh-keygen[^\n]*-R\s+["']?([^"'\s]+)["']?`)
	reChangedHostTarget  = regexp.MustCompile(`(?i)Host key for ([^\s]+) has changed`)
)

type sshPromptEntry struct {
	id              string
	serverID        string
	hostLabel       string
	sshTargetHint   string
	prompt          sshaskpass.Prompt
	inputValue      string
	errText         string
	removingHostKey bool
	dialogOpen      bool
	replyCh         chan sshaskpass.Response
	doneOnce        sync.Once
}

func (e *sshPromptEntry) resolve(resp sshaskpass.Response) {
	e.doneOnce.Do(func() {
		e.replyCh <- resp
		close(e.replyCh)
	})
}

type sshPromptCenter struct {
	mu       sync.Mutex
	queue    []*sshPromptEntry
	notifyFn func()
	targetFn func(serverID string) string
}

func newSSHPromptCenter(a *app) sshPromptCenter {
	return sshPromptCenter{
		notifyFn: func() {
			if a != nil && a.winLifecycle.runtimeReady {
				mygo.RunOnMain(a.invalidateAllWindows)
			}
		},
		targetFn: func(serverID string) string {
			if a == nil || serverID == "" {
				return ""
			}
			a.gw.mu.RLock()
			defer a.gw.mu.RUnlock()
			if st := a.gw.nodes[serverID]; st != nil {
				for _, ep := range st.record.Endpoints {
					if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
						return extractKnownHostsTargetFromEndpoint(ep)
					}
				}
			}
			return ""
		},
	}
}

func extractKnownHostsTargetFromEndpoint(ep string) string {
	u, err := url.Parse(strings.TrimSpace(ep))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := u.Hostname()
	port := u.Port()
	if port != "" && port != "22" {
		return fmt.Sprintf("[%s]:%s", host, port)
	}
	return host
}

func (p *sshPromptCenter) HandlerForHost(serverID, hostLabel string) sshaskpass.PromptHandler {
	return func(ctx context.Context, pr sshaskpass.Prompt) (sshaskpass.Response, error) {
		id := pr.ID
		if id == "" {
			id = fmt.Sprintf("sshprompt-%d", time.Now().UnixNano())
		}
		var hint string
		if p.targetFn != nil {
			hint = p.targetFn(serverID)
		}
		entry := &sshPromptEntry{
			id:            id,
			serverID:      serverID,
			hostLabel:     strings.TrimSpace(hostLabel),
			sshTargetHint: hint,
			prompt:        pr,
			dialogOpen:    true,
			replyCh:       make(chan sshaskpass.Response, 1),
		}

		p.mu.Lock()
		p.queue = append(p.queue, entry)
		notify := p.notifyFn
		p.mu.Unlock()
		if notify != nil {
			notify()
		}

		select {
		case resp := <-entry.replyCh:
			p.removeEntry(entry.id)
			return resp, nil
		case <-ctx.Done():
			entry.resolve(sshaskpass.Response{Canceled: true})
			p.removeEntry(entry.id)
			return sshaskpass.Response{Canceled: true}, ctx.Err()
		}
	}
}

func (p *sshPromptCenter) removeEntry(id string) {
	p.mu.Lock()
	removed := false
	for i, e := range p.queue {
		if e.id == id {
			p.queue = append(p.queue[:i], p.queue[i+1:]...)
			removed = true
			break
		}
	}
	notify := p.notifyFn
	p.mu.Unlock()
	if removed && notify != nil {
		notify()
	}
}

func (p *sshPromptCenter) activeEntry() *sshPromptEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return nil
	}
	return p.queue[0]
}

func (p *sshPromptCenter) PendingCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue)
}

func resolveKnownHostsRemovalTarget(entry *sshPromptEntry) (target, knownHostsFile string) {
	if entry == nil {
		return "", ""
	}
	raw := entry.prompt.RawPrompt
	if m := reKeygenRemoveTarget.FindStringSubmatch(raw); len(m) == 2 {
		target = strings.TrimSpace(m[1])
	}
	if target == "" {
		if m := reChangedHostTarget.FindStringSubmatch(raw); len(m) == 2 {
			target = strings.TrimSpace(m[1])
		}
	}
	if target == "" && entry.prompt.Host != "" {
		target = strings.TrimSpace(entry.prompt.Host)
		if idx := strings.LastIndex(target, "@"); idx >= 0 {
			target = target[idx+1:]
		}
	}
	if target == "" {
		target = strings.TrimSpace(entry.sshTargetHint)
	}

	if lineSpec := strings.TrimSpace(entry.prompt.KnownHostsLine); lineSpec != "" {
		if colon := strings.LastIndexByte(lineSpec, ':'); colon > 0 {
			knownHostsFile = lineSpec[:colon]
		}
	}
	return target, knownHostsFile
}

func (a *app) removeOffendingHostKeyAsync(entry *sshPromptEntry) {
	a.subsystems.sshPrompts.mu.Lock()
	if entry.removingHostKey {
		a.subsystems.sshPrompts.mu.Unlock()
		return
	}
	target, khFile := resolveKnownHostsRemovalTarget(entry)
	if target == "" {
		entry.errText = a.msg().SshPromptErrMissingHostTarget()
		a.subsystems.sshPrompts.mu.Unlock()
		a.invalidateAllWindows()
		return
	}
	entry.removingHostKey = true
	entry.errText = ""
	serverID := entry.serverID
	a.subsystems.sshPrompts.mu.Unlock()
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		args := []string{"-R", target}
		if khFile != "" {
			args = append([]string{"-f", khFile}, args...)
		}
		cmd := exec.CommandContext(ctx, "ssh-keygen", args...)
		hostsys.HideCmdWindow(cmd)
		out, err := cmd.CombinedOutput()
		done := func() {
			a.subsystems.sshPrompts.mu.Lock()
			entry.removingHostKey = false
			if err != nil {
				detail := strings.TrimSpace(string(out))
				if detail == "" {
					detail = err.Error()
				}
				entry.errText = detail
				a.subsystems.sshPrompts.mu.Unlock()
				a.invalidateAllWindows()
				return
			}
			a.subsystems.sshPrompts.mu.Unlock()
			// Dismiss the current failed prompt and trigger an immediate reconnect
			// so the new host key is presented cleanly as KindHostKeyNew.
			entry.resolve(sshaskpass.Response{Canceled: true})
			a.subsystems.sshPrompts.removeEntry(entry.id)
			if serverID != "" {
				a.retryRemoteHostAsync(serverID)
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(done)
		} else {
			done()
		}
	}()
}

func (a *app) sshPromptOverlay(c *ui.Context, p kit.Palette) {
	entry := a.subsystems.sshPrompts.activeEntry()
	if entry == nil {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	cancelPrompt := func() {
		entry.dialogOpen = false
		entry.resolve(sshaskpass.Response{Canceled: true})
		a.subsystems.sshPrompts.removeEntry(entry.id)
		a.invalidateAllWindows()
	}

	submitValue := func(val string) {
		entry.dialogOpen = false
		entry.resolve(sshaskpass.Response{Value: val})
		a.subsystems.sshPrompts.removeEntry(entry.id)
		a.invalidateAllWindows()
	}

	entry.dialogOpen = true
	ui.DialogBase(c.Key("ssh-prompt-"+entry.id), &entry.dialogOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderCol := t.Text.Alpha(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderCol = t.Text.Alpha(.18)
		}
		if entry.prompt.Kind == sshaskpass.KindHostKeyChanged {
			borderCol = p.Danger.Alpha(.45)
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: borderCol, desktopRadius: 12, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "ssh-prompt-" + entry.id, sheet: sheet, open: &entry.dialogOpen, onDismiss: cancelPrompt, baseAlpha: scrimAlpha, borderColor: borderCol}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancelPrompt)

			hostHeader := entry.hostLabel
			if hostHeader == "" {
				hostHeader = entry.prompt.Host
			}

			ui.Scroll(c.Key("ssh-prompt-scroll-" + entry.id)).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
				ui.Column(c).FillWidth().Gap(12).Children(func() {
					switch entry.prompt.Kind {
					case sshaskpass.KindHostKeyNew:
						ui.Column(c).Gap(6).Children(func() {
							ui.Text(c, tx.SshPromptHostKeyNewTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
							target := firstNonEmptyString(entry.prompt.Host, hostHeader)
							ui.Text(c, tx.SshPromptHostKeyNewDesc(target)).FontSize(12.5).TextColor(p.Muted)
						})
						ui.Column(c).FillWidth().Padding(10, 12).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.09)).Gap(4).Children(func() {
							if entry.prompt.KeyType != "" {
								ui.Text(c, entry.prompt.KeyType).FontSize(11).FontWeight(600).TextColor(p.Muted)
							}
							fp := firstNonEmptyString(entry.prompt.Fingerprint, entry.prompt.RawPrompt)
							ui.Text(c, fp).FontSize(12).Font(a.monoFontFamily()).TextColor(p.Text)
						})
						ui.Row(c).Gap(8).FillWidth().Justify(ui.End).Children(func() {
							kit.SettingsButton(c, "ssh-prompt-cancel-"+entry.id, p, tx.ServerCancel()).MinHeight(btnH).OnClick(cancelPrompt)
							kit.SettingsPrimaryButton(c, "ssh-prompt-trust-"+entry.id, p, tx.SshPromptTrustConnect()).MinHeight(btnH).
								OnClick(func() { submitValue("yes") })
						})
						c.OnShortcut(0, ui.KeyEnter, func() { submitValue("yes") })

					case sshaskpass.KindHostKeyChanged:
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							kit.StatusErrorIcon.StandardView(c, p.Danger)
							ui.Text(c, tx.SshPromptHostKeyChangedTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Danger)
						})
						ui.Text(c, tx.SshPromptHostKeyChangedDesc(firstNonEmptyString(hostHeader, entry.sshTargetHint))).FontSize(12.5).TextColor(p.Text)
						ui.Column(c).FillWidth().Padding(10, 12).Radius(8).Background(p.Danger.Alpha(.08)).Border(1, p.Danger.Alpha(.25)).Gap(4).Selectable().Children(func() {
							if entry.prompt.KnownHostsLine != "" {
								ui.Text(c, tx.SshPromptOffendingKey(pathfmt.ShortenHomeInText(entry.prompt.KnownHostsLine))).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Text)
							}
							if entry.prompt.Fingerprint != "" {
								ui.Text(c, entry.prompt.Fingerprint).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted)
							}
						})
						if entry.errText != "" {
							serverErrorRow(c, "ssh-prompt-err-"+entry.id, p, tx, entry.errText, func() {
								entry.errText = ""
								a.invalidateAllWindows()
							})
						}
						ui.Row(c).Gap(8).FillWidth().Justify(ui.End).Children(func() {
							kit.SettingsButton(c, "ssh-prompt-cancel-"+entry.id, p, tx.ServerCancel()).MinHeight(btnH).OnClick(cancelPrompt)
							kit.SettingsDangerButton(c, "ssh-prompt-remove-kh-"+entry.id, p, tx.SshPromptRemoveOldKey()).
								MinHeight(btnH).Disabled(entry.removingHostKey).
								OnClick(func() { a.removeOffendingHostKeyAsync(entry) })
						})

					case sshaskpass.KindFIDOTouch:
						if entry.prompt.TouchOnly {
							ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
								kit.RenderPixelStateDot(c, 10, p.Accent, p.Accent.Mix(ui.Hex("#ffffff"), .3), true, a.agentMotionDisabled(c))
								ui.Column(c).Grow(1).Gap(4).Children(func() {
									ui.Text(c, tx.SshPromptTouchKeyTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
									desc := tx.SshPromptTouchKeyDesc()
									if hostHeader != "" {
										desc = hostHeader + " · " + desc
									}
									ui.Text(c, desc).FontSize(12.5).TextColor(p.Muted)
								})
							})
							if entry.prompt.RawPrompt != "" {
								ui.Text(c, pathfmt.ShortenHomeInText(entry.prompt.RawPrompt)).FontSize(11.5).TextColor(p.Muted)
							}
							ui.Row(c).Gap(8).FillWidth().Justify(ui.End).Children(func() {
								kit.SettingsButton(c, "ssh-prompt-cancel-"+entry.id, p, tx.ServerCancel()).MinHeight(btnH).OnClick(cancelPrompt)
							})
						} else {
							a.renderSecretPromptBody(c, secretPromptBodyArgs{
								p: p, entry: entry, title: tx.SshPromptSecurityKeyPINTitle(),
								subtitle: pathfmt.ShortenHomeInText(entry.prompt.RawPrompt), confirmLabel: tx.SshPromptUnlock(),
								onSubmit: submitValue, onCancel: cancelPrompt,
							})
						}

					case sshaskpass.KindPassphrase:
						subtitle := pathfmt.ShortenHomeInText(entry.prompt.RawPrompt)
						if entry.prompt.KeyPath != "" {
							subtitle = tx.SshPromptPassphraseDesc(pathfmt.ShortenHomeInText(entry.prompt.KeyPath))
						}
						a.renderSecretPromptBody(c, secretPromptBodyArgs{
							p: p, entry: entry, title: tx.SshPromptPassphraseTitle(),
							subtitle: subtitle, confirmLabel: tx.SshPromptUnlock(),
							onSubmit: submitValue, onCancel: cancelPrompt,
						})

					case sshaskpass.KindOTP:
						subtitle := pathfmt.ShortenHomeInText(entry.prompt.RawPrompt)
						if hostHeader != "" && !strings.Contains(subtitle, hostHeader) {
							subtitle = hostHeader + " — " + subtitle
						}
						a.renderSecretPromptBody(c, secretPromptBodyArgs{
							p: p, entry: entry, title: tx.SshPromptOTPTitle(),
							subtitle: subtitle, confirmLabel: tx.SshPromptVerify(),
							onSubmit: submitValue, onCancel: cancelPrompt,
						})

					default: // KindPassword and any unknown askpass prompt
						subtitle := pathfmt.ShortenHomeInText(entry.prompt.RawPrompt)
						if entry.prompt.Host != "" {
							subtitle = tx.SshPromptPasswordDesc(entry.prompt.Host)
						}
						a.renderSecretPromptBody(c, secretPromptBodyArgs{
							p: p, entry: entry, title: tx.SshPromptPasswordTitle(),
							subtitle: subtitle, confirmLabel: tx.SshPromptContinue(),
							onSubmit: submitValue, onCancel: cancelPrompt,
						})
					}
				})
			})
		})
	})
	if !entry.dialogOpen {
		cancelPrompt()
	}
}

type secretPromptBodyArgs struct {
	p            kit.Palette
	entry        *sshPromptEntry
	title        string
	subtitle     string
	confirmLabel string
	onSubmit     func(string)
	onCancel     func()
}

func (a *app) renderSecretPromptBody(c *ui.Context, args secretPromptBodyArgs) {
	p, entry, title, subtitle, confirmLabel, onSubmit, onCancel :=
		args.p, args.entry, args.title, args.subtitle, args.confirmLabel, args.onSubmit, args.onCancel
	tx := a.tx(c)
	ui.Column(c).Gap(5).Children(func() {
		ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(p.Text)
		if subtitle != "" {
			ui.Text(c, subtitle).FontSize(12.5).TextColor(p.Muted)
		}
	})
	in := kit.SettingsTextField(c, "ssh-prompt-secret-"+entry.id, &entry.inputValue, title, "", 0).
		FillWidth().AutoFocus().OnSubmit(func() {
		onSubmit(entry.inputValue)
	})
	if entry.prompt.Secret {
		in.Password()
	}
	btnH := a.touchControlSize(c, 30)
	ui.Row(c).Gap(8).FillWidth().Justify(ui.End).Children(func() {
		kit.SettingsButton(c, "ssh-prompt-cancel-"+entry.id, p, tx.ServerCancel()).MinHeight(btnH).OnClick(onCancel)
		kit.SettingsPrimaryButton(c, "ssh-prompt-submit-"+entry.id, p, confirmLabel).MinHeight(btnH).OnClick(func() {
			onSubmit(entry.inputValue)
		})
	})
}

func (a *app) renderGlobalRemoteModals(c *ui.Context, p kit.Palette, inSettingsWindow bool) {
	bothOpen := a.win != nil && !a.win.IsDestroyed() && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed()
	// Remote desktop dialogs render in whichever window launched them, even when
	// Settings is also open on the Devices page.
	rd := a.remoteDesktopState()
	hasDedicatedWin := a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed()
	isEmbedded := rd.connMeta.embeddedRPBlockID != ""
	if !inSettingsWindow && rd.open && isEmbedded {
		a.syncRemoteDesktopNativeInteraction()
	}
	renderDesktopHere := !bothOpen || (rd.connMeta.openInSettings == inSettingsWindow)
	if renderDesktopHere {
		a.remoteDesktopHostPickerDialog(c, p)
		if !hasDedicatedWin && !isEmbedded {
			a.remoteDesktopDialog(c, p)
		}
	}
	if bothOpen {
		onRemoteSettings := a.settings.selected >= 0 &&
			a.settings.selected < len(settingsCategories) &&
			settingsCategories[a.settings.selected].id == "devices"
		if inSettingsWindow != onRemoteSettings {
			return
		}
	}
	a.remoteFolderPickerOverlay(c, p)
	a.sshPromptOverlay(c, p)
	a.remoteHostEditorDialog(c, p)
	a.renderPlatformQRScanner(c, p)
}
