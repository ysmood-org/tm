package server

import (
	"log"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
)

// Settings: what /configure sets about this machine's tm, and /remote-configure about
// that of the machines whose namespaces are connected, which it asks as
// /remote-upgrade does (see upgrade.go). It gives a machine let into a
// namespace nothing it couldn't take: it has shells here, as the user, and
// could run tm config in one.
//
// The server is the one that writes them, checks what can only be checked here,
// and goes by them from then on, with no restart. A session's worker, which is
// a process of its own, reads those that are about it from the home (see
// worker.keepLimit).

// configTimeout bounds checking a value, shorter than remoteTimeout, so a
// machine that asked is told how it went.
const configTimeout = 8 * time.Second

// checks is what only this machine can say of a setting's new value, by the
// setting's name.
var checks = map[string]func(value string) error{
	settings.Relay: checkRelays,
}

// Config is how this machine's tm is set.
func (s *Server) Config() []proto.Setting {
	s.mu.Lock()
	set := s.settings
	s.mu.Unlock()

	out := make([]proto.Setting, 0, len(settings.All))

	for _, it := range settings.All {
		out = append(out, proto.Setting{
			Name: it.Name, Value: set.Get(it.Name), Default: it.Default, Usage: it.Usage,
		})
	}

	return out
}

// Configure sets setting name to value, as a user writes it, and goes by it
// from now on. A value that is wrong, or can't work here, changes nothing.
func (s *Server) Configure(name, value string) (proto.Configured, error) {
	it, err := settings.Find(name)
	if err != nil {
		return proto.Configured{}, err
	}

	if value, err = it.Parse(value); err != nil {
		return proto.Configured{}, err
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	// As the file has them: an editor may have changed it since. One that can't
	// be read isn't written over.
	set, err := s.core.st.Settings()
	if err != nil {
		return proto.Configured{}, err
	}

	out := proto.Configured{From: set.Get(name), To: value}

	if check := checks[name]; check != nil && value != "" && out.From != value {
		if err := check(value); err != nil {
			return proto.Configured{}, err
		}
	}

	set = set.With(name, value)

	if out.From != value {
		if err := s.core.st.SaveSettings(set); err != nil {
			return proto.Configured{}, err
		}

		log.Printf("setting %s changed", name) // not to what: a URL may hold a password
	}

	s.goBy(set)

	return out, nil
}

// goBy has the server go by the settings set from now on.
func (s *Server) goBy(set settings.Values) {
	s.mu.Lock()

	s.settings = set
	s.idleAfter = set.IdleTimeout()

	for _, sh := range s.shares {
		s.useRelay(sh, set.Relay())
	}
	s.mu.Unlock()

	// Where the shared namespaces are reached may be what changed.
	s.broadcast(proto.Event{Kind: proto.EventNamespaces})
}
