package relay

import (
	"bytes"
	"testing"
)

// The frame reader takes bytes from anyone who can reach the relay. It
// never panics, never takes a frame over the limits or masked the wrong
// way, reads no further than the frame it returns, and reads back what
// writeFrame writes.
func FuzzReadFrame(f *testing.F) {
	for _, payload := range [][]byte{nil, []byte("hi"), bytes.Repeat([]byte("a"), 126), bytes.Repeat([]byte("b"), 1<<16)} {
		for _, mask := range []bool{true, false} {
			var buf bytes.Buffer
			if err := writeFrame(&buf, opBinary, payload, mask); err != nil {
				f.Fatal(err)
			}
			f.Add(buf.Bytes(), mask)
		}
	}
	f.Add([]byte{0x82, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, true) // a 2^64-1 byte frame
	f.Add([]byte{0x88, 126, 0, 126}, false)                                         // an oversized close frame
	f.Add([]byte{0x02, 0x80, 0, 0, 0, 0}, true)                                     // a fragment
	f.Add([]byte{0xc2, 0x80, 0, 0, 0, 0}, true)                                     // a reserved bit
	f.Add([]byte{0x82}, true)
	f.Fuzz(func(t *testing.T, data []byte, mustMask bool) {
		r := bytes.NewReader(data)
		got, err := readFrame(r, mustMask)
		if err != nil {
			return
		}
		if len(got.payload) > MaxMessageBytes || got.opcode&0x8 != 0 && len(got.payload) > maxControlBytes {
			t.Fatalf("took a frame of opcode %#x with %d bytes", got.opcode, len(got.payload))
		}
		if masked := data[1]&0x80 != 0; masked != mustMask {
			t.Fatalf("took a frame with masked = %v; want %v", masked, mustMask)
		}
		head := 2
		switch data[1] & 0x7f {
		case 126:
			head += 2
		case 127:
			head += 8
		}
		if mustMask {
			head += 4
		}
		if read := len(data) - r.Len(); read != head+len(got.payload) {
			t.Fatalf("read %d bytes for a frame of %d", read, head+len(got.payload))
		}
		var again bytes.Buffer
		if err := writeFrame(&again, got.opcode, got.payload, mustMask); err != nil {
			t.Fatal(err)
		}
		back, err := readFrame(&again, mustMask)
		if err != nil || back.opcode != got.opcode || !bytes.Equal(back.payload, got.payload) || again.Len() != 0 {
			t.Fatalf("wrote opcode %#x with %d bytes, read back %#x with %d (%v)", got.opcode, len(got.payload), back.opcode, len(back.payload), err)
		}
	})
}
