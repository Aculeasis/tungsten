//go:build !windows || !amd64

package tcpinfo

import "net"

// Sampler supports repeated sampling on Windows amd64.
type Sampler struct{}

func (*Sampler) Sample(net.Conn) (Info, error) { return Info{}, ErrUnsupported }
