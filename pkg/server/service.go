package server

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/launch"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/service"
)

// The login service, for another machine: /service's remote-install there has
// this machine's tm start at login, as /service's install does here (see package
// service). It gives a machine let into a namespace nothing it couldn't take: it
// has shells here, as the user, and could run tm service install in one. Sudo
// here still takes the user's password, which they type there, and which only a
// machine that has a namespace of this one connected itself can send (see passOn).

// LoginService is this home's login service, as another machine has it looked at
// and installed (see service.Service).
type LoginService interface {
	StateForAnother() (proto.ServiceState, error)
	InstallForAnother(password string) (proto.ServiceInstalled, error)
}

// serviceTimeout bounds installing the service: it takes several commands of the
// service manager and sudo, each of which may be slow to answer.
const serviceTimeout = 2 * time.Minute

var (
	// errNoService is asked of a server that has no service to install.
	errNoService = errors.New("tm there can't install a login service")
	// errPasswordFar refuses to send a password through a machine it isn't for.
	errPasswordFar = errors.New("a password is only sent to a machine connected here itself")
)

// loginService describes the login service of home p, which runs exe, the tm this
// server runs from, with this server's environment.
func loginService(p config.Paths, exe string) func() (LoginService, error) {
	return func() (LoginService, error) {
		return service.New(launch.Linked(filepath.Base(exe), exe), p, os.Environ())
	}
}

// ServiceState says how this home's login service stands.
func (s *Server) ServiceState() (proto.ServiceState, error) {
	if s.service == nil {
		return proto.ServiceState{}, errNoService
	}

	svc, err := s.service()
	if err != nil {
		return proto.ServiceState{}, err
	}

	return svc.StateForAnother()
}

// InstallService installs this home's login service, or brings it up to date.
// password is the user's, for sudo, or empty.
func (s *Server) InstallService(password string) (proto.ServiceInstalled, error) {
	if s.service == nil {
		return proto.ServiceInstalled{}, errNoService
	}

	svc, err := s.service()
	if err != nil {
		return proto.ServiceInstalled{}, err
	}

	s.serviceMu.Lock()
	defer s.serviceMu.Unlock()

	in, err := svc.InstallForAnother(password)
	if err == nil && !in.Already && in.Waits == "" {
		log.Printf("installed the login service")
	}

	return in, err
}
