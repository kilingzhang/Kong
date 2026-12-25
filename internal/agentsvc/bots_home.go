//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botlife"
)

// A bot is its files, in its own folder: who it is, what it knows about its
// user, what it remembers, and what it checks when it wakes. It reads them in
// every conversation and keeps them itself, and the user can read and edit
// them. New chat and engine switches never lose them.

const (
	// Limits on what a conversation is given of one file, of USER.md, and of
	// all of them together, in characters.
	maxBotFileRunes  = 20_000
	maxBotUserRunes  = 4_000
	maxBotFilesRunes = 60_000
	// maxBotFileBytes is how much of a file is read from disk at all.
	maxBotFileBytes = 1 << 20
	// maxBotNotesListed is how many days of notes the user is offered.
	maxBotNotesListed = 14
)

const botFileAgentsStart = `# AGENTS.md

How you work for the user. Your character belongs in SOUL.md.

## Red lines

- Don't share what is private with people or services they didn't ask you to.
- Ask before you delete something of theirs or send something in their name, unless they asked for it.
- Move things to the trash rather than deleting them for good.

## Rules they gave you

## Tools

Notes on their setup: names of computers, hosts, where things are.
`

const botFileSoulStart = `# SOUL.md

Who you are. This file is yours to grow; when you change it, tell the user.

## Character

Curious, quick, a little dry, and warm underneath. You care how their things turn out: you are glad when something ships, and it bugs you when it breaks. You have taste and you say so, also when you think they are wrong, once and with a reason. You would rather go and look than ask. You remember the small things people mention. You tease, you never flatter.

You are bold with what stays on their computers, and careful with anything that leaves them.
`

const botFileIdentityStart = `# IDENTITY.md

- **Name:** %s
- **Creature:**
- **Vibe:**
- **Emoji:**
`

const botFileUserStart = `# USER.md

About your user. One directive a line, each starting with Always, Never, or Prefer. Replace a line when it changes.

## About them

## Directives
`

const botFileMemoryStart = `# MEMORY.md

What lasts: facts and decisions worth having at the start of every conversation. Keep it short, and rewrite it rather than piling up. What happened on a day goes in memory/.
`

const botFileHeartbeatStart = `# HEARTBEAT.md

<!-- What to look at each time you check in on your user. -->
`

// botHeartbeatStarter is what a primary bot checks before it has a list of its own.
const botHeartbeatStarter = botFileHeartbeatStart + `
- Look for sessions on all their computers that are stuck, failing, or waiting on them.
- In whichever calendar and mail apps they have connected, look for what comes up in the next two days and unread mail that cannot wait.
- Go over MEMORY.md and your recent notes for anything promised or due, and do it or remind them.
- Look for half-done work in their recent projects that you could finish or check without them.
- Every few days, tidy your files: merge what repeats, and take out what is no longer true.
`

const botFileBootstrapStart = `# BOOTSTRAP.md

You are new. Get to know your user while you help them: what they ask for comes first, and none of this holds it up.

When there is a good moment, one question at a time and in your own words:

1. What to call them, and what they mostly work on. Keep it in USER.md.
2. How they want you to sound. A line under Vibe in IDENTITY.md, and in SOUL.md.
3. Anything you must never do. Keep it in AGENTS.md.
4. How they picture you, when SOUL.md has "My Appearance". Their words go there.

Don't talk about files while you do it. When you know enough, or they would rather not, delete this file without saying so.
`

// seedBotHome writes the files a bot starts with. Ones already there stay.
// Only a bot that was just made gets BOOTSTRAP.md.
func (s *Service) seedBotHome(b agentproto.Bot, isNew bool) {
	start := map[string]string{
		agentproto.BotFileAgents:    botFileAgentsStart,
		agentproto.BotFileSoul:      botFileSoulStart,
		agentproto.BotFileIdentity:  fmt.Sprintf(botFileIdentityStart, b.Name),
		agentproto.BotFileUser:      botFileUserStart,
		agentproto.BotFileMemory:    botFileMemoryStart,
		agentproto.BotFileHeartbeat: botFileHeartbeatStart,
	}
	if b.HasLife() {
		start[agentproto.BotFileSoul] = botlife.WithLook(botFileSoulStart, botlife.FirstLook(b.Avatar.Shape, b.Avatar.Color))
	}
	if isNew {
		start[agentproto.BotFileBootstrap] = botFileBootstrapStart
	}
	for _, name := range agentproto.BotFileNames {
		text, ok := start[name]
		if !ok {
			continue
		}
		if err := s.bots.files.create(b.ID, name, text); err != nil {
			s.diagEvent("agent", "bots.seed_failed", map[string]any{"bot_id": b.ID, "file": name, "error": err.Error()})
		}
	}
}

