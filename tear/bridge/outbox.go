// Outbox target for the Tear model tests.
//
// The bridge drives the real internal/ui/chat/outbox.Controller over a fake
// Host that stays in synchronous test mode (RuntimeReady=false), so loading,
// saving, dispatch, and retry outcomes are deterministic. Entries are exposed
// by reading the controller's on-disk outbox file, which is written
// synchronously in this mode.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/chat/outbox"
	"kong/internal/ui/kit"

	"github.com/egoist/mygo/ui"
)

const obOutboxFile = "mobile-outbox.json"

type obAction struct {
	Op                  string   `json:"op"`
	Session             string   `json:"session"`
	Prompt              string   `json:"prompt"`
	BlockID             string   `json:"blockId"`
	ClientMessageID     string   `json:"clientMessageId"`
	Attachments         []string `json:"attachments"`
	ID                  string   `json:"id"`
	Server              string   `json:"server"`
	GatewayHost         string   `json:"gatewayHost"`
	Online              bool     `json:"online"`
	SendMode            string   `json:"sendMode"`
	Desktop             bool     `json:"desktop"`
	ForceEnabled        bool     `json:"forceEnabled"`
	SeedState           string   `json:"seedState"`
	SeedServerID        string   `json:"seedServerId"`
	SeedClientMessageID string   `json:"seedClientMessageId"`
}

type obFileEntry struct {
	ID              string   `json:"id"`
	GatewayHostID   string   `json:"gatewayHostId,omitempty"`
	SessionID       string   `json:"sessionId"`
	ServerID        string   `json:"serverId"`
	BlockID         string   `json:"blockId,omitempty"`
	Prompt          string   `json:"prompt"`
	ClientMessageID string   `json:"clientMessageId,omitempty"`
	Attachments     []string `json:"attachments,omitempty"`
	State           string   `json:"state"`
	LastError       string   `json:"lastError,omitempty"`
	Attempts        int      `json:"attempts,omitempty"`
}

type obEntryView struct {
	ID              string   `json:"id"`
	SessionID       string   `json:"sessionId"`
	ServerID        string   `json:"serverId"`
	GatewayHostID   string   `json:"gatewayHostId"`
	BlockID         string   `json:"blockId"`
	Prompt          string   `json:"prompt"`
	ClientMessageID string   `json:"clientMessageId"`
	Attachments     []string `json:"attachments"`
	State           string   `json:"state"`
	LastError       string   `json:"lastError"`
	Attempts        int      `json:"attempts"`
}

type obRestored struct {
	BlockID     string   `json:"blockId"`
	Prompt      string   `json:"prompt"`
	Attachments []string `json:"attachments"`
}

type obHostView struct {
	GatewayHost   string      `json:"gatewayHost"`
	Dispatched    []string    `json:"dispatched"`
	LastRestored  *obRestored `json:"lastRestored,omitempty"`
	SeqBumps      int         `json:"seqBumps"`
	Invalidations int         `json:"invalidations"`
}

type obReply struct {
	Entries   []obEntryView `json:"entries"`
	Created   *obEntryView  `json:"created,omitempty"`
	Listed    []obEntryView `json:"listed"`
	Removed   bool          `json:"removed"`
	Edited    bool          `json:"edited"`
	Enabled   bool          `json:"enabled"`
	Host      obHostView    `json:"host"`
	Error     string        `json:"error,omitempty"`
	ErrorKind string        `json:"errorKind,omitempty"`
}

// obHost is the synchronous fake outbox.Host.
type obHost struct {
	desktop       bool
	activeGateway string
	online        map[string]bool
	dir           string
	sendMode      string
	lastRestored  *obRestored
	dispatched    []string
	seqBumps      int
	invalidations int
}

func (h *obHost) IsDesktopPlatform() bool { return h.desktop }
func (h *obHost) RuntimeReady() bool      { return false }
func (h *obHost) AgentStateDir() string   { return h.dir }
func (h *obHost) ActiveGatewayHostID() string {
	return h.activeGateway
}

func (h *obHost) MatchesGatewayHostID(saved string) bool {
	saved = strings.TrimSpace(saved)
	return saved == "" || saved == h.activeGateway
}

func (h *obHost) HasControlBackendFor(serverID string) bool {
	online, ok := h.online[serverID]
	if !ok {
		return true
	}
	return online
}

