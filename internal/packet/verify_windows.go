package packet

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Pin both x64 components of the official WinDivert-2.2.2-A package. The
// kernel driver is signed. The distribution's DLL itself is not signed.
func verifyDriver(path string) error {
	if !filepath.IsAbs(path) || filepath.Base(path) != "WinDivert.dll" {
		return errors.New("Не задан путь к WinDivert")
	}
	for name, want := range map[string]string{
		"WinDivert.dll":   "c1e060ee19444a259b2162f8af0f3fe8c4428a1c6f694dce20de194ac8d7d9a2",
		"WinDivert64.sys": "8da085332782708d8767bcace5327a6ec7283c17cfb85e40b03cd2323a90ddc2",
	} {
		f, e := os.Open(filepath.Join(filepath.Dir(path), name))
		if e != nil {
			return errors.New("Не найдены компоненты WinDivert. Повторите установку")
		}
		h := sha256.New()
		_, e = io.Copy(h, io.LimitReader(f, 1<<20))
		f.Close()
		if e != nil || hex.EncodeToString(h.Sum(nil)) != want {
			return errors.New("Проверка компонентов WinDivert не пройдена. Повторите установку")
		}
	}
	return nil
}
