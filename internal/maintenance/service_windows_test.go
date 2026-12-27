package maintenance

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows/svc"
)

type fakeService struct {
	state                        svc.State
	stopDelay                    time.Duration
	stopAt                       time.Time
	queryFailures, stops, starts int
	startErr                     error
}

func (s *fakeService) Query() (svc.Status, error) {
	if s.state == svc.StopPending {
		if s.queryFailures > 0 {
			s.queryFailures--
			return svc.Status{}, errors.New("temporary query failure")
		}
		if !time.Now().Before(s.stopAt) {
			s.state = svc.Stopped
		}
	}
	return svc.Status{State: s.state}, nil
}

func (s *fakeService) Start(...string) error {
	s.starts++
	if s.state != svc.Stopped {
		return errors.New("start before stop completed")
	}
	if s.startErr != nil {
		return s.startErr
	}
	s.state = svc.Running
	return nil
}

func (s *fakeService) Control(cmd svc.Cmd) (svc.Status, error) {
	if cmd != svc.Stop {
		return svc.Status{}, errors.New("unexpected control")
	}
	s.stops++
	s.state = svc.StopPending
	s.stopAt = time.Now().Add(s.stopDelay)
	return svc.Status{State: s.state}, nil
}

func TestStopForMaintenance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &fakeService{state: svc.Running, stopDelay: time.Second, queryFailures: 2}
		if err := stopForMaintenance(s); err != nil || s.state != svc.Stopped || s.stops != 1 || s.starts != 0 {
			t.Fatalf("transient poll failure interrupted stop: %+v, %v", s, err)
		}

		// The stop completes after the deadline, during recovery.
		s = &fakeService{state: svc.Running, stopDelay: 61 * time.Second}
		err := stopForMaintenance(s)
		if err == nil || errors.Is(err, ErrRecovery) || s.state != svc.Running || s.starts != 1 || s.stops != 1 {
			t.Fatalf("failed to restore after timeout: %+v, %v", s, err)
		}

		s.startErr = errors.New("start failed")
		if err := stopForMaintenance(s); !errors.Is(err, ErrRecovery) || !errors.Is(err, s.startErr) {
			t.Fatalf("missing recovery failure: %v", err)
		}
	})
}
