package dialogs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/model"
)

var (
	comdlg         = windows.NewLazySystemDLL("comdlg32.dll")
	openFile       = comdlg.NewProc("GetOpenFileNameW")
	saveFile       = comdlg.NewProc("GetSaveFileNameW")
	extendedError  = comdlg.NewProc("CommDlgExtendedError")
	shell          = windows.NewLazySystemDLL("shell32.dll")
	browseFolder   = shell.NewProc("SHBrowseForFolderW")
	folderPath     = shell.NewProc("SHGetPathFromIDListEx")
	freeItem       = windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemFree")
	user           = windows.NewLazySystemDLL("user32.dll")
	openClipboard  = user.NewProc("OpenClipboard")
	closeClipboard = user.NewProc("CloseClipboard")
	emptyClipboard = user.NewProc("EmptyClipboard")
	getClipboard   = user.NewProc("GetClipboardData")
	setClipboard   = user.NewProc("SetClipboardData")
	hasClipboard   = user.NewProc("IsClipboardFormatAvailable")
	kernel         = windows.NewLazySystemDLL("kernel32.dll")
	globalAlloc    = kernel.NewProc("GlobalAlloc")
	globalFree     = kernel.NewProc("GlobalFree")
	globalLock     = kernel.NewProc("GlobalLock")
	globalUnlock   = kernel.NewProc("GlobalUnlock")
	globalSize     = kernel.NewProc("GlobalSize")
	moveMemory     = kernel.NewProc("RtlMoveMemory")
)

const (
	ofnOverwritePrompt  = 0x00000002
	ofnHideReadOnly     = 0x00000004
	ofnNoChangeDir      = 0x00000008
	ofnAllowMultiSelect = 0x00000200
	ofnPathMustExist    = 0x00000800
	ofnFileMustExist    = 0x00001000
	ofnExplorer         = 0x00080000
	cfUnicodeText       = 13
	gmemMoveable        = 2
	maxClipboardBytes   = 2 << 20
)

// openFileName follows OPENFILENAMEW, including its Windows 2000 tail.
type openFileName struct {
	Size                         uint32
	Owner, Instance              uintptr
	Filter, CustomFilter         *uint16
	MaxCustomFilter, FilterIndex uint32
	File                         *uint16
	MaxFile                      uint32
	FileTitle                    *uint16
	MaxFileTitle                 uint32
	InitialDir, Title            *uint16
	Flags                        uint32
	FileOffset, FileExtension    uint16
	DefaultExtension             *uint16
	CustomData, Hook             uintptr
	Template                     *uint16
	Reserved                     uintptr
	ReservedFlags, FlagsEx       uint32
}

func wide(s string) []uint16 { return utf16.Encode([]rune(s + "\x00")) }

// selectedPaths handles both the single-file and Explorer multi-file formats.
func selectedPaths(buf []uint16) ([]string, error) {
	var parts []string
	for len(buf) > 0 && buf[0] != 0 {
		i := 0
		for i < len(buf) && buf[i] != 0 {
			i++
		}
		if i == len(buf) {
			return nil, errors.New("Некорректный ответ диалога")
		}
		parts = append(parts, windows.UTF16ToString(buf[:i]))
		buf = buf[i+1:]
	}
	if len(parts) < 2 {
		return parts, nil
	}
	out := make([]string, 0, len(parts)-1)
	for _, name := range parts[1:] {
		if filepath.Base(name) != name || name == "." || name == ".." {
			return nil, errors.New("Некорректный путь в ответе диалога")
		}
		out = append(out, filepath.Join(parts[0], name))
	}
	return out, nil
}

// Localize selects the label in the current desktop language.
type Localize func(ru, en string) string

func fileFilter(profiles bool, lang Localize) []uint16 {
	all := lang("Все файлы", "All files") + "\x00*.*\x00"
	if profiles {
		return wide(lang("Профили и архивы", "Profiles and archives") + "\x00*.conf;*.yaml;*.yml;*.json;*.zip;*.txt\x00" + all)
	}
	return wide(all)
}

func fileDialog(hwnd uintptr, save, multi bool, initial string, lang Localize) ([]string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	filter := fileFilter(multi, lang)
	n := 32768
	if multi {
		n = 1 << 20
	}
	buf := make([]uint16, n)
	if initial != "" {
		v := wide(initial)
		if len(v) > len(buf) {
			return nil, errors.New(lang("Слишком длинное имя файла", "The filename is too long."))
		}
		copy(buf, v)
	}
	flags := uint32(ofnExplorer | ofnHideReadOnly | ofnNoChangeDir | ofnPathMustExist)
	if save {
		flags |= ofnOverwritePrompt
	} else {
		flags |= ofnFileMustExist
	}
	if multi {
		flags |= ofnAllowMultiSelect
	}
	of := openFileName{Owner: hwnd, Filter: &filter[0], FilterIndex: 1, File: &buf[0], MaxFile: uint32(len(buf)), Flags: flags}
	of.Size = uint32(unsafe.Sizeof(of))
	var ext []uint16
	if save && initial != "" {
		ext = wide(strings.TrimPrefix(filepath.Ext(initial), "."))
		of.DefaultExtension = &ext[0]
	}
	proc := openFile
	if save {
		proc = saveFile
	}
	ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&of)))
	runtime.KeepAlive(buf)
	runtime.KeepAlive(filter)
	runtime.KeepAlive(ext)
	if ok == 0 {
		code, _, _ := extendedError.Call()
		if code == 0 {
			return nil, nil
		}
		return nil, fmt.Errorf(lang("Ошибка файлового диалога (0x%x)", "File dialog error (0x%x)"), code)
	}
	return selectedPaths(buf)
}

