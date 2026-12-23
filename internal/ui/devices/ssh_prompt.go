package devices

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/hostsys"
	"kong/internal/pathfmt"
	"kong/internal/transport/sshaskpass"
	"kong/internal/ui/kit"
)

var (
	reKeygenRemoveTarget = regexp.MustCompile(`ssh-keygen[^\n]*-R\s+["']?([^"'\s]+)["']?`)
	reChangedHostTarget  = regexp.MustCompile(`(?i)Host key for ([^\s]+) has changed`)
)

func (e *SSHPromptEntry) resolve(resp sshaskpass.Response) {
	e.doneOnce.Do(func() {
		e.replyCh <- resp
		close(e.replyCh)
	})
}

func newSSHPromptCenter(h Host) SSHPromptCenter {
	return SSHPromptCenter{
		notifyFn: func() {
			if h != nil && h.RuntimeReady() {
				mygo.RunOnMain(h.InvalidateAllWindows)
			}
		},
		targetFn: func(serverID string) string {
			if h == nil || serverID == "" {
				return ""
			}
			return h.SSHTargetHintForHost(serverID)
		},
	}
}

// ExtractKnownHostsTargetFromEndpoint formats a host or [host]:port known_hosts token for ep.
func ExtractKnownHostsTargetFromEndpoint(ep string) string {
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

// HandlerForHost returns an sshaskpass.PromptHandler scoped to serverID and hostLabel.
func (p *SSHPromptCenter) HandlerForHost(serverID, hostLabel string) sshaskpass.PromptHandler {
	return func(ctx context.Context, pr sshaskpass.Prompt) (sshaskpass.Response, error) {
		id := pr.ID
		if id == "" {
			id = fmt.Sprintf("sshprompt-%d", time.Now().UnixNano())
		}
		var hint string
		if p.targetFn != nil {
			hint = p.targetFn(serverID)
		}
		entry := &SSHPromptEntry{
			id:            id,
			serverID:      serverID,
			hostLabel:     kit.DisplayHostLabel(hostLabel),
			sshTargetHint: hint,
			prompt:        pr,
			DialogOpen:    true,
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

func (p *SSHPromptCenter) removeEntry(id string) {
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

func (p *SSHPromptCenter) activeEntry() *SSHPromptEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return nil
	}
	return p.queue[0]
}

// PendingCount returns the number of queued SSH askpass prompts.
func (p *SSHPromptCenter) PendingCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue)
}

func resolveKnownHostsRemovalTarget(entry *SSHPromptEntry) (target, knownHostsFile string) {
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

func (d *Controller) removeOffendingHostKeyAsync(entry *SSHPromptEntry) {
	d.SSHPrompts.mu.Lock()
	if entry.removingHostKey {
		d.SSHPrompts.mu.Unlock()
		return
	}
	target, khFile := resolveKnownHostsRemovalTarget(entry)
	if target == "" {
		entry.ErrText = d.host.Msg().SshPromptErrMissingHostTarget()
		d.SSHPrompts.mu.Unlock()
		d.host.InvalidateAllWindows()
		return
	}
	entry.removingHostKey = true
	entry.ErrText = ""
	serverID := entry.serverID
	d.SSHPrompts.mu.Unlock()
	d.host.InvalidateAllWindows()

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
			d.SSHPrompts.mu.Lock()
			entry.removingHostKey = false
			if err != nil {
				detail := strings.TrimSpace(string(out))
				if detail == "" {
					detail = err.Error()
				}
				entry.ErrText = detail
				d.SSHPrompts.mu.Unlock()
				d.host.InvalidateAllWindows()
				return
			}
			d.SSHPrompts.mu.Unlock()
			entry.resolve(sshaskpass.Response{Canceled: true})
			d.SSHPrompts.removeEntry(entry.id)
			if serverID != "" {
				d.host.RetryRemoteHostAsync(serverID)
			}
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(done)
		} else {
			done()
		}
	}()
}

