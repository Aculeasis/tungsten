package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"tungsten/internal/model"
)

func TestApprovalPreviewRequiresOneVisibleLine(t *testing.T) {
	p := model.Profile{ID: "test", Name: "Sample", Fields: map[string]string{"PreUp": "synthetic marker"}}
	if _, err := approvePreview(p); err != nil {
		t.Fatal(err)
	}
	for _, r := range []rune{'\x00', '\r', '\n', '\v', '\f', '\u0085', '\u200b', '\u2028', '\u2029', '\u202e', '\u2066'} {
		p.Fields["PreUp"] = "synthetic" + string(r) + "marker"
		if _, err := approvePreview(p); err == nil {
			t.Errorf("preview accepted %U", r)
		}
	}
}

func TestPostUpWaitsForConnectionAndDoesNotHoldOtherProfiles(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	entered, finished := make(chan string, 4), make(chan struct{})
	// Replace process creation with an in-memory marker before creating
	// the profile. No command from this fixture can run on Windows.
	m.runScript = func(ctx context.Context, marker string) error {
		entered <- marker
		if marker == "up-marker" {
			<-ctx.Done()
			close(finished)
		}
		return nil
	}
	req := profileReq(1)
	req.Profile.Source = "#@wt:PostUp = up-marker\n#@wt:PreDown = down-marker\n" + req.Profile.Source
	p := must(t, m, req).(model.Profile)
	other := must(t, m, profileReq(2)).(model.Profile)
	if _, err := m.Call(model.Request{Method: "approve", ID: p.ID, Digest: scriptDigest(p)}, true); err != nil {
		t.Fatal(err)
	}
	must(t, m, model.Request{Method: "start", ID: p.ID})
	a := m.sessions[p.ID]
	if a.upFired || a.stopUp != nil || len(entered) != 0 {
		t.Fatal("PostUp started before protocol confirmation")
	}
	engine := a.transport.(*dummyEngine)
	engine.snap.State = "connected"
	m.tick(time.Now())
	select {
	case k := <-entered:
		if k != "up-marker" {
			t.Fatal("wrong hook")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("PostUp missing")
	}
	for i := range 5 {
		m.tick(time.Now().Add(time.Duration(i+1) * time.Second))
	}
	must(t, m, model.Request{Method: "start", ID: other.ID})
	must(t, m, model.Request{Method: "stop", ID: other.ID})
	if len(entered) != 0 {
		t.Fatal("PostUp executed twice")
	}
	select {
	case <-finished:
		t.Fatal("unrelated disconnect cancelled PostUp")
	default:
	}
	must(t, m, model.Request{Method: "revoke", ID: p.ID})
	select {
	case <-finished:
		t.Fatal("revocation affected a running command")
	default:
	}
	must(t, m, model.Request{Method: "stop", ID: p.ID})
	select {
	case <-finished:
	default:
		t.Fatal("PostUp still running on disconnect")
	}
	if len(entered) != 0 {
		t.Fatal("PreDown was permitted after revocation")
	}
}

// All processes in this test are copies of this test binary. No shell is
// used and no command string is read from a profile or the environment.
func TestHookProcessFixture(t *testing.T) {
	a := os.Args
	if len(a) < 4 || a[len(a)-3] != "--fixture-tungsten-job" {
		return
	}
	mode, marker := a[len(a)-2], a[len(a)-1]
	switch mode {
	case "ok":
		return
	case "fail":
		os.Exit(3)
	case "wait":
		time.Sleep(12 * time.Second)
	case "parent":
		same, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(same, "-test.run=^TestHookProcessFixture$", "--", "--fixture-tungsten-job", "wait", marker)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(marker, []byte(strconv.Itoa(cmd.Process.Pid)), 0600); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
	default:
		t.Fatal("invalid fixture")
	}
}

func TestHookJobCancellation(t *testing.T) {
	same, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "fixture.pid")
	run := func(ctx context.Context, mode string) error {
		args := fmt.Sprintf(`"%s" -test.run=^TestHookProcessFixture$ -- --fixture-tungsten-job %s "%s"`, same, mode, marker)
		return runHookProcess(ctx, dir, same, args)
	}
	if err := run(context.Background(), "ok"); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), "fail"); err == nil {
		t.Fatal("nonzero exit ignored")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- run(ctx, "parent") }()
	var child windows.Handle
	for child == 0 {
		data, _ := os.ReadFile(marker)
		if pid, e := strconv.ParseUint(string(data), 10, 32); e == nil && pid > 0 {
			child, err = windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		select {
		case e := <-result:
			t.Fatal("fixture did not start", e)
		case <-time.After(10 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal("fixture timeout")
		}
	}
	defer windows.CloseHandle(child)
	if status, err := windows.WaitForSingleObject(child, 0); err != nil || status != uint32(windows.WAIT_TIMEOUT) {
		t.Fatal("child was not alive before cancellation", status, err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("missed cancellation", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("did not return after cancel")
	}
	if status, err := windows.WaitForSingleObject(child, 3000); err != nil || status != windows.WAIT_OBJECT_0 {
		t.Fatal("child survived cancellation", status, err)
	}
	if err := run(ctx, "ok"); !errors.Is(err, context.Canceled) {
		t.Fatal("started a cancelled job")
	}
}
