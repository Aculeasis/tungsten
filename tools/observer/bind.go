package main

import (
	_ "embed"
	"os"
	"path/filepath"
)

// Only the packaged Windows bind has access to its registered I/O queues.
// Keep the additions in Go source files outside the upstream cache.
//
//go:embed _overlay/receive_windows.go
var rioReceiver []byte

//go:embed _overlay/send_windows.go
var rioSender []byte

//go:embed _overlay/send_windows_test.go
var rioSenderTests []byte

//go:embed _overlay/close_windows.go
var rioLifecycle []byte

// Expose the same per-bind hook in both Windows backends. Install it before
// Open and clear it immediately afterwards. The existing UDP socket options
// still run, and a failed callback must prevent bind on that socket.
func prepareBinds(root string) error {
	const std = "355c091c7b1da67e3eca7ff6044ecfdbca9d90d0fc8c65af1fd821eac8f2ba53"
	if err := insert(root, "conn/bind_std.go", std,
		"type StdNetBind struct {", "type StdNetBind struct {\n\tbindControl func(uintptr) error",
		`
func (s *StdNetBind) SetBindControl(control func(uintptr) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bindControl = control
}
`,
		[2]string{"func listenNet(", "func (s *StdNetBind) listenNet("},
		[2]string{`listenNet("udp4", port)`, `s.listenNet("udp4", port)`},
		[2]string{`listenNet("udp6", port)`, `s.listenNet("udp6", port)`},
		[2]string{"conn, err := listenConfig().ListenPacket(", `config := listenConfig()
	if control := s.bindControl; control != nil {
		previous := config.Control
		config.Control = func(network, address string, raw syscall.RawConn) error {
			if previous != nil {
				if err := previous(network, address, raw); err != nil {
					return err
				}
			}
			var bindErr error
			if err := raw.Control(func(fd uintptr) { bindErr = control(fd) }); err != nil {
				return err
			}
			return bindErr
		}
	}
	conn, err := config.ListenPacket(`}); err != nil {
		return err
	}
	const rio = "d9d47e1b4209bc8501bbc48f32fdfd1c7a5f178cded38758b9e15c76cb312691"
	if err := insert(root, "conn/bind_windows.go", rio,
		"type afWinRingBind struct {", "type afWinRingBind struct {\n\tbindControl func(uintptr) error\n\tincoming receiveQueue\n\toutgoing sendQueue",
		`
func (bind *WinRingBind) SetBindControl(control func(uintptr) error) {
	bind.mu.Lock()
	defer bind.mu.Unlock()
	bind.v4.bindControl, bind.v6.bindControl = control, control
}
`,
		[2]string{"err = windows.Bind(bind.sock, sa)", `if bind.bindControl != nil {
		if err = bind.bindControl(uintptr(bind.sock)); err != nil {
			return nil, err
		}
	}
	err = windows.Bind(bind.sock, sa)`},
		[2]string{"// TODO: implement batching in and out of the ring\n\treturn 1", "return receiveBatchSize"},
		[2]string{"ring.iocp, err = windows.CreateIoCompletionPort(", "return ring.openCompletionQueue()\n}\n\nfunc (ring *ringBuffer) openCompletionQueue() error {\n\tvar err error\n\tring.iocp, err = windows.CreateIoCompletionPort("},
		[2]string{"err = bind.tx.Open()", "bind.incoming = receiveQueue{}\n\terr = bind.openSendQueue()"},
		[2]string{"type WinRingBind struct {", "type WinRingBind struct {\n\tlifecycle sync.Mutex\n\tcloseErr error"},
		[2]string{"func (bind *WinRingBind) Open(", "func (bind *WinRingBind) openRings("},
		[2]string{"func (bind *WinRingBind) Close()", "func (bind *WinRingBind) closeRings()"},
		[2]string{"bind.v4.CloseAndZero()\n\tbind.v6.CloseAndZero()", "bind.closeErr = bind.releaseRings()"},
		[2]string{"func (bind *WinRingBind) Send(", "func (bind *WinRingBind) sendUnbatched("},
		[2]string{"packet := bind.rx.Push()", `return bind.queueReceive(bind.rx.Push())
}

func (bind *afWinRingBind) submitReceive(packet *ringPacket) error {`},
		receiveEdit("v4"), receiveEdit("v6")); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "conn", "tungsten_receive_windows.go"), rioReceiver, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "conn", "tungsten_close_windows.go"), rioLifecycle, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "conn", "tungsten_send_windows.go"), rioSender, 0600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "conn", "tungsten_send_windows_test.go"), rioSenderTests, 0600)
}

func receiveEdit(family string) [2]string {
	return [2]string{
		"n, ep, err := bind." + family + ".Receive(bufs[0], &bind.isOpen)\n\tsizes[0] = n\n\teps[0] = ep\n\treturn 1, err",
		"return bind." + family + ".receiveBatch(bufs, sizes, eps, &bind.isOpen)",
	}
}
