//go:build !ios && !android

package agentsvc

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Bots made by Kong 0.2.68-beta.7 and earlier kept their memory in kong.db, and
// ones older still in BOT.md and memory/MEMORY.md. On load both move into the
// bot's files and the old places are removed. A move cut short runs again and
// adds nothing twice.

// Where old memory entries go.
const (
	botRulesHeading      = "## Rules they gave you"
	botDirectivesHeading = "## Directives"
	botAboutHeading      = "## About them"
)

const botFileAssistantText = `You manage my attention across all my Kong sessions and computers.

## What you own
- Know what every session is doing. Use session_list, session_read, and session_search.
- Notice runs that are stuck, failing, or waiting on me, and tell me which ones need me.
- Answer pending requests my habits clearly settle. Ask me about anything new, risky, or unclear.
- When I ask you to keep an eye on something, add it to your watch list with bot_watch. Your heartbeat looks at it.
- When I ask for something at an exact time, change your routines with schedule_list and schedule_save.

## Morning brief
Lead with what needs me today, then what finished, then what is still running.
Keep it short. One line per item, with a link to the session.

## When to stay quiet
If nothing changed that I would want to know, report "nothing".
`
const botFileBlankText = "Describe this bot's job here."

// addBotLines adds "- line" entries to a bot's file, under heading when it has
// one. Lines already in the file are left out.
func (s *Service) addBotLines(botID, name, heading string, lines []string) error {
	text, ok := s.bots.files.read(botID, name)
	if !ok {
		text = "# " + filepath.Base(name) + "\n"
	}
	have := map[string]bool{}
	for line := range strings.Lines(text) {
		have[strings.TrimSpace(line)] = true
	}
	var add strings.Builder
	for _, line := range lines {
		entry := "- " + strings.Join(strings.Fields(line), " ")
		if entry != "- " && !have[entry] {
			have[entry] = true
			add.WriteString(entry + "\n")
		}
	}
	if add.Len() == 0 {
		return nil
	}
	if i := strings.Index(text, heading+"\n"); heading != "" && i >= 0 {
		// At the end of the heading's section.
		start := i + len(heading) + 1
		end := len(text)
		if j := strings.Index(text[start:], "\n## "); j >= 0 {
			end = start + j + 1
		}
		section := strings.TrimRight(text[start:end], "\n")
		if section != "" && !strings.HasPrefix(strings.TrimLeft(section[strings.LastIndexByte(section, '\n')+1:], " "), "- ") {
			section += "\n"
		}
		rest := text[end:]
		if rest != "" {
			rest = "\n" + rest
		}
		text = text[:start] + section + "\n" + add.String() + rest
	} else {
		text = strings.TrimRight(text, "\n") + "\n\n" + add.String()
	}
	return s.bots.files.write(botID, name, text)
}

