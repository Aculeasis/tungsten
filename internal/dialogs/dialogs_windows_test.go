package dialogs

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/model"
)

func TestDialogLayouts(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("Windows x64 layout")
	}
	if n := unsafe.Sizeof(openFileName{}); n != 152 {
		t.Errorf("OPENFILENAMEW size = %d", n)
	}
}

// Exercise the real COM interface without displaying a modal dialog.
func TestFolderDialogOptions(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != windows.Errno(windows.S_FALSE) {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	d, err := newFolderDialog("Выберите папку")
	if err != nil {
		t.Fatal(err)
	}
	defer d.release()
	var flags uint32
	if err := d.call(getOptions, uintptr(unsafe.Pointer(&flags))); err != nil {
		t.Fatal(err)
	}
	const want = fosPickFolders | fosForceFileSystem | fosPathMustExist | fosNoChangeDir
	if flags&want != want {
		t.Errorf("folder dialog options = %#x, want flags %#x", flags, want)
	}
}

func TestFileFilters(t *testing.T) {
	for _, lang := range []struct {
		pick          Localize
		profiles, all string
	}{
		{func(ru, en string) string { return ru }, "Профили и архивы", "Все файлы"},
		{func(ru, en string) string { return en }, "Profiles and archives", "All files"},
	} {
		want := lang.all + "\x00*.*\x00\x00"
		if got := string(utf16.Decode(fileFilter(false, lang.pick))); got != want {
			t.Errorf("generic filter = %q", got)
		}
		want = lang.profiles + "\x00*.conf;*.yaml;*.yml;*.json;*.zip;*.txt\x00" + want
		if got := string(utf16.Decode(fileFilter(true, lang.pick))); got != want {
			t.Errorf("profile filter = %q", got)
		}
	}
}

func TestFileErrorsOmitPaths(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "synthetic-private-folder", "synthetic-name.yaml")
	_, readErr := ReadProfiles([]string{path})
	for code, err := range map[string]error{"importRead": readErr, "exportWrite": WriteExport(path, nil)} {
		if err == nil || model.UserMessage(err).Code != code || strings.Contains(err.Error(), dir) ||
			strings.Contains(err.Error(), "synthetic-") || strings.Contains(err.Error(), ".tungsten-export-") {
			t.Errorf("file error was not redacted or misclassified for %s", code)
		}
	}
}

func TestSelectedPaths(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{"C:\\Profiles\\one.conf\x00\x00", []string{`C:\Profiles\one.conf`}},
		{"C:\\Profiles\x00one.conf\x00two.yaml\x00\x00", []string{`C:\Profiles\one.conf`, `C:\Profiles\two.yaml`}},
	} {
		got, err := selectedPaths(wide(tc.input))
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("got %v, %v; want %v", got, err, tc.want)
		}
	}
	if _, err := selectedPaths(wide("C:\\Profiles\x00..\\bad.conf\x00\x00")); err == nil {
		t.Error("accepted a non-basename")
	}
}

func TestProfileFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "one.conf")
	archive := filepath.Join(dir, "two.ZIP")
	if err := WriteExport(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := WriteExport(path, []byte("second")); err != nil {
		t.Fatal(err)
	}
	large := make([]byte, model.MaxProfileBytes+1)
	if err := WriteExport(archive, large); err != nil {
		t.Fatal(err)
	}
	files, err := ReadProfiles([]string{path, archive})
	if err != nil || len(files) != 2 || files[0].Name != "one.conf" || string(files[0].Data) != "second" ||
		files[1].Name != "two.ZIP" || len(files[1].Data) != len(large) {
		t.Fatal("replacement, basename or archive limit", err)
	}
	if err := os.Truncate(archive, model.MaxArchiveBytes); err != nil {
		t.Fatal(err)
	}
	if files, err := ReadProfiles([]string{path, archive}); err == nil || files != nil {
		t.Fatal("accepted a batch above the aggregate limit")
	}
	if err := os.Truncate(path, model.MaxProfileBytes+1); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{{path}, {dir}, make([]string, model.MaxProfilesPerImport+1)} {
		if files, err := ReadProfiles(paths); err == nil || files != nil {
			t.Fatal("invalid batch returned partial contents")
		}
	}
	subdir := filepath.Join(dir, "nested")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := WriteExport(subdir, []byte("invalid destination")); err == nil {
		t.Fatal("replaced a directory")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 3 {
		t.Fatal("leftover temporary export", err)
	}
}

// Resolve exports without displaying dialogs or accessing clipboard contents.
func TestSystemExports(t *testing.T) {
	for _, p := range []*windows.LazyProc{openFile, saveFile, extendedError, coCreateInstance,
		openClipboard, closeClipboard, emptyClipboard, getClipboard, setClipboard, hasClipboard,
		globalAlloc, globalFree, globalLock, globalUnlock, globalSize, moveMemory} {
		if err := p.Find(); err != nil {
			t.Errorf("missing system export: %v", err)
		}
	}
}
