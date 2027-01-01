package testpreview

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestFrameTransportAndReceipts(t *testing.T) {
	for _, response := range []string{"frame", "wrong-sequence", "closed", "paused-resumed"} {
		t.Run(response, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			_ = server.SetDeadline(time.Now().Add(3 * time.Second))
			// A subimage has padding between rows. Padding must not reach Swift.
			parent := image.NewRGBA(image.Rect(0, 0, 5, 4))
			for i := range parent.Pix {
				parent.Pix[i] = byte(i)
			}
			img := parent.SubImage(image.Rect(1, 1, 3, 3)).(*image.RGBA)
			done := make(chan error, 1)
			go func() {
				var size [4]byte
				if _, err := io.ReadFull(server, size[:]); err != nil {
					done <- err
					return
				}
				header := make([]byte, binary.LittleEndian.Uint32(size[:]))
				if _, err := io.ReadFull(server, header); err != nil {
					done <- err
					return
				}
				var f frame
				if err := json.Unmarshal(header, &f); err != nil {
					done <- err
					return
				}
				pixels := make([]byte, f.Width*f.Height*4)
				if _, err := io.ReadFull(server, pixels); err != nil {
					done <- err
					return
				}
				want := append(append([]byte{}, img.Pix[:8]...), img.Pix[img.Stride:img.Stride+8]...)
				if !bytes.Equal(want, pixels) {
					done <- io.ErrUnexpectedEOF
					return
				}
				writeReceipt := func(r receipt) error {
					b, err := json.Marshal(r)
					if err != nil {
						return err
					}
					_, err = server.Write(b)
					return err
				}
				if response == "paused-resumed" {
					_ = writeReceipt(receipt{Event: "paused", Active: true})
					_ = writeReceipt(receipt{Event: "resumed", Active: true})
				}
				r := receipt{Event: "frame", Sequence: f.Sequence, Active: true}
				if response == "wrong-sequence" {
					r.Sequence++
				}
				if response == "closed" {
					r = receipt{Event: "error", Error: "window closed"}
				}
				done <- writeReceipt(r)
			}()
			s := session{conn: client, decoder: json.NewDecoder(client), frames: 1}
			err := s.send(img, frame{Sequence: 42, Name: t.Name()})
			if e := <-done; e != nil {
				t.Fatal(e)
			}
			wantError := response == "wrong-sequence" || response == "closed"
			if (err != nil) != wantError {
				t.Fatalf("response %s: %v", response, err)
			}
			if response == "closed" && !strings.Contains(err.Error(), "window closed") {
				t.Fatal(err)
			}
		})
	}
}

func TestPreviewPreservesAnimationClockAndClickValidation(t *testing.T) {
	type state struct {
		target ui.Signal[float32]
		value  *ui.Animated
		clicks int
	}
	view := func(s *state) func() {
		return func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				s.value = ui.AnimateTo(s.target.Get, ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut})
				ui.Box().Style(style.Height(4), style.Dynamic(func() style.Attr { return style.Width(100 * s.value.Get()) }))
				ui.Button("Increment").OnClick(func() { s.clicks++ })
			})
		}
	}
	a, b := &state{}, &state{}
	plain := ui.NewTester(view(a), 320, 200)
	frames := 0
	preview := &Tester{Tester: ui.NewTester(view(b), 320, 200), t: t, live: true,
		sink: func(*image.RGBA, frame, time.Duration) error { frames++; return nil }}
	for _, duration := range []time.Duration{45 * time.Millisecond, 60 * time.Millisecond, time.Second} {
		a.target.Set(1 - a.target.Peek())
		b.target.Set(1 - b.target.Peek())
		plain.Frame()
		preview.Frame()
		plain.Advance(duration)
		preview.Advance(duration)
		if !preview.Now().Equal(plain.Now()) || a.value.Peek() != b.value.Peek() {
			t.Fatalf("sampling changed virtual time or animation: %v vs %v", a.value.Peek(), b.value.Peek())
		}
	}
	if frames < 60 {
		t.Fatalf("missing animation samples: %d", frames)
	}
	if err := plain.Click("Increment"); err != nil {
		t.Fatal(err)
	}
	if err := preview.Click("Increment"); err != nil {
		t.Fatal(err)
	}
	if a.clicks != b.clicks || b.clicks != 1 {
		t.Fatal("preview changed click behavior")
	}
	if err := preview.Click("Missing"); err == nil {
		t.Fatal("preview bypassed MyGo target validation")
	}
}