// Only the common dialog runs on the UI thread. Cancellation returns nil, nil.
func ChooseProfiles(hwnd uintptr, lang Localize) ([]string, error) {
	return fileDialog(hwnd, false, true, "", lang)
}

// Keep the Windows error, omitting paths from os.PathError and os.LinkError.
func fileProblem(code string, err error) error {
	var errno windows.Errno
	if errors.As(err, &errno) {
		return model.Problem(code, errno.Error())
	}
	return model.Problem(code, "")
}

// ReadProfiles reads bounded copies of the files selected in ChooseProfiles.
func ReadProfiles(paths []string) ([]model.ImportFile, error) {
	if len(paths) > model.MaxProfilesPerImport {
		return nil, model.Problem("importLimit")
	}
	out := make([]model.ImportFile, 0, len(paths))
	remaining := int64(model.MaxArchiveBytes)
	for _, path := range paths {
		limit := remaining
		if !strings.EqualFold(filepath.Ext(path), ".zip") {
			limit = min(limit, model.MaxProfileBytes)
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, fileProblem("importRead", err)
		}
		stat, statErr := f.Stat()
		if statErr != nil {
			f.Close()
			return nil, fileProblem("importRead", statErr)
		}
		if !stat.Mode().IsRegular() {
			f.Close()
			return nil, model.Problem("importNotFile")
		}
		if stat.Size() > limit {
			f.Close()
			return nil, model.Problem("importLimit")
		}
		// Still bound the read if the file grows after Stat.
		data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
		closeErr := f.Close()
		if readErr != nil {
			return nil, fileProblem("importRead", readErr)
		}
		if closeErr != nil {
			return nil, fileProblem("importRead", closeErr)
		}
		if int64(len(data)) > limit {
			return nil, model.Problem("importLimit")
		}
		remaining -= int64(len(data))
		out = append(out, model.ImportFile{Name: filepath.Base(path), Data: data})
	}
	return out, nil
}

// ChooseExport prompts for a destination. Only a basename may be suggested.
// Cancellation returns an empty path.
func ChooseExport(hwnd uintptr, file model.ImportFile, lang Localize) (string, error) {
	if err := safeName(file.Name); err != nil {
		return "", err
	}
	if len(file.Data) > model.MaxArchiveBytes {
		return "", errors.New(lang("Слишком большой файл экспорта", "The export file is too large."))
	}
	paths, err := fileDialog(hwnd, true, false, file.Name, lang)
	if err != nil || len(paths) == 0 {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(paths[0]), filepath.Ext(file.Name)) {
		return "", errors.New(lang("Расширение выбранного файла не совпадает с форматом экспорта", "The file extension does not match the export format."))
	}
	return paths[0], nil
}

