// Package wire reads and writes Hyperf length-prefixed frames and multiplex
// packets. It shares the framing implementation and types with protocol.
package wire

import (
	"io"
	"net"

	"github.com/hyperf/hf/protocol"
)

// MaxFrame limits the frame payload, including a packet's four-byte channel ID.
const MaxFrame = protocol.MaxFrame

// ErrFrame signals an invalid frame or invalid mux parameters.
var ErrFrame = protocol.ErrFrame

// ErrBusy signals a full mux or a second concurrent ping.
var ErrBusy = protocol.ErrBusy

// Mux correlates calls and replies on one connection without replaying writes.
type Mux = protocol.Mux

// NewMux takes ownership of conn on success and allows up to limit pending
// calls, including pings. The caller must close the mux when done.
func NewMux(conn net.Conn, limit int) (*Mux, error) {
	return protocol.NewMux(conn, limit)
}

// Read returns one length-prefixed frame without its length prefix.
func Read(r io.Reader) ([]byte, error) { return protocol.Read(r) }

// Write prefixes a nonempty payload with its four-byte big-endian length.
func Write(w io.Writer, b []byte) error { return protocol.Write(w, b) }

// ReadPacket separates the channel ID from the body of a multiplex frame.
func ReadPacket(r io.Reader) (uint32, []byte, error) { return protocol.ReadPacket(r) }

// WritePacket writes a multiplex frame with a body of at most MaxFrame-4 bytes.
func WritePacket(w io.Writer, id uint32, body []byte) error {
	return protocol.WritePacket(w, id, body)
}
