//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Notes are the only store-and-forward path between the user's computers
// (docs/specs/chat-home.md 7). A note is stored first and sent when the other
// computer is connected, in order. That computer confirms what it applied, and
// only then is it forgotten here. Notes for a computer that is off or was
// removed wait.

// ErrPeerOffline is returned for a computer that is not connected right now.
var ErrPeerOffline = errors.New("that computer is not connected")

const (
	peerNoteBatch      = 50
	peerNoteBatchBytes = 512 << 10 // what one message may hold, with room to spare
	peerNoteRetryAfter = 20 * time.Second
)

// PeerNoteDeliverer hands notes to a computer and returns the number of the
// last one it applied. It returns ErrPeerOffline when the computer is not
// connected.
type PeerNoteDeliverer func(ctx context.Context, device string, notes []agentproto.PeerNote) (appliedSeq int64, err error)

// peerNoteHandler applies one note. A note is applied again when this computer
// stopped before it could record it, so applying it twice must do no harm. An
// error means it could not be applied now and is delivered again.
type peerNoteHandler func(ctx context.Context, from string, body json.RawMessage) error

type peerNotes struct {
	mu       sync.Mutex
	deliver  PeerNoteDeliverer
	sending  map[string]bool // a worker sends to the computer now
	more     map[string]bool // something was added while it did
	applying map[string]*sync.Mutex
}

// SetPeerNoteDeliverer installs what sends notes to the user's computers.
func (s *Service) SetPeerNoteDeliverer(fn PeerNoteDeliverer) {
	s.elsewhere.notes.mu.Lock()
	s.elsewhere.notes.deliver = fn
	s.elsewhere.notes.mu.Unlock()
}

// sendPeerNote stores a note for device and sends it as soon as it can.
func (s *Service) sendPeerNote(device, kind string, body any) error {
	device = strings.TrimSpace(device)
	if device == "" {
		return errors.New("note without a computer")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode note %s: %w", kind, err)
	}
	if s.db == nil {
		return errors.New("notes need the database")
	}
	if _, err := s.db.AddPeerNote(kongdb.PeerNoteRow{Device: device, Kind: kind, BodyJSON: string(raw), CreatedAtMs: s.currentTime().UnixMilli()}); err != nil {
		return fmt.Errorf("store note %s: %w", kind, err)
	}
	s.PeerConnected(device)
	return nil
}

// PeerConnected sends what waits for device. The server calls it when the
// computer connects.
func (s *Service) PeerConnected(device string) {
	device = strings.TrimSpace(device)
	if device == "" || s.db == nil || s.isClosed() {
		return
	}
	s.settleFilesOn(device)
	s.elsewhere.notes.mu.Lock()
	if s.elsewhere.notes.deliver == nil {
		s.elsewhere.notes.mu.Unlock()
		return
	}
	if s.elsewhere.notes.sending[device] {
		s.elsewhere.notes.more[device] = true
		s.elsewhere.notes.mu.Unlock()
		return
	}
	if s.elsewhere.notes.sending == nil {
		s.elsewhere.notes.sending, s.elsewhere.notes.more = map[string]bool{}, map[string]bool{}
	}
	s.elsewhere.notes.sending[device] = true
	s.elsewhere.notes.mu.Unlock()
	go s.runPeerNotes(device)
}

func (s *Service) runPeerNotes(device string) {
	for {
		err := s.sendWaitingNotes(device)
		s.elsewhere.notes.mu.Lock()
		if err == nil && s.elsewhere.notes.more[device] {
			delete(s.elsewhere.notes.more, device)
			s.elsewhere.notes.mu.Unlock()
			continue
		}
		delete(s.elsewhere.notes.sending, device)
		delete(s.elsewhere.notes.more, device)
		s.elsewhere.notes.mu.Unlock()
		if err != nil && !errors.Is(err, ErrPeerOffline) && !s.isClosed() {
			s.diagEvent("notes", "delivery_failed", map[string]any{"device": device, "error": err.Error()})
			time.AfterFunc(peerNoteRetryAfter, func() { s.PeerConnected(device) })
		}
		return
	}
}

func (s *Service) sendWaitingNotes(device string) error {
	for !s.isClosed() {
		rows, err := s.db.ListPeerNotes(device, peerNoteBatch)
		if err != nil || len(rows) == 0 {
			return err
		}
		var notes []agentproto.PeerNote
		size := 0
		for _, r := range rows {
			if size += len(r.BodyJSON); size > peerNoteBatchBytes && len(notes) > 0 {
				break
			}
			notes = append(notes, agentproto.PeerNote{Seq: r.Seq, Kind: r.Kind, Body: json.RawMessage(r.BodyJSON), AtMs: r.CreatedAtMs})
		}
		s.elsewhere.notes.mu.Lock()
		deliver := s.elsewhere.notes.deliver
		s.elsewhere.notes.mu.Unlock()
		ctx, cancel := context.WithTimeout(s.serviceRunCtx(), 30*time.Second)
		applied, err := deliver(ctx, device, notes)
		cancel()
		if err != nil {
			return err
		}
		if applied < notes[0].Seq {
			return errors.New("the computer could not apply a note yet")
		}
		if err := s.db.DeletePeerNotes(device, applied); err != nil {
			return err
		}
	}
	return nil
}

