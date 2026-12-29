// Package tcpinfo samples passive Windows TCP statistics from a live socket.
// It does not send probe packets.
package tcpinfo

import (
	"errors"
	"net"
	"time"
)

var ErrUnsupported = errors.New("TCP socket statistics unavailable")

// Info is a point-in-time snapshot of the operating system's TCP statistics.
// The timeout counter is cumulative over the lifetime of this socket.
type Info struct {
	State             uint32
	MSS               uint32
	ConnectionTime    time.Duration
	RTT               time.Duration
	BytesOut, BytesIn uint64
	TimeoutEpisodes   uint32
}

// TimeoutDelta compares samples from the same socket. Reject reset clocks
// and byte counters, but allow the 32-bit timeout counter to wrap.
func TimeoutDelta(before, after Info) (uint32, bool) {
	if after.ConnectionTime < before.ConnectionTime || after.BytesOut < before.BytesOut || after.BytesIn < before.BytesIn {
		return 0, false
	}
	return after.TimeoutEpisodes - before.TimeoutEpisodes, true
}

// Sample reads statistics from an actual TCP socket. Pass the underlying
// transport connection, before wrapping it in TLS or another proxy protocol.
// Closing the connection concurrently is safe. Unsupported wrappers and
// non-TCP sockets return an error.
func Sample(conn net.Conn) (Info, error) {
	var s Sampler
	return s.Sample(conn)
}