func (h *obHost) BumpSessionContentSeq(string) { h.seqBumps++ }
func (h *obHost) InvalidateAllWindows()        { h.invalidations++ }

func (h *obHost) RestoreDraftToBlock(blockID, prompt string, atts []string, _ []agentproto.MediaInput, _ []agentproto.SkillInput, _ []agentproto.MentionInput) {
	h.lastRestored = &obRestored{
		BlockID:     blockID,
		Prompt:      prompt,
		Attachments: append([]string(nil), atts...),
	}
}

func (h *obHost) DispatchEntry(entry outbox.Entry, onResult func(error)) {
	h.dispatched = append(h.dispatched, entry.Prompt)
	switch h.sendMode {
	case "net":
		onResult(errors.New("connection reset by peer"))
	case "fatal":
		onResult(errors.New("boom"))
	case "translation":
		onResult(errors.New("translation rejected"))
	default:
		onResult(nil)
	}
}

func (h *obHost) DeliveredClientMessage(string, string) bool { return false }
func (h *obHost) TranslationEnabledFor(string, string) bool  { return false }
func (h *obHost) IsTranslationError(err error) bool          { return h.sendMode == "translation" }
func (h *obHost) FormatError(err error) string {
	if err == nil {
		return ""
	}
	return "formatted: " + err.Error()
}
func (h *obHost) ContentFontSize() float32                      { return 13 }
func (h *obHost) ProseLineHeight() float32                      { return 1.5 }
func (h *obHost) MotionDisabled(*ui.Context) bool               { return false }
func (h *obHost) TouchControlSize(*ui.Context, float32) float32 { return 0 }
func (h *obHost) TouchHapticLight(*ui.Context)                  {}
func (h *obHost) TouchHapticSelection(*ui.Context)              {}
func (h *obHost) IsAudioPath(string) bool                       { return false }
func (h *obHost) FileIcon(string) kit.IconRef                   { return kit.IconRef{} }
func (h *obHost) OptimisticMediaLabel(string, []agentproto.MediaInput, []string) string {
	return ""
}

type obServer struct {
	host    *obHost
	ctl     *outbox.Controller
	dir     string
	removed bool
	edited  bool
	listed  []outbox.Entry
}

func newObServer() *obServer {
	dir, err := os.MkdirTemp("", "kong-tear-outbox-")
	if err != nil {
		dir = "/tmp/kong-tear-outbox"
		_ = os.MkdirAll(dir, 0o700)
	}
	s := &obServer{dir: dir}
	s.reset()
	return s
}

func (s *obServer) path() string { return filepath.Join(s.dir, obOutboxFile) }

func (s *obServer) reset() {
	_ = os.Remove(s.path())
	s.host = &obHost{
		dir:    s.dir,
		online: map[string]bool{},
	}
	s.ctl = outbox.NewController(s.host)
	s.ctl.TestRetryDelay = time.Hour
	s.removed = false
	s.edited = false
	s.listed = nil
}

func obDeriveServer(entityID string) string {
	if strings.HasPrefix(entityID, "@") {
		if slash := strings.IndexByte(entityID, '/'); slash > 1 {
			return entityID[1:slash]
		}
	}
	return "local"
}

func obNormalizeServer(id string) string {
	v := strings.TrimSpace(id)
	if v == "" || strings.EqualFold(v, "local") {
		return "local"
	}
	return v
}

func obViewOfEntry(e outbox.Entry) obEntryView {
	return obEntryView{
		ID:              e.ID,
		SessionID:       e.SessionID,
		ServerID:        e.ServerID,
		GatewayHostID:   e.GatewayHostID,
		BlockID:         e.BlockID,
		Prompt:          e.Prompt,
		ClientMessageID: e.ClientMessageID,
		Attachments:     append([]string(nil), e.Attachments...),
		State:           e.State,
		LastError:       e.LastError,
		Attempts:        e.Attempts,
	}
}