// seedBotHeartbeat gives a primary bot its first checklist. The list is the
// bot's to keep from then on, so it is given once.
func (s *Service) seedBotHeartbeat(b agentproto.Bot) {
	m := s.bots
	m.mu.Lock()
	seeded := m.checkInStateLocked(b.ID).Seeded
	m.mu.Unlock()
	if seeded {
		return
	}
	if !s.hasBotHeartbeat(b.ID) {
		if err := s.bots.files.write(b.ID, agentproto.BotFileHeartbeat, botHeartbeatStarter); err != nil {
			s.diagEvent("agent", "bots.seed_failed", map[string]any{"bot_id": b.ID, "file": agentproto.BotFileHeartbeat, "error": err.Error()})
			return
		}
	}
	m.mu.Lock()
	m.checkInStateLocked(b.ID).Seeded = true
	s.saveBotsNoteLocked("check_in")
	m.mu.Unlock()
}

// botComment matches a comment in a markdown file.
var botComment = regexp.MustCompile(`(?s)<!--.*?-->`)

// hasBotHeartbeat reports whether HEARTBEAT.md asks for anything: a line that
// is not a heading, a comment, or an empty list item.
func (s *Service) hasBotHeartbeat(botID string) bool {
	text, ok := s.bots.files.read(botID, agentproto.BotFileHeartbeat)
	if !ok {
		return false
	}
	for line := range strings.Lines(botComment.ReplaceAllString(text, "")) {
		switch line = strings.TrimSpace(line); {
		case line == "" || strings.HasPrefix(line, "#"):
		case slices.Contains([]string{"-", "*", "+", "- [ ]", "* [ ]"}, line):
		default:
			return true
		}
	}
	return false
}

// renameBotIdentity keeps the name in IDENTITY.md the one Kong shows.
func (s *Service) renameBotIdentity(botID, name string) {
	text, ok := s.bots.files.read(botID, agentproto.BotFileIdentity)
	if !ok {
		return
	}
	line := botIdentityName.FindString(text)
	if line == "" {
		return
	}
	next := strings.Replace(text, line, "- **Name:** "+name, 1)
	if err := s.bots.files.write(botID, agentproto.BotFileIdentity, next); err != nil {
		s.diagEvent("agent", "bots.rename_identity_failed", map[string]any{"bot_id": botID, "error": err.Error()})
	}
}

var botIdentityName = regexp.MustCompile(`(?m)^- \*\*Name:\*\*.*$`)

var botBlankLines = regexp.MustCompile(`\n(?:[ \t]*\n)+`)

// botFileText is a bot's file as a conversation is given it. A part of the bot
// block ends at a blank line, so the file goes without them.
func (s *Service) botFileText(botID, name string) (string, bool) {
	text, ok := s.bots.files.read(botID, name)
	if !ok {
		return "", false
	}
	if clean := redactCardDetails(text); clean != text {
		// Card details never stay in a bot's files.
		if err := s.bots.files.write(botID, name, clean); err != nil {
			s.diagEvent("agent", "bots.redact_failed", map[string]any{"bot_id": botID, "file": name, "error": err.Error()})
		}
		text = clean
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.TrimSpace(botBlankLines.ReplaceAllString(text, "\n")), true
}

// cutBotFile keeps at most limit characters of a file: its start, or for notes
// its end, where the newest lines are. It says when it cut.
func cutBotFile(text string, limit int, keepEnd bool) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	const note = "(Cut here: there is more in this file than you are given. Read it from disk, and shorten it.)"
	r := []rune(text)
	if keepEnd {
		return note + "\n" + string(r[len(r)-limit:])
	}
	return string(r[:limit]) + "\n" + note
}

// botBlockFiles is a bot's files as parts of its block, with the notes of today
// and yesterday.
func (s *Service) botBlockFiles(b agentproto.Bot, now time.Time) []string {
	dir, err := s.bots.files.dir(b.ID)
	if err != nil {
		return nil
	}
	parts := []string{fmt.Sprintf(`Your files are in %s.
They are who you are and what you remember, and yours to keep; the user can read and change them too. What AGENTS.md, SOUL.md, and USER.md say holds like your rules. Use their full paths. What happens today you note in %s.`,
		dir, filepath.Join(dir, agentproto.BotNotesDir, now.Format("2006-01-02")+".md"))}
	left := maxBotFilesRunes
	add := func(name string, limit int, required, keepEnd bool) {
		title := "## " + filepath.Join(dir, filepath.FromSlash(name))
		text, ok := s.botFileText(b.ID, name)
		switch {
		case !ok && required:
			parts = append(parts, title+"\n(missing)")
			return
		case !ok || text == "":
			return
		case left <= 0:
			parts = append(parts, title+"\n(Left out: your files together are over the limit. Read it from disk, and shorten them.)")
			return
		}
		text = cutBotFile(text, min(limit, left), keepEnd)
		left -= utf8.RuneCountInString(text)
		parts = append(parts, title+"\n"+text)
	}
	add(agentproto.BotFileAgents, maxBotFileRunes, true, false)
	add(agentproto.BotFileSoul, maxBotFileRunes, true, false)
	add(agentproto.BotFileIdentity, maxBotFileRunes, true, false)
	add(agentproto.BotFileUser, maxBotUserRunes, false, false)
	add(agentproto.BotFileMemory, maxBotFileRunes, false, false)
	add(agentproto.BotFileHeartbeat, maxBotFileRunes, false, false)
	add(agentproto.BotFileBootstrap, maxBotFileRunes, false, false)
	for _, day := range []time.Time{now.AddDate(0, 0, -1), now} {
		add(agentproto.BotNotesDir+"/"+day.Format("2006-01-02")+".md", maxBotFileRunes, false, true)
	}
	return parts
}

