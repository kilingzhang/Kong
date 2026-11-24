//go:build !darwin && !linux && !windows && !ios && !android

package termsvc

import "errors"

type ptyOptions struct {
	Path   string
	Args   []string
	Dir    string
	Env    []string
	Cols   int
	Rows   int
	Width  int
	Height int
}

var errPTYClosed = errors.New("pty: closed")

type ptyProc struct {
	exited chan struct{}
}

func startPTY(ptyOptions) (*ptyProc, error) {
	return nil, errors.ErrUnsupported
}

func (p *ptyProc) Wait() (int, error)                { return 0, errors.ErrUnsupported }
func (p *ptyProc) Exited() <-chan struct{}           { return p.exited }
func (p *ptyProc) Read([]byte) (int, error)          { return 0, errors.ErrUnsupported }
func (p *ptyProc) Write([]byte) (int, error)         { return 0, errors.ErrUnsupported }
func (p *ptyProc) Resize(cols, rows, w, h int) error { return errors.ErrUnsupported }
func (p *ptyProc) Pid() int                          { return 0 }
func (p *ptyProc) Foreground() int                   { return 0 }
func (p *ptyProc) Close() error                      { return nil }
func (p *ptyProc) Kill() error                       { return errors.ErrUnsupported }