// readOutboxEntries mirrors parseOutboxDiskEntries normalization for the
// fields the model tracks. Entries are always seeded with a client message ID,
// so no random ID generation is needed here.
func (s *obServer) readOutboxEntries() []obEntryView {
	raw, err := os.ReadFile(s.path())
	if err != nil {
		return []obEntryView{}
	}
	var disk struct {
		Entries []obFileEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &disk); err != nil {
		return []obEntryView{}
	}
	out := make([]obEntryView, 0, len(disk.Entries))
	for _, e := range disk.Entries {
		if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.SessionID) == "" {
			continue
		}
		state := e.State
		if state == outbox.StateSending || state == "" {
			state = outbox.StateQueued
		}
		serverID := e.ServerID
		if serverID == "" {
			serverID = obDeriveServer(e.SessionID)
		}
		out = append(out, obEntryView{
			ID:              e.ID,
			SessionID:       e.SessionID,
			ServerID:        serverID,
			GatewayHostID:   e.GatewayHostID,
			BlockID:         e.BlockID,
			Prompt:          e.Prompt,
			ClientMessageID: e.ClientMessageID,
			Attachments:     append([]string(nil), e.Attachments...),
			State:           state,
			LastError:       e.LastError,
			Attempts:        e.Attempts,
		})
	}
	return out
}

func (s *obServer) seed(a obAction) {
	s.reset()
	if strings.TrimSpace(a.ID) == "" || strings.TrimSpace(a.Session) == "" {
		return
	}
	disk := struct {
		Version int           `json:"version"`
		Entries []obFileEntry `json:"entries"`
	}{
		Version: 1,
		Entries: []obFileEntry{{
			ID:              a.ID,
			SessionID:       a.Session,
			ServerID:        a.SeedServerID,
			Prompt:          a.Prompt,
			ClientMessageID: a.SeedClientMessageID,
			State:           a.SeedState,
		}},
	}
	payload, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(s.path(), payload, 0o600)
}

func (s *obServer) reply() obReply {
	rep := obReply{
		Entries: s.readOutboxEntries(),
		Removed: s.removed,
		Edited:  s.edited,
		Enabled: s.ctl.Enabled(),
		Host: obHostView{
			GatewayHost:   s.host.activeGateway,
			Dispatched:    append([]string(nil), s.host.dispatched...),
			SeqBumps:      s.host.seqBumps,
			Invalidations: s.host.invalidations,
		},
	}
	if s.host.lastRestored != nil {
		cp := *s.host.lastRestored
		cp.Attachments = append([]string(nil), cp.Attachments...)
		rep.Host.LastRestored = &cp
	}
	if s.listed != nil {
		rep.Listed = make([]obEntryView, 0, len(s.listed))
		for _, e := range s.listed {
			rep.Listed = append(rep.Listed, obViewOfEntry(e))
		}
	} else {
		rep.Listed = []obEntryView{}
	}
	return rep
}

func (s *obServer) handle(req request) response {
	var a obAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	a.Op = req.Op
	s.removed = false
	s.edited = false
	s.listed = nil
	var (
		created bool
		entry   outbox.Entry
	)
	switch req.Op {
	case "reset":
		s.reset()
	case "seed":
		s.seed(a)
	case "enqueue":
		entry = s.ctl.Enqueue(outbox.EnqueueRequest{
			SessionID:       a.Session,
			BlockID:         a.BlockID,
			Prompt:          a.Prompt,
			ClientMessageID: a.ClientMessageID,
			Attachments:     append([]string(nil), a.Attachments...),
		})
		created = true
	case "remove":
		s.removed = s.ctl.RemoveEntry(a.ID)
	case "edit":
		s.edited = s.ctl.EditEntry(a.ID, a.BlockID)
	case "retry":
		s.ctl.RetryEntry(a.ID)
	case "drain_server":
		s.ctl.DrainForServer(a.Server)
	case "drain_all":
		s.ctl.DrainForAllConnected()
	case "list":
		s.listed = s.ctl.EntriesForSession(a.Session)
		if s.listed == nil {
			s.listed = []outbox.Entry{}
		}
	case "set_gateway":
		s.host.activeGateway = strings.TrimSpace(a.GatewayHost)
	case "set_online":
		s.host.online[obNormalizeServer(a.Server)] = a.Online
	case "set_send":
		s.host.sendMode = a.SendMode
	case "set_platform":
		s.host.desktop = a.Desktop
		s.ctl.ForceEnabled = a.ForceEnabled
	case "reload":
		s.ctl = outbox.NewController(s.host)
		s.ctl.TestRetryDelay = time.Hour
	case "snapshot":
	default:
		return response{ID: req.ID, OK: false, Error: fmt.Sprintf("unknown op %q", a.Op)}
	}
	rep := s.reply()
	if created {
		v := obViewOfEntry(entry)
		rep.Created = &v
	}
	return response{ID: req.ID, OK: true, Result: rep}
}
