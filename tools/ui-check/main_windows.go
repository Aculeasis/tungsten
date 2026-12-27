//go:build windows && uitest

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"tungsten/internal/desktop"
)

func main() {
	dir, e := filepath.Abs(".research/ui-native")
	if e == nil {
		e = desktop.CheckWindows(dir)
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
