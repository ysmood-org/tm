//go:build unix

package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
	"github.com/ysmood-org/tm/pkg/transport/transporttest"
)

const (
	cliConfig = "config"
	cliSet    = "set"
	cliRemote = "--remote"
	relaySet  = settings.Relay
	idleSet   = settings.IdleTimeout
	// namedRemote is what a command says of namespaces named without --remote.
	namedRemote = "namespaces are named with --remote"
)

// `tm config` lists how this machine's tm is set and sets it, and says what is
// wrong with what was asked with status 2.
func TestConfigCommand(t *testing.T) {
	e := setupTM(t)

	out := e.tmRun(cliConfig)
	e.Has(out, "SETTING")
	e.Has(out, "5m (default)")
	e.Eq(e.tmRun(cliConfig, cliList), out)

	e.Eq(e.tmRun(cliConfig, cliSet, idleSet, "120m"), "set idle-timeout to 2h\n")
	e.Eq(e.tmRun(cliConfig, cliSet, idleSet, "2h"), "idle-timeout was 2h already\n")

	var list []proto.Setting

	e.E(json.Unmarshal([]byte(e.tmRun(cliConfig, cliList, cliJSON)), &list))
	e.Eq(list[1].Name, idleSet)
	e.Eq(list[1].Value, "2h")
	e.Eq(list[1].Default, "5m")

	e.Eq(e.tmRun(cliConfig, cliSet, idleSet, "default"), "set idle-timeout to default\n")

	for _, c := range []struct {
		args []string
		code int
		says string
	}{
		{[]string{cliConfig, cliSet, "colour", "red"}, 2, `no setting "colour": there is history-limit, `},
		{[]string{cliConfig, cliSet, "history-limit", "9"}, 2, "history-limit takes a size"},
		{[]string{cliConfig, cliSet, relaySet}, 2, "takes <setting> <value>"},
		{[]string{cliConfig, cliSet, relaySet, "default", xbox}, 2, namedRemote},
		{[]string{cliConfig, cliList, xbox}, 2, namedRemote},
		{[]string{cliConfig, cliSet, relaySet, "http://127.0.0.1:1/none"}, 1, "the relay list can't be used there"},
		{[]string{cliConfig, cliSet, cliRemote, relaySet, "default"}, 1, "no namespace of another machine is connected"},
	} {
		said, code := e.tmFails(c.args...)
		e.Desc("%q: %s", c.args, said).Eq(code, c.code)
		e.Has(said, c.says)
	}
}

// `tm config set --remote` sets a setting on the machines of the connected
// namespaces, as /remote-configure does. With relays set there, the machine is
// reached through them, with nothing set on this one, and once they are unset
// through the default ones again.
func TestRemoteConfig(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w := x.otherHome()
	w.useRelay(opt)

	named(map[string]*tmEnv{wbox: w, xbox: x})

	x.spawn("xxx")
	w.connects(x)

	own := transporttest.Relay(t)

	out := w.tmRun(cliConfig, cliSet, cliRemote, relaySet, own)
	w.Has(out, xbox+" @ ")
	w.Has(out, ": set relay to "+own)
	w.Has(w.tmRun(cliConfig, cliSet, cliRemote, relaySet, own, xbox), ": relay was "+own+" already")

	// x's own say so, and w's are as they were.
	w.Has(x.tmRun(cliConfig), own)
	w.False(strings.Contains(w.tmRun(cliConfig), own))

	var rows []struct {
		Machine  string
		Settings []proto.Setting
	}

	w.E(json.Unmarshal([]byte(w.tmRun(cliConfig, cliList, cliRemote, cliJSON)), &rows))
	w.Len(rows, 1)
	w.Has(rows[0].Machine, xbox+" @ ")
	w.Eq(rows[0].Settings[2].Value, own)
	w.Has(w.tmRun(cliConfig, cliList, cliRemote, xbox), own)

	// The sharing side says both relays, and the session is used as ever.
	w.Has(x.tmRun(cliNamespace, "inspect", xbox), ", or else ")
	w.Has(w.tmRun(cliSession, cliList, cliNS, xbox), "xxx")

	said, code := w.tmFails(cliConfig, cliSet, cliRemote, relaySet, "http://127.0.0.1:1/none")
	w.Eq(code, 1)
	w.Has(said, "not set: the relay list can't be used there")
	w.Has(said, "tm config set: 1 not set")

	said, code = w.tmFails(cliConfig, cliSet, cliRemote, relaySet, "default", wbox)
	w.Eq(code, 2)
	w.Has(said, "is this machine's: plain tm config set sets this one's")

	// And back, from the menu.
	tm := w.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/remote-config" + keyEnter)
	tm.mustFrom(mark, "Set on the connected machines:")
	tm.write("relay" + keyEnter)
	tm.mustFrom(mark, "relay on the connected machines to:")
	tm.write("default" + keyEnter)
	tm.mustFromRemote(mark, "[tm set relay on ")
	tm.mustScreen("set relay on 1 machine")

	// Its session is there to use, whichever way it is reached now.
	tm.write(keyCtrlG)
	tm.mustFrom(mark, "Use namespace:")
	tm.write(xbox + keyEnter)
	tm.mustScreen("xxx")
	tm.write("xxx" + keyEnter)
	tm.mustFromRemote(mark, enteredMsg)

	mark = tm.mark()
	tm.write(keyMenu)
	tm.mustFrom(mark, sessionHint)
	tm.write("/exit" + keyEnter)
	tm.waitExit()

	w.False(strings.Contains(x.tmRun(cliConfig), own))
}
