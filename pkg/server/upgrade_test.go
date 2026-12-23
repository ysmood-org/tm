//go:build unix

package server

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/upgrade"
)

// The releases the fake upgrades go between.
const (
	relOld = "v1.0.0"
	relNew = "v1.1.0"
)

// fakeUpgrader stands in for installing a release: it reports going from
// version from to to, or failing with err, and counts how often it was asked.
type fakeUpgrader struct {
	from, to string
	err      error
	calls    atomic.Int32
}

func (f *fakeUpgrader) Upgrade(context.Context) (string, string, error) {
	f.calls.Add(1)

	return f.from, f.to, f.err
}

// upgradesWith has e's server install releases with u. The server reads what
// it installs with under upgradeMu, and a request it has answered may still be
// on its way out of there when the test goes on.
func (e *shareEnv) upgradesWith(u Upgrader) {
	e.srv.upgradeMu.Lock()
	defer e.srv.upgradeMu.Unlock()

	e.srv.upgrader = u
}

// A machine has another upgrade its tm through a namespace it connected from
// it, and one further on through the machines between: that machine installs
// the latest release and restarts its server from it, and no other does. One
// on the latest release already is left running.
func TestUpgradeMachine(t *testing.T) {
	x := setupShare(t)
	w, y := x.second(t), x.second(t)

	hub := x.shares("hub", w)
	yard := y.shares("yard", x)

	// A server with nothing to upgrade with says so, and one that isn't a
	// release, in words for the machine that asked.
	_, err := w.c.UpgradeMachine([]string{hub.ID})
	w.Has(err.Error(), "tm there can't upgrade itself")

	x.upgradesWith(&fakeUpgrader{err: upgrade.ErrDevBuild})

	_, err = w.c.UpgradeMachine([]string{hub.ID})
	w.Has(err.Error(), "tm there isn't a release build")

	x.upgradesWith(&fakeUpgrader{err: errors.New("download v1.1.0: no route")})

	_, err = w.c.UpgradeMachine([]string{hub.ID})
	w.Has(err.Error(), "no route")
	w.False(x.srv.Restarting())

	// On the latest release already: nothing restarts.
	latest := &fakeUpgrader{from: relNew, to: relNew}
	x.upgradesWith(latest)

	up, err := w.c.UpgradeMachine([]string{hub.ID})
	w.E(err)
	w.Eq(up, proto.Upgraded{From: relNew, To: relNew})
	w.False(x.srv.Restarting())

	// Two machines away: y upgrades and restarts, x and w don't.
	far := &fakeUpgrader{from: relOld, to: relNew}
	y.upgradesWith(far)

	up, err = w.c.UpgradeMachine([]string{hub.ID, yard.ID})
	w.E(err)
	w.Eq(up, proto.Upgraded{From: relOld, To: relNew})
	w.Eq(int(far.calls.Load()), 1)
	w.Eq(int(latest.calls.Load()), 1)

	y.eventually("y's server restarts", y.srv.Restarting)
	w.False(x.srv.Restarting())
	w.False(w.srv.Restarting())

	// A path goes through what is connected.
	_, err = w.c.UpgradeMachine([]string{yard.ID})
	w.Has(err.Error(), "isn't connected there")
}

// Asked by several at once, a machine installs a release once, tells each of
// them what that came to, and restarts.
func TestUpgradeMachineOnce(t *testing.T) {
	x := setupShare(t)

	up := &fakeUpgrader{from: relOld, to: relNew}
	x.upgradesWith(up)

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			got, err := x.srv.Upgrade()
			x.E(err)
			x.Eq(got, proto.Upgraded{From: relOld, To: relNew})
		})
	}

	wg.Wait()
	x.Eq(int(up.calls.Load()), 1)

	// This machine's own client is answered, then the server restarts.
	got, err := x.c.UpgradeMachine(nil)
	x.E(err)
	x.Eq(got, proto.Upgraded{From: relOld, To: relNew})
	x.eventually("the server restarts", x.srv.Restarting)
}
