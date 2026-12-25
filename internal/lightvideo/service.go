package lightvideo

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	keptBytes = 64 << 20
	keptLooks = 64
	// aheadPieces are made while the player still plays what it has.
	aheadPieces = 3
	// atOnce bounds the encoders that run beside whatever else the computer does.
	atOnce = 2
	// makeBudget ends an encoder that hangs.
	makeBudget = time.Minute
)

// ErrNoSuchPart reports a size or piece the video does not have.
var ErrNoSuchPart = errors.New("lightvideo: no such part")

// File is a version of a video file: Tag changes with its content.
type File struct {
	Path, Tag string
	Bytes     int64
}

// Service makes pieces, keeps them for the next who asks, and works ahead of
// the player.
type Service struct {
	open func() (Maker, error)

	once    sync.Once
	maker   Maker
	openErr error
	slots   chan struct{}

	mu     sync.Mutex
	looks  map[File]Look
	pieces map[pieceKey]*pieceWork
	order  list.List // of pieceKey, the last used first
	bytes  int
}

type pieceKey struct {
	file File
	size string
	i    int
}

type pieceWork struct {
	done chan struct{}
	data []byte
	err  error
	at   *list.Element
}

// New returns a service on the maker that open gives, once one is needed.
func New(open func() (Maker, error)) *Service {
	return &Service{
		open: open, slots: make(chan struct{}, atOnce),
		looks: map[File]Look{}, pieces: map[pieceKey]*pieceWork{},
	}
}

func (s *Service) ready() (Maker, error) {
	s.once.Do(func() {
		if s.open == nil {
			s.openErr = errors.ErrUnsupported
			return
		}
		s.maker, s.openErr = s.open()
	})
	return s.maker, s.openErr
}

// Look returns what a file holds.
func (s *Service) Look(ctx context.Context, f File) (Look, error) {
	s.mu.Lock()
	look, ok := s.looks[f]
	s.mu.Unlock()
	if ok {
		return look, nil
	}
	maker, err := s.ready()
	if err != nil {
		return Look{}, err
	}
	if look, err = maker.Look(ctx, f.Path); err != nil {
		return Look{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.looks) >= keptLooks {
		clear(s.looks)
	}
	s.looks[f] = look
	return look, nil
}

// Piece returns piece i of a file in the size named, as a transport stream.
func (s *Service) Piece(ctx context.Context, f File, size string, i int) ([]byte, error) {
	look, err := s.Look(ctx, f)
	if err != nil {
		return nil, err
	}
	for _, have := range look.Sizes(f.Bytes) {
		if have.Name != size || i < 0 || i >= look.pieces() {
			continue
		}
		work := s.start(f, look, have, i)
		select {
		case <-work.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		for next := i + 1; next <= i+aheadPieces && next < look.pieces(); next++ {
			s.start(f, look, have, next)
		}
		return work.data, work.err
	}
	return nil, ErrNoSuchPart
}

// start returns the work on a piece, which goes on when who asked for it left:
// the player that went to another size or place may come back.
func (s *Service) start(f File, look Look, size Size, i int) *pieceWork {
	key := pieceKey{f, size.Name, i}
	s.mu.Lock()
	defer s.mu.Unlock()
	if work := s.pieces[key]; work != nil {
		if work.at != nil {
			s.order.MoveToFront(work.at)
		}
		return work
	}
	work := &pieceWork{done: make(chan struct{})}
	s.pieces[key] = work
	go func() {
		s.slots <- struct{}{}
		data, err := s.make(f, look.piece(size, i))
		<-s.slots
		s.mu.Lock()
		defer s.mu.Unlock()
		work.data, work.err = data, err
		close(work.done)
		if err != nil {
			delete(s.pieces, key)
			return
		}
		work.at = s.order.PushFront(key)
		s.bytes += len(data)
		for s.bytes > keptBytes && s.order.Len() > 1 {
			oldest := s.order.Back()
			old := s.order.Remove(oldest).(pieceKey)
			s.bytes -= len(s.pieces[old].data)
			delete(s.pieces, old)
		}
	}()
	return work
}

func (s *Service) make(f File, p Piece) ([]byte, error) {
	maker, err := s.ready()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), makeBudget)
	defer cancel()
	made, err := maker.Make(ctx, f.Path, p)
	if err != nil {
		return nil, fmt.Errorf("make %s to %s: %w", p.From, p.To, err)
	}
	return segment(p, made)
}
