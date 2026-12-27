package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/model"
)

// Only the admin-only pipe may request or approve a script preview. No
// method accepts a command for immediate execution, even from this pipe.
type Approval struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Commands []string `json:"commands"`
	Digest   string   `json:"digest"`
}

var hooks = []string{"PreUp", "PostUp", "PreDown", "PostDown"}

func hasCommands(p model.Profile) bool {
	for _, k := range hooks {
		if strings.TrimSpace(p.Fields[k]) != "" {
			return true
		}
	}
	return false
}
func scriptDigest(p model.Profile) string {
	data := []string{p.ID, p.Fields["ScriptExecTimeout"]}
	for _, k := range hooks {
		data = append(data, p.Fields[k])
	}
	b, _ := json.Marshal(data)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (m *Manager) approved(p model.Profile) bool {
	return m.data.Approvals[p.ID] != "" && m.data.Approvals[p.ID] == scriptDigest(p)
}
func approvePreview(p model.Profile) (Approval, error) {
	if !hasCommands(p) {
		return Approval{}, errors.New("В профиле нет скриптов")
	}
	a := Approval{ID: p.ID, Name: model.ProfileLabel(p.Name, p.Kind), Digest: scriptDigest(p)}
	for _, k := range hooks {
		command := p.Fields[k]
		if command == "" {
			continue
		}
		if len(command) > 1024 || strings.IndexFunc(command, model.UnsafeDisplayRune) >= 0 {
			return Approval{}, errors.New("Команда не помещается в безопасный предпросмотр")
		}
		a.Commands = append(a.Commands, k+" = "+command)
	}
	return a, nil
}
func (m *Manager) approve(id, digest string) error {
	p := m.find(id)
	if p == nil {
		return errNotFound
	}
	if m.offline {
		return errors.New("Требуется установленная служба")
	}
	if digest != "" {
		a, e := approvePreview(*p)
		if e != nil {
			return e
		}
		if a.Digest != digest {
			return errors.New("Скрипты изменены, подтвердите ещё раз")
		}
	}
	d := m.data
	d.Approvals = maps.Clone(d.Approvals)
	if digest == "" {
		delete(d.Approvals, id)
	} else {
		d.Approvals[id] = digest
	}
	return m.commitIndex(d)
}
func (m *Manager) hook(parent context.Context, p model.Profile, event string) {
	if parent.Err() != nil {
		return
	}
	if run := m.hookTask(p, event); run != nil {
		run(parent)
	}
}

// Resolve permission while holding the management lock. A running command
// retains no reference to mutable settings or the rest of the profile.
func (m *Manager) hookTask(p model.Profile, event string) func(context.Context) {
	command := p.Fields[event]
	if command == "" {
		return nil
	}
	if !m.approved(p) || m.offline || m.recovery {
		m.logProfile(p.ID, "info", event+" skipped (not permitted)")
		return nil
	}
	n, _ := strconv.Atoi(p.Fields["ScriptExecTimeout"])
	if n <= 0 || n > 600 {
		n = 30
	}
	id, run := p.ID, m.runScript
	return func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, time.Duration(n)*time.Second)
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		if err := run(ctx, command); err != nil && parent.Err() == nil {
			msg := " failed"
			if ctx.Err() != nil {
				msg = " timed out"
			}
			m.journal.append(id, "error", event+msg)
		}
	}
}

// A loaded Xray client (ready) or an unanswered WG handshake (starting)
// does not prove a connection. Schedule once per user activation, only
// after protocol confirmation. Long PostUp commands must not stall ticks
// or delay an unrelated profile's shutdown.
func (m *Manager) postUp(a *active) {
	if a.upFired || a.state.State != "connected" || m.stopping(a.source.ID) {
		return
	}
	a.upFired = true
	run := m.hookTask(a.source, "PostUp")
	if run == nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	done := make(chan struct{})
	a.stopUp = func() { cancel(); <-done }
	go func() {
		defer close(done)
		defer cancel()
		run(ctx)
	}()
}

func (a *active) finishUp() {
	if a.stopUp != nil {
		a.stopUp()
		a.stopUp = nil
	}
}

func executeScript(ctx context.Context, command string) error {
	dir, e := windows.GetSystemDirectory()
	if e != nil {
		return e
	}
	// Run the exact approved single-line command. Do not include profile
	// values, environment expansions made by the client, or inherited stdio.
	path := filepath.Join(dir, "cmd.exe")
	line := `"` + path + `" /d /s /c "` + command + `"`
	return runHookProcess(ctx, dir, path, line)
}

// Attach the command to a private Windows job at process creation. On
// timeout stop the whole job, including children started by cmd.exe. A
// normal successful return does not kill a deliberately detached program.
func runHookProcess(ctx context.Context, dir, path, line string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	exe, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	cmdLine, err := windows.UTF16PtrFromString(line)
	if err != nil {
		return err
	}
	workingDir, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	defer attrs.Delete()
	const jobList = 0x0002000d // PROC_THREAD_ATTRIBUTE_JOB_LIST in WinBase.h
	if err := attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE
	var proc windows.ProcessInformation
	const flags = windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_NO_WINDOW
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := windows.CreateProcess(exe, cmdLine, nil, nil, false, flags, nil, workingDir, &si.StartupInfo, &proc); err != nil {
		return err
	}
	windows.CloseHandle(proc.Thread)
	defer windows.CloseHandle(proc.Process)
	stopped := make(chan struct{})
	cancelWait := context.AfterFunc(ctx, func() {
		defer close(stopped)
		if err := windows.TerminateJobObject(job, 1); err != nil {
			_ = windows.TerminateProcess(proc.Process, 1)
		}
	})
	_, waitErr := windows.WaitForSingleObject(proc.Process, windows.INFINITE)
	if !cancelWait() {
		// Never close either handle while the cancellation is using it.
		<-stopped
		return ctx.Err()
	}
	if waitErr != nil {
		return waitErr
	}
	var code uint32
	if err := windows.GetExitCodeProcess(proc.Process, &code); err != nil {
		return err
	}
	if code != 0 {
		return errors.New("Ненулевой код завершения команды")
	}
	return nil
}
