//go:build windows && amd64

// traffic-check exercises an installed Tungsten service in a disposable VM.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"tungsten/internal/ipc"
)

func main() {
	confirmed := flag.Bool("confirm-isolated-disposable-vm", false, "подтверждаю изолированную одноразовую Windows 11 ВМ со свежей службой")
	xray := flag.Bool("xray", false, "проверить пять профилей Xray с разными транспортами")
	failover := flag.Bool("failover", false, "проверить резервное переключение при потере связи с локальными серверами")
	flag.Parse()
	if !*confirmed || flag.NArg() != 0 || *xray && *failover {
		fmt.Fprintln(os.Stderr, "Проба не запущена. Прочитайте README и подтвердите изолированную ВМ явным флагом.")
		os.Exit(2)
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		fmt.Fprintln(os.Stderr, "Запуск с повышенными правами запрещён.")
		os.Exit(2)
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil || !filepath.IsAbs(exe) {
		fmt.Fprintln(os.Stderr, "Не удалось определить путь исполняемого файла.")
		os.Exit(2)
	}
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	timeout := 2 * time.Minute
	if *failover {
		// Plain WireGuard uses its full handshake retry interval.
		timeout = 6 * time.Minute
	}
	ctx, cancel := context.WithTimeout(interrupt, timeout)
	defer cancel()
	// Cleanup must still be able to remove the test profiles on interrupt.
	do := ipc.Remote(context.Background(), false)
	if err = preflight(do); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	protocols := mixedProtocols
	if *xray {
		protocols = xrayProtocols
	} else if *failover {
		// The control stream stays idle during WireGuard's retry sequence.
		protocols[0] = "socks5"
	}
	profiles, closePeers, err := makeProfiles(ctx, exe, protocols)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Локальный сервер недоступен:", err)
		os.Exit(1)
	}
	if *failover {
		err = runFailover(ctx, do, profiles, dialProbe)
	} else {
		err = run(ctx, do, profiles, dialProbe, ipc.DialUpdate)
	}
	closePeers()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Проверка TCP/UDP и изоляции профилей завершена.")
}

func dialProbe(ctx context.Context, network, address string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, network, address)
}