// RenderSSHPromptOverlay renders the active interactive SSH prompt dialog when queued.
func (d *Controller) RenderSSHPromptOverlay(c *ui.Context, p kit.Palette) {
	entry := d.SSHPrompts.activeEntry()
	if entry == nil {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	cancelPrompt := func() {
		entry.DialogOpen = false
		entry.resolve(sshaskpass.Response{Canceled: true})
		d.SSHPrompts.removeEntry(entry.id)
		d.host.InvalidateAllWindows()
	}

	submitValue := func(val string) {
		entry.DialogOpen = false
		entry.resolve(sshaskpass.Response{Value: val})
		d.SSHPrompts.removeEntry(entry.id)
		d.host.InvalidateAllWindows()
	}

	entry.DialogOpen = true
	ui.DialogBase(c.Key("ssh-prompt-"+entry.id), &entry.DialogOpen, func(backdrop, panel ui.Element) {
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
		sheet, bodyMaxH := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: borderCol, DesktopRadius: 12, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "ssh-prompt-" + entry.id, Sheet: sheet, Open: &entry.DialogOpen, OnDismiss: cancelPrompt, BaseAlpha: scrimAlpha, BorderColor: borderCol}) {
			return
		}
		btnH := d.host.TouchControlSize(c, 30)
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
							ui.Text(c, tx.SshPromptHostKeyNewTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
							target := kit.FirstNonEmptyString(entry.prompt.Host, hostHeader)
							ui.Text(c, tx.SshPromptHostKeyNewDesc(target)).FontSize(kit.FontBody).TextColor(p.Muted)
						})
						ui.Column(c).FillWidth().Padding(10, 12).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.09)).Gap(4).Children(func() {
							if entry.prompt.KeyType != "" {
								ui.Text(c, entry.prompt.KeyType).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted)
							}
							fp := kit.FirstNonEmptyString(entry.prompt.Fingerprint, entry.prompt.RawPrompt)
							ui.Text(c, fp).FontSize(kit.FontLabel).Font(d.host.MonoFontFamily()).TextColor(p.Text)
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
							ui.Text(c, tx.SshPromptHostKeyChangedTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Danger)
						})
						ui.Text(c, tx.SshPromptHostKeyChangedDesc(kit.FirstNonEmptyString(hostHeader, entry.sshTargetHint))).FontSize(kit.FontBody).TextColor(p.Text)
						ui.Column(c).FillWidth().Padding(10, 12).Radius(8).Background(p.Danger.Alpha(.08)).Border(1, p.Danger.Alpha(.25)).Gap(4).Selectable().Children(func() {
							if entry.prompt.KnownHostsLine != "" {
								ui.Text(c, tx.SshPromptOffendingKey(pathfmt.ShortenHomeInText(entry.prompt.KnownHostsLine))).FontSize(kit.FontLabel).Font(d.host.MonoFontFamily()).TextColor(p.Text)
							}
							if entry.prompt.Fingerprint != "" {
								ui.Text(c, entry.prompt.Fingerprint).FontSize(kit.FontLabel).Font(d.host.MonoFontFamily()).TextColor(p.Muted)
							}
						})
						if entry.ErrText != "" {
							kit.ServerErrorRow(c, "ssh-prompt-err-"+entry.id, p, tx, entry.ErrText, func() {
								entry.ErrText = ""
								d.host.InvalidateAllWindows()
							})
						}
						ui.Row(c).Gap(8).FillWidth().Justify(ui.End).Children(func() {
							kit.SettingsButton(c, "ssh-prompt-cancel-"+entry.id, p, tx.ServerCancel()).MinHeight(btnH).OnClick(cancelPrompt)
							kit.SettingsDangerButton(c, "ssh-prompt-remove-kh-"+entry.id, p, tx.SshPromptRemoveOldKey()).
								MinHeight(btnH).Disabled(entry.removingHostKey).
								OnClick(func() { d.removeOffendingHostKeyAsync(entry) })
						})

					case sshaskpass.KindFIDOTouch:
						if entry.prompt.TouchOnly {
							ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
								kit.RenderPixelStateDot(c, 10, p.Accent, p.Accent.Mix(ui.Hex("#ffffff"), .3), true, d.host.MotionDisabled(c))
								ui.Column(c).Grow(1).Gap(4).Children(func() {
									ui.Text(c, tx.SshPromptTouchKeyTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
									desc := tx.SshPromptTouchKeyDesc()
									if hostHeader != "" {
										desc = hostHeader + " · " + desc
									}
									ui.Text(c, desc).FontSize(kit.FontBody).TextColor(p.Muted)
								})
							})
							if entry.prompt.RawPrompt != "" {
								ui.Text(c, pathfmt.ShortenHomeInText(entry.prompt.RawPrompt)).FontSize(kit.FontLabel).TextColor(p.Muted)
							}
							ui.Row(c).Gap(8).FillWidth().Justify(ui.End).Children(func() {
								kit.SettingsButton(c, "ssh-prompt-cancel-"+entry.id, p, tx.ServerCancel()).MinHeight(btnH).OnClick(cancelPrompt)
							})
						} else {
							d.renderSecretPromptBody(c, secretPromptBodyArgs{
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
						d.renderSecretPromptBody(c, secretPromptBodyArgs{
							p: p, entry: entry, title: tx.SshPromptPassphraseTitle(),
							subtitle: subtitle, confirmLabel: tx.SshPromptUnlock(),
							onSubmit: submitValue, onCancel: cancelPrompt,
						})

					case sshaskpass.KindOTP:
						subtitle := pathfmt.ShortenHomeInText(entry.prompt.RawPrompt)
						if hostHeader != "" && !strings.Contains(subtitle, hostHeader) {
							subtitle = hostHeader + " — " + subtitle
						}
						d.renderSecretPromptBody(c, secretPromptBodyArgs{
							p: p, entry: entry, title: tx.SshPromptOTPTitle(),
							subtitle: subtitle, confirmLabel: tx.SshPromptVerify(),
							onSubmit: submitValue, onCancel: cancelPrompt,
						})

					default:
						subtitle := pathfmt.ShortenHomeInText(entry.prompt.RawPrompt)
						if entry.prompt.Host != "" {
							subtitle = tx.SshPromptPasswordDesc(entry.prompt.Host)
						}
						d.renderSecretPromptBody(c, secretPromptBodyArgs{
							p: p, entry: entry, title: tx.SshPromptPasswordTitle(),
							subtitle: subtitle, confirmLabel: tx.SshPromptContinue(),
							onSubmit: submitValue, onCancel: cancelPrompt,
						})
					}
				})
			})
		})
	})
	if !entry.DialogOpen {
		cancelPrompt()
	}
}

