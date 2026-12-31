// Package wire implements Hyperf JsonLengthPacker and multiplex/socket
// binary framing. It deliberately treats payloads as opaque bytes.
package wire

import (
	"encoding/binary"
	"errors"
	"io"
)

// MaxFrame limits the frame payload, including a packet's four-byte channel ID.
const MaxFrame = 2 << 20

// ErrFrame signals an invalid frame or invalid mux parameters.
var ErrFrame = errors.New("wire: invalid frame")

// Read returns one length-prefixed frame without its length prefix.
func Read(r io.Reader) ([]byte, error) {
	var h [4]byte
	if _, e := io.ReadFull(r, h[:]); e != nil {
		return nil, e
	}
	n := binary.BigEndian.Uint32(h[:])
	if n == 0 || n > MaxFrame {
		return nil, ErrFrame
	}
	b := make([]byte, n)
	if _, e := io.ReadFull(r, b); e != nil {
		return nil, e
	}
	return b, nil
}

// Write prefixes a nonempty payload with its four-byte big-endian length.
func Write(w io.Writer, b []byte) error {
	if len(b) == 0 || len(b) > MaxFrame {
		return ErrFrame
	}
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(b)))
	for _, p := range [][]byte{h[:], b} {
		for len(p) > 0 {
			n, e := w.Write(p)
			if e != nil {
				return e
			}
			if n <= 0 || n > len(p) {
				return io.ErrShortWrite
			}
			p = p[n:]
		}
	}
	return nil
}

// WritePacket writes a multiplex frame with a body of at most MaxFrame-4 bytes.
func WritePacket(w io.Writer, id uint32, body []byte) error {
	if len(body) > MaxFrame-4 {
		return ErrFrame
	}
	return Write(w, append(binary.BigEndian.AppendUint32(nil, id), body...))
}

// ReadPacket separates the channel ID from the body of a multiplex frame.
func ReadPacket(r io.Reader) (uint32, []byte, error) {
	b, e := Read(r)
	if e != nil {
		return 0, nil, e
	}
	if len(b) < 4 {
		return 0, nil, ErrFrame
	}
	return binary.BigEndian.Uint32(b), b[4:], nil
}
