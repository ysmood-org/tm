//go:build unix

package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
)

// setting is how setting name is set on the machine at the end of path via.
func (e *shareEnv) setting(name string, via ...string) string {
	e.Helper()

	list, err := e.c.Config(via)
	e.E(err)

	for _, s := range list {
		if s.Name == name {
			return s.Value
		}
	}

	e.Fatalf("no setting %s", name)

	return ""
}

// idle is how long e's server has a namespace stay connected unused.
func (e *shareEnv) idle() time.Duration {
	e.srv.mu.Lock()
	defer e.srv.mu.Unlock()

	return e.srv.idleAfter
}

// What is set holds from then on, and after the server was started anew. A
// value that is wrong changes nothing, and what the file holds besides stays.
func TestConfigure(t *testing.T) {
	e := setupShare(t)
	file := e.st.Paths().SettingsFile()

	list, err := e.c.Config(nil)
	e.E(err)
	e.Len(list, len(settings.All))

	for _, s := range list {
		e.Eq(s.Value, "")
		e.Neq(s.Default, "")
		e.Neq(s.Usage, "")
	}

	done, err := e.c.Configure(nil, settings.IdleTimeout, "120m")
	e.E(err)
	e.Eq(done, proto.Configured{From: "", To: "2h"})
	e.Eq(e.idle(), 2*time.Hour)

	done, err = e.c.Configure(nil, settings.IdleTimeout, "2h")
	e.E(err)
	e.Eq(done, proto.Configured{From: "2h", To: "2h"})

	_, err = e.c.Configure(nil, settings.IdleTimeout, "soon")
	e.Has(err.Error(), "idle-timeout takes a duration")

	_, err = e.c.Configure(nil, "colour", "red")
	e.Has(err.Error(), `no setting "colour": there is history-limit, `)

	info, err := os.Stat(file)
	e.E(err)
	e.Eq(info.Mode().Perm(), os.FileMode(0o600))

	e.restart()
	e.Eq(e.setting(settings.IdleTimeout), "2h")
	e.Eq(e.idle(), 2*time.Hour)

	// A newer tm's setting is none here, and is still there for it.
	e.E(os.WriteFile(file, []byte(`{"idle-timeout": "2h", "newer": "x"}`), 0o600))

	_, err = e.c.Configure(nil, settings.IdleTimeout, settings.Unset)
	e.E(err)
	e.Eq(e.idle(), 5*time.Minute)

	set, err := e.st.Settings()
	e.E(err)
	e.Eq(set, settings.Values{"newer": "x"})

	// What an editor broke isn't written over, and the server starts all the same.
	e.E(os.WriteFile(file, []byte(`{"idle-timeout": `), 0o600))

	_, err = e.c.Configure(nil, settings.IdleTimeout, "1h")
	e.Has(err.Error(), filepath.Base(file))

	e.restart()
	e.Eq(e.idle(), 5*time.Minute)
}

// A machine sets the settings of another through a namespace it connected from
// it, and of one further on through the machines between, and of no other.
func TestConfigureMachine(t *testing.T) {
	x := setupShare(t)
	w, y := x.second(t), x.second(t)

	hub := x.shares("hub", w)
	yard := y.shares("yard", x)

	done, err := w.c.Configure([]string{hub.ID}, settings.IdleTimeout, "1h")
	w.E(err)
	w.Eq(done, proto.Configured{To: "1h"})
	w.Eq(w.setting(settings.IdleTimeout, hub.ID), "1h")
	w.Eq(x.idle(), time.Hour)
	w.Eq(w.idle(), 5*time.Minute)
	w.Eq(y.idle(), 5*time.Minute)

	_, err = w.c.Configure([]string{hub.ID, yard.ID}, settings.IdleTimeout, "3h")
	w.E(err)
	w.Eq(y.idle(), 3*time.Hour)
	w.Eq(x.idle(), time.Hour)

	// What is wrong with a value is said by the machine it is for.
	_, err = w.c.Configure([]string{hub.ID}, settings.Relay, "http://127.0.0.1:1/none")
	w.Has(err.Error(), "the relay list can't be used there: ")
	w.Eq(w.setting(settings.Relay, hub.ID), "")
}
