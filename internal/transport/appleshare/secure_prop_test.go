package appleshare

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/sha1"
	"encoding/binary"
	"testing"

	"pgregory.net/rapid"
)

// propSecurePair returns a sending and a receiving record layer that share a
// key and IV, and the buffer the sender writes records to.
func propSecurePair(t interface{ Fatal(...any) }, key, iv []byte) (send, recv *secureLayer, sink *bytes.Buffer) {
	send, err := newSecureLayer(key, iv)
	if err != nil {
		t.Fatal(err)
	}
	recv, err = newSecureLayer(key, iv)
	if err != nil {
		t.Fatal(err)
	}
	return send, recv, &bytes.Buffer{}
}

// propCheckRecordFraming walks the record stream and checks every record is a
// non-zero whole number of AES blocks that has room for its message.
func propCheckRecordFraming(stream []byte, msgs [][]byte) (string, bool) {
	for _, msg := range msgs {
		if len(stream) < 2 {
			return "record stream ends before the last message", false
		}
		size := int(binary.BigEndian.Uint16(stream))
		if size == 0 || size%aes.BlockSize != 0 || size < 2+len(msg)+sha1.Size || size >= 2+len(msg)+sha1.Size+aes.BlockSize {
			return "record length does not frame its message", false
		}
		if len(stream) < 2+size {
			return "record body is shorter than its length field", false
		}
		stream = stream[2+size:]
	}
	if len(stream) != 0 {
		return "bytes left after the last record", false
	}
	return "", true
}

// TestProp_SecureRecordRoundTrip: for any key, IV and sequence of messages up
// to the record limit, each message becomes exactly one well-framed record and
// the peer reads the same bytes back in order, whatever chunk sizes it reads.
func TestProp_SecureRecordRoundTrip(t *testing.T) {
	sizes := rapid.OneOf(rapid.IntRange(0, 300), rapid.SampledFrom([]int{4096, maxRecordMessage - 1, maxRecordMessage}))
	rapid.Check(t, func(t *rapid.T) {
		key := rapid.SliceOfN(rapid.Byte(), 16, 16).Draw(t, "key")
		iv := rapid.SliceOfN(rapid.Byte(), 16, 16).Draw(t, "iv")
		send, recv, sink := propSecurePair(t, key, iv)
		w := bufio.NewWriter(sink)
		var msgs [][]byte
		var all []byte
		for i := rapid.IntRange(1, 6).Draw(t, "messages"); i > 0; i-- {
			msg := bytes.Repeat([]byte{rapid.Byte().Draw(t, "fill")}, sizes.Draw(t, "size"))
			for j := 0; j < len(msg); j += 7 {
				msg[j] = byte(j)
			}
			if err := send.writeMessage(w, msg); err != nil {
				t.Fatalf("message of %d bytes: %v", len(msg), err)
			}
			msgs, all = append(msgs, msg), append(all, msg...)
		}
		if why, ok := propCheckRecordFraming(sink.Bytes(), msgs); !ok {
			t.Fatal(why)
		}
		r := bufio.NewReader(sink)
		var got []byte
		for len(got) < len(all) {
			chunk := make([]byte, min(len(all)-len(got), rapid.IntRange(1, 70000).Draw(t, "readSize")))
			if err := recv.readFull(r, chunk); err != nil {
				t.Fatalf("read after %d of %d bytes: %v", len(got), len(all), err)
			}
			got = append(got, chunk...)
		}
		if !bytes.Equal(got, all) {
			t.Fatal("peer read different bytes than were written")
		}
	})
}

// TestProof_SecureRecordRejectsMessagesPastTheLengthField proves the record
// limit at its edge: a message that fits is framed and read back, a longer one
// is refused before anything reaches the sink, and the refusal leaves the
// session usable (the next message still authenticates on the peer).
// Domain: message sizes maxRecordMessage-40 .. maxRecordMessage+40 (81 sizes)
// and the 16-bit wrap points 65535, 65536, 65537, 131072 = 85 sizes.
func TestProof_SecureRecordRejectsMessagesPastTheLengthField(t *testing.T) {
	sizes := []int{65535, 65536, 65537, 131072}
	for size := maxRecordMessage - 40; size <= maxRecordMessage+40; size++ {
		sizes = append(sizes, size)
	}
	if len(sizes) != 85 {
		t.Fatalf("covered %d sizes, want 85", len(sizes))
	}
	key, iv := bytes.Repeat([]byte{0x42}, 16), bytes.Repeat([]byte{0x17}, 16)
	for _, size := range sizes {
		send, recv, sink := propSecurePair(t, key, iv)
		w := bufio.NewWriter(sink)
		msg := bytes.Repeat([]byte{0xAB}, size)
		err := send.writeMessage(w, msg)
		want := [][]byte{msg, []byte("next")}
		if size > maxRecordMessage {
			if err == nil {
				t.Fatalf("size %d: accepted a message the 16-bit length cannot describe", size)
			}
			if sink.Len() != 0 || w.Buffered() != 0 {
				t.Fatalf("size %d: refused message still wrote %d bytes", size, sink.Len()+w.Buffered())
			}
			want = want[1:]
		} else if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if err := send.writeMessage(w, []byte("next")); err != nil {
			t.Fatalf("size %d: follow-up message: %v", size, err)
		}
		if why, ok := propCheckRecordFraming(sink.Bytes(), want); !ok {
			t.Fatalf("size %d: %s", size, why)
		}
		r := bufio.NewReader(sink)
		for _, m := range want {
			got := make([]byte, len(m))
			if err := recv.readFull(r, got); err != nil {
				t.Fatalf("size %d: peer read: %v", size, err)
			}
			if !bytes.Equal(got, m) {
				t.Fatalf("size %d: peer read different bytes", size)
			}
		}
	}
}
