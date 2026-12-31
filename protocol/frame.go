// Package protocol implements Hyperf JsonLengthPacker and multiplex/socket
// binary framing. It deliberately treats payloads as opaque bytes.
// New callers can use [github.com/hyperf/hf/rpc/wire] with the same Mux and errors.
package protocol

import (
	"encoding/binary"
	"errors"
	"io"
)

const MaxFrame = 2 << 20

var ErrFrame = errors.New("protocol: invalid frame")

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
func WritePacket(w io.Writer, id uint32, body []byte) error {
	if len(body) > MaxFrame-4 {
		return ErrFrame
	}
	return Write(w, append(binary.BigEndian.AppendUint32(nil, id), body...))
}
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
