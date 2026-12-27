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
// Retransmission counters are cumulative over the lifetime of this socket.
type Info struct {
	State                               uint32
	MSS                                 uint32
	ConnectionTime                      time.Duration
	RTT                                 time.Duration
	BytesOut, BytesIn                   uint64
	BytesRetransmitted, TimeoutEpisodes uint32
	ProbeEpisodes                       uint32
	SynRetransmits                      uint8
}

// Counters describes changes between two samples of the same socket.
// RTT remains a point-in-time estimate and is available in the later sample.
type Counters struct {
	BytesOut, BytesIn                   uint64
	BytesRetransmitted, TimeoutEpisodes uint32
	ProbeEpisodes                       uint32
	SynRetransmits                      uint8
}

// Delta must only be used with samples of the same socket. It rejects a
// backwards connection clock or 64-bit byte counters. Windows' smaller
// counters are subtracted modulo their native widths.
func Delta(before, after Info) (Counters, bool) {
	if after.ConnectionTime < before.ConnectionTime || after.BytesOut < before.BytesOut || after.BytesIn < before.BytesIn {
		return Counters{}, false
	}
	return Counters{
		BytesOut: after.BytesOut - before.BytesOut, BytesIn: after.BytesIn - before.BytesIn,
		BytesRetransmitted: after.BytesRetransmitted - before.BytesRetransmitted,
		TimeoutEpisodes:    after.TimeoutEpisodes - before.TimeoutEpisodes,
		ProbeEpisodes:      after.ProbeEpisodes - before.ProbeEpisodes,
		SynRetransmits:     after.SynRetransmits - before.SynRetransmits,
	}, true
}

// Sample reads statistics from an actual TCP socket. Pass the underlying
// transport connection, before wrapping it in TLS or another proxy protocol.
// Closing the connection concurrently is safe. Unsupported wrappers and
// non-TCP sockets return an error.
func Sample(conn net.Conn) (Info, error) { return sample(conn) }
