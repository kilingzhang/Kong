package kongrpc

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
)

// desktopFilesAtOnce is how many files travel to a desktop at the same time.
const desktopFilesAtOnce = 3

// DesktopSend is what a file goes to another computer's desktop with. Control
// of that computer's screen is only needed where its Kong is older.
type DesktopSend struct {
	SessionID, LeaseID string
}

// SendToDesktop puts files of this device on the desktop of the computer that c
// talks to, and returns their paths there. Some may arrive when others fail;
// the error then tells why.
func (c *Client) SendToDesktop(ctx context.Context, paths []string, by DesktopSend) ([]string, error) {
	saved := make([]string, len(paths))
	errs := make([]error, len(paths))
	// An older computer finds the same free name for two files of one name that
	// come at once.
	var saving sync.Mutex
	send := func(path string) (string, error) {
		name := filepath.Base(path)
		uploaded, err := c.UploadAttachmentFile(ctx, path, name, "application/octet-stream")
		if err != nil {
			return "", err
		}
		saving.Lock()
		defer saving.Unlock()
		var out struct {
			Path string `json:"path"`
		}
		err = c.Call(ctx, "remotehost.file.save_desktop", map[string]any{
			"session_id": by.SessionID, "lease_id": by.LeaseID, "upload_path": uploaded, "filename": name,
		}, &out)
		return out.Path, err
	}
	var sending sync.WaitGroup
	free := make(chan struct{}, desktopFilesAtOnce)
	for i, path := range paths {
		free <- struct{}{}
		sending.Go(func() {
			saved[i], errs[i] = send(path)
			<-free
		})
	}
	sending.Wait()
	there := saved[:0]
	for i, path := range saved {
		if errs[i] == nil {
			there = append(there, path)
		}
	}
	return there, errors.Join(errs...)
}
