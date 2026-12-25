package nodebridge

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// sameFor is how long a file counts as the version it was. A player asks many
// times as it opens and moves in a file, and each question costs a trip.
const sameFor = 15 * time.Second

// seenVersions remembers which version of a file was there a moment ago.
type seenVersions struct {
	mu   sync.Mutex
	last map[[2]string]seenVersion
}

type seenVersion struct {
	tag string
	at  time.Time
}

func (s *seenVersions) get(node, path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.last[[2]string{node, path}]
	if time.Since(v.at) > sameFor {
		return ""
	}
	return v.tag
}

// set remembers a version that the file's computer named just now, and with ""
// forgets the one it had.
func (s *seenVersions) set(node, path, tag string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, v := range s.last {
		if time.Since(v.at) > sameFor {
			delete(s.last, key)
		}
	}
	if s.last == nil {
		s.last = map[[2]string]seenVersion{}
	}
	if tag == "" {
		delete(s.last, [2]string{node, path})
		return
	}
	s.last[[2]string{node, path}] = seenVersion{tag, time.Now()}
}

var errNoVersion = errors.New("the other computer names no version of its files")

// ReadFile reads what is asked for to dst.
type ReadFile func(ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error)

// ServeFile answers a web view's request for the file that ask names. It
// reports false, and answers nothing, where only the file's computer can. An
// error after that cut the answer short.
func ServeFile(w http.ResponseWriter, r *http.Request, ask kongrpc.FileAsk, read ReadFile) (answered bool, err error) {
	return serveFile(w, r, ask, nil, nil, read)
}

func serveFile(w http.ResponseWriter, r *http.Request, ask kongrpc.FileAsk, seen *seenVersions, reached func(at int64), read ReadFile) (answered bool, err error) {
	from, first, ranged, ok := askedRange(r.Header.Get("Range"))
	if r.Method != http.MethodGet || !ok {
		return false, nil
	}
	ask.From, ask.First = from, first
	if !ranged {
		ask.Known = r.Header.Get("If-None-Match")
	}
	begun, nothing := false, false
	out := &progressWriter{to: w, at: from, reached: reached}
	ask.Begin = func(sent kongrpc.FileSent) error {
		if sent.Tag == "" || sent.Size < 0 {
			return errNoVersion
		}
		if seen != nil && ask.Version == "" {
			seen.set(ask.Node, ask.Path, sent.Tag)
		}
		begun = true
		h := w.Header()
		h.Set("Accept-Ranges", "bytes")
		h.Set("ETag", sent.Tag)
		if ranged && from >= sent.Size {
			nothing = true
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", sent.Size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return nil
		}
		length := sent.Size - from
		if first > 0 {
			length = min(length, first)
		}
		h.Set("Content-Type", pathfmt.ContentType(ask.Path))
		h.Set("Content-Length", strconv.FormatInt(length, 10))
		status := http.StatusOK
		if ranged {
			status = http.StatusPartialContent
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, from+length-1, sent.Size))
		}
		w.WriteHeader(status)
		return nil
	}
	if seen != nil && ask.Known == "" {
		ask.Version = seen.get(ask.Node, ask.Path)
	}
	sent, err := read(ask, out)
	if !begun && ask.Version != "" && errors.Is(err, kongrpc.ErrFileChanged) {
		seen.set(ask.Node, ask.Path, "")
		ask.Version = ""
		sent, err = read(ask, out)
	}
	switch {
	case !begun && (errors.Is(err, errNoVersion) || errors.Is(err, kongrpc.ErrOnlyWhole)):
		return false, nil
	case err != nil && !nothing:
		if seen != nil {
			seen.set(ask.Node, ask.Path, "")
		}
		if !begun {
			refuse(w, err)
		}
		return true, err
	case sent.Unchanged:
		w.Header().Set("ETag", ask.Known)
		w.WriteHeader(http.StatusNotModified)
	}
	return true, nil
}

// refuse tells why nothing comes.
func refuse(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	if apiErr, ok := kongproto.AsAPIError(err); ok && apiErr.Status >= 400 {
		status = apiErr.Status
	}
	http.Error(w, err.Error(), status)
}

// askedRange reads a Range header that names one part by where it starts.
func askedRange(header string) (from, first int64, ranged, ok bool) {
	if header == "" {
		return 0, 0, false, true
	}
	spec, isBytes := strings.CutPrefix(header, "bytes=")
	start, end, isRange := strings.Cut(spec, "-")
	from, err := strconv.ParseInt(start, 10, 64)
	if !isBytes || !isRange || err != nil || from < 0 {
		return 0, 0, false, false
	}
	if end == "" {
		return from, 0, true, true
	}
	last, err := strconv.ParseInt(end, 10, 64)
	if err != nil || last < from {
		return 0, 0, false, false
	}
	return from, last - from + 1, true, true
}

// progressWriter tells how far a player has read.
type progressWriter struct {
	to      io.Writer
	at      int64
	reached func(at int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.to.Write(b)
	if p.at += int64(n); p.reached != nil && n > 0 {
		p.reached(p.at)
	}
	return n, err
}
