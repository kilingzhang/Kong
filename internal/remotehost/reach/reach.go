// Package reach is what Kong and its helper on Windows say to each other.
//
// Windows keeps the clicks, the keys and the pictures of an ordinary program
// away from the windows of programs with administrator rights, from its
// question about those rights, and from the lock screen. The helper runs as a
// service, so Windows lets it through. It does four things and nothing else: it
// tells what the screen shows, takes a picture of it, passes on input, and
// presses Ctrl+Alt+Delete.
// Active spec: docs/specs/remote-desktop-and-permissions.md
package reach

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// PipeName is where the helper listens. winhost's win_reach.rs has the same.
	PipeName = `\\.\pipe\KongReach`
	// ServiceName is the service in Windows, and DisplayName what people read.
	ServiceName = "KongReach"
	DisplayName = "Kong Helper"
	// FolderName is the helper's folder in Program Files, where only an
	// administrator may write.
	FolderName = "Kong Helper"
	// ExeName is the program, beside Kong's own and in FolderName.
	ExeName = "Kong Helper.exe"
	// Version is raised when the two no longer understand each other.
	Version = 1
)

// What Kong asks for.
const (
	AskState   uint32 = 1 // nothing in, State as one line out
	AskInput   uint32 = 2 // INPUT structures in, how many Windows took out
	AskPicture uint32 = 3 // Area in, BGRA rows from the top out
	// AskAttention presses Ctrl+Alt+Delete, which Windows takes from no program.
	AskAttention uint32 = 4 // nothing in, nothing out
)

const (
	// InputSize is the size of INPUT in 64-bit Windows.
	InputSize = 40
	// maxAsk holds a long text that is typed at once: two INPUTs a letter.
	maxAsk = InputSize * 16384
)

// State is what the screen shows right now.
type State struct {
	// Locked is the lock screen. Secure is any desktop that Windows keeps from
	// ordinary programs: the lock screen, or its question about rights.
	Locked, Secure bool
	// Program has the keyboard, by its path.
	Program string
}

// Line is the state as it is sent, the version of the helper first.
func (s State) Line() []byte {
	return fmt.Appendf(nil, "%d %t %t %s", Version, s.Locked, s.Secure, s.Program)
}

// Area is a part of the screen, in its real pixels.
type Area struct{ X, Y, Width, Height int32 }

// maxSide is the longest side of a picture, so that a wrong number asks for no
// memory that the computer does not have.
const maxSide = 16384

func (a Area) check() error {
	if a.Width <= 0 || a.Height <= 0 || a.Width > maxSide || a.Height > maxSide {
		return fmt.Errorf("no picture of %d by %d", a.Width, a.Height)
	}
	return nil
}

// ReadArea reads what AskPicture brings.
func ReadArea(b []byte) (Area, error) {
	if len(b) != 16 {
		return Area{}, errors.New("an area has four numbers")
	}
	n := func(i int) int32 { return int32(binary.LittleEndian.Uint32(b[i*4:])) }
	a := Area{X: n(0), Y: n(1), Width: n(2), Height: n(3)}
	return a, a.check()
}

// CheckInput reports input that is no list of mouse and keyboard INPUTs.
func CheckInput(b []byte) error {
	if len(b) == 0 || len(b)%InputSize != 0 {
		return errors.New("this is no input")
	}
	for at := 0; at < len(b); at += InputSize {
		if kind := binary.LittleEndian.Uint32(b[at:]); kind > 1 {
			return fmt.Errorf("input of kind %d", kind)
		}
	}
	return nil
}

// ReadAsk reads one question.
func ReadAsk(r io.Reader) (uint32, []byte, error) {
	var head [8]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	kind, size := binary.LittleEndian.Uint32(head[:]), binary.LittleEndian.Uint32(head[4:])
	if size > maxAsk {
		return 0, nil, fmt.Errorf("a question of %d bytes", size)
	}
	body := make([]byte, size)
	_, err := io.ReadFull(r, body)
	return kind, body, err
}

// WriteAnswer answers one question: zero and the answer, or one and the reason.
func WriteAnswer(w io.Writer, body []byte, failed error) error {
	var head [8]byte
	if failed != nil {
		binary.LittleEndian.PutUint32(head[:], 1)
		body = []byte(failed.Error())
	}
	binary.LittleEndian.PutUint32(head[4:], uint32(len(body)))
	if _, err := w.Write(head[:]); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}
