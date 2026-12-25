package client

import (
	"errors"

	"github.com/ysmood-org/tm/pkg/proto"
)

// This file is what the menu's remote-install, of /service, and `tm service
// install --on` make of what a machine answers.

// Far reports whether the machine at the end of path via is reached through others,
// which would read a password sent to it: it has to be connected here itself first
// (see PassHere).
func Far(via []string) bool { return len(via) > 1 }

// PassHere is the request that has this machine connect the namespace path via ends
// with itself, and the namespace.
func (r *Reach) PassHere(via []string) (proto.Pass, ReachSource, bool) {
	src, ok := r.Source(via[len(via)-1])
	if !ok {
		return proto.Pass{}, src, false
	}

	return PassOf(src, r.Machines[0]), src, true
}

// WithPassword is what a machine that answered first came to once it was asked
// again with a password, which it answered then, or failed to with err: what it
// had installed stays installed.
func WithPassword(first, then proto.ServiceInstalled, err error) (proto.ServiceInstalled, error) {
	switch {
	case err == nil:
		then.Already = then.Already && first.Already

		return then, nil
	case first.Waits != "":
		return first, err
	}

	first.Refused = err.Error()

	return first, nil
}

// DescribeService says what the service of the machine at the end of path via
// does, installed as in says, or fails with why it isn't.
func DescribeService(in proto.ServiceInstalled, via []string) (string, error) {
	how := "run loginctl enable-linger " + in.User + " there"

	if in.Sudo {
		how = "run sudo loginctl enable-linger " + in.User + " there"

		if Far(via) {
			how += ", as its password is only asked for once it is connected here itself"
		}
	}

	switch {
	case in.Waits != "":
		return "", errors.New(in.Waits + " To start it, and keep it running from boot, " + how)
	case in.LingerOff:
		said := "its server starts at login, and stops at logout: to have it run from boot, " + how
		if in.Refused != "" {
			said += " (" + in.Refused + ")"
		}

		return said, nil
	}

	return "its server starts at " + in.StartsAt, nil
}
