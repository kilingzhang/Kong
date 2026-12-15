//go:build !ios && !android

package agentsvc

import (
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
)

// attachedMediaDir holds the files that came with messages to sessions whose
// project another computer shares. Nothing in it outlives its session: the
// sessions are not kept either.
const attachedMediaDir = "attached-media"

// worksOnSharedProject reports whether sess runs its agent here on a project
// that another computer shares.
func worksOnSharedProject(sess agentproto.Session) bool {
	return sess.AttachedWorkspace != nil && sess.AttachedWorkspace.Ephemeral && sess.AttachedWorkspace.Attachment != nil
}

// receiveAttachedInputs turns what came with a message to a session on a shared
// project into files of this computer: a path relative to the project leads
// into the mount, and content that came along is written to a file.
func (s *Service) receiveAttachedInputs(sess agentproto.Session, cwd string, media []agentproto.MediaInput, mentions []agentproto.MentionInput) ([]agentproto.MediaInput, []agentproto.MentionInput, error) {
	if !worksOnSharedProject(sess) {
		return media, mentions, nil
	}
	here := func(path string) string {
		if rel := filepath.FromSlash(path); filepath.IsLocal(rel) && !isSchemeURI(path) {
			return filepath.Join(cwd, rel)
		}
		return path
	}
	mentions = append([]agentproto.MentionInput(nil), mentions...)
	for i := range mentions {
		mentions[i].Path = here(mentions[i].Path)
	}
	media = append([]agentproto.MediaInput(nil), media...)
	for i := range media {
		m := &media[i]
		if m.Path != "" {
			m.Path = here(m.Path)
			continue
		}
		header, payload, ok := strings.Cut(m.URL, ",")
		if !ok || !strings.HasPrefix(header, "data:") || !strings.HasSuffix(header, ";base64") {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return nil, nil, fmt.Errorf("attached file %q: %w", m.Name, err)
		}
		if m.Path, err = s.storeAttachedMedia(sess.ID, m.Name, data); err != nil {
			return nil, nil, fmt.Errorf("attached file %q: %w", m.Name, err)
		}
		m.URL = ""
	}
	return media, mentions, nil
}

func (s *Service) storeAttachedMedia(sessionID, name string, data []byte) (string, error) {
	h := fnv.New64a()
	_, _ = h.Write(data)
	dir := filepath.Join(s.stateDir, attachedMediaDir, cleanSessionMediaKey(sessionID), fmt.Sprintf("%016x", h.Sum64()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// The name comes from another system, which allows other characters.
	name = strings.TrimLeft(strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name), ". ")
	if name == "" {
		name = "file"
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, data, 0o600)
}

func (s *Service) removeAttachedMedia(sessionID string) {
	if s.stateDir != "" && strings.TrimSpace(sessionID) != "" {
		_ = os.RemoveAll(filepath.Join(s.stateDir, attachedMediaDir, cleanSessionMediaKey(sessionID)))
	}
}

// removeLeftAttachedMedia clears what an earlier run could not.
func (s *Service) removeLeftAttachedMedia() {
	if s.stateDir != "" {
		_ = os.RemoveAll(filepath.Join(s.stateDir, attachedMediaDir))
	}
}
