//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg" // uploaded pictures may be JPEG
	_ "image/png"  // or PNG
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Bot files live under <StateDir>/bots/. All bots share one working folder,
// workspace/; a bot's own folder, named by its ID, holds its picture and the
// files that are the bot (bots_home.go). Routines live in kong.db.
const (
	botWorkspaceDir = "workspace"
	botAvatarFile   = "avatar.png"
)

// botFiles resolves and manages the bots folder.
type botFiles struct {
	root string // <StateDir>/bots
}

func newBotFiles(stateDir string) *botFiles {
	root := ""
	if strings.TrimSpace(stateDir) != "" {
		root = filepath.Join(stateDir, "bots")
	}
	return &botFiles{root: root}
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

// ensureWorkspace returns the folder all bots share, creating it.
func (f *botFiles) ensureWorkspace() (string, error) {
	if f == nil || f.root == "" {
		return "", errors.New("bots need a state folder")
	}
	d := filepath.Join(f.root, botWorkspaceDir)
	return d, os.MkdirAll(d, 0o700)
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

// has reports whether a bot has any of the named files.
func (f *botFiles) has(botID string, names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		path, err := f.path(botID, name)
		if err != nil {
			return false
		}
		_, err = os.Stat(path)
		return err == nil
	})
}

func (f *botFiles) remove(botID string) error {
	d, err := f.dir(botID)
	if err != nil {
		return err
	}
	return os.RemoveAll(d)
}

// saveAvatar stores an uploaded picture and returns its content hash.
func (f *botFiles) saveAvatar(botID string, data []byte) (string, error) {
	d, err := f.dir(botID)
	if err != nil {
		return "", err
	}
	if len(data) > agentproto.MaxBotAvatarImageBytes {
		return "", &agentproto.BotInvalidError{Field: "avatar", Reason: "the picture is too large"}
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
		return "", &agentproto.BotInvalidError{Field: "avatar", Reason: "use a PNG or JPEG picture"}
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", err
	}
	tmp := filepath.Join(d, botAvatarFile+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, filepath.Join(d, botAvatarFile)); err != nil {
		return "", err
	}
	return pictureHash(data), nil
}

// pictureHash names a picture by its content.
func pictureHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

func (f *botFiles) loadAvatar(botID string) ([]byte, error) {
	d, err := f.dir(botID)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(d, botAvatarFile))
}

func (f *botFiles) removeAvatar(botID string) error {
	d, err := f.dir(botID)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(d, botAvatarFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
