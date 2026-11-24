//go:build !ios && !android

package termsvc

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"kong/internal/resourcediag"
)

// Ownership is recorded only for interrupted terminal roots. The filename binds
// the resource incident to the terminal's kernel identity; a rebind revokes it.
func terminalOwnershipPath(dir, sessionID string, id resourcediag.Identity) string {
	return filepath.Join(dir, "resource-terminal-owners", fmt.Sprintf("%x-%d-%d", sha256.Sum256([]byte(sessionID)), id.PID, id.Started))
}

func (s *session) forgetResourceTerminalLocked() error {
	if s.resourceOwnershipFile == "" {
		return nil
	}
	err := os.Remove(s.resourceOwnershipFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.resourceOwnershipFile = ""
	return nil
}

func (s *Service) RememberResourceTerminals(event resourcediag.Exceedance, dir, instanceID string) error {
	s.mu.Lock()
	terminals := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		terminals = append(terminals, sess)
	}
	s.mu.Unlock()
	processes := make(map[resourcediag.Identity]bool, len(event.Processes))
	for _, id := range event.Processes {
		processes[id] = true
	}
	var failures []error
	for _, sess := range terminals {
		sess.mu.Lock()
		root := sess.resourceProcess
		id := resourcediag.Identity{PID: root.PID, Started: root.Started}
		if !sess.closed && !sess.exited && root.SessionID == event.SessionID && processes[id] && root.Started > 0 {
			path := terminalOwnershipPath(dir, event.SessionID, id)
			err := os.MkdirAll(filepath.Dir(path), 0700)
			if err == nil {
				// Create once. A partial write cannot authorize recovery under another owner.
				var f *os.File
				f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err == nil {
					writeErr := json.NewEncoder(f).Encode(instanceID)
					err = errors.Join(writeErr, f.Close())
					if err != nil {
						_ = os.Remove(path)
					}
				} else if errors.Is(err, os.ErrExist) && path == sess.resourceOwnershipFile {
					err = nil
				}
			}
			if err == nil {
				sess.resourceOwnershipFile = path
			} else {
				failures = append(failures, err)
			}
		}
		sess.mu.Unlock()
	}
	return errors.Join(failures...)
}

// A new service has no PTY handles from its predecessor. Restore only roots
// with a surviving, unrevoked ownership record and the same kernel birth time.
func (s *Service) RestoreResourceTerminals(event resourcediag.Exceedance, dir, instanceID string) error {
	if s.resourceEvent == nil {
		return nil
	}
	for _, id := range event.Processes {
		path := terminalOwnershipPath(dir, event.SessionID, id)
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var creator string
		if json.Unmarshal(b, &creator) != nil || creator == "" || creator == instanceID {
			continue
		}
		current, err := resourcediag.ProcessIdentity(id.PID)
		if err != nil {
			return err
		}
		if current != id {
			_ = os.Remove(path)
			continue
		}
		s.resourceEvent(resourcediag.Event{Kind: "root_start", Group: "terminal", SessionID: event.SessionID, PID: id.PID, Started: id.Started})
	}
	return nil
}
