package maintenance

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"tungsten/internal/instance"
	"tungsten/internal/ipc"
)

func serviceStartType() uint32 {
	// Installation still starts the dev service for the current session.
	if instance.Dev {
		return mgr.StartManual
	}
	return mgr.StartAutomatic
}

func checkService(s *mgr.Service, app, data, sid string) (bool, error) {
	cfg, e := s.Config()
	if e != nil {
		return false, e
	}
	expected := windows.ComposeCommandLine([]string{filepath.Join(app, instance.ServiceExe), "--owner", sid, "--data", data})
	if !strings.EqualFold(cfg.BinaryPathName, expected) || !strings.EqualFold(cfg.ServiceStartName, "LocalSystem") ||
		cfg.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS || cfg.StartType != serviceStartType() {
		return false, ErrUnsafe
	}
	deps, e := s.ListDependentServices(svc.AnyActivity)
	if e != nil || len(deps) > 0 {
		return false, ErrUnsafe
	}
	info, e := s.Query()
	if e != nil || info.State != svc.Stopped && info.State != svc.Running {
		return false, errors.New("service is busy")
	}
	return info.State == svc.Running, nil
}
func createService(m *mgr.Mgr, app, data, sid string) (*mgr.Service, error) {
	return m.CreateService(ipc.ServiceName, filepath.Join(app, instance.ServiceExe),
		mgr.Config{StartType: serviceStartType(), DisplayName: instance.Name, Description: instance.Name + " network service", ErrorControl: mgr.ErrorNormal},
		"--owner", sid, "--data", data)
}
func setServiceACL(s *mgr.Service, sid string) error {
	sd, e := windows.SecurityDescriptorFromString("D:P(A;;0xF01FF;;;SY)(A;;0xF01FF;;;BA)(A;;0x4;;;" + sid + ")")
	if e != nil {
		return e
	}
	acl, _, e := sd.DACL()
	if e != nil {
		return e
	}
	return windows.SetSecurityInfo(s.Handle, windows.SE_SERVICE, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

type serviceController interface {
	Query() (svc.Status, error)
	Start(...string) error
	Control(svc.Cmd) (svc.Status, error)
}

func changeStatus(s serviceController, target svc.State) error {
	requested := false
	end := time.Now().Add(time.Minute)
	for time.Now().Before(end) {
		st, err := s.Query()
		switch {
		case err != nil:
			// A failed poll does not cancel an accepted stop or start.
			if !requested && target == svc.Stopped {
				return err
			}
		case st.State == target:
			return nil
		case target == svc.Running && st.State == svc.Stopped:
			if requested {
				return errors.New("service startup failed")
			}
			if err = s.Start(); err != nil {
				return err
			}
			requested = true
		case target == svc.Stopped && st.State == svc.Running && !requested:
			if _, err = s.Control(svc.Stop); err != nil {
				return err
			}
			requested = true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("service timeout")
}

// Only for a previously running service. A timed-out stop may still complete
// after the operation has failed, before the file rollback is registered.
func stopForMaintenance(s serviceController) error {
	err := changeStatus(s, svc.Stopped)
	if err != nil {
		if restoreErr := changeStatus(s, svc.Running); restoreErr != nil {
			return errors.Join(err, ErrRecovery, restoreErr)
		}
	}
	return err
}
