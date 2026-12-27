// Package packet connects a Windows packet interceptor to user-mode transports.
// The transports own their external sockets. The capture layer owns all
// intercepted connections and cancels them when a profile is stopped.
package packet

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

// Flow describes an outgoing local socket. App is empty when ownership could
// not be determined. Network is "tcp" or "udp".
type Flow struct {
	App                 string
	PID                 uint32
	Network             string
	Source, Destination netip.AddrPort
}

// Route describes the action for a flow. A blank Profile means Windows handles
// the packet directly. Block takes precedence over all other fields.
// Destination can override the remote endpoint, for example for DNS.
type Route struct {
	Profile     string
	Block       bool
	Destination netip.AddrPort
	Dial        func(context.Context, string, string) (net.Conn, error)
	resolvers   []netip.AddrPort
}

// Decide must be safe to call concurrently and should not perform network I/O.
type Decide func(Flow) Route

var errInvalidRoute = errors.New("invalid packet route")

func validateRoute(r Route) error {
	if !r.Block && r.Profile != "" && r.Dial == nil {
		return errInvalidRoute
	}
	return nil
}
