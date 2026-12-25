//go:build unix

package server

import (
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
)

// The user of the machines of these tests, and their password.
const (
	bob    = "bob"
	secret = "secret"
)

// fakeLogin stands in for a login service, whose sudo takes password, and counts
// how often it was asked to install it.
type fakeLogin struct {
	state    proto.ServiceState
	password string
	asked    []string
}

func (f *fakeLogin) StateForAnother() (proto.ServiceState, error) { return f.state, nil }

func (f *fakeLogin) InstallForAnother(password string) (proto.ServiceInstalled, error) {
	f.asked = append(f.asked, password)
	in := proto.ServiceInstalled{StartsAt: proto.AtLogin, LingerOff: true, User: bob, Sudo: true}

	switch password {
	case f.password:
		in = proto.ServiceInstalled{StartsAt: proto.AtBoot, User: bob}
	case "":
	default:
		in.Refused = "Sorry, try again."
	}

	f.state = proto.ServiceState{Installed: true, LingerOff: in.LingerOff}

	return in, nil
}

// A machine has another say how its login service stands and install it, through
// a namespace it connected from it, and one further on through the machines
// between. A password goes to the first alone: a machine between would read it.
func TestInstallService(t *testing.T) {
	x := setupShare(t)
	w, y := x.second(t), x.second(t)

	hub := x.shares("hub", w)
	yard := y.shares("yard", x)

	near, far := []string{hub.ID}, []string{hub.ID, yard.ID}

	_, err := w.c.ServiceState(near)
	w.Has(err.Error(), "tm there can't install a login service")
	_, err = w.c.InstallService(near, "")
	w.Has(err.Error(), "tm there can't install a login service")

	onX, onY := &fakeLogin{password: secret}, &fakeLogin{password: secret}
	x.srv.service = func() (LoginService, error) { return onX, nil }
	y.srv.service = func() (LoginService, error) { return onY, nil }

	for _, via := range [][]string{near, far} {
		st, err := w.c.ServiceState(via)
		w.E(err)
		w.Eq(st, proto.ServiceState{})

		in, err := w.c.InstallService(via, "")
		w.E(err)
		w.True(in.Sudo)

		st, err = w.c.ServiceState(via)
		w.E(err)
		w.Eq(st, proto.ServiceState{Installed: true, LingerOff: true})
	}

	in, err := w.c.InstallService(near, "wrong")
	w.E(err)
	w.Eq(in.Refused, "Sorry, try again.")

	in, err = w.c.InstallService(near, secret)
	w.E(err)
	w.Eq(in, proto.ServiceInstalled{StartsAt: proto.AtBoot, User: bob})

	_, err = w.c.InstallService(far, secret)
	w.Has(err.Error(), "a password is only sent to a machine connected here itself")

	w.Eq(onX.asked, []string{"", "wrong", secret})
	w.Eq(onY.asked, []string{""})

	// The service manager and sudo may take longer than a request is given
	// otherwise.
	w.Eq(passTimeout(proto.OpServiceInstall, 1), serviceTimeout+hopTimeout(1))
}
