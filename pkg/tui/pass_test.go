package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// keySpaceMsg is the space bar, and keyBackspaceMsg the key that deletes a
// character of the filter.
var (
	keySpaceMsg     = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	keyBackspaceMsg = tea.KeyPressMsg{Code: tea.KeyBackspace}
	keyEscMsg       = tea.KeyPressMsg{Code: tea.KeyEscape}
)

// The namespaces of the machines the tests pass between, and their hosts.
const (
	nsYard  = "yard"
	nsQuay  = "quay"
	nsVault = "vault"
	hostY   = "ybox"
	hostQ   = "qbox"
	hostV   = "vbox"
)

// far is namespace name on host as a machine that has it connected tells of
// it, in state there.
func far(name, host, state string) proto.Namespace {
	return proto.Namespace{ID: name, Name: name, State: state, Remote: &proto.Remote{Host: host}}
}

// reach is the machines a /pass-namespaces can ask, by the path to each —
// its namespaces joined with "/", "" for this machine — and what it asked.
type reach struct {
	machines map[string]proto.Machine
	// asked is the paths asked, and passed the passes asked for; fail is why
	// passing a namespace fails, by its id.
	asked  []string
	passed []proto.Pass
	fail   map[string]string
}

// fleet is this machine with nsFar connected, on devbox, which has connected
// yard on ybox, a namespace it can't reach, and this machine's default one;
// ybox has connected quay on qbox, and devbox's namespace back.
func fleet() *reach {
	return &reach{fail: map[string]string{}, machines: map[string]proto.Machine{
		"": {ID: "me", Host: "laptop", Connected: []proto.Namespace{far(nsFar, devbox, "")}},
		nsFar: {ID: "mx", Host: devbox, Connected: []proto.Namespace{
			far(nsYard, hostY, ""), far(nsDefault, "laptop", ""), far(nsVault, hostV, "offline: unshared"),
		}},
		nsFar + "/" + nsYard: {ID: "my", Host: hostY, Connected: []proto.Namespace{
			far(nsQuay, hostQ, ""), far(nsFar, devbox, ""),
		}},
		nsFar + "/" + nsYard + "/" + nsQuay: {ID: "mq", Host: hostQ},
	}}
}

// passMenu is a menu of a machine with nsFar connected, whose
// /pass-namespaces asks the machines of r.
func passMenu(g got.G, t *testing.T, r *reach) Model {
	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))

	api := newAPI(st)
	api.machine = func(via []string) (proto.Machine, error) {
		path := strings.Join(via, "/")
		r.asked = append(r.asked, path)

		m, ok := r.machines[path]
		if !ok {
			return m, errors.New("machine " + path + " is offline")
		}

		return m, nil
	}
	api.pass = func(p proto.Pass) (bool, error) {
		r.passed = append(r.passed, p)

		if why := r.fail[p.ID]; why != "" {
			return false, errors.New(why)
		}

		return false, nil
	}

	return New(api)
}

// settle runs cmd and what the messages it brings start in turn, until
// nothing is left to wait for.
func settle(m Model, cmd tea.Cmd) Model {
	for queue := []tea.Cmd{cmd}; len(queue) > 0; {
		c := queue[0]
		queue = queue[1:]

		if c == nil {
			continue
		}

		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)

			continue
		}

		next, more := m.Update(msg)
		m = next.(Model)

		queue = append(queue, more)
	}

	return m
}

// passTo opens /pass-namespaces, waits for the machines to answer, and picks
// the machine called to.
func passTo(m Model, to string) Model {
	next, cmd := typeStr(m, "/pass").Update(keyEnterMsg)
	m = settle(next.(Model), cmd)

	return send(typeStr(m, to), keyEnterMsg)
}

// /pass-namespaces is between machines: it is listed once a namespace of
// another is connected.
func TestPassNeedsAnotherMachine(t *testing.T) {
	g := got.T(t)

	alone := New(newAPI(newStore(g, t)))
	g.False(slices.Contains(rows(alone), "/pass-namespaces"))
	g.True(slices.Contains(rows(passMenu(g, t, fleet())), "/pass-namespaces"))
}

