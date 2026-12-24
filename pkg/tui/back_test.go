package tui

import (
	"path/filepath"
	"testing"

	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// down moves the cursor to the row labeled label, as the arrows do, without
// narrowing the list.
func down(g got.G, m Model, label string) Model {
	g.Helper()

	for range rows(m) {
		if cursorRow(m) == label {
			return m
		}

		m = send(m, keyDownMsg)
	}

	g.Fatalf("no row %s in %v", label, rows(m))

	return m
}

// Esc from the first step of any command goes back to the main menu with the
// cursor on that command, wherever the command is listed by then, however it
// was found. The filter is empty again.
func TestBackToTheCommand(t *testing.T) {
	g := got.T(t)

	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))
	g.E(st.SaveSession(store.Session{ID: "a", Name: "a", Namespace: nsDefault}))

	api := newAPI(st)
	api.far = devboxPorts()
	dir := dirTree(t)

	open := func() Model {
		return New(api).WithOrigin(Origin{Cwd: dir}).WithDirHistory(nil).WithService(&fakeService{})
	}

	for _, command := range []string{
		"/new-session", "/rename-session", "/kill-session", "/history", "/export-history", "/clear-history",
		"/use-namespace", "/drop-namespace", "/rename-namespace", "/inspect-namespace", "/inspect-session",
		"/share-namespace", "/connect", "/copy", "/forward-port", "/service",
	} {
		for how, m := range map[string]Model{"typed": typeStr(open(), command), "arrows": down(g, open(), command)} {
			m = sendFar(m, keyEnterMsg)
			g.Desc("%s, %s", command, how).True(m.mode != modePick || m.pickFor != pickMenu)

			m = sendFar(m, keyEscMsg)
			g.Desc("%s, %s", command, how).Eq(m.pickFor, pickMenu)
			g.Desc("%s, %s", command, how).Eq(cursorRow(m), command)
			g.Eq(m.pick.input.Value(), "")
		}
	}
}

// A shortcut leaves the cursor where it is: esc from what it opened goes back
// to the row that was highlighted, not to the command.
func TestBackFromAShortcut(t *testing.T) {
	g := got.T(t)
	st := newStore(g, t)

	for _, id := range []string{"a", "b", "c"} {
		g.E(st.SaveSession(store.Session{ID: id, Name: id, Namespace: nsDefault}))
	}

	open := func() Model { return New(newAPI(st)).WithOrigin(Origin{Cwd: t.TempDir()}).WithDirHistory(nil) }

	for _, key := range []rune{'t', 'g', 'r'} {
		for _, row := range []string{"b", cmdHelpLabel} {
			if key == 'r' && row == cmdHelpLabel {
				continue // only a session is renamed
			}

			m := send(down(g, open(), row), ctrlKey(key))
			m = send(m, keyEscMsg)
			g.Desc("ctrl-%c on %s", key, row).Eq(m.pickFor, pickMenu)
			g.Desc("ctrl-%c on %s", key, row).Eq(cursorRow(m), row)
		}
	}

	// With no row highlighted there is none to go back to.
	m := send(send(typeStr(open(), "zzz"), ctrlKey('t')), keyEscMsg)
	g.Eq(cursorRow(m), rows(m)[0])
}

// The row that was highlighted may be gone once its list is gone back to: the
// cursor is on the first one then.
func TestBackToARowThatIsGone(t *testing.T) {
	g := got.T(t)
	st := newStore(g, t)

	for _, id := range []string{"a", "b", "c"} {
		g.E(st.SaveSession(store.Session{ID: id, Name: id, Namespace: nsDefault}))
	}

	m := send(down(g, New(newAPI(st)), "/rename-session"), keyEnterMsg)
	m = send(down(g, m, "b"), keyEnterMsg)
	g.Eq(m.mode, modeInput)

	g.Eq(cursorRow(send(m, keyEscMsg)), "b")

	g.E(st.DeleteSession("b"))

	m = send(m, keyEscMsg)
	g.Eq(m.pickFor, pickRenameSession)
	g.Eq(cursorRow(m), "a")
	g.Eq(cursorRow(send(m, keyEscMsg)), "/rename-session")
}

