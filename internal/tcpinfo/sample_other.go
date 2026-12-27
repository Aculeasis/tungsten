//go:build !windows || !amd64

package tcpinfo

import "net"

func sample(net.Conn) (Info, error) { return Info{}, ErrUnsupported }
