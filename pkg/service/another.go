package service

import (
	"fmt"
	"os"

	"github.com/ysmood-org/tm/pkg/proto"
)

// What another machine asks of the login service here, it asks the home's
// server, which is the process that runs this. Nobody is at a terminal to answer
// a question (see Ask), and the server has to live to answer: the service it may
// have been started by isn't restarted, as install would.

// StateForAnother says how the service stands.
func (s *Service) StateForAnother() (proto.ServiceState, error) {
	if err := s.supported(); err != nil {
		return proto.ServiceState{}, err
	}

	st, err := s.Status()
	if err != nil {
		return proto.ServiceState{}, err
	}

	return proto.ServiceState{
		Installed: st.Installed,
		OutOfDate: st.Installed && !st.upToDate(),
		LingerOff: st.LingerOff,
	}, nil
}

// upToDate reports whether installing the service would change nothing.
func (st State) upToDate() bool { return st.Installed && st.Current && st.Loaded }

// InstallForAnother installs the service, or brings one that is out of date up to
// date. It turns lingering on first where it is off, as far as that takes nobody
// to ask, or with password, the user's, for sudo. Where that isn't enough it says
// so (see proto.ServiceInstalled), and installs the service all the same when it
// can do without.
func (s *Service) InstallForAnother(password string) (proto.ServiceInstalled, error) {
	// A server outlives a tm that is moved, or removed, but a service that starts
	// that one is of no use.
	if _, err := os.Stat(s.Exe); err != nil {
		return proto.ServiceInstalled{}, fmt.Errorf("the tm its server was started from is gone: %w", err)
	}

	out, lingers, err := s.lingerForAnother(password)
	if err != nil || out.Waits != "" {
		return out, err
	}

	st, err := s.Status()
	if err != nil {
		return out, err
	}

	out.StartsAt, out.LingerOff = s.startsAt(), st.LingerOff
	if lingers {
		out.StartsAt, out.LingerOff = proto.AtBoot, false
	}

	switch {
	case st.upToDate():
		out.Already = !lingers
	case st.PID == os.Getpid():
		// The service runs this very process, from the same tm and with the same
		// environment as the one written now.
		err = s.rewrite()
	default:
		err = s.Install()
	}

	return out, err
}
