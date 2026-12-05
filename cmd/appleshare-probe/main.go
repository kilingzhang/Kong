// Command appleshare-probe exercises Kong's Apple Screen Sharing client
// against a Mac with System Settings > General > Sharing > Screen Sharing
// enabled. It authenticates, optionally creates a virtual display sized for a
// phone, saves one framebuffer revision as PNG, and can inject a keysym or
// literal text before exiting.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"kong/internal/transport/appleshare"
)

type result struct {
	Server      string `json:"server"`
	Name        string `json:"name"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	FrameWidth  int    `json:"frame_width"`
	FrameHeight int    `json:"frame_height"`
	PNG         string `json:"png,omitempty"`
	SentKeysym  uint32 `json:"sent_keysym,omitempty"`
	SentText    string `json:"sent_text,omitempty"`
	Error       string `json:"error,omitempty"`
}

func main() {
	os.Exit(run())
}

func run() int {
	addr := flag.String("addr", "127.0.0.1:5900", "Screen Sharing address, host:port")
	user := flag.String("user", "", "macOS account name (required)")
	password := flag.String("password", "", "macOS account password (prefer APPLESHARE_PASSWORD)")
	width := flag.Int("width", 0, "virtual display width in points (0 mirrors the Mac display)")
	height := flag.Int("height", 0, "virtual display height in points (0 mirrors the Mac display)")
	scale := flag.Int("scale", 2, "virtual display backing scale (1 or 2)")
	out := flag.String("out", "appleshare-frame.png", "PNG output path")
	timeout := flag.Duration("timeout", 15*time.Second, "overall deadline")
	keysym := flag.String("keysym", "", "X11 keysym to tap after the first frame (decimal or 0x hex)")
	text := flag.String("text", "", "literal text to type after the first frame")
	verbose := flag.Bool("v", false, "log protocol diagnostics")
	flag.Parse()

	res := result{Server: *addr}
	fail := func(err error) int {
		res.Error = err.Error()
		writeResult(res)
		return 1
	}
	if strings.TrimSpace(*user) == "" {
		return fail(errors.New("missing -user"))
	}
	pass := *password
	if pass == "" {
		pass = os.Getenv("APPLESHARE_PASSWORD")
	}
	if pass == "" {
		return fail(errors.New("missing password: set APPLESHARE_PASSWORD or pass -password"))
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, *timeout)
	defer cancelTimeout()

	logf := func(string) {}
	if *verbose {
		logf = func(msg string) { fmt.Fprintln(os.Stderr, "appleshare:", msg) }
	}
	opts := appleshare.Options{
		Addr:       *addr,
		Username:   *user,
		Password:   pass,
		ViewWidth:  *width,
		ViewHeight: *height,
		Scale:      *scale,
		Logger:     logf,
	}
	fmt.Fprintf(os.Stderr, "connecting to %s as %s\n", opts.Addr, opts.Username)
	sess, err := appleshare.Dial(ctx, opts)
	if err != nil {
		return fail(fmt.Errorf("dial: %w", err))
	}
	defer sess.Close()
	res.Name = sess.Name()
	res.Width, res.Height = sess.Size()

	first := make(chan struct{}, 1)
	sess.OnFrame(func() {
		select {
		case first <- struct{}{}:
		default:
		}
	})
	runErr := make(chan error, 1)
	go func() { runErr <- sess.Run(ctx) }()

	select {
	case <-first:
	case err := <-runErr:
		if err == nil {
			err = errors.New("session ended before the first frame")
		}
		return fail(err)
	case <-ctx.Done():
		return fail(canceled(ctx))
	}

	var saved bool
	sess.WithFrame(func(img *image.RGBA) {
		if saved {
			return
		}
		saved = true
		res.FrameWidth, res.FrameHeight = img.Bounds().Dx(), img.Bounds().Dy()
		if err := writePNG(*out, img); err != nil {
			res.Error = err.Error()
			return
		}
		res.PNG = *out
	})
	if res.Error != "" {
		writeResult(res)
		return 1
	}

	if *keysym != "" {
		code, err := parseKeysym(*keysym)
		if err != nil {
			return fail(err)
		}
		if err := sess.SendKey(code, true); err != nil {
			return fail(fmt.Errorf("key down: %w", err))
		}
		if err := sess.SendKey(code, false); err != nil {
			return fail(fmt.Errorf("key up: %w", err))
		}
		res.SentKeysym = code
	}
	if *text != "" {
		if err := sess.SendText(*text); err != nil {
			return fail(fmt.Errorf("send text: %w", err))
		}
		res.SentText = *text
	}
	writeResult(res)
	return 0
}

func writePNG(path string, img *image.RGBA) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create PNG: %w", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return fmt.Errorf("encode PNG: %w", err)
	}
	return nil
}

func parseKeysym(s string) (uint32, error) {
	s = strings.TrimSpace(s)
	v, err := strconv.ParseUint(s, 0, 32)
	if err != nil {
		return 0, fmt.Errorf("parse keysym %q: %w", s, err)
	}
	return uint32(v), nil
}

func canceled(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("timed out waiting for the first frame")
	}
	return errors.New("interrupted")
}

func writeResult(res result) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
