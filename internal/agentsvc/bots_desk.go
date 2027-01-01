//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/agentsvc/botrt"
)

// What a bot's conversation begins with: who it is, its files, what it
// remembers, what the user cares about, the desk, and what was said before, each within its share of
// 16,000 tokens (docs/specs/bot-runtime.md, section 4.1). Kong writes the
// desk from its own records, without a model, so it is always true. No part
// of it tells the bot how to do anything: what a bot can do is in its tools
// and in Kong.

const (
	botGuidanceFile = "guidance.md"
	botGuidancePart = "What this user wants to hear of from you unasked, and what not. It is advice, theirs to change:"
	botOwnWorkPart  = "What you took up for them yourself. They know only what is finished. When they want more of it, work with tell and its id takes it on with what they say; when they do not need it, stop:"
	botNextPart     = "What Kong sends them from you at their next break, or right after your answer once they write to you. You read it when they do. When they ask what is new, say in a word that there is something, and it follows by itself:"
	botEchoPart     = "How they took what you said unasked lately:"
	botBesidePart   = "Beside your turns, this went to them in your name since your last one. Stand by it, and do not say it again:"
	// botDeskNowTokens is the room for the time and for where the user is,
	// which every message brings.
	botDeskNowTokens = 600
	maxEchoLines     = 8
	botEchoFor       = 3 * 24 * time.Hour
)

// botTurnBlock builds the <kong_bot> block for a turn of a bot itself. It is
// rebuilt every turn; a conversation is given it once, and afterwards only
// what changed.
func (s *Service) botTurnBlock(sess agentproto.Session) (string, bool) {
	if sess.BotID == "" || !sess.IsBotChat() {
		return "", false
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return "", false
	}
	now := s.botNow()
	s.bots.mu.Lock()
	routines := s.botRoutineViewsLocked(b.ID)
	offers := slices.Clone(s.bots.meta.Offers[b.ID])
	open := s.bots.presentLocked(s.currentTime())
	cards := s.openCardsLocked(b.ID, now.Add(-botWaitKeep).UnixMilli())
	s.bots.mu.Unlock()
	waiting, decided := s.botAskLines(b, true)

	list := func(title string, lines []string) botrt.Part {
		if len(lines) == 0 {
			return botrt.Part{}
		}
		return botrt.Part{Title: title, Body: strings.Join(lines, "\n")}
	}
	var memory []botrt.Part
	if text, ok := s.botFileText(b.ID, agentproto.BotFileMemory); ok && text != "" {
		memory = append(memory, s.botFilePart(b.ID, agentproto.BotFileMemory, text))
	}
	for _, part := range slices.Concat(s.botMemoryParts(b, sess), s.botLifeParts(b, now), s.botVoiceParts(b), s.botActivityParts(b, sess, now)) {
		memory = append(memory, partOf(part))
	}
	if text, ok := s.botFileText(b.ID, agentproto.BotFileBootstrap); ok && text != "" {
		memory = append(memory, s.botFilePart(b.ID, agentproto.BotFileBootstrap, text))
	}
	// The notes of yesterday and today, newest lines first to stay.
	for _, day := range []time.Time{now.AddDate(0, 0, -1), now} {
		name := agentproto.BotNotesDir + "/" + day.Format("2006-01-02") + ".md"
		if text, ok := s.botFileText(b.ID, name); ok && text != "" {
			part := s.botFilePart(b.ID, name, text)
			part.KeepEnd = true
			memory = append(memory, part)
		}
	}
	groups := []botrt.Group{
		{Name: "files", Budget: botrt.BudgetFiles, Parts: slices.Concat([]botrt.Part{{Title: botWho(b)}}, s.botDeskFiles(b), []botrt.Part{{Title: botGuidancePart, Body: s.BotGuidance().Text}})},
		{Name: "memory", Budget: botrt.BudgetMemory, Parts: memory},
		{Name: "interests", Budget: botrt.BudgetInterests, Parts: []botrt.Part{s.interestsPart(b.ID, botInterestsPart)}},
		{Name: "desk", Budget: botrt.BudgetDesk - botDeskNowTokens, Parts: []botrt.Part{
			list("Your helpers and commands under way. Answer from this when they ask how things are going:", s.botWorkLines(b)),
			list(botOwnWorkPart, s.ownWorkLines(b, now)),
			list("What waits for the user, each on a card in this chat:", append(waiting, cards...)),
			list("What they decided on a card since your last turn:", decided),
			list(botNextPart, s.heldSayingLines(b, true)),
			list("What you hold to tell them later:", s.heldSayingLines(b, false)),
			list(botBesidePart, s.readBotAsides(sess.ID)),
			list("What you offered lately:", botOffersNote(offers)),
			list("Your routines:", botRoutinesNote(routines)),
			list("Your drafts of the last days:", s.botDraftLines(b.ID)),
			list("Devices of theirs with Kong open:", botDevicesNote(open)),
			list("The user's apps, which a helper can use:", botAppsNote(s.knownApps(s.bots.apps.Known()))),
			list("What the phone reported to this computer:", s.botPhoneNote()),
			list("Secrets a helper's commands can use, by name:", botSecretsNote(s.bots.secrets.Known())),
			list(botEchoPart, s.botEchoLines(b, now)),
		}},
		{Name: "before", Budget: botrt.BudgetTalk, Parts: s.botConvBefore(b, sess.ID)},
		{Name: "now", Budget: botDeskNowTokens, Parts: []botrt.Part{
			{Title: botNowLine(now)},
			{Title: s.userSituationText(now)},
		}},
	}
	return botBlockOpen + strings.Join(botrt.Fit(groups), "\n\n") + botBlockClose, true
}

