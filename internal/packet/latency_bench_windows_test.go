//go:build windows && amd64

package packet

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"

	"tungsten/internal/engine"
	"tungsten/internal/model"
)

// Windows Go's monotonic clock can have millisecond resolution. QPC gives
// enough resolution for individual loopback RTTs.
var (
	qpcProc = windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryPerformanceCounter")
	qpfProc = windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryPerformanceFrequency")
)

func counterValue(value *int64) int64 {
	ok, _, err := qpcProc.Call(uintptr(unsafe.Pointer(value)))
	if ok == 0 {
		panic(err)
	}
	return *value
}

func counterFrequency(b *testing.B) float64 {
	b.Helper()
	var value int64
	ok, _, err := qpfProc.Call(uintptr(unsafe.Pointer(&value)))
	if ok == 0 || value <= 0 {
		b.Fatal(err)
	}
	return float64(value)
}

// benchmarkSocks is a loopback-only echo proxy. No target is resolved or
// contacted. The UDP side returns the unmodified SOCKS datagram.
func benchmarkSocks(b *testing.B) string {
	b.Helper()
	control, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	datagrams, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		control.Close()
		b.Fatal(err)
	}
	b.Cleanup(func() { control.Close(); datagrams.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, e := datagrams.ReadFrom(buf)
			if e != nil {
				return
			}
			_, _ = datagrams.WriteTo(buf[:n], addr)
		}
	}()
	go func() {
		for {
			c, e := control.Accept()
			if e != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				read := func(n int) []byte {
					p := make([]byte, n)
					_, e := io.ReadFull(c, p)
					if e != nil {
						return nil
					}
					return p
				}
				hello := read(2)
				if hello == nil || read(int(hello[1])) == nil {
					return
				}
				if _, e := c.Write([]byte{5, 0}); e != nil {
					return
				}
				req := read(4)
				if req == nil {
					return
				}
				n := 6
				if req[3] == 4 {
					n = 18
				}
				if read(n) == nil {
					return
				}
				reply := []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}
				if req[1] == 3 {
					binary.BigEndian.PutUint16(reply[8:], uint16(datagrams.LocalAddr().(*net.UDPAddr).Port))
				}
				if _, e := c.Write(reply); e != nil {
					return
				}
				if req[1] == 1 {
					_, _ = io.Copy(c, c)
				} else {
					_, _ = io.Copy(io.Discard, c)
				}
			}(c)
		}
	}()
	return fmt.Sprintf(`{"outbounds":[{"protocol":"socks","settings":{"address":"127.0.0.1","port":%d}}]}`, control.Addr().(*net.TCPAddr).Port)
}

func benchmarkDirect(b *testing.B, network string) net.Conn {
	b.Helper()
	if network == "tcp" {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { l.Close() })
		go func() {
			for {
				c, e := l.Accept()
				if e != nil {
					return
				}
				go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
			}
		}()
		c, err := net.Dial("tcp4", l.Addr().String())
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { c.Close() })
		return c
	}
	l, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { l.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, a, e := l.ReadFrom(buf)
			if e != nil {
				return
			}
			_, _ = l.WriteTo(buf[:n], a)
		}
	}()
	c, err := net.Dial("udp4", l.LocalAddr().String())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { c.Close() })
	return c
}

func benchmarkVirtual(b *testing.B, ctx context.Context, network string, profiles int) []net.Conn {
	b.Helper()
	sessions := make([]*engine.Session, profiles)
	for i := range sessions {
		cfg := benchmarkSocks(b)
		s, e := engine.Open(ctx, model.Profile{Kind: "socks5", Native: cfg})
		if e != nil {
			b.Fatal(e)
		}
		sessions[i] = s
		b.Cleanup(s.Close)
	}
	local, remote := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("198.51.100.20")
	client, link := newIPv4TestClient(b, local)
	b.Cleanup(func() { client.Close(); link.Close(); client.Wait() })
	u, e := newUserStack(ctx, func(k flowKey) (context.Context, Route, bool) {
		i := int(k.destination.Port()) - 4000
		if i < 0 || i >= len(sessions) {
			return nil, Route{}, false
		}
		return ctx, Route{Profile: "bench", Dial: sessions[i].Dial}, true
	}, func(p []byte) { injectTestPacket(link, p) })
	if e != nil {
		b.Fatal(e)
	}
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		for {
			p := link.ReadContext(ctx)
			if p == nil {
				return
			}
			v := p.ToView()
			u.inject(v.AsSlice(), 4)
			v.Release()
			p.DecRef()
		}
	}()
	// Stop the pump before destroying the user stack or client.
	b.Cleanup(func() { <-pumpDone; u.close() })
	conns := make([]net.Conn, profiles)
	for i := range conns {
		dst := tcpip.FullAddress{NIC: 1, Addr: testAddress(remote), Port: uint16(4000 + i)}
		if network == "tcp" {
			conns[i], e = gonet.DialContextTCP(ctx, client, dst, ipv4.ProtocolNumber)
		} else {
			conns[i], e = gonet.DialUDP(client, nil, &dst, ipv4.ProtocolNumber)
		}
		if e != nil {
			b.Fatal(e)
		}
		c := conns[i]
		b.Cleanup(func() { c.Close() })
	}
	return conns
}

