//go:build !ios && !android

package issues

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
)

// Attachments are files in the issue's own folder on its home
// (docs/specs/tasks.md 9.2).

const (
	// MaxFile is how large one attachment may be.
	MaxFile = 200 << 20
	partEnd = ".part"
)

// filePath is where a file of an issue is. Its name comes from another device
// or an agent, so it names a file in the folder and nothing else.
func (m *Module) filePath(id, name string) (string, error) {
	if m.dir == "" {
		return "", errors.New("tasks have no folder here")
	}
	for _, part := range []string{id, name} {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\:`+"\x00") {
			return "", refuse("%q is not the name of a file", part)
		}
	}
	return filepath.Join(m.dir, id, "files", name), nil
}

// ReadFile returns a part of a file, at most limit bytes, and its whole size.
func (m *Module) ReadFile(id, name string, offset int64, limit int) ([]byte, int64, error) {
	path, err := m.filePath(id, name)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	data := make([]byte, max(0, min(int64(limit), st.Size()-offset)))
	n, err := f.ReadAt(data, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	return data[:n], st.Size(), nil
}

// WriteFile adds a part to a file of an issue at offset. A part that was
// written before is written again, so a sender that heard no answer goes on
// from there. After the last part the file has its name.
func (m *Module) WriteFile(id, name string, offset int64, data []byte, last bool) error {
	path, err := m.filePath(id, name)
	if err != nil {
		return err
	}
	if offset < 0 || offset+int64(len(data)) > MaxFile {
		return refuse("a file may have at most %d MB", MaxFile>>20)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path+partEnd, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() < offset {
		return errors.Join(err, refuse("part of the file at %d is missing", offset))
	}
	if err := f.Truncate(offset); err != nil {
		return err
	}
	if _, err := f.WriteAt(data, offset); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if !last {
		return nil
	}
	return os.Rename(path+partEnd, path)
}

// HasFile reports whether a whole file is here.
func (m *Module) HasFile(id, name string) bool {
	path, err := m.filePath(id, name)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// AddFile takes a part of a file the user or an agent attaches. After the last
// one it returns the file, for the comment that shows it.
func (m *Module) AddFile(in agentproto.IssueFileAddInput) (*agentproto.IssueFile, error) {
	name := strings.TrimSpace(filepath.Base(strings.ReplaceAll(in.Name, `\`, "/")))
	if name == "" || name == "." || name == "/" {
		return nil, refuse("a file has a name")
	}
	if in.Key == "" {
		return nil, refuse("an upload has a key")
	}
	m.mu.Lock()
	_, known := m.known[in.ID]
	m.mu.Unlock()
	if !known {
		return nil, fmt.Errorf("%w: %s", ErrNoIssue, in.ID)
	}
	stored := in.Key + filepath.Ext(name)
	if err := m.WriteFile(in.ID, stored, in.Offset, in.Data, in.Last); err != nil || !in.Last {
		return nil, err
	}
	return &agentproto.IssueFile{Name: name, Path: stored, Size: in.Offset + int64(len(in.Data))}, nil
}

// Files lists the files the records of an issue name.
func Files(records []agentproto.IssueRecord) []agentproto.IssueFile {
	var out []agentproto.IssueFile
	for _, rec := range records {
		if rec.Comment != nil {
			out = append(out, rec.Comment.Files...)
		}
	}
	return out
}