// /pass-namespaces asks this machine what it has connected, then each of
// those machines, and theirs — but none twice, and none it was told is out of
// reach — behind a line that says how far it is and takes no key but esc. It
// then asks which machine is to connect: this one first, then the others as
// found, each called by the namespace it was reached by.
func TestPassWalk(t *testing.T) {
	g := got.T(t)
	r := fleet()

	next, cmd := typeStr(passMenu(g, t, r), "/pass").Update(keyEnterMsg)
	m := next.(Model)
	g.Eq(m.mode, modeProgress)

	view := ansi.Strip(m.View().Content)
	g.Has(view, "Asking the machines in reach what they have connected...")
	g.Has(view, "0 of 1")

	// The first answer brings one more machine to ask.
	m = send(m, cmd())
	g.Eq(m.mode, modeProgress)
	g.Has(ansi.Strip(m.View().Content), "["+strings.Repeat("#", barWidth/2)+strings.Repeat("-", barWidth/2)+"] 1 of 2")

	m = send(typeStr(m, "x"), keyEnterMsg) // no key but esc
	g.Eq(m.mode, modeProgress)

	r.asked = nil
	next, cmd = typeStr(passMenu(g, t, r), "/pass").Update(keyEnterMsg)
	m = settle(next.(Model), cmd)

	g.Eq(r.asked, []string{"", nsFar, nsFar + "/" + nsYard, nsFar + "/" + nsYard + "/" + nsQuay})
	g.Eq(m.mode, modePick)
	g.Eq(m.pickFor, pickPassTo)
	g.Eq(m.pick.input.Prompt, "Pass namespaces to: ")
	g.Eq(rows(m), []string{nsDefault, nsFar, nsYard, nsQuay})

	view = ansi.Strip(m.View().Content)
	g.Has(view, "this machine")
	g.Has(view, "@ through "+nsFar)
	g.Has(view, "@ through "+nsFar+" > "+nsYard)

	// Each machine is called by the namespace's name, never its hostname.
	for _, host := range []string{devbox, hostY, hostQ} {
		g.False(strings.Contains(view, host))
	}
}

// Namespaces of one name found on different machines, and the machines called
// by them, are told apart by the start of their ids.
func TestPassSameNames(t *testing.T) {
	g := got.T(t)
	r := fleet()

	// The machine of yard has connected another yard, on qbox.
	twin := far("beef0000", hostQ, "")
	twin.Name = nsYard

	y := r.machines[nsFar+"/"+nsYard]
	y.Connected = []proto.Namespace{twin}
	r.machines[nsFar+"/"+nsYard] = y
	r.machines[nsFar+"/"+nsYard+"/"+twin.ID] = proto.Machine{ID: "mt", Host: hostQ}

	next, cmd := typeStr(passMenu(g, t, r), "/pass").Update(keyEnterMsg)
	m := settle(next.(Model), cmd)

	first, second := nsYard+" (yard)", nsYard+" (beef)"
	g.Eq(rows(m), []string{nsDefault, nsFar, first, second})
	g.Has(ansi.Strip(m.View().Content), "@ through "+nsFar+" > "+first)

	m = send(m, keyEnterMsg)
	g.Eq(m.pick.input.Prompt, "Pass to "+nsDefault+": ")
	g.Eq(rows(m), []string{on(first), off(nsVault), on(second)})
}

// The machine of the namespace the menu is in comes first among those to
// pass to.
func TestPassToCurrentFirst(t *testing.T) {
	g := got.T(t)

	next, cmd := typeStr(passMenu(g, t, fleet()).WithNamespace(nsFar), "/pass").Update(keyEnterMsg)
	g.Eq(rows(settle(next.(Model), cmd)), []string{nsFar, nsDefault, nsYard, nsQuay})
}

