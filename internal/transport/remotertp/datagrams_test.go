package remotertp

import (
	"bytes"
	"testing"
)

func TestFastMouseMoveDatagramRoundTrip(t *testing.T) {
	raw := EncodeFastMouseMoveDatagram(42, 7, 0.375, 0.8125, []string{"cmd", "shift"})
	if len(raw) != FastMouseMoveDatagramSize {
		t.Fatalf("unexpected datagram size %d", len(raw))
	}
	seq, ev, ok := DecodeFastMouseMoveDatagram(raw)
	if !ok || seq != 42 || ev.Kind != "mouse_move" || ev.DisplayID != 7 || ev.X != 0.375 || ev.Y != 0.8125 {
		t.Fatalf("unexpected decoded move: ok=%v seq=%d ev=%+v", ok, seq, ev)
	}
	if len(ev.Modifiers) != 2 || ev.Modifiers[0] != "cmd" || ev.Modifiers[1] != "shift" {
		t.Fatalf("unexpected modifiers: %v", ev.Modifiers)
	}
	bad := EncodeFastMouseMoveDatagram(43, 7, 1.5, 0.2, nil)
	if _, _, ok := DecodeFastMouseMoveDatagram(bad); ok {
		t.Fatal("a position outside the screen was accepted")
	}
}

func TestAudioDatagramRoundTrip(t *testing.T) {
	sound := []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02}
	raw := encodeRemoteHostAudioDatagram(123456789, 48000, 2, sound)
	pts, rate, channels, got, ok := decodeRemoteHostAudioDatagram(raw)
	if !ok || pts != 123456789 || rate != 48000 || channels != 2 || !bytes.Equal(got, sound) {
		t.Fatalf("ok=%v pts=%d rate=%d channels=%d got=%x", ok, pts, rate, channels, got)
	}
	if _, _, _, _, ok := decodeRemoteHostAudioDatagram(raw[:14]); ok {
		t.Fatal("a datagram without sound was accepted")
	}
}
