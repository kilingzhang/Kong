//go:build !ios && !android

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"kong/internal/agentsvc/flow/script"
)

// What a script reads and is answered in one piece, and how many names a
// folder may list.
const (
	maxScriptText = 200 << 10
	maxListed     = 2000
)

// root opens the run's folder for a script. Nothing a script names leads out
// of it, by "..", by an absolute path, or through a link.
func (h *scriptHost) root(ctx context.Context) (*os.Root, error) {
	if !h.grants.Files {
		return nil, errors.New("This node may not use the files of the run's folder: grant files to it.")
	}
	st, err := h.m.flows.State(h.id)
	if err != nil {
		return nil, err
	}
	folder := st.Start().Folder
	if folder == "" {
		return nil, errors.New("The run has no folder.")
	}
	if err := h.m.there(ctx, st); err != nil {
		return nil, fmt.Errorf("The run's folder is gone and Kong could not bring it back: %v", err)
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, errors.New("The run's folder cannot be opened.")
	}
	return root, nil
}

// inFolder cleans the name of a file as a script gives it: with slashes,
// from the run's folder.
func inFolder(name string) (string, error) {
	name = filepath.FromSlash(strings.TrimSpace(name))
	if name == "" {
		name = "."
	}
	if filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return "", errors.New("A script names files inside the run's folder, as in src/app.go.")
	}
	name = filepath.Clean(name)
	if first, _, _ := strings.Cut(filepath.ToSlash(name), "/"); first == ".." {
		return "", errors.New("A script names files inside the run's folder, as in src/app.go.")
	} else if first == ".git" {
		return "", errors.New("What Git keeps of the folder is not for scripts.")
	}
	return name, nil
}

// fileErr words what went wrong with a file for the script, without the
// folder's place on this computer.
func fileErr(name string, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s is not there.", name)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%s may not be used.", name)
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s: %v", name, pe.Err)
	}
	return fmt.Errorf("%s: %v", name, err)
}

// files reads, writes, lists, and looks for files of the run's folder.
func (h *scriptHost) files(ctx context.Context, call string, args []json.RawMessage) (any, error) {
	var given, text string
	if arg(args, 0, &given) != nil || arg(args, 1, &text) != nil {
		return nil, fmt.Errorf("kong.%s takes the name of a file.", call)
	}
	root, err := h.root(ctx)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name, err := inFolder(given)
	if err != nil {
		return nil, err
	}
	shown := filepath.ToSlash(name)
	switch call {
	case script.CallFilesExists:
		if _, err := root.Stat(name); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			return nil, fileErr(shown, err)
		}
		return true, nil
	case script.CallFilesRead:
		f, err := root.Open(name)
		if err != nil {
			return nil, fileErr(shown, err)
		}
		defer f.Close()
		if info, err := f.Stat(); err == nil && info.IsDir() {
			return nil, fmt.Errorf("%s is a folder: list it with kong.files.list.", shown)
		}
		data, err := io.ReadAll(io.LimitReader(f, maxScriptText+1))
		switch {
		case err != nil:
			return nil, fileErr(shown, err)
		case len(data) > maxScriptText:
			return nil, fmt.Errorf("%s is larger than %d KB: read what you need of it with a command.", shown, maxScriptText>>10)
		case !utf8.Valid(data):
			return nil, fmt.Errorf("%s is no text.", shown)
		}
		return string(data), nil
	case script.CallFilesWrite:
		if len(args) < 2 {
			return nil, errors.New("kong.files.write takes the name of a file and its text.")
		}
		if dir := filepath.Dir(name); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return nil, fileErr(shown, err)
			}
		}
		if err := root.WriteFile(name, []byte(text), 0o644); err != nil {
			return nil, fileErr(shown, err)
		}
		return nil, nil
	case script.CallFilesList:
		f, err := root.Open(name)
		if err != nil {
			return nil, fileErr(shown, err)
		}
		defer f.Close()
		entries, err := f.ReadDir(maxListed + 1)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fileErr(shown, err)
		}
		if len(entries) > maxListed {
			return nil, fmt.Errorf("%s has more than %d entries: list it with a command.", shown, maxListed)
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			switch {
			case e.Name() == ".git" && name == ".":
			case e.IsDir():
				names = append(names, e.Name()+"/")
			default:
				names = append(names, e.Name())
			}
		}
		slices.Sort(names)
		return names, nil
	}
	return nil, fmt.Errorf("kong has no %s.", call)
}

