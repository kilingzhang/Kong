// Package savefile makes copies of files on the device in hand: the content
// comes from this device, from another computer or from memory, and a copy
// takes its place only once it is whole.
package savefile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"kong/internal/kongrpc"
)

// Source writes the content of a file to dst, and tells begin its size, -1
// when it is not known, before it does. An error of begin ends it.
type Source func(ctx context.Context, begin func(size int64) error, dst io.Writer) error

// FromBytes is a file that is in memory once read has run.
func FromBytes(read func() ([]byte, error)) Source {
	return func(_ context.Context, begin func(int64) error, dst io.Writer) error {
		data, err := read()
		if err != nil {
			return err
		}
		if err := begin(int64(len(data))); err != nil {
			return err
		}
		_, err = dst.Write(data)
		return err
	}
}

// FromDisk is a file on this device.
func FromDisk(path string) Source {
	return func(_ context.Context, begin func(int64) error, dst io.Writer) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if info.IsDir() {
			return fmt.Errorf("%s is a folder", filepath.Base(path))
		}
		if err := begin(info.Size()); err != nil {
			return err
		}
		_, err = io.Copy(dst, f)
		return err
	}
}

// Reader reads a file of another computer.
type Reader func(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error)

// FromComputer is the file at path on the computer that read asks.
func FromComputer(read Reader, path string) Source {
	return func(ctx context.Context, begin func(int64) error, dst io.Writer) error {
		size := int64(-1)
		sent, err := read(ctx, kongrpc.FileAsk{Path: path, Begin: func(sent kongrpc.FileSent) error {
			size = sent.Size
			return begin(sent.Size)
		}}, dst)
		if err == nil && size >= 0 && sent.Written != size {
			return io.ErrUnexpectedEOF
		}
		return err
	}
}

// Copy is a file to make.
type Copy struct {
	Source Source
	// Dir is the folder it goes into, and Name what it is called there. A
	// file that has the name already keeps it, and the copy gets a number.
	Dir, Name string
	// Arrived, when set, is told how much there is of size, -1 when that is
	// not known.
	Arrived func(done, size int64)
}

// Make makes the copy and returns its path. Nothing is left of one that fails.
func (c Copy) Make(ctx context.Context) (path string, err error) {
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return "", err
	}
	part, err := os.CreateTemp(c.Dir, ".kong-download-*")
	if err != nil {
		return "", err
	}
	defer func() {
		_ = part.Close()
		if err != nil {
			_ = os.Remove(part.Name())
		}
	}()
	// A file that changes while it is on its way is read once more.
	for range 2 {
		if _, err = part.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		if err = part.Truncate(0); err != nil {
			return "", err
		}
		w := &counted{ctx: ctx, dst: part, size: -1, arrived: c.Arrived}
		err = c.Source(ctx, w.begin, w)
		if !errors.Is(err, kongrpc.ErrFileChanged) {
			break
		}
	}
	if err != nil {
		return "", err
	}
	if err = part.Chmod(0o644); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return "", err
	}
	if err = part.Close(); err != nil {
		return "", err
	}
	path, err = claim(c.Dir, Name(c.Name))
	if err != nil {
		return "", err
	}
	if err = os.Rename(part.Name(), path); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// counted writes to dst until ctx ends, and tells how much it wrote.
type counted struct {
	ctx        context.Context
	dst        io.Writer
	done, size int64
	arrived    func(done, size int64)
}

func (w *counted) begin(size int64) error {
	w.size = size
	w.tell()
	return w.ctx.Err()
}

func (w *counted) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.dst.Write(p)
	w.done += int64(n)
	w.tell()
	return n, err
}

func (w *counted) tell() {
	if w.arrived != nil {
		w.arrived(w.done, w.size)
	}
}

// claim makes an empty file in dir under name, or under name with the first
// number that is free, and returns its path.
func claim(dir, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem, ext = name, ""
	}
	for i := 1; ; i++ {
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return path, f.Close()
		}
		if !errors.Is(err, os.ErrExist) || i > 9999 {
			return "", err
		}
		name = stem + " " + strconv.Itoa(i+1) + ext
	}
}

// Name is name as every system takes it for a file: without folders, signs
// that one of them refuses, or a dot or space at its end.
func Name(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	switch stem {
	case "":
		if name == "" {
			return "file"
		}
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return "_" + name
	}
	return name
}

// handedOver is how long a copy stays that went to the system's share sheet or
// file picker, which do not say when they have read it.
const handedOver = 24 * time.Hour

// Passing returns a new folder under root for a copy that goes on to another
// app, and deletes those of the days before.
func Passing(root string, now time.Time) (string, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > handedOver {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
	return os.MkdirTemp(root, "")
}