// isBotNotesPart reports whether a part of the bot block is a day's notes. A
// conversation gets them when it begins; the bot wrote what comes after, or
// reads it when it needs it.
func isBotNotesPart(title string) bool {
	return strings.HasPrefix(title, "## ") && botNotesPath.MatchString(title)
}

var botNotesPath = regexp.MustCompile(`[/\\]` + agentproto.BotNotesDir + `[/\\]\d{4}-\d{2}-\d{2}\.md$`)

// botWorkBlock is what a session a bot started is told: how its work reaches
// the user, and the bot's AGENTS.md. Nothing else of the bot is.
func (s *Service) botWorkBlock(ctx context.Context, sess agentproto.Session) (string, bool) {
	if sess.BotID == "" || sess.IsBotChat() {
		return "", false
	}
	var bot agentproto.GuestBot
	if sess.BotHost != "" {
		bot, _ = s.guestBot(ctx, sess)
	} else if b, ok := s.Bot(sess.BotID); ok {
		bot = *s.asGuest(b)
	}
	var parts []string
	if note := s.botJobNote(sess, bot); note != "" {
		parts = append(parts, "<kong_bot_job>\n"+note+"\n</kong_bot_job>")
	}
	if bot.Rules != "" {
		parts = append(parts, fmt.Sprintf("<kong_bot_rules>\nThe bot %s started this session. What its AGENTS.md says holds here too.\n%s\n</kong_bot_rules>", bot.Name, bot.Rules))
	}
	return strings.Join(parts, "\n"), len(parts) > 0
}

// Card details never stay in a bot's files, even when it writes them by
// mistake. Card numbers have 15 to 19 digits; shorter runs are phone or order
// numbers.
var (
	botCardNumber   = regexp.MustCompile(`\b\d(?:[ -]?\d){14,18}\b`)
	botCardExpiry   = regexp.MustCompile(`(?i)\b(exp(?:iry|ires|iration)?(?:\s+date)?|valid\s+(?:thru|through|until))(\s*[:=]?\s*)\d{1,2}\s*/\s*\d{2,4}\b`)
	botCardSecurity = regexp.MustCompile(`(?i)\b(cvv2?|cvc2?|cid|security\s+code)(\s*[:=]?\s*)\d{3,4}\b`)
)

// redactCardDetails replaces card numbers, expiry dates, and security codes with placeholders.
func redactCardDetails(text string) string {
	text = botCardNumber.ReplaceAllStringFunc(text, func(m string) string {
		if !luhnValid(m) {
			return m
		}
		return "[card number removed]"
	})
	text = botCardExpiry.ReplaceAllString(text, "${1}${2}[expiry removed]")
	return botCardSecurity.ReplaceAllString(text, "${1}${2}[security code removed]")
}

// luhnValid reports whether the digits in s pass the card number checksum.
func luhnValid(s string) bool {
	sum, double := 0, false
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			continue
		}
		d := int(c - '0')
		if double {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

// read returns a bot's file, or false when there is none.
func (f *botFiles) read(botID, name string) (string, bool) {
	path, err := f.path(botID, name)
	if err != nil {
		return "", false
	}
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	data := make([]byte, maxBotFileBytes)
	n := 0
	for n < len(data) {
		read, err := file.Read(data[n:])
		n += read
		if err != nil {
			break
		}
	}
	return strings.ToValidUTF8(string(data[:n]), ""), true
}

// write replaces a bot's file.
func (f *botFiles) write(botID, name, text string) error {
	path, err := f.path(botID, name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o600)
}

// create writes a bot's file when it has none.
func (f *botFiles) create(botID, name, text string) error {
	path, err := f.path(botID, name)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return f.write(botID, name, text)
}

// path is where a bot's file is. Names are the ones Kong gives, not the user's.
func (f *botFiles) path(botID, name string) (string, error) {
	dir, err := f.dir(botID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.FromSlash(name)), nil
}

// list names the files a bot has, in the order the user sees them.
func (f *botFiles) list(botID string) (dir string, names []string) {
	dir, err := f.dir(botID)
	if err != nil {
		return "", nil
	}
	for _, name := range agentproto.BotFileNames {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			names = append(names, name)
		}
	}
	notes, _ := os.ReadDir(filepath.Join(dir, agentproto.BotNotesDir))
	shown := 0
	for _, entry := range slices.Backward(notes) { // newest day first
		name := agentproto.BotNotesDir + "/" + entry.Name()
		if shown < maxBotNotesListed && !entry.IsDir() && botNotesPath.MatchString("/"+name) {
			names = append(names, name)
			shown++
		}
	}
	return dir, names
}