// ApplyPeerNotes applies the notes of another computer in order, each once,
// and returns the number of the last one that is applied.
func (s *Service) ApplyPeerNotes(ctx context.Context, in agentproto.DeliverPeerNotesInput) (int64, error) {
	from := strings.TrimSpace(in.From)
	if from == "" || s.db == nil {
		return 0, errors.New("notes without a sender")
	}
	s.elsewhere.notes.mu.Lock()
	if s.elsewhere.notes.applying == nil {
		s.elsewhere.notes.applying = map[string]*sync.Mutex{}
	}
	lock := s.elsewhere.notes.applying[from]
	if lock == nil {
		lock = new(sync.Mutex)
		s.elsewhere.notes.applying[from] = lock
	}
	s.elsewhere.notes.mu.Unlock()
	lock.Lock()
	defer lock.Unlock()

	applied, err := s.db.PeerNotesApplied(from)
	if err != nil {
		return 0, err
	}
	for _, note := range in.Notes {
		if note.Seq <= applied {
			continue
		}
		if handle := s.peerNoteHandler(note.Kind); handle == nil {
			// Written by a newer Kong. Holding it back would hold back every
			// note after it.
			s.diagEvent("notes", "unknown_kind", map[string]any{"device": from, "kind": note.Kind})
		} else if err := handle(ctx, from, note.Body); err != nil {
			s.diagEvent("notes", "apply_failed", map[string]any{"device": from, "kind": note.Kind, "error": err.Error()})
			return applied, nil
		}
		if err := s.db.SetPeerNotesApplied(from, note.Seq); err != nil {
			return applied, nil
		}
		applied = note.Seq
	}
	return applied, nil
}

func (s *Service) peerNoteHandler(kind string) peerNoteHandler {
	switch kind {
	case agentproto.PeerNoteLoanState:
		return noteHandler(s.applyLoanState)
	case agentproto.PeerNoteLoanChanged:
		return noteHandler(s.applyLoanChanged)
	case agentproto.PeerNoteProjectRemoved:
		return noteHandler(s.applyProjectRemoved)
	case agentproto.PeerNoteAskAnswered:
		return noteHandler(s.applyAskAnswered)
	case agentproto.PeerNoteSessionWaits:
		return noteHandler(s.applySessionWaits)
	case agentproto.PeerNoteWorkEnded:
		return noteHandler(s.applyWorkEnded)
	case agentproto.PeerNoteWorkProgress:
		return noteHandler(s.applyWorkProgress)
	case agentproto.PeerNoteInbound:
		return noteHandler(s.applyInbound)
	case agentproto.PeerNoteActivity:
		return noteHandler(s.applyActivity)
	case agentproto.PeerNoteActivityGone:
		return noteHandler(s.applyActivityGone)
	case agentproto.PeerNoteUserTrace:
		return noteHandler(s.applyUserTrace)
	case agentproto.PeerNoteInterests:
		return noteHandler(s.applyInterests)
	case agentproto.PeerNoteBotCard:
		return noteHandler(s.applyBotCard)
	case agentproto.PeerNoteBotChanged:
		return noteHandler(s.applyBotChanged)
	case agentproto.PeerNoteGoOn:
		return noteHandler(s.applyGoOn)
	case agentproto.PeerNoteTurnEnded:
		return noteHandler(s.applyTurnEnded)
	case agentproto.PeerNoteServiceEnded:
		return noteHandler(s.applyServiceEnded)
	case agentproto.PeerNoteChatDeleted:
		return noteHandler(s.applyChatDeleted)
	case agentproto.PeerNoteRoomNews:
		return noteHandler(s.applyRoomNews)
	case agentproto.PeerNoteRoomReport:
		return noteHandler(s.applyRoomReport)
	case agentproto.PeerNoteRoomBot:
		return noteHandler(s.applyRoomBot)
	case agentproto.PeerNoteFlowNews:
		return noteHandler(s.applyFlowNews)
	case agentproto.PeerNoteFlowReport:
		return noteHandler(s.applyFlowReport)
	case agentproto.PeerNoteFlowStands:
		return noteHandler(s.applyFlowStands)
	case agentproto.PeerNoteFlowTask:
		return noteHandler(s.applyFlowForTask)
	case agentproto.PeerNoteIssueArrives:
		return noteHandler(s.applyIssueArrives)
	case agentproto.PeerNoteIssueChange:
		return noteHandler(s.applyIssueNews)
	case agentproto.PeerNoteIssueRefused:
		return noteHandler(s.applyIssueRefused)
	case agentproto.PeerNoteIssueWork:
		return noteHandler(s.applyIssueWork)
	case agentproto.PeerNoteIssueClaim:
		return noteHandler(s.applyIssueClaim)
	}
	return nil
}

// noteHandler reads the body of a note for fn. A body that cannot be read is
// dropped: it would not get better.
func noteHandler[T any](fn func(ctx context.Context, from string, body T) error) peerNoteHandler {
	return func(ctx context.Context, from string, raw json.RawMessage) error {
		var body T
		if json.Unmarshal(raw, &body) != nil {
			return nil
		}
		return fn(ctx, from, body)
	}
}
