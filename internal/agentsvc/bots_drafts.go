//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/apphub"
	"kong/locales"
)

// A call that sends mail or a message waits as a draft in the bot's chat. The
// user edits it there and sends or discards it.

// botDraft is a draft with the call it came from.
type botDraft struct {
	Draft     agentproto.BotDraft `json:"draft"`
	AppID     string              `json:"app_id"`
	AccountID string              `json:"account_id,omitempty"`
	Tool      string              `json:"tool"`
	Arguments map[string]any      `json:"arguments"`
	Fields    apphub.Draft        `json:"fields"`
	// Sums has the hash of each file that goes with it, as it was when the bot wrote the draft.
	Sums        map[string]string `json:"sums,omitempty"`
	CreatedAtMs int64             `json:"created_at_ms"`
	// Sending is set while the app works on it, so a second Send does nothing.
	Sending bool `json:"-"`
}

var errBotDraftGone = &agentproto.BotInvalidError{Field: "draft_id", Reason: "this draft was sent or discarded already"}

// addBotDraft keeps a call as a draft and shows its card in the bot's chat.
func (s *Service) addBotDraft(b agentproto.Bot, c botAppCall) error {
	f, args := *c.info.Draft, c.Arguments
	d := agentproto.BotDraft{
		ID: newBotRandomID("draft_", 10), Kind: f.Kind, State: agentproto.BotDraftOpen, App: c.info.App.Name, CatalogID: c.info.App.CatalogID,
		To: textList(args[f.To]), ToName: strings.TrimSpace(c.RecipientName), Cc: textList(args[f.Cc]), Bcc: textList(args[f.Bcc]),
		Subject: plainText(args[f.Subject]), Body: plainText(args[f.Body]), Files: fileNames(args[f.Files]),
	}
	if len(c.info.App.Accounts) > 1 {
		if acc, ok := c.info.App.Account(c.accountID); ok {
			d.Account = acc.Label
		}
	}
	if d.Body == "" && f.HTML != "" {
		if text, err := botPageText([]byte(plainText(args[f.HTML]))); err == nil {
			d.Body = text
		}
	}
	d.Reply = f.Kind == agentproto.BotDraftEmail && (f.Subject == "" || len(d.To)+len(d.Cc)+len(d.Bcc) == 0)
	if n := len([]rune(d.Body)); n > agentproto.MaxBotDraftBodyRunes {
		return &agentproto.BotInvalidError{Field: "arguments", Reason: "the text is too long for a draft"}
	}
	_, sums, err := s.fillInFiles(args)
	if err != nil {
		return err
	}
	m := s.bots
	m.mu.Lock()
	if m.meta.Drafts == nil {
		m.meta.Drafts = map[string][]*botDraft{}
	}
	list := append(m.meta.Drafts[b.ID], &botDraft{Draft: d, AppID: c.info.App.ID, AccountID: c.accountID, Tool: c.Tool, Arguments: args, Fields: f, Sums: sums, CreatedAtMs: s.currentTime().UnixMilli()})
	if n := len(list) - agentproto.MaxBotDrafts; n > 0 {
		list = slices.Delete(list, 0, n)
	}
	m.meta.Drafts[b.ID] = list
	err = s.saveBotsLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	s.emitBotDraft(b, d)
	// A turn the user started ends with a message that notifies them.
	alone := !s.TurnUserDirected(b.ChatSessionID)
	s.noteBotMessage(b, botMessageNote{text: firstNonEmptyString(d.Subject, firstLine(d.Body)), unread: alone, tell: alone})
	return nil
}

func (s *Service) emitBotDraft(b agentproto.Bot, d agentproto.BotDraft) {
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:      agentproto.SchedulerModuleBot,
		EventKind:   agentproto.BotEventDraft,
		Title:       firstNonEmptyString(d.Subject, firstLine(d.Body)),
		CreatedAtMs: s.currentTime().UnixMilli(),
		Bot:         &agentproto.BotEventDetail{BotID: b.ID, Draft: &d},
	})
	s.notifyBotsChangedSoon()
}

