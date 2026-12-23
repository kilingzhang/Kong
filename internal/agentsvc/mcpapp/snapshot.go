package mcpapp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Snapshot is one stored MCP App: the document a tool call produced, what the
// app declared, and the call it belongs to.
//
// A snapshot is keyed by session and turn item, so a hydrated or reopened
// conversation reads the same document without asking the provider again.
type Snapshot struct {
	Server        string          `json:"server"`
	Tool          string          `json:"tool"`
	ResourceURI   string          `json:"resource_uri"`
	Title         string          `json:"title,omitempty"`
	DisplayMode   string          `json:"display_mode,omitempty"`
	EnvironmentID string          `json:"environment_id,omitempty"`
	CSP           *CSP            `json:"csp,omitempty"`
	Permissions   *Permissions    `json:"permissions,omitempty"`
	PrefersBorder *bool           `json:"prefers_border,omitempty"`
	ToolInput     json.RawMessage `json:"tool_input,omitempty"`
	ToolResult    json.RawMessage `json:"tool_result,omitempty"`
	ReadOnly      bool            `json:"read_only,omitempty"`

	// HTML is the raw app document, stored beside the metadata file.
	HTML string `json:"-"`
}

// DocumentHTML returns the document the card frame shows: the app with its
// declared CSP and the host bootstraps, bound to proof.
func (s Snapshot) DocumentHTML(proof string) string {
	return DocumentHTML(s.HTML, s.CSP, proof)
}

// DocumentHTML prepares an app document for its frame: it adds the policy the
// app declared, the color-scheme and cookie bootstraps, and the handshake
// script that binds the document to proof. A card host builds this on the
// client side, where the proof lives.
func DocumentHTML(html string, csp *CSP, proof string) string {
	out := InjectCSP(html, csp)
	out = InjectCookieBootstrap(out)
	out = InjectThemeBootstrap(out)
	return InjectDocumentBootstrap(out, proof)
}

// SnapshotPaths returns where a snapshot's document and metadata live.
func SnapshotPaths(stateDir, sessionID, itemID string) (htmlPath, metaPath string) {
	dir := SnapshotDir(stateDir, sessionID)
	name := safeItemName(itemID)
	return filepath.Join(dir, name+".html"), filepath.Join(dir, name+".json")
}

// SnapshotDir is where the app documents of a session are.
func SnapshotDir(stateDir, sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return filepath.Join(stateDir, "mcpapps", hex.EncodeToString(sum[:8]))
}

// safeItemName keeps an item ID usable as a file name and unique: readable
// characters survive, and a short hash of the full ID disambiguates them.
func safeItemName(itemID string) string {
	var b strings.Builder
	for _, r := range itemID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
		if b.Len() >= 64 {
			break
		}
	}
	name := strings.Trim(b.String(), "-.")
	if name == "" {
		name = "app"
	}
	sum := sha256.Sum256([]byte(itemID))
	return name + "-" + hex.EncodeToString(sum[:4])
}

// WriteSnapshot stores an app document and its metadata. The document must
// already be inside the size limit; callers validate before rendering.
func WriteSnapshot(stateDir, sessionID, itemID string, snap Snapshot) error {
	if strings.TrimSpace(stateDir) == "" || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(itemID) == "" {
		return errors.New("mcpapp: snapshot needs a state directory, session and item")
	}
	if snap.HTML == "" || len(snap.HTML) > MaxHTMLBytes || !utf8.ValidString(snap.HTML) {
		return ErrDocumentTooLarge
	}
	htmlPath, metaPath := SnapshotPaths(stateDir, sessionID, itemID)
	if err := os.MkdirAll(filepath.Dir(htmlPath), 0o700); err != nil {
		return err
	}
	meta, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(htmlPath, []byte(snap.HTML)); err != nil {
		return err
	}
	return writeFileAtomic(metaPath, meta)
}

// ReadSnapshot loads a stored snapshot, reporting false when none is stored.
func ReadSnapshot(stateDir, sessionID, itemID string) (Snapshot, bool) {
	htmlPath, metaPath := SnapshotPaths(stateDir, sessionID, itemID)
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return Snapshot{}, false
	}
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return Snapshot{}, false
	}
	html, err := os.ReadFile(htmlPath)
	if err != nil || len(html) == 0 || len(html) > MaxHTMLBytes {
		return Snapshot{}, false
	}
	snap.HTML = string(html)
	return snap, true
}

// RemoveSessionSnapshots deletes every app document stored for a session, as
// the session itself is deleted.
func RemoveSessionSnapshots(stateDir, sessionID string) {
	if strings.TrimSpace(stateDir) == "" || strings.TrimSpace(sessionID) == "" {
		return
	}
	_ = os.RemoveAll(SnapshotDir(stateDir, sessionID))
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcpapp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