// Esc gives up looking at what there is, and what a machine answers after
// that changes nothing.
func TestPassWalkGivenUp(t *testing.T) {
	g := got.T(t)

	next, cmd := typeStr(passMenu(g, t, fleet()), "/pass").Update(keyEnterMsg)
	m := send(next.(Model), keyEscMsg)
	g.Eq(m.mode, modePick)
	g.Eq(m.pickFor, pickMenu)

	m = settle(m, cmd)
	g.Eq(m.pickFor, pickMenu)

	// This machine failing to say what it has is said, over the menu.
	r := fleet()
	delete(r.machines, "")

	next, cmd = typeStr(passMenu(g, t, r), "/pass").Update(keyEnterMsg)
	m = settle(next.(Model), cmd)
	g.Eq(m.pickFor, pickMenu)
	g.Has(m.status, "offline")
}

// The machines are asked no further than MaxHops namespaces away.
func TestPassWalkDepth(t *testing.T) {
	g := got.T(t)

	r := &reach{machines: map[string]proto.Machine{
		"": {ID: "m0", Host: "h0", Connected: []proto.Namespace{far(nsFar, devbox, "")}},
	}}

	path := nsFar

	for i := 1; i <= proto.MaxHops+2; i++ {
		id := "n" + string(rune('0'+i))
		r.machines[path] = proto.Machine{ID: "m" + id, Host: "h" + id, Connected: []proto.Namespace{far(id, "h"+id, "")}}
		path += "/" + id
	}

	next, cmd := typeStr(passMenu(g, t, r), "/pass").Update(keyEnterMsg)
	m := settle(next.(Model), cmd)

	g.Len(r.asked, proto.MaxHops+1)
	g.Eq(strings.Count(r.asked[len(r.asked)-1], "/"), proto.MaxHops-1)
	g.Len(rows(m), proto.MaxHops+1)

	// What the last machine asked has connected can still be passed.
	m = send(m, keyEnterMsg)
	g.Len(rows(m), proto.MaxHops)
}

// To this machine: the namespaces found that it hasn't got are listed, all
// selected but what the machine that has it can't reach, and enter passes
// what is selected, each from the machine that has it, behind a line that
// says how far it is. Each namespace passed is said on a line that stays in
// the scrollback, and the header counts them.
func TestPassToThisMachine(t *testing.T) {
	g := got.T(t)
	r := fleet()

	m := passTo(passMenu(g, t, r), nsDefault)
	g.Eq(m.pickFor, pickPassNamespaces)
	g.Eq(m.pick.input.Prompt, "Pass to "+nsDefault+": ")
	g.Has(m.status, "space selects or deselects, tab starts a range")
	g.Eq(rows(m), []string{on(nsYard), off(nsVault), on(nsQuay)})

	view := ansi.Strip(m.View().Content)
	g.Has(view, "x offline")
	g.False(strings.Contains(view, hostY))
	g.False(strings.Contains(view, hostV))

	next, cmd := m.Update(keyEnterMsg)
	m = next.(Model)
	g.Eq(m.mode, modeProgress)

	view = ansi.Strip(m.View().Content)
	g.Has(view, "Passing 2 namespaces to "+nsDefault+"...")
	g.Has(view, "0 of 2")

	m = send(m, keyEscMsg) // a pass is waited out
	g.Eq(m.mode, modeProgress)

	m = settle(m, cmd)
	g.Eq(m.mode, modePick)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(r.passed, []proto.Pass{
		{ID: nsYard, Name: nsYard, Host: hostY, From: []string{nsFar}},
		{ID: nsQuay, Name: nsQuay, Host: hostQ, From: []string{nsFar, nsYard}},
	})
	g.Eq(m.status, "passed 2 namespaces to "+nsDefault+", 1 already connected there")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")),
		"[tm passed yard @ ybox to default]\n[tm passed quay @ qbox to default]")
}

