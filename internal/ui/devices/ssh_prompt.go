package devices

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/childproc"
	"kong/internal/pathfmt"
	"kong/internal/transport/sshaskpass"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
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
		entry.ErrText = d.host.Tx().SshPromptErrMissingHostTarget()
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
		cmd := childproc.Command(ctx, "ssh-keygen", args...)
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

// sshPrompt is a question of ssh, which its dialog asks the user.
type sshPrompt struct {
	*Controller
	p     kit.Palette
	tx    locales.Messages
	entry *SSHPromptEntry
}

// RenderSSHPromptOverlay asks what ssh wants to know, one question at a time.
func (d *Controller) RenderSSHPromptOverlay(p kit.Palette) {
	live.From(d.SSHPrompts.activeEntry, func(entry *SSHPromptEntry) {
		if entry != nil {
			sshPrompt{d, p, d.host.Tx(), entry}.render()
		}
	})
}

func (q sshPrompt) answer(r sshaskpass.Response) {
	q.entry.DialogOpen = false
	q.entry.resolve(r)
	q.SSHPrompts.removeEntry(q.entry.id)
	q.host.InvalidateAllWindows()
}

func (q sshPrompt) cancel() { q.answer(sshaskpass.Response{Canceled: true}) }

func (q sshPrompt) submit(value string) { q.answer(sshaskpass.Response{Value: value}) }

func (q sshPrompt) render() {
	entry, dark := q.entry, kit.Theme().Dark
	_, _, _, _, _, _, _, ground := kit.SettingsSurfacesFor(kit.Theme())
	edge := s.Palette.Text.Alpha(kit.MapBoolFloat(dark, .18, .13))
	if entry.prompt.Kind == sshaskpass.KindHostKeyChanged {
		edge = q.p.Danger.Alpha(.45)
	}
	entry.DialogOpen = true
	kit.Dialog(live.Field(func() *bool { return &entry.DialogOpen }), kit.DialogOpts{
		Key:   "ssh-prompt-" + entry.id,
		Width: 420, Radius: 12, Top: 18, Side: 18, Bottom: 18, Gap: 14,
		Ground: ground, Edge: edge, Shade: kit.MapBoolFloat(dark, .58, .30), Shadow: kit.DialogShadow(kit.MapBoolFloat(dark, .54, .26)),
		Shut: q.cancel,
	}, func(_ ui.Element, room kit.DialogRoom) {
		ui.Shortcut(0, ui.KeyEscape, q.cancel)
		ui.ScrollView().Key("ssh-prompt-scroll-"+entry.id).Style(s.Width(s.Fill), live.Style(func() s.Attr { return s.MaxHeight(room.Height()) }), s.Shrink(1)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(q.asks)
		})
	})
	live.Sync(func() {
		if !entry.DialogOpen {
			q.cancel()
		}
	})
}

// computer is what the question is about, as the user calls it.
func (q sshPrompt) computer() string {
	return kit.FirstNonEmptyString(q.entry.hostLabel, q.entry.prompt.Host)
}

// asks draws the question by its kind.
func (q sshPrompt) asks() {
	tx, asked := q.tx, q.entry.prompt
	words := pathfmt.ShortenHomeInText(asked.RawPrompt)
	switch asked.Kind {
	case sshaskpass.KindHostKeyNew:
		q.newComputer()
	case sshaskpass.KindHostKeyChanged:
		q.changedComputer()
	case sshaskpass.KindFIDOTouch:
		if asked.TouchOnly {
			q.touchKey(words)
			return
		}
		q.secret(tx.SshPromptSecurityKeyPINTitle(), words, tx.SshPromptUnlock())
	case sshaskpass.KindPassphrase:
		if asked.KeyPath != "" {
			words = tx.SshPromptPassphraseDesc(pathfmt.ShortenHomeInText(asked.KeyPath))
		}
		q.secret(tx.SshPromptPassphraseTitle(), words, tx.SshPromptUnlock())
	case sshaskpass.KindOTP:
		if name := q.computer(); name != "" && !strings.Contains(words, name) {
			words = name + " — " + words
		}
		q.secret(tx.SshPromptOTPTitle(), words, tx.SshPromptVerify())
	default:
		if asked.Host != "" {
			words = tx.SshPromptPasswordDesc(asked.Host)
		}
		q.secret(tx.SshPromptPasswordTitle(), words, tx.SshPromptContinue())
	}
}

func (q sshPrompt) title(words string, color s.Color) {
	ui.Text(words).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(color))
}

// code is a line to compare letter by letter.
func (q sshPrompt) code(words string, color s.Color) {
	ui.Text(words).Style(s.FontSize(kit.FontLabel), live.Style(func() s.Attr { return s.Font(q.host.MonoFontFamily()) }), s.TextColor(color))
}