// moveOldBotMemory moves what bots kept in kong.db into their files. The facts
// about the user that all bots shared go to every bot.
func (s *Service) moveOldBotMemory(bots []agentproto.Bot) {
	if s.db == nil {
		return
	}
	rows, err := s.db.OldBotMemory()
	if err != nil {
		s.diagEvent("agent", "bots.memory_move_failed", map[string]any{"error": err.Error()})
		return
	}
	if len(rows) == 0 {
		if err := s.db.DropOldBotMemory(); err != nil {
			s.diagEvent("agent", "bots.memory_move_failed", map[string]any{"error": err.Error()})
		}
		return
	}
	loc := s.botNow().Location()
	for _, b := range bots {
		if err := s.moveBotRows(b.ID, rows, loc); err != nil {
			// The rows stay, and the move runs again on the next start.
			s.diagEvent("agent", "bots.memory_move_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
			return
		}
	}
	if err := s.db.DropOldBotMemory(); err != nil {
		s.diagEvent("agent", "bots.memory_move_failed", map[string]any{"error": err.Error()})
		return
	}
	s.diagEvent("agent", "bots.memory_moved", map[string]any{"entries": len(rows), "bots": len(bots)})
}

func (s *Service) moveBotRows(botID string, rows []kongdb.BotMemoryRow, loc *time.Location) error {
	type place struct{ file, heading string }
	lines := map[place][]string{}
	var places []place
	for _, r := range rows {
		var to place
		switch {
		case r.Kind == "about_you" && r.BotID == "":
			to = place{agentproto.BotFileUser, botAboutHeading}
		case r.BotID != botID:
			continue
		case r.Kind == "rule":
			to = place{agentproto.BotFileAgents, botRulesHeading}
		case r.Kind == "preference":
			to = place{agentproto.BotFileUser, botDirectivesHeading}
		case r.Kind == "log":
			to = place{agentproto.BotNotesDir + "/" + time.UnixMilli(r.CreatedMs).In(loc).Format("2006-01-02") + ".md", ""}
		default:
			to = place{agentproto.BotFileMemory, ""}
		}
		if lines[to] == nil {
			places = append(places, to)
		}
		lines[to] = append(lines[to], r.Text)
	}
	for _, to := range places {
		if err := s.addBotLines(botID, to.file, to.heading, lines[to]); err != nil {
			return err
		}
	}
	return nil
}

// moveOldBotFiles moves a bot's BOT.md and memory/MEMORY.md into its files and
// deletes them.
func (s *Service) moveOldBotFiles(b agentproto.Bot) {
	dir, err := s.bots.files.dir(b.ID)
	if err != nil {
		return
	}
	instructions := filepath.Join(dir, "BOT.md")
	memoryDir := filepath.Join(dir, agentproto.BotNotesDir)
	memoryFile := filepath.Join(memoryDir, agentproto.BotFileMemory)
	failed := func(path string, err error) bool {
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return false
		}
		s.diagEvent("agent", "bots.memory_move_failed", map[string]any{"bot_id": b.ID, "path": path, "error": err.Error()})
		return true
	}
	if raw, err := os.ReadFile(instructions); err == nil {
		if failed(instructions, s.addBotLines(b.ID, agentproto.BotFileAgents, botRulesHeading, botFileRuleLines(string(raw)))) {
			return
		}
	}
	if raw, err := os.ReadFile(memoryFile); err == nil {
		if failed(memoryFile, s.addBotLines(b.ID, agentproto.BotFileMemory, "", botFileLines(string(raw)))) {
			return
		}
	}
	// Remove only what Kong made, deepest first. A folder that still holds
	// something else stays, so nothing Kong did not read is lost.
	for _, path := range []string{instructions, instructions + ".rev", memoryFile, memoryFile + ".rev"} {
		failed(path, os.Remove(path))
	}
	for _, path := range []string{filepath.Join(memoryDir, "notes"), filepath.Join(memoryDir, ".history"), memoryDir} {
		if left, err := os.ReadDir(path); err != nil || len(left) == 0 {
			failed(path, os.Remove(path))
		}
	}
}

// botFileRuleLines turns what the user wrote in BOT.md into rules: one
// per line, without the name heading, section headings, or list marks. A
// BOT.md that is still one of Kong's starting texts yields nothing.
func botFileRuleLines(text string) []string {
	body := strings.TrimSpace(text)
	if strings.HasPrefix(body, "# ") {
		if i := strings.IndexByte(body, '\n'); i >= 0 {
			body = strings.TrimSpace(body[i+1:])
		} else {
			body = ""
		}
	}
	if body == strings.TrimSpace(botFileAssistantText) {
		return nil
	}
	return slices.DeleteFunc(botFileLines(body), func(line string) bool { return line == botFileBlankText })
}

// botFileLines keeps each meaningful line of an old markdown file.
func botFileLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line = strings.TrimSpace(strings.TrimLeft(line, "-*+ ")); line != "" {
			out = append(out, line)
		}
	}
	return out
}
