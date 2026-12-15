//go:build !ios && !android

package agentsvc

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Bots made before memory moved into kong.db kept their instructions in
// BOT.md and their memory in memory/MEMORY.md. On load, anything the user
// wrote there becomes memory entries (rules from BOT.md, facts from
// MEMORY.md), and the old files are deleted. The starting texts Kong wrote
// itself are dropped: the assistant's duties are now part of the bot block.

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

// moveBotFilesIntoMemory moves a bot's old BOT.md and MEMORY.md into memory and deletes them.
func (s *Service) moveBotFilesIntoMemory(b agentproto.Bot) {
	dir, err := s.bots.files.dir(b.ID)
	if err != nil || s.db == nil {
		return
	}
	instructions := filepath.Join(dir, "BOT.md")
	memoryDir := filepath.Join(dir, "memory")
	memoryFile := filepath.Join(memoryDir, "MEMORY.md")
	if _, err := os.Stat(instructions); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(memoryFile); errors.Is(err, os.ErrNotExist) {
			return
		}
	}
	nowMs := s.currentTime().UnixMilli()
	save := func(kind string, lines []string) error {
		for i, line := range lines {
			row := kongdb.BotMemoryRow{ID: newBotMemoryID(), BotID: b.ID, SavedBy: b.ID, Kind: kind, Text: line, CreatedMs: nowMs + int64(i), UpdatedMs: nowMs + int64(i)}
			if err := s.db.InsertBotMemory(row); err != nil {
				return err
			}
		}
		return nil
	}
	if raw, err := os.ReadFile(instructions); err == nil {
		if err := save(agentproto.BotMemoryRule, botFileRuleLines(string(raw))); err != nil {
			s.diagEvent("agent", "bots.files_into_memory_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
			return
		}
	}
	if raw, err := os.ReadFile(memoryFile); err == nil {
		if err := save(agentproto.BotMemoryFact, botFileLines(string(raw))); err != nil {
			s.diagEvent("agent", "bots.files_into_memory_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
			return
		}
	}
	// Remove only what Kong made, deepest first. A folder that still holds
	// something else stays, so nothing Kong did not read is lost.
	failed := func(path string, err error) {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			s.diagEvent("agent", "bots.files_into_memory_failed", map[string]any{"bot_id": b.ID, "path": path, "error": err.Error()})
		}
	}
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

// botFileLines keeps each meaningful line of an old markdown file, cut to one entry's size.
func botFileLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimLeft(line, "-*+ "))
		if line == "" {
			continue
		}
		if len(line) > agentproto.MaxBotMemoryTextBytes {
			line = agentproto.TruncateUTF8Bytes(line, agentproto.MaxBotMemoryTextBytes)
		}
		out = append(out, line)
	}
	return out
}
