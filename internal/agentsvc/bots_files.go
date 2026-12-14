//go:build !ios && !android

package agentsvc

import (
	"errors"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Bot files live under <StateDir>/bots/<bot-id>/:
//
//	BOT.md, BOT.md.rev           instructions, written only by the user
//	memory/MEMORY.md, .rev       curated memory
//	memory/notes/YYYY-MM-DD.md   daily notes
//	memory/.history/             earlier MEMORY.md versions
//	workspace/                   working folder for a bot without a project
const (
	botInstructionsFile = "BOT.md"
	botMemoryDir        = "memory"
	botMemoryFile       = "MEMORY.md"
	botNotesDir         = "notes"
	botHistoryDir       = ".history"
	botWorkspaceDir     = "workspace"
	botRevSuffix        = ".rev"
)

// botFiles serializes file writes per bot and resolves paths.
type botFiles struct {
	root  string // <StateDir>/bots
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newBotFiles(stateDir string) *botFiles {
	root := ""
	if strings.TrimSpace(stateDir) != "" {
		root = filepath.Join(stateDir, "bots")
	}
	return &botFiles{root: root, locks: make(map[string]*sync.Mutex)}
}

func (f *botFiles) lock(botID string) func() {
	f.mu.Lock()
	l := f.locks[botID]
	if l == nil {
		l = &sync.Mutex{}
		f.locks[botID] = l
	}
	f.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func (f *botFiles) forget(botID string) {
	f.mu.Lock()
	delete(f.locks, botID)
	f.mu.Unlock()
}

func (f *botFiles) dir(botID string) (string, error) {
	if f == nil || f.root == "" {
		return "", errors.New("bots need a state folder")
	}
	if !isSafeBotID(botID) {
		return "", agentproto.ErrBotNotFound
	}
	return filepath.Join(f.root, botID), nil
}

func (f *botFiles) instructionsPath(botID string) (string, error) {
	d, err := f.dir(botID)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, botInstructionsFile), nil
}

func (f *botFiles) memoryPath(botID string) (string, error) {
	d, err := f.dir(botID)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, botMemoryDir, botMemoryFile), nil
}

func (f *botFiles) workspacePath(botID string) (string, error) {
	d, err := f.dir(botID)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, botWorkspaceDir), nil
}

// isSafeBotID keeps bot IDs to the generated alphabet so they never escape the bots folder.
func isSafeBotID(id string) bool {
	if !strings.HasPrefix(id, agentproto.BotIDPrefix) || len(id) <= len(agentproto.BotIDPrefix) || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// create makes the bot folder with its starting files. It fails if the folder exists.
func (f *botFiles) create(botID, instructions string, withWorkspace bool) error {
	d, err := f.dir(botID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(f.root, 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(d, 0o700); err != nil {
		return err
	}
	_, err = f.ensure(botID, instructions, withWorkspace)
	return err
}

// ensure creates any missing bot file or folder. It reports whether something was missing.
func (f *botFiles) ensure(botID, instructions string, withWorkspace bool) (bool, error) {
	d, err := f.dir(botID)
	if err != nil {
		return false, err
	}
	unlock := f.lock(botID)
	defer unlock()
	recreated := false
	dirs := []string{d, filepath.Join(d, botMemoryDir), filepath.Join(d, botMemoryDir, botNotesDir), filepath.Join(d, botMemoryDir, botHistoryDir)}
	if withWorkspace {
		dirs = append(dirs, filepath.Join(d, botWorkspaceDir))
	}
	for _, dir := range dirs {
		if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
			recreated = true
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return recreated, err
		}
	}
	for _, file := range []struct {
		path string
		text string
	}{
		{filepath.Join(d, botInstructionsFile), instructions},
		{filepath.Join(d, botMemoryDir, botMemoryFile), ""},
	} {
		if _, statErr := os.Stat(file.path); errors.Is(statErr, os.ErrNotExist) {
			recreated = true
			if err := WriteAtomicSecretFile(file.path, []byte(file.text)); err != nil {
				return recreated, err
			}
			if err := WriteAtomicSecretFile(file.path+botRevSuffix, []byte("1")); err != nil {
				return recreated, err
			}
		}
	}
	return recreated, nil
}

func (f *botFiles) remove(botID string) error {
	d, err := f.dir(botID)
	if err != nil {
		return err
	}
	unlock := f.lock(botID)
	err = os.RemoveAll(d)
	unlock()
	f.forget(botID)
	return err
}

// read returns a bot file's text and revision. A missing file reads as empty at revision 0.
func (f *botFiles) read(botID, path string) (string, int64, error) {
	unlock := f.lock(botID)
	defer unlock()
	return readRevisionedFile(path)
}

// write replaces a bot file when baseRevision is current (or negative to skip the check).
// It returns the previous text and the new revision.
func (f *botFiles) write(botID, path, text string, baseRevision int64) (string, int64, error) {
	unlock := f.lock(botID)
	defer unlock()
	return writeRevisionedFileLocked(path, text, baseRevision)
}

func readRevisionedFile(path string) (string, int64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", 0, nil
		}
		return "", 0, err
	}
	return string(raw), readRevision(path), nil
}

func writeRevisionedFileLocked(path, text string, baseRevision int64) (string, int64, error) {
	prev, rev, err := readRevisionedFile(path)
	if err != nil {
		return "", 0, err
	}
	if baseRevision >= 0 && baseRevision != rev {
		return prev, rev, agentproto.ErrBotRevisionConflict
	}
	if err := WriteAtomicSecretFile(path, []byte(text)); err != nil {
		return prev, rev, err
	}
	next := rev + 1
	if err := WriteAtomicSecretFile(path+botRevSuffix, []byte(strconv.FormatInt(next, 10))); err != nil {
		return prev, rev, err
	}
	return prev, next, nil
}

func readRevision(path string) int64 {
	raw, err := os.ReadFile(path + botRevSuffix)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