// botWho is the first part of the block: which bot this is.
func botWho(b agentproto.Bot) string {
	var sb strings.Builder
	sb.WriteString("You are " + b.Name + ", a Kong bot.")
	if b.Label != "" {
		sb.WriteString(" Your label: " + strings.TrimSuffix(b.Label, ".") + ".")
	}
	if b.Primary {
		sb.WriteString(" You are the user's primary bot: they come to you first.")
	} else {
		sb.WriteString(" Your job is the one the user gave you.")
	}
	if lang := botLanguageName(b.Language); lang != "" {
		sb.WriteString(" Write to the user in " + lang + ", unless they write to you in another language.")
	}
	return sb.String()
}

// botNowLine says the time and its zone.
func botNowLine(now time.Time) string {
	zone := now.Location().String()
	if zone == "Local" {
		zone = now.Format("MST, UTC-07:00")
	}
	return fmt.Sprintf("Now: %s, time zone %s.", now.Format("Monday 2006-01-02 15:04"), zone)
}

// botDeskFiles is who the bot is and how its user wants things, from its
// files. Each is a part; one that is too long for its share is cut, and says
// so.
func (s *Service) botDeskFiles(b agentproto.Bot) []botrt.Part {
	dir, err := s.bots.files.dir(b.ID)
	if err != nil {
		return nil
	}
	parts := []botrt.Part{{Title: "Your files are in " + dir + ". They are who you are and what you remember, and yours to keep; the user can read and change them too. You see the start of each here. A helper reads and changes them, and bot_memory adds a line to one."}}
	for _, name := range []string{agentproto.BotFileIdentity, agentproto.BotFileSoul, agentproto.BotFileUser, agentproto.BotFileAgents} {
		if text, ok := s.botFileText(b.ID, name); ok && text != "" {
			parts = append(parts, s.botFilePart(b.ID, name, text))
		}
	}
	return parts
}

func (s *Service) botFilePart(botID, name, text string) botrt.Part {
	path, _ := s.bots.files.path(botID, name)
	return botrt.Part{Title: "## " + path, Body: text}
}

// partOf reads a part that was written as a title line and what follows.
func partOf(text string) botrt.Part {
	title, body, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return botrt.Part{Title: title, Body: body}
}

// botRoutinesNote lists a bot's routines, one line each.
func botRoutinesNote(routines []agentproto.BotRoutineView) []string {
	var out []string
	for _, r := range routines {
		line := fmt.Sprintf("- %s (%s)", r.Name, r.ID)
		if !r.Enabled {
			line += ", paused"
		}
		out = append(out, line)
	}
	return out
}

// heldSayingLines is what a bot holds until a break, which goes out after its
// next answer as well, or what it holds for another moment.
func (s *Service) heldSayingLines(b agentproto.Bot, untilBreak bool) []string {
	if s.db == nil {
		return nil
	}
	rows, _ := s.db.ListBotSayings(b.ID, agentproto.BotSayingHeld, 0, 20)
	var out []string
	for _, row := range rows {
		data := readBotSaying(row)
		if atBreak := data.DueMs == 0 && data.Moment == agentproto.BotMomentBreak; atBreak != untilBreak {
			continue
		}
		if untilBreak {
			// Only what it is about: a bot that has the text tells it in its answer,
			// and the user reads it twice.
			out = append(out, "- "+agentproto.TruncateRunes(strings.Join(strings.Fields(firstNonEmptyString(data.Helper, data.Text)), " "), 80))
			continue
		}
		when := "until " + data.Moment
		if data.DueMs > 0 {
			when = "until " + time.UnixMilli(data.DueMs).In(s.botNow().Location()).Format("Mon 15:04")
		}
		out = append(out, fmt.Sprintf("- (%s) %s: %s", row.ID, when, agentproto.TruncateRunes(strings.Join(strings.Fields(data.Text), " "), 160)))
	}
	return out
}

// botEchoLines is how the user took what the bot said of its own accord
// lately, newest first.
func (s *Service) botEchoLines(b agentproto.Bot, now time.Time) []string {
	if s.db == nil {
		return nil
	}
	rows, _ := s.db.ListBotSayings(b.ID, agentproto.BotSayingSaid, now.Add(-botEchoFor).UnixMilli(), 60)
	var out []string
	for _, row := range rows {
		data := readBotSaying(row)
		taken := takenOrLeft(data, now)
		if taken == "" || len(out) >= maxEchoLines {
			continue
		}
		out = append(out, fmt.Sprintf("- %s: %s", botTakenWords(taken), agentproto.TruncateRunes(strings.Join(strings.Fields(data.Text), " "), 120)))
	}
	return out
}