// Esc in the list of namespaces goes back a step, to the machines, where
// another can be picked; from there it is the main menu, and the next
// /pass-namespaces looks at what there is anew.
func TestPassEscGoesBackAStep(t *testing.T) {
	g := got.T(t)
	r := fleet()

	m := passTo(passMenu(g, t, r), nsDefault)
	g.Eq(m.pickFor, pickPassNamespaces)

	m = send(m, keyEscMsg)
	g.Eq(m.mode, modePick)
	g.Eq(m.pickFor, pickPassTo)
	g.Eq(m.pick.input.Prompt, "Pass namespaces to: ")
	g.Eq(rows(m), []string{nsDefault, nsFar, nsYard, nsQuay})
	g.Eq(m.status, "")
	g.False(m.pick.multi)

	// Another machine, picked from there, is listed what it hasn't got.
	m = send(typeStr(m, nsYard), keyEnterMsg)
	g.Eq(m.pick.input.Prompt, "Pass to "+nsYard+": ")
	g.Eq(rows(m), []string{off(nsDefault), off(nsVault)})

	asked := len(r.asked)

	m = send(send(m, keyEscMsg), keyEscMsg)
	g.Eq(m.pickFor, pickMenu)
	g.Len(r.asked, asked)
	g.Len(r.passed, 0)

	next, cmd := typeStr(m, "/pass").Update(keyEnterMsg)
	g.Eq(next.(Model).mode, modeProgress)
	g.Eq(settle(next.(Model), cmd).pickFor, pickPassTo)
	g.Gt(len(r.asked), asked)
}

// To another machine: what it has, and its own, are left out, and this
// machine's own namespaces are listed, not selected: passing one shares it.
// What couldn't be passed is said with why.
func TestPassToAnotherMachine(t *testing.T) {
	g := got.T(t)
	r := fleet()
	r.fail[nsVault] = "namespace vault is offline"

	m := passTo(passMenu(g, t, r), nsYard)
	g.Eq(m.pick.input.Prompt, "Pass to "+nsYard+": ")
	g.Eq(rows(m), []string{off(nsDefault), off(nsVault)})
	g.Has(ansi.Strip(m.View().Content), "this machine's, to be shared")

	// Nothing selected: the list stays.
	next, cmd := m.Update(keyEnterMsg)
	m = next.(Model)

	g.Nil(cmd)
	g.Eq(m.pickFor, pickPassNamespaces)
	g.Has(m.status, "nothing is selected")

	// Space, and the range tab turns on, select as in any such list.
	m = send(send(send(m, keyTabMsg), keyDownMsg), keySpaceMsg)
	g.Eq(rows(m), []string{on(nsDefault), on(nsVault)})

	next, cmd = m.Update(keyEnterMsg)
	m = settle(next.(Model), cmd)

	to := []string{nsFar, nsYard}
	g.Eq(r.passed, []proto.Pass{
		{ID: nsDefault, Name: nsDefault, To: to},
		{ID: nsVault, Name: nsVault, Host: hostV, From: []string{nsFar}, To: to},
	})
	g.Eq(m.status, "passed 1 namespace to "+nsYard+", 1 not passed, 2 already connected there")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")), "[tm passed default to yard]\n"+
		"[tm did not pass vault @ vbox to yard: namespace vault is offline]")
}

// A machine there is nothing to pass to is said so, over the menu.
func TestPassNothing(t *testing.T) {
	g := got.T(t)

	// quay's machine is the last found: everything else is listed for it.
	m := passTo(passMenu(g, t, fleet()), nsQuay)
	g.Eq(rows(m), []string{off(nsDefault), on(nsFar), on(nsYard), off(nsVault)})

	r := &reach{machines: map[string]proto.Machine{
		"": {ID: "me", Host: "laptop", Connected: []proto.Namespace{far(nsFar, devbox, "")}},
	}}

	m = passTo(passMenu(g, t, r), nsDefault)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "passed nothing new to "+nsDefault+", 1 already connected there")
}
