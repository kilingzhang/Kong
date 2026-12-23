//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// A Bot's work on another computer names files there, such as one to upload in
// the Bot's browser or to send with an app. The Bot's computer fetches a copy.

const (
	botFetchedDir = "fetched"
	// maxFetchedFileBytes caps one file, which takes a while to get here.
	maxFetchedFileBytes = 200 << 20
	fetchedFileKeep     = 30 * 24 * time.Hour // a draft with it may wait long
)

// mapToolFiles gives every file that a call of an owner's tool names to to, and
// returns the arguments with what it answers.
func mapToolFiles(tool string, args json.RawMessage, to func(file string) (string, error)) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	var in any
	if err := dec.Decode(&in); err != nil {
		return args, nil // the tool says what is wrong with them
	}
	found := false
	swap := func(v any) (any, error) {
		file, ok := v.(string)
		if !ok || strings.TrimSpace(file) == "" {
			return v, nil
		}
		found = true
		return to(strings.TrimSpace(file))
	}
	var walk func(v any) error
	walk = func(v any) (err error) {
		switch v := v.(type) {
		case []any:
			for _, e := range v {
				if err := walk(e); err != nil {
					return err
				}
			}
		case map[string]any:
			if file, ok := v["$file"]; ok && len(v) == 1 {
				v["$file"], err = swap(file)
				return err
			}
			for _, e := range v {
				if err := walk(e); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(in); err != nil {
		return nil, err
	}
	if call, ok := in.(map[string]any); ok && (tool == agentproto.CtrlMCPToolBrowser || tool == agentproto.CtrlMCPToolRoomSay) {
		files, _ := call["files"].([]any)
		for i := range files {
			var err error
			if files[i], err = swap(files[i]); err != nil {
				return nil, err
			}
		}
	}
	if !found {
		return args, nil
	}
	return json.Marshal(in)
}

// namedFiles finds the files on this computer that a chat's call names, and
// names them in full. The rest may be the owner's own, on its computer, and so
// is what the chat has in a folder that this computer lends.
func (s *Service) namedFiles(sess agentproto.Session, proj agentproto.Project, owner, tool string, args json.RawMessage) (json.RawMessage, []string) {
	var files []string
	out, err := mapToolFiles(tool, args, func(file string) (string, error) {
		full := file
		if !filepath.IsAbs(full) {
			full = filepath.Join(s.resolveSessionCwd(sess, proj), full)
		}
		if owner == sess.ProjectHost {
			if there := shown(s, sess.ID, full); there != full {
				return there, nil
			}
		}
		if info, err := os.Stat(full); err != nil || !info.Mode().IsRegular() {
			return file, nil
		}
		if !slices.Contains(files, full) {
			files = append(files, full)
		}
		return full, nil
	})
	if err != nil {
		return args, nil
	}
	return out, files
}

// FetchToolFiles copies the files that a call from another computer names to
// this one, and returns the arguments with the copies.
func (s *Service) FetchToolFiles(ctx context.Context, in agentproto.SessionToolInput) (json.RawMessage, error) {
	if len(in.Files) == 0 {
		return in.Args, nil
	}
	copies := map[string]string{}
	return mapToolFiles(in.Tool, in.Args, func(file string) (string, error) {
		if !slices.Contains(in.Files, file) {
			return file, nil
		}
		if have, ok := copies[file]; ok {
			return have, nil
		}
		at, err := s.fetchFile(ctx, in.Caller.Device, file)
		if err != nil {
			return "", fmt.Errorf("%s could not be copied from %s: %w", file, s.computerName(in.Caller.Device), err)
		}
		copies[file] = at
		return at, nil
	})
}

// fetchDownloads copies what the Bot's browser downloaded for a chat here to
// this computer, and has the answer name the copies.
func (s *Service) fetchDownloads(ctx context.Context, device string, out json.RawMessage) json.RawMessage {
	var step struct {
		Text    string   `json:"text"`
		Picture string   `json:"picture,omitempty"`
		Files   []string `json:"files,omitempty"`
	}
	if json.Unmarshal(out, &step) != nil || len(step.Files) == 0 {
		return out
	}
	for _, file := range step.Files {
		at, err := s.fetchFile(ctx, device, file)
		if err != nil {
			step.Text += fmt.Sprintf("\n%s is on %s and could not be copied here: %v", file, s.computerName(device), err)
			continue
		}
		step.Text = strings.ReplaceAll(step.Text, file, at)
	}
	step.Files = nil
	raw, err := json.Marshal(step)
	if err != nil {
		return out
	}
	return raw
}

// fetchFile copies a file from another computer. The same content always gets
// the same path, so what the user allowed for it still counts the next time.
func (s *Service) fetchFile(ctx context.Context, device, file string) (string, error) {
	s.elsewhere.directory.mu.RLock()
	read := s.elsewhere.directory.ReadFile
	s.elsewhere.directory.mu.RUnlock()
	if read == nil {
		return "", ErrPeerOffline
	}
	root := filepath.Join(s.bots.files.root, botFetchedDir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	s.dropOldFetchedFiles(root)
	tmp, err := os.CreateTemp(root, ".part-*")
	if err != nil {
		return "", err
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	sum := sha256.New()
	for at := int64(0); ; {
		data, size, err := read(ctx, device, file, at)
		if err != nil {
			return "", err
		}
		if size > maxFetchedFileBytes {
			return "", fmt.Errorf("it is larger than %d MB", maxFetchedFileBytes>>20)
		}
		if _, err := io.MultiWriter(tmp, sum).Write(data); err != nil {
			return "", err
		}
		at += int64(len(data))
		if at >= size {
			break
		}
		if len(data) == 0 {
			return "", io.ErrUnexpectedEOF
		}
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	dir := filepath.Join(root, hex.EncodeToString(sum.Sum(nil))[:24])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	now := s.currentTime()
	_ = os.Chtimes(dir, now, now)
	// The other computer may write paths another way.
	out := filepath.Join(dir, cmp.Or(path.Base(strings.ReplaceAll(file, `\`, "/")), "file"))
	return out, os.Rename(tmp.Name(), out)
}

func (s *Service) dropOldFetchedFiles(root string) {
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && s.currentTime().Sub(info.ModTime()) > fetchedFileKeep {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}
