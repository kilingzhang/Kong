//go:build (darwin || windows || linux) && !ios && !android

package remotehostsvc

import (
	"context"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/remotehost"
)

func TestPresenceTellsThePersonFromKong(t *testing.T) {
	start := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return start.Add(d) }

	t.Run("somebody typed an hour ago", func(t *testing.T) {
		p := presence{since: start}
		p.saw(at(-time.Hour))
		if got := p.unusedFor(at(0)); got != time.Hour {
			t.Fatalf("unused for %s, want an hour", got)
		}
	})
	t.Run("only Kong moved the pointer", func(t *testing.T) {
		p := presence{since: start}
		p.saw(at(-time.Hour))
		p.sent(at(time.Minute))
		p.saw(at(time.Minute - 20*time.Millisecond)) // its own event
		if got := p.unusedFor(at(time.Minute)); got != time.Hour+time.Minute {
			t.Fatalf("unused for %s after Kong's own input, want 1h1m", got)
		}
	})
	t.Run("the person comes back after Kong", func(t *testing.T) {
		p := presence{since: start}
		p.saw(at(-time.Hour))
		p.sent(at(time.Minute))
		p.saw(at(2 * time.Minute))
		if got := p.unusedFor(at(3 * time.Minute)); got != time.Minute {
			t.Fatalf("unused for %s after the person came back, want a minute", got)
		}
	})
	t.Run("nothing but Kong is known", func(t *testing.T) {
		p := presence{since: start}
		p.sent(at(time.Minute))
		p.saw(at(time.Minute))
		if got := p.unusedFor(at(4 * time.Minute)); got != 4*time.Minute {
			t.Fatalf("unused for %s, want the time since Kong began to look", got)
		}
	})
	t.Run("a pause before the next look", func(t *testing.T) {
		p := presence{since: start}
		p.sent(at(0))
		if p.begins(at(100 * time.Millisecond)) {
			t.Fatal("the next event of the same movement looks again")
		}
		if !p.begins(at(2 * time.Second)) {
			t.Fatal("input after a pause does not look")
		}
	})
}

// countingInput is a computer on which what Kong sends counts as input.
type countingInput struct {
	remotehost.Service
	last  time.Time
	field remotehost.TextField
}

func (c *countingInput) IdleSeconds(context.Context) (float64, error) {
	return time.Since(c.last).Seconds(), nil
}

func (c *countingInput) SendInput(context.Context, []remotehost.InputEvent) error {
	c.last = time.Now()
	return nil
}

func (c *countingInput) UnlockWithPassword(context.Context, string) error {
	c.last = time.Now()
	return nil
}

func (c *countingInput) TextField(context.Context, uint32) (remotehost.TextField, error) {
	return c.field, nil
}

func (c *countingInput) Close() error { return nil }

func TestRemoteInputIsNoPersonAtTheComputer(t *testing.T) {
	for name, send := range map[string]func(*backend) error{
		"a tap": func(b *backend) error {
			return b.SendInput(t.Context(), []kongproto.RemoteHostInputEvent{{Kind: "mouse_down"}})
		},
		"unlocking": func(b *backend) error { return b.UnlockWithPassword(t.Context(), "x") },
	} {
		t.Run(name, func(t *testing.T) {
			host := &countingInput{last: time.Now().Add(-time.Hour)}
			b := newBackend(host)
			t.Cleanup(func() { _ = b.Close() })
			if err := send(b); err != nil {
				t.Fatal(err)
			}
			unused, err := b.UnusedFor(t.Context())
			if err != nil || unused < 59*time.Minute {
				t.Fatalf("unused for %s, %v; the phone's own input counted as a person", unused, err)
			}
		})
	}
}

func TestTextFieldKeepsItsPlace(t *testing.T) {
	b := newBackend(&countingInput{field: remotehost.TextField{Editable: true, HasSpot: true, X: 0.25, Y: 0.75}})
	t.Cleanup(func() { _ = b.Close() })
	got, err := b.TextField(t.Context(), 1)
	if want := (kongproto.RemoteHostTextField{Editable: true, HasSpot: true, X: 0.25, Y: 0.75}); err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}