func botTakenWords(taken string) string {
	switch taken {
	case agentproto.BotTakenOpened:
		return "they opened it"
	case agentproto.BotTakenAnswered:
		return "they answered"
	case agentproto.BotTakenActed:
		return "they acted on it"
	case agentproto.BotTakenPutAway:
		return "they put it away unread"
	case agentproto.BotTakenLeft:
		return "they left it unread"
	case agentproto.BotTakenUseful:
		return "they called it useful"
	case agentproto.BotTakenUnneeded:
		return "they called it not needed"
	}
	return taken
}

// botLanguageName names a UI language tag in English for the bot block, or
// returns "" for a tag Kong has no strings for.
func botLanguageName(tag string) string {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-")) {
	case "en", "en-us", "en-gb":
		return "English"
	case "zh-hans", "zh-cn", "zh":
		return "Simplified Chinese"
	default:
		return ""
	}
}

// BotGuidance is the guidance every bot begins with: Kong's text until the
// user changes it, theirs from then on.
func (s *Service) BotGuidance() agentproto.BotGuidance {
	if s == nil || s.bots == nil {
		return agentproto.BotGuidance{Text: botpersona.Guidance}
	}
	data, err := os.ReadFile(s.botGuidancePath())
	if err != nil {
		return agentproto.BotGuidance{Text: botpersona.Guidance}
	}
	text := strings.TrimSpace(strings.ToValidUTF8(string(data), ""))
	return agentproto.BotGuidance{Text: agentproto.TruncateRunes(text, agentproto.MaxBotGuidanceRunes), Edited: true}
}

// SetBotGuidance replaces the guidance. Empty text puts Kong's back.
func (s *Service) SetBotGuidance(text string) (agentproto.BotGuidance, error) {
	if s == nil || s.bots == nil {
		return agentproto.BotGuidance{}, agentproto.ErrBotNotFound
	}
	text = strings.TrimSpace(agentproto.TruncateRunes(strings.ReplaceAll(text, "\r\n", "\n"), agentproto.MaxBotGuidanceRunes))
	path := s.botGuidancePath()
	if text == "" || text == botpersona.Guidance {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return agentproto.BotGuidance{}, err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return agentproto.BotGuidance{}, err
		}
		if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
			return agentproto.BotGuidance{}, err
		}
	}
	s.notifyBotsChanged()
	return s.BotGuidance(), nil
}

func (s *Service) botGuidancePath() string {
	return filepath.Join(s.stateDir, "bots", botGuidanceFile)
}

// addBotGuidance appends one line the user said about what they want to hear
// of. It is written at once, so the next message of every bot has it.
func (s *Service) addBotGuidance(line string) error {
	line = strings.Join(strings.Fields(line), " ")
	if line == "" {
		return nil
	}
	g := s.BotGuidance()
	if strings.Contains(g.Text, line) {
		return nil
	}
	_, err := s.SetBotGuidance(g.Text + "\n- " + line)
	return err
}

// botAppsNote lists the user's apps, one line each.
func botAppsNote(apps []agentproto.BotApp) []string {
	var out []string
	for _, a := range apps {
		line := "- " + a.Name
		if len(a.Accounts) > 1 {
			var labels []string
			for _, acc := range a.Accounts {
				labels = append(labels, acc.Label)
			}
			line += " (accounts: " + strings.Join(labels, ", ") + ")"
		}
		switch a.State() {
		case agentproto.BotAppNeedsAuth:
			line += ": the user has to sign in first"
		case agentproto.BotAppFailed:
			line += ": did not answer the last time"
		}
		out = append(out, line)
	}
	return out
}

// botReachNote is what a helper is told it can reach besides its tools: the
// user's apps, their devices, what the phone reported, and the secrets its
// commands can use. Kong writes it from its records.
func (s *Service) botReachNote() string {
	s.bots.mu.Lock()
	open := s.bots.presentLocked(s.currentTime())
	s.bots.mu.Unlock()
	var parts []string
	list := func(title string, lines []string) {
		if len(lines) > 0 {
			parts = append(parts, title+"\n"+strings.Join(lines, "\n"))
		}
	}
	list("The user's apps:", botAppsNote(s.knownApps(s.bots.apps.Known())))
	list("Devices of theirs with Kong open, and their own apps:", botDevicesNote(open))
	list("What the phone reported to this computer:", s.botPhoneNote())
	list("Secrets a command can use, by name:", botSecretsNote(s.bots.secrets.Known()))
	text, _ := botrt.Cut(strings.Join(parts, "\n"), botReachTokens, false)
	return text
}

// botReachTokens caps what a helper is told it can reach.
const botReachTokens = 800
