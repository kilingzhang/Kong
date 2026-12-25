//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/meshjournal"
)

const (
	// meshJournalSize is how many link events and how many request records
	// a device keeps, and the most a phone's upload may carry of each.
	meshJournalSize = 1000
	// maxPhoneJournals bounds the phone journals a computer keeps; the
	// oldest upload goes first.
	maxPhoneJournals = 16
	// maxJournalText bounds a phone's label and kind.
	maxJournalText = 128
)

// meshEvidence is a computer's link and request journal and the journals
// phones uploaded to it, all in memory.
type meshEvidence struct {
	once    sync.Once
	journal *meshjournal.Journal
	mu      sync.Mutex
	phones  map[string]kongproto.MeshJournal
}

// meshJournal returns this computer's journal.
func (s *Server) meshJournal() *meshjournal.Journal {
	s.evidence.once.Do(func() { s.evidence.journal = meshjournal.New(meshJournalSize) })
	return s.evidence.journal
}

// recordRequest journals a slow or unanswered request of a client of this
// server to device.
func (s *Server) recordRequest(device string, rec kongrpc.RequestRecord) {
	s.meshJournal().AddRequest(rec.Entry(device))
}

// peerDeviceID names a registry record in the journals: its device key, or
// its host ID for a computer reached only by SSH.
func peerDeviceID(rec kongproto.HostRecord) string {
	if key := recordDeviceKey(rec); key != "" {
		return key
	}
	return firstNonEmptyString(rec.HostID, rec.ID)
}

func (s *Server) registerMeshJournalMethods() {
	s.RegisterMethod("server.memory", s.handleServerMemory)
	s.RegisterMethod("mesh.links.journal", func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading the link journal is only for your devices.")
		}
		return s.meshLinksJournal(), nil
	})
	s.RegisterMethod("mesh.journal.upload", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Uploading a link journal is only for your devices.")
		}
		key, ok := kongproto.ParseP2PEndpoint(p.RemoteAddr)
		if !ok {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "A journal is uploaded on the device's link.")
		}
		var in kongproto.MeshJournalUploadInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		s.storePhoneJournal(key, in.Journal)
		return struct{}{}, nil
	})
}

// meshLinksJournal is this computer's journal and the phones' journals, the
// latest upload first.
func (s *Server) meshLinksJournal() kongproto.MeshLinksJournalOutput {
	links, requests := s.meshJournal().Snapshot()
	s.mu.Lock()
	label := pathfmt.DisplayHostLabel(strings.TrimSpace(s.currentHostLabelLocked()))
	s.mu.Unlock()
	out := kongproto.MeshLinksJournalOutput{
		SampledAtMs: time.Now().UnixMilli(),
		Self: kongproto.MeshJournal{
			Device:   s.transports.links.Info().EndpointID,
			Label:    label,
			Kind:     kongproto.DeviceKindComputer,
			Links:    links,
			Requests: requests,
		},
	}
	s.evidence.mu.Lock()
	for _, j := range s.evidence.phones {
		out.Phones = append(out.Phones, j)
	}
	s.evidence.mu.Unlock()
	sort.Slice(out.Phones, func(i, k int) bool { return out.Phones[i].UploadedAtMs > out.Phones[k].UploadedAtMs })
	return out
}

// storePhoneJournal replaces the journal of the phone with device key key.
// The key comes from the link the upload arrived on, never from the upload.
func (s *Server) storePhoneJournal(key string, j kongproto.MeshJournal) {
	j.Device = key
	j.Label = truncateJournalText(j.Label)
	j.Kind = truncateJournalText(j.Kind)
	j.Links = newestOf(j.Links, meshJournalSize)
	j.Requests = newestOf(j.Requests, meshJournalSize)
	j.UploadedAtMs = time.Now().UnixMilli()
	s.evidence.mu.Lock()
	defer s.evidence.mu.Unlock()
	if s.evidence.phones == nil {
		s.evidence.phones = make(map[string]kongproto.MeshJournal)
	}
	s.evidence.phones[key] = j
	for len(s.evidence.phones) > maxPhoneJournals {
		oldest := ""
		for k, v := range s.evidence.phones {
			if oldest == "" || v.UploadedAtMs < s.evidence.phones[oldest].UploadedAtMs {
				oldest = k
			}
		}
		delete(s.evidence.phones, oldest)
	}
}

func truncateJournalText(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > maxJournalText {
		v = v[:maxJournalText]
	}
	return v
}

func newestOf[T any](items []T, n int) []T {
	if len(items) > n {
		return items[len(items)-n:]
	}
	return items
}

// journalLinkEvent journals a link event of this computer.
func (s *Server) journalLinkEvent(ev meshconn.LinkEvent) {
	if meshjournal.Journaled(ev) {
		s.meshJournal().AddLink(meshjournal.LinkEntry(ev))
	}
}
