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
	flag.Parse()
	if !*confirmed || flag.NArg() != 0 {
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
	ctx, cancel := context.WithTimeout(interrupt, 2*time.Minute)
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
	}
	profiles, closePeers, err := makeProfiles(ctx, exe, protocols)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Локальный сервер недоступен:", err)
		os.Exit(1)
	}
	err = run(ctx, do, profiles, dialProbe, ipc.DialUpdate)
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
