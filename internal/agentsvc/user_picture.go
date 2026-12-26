//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/hex"
	"os/user"
	"runtime"
	"strings"
	"time"
	"unicode"

	"kong/internal/agentproto"
	"kong/internal/childproc"
	"kong/internal/squarepic"
)

// userPictureSide is four pixels for each point the chat shows it at.
const userPictureSide = 144

// UserPicture returns the picture of the user's account on this computer,
// which stands next to what they write to their bots. It is empty when the
// account has none Kong can show, and everywhere but on a Mac. It is read each
// time, so a new one shows the next time an app connects.
func (s *Service) UserPicture(ctx context.Context) agentproto.BotAvatarImage {
	if runtime.GOOS != "darwin" {
		return agentproto.BotAvatarImage{}
	}
	u, err := user.Current()
	if err != nil {
		return agentproto.BotAvatarImage{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := childproc.Command(ctx, "/usr/bin/dscl", ".", "-read", "/Users/"+u.Username, "JPEGPhoto").Output()
	if err != nil {
		return agentproto.BotAvatarImage{} // the account has no picture
	}
	data, err := squarepic.Make(parseAccountPhoto(string(out)), userPictureSide)
	if err != nil {
		return agentproto.BotAvatarImage{}
	}
	return agentproto.BotAvatarImage{Hash: pictureHash(data), Data: data}
}

// parseAccountPhoto reads the picture from what dscl prints: the name of the
// attribute and the bytes in groups of hex digits.
func parseAccountPhoto(out string) []byte {
	digits, ok := strings.CutPrefix(strings.TrimSpace(out), "JPEGPhoto:")
	if !ok {
		return nil
	}
	data, err := hex.DecodeString(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, digits))
	if err != nil {
		return nil
	}
	return data
}