type secretPromptBodyArgs struct {
	p            kit.Palette
	entry        *SSHPromptEntry
	title        string
	subtitle     string
	confirmLabel string
	onSubmit     func(string)
	onCancel     func()
}

func (d *Controller) renderSecretPromptBody(c *ui.Context, args secretPromptBodyArgs) {
	p, entry, title, subtitle, confirmLabel, onSubmit, onCancel :=
		args.p, args.entry, args.title, args.subtitle, args.confirmLabel, args.onSubmit, args.onCancel
	tx := d.host.Tx(c)
	ui.Column(c).Gap(5).Children(func() {
		ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
		if subtitle != "" {
			ui.Text(c, subtitle).FontSize(kit.FontBody).TextColor(p.Muted)
		}
	})
	in := kit.SettingsTextField(c, "ssh-prompt-secret-"+entry.id, &entry.InputValue, title, "", 0).
		FillWidth().AutoFocus().OnSubmit(func() {
		onSubmit(entry.InputValue)
	})
	if entry.prompt.Secret {
		in.Password()
	}
	btnH := d.host.TouchControlSize(c, 30)
	ui.Row(c).Gap(8).FillWidth().Justify(ui.End).Children(func() {
		kit.SettingsButton(c, "ssh-prompt-cancel-"+entry.id, p, tx.ServerCancel()).MinHeight(btnH).OnClick(onCancel)
		kit.SettingsPrimaryButton(c, "ssh-prompt-submit-"+entry.id, p, confirmLabel).MinHeight(btnH).OnClick(func() {
			onSubmit(entry.InputValue)
		})
	})
}