// Going back through the steps of a command, each list has the cursor on what
// was picked in it, a row that is never remembered as used included.
func TestBackThroughSteps(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)

	m, _ := farMenu(g, t, root, devboxPorts())

	// /copy, from the other machine to a directory typed.
	m = sendFar(down(g, enterFar(m, "/copy"), "from "+nsFar), keyEnterMsg)
	m = sendFar(m, keyDownMsg)
	from := cursorRow(m)
	g.Neq(from, rows(m)[0])

	m = sendFar(m, keyEnterMsg)
	g.Eq(m.pickFor, pickCopyDest)

	m = sendFar(m, keyEscMsg)
	g.Eq(m.pickFor, pickCopySource)
	g.Eq(cursorRow(m), from)

	m = sendFar(m, keyEscMsg)
	g.Eq(cursorRow(m), "from "+nsFar)

	m = sendFar(m, keyEscMsg)
	g.Eq(cursorRow(m), "/copy")

	// /new-session, in a directory typed: it is listed from then on, among those
	// used lately, under the one tm was started in.
	dir := filepath.Join(root, "app")

	m = send(typeStr(enterFar(m, "/new-session"), dir+"/"), keyEnterMsg)
	g.Eq(m.inputPurpose, inputNewSession)

	m = send(m, keyEscMsg)
	g.Eq(m.pick.input.Value(), "")
	g.Eq(rows(m), []string{root, dir})
	g.Eq(cursorRow(m), dir)
}

// The ports of a machine are asked for again on the way back to them: the
// cursor goes to the one picked once they are there, unless a key was pressed
// first.
func TestBackToRowsAskedFor(t *testing.T) {
	g := got.T(t)
	m, _ := farMenu(g, t, dirTree(t), devboxPorts())

	m = enterFar(enterFar(m, "/forward-port"), "")
	m = send(down(g, m, "8080"), keyEnterMsg)
	g.Eq(m.inputPurpose, inputForwardListen)

	back, answer := step(m, keyEscMsg)
	g.Eq(rows(back), []string{ellipsis})

	msg := answer()

	there := send(back, msg)
	g.Eq(rows(there), farPorts)
	g.Eq(cursorRow(there), "8080")
	g.Eq(cursorRow(send(there, keyEscMsg)), forwardRows[0])
}

// A key pressed while a list gone back to waits for its rows is where the
// cursor is wanted: the rows that come leave it.
func TestBackAwaitedUntilAKey(t *testing.T) {
	g := got.T(t)

	p := newPicker()
	p.setItems([]pickerItem{{label: ellipsis}})
	p.restore("b")

	items := []pickerItem{{label: "a"}, {label: "b"}, {label: "c"}}
	at := func(p picker) string {
		it, _ := p.selected()

		return it.label
	}

	waited := p
	waited.refresh(items)
	g.Eq(at(waited), "b")

	// Once there, the cursor is the user's again.
	waited.list.Select(0)
	waited.refresh(items)
	g.Eq(at(waited), "a")

	m := New(newAPI(newStore(g, t)))
	m.openPicker(pickForwardTarget, "", []pickerItem{{label: ellipsis}})
	m.pick.restore("b")
	m = send(m, keyDownMsg)
	m.pick.refresh(items)
	g.Eq(at(m.pick), "a")

	m.openPicker(pickForwardTarget, "", []pickerItem{{label: ellipsis}})
	m.pick.restore("b")
	m.pick.paste("a")
	g.Eq(m.pick.awaited, "")
}

// Esc in the machines and the namespaces of a /pass-namespaces goes back to
// the machine picked, and to the command.
func TestBackFromPass(t *testing.T) {
	g := got.T(t)

	m := send(passTo(passMenu(g, t, fleet()), nsYard), keyEscMsg)
	g.Eq(m.pickFor, pickPassTo)
	g.Eq(cursorRow(m), nsYard)
	g.Eq(cursorRow(send(m, keyEscMsg)), "/pass-namespaces")
}

// What a page of the address does with any key is go back to the row that
// shows it: rotating it once more takes more than one more Enter.
func TestBackFromRotatedAddress(t *testing.T) {
	g := got.T(t)
	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsDefault, Name: nsDefault, Default: true, Shared: true}))

	m := send(typeStr(New(newAPI(st)), "/share"), keyEnterMsg)
	m = sendFar(down(g, m, "rotate the address"), keyEnterMsg)
	m = send(m, addressDone{})
	g.Eq(m.pickFor, pickShare)
	g.Eq(cursorRow(m), "show the address of "+nsDefault)
	g.Eq(cursorRow(send(m, keyEscMsg)), "/share-namespace")
}

// A command that did what it was run for goes on to the main menu, on its
// first row: what was used last.
func TestDoneGoesToTheFirstRow(t *testing.T) {
	g := got.T(t)
	st := newStore(g, t)

	for _, id := range []string{"a", "b"} {
		g.E(st.SaveSession(store.Session{ID: id, Name: id, Namespace: nsDefault}))
	}

	m := send(down(g, New(newAPI(st)), "/clear-history"), keyEnterMsg)
	m = send(down(g, m, "b"), keyEnterMsg)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(cursorRow(m), "b")
	g.Eq(rows(m)[0], "b")
}
