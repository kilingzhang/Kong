package transport

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// ReadBoundedLine reads one LF-terminated line from r while capping total buffered bytes at maxBytes.
func ReadBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	if r == nil {
		return nil, io.EOF
	}
	if maxBytes <= 0 {
		maxBytes = 16 * 1024 * 1024
	}
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(frag) > 0 {
			if len(line)+len(frag) > maxBytes {
				return nil, fmt.Errorf("ACP JSON-RPC message exceeded %d bytes", maxBytes)
			}
			line = append(line, frag...)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if err != nil {
				return bytes.TrimRight(line, "\r\n"), err
			}
			return bytes.TrimRight(line, "\r\n"), nil
		}
	}
}
