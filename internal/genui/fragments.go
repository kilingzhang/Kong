package genui

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// FragmentModeInline keeps a card at the width of the answer.
	FragmentModeInline = "inline"
	// FragmentModeWide lets a card use the wider surface.
	FragmentModeWide = "wide"

	// fragmentsPerSession bounds how many fragments one session keeps.
	fragmentsPerSession = 32
	// fragmentsMaxBytes bounds the bytes one session's fragments keep.
	fragmentsMaxBytes = 16 << 20
	// fragmentSlugRunes bounds the readable part of a fragment file name.
	fragmentSlugRunes = 48
)

// ErrFragmentStore reports a fragment that cannot be saved because no state
// directory is configured.
var ErrFragmentStore = errors.New("genui: no state directory for fragments")

// SavedFragment is a fragment the built-in render tool stored on disk: the
// path the conversation reads it back from, and how to show it.
type SavedFragment struct {
	Path  string `json:"path"`
	Title string `json:"title,omitempty"`
	Mode  string `json:"mode,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

// NormalizeFragmentMode maps a requested mode onto the modes a card
// supports; anything else keeps the default inline mode.
func NormalizeFragmentMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), FragmentModeWide) {
		return FragmentModeWide
	}
	return FragmentModeInline
}

// SaveFragment validates a fragment an agent passed to the render tool and
// writes it under stateDir, so the conversation can show it as a card later.
// Saving the same fragment again reuses its file.
func SaveFragment(stateDir, sessionID, fragment, title, mode string) (SavedFragment, error) {
	if err := ValidateFragment(fragment); err != nil {
		return SavedFragment{}, err
	}
	stateDir = strings.TrimSpace(stateDir)
	if stateDir == "" {
		return SavedFragment{}, ErrFragmentStore
	}
	title = strings.TrimSpace(title)
	if utf8.RuneCountInString(title) > maxTitleRunes {
		title = string([]rune(title)[:maxTitleRunes])
	}
	mode = NormalizeFragmentMode(mode)
	dir := filepath.Join(stateDir, "cards", fragmentSessionDir(sessionID))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SavedFragment{}, err
	}
	path := filepath.Join(dir, fragmentFileName(title, fragment))
	if err := os.WriteFile(path, []byte(fragment), 0o600); err != nil {
		return SavedFragment{}, err
	}
	pruneFragments(dir)
	return SavedFragment{Path: path, Title: title, Mode: mode}, nil
}

// fragmentSessionDir names the directory a session's fragments live in,
// without exposing the session ID in a path.
func fragmentSessionDir(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "unscoped"
	}
	sum := sha256.Sum256([]byte(sessionID))
	return hex.EncodeToString(sum[:8])
}

// fragmentFileName names one fragment after its title, with a content hash
// keeping the file unique and stable.
func fragmentFileName(title, fragment string) string {
	return fragmentFileNameWithExt(title, fragment, ".html")
}

func fragmentFileNameWithExt(title, content, ext string) string {
	slug := fragmentSlug(title)
	if slug == "" {
		slug = "card"
	}
	sum := sha256.Sum256([]byte(content))
	return slug + "-" + hex.EncodeToString(sum[:6]) + ext
}

// fragmentSlug reduces a title to a readable file name part.
func fragmentSlug(title string) string {
	var b strings.Builder
	pendingDash := false
	runes := 0
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if pendingDash && b.Len() > 0 {
				b.WriteByte('-')
			}
			pendingDash = false
			if runes >= fragmentSlugRunes {
				break
			}
			b.WriteRune(r)
			runes++
			continue
		}
		pendingDash = true
	}
	return strings.Trim(b.String(), "-")
}

// pruneFragments removes the oldest fragments of a session once it keeps
// more files or bytes than the limits allow. It runs after a fragment is
// written, so failures leave the new card in place.
func pruneFragments(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fragmentFile struct {
		name    string
		size    int64
		modTime int64
	}
	files := make([]fragmentFile, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || (!strings.HasSuffix(name, ".html") && !strings.HasSuffix(name, ".json")) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, fragmentFile{name: entry.Name(), size: info.Size(), modTime: info.ModTime().UnixNano()})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime != files[j].modTime {
			return files[i].modTime > files[j].modTime
		}
		return files[i].name > files[j].name
	})
	kept := 0
	var keptBytes int64
	for _, f := range files {
		if kept < fragmentsPerSession && (keptBytes == 0 || keptBytes+f.size <= fragmentsMaxBytes) {
			kept++
			keptBytes += f.size
			continue
		}
		_ = os.Remove(filepath.Join(dir, f.name))
	}
}