// newComputer asks whether a computer that was never met is the right one.
func (q sshPrompt) newComputer() {
	p, tx, asked := q.p, q.tx, q.entry.prompt
	_, _, _, _, _, track, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	ui.Column().Style(s.Gap(6)).Children(func() {
		q.title(tx.SshPromptHostKeyNewTitle(), p.Text)
		ui.Text(tx.SshPromptHostKeyNewDesc(kit.FirstNonEmptyString(asked.Host, q.computer()))).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
	})
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Background(track), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.09)), s.Gap(4)).Children(func() {
		if asked.KeyType != "" {
			ui.Text(asked.KeyType).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted))
		}
		q.code(kit.FirstNonEmptyString(asked.Fingerprint, asked.RawPrompt), p.Text)
	})
	trust := func() { q.submit("yes") }
	q.buttons(func() {
		kit.SettingsPrimaryButton("ssh-prompt-trust-"+q.entry.id, p, tx.SshPromptTrustConnect()).Style(s.MinHeight(kit.WorkspaceControlSize(30))).OnClick(trust)
	})
	ui.Shortcut(0, ui.KeyEnter, trust)
}

// changedComputer warns that a known computer shows another key than before.
func (q sshPrompt) changedComputer() {
	p, tx, entry := q.p, q.tx, q.entry
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		kit.StatusErrorIcon.StandardView(p.Danger)
		q.title(tx.SshPromptHostKeyChangedTitle(), p.Danger)
	})
	ui.Text(tx.SshPromptHostKeyChangedDesc(kit.FirstNonEmptyString(q.computer(), entry.sshTargetHint))).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text))
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Background(p.Danger.Alpha(.08)), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(.25)), s.Gap(4)).Selectable().Children(func() {
		if line := entry.prompt.KnownHostsLine; line != "" {
			q.code(tx.SshPromptOffendingKey(pathfmt.ShortenHomeInText(line)), p.Text)
		}
		if mark := entry.prompt.Fingerprint; mark != "" {
			q.code(mark, p.Muted)
		}
	})
	live.From(func() string { return entry.ErrText }, func(why string) {
		if why != "" {
			kit.ServerErrorRow("ssh-prompt-err-"+entry.id, p, tx, why, func() {
				entry.ErrText = ""
				q.host.InvalidateAllWindows()
			})
		}
	})
	q.buttons(func() {
		kit.SettingsDangerButton("ssh-prompt-remove-kh-"+entry.id, p, tx.SshPromptRemoveOldKey()).
			Style(s.MinHeight(kit.WorkspaceControlSize(30))).Disabled(live.Of(func() bool { return entry.removingHostKey })).
			OnClick(func() { q.removeOffendingHostKeyAsync(entry) })
	})
}

// touchKey waits for a touch of the security key.
func (q sshPrompt) touchKey(words string) {
	p, tx := q.p, q.tx
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		kit.RenderPixelStateDot(10, p.Accent, p.Accent.Mix(s.Hex("#ffffff"), .3), true, kit.MotionContextDisabled())
		ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
			q.title(tx.SshPromptTouchKeyTitle(), p.Text)
			says := tx.SshPromptTouchKeyDesc()
			if name := q.computer(); name != "" {
				says = name + " · " + says
			}
			ui.Text(says).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
		})
	})
	if words != "" {
		ui.Text(words).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
	}
	q.buttons(func() {})
}

// buttons is the row under a question: Cancel, and what goes on.
func (q sshPrompt) buttons(on func()) {
	ui.Row().Style(s.Gap(8), s.Width(s.Fill), s.Justify(s.End)).Children(func() {
		kit.SettingsButton("ssh-prompt-cancel-"+q.entry.id, q.p, q.tx.ServerCancel()).Style(s.MinHeight(kit.WorkspaceControlSize(30))).OnClick(q.cancel)
		on()
	})
}

// secret asks for a password, a code or a PIN.
func (q sshPrompt) secret(title, words, confirm string) {
	p, entry := q.p, q.entry
	ui.Column().Style(s.Gap(5)).Children(func() {
		q.title(title, p.Text)
		if words != "" {
			ui.Text(words).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
		}
	})
	send := func() { q.submit(entry.InputValue) }
	kit.SettingsTextField("ssh-prompt-secret-"+entry.id, live.Field(func() *string { return &entry.InputValue }), title, "", 0).
		Password(entry.prompt.Secret).OnSubmit(send).Style(s.Width(s.Fill)).AutoFocus()
	q.buttons(func() {
		kit.SettingsPrimaryButton("ssh-prompt-submit-"+entry.id, p, confirm).Style(s.MinHeight(kit.WorkspaceControlSize(30))).OnClick(send)
	})
}
