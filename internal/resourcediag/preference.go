package resourcediag

import (
	"encoding/json"
	"errors"
	"os"
)

// The GUI writes its preferences with an atomic rename. Check the existing
// file on work or pressure notifications, without a separate preference poll.
type loggingPreference struct {
	path    string
	info    os.FileInfo
	collect bool
}

func (p *loggingPreference) enabled() bool {
	info, err := os.Stat(p.path)
	if err != nil {
		p.info = nil
		return errors.Is(err, os.ErrNotExist) // Kong's default is enabled.
	}
	if p.info != nil && os.SameFile(info, p.info) && info.ModTime() == p.info.ModTime() && info.Size() == p.info.Size() {
		return p.collect
	}
	f, err := os.Open(p.path)
	if err != nil {
		return false
	}
	defer f.Close()
	var prefs struct {
		Developer struct {
			Enabled bool `json:"enabled"`
		} `json:"developer"`
	}
	prefs.Developer.Enabled = true
	p.collect = json.NewDecoder(f).Decode(&prefs) == nil && prefs.Developer.Enabled
	p.info = info
	return p.collect
}