// grantedAddress reports whether a node may reach a host: it was granted by
// name, with its port, by "*.example.com" for everything under a name, or by
// "*".
func grantedAddress(grants []string, u *url.URL) bool {
	host, full := strings.ToLower(u.Hostname()), strings.ToLower(u.Host)
	for _, g := range grants {
		g = strings.ToLower(strings.TrimSpace(g))
		switch {
		case g == "":
		case g == "*", g == host, g == full:
			return true
		case strings.HasPrefix(g, "*.") && strings.HasSuffix(host, g[1:]):
			return true
		}
	}
	return false
}

// request is what kong.fetch was given.
type request struct {
	u       *url.URL
	method  string
	headers map[string]string
	body    string
}

// changes reports whether the request may change something where it goes,
// so that it must not be sent twice.
func (r request) changes() bool {
	return r.method != http.MethodGet && r.method != http.MethodHead
}

// requestOf reads what kong.fetch was given, when its node may reach the
// address.
func (h *scriptHost) requestOf(args []json.RawMessage) (request, error) {
	var address string
	var opts struct {
		Method  string            `json:"method"`
		Headers map[string]string `json:"headers"`
		Body    string            `json:"body"`
	}
	if arg(args, 0, &address) != nil || arg(args, 1, &opts) != nil {
		return request{}, errors.New("kong.fetch takes an address, and { method, headers, body } after it.")
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return request{}, errors.New("kong.fetch takes an address that begins with http:// or https://.")
	}
	if !grantedAddress(h.grants.Addresses, u) {
		return request{}, fmt.Errorf("This node may not reach %s: grant the address to it.", u.Host)
	}
	method := strings.ToUpper(strings.TrimSpace(opts.Method))
	if method == "" {
		method = http.MethodGet
	}
	return request{u: u, method: method, headers: opts.Headers, body: opts.Body}, nil
}

// fetch calls an address the node was granted. It follows a redirect only to
// an address that was granted too.
func (h *scriptHost) fetch(ctx context.Context, args []json.RawMessage, again bool) (any, error) {
	ask, err := h.requestOf(args)
	if err != nil {
		return nil, err
	}
	u := ask.u
	if again && ask.changes() {
		return nil, errors.New("Kong restarted while this was sent, and it must not be sent twice by itself.")
	}
	if h.m.web == nil {
		return nil, errors.New("This Kong reaches no addresses.")
	}
	req, err := http.NewRequestWithContext(ctx, ask.method, u.String(), strings.NewReader(ask.body))
	if err != nil {
		return nil, errors.New("The request cannot be made: " + err.Error())
	}
	for name, value := range ask.headers {
		req.Header.Set(name, value)
	}
	client := &http.Client{Transport: h.m.web, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		switch {
		case len(via) >= 10:
			return errors.New("it was sent on more than ten times")
		case !grantedAddress(h.grants.Addresses, next.URL):
			return fmt.Errorf("it was sent on to %s, which this node may not reach", next.URL.Host)
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("%s could not be reached: %v.", u.Host, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxScriptText+1))
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return nil, fmt.Errorf("The answer of %s broke off: %v.", u.Host, err)
	case len(body) > maxScriptText:
		return nil, fmt.Errorf("The answer of %s is larger than %d KB.", u.Host, maxScriptText>>10)
	}
	headers := map[string]string{}
	for name := range resp.Header {
		headers[strings.ToLower(name)] = resp.Header.Get(name)
	}
	return map[string]any{
		"status": resp.StatusCode, "ok": resp.StatusCode >= 200 && resp.StatusCode < 300, "headers": headers,
		"text": strings.ToValidUTF8(string(body), "\uFFFD"),
	}, nil
}
