package server

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/upgrade"
)

// Upgrading from another machine: /remote-upgrade there has this machine
// install tm's latest release over the tm its server runs from, as
// /self-upgrade does here, and restart the server from it. The request names
// nothing — not the release, nor where it comes from — so it gives a machine
// let into a namespace nothing it couldn't take: it has shells here, as the
// user, and could run /self-upgrade in one. The sessions keep running across
// the restart, and whatever is attached reconnects.

// Upgrader installs tm's latest release over the binary the server runs from
// (see package upgrade).
type Upgrader interface {
	// Upgrade installs the latest release, returning the version this tm was
	// and is now: the same one when it was the latest already.
	Upgrade(ctx context.Context) (from, to string, err error)
}

// upgradeTimeout bounds finding, downloading and installing a release.
const upgradeTimeout = 4 * time.Minute

var (
	// errNoUpgrader is an upgrade asked of a server that has nothing to upgrade
	// with.
	errNoUpgrader = errors.New("tm there can't upgrade itself")
	// errDevBuild stands in for upgrade.ErrDevBuild, which is worded for the
	// machine it is about: this is read on another.
	errDevBuild = errors.New("tm there isn't a release build: upgrade it the way it was built")
)

// Upgrade installs tm's latest release over the binary this server runs from,
// and returns the release it was and is now. One at a time: whoever asks while
// a release is being installed, or after one was and before the server
// restarted from it, is told what that came to.
func (s *Server) Upgrade() (proto.Upgraded, error) {
	s.upgradeMu.Lock()
	defer s.upgradeMu.Unlock()

	if s.upgraded != nil {
		return *s.upgraded, nil
	}

	if s.upgrader == nil {
		return proto.Upgraded{}, errNoUpgrader
	}

	ctx, cancel := context.WithTimeout(context.Background(), upgradeTimeout)
	defer cancel()

	from, to, err := s.upgrader.Upgrade(ctx)

	switch {
	case errors.Is(err, upgrade.ErrDevBuild):
		return proto.Upgraded{}, errDevBuild
	case err != nil:
		return proto.Upgraded{}, err
	}

	up := proto.Upgraded{From: from, To: to}

	if to != from {
		log.Printf("upgraded tm from %s to %s", from, to)

		s.upgraded = &up
	}

	return up, nil
}

// upgradeSelf answers a request to upgrade this machine's tm: with a newer
// release installed, the server restarts from it once the answer is out (see
// errRestart).
func (s *Server) upgradeSelf() (any, error) {
	up, err := s.Upgrade()
	if err != nil {
		return nil, err
	}

	if up.To != up.From {
		return up, errRestart
	}

	return up, nil
}

// passTimeout bounds request op passed on to a machine that passes it on rest
// more times: an upgrade takes as long as its download, and installing the
// service as long as the service manager does.
func passTimeout(op string, rest int) time.Duration {
	switch op {
	case proto.OpServerUpgrade:
		return upgradeTimeout + hopTimeout(rest)
	case proto.OpServiceInstall:
		return serviceTimeout + hopTimeout(rest)
	default:
		return hopTimeout(rest)
	}
}