// WriteExport replaces the destination only after a complete write.
// A failed write must not truncate an existing backup.
func WriteExport(path string, data []byte) (err error) {
	defer func() {
		if err != nil {
			err = fileProblem("exportWrite", err)
		}
	}()
	f, err := os.CreateTemp(filepath.Dir(path), ".tungsten-export-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

type browseInfo struct {
	Owner, Root        uintptr
	DisplayName, Title *uint16
	Flags              uint32
	Callback, Param    uintptr
	Image              int32
}

// Pick prompts for a file or directory. Cancellation returns an empty path.
func Pick(hwnd uintptr, kind string, lang Localize) (string, error) {
	if kind == "file" {
		paths, err := fileDialog(hwnd, false, false, "", lang)
		if err != nil || len(paths) == 0 {
			return "", err
		}
		return paths[0], nil
	}
	if kind != "folder" {
		return "", errors.New("Неизвестный тип выбора")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	display := make([]uint16, 32768)
	title := wide(lang("Выберите папку", "Select a folder"))
	info := browseInfo{Owner: hwnd, DisplayName: &display[0], Title: &title[0], Flags: 0x01 | 0x40}
	pidl, _, _ := browseFolder.Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(display)
	runtime.KeepAlive(title)
	if pidl == 0 {
		return "", nil
	}
	defer freeItem.Call(pidl)
	path := make([]uint16, 32768)
	ok, _, _ := folderPath.Call(pidl, uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)), 0)
	runtime.KeepAlive(path)
	if ok == 0 {
		return "", errors.New(lang("Не удалось получить путь выбранной папки", "Could not get the selected folder path."))
	}
	return windows.UTF16ToString(path), nil
}

func apiError(op string, err error) error {
	if err == nil || errors.Is(err, windows.ERROR_SUCCESS) {
		return fmt.Errorf("%s: операция не выполнена", op)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// Clipboard replaces the clipboard with Unicode text. The memory belongs to
// Windows after SetClipboardData succeeds.
func Clipboard(hwnd uintptr, text string) error {
	if hwnd == 0 {
		return errors.New("Для записи в буфер требуется окно")
	}
	if strings.ContainsRune(text, '\x00') || len(text) > maxClipboardBytes/2-1 {
		return errors.New("Недопустимый размер текста буфера")
	}
	units, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	size := uintptr(len(units) * 2)
	mem, _, callErr := globalAlloc.Call(gmemMoveable, size)
	if mem == 0 {
		return apiError("GlobalAlloc", callErr)
	}
	owned := true
	defer func() {
		if owned {
			globalFree.Call(mem)
		}
	}()
	ptr, _, callErr := globalLock.Call(mem)
	if ptr == 0 {
		return apiError("GlobalLock", callErr)
	}
	moveMemory.Call(ptr, uintptr(unsafe.Pointer(&units[0])), size)
	runtime.KeepAlive(units)
	globalUnlock.Call(mem)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ok, _, callErr := openClipboard.Call(hwnd)
	if ok == 0 {
		return apiError("OpenClipboard", callErr)
	}
	defer closeClipboard.Call()
	ok, _, callErr = emptyClipboard.Call()
	if ok == 0 {
		return apiError("EmptyClipboard", callErr)
	}
	ok, _, callErr = setClipboard.Call(cfUnicodeText, mem)
	if ok == 0 {
		return apiError("SetClipboardData", callErr)
	}
	owned = false
	return nil
}

// ReadClipboard reads bounded Unicode text on explicit user request.
func ReadClipboard(hwnd uintptr) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ok, _, callErr := openClipboard.Call(hwnd)
	if ok == 0 {
		return "", apiError("OpenClipboard", callErr)
	}
	defer closeClipboard.Call()
	ok, _, _ = hasClipboard.Call(cfUnicodeText)
	if ok == 0 {
		return "", nil
	}
	mem, _, callErr := getClipboard.Call(cfUnicodeText)
	if mem == 0 {
		return "", apiError("GetClipboardData", callErr)
	}
	size, _, callErr := globalSize.Call(mem)
	if size == 0 {
		return "", apiError("GlobalSize", callErr)
	}
	if size > maxClipboardBytes || size < 2 {
		return "", errors.New("Текст буфера слишком велик или повреждён")
	}
	ptr, _, callErr := globalLock.Call(mem)
	if ptr == 0 {
		return "", apiError("GlobalLock", callErr)
	}
	defer globalUnlock.Call(mem)
	units := make([]uint16, size/2)
	moveMemory.Call(uintptr(unsafe.Pointer(&units[0])), ptr, uintptr(len(units)*2))
	runtime.KeepAlive(units)
	for i, unit := range units {
		if unit == 0 {
			return windows.UTF16ToString(units[:i]), nil
		}
	}
	return "", errors.New("Текст буфера повреждён")
}

// Compare SIDs, not display names. An unreadable token is never assumed
// to belong to the desktop user. Resolve each account once per snapshot.
func (p *Process) owner(h windows.Handle, current *windows.Tokenuser, names map[string]string) {
	var token windows.Token
	if windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token) != nil {
		return
	}
	defer token.Close()
	u, err := token.GetTokenUser()
	if err != nil {
		return
	}
	sid := u.User.Sid
	p.Current = current != nil && current.User.Sid.Equals(sid)
	key := sid.String()
	name, known := names[key]
	if !known {
		name, _, _, _ = sid.LookupAccount("")
		names[key] = name
	}
	p.User = name
}

// Keep names even if Windows denies access to the image or the owner.
func ListProcesses() ([]Process, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("Не удалось получить список процессов: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	err = windows.Process32First(snapshot, &entry)
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return []Process{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Не удалось прочитать список процессов: %w", err)
	}
	out := make([]Process, 0, 128)
	current, _ := windows.GetCurrentProcessToken().GetTokenUser()
	names := make(map[string]string)
	icons := windowIcons()
	path := make([]uint16, 32768)
	for {
		p := Process{PID: entry.ProcessID, Name: windows.UTF16ToString(entry.ExeFile[:]), Icon: icons[entry.ProcessID]}
		if h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID); e == nil {
			p.owner(h, current, names)
			n := uint32(len(path))
			if windows.QueryFullProcessImageName(h, 0, &path[0], &n) == nil {
				p.Path = windows.UTF16ToString(path[:n])
			}
			windows.CloseHandle(h)
		}
		if p.PID != 0 && p.Name != "" {
			out = append(out, p)
		}
		err = windows.Process32Next(snapshot, &entry)
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("Не удалось прочитать список процессов: %w", err)
		}
	}
	return out, nil
}