func benchmarkExchange(c net.Conn, network string, request, response []byte) error {
	if _, err := c.Write(request); err != nil {
		return err
	}
	var n int
	var err error
	if network == "udp" {
		n, err = c.Read(response)
	} else {
		n, err = io.ReadFull(c, response)
	}
	if err != nil {
		return err
	}
	if n != len(request) || !slices.Equal(request, response[:n]) {
		return fmt.Errorf("incorrect echo")
	}
	return nil
}

// Run explicitly with -run '^$' -bench BenchmarkPathLatency -benchtime=1000x.
// GOGC=off may be used for a separate short run. Percentiles use up to the
// latest 65,536 samples per profile. Each worker performs one RTT per op.
func BenchmarkPathLatency(b *testing.B) {
	for _, network := range []string{"tcp", "udp"} {
		for _, profiles := range []int{1, 5} {
			for _, path := range []string{"direct", "virtual-socks"} {
				b.Run(fmt.Sprintf("%s/%d/%s", network, profiles, path), func(b *testing.B) {
					b.StopTimer()
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					var conns []net.Conn
					if path == "virtual-socks" {
						conns = benchmarkVirtual(b, ctx, network, profiles)
					} else {
						for range profiles {
							conns = append(conns, benchmarkDirect(b, network))
						}
					}
					request := make([]byte, 64)
					for i := range request {
						request[i] = byte(i)
					}
					for _, c := range conns {
						_ = c.SetDeadline(time.Now().Add(30 * time.Second))
						response := make([]byte, len(request))
						for range 100 {
							if err := benchmarkExchange(c, network, request, response); err != nil {
								b.Fatal(err)
							}
						}
					}
					limit := min(b.N, 65536)
					frequency := counterFrequency(b)
					samples := make([][]int64, profiles)
					for i := range samples {
						samples[i] = make([]int64, limit)
					}
					var wg sync.WaitGroup
					start := make(chan struct{})
					errs := make(chan error, profiles)
					var maxMu sync.Mutex
					var maxRTT int64
					for i, c := range conns {
						wg.Add(1)
						go func(i int, c net.Conn) {
							defer wg.Done()
							response := make([]byte, len(request))
							var counter int64
							<-start
							var localMax int64
							for j := 0; j < b.N; j++ {
								at := counterValue(&counter)
								if err := benchmarkExchange(c, network, request, response); err != nil {
									errs <- err
									return
								}
								ns := int64(float64(counterValue(&counter)-at) * 1e9 / frequency)
								samples[i][j%limit] = ns
								if ns > localMax {
									localMax = ns
								}
							}
							maxMu.Lock()
							if localMax > maxRTT {
								maxRTT = localMax
							}
							maxMu.Unlock()
						}(i, c)
					}
					var before, after runtime.MemStats
					runtime.ReadMemStats(&before)
					b.ReportAllocs()
					b.ResetTimer()
					b.StartTimer()
					close(start)
					wg.Wait()
					b.StopTimer()
					runtime.ReadMemStats(&after)
					close(errs)
					for err := range errs {
						b.Fatal(err)
					}
					all := make([]int64, 0, limit*profiles)
					for _, s := range samples {
						all = append(all, s...)
					}
					slices.Sort(all)
					for _, q := range []struct {
						name string
						p    float64
					}{{"p50-ns", .5}, {"p95-ns", .95}, {"p99-ns", .99}} {
						idx := int(float64(len(all)-1) * q.p)
						b.ReportMetric(float64(all[idx]), q.name)
					}
					b.ReportMetric(float64(maxRTT), "max-ns")
					b.ReportMetric(float64(after.NumGC-before.NumGC), "GC/run")
					b.ReportMetric(float64(after.PauseTotalNs-before.PauseTotalNs), "GC-pause-ns/run")
					b.ReportMetric(float64(profiles), "profiles")
				})
			}
		}
	}
}