// AnswerBotDraft sends a draft as the user left it, or discards it. A draft
// the app did not take stays open, so the user can try again.
func (s *Service) AnswerBotDraft(ctx context.Context, in agentproto.BotDraftAnswerInput) error {
	b, ok := s.Bot(in.BotID)
	if !ok {
		return agentproto.ErrBotNotFound
	}
	m := s.bots
	m.mu.Lock()
	list := m.meta.Drafts[b.ID]
	i := slices.IndexFunc(list, func(d *botDraft) bool { return d.Draft.ID == in.DraftID })
	if i < 0 || list[i].Draft.State != agentproto.BotDraftOpen || list[i].Sending {
		m.mu.Unlock()
		return errBotDraftGone
	}
	kept := list[i]
	d, args := kept.edited(in)
	if in.Send && strings.TrimSpace(d.Body) == "" && len(d.Files) == 0 && !d.Reply {
		m.mu.Unlock()
		return &agentproto.BotInvalidError{Field: "body", Reason: "write something first"}
	}
	kept.Sending = in.Send
	m.mu.Unlock()

	var err error
	d.State = agentproto.BotDraftDiscarded
	if in.Send {
		d.State = agentproto.BotDraftSent
		err = s.sendBotDraft(ctx, b, kept, args)
	}
	m.mu.Lock()
	kept.Sending = false
	if err == nil {
		// Sent or dropped, the call is not needed again.
		kept.Draft, kept.Arguments = d, nil
		err = s.saveBotsLocked()
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	s.emitBotDraft(b, d)
	return nil
}

func (s *Service) sendBotDraft(ctx context.Context, b agentproto.Bot, k *botDraft, args map[string]any) error {
	inputs, sums, err := s.fillInFiles(args)
	if err != nil {
		return err
	}
	for path, sum := range sums {
		if k.Sums[path] != sum {
			// The user agreed to what they saw. The next Send is about the new file.
			s.bots.mu.Lock()
			k.Sums = sums
			s.bots.mu.Unlock()
			return errors.New(locales.In(b.Language).BotsDraftFileChanged(filepath.Base(path)))
		}
	}
	res, err := s.bots.apps.Call(ctx, b.ChatSessionID, k.AppID, k.AccountID, k.Tool, inputs)
	if err == nil && res.Error {
		err = errors.New(firstNonEmptyString(firstLine(res.Text), k.Draft.App+" did not send it"))
	}
	return err
}

// maxDraftsInBlock is how many recent drafts the bot block names.
const maxDraftsInBlock = 8

// botDraftLines tells the bot what became of its drafts in the last days.
func (s *Service) botDraftLines(botID string) []string {
	m := s.bots
	since := s.currentTime().AddDate(0, 0, -3).UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, k := range slices.Backward(m.meta.Drafts[botID]) {
		if len(out) == maxDraftsInBlock || k.CreatedAtMs < since {
			break
		}
		d := k.Draft
		line := "- " + strconv.Quote(firstNonEmptyString(d.Subject, agentproto.TruncateRunes(firstLine(d.Body), 80)))
		if to := firstNonEmptyString(d.ToName, strings.Join(d.To, ", ")); to != "" {
			line += " to " + to
		}
		switch {
		case d.State == agentproto.BotDraftSent && d.Edited:
			line += ": the user changed it and sent it"
		case d.State == agentproto.BotDraftSent:
			line += ": sent"
		case d.State == agentproto.BotDraftDiscarded:
			line += ": discarded, not sent"
		default:
			line += ": waiting for the user"
		}
		out = append(out, line)
	}
	slices.Reverse(out)
	return out
}

// edited applies the user's changes to the draft and to the call behind it.
// What they left alone stays exactly as the bot wrote it.
func (k *botDraft) edited(in agentproto.BotDraftAnswerInput) (agentproto.BotDraft, map[string]any) {
	d, args := k.Draft, make(map[string]any, len(k.Arguments))
	for name, v := range k.Arguments {
		args[name] = v
	}
	people := func(field string, next *[]string, shown *[]string) {
		if next == nil || field == "" {
			return
		}
		list := textList(toAny(*next))
		if slices.Equal(list, *shown) {
			return
		}
		*shown, d.Edited = list, true
		switch {
		case len(list) == 0:
			delete(args, field)
		case k.Fields.Kind == agentproto.BotDraftMessage:
			args[field] = list[0]
		default:
			args[field] = toAny(list)
		}
	}
	people(k.Fields.To, in.To, &d.To)
	people(k.Fields.Cc, in.Cc, &d.Cc)
	people(k.Fields.Bcc, in.Bcc, &d.Bcc)
	if in.Subject != nil && k.Fields.Subject != "" && *in.Subject != d.Subject {
		d.Subject, d.Edited = strings.Join(strings.Fields(*in.Subject), " "), true
		args[k.Fields.Subject] = d.Subject
	}
	if in.Body != nil && *in.Body != d.Body {
		d.Body, d.Edited = *in.Body, true
		args[k.Fields.Body] = d.Body
		delete(args, k.Fields.HTML)
	}
	return d, args
}

func plainText(v any) string {
	text, _ := v.(string)
	return strings.TrimSpace(text)
}

// textList reads recipients: one, a list, or one line with commas.
func textList(v any) []string {
	var out []string
	switch v := v.(type) {
	case string:
		for part := range strings.SplitSeq(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	case []any:
		for _, e := range v {
			if text := plainText(e); text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

func toAny(list []string) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = v
	}
	return out
}

// fileNames names the attachments of a draft.
func fileNames(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, e := range list {
		f, _ := e.(map[string]any)
		if content, ok := f["content"].(map[string]any); ok && plainText(content["$file"]) != "" && plainText(f["filename"]) == "" {
			out = append(out, filepath.Base(plainText(content["$file"])))
			continue
		}
		for _, key := range []string{"filename", "fileName", "name", "title"} {
			if name := plainText(f[key]); name != "" {
				out = append(out, name)
				break
			}
		}
	}
	return out
}
