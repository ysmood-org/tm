package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood/got"
)

// testLine is a line that is typed in, "|" standing for the cursor in what it
// shows, and "[]" around what is selected whole.
type testLine struct {
	got.G

	in *lineInput
}

func newTestLine(t *testing.T, text string, selected bool) testLine {
	in := newInput("> ")
	_ = in.Focus()
	in.SetValue(text)
	in.selected = selected

	return testLine{G: got.T(t), in: &in}
}

func (l testLine) typed(text string) testLine {
	for _, r := range text {
		l.in.key(tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	return l
}

func (l testLine) press(keys ...tea.KeyPressMsg) testLine {
	for _, k := range keys {
		l.in.key(k)
	}

	return l
}

func (l testLine) is(want string) testLine {
	l.Helper()

	text := l.in.Value()
	if l.in.selected {
		l.Eq("["+text+"]", want)
	} else {
		l.Eq(text[:l.in.Column()]+"|"+text[l.in.Column():], want)
	}

	return l
}

var (
	undoKey  = tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}
	redoKey  = tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl}
	eraseKey = tea.KeyPressMsg{Code: tea.KeyBackspace}
	leftKey  = tea.KeyPressMsg{Code: tea.KeyLeft}
)

// Typing is undone a word at a time, with the space before each left to it, and
// redone the same way, no further than there is something to.
func TestUndoTyping(t *testing.T) {
	l := newTestLine(t, "", false)
	l.press(undoKey, redoKey).is("|")

	l.typed("tm session-read --all").is("tm session-read --all|")
	l.press(undoKey).is("tm session-read --|")
	l.press(undoKey).is("tm session-|")
	l.press(undoKey).is("tm |")
	l.press(undoKey).is("|")
	l.press(undoKey).is("|")

	l.press(redoKey, redoKey).is("tm session-|")
	l.press(redoKey, redoKey, redoKey).is("tm session-read --all|")
}

// What is typed after an undo takes the place of what was undone.
func TestUndoThenType(t *testing.T) {
	l := newTestLine(t, "", false).typed("one two").press(undoKey).typed("six").is("one six|")
	l.press(redoKey).is("one six|")
	l.press(undoKey).is("one |").press(undoKey).is("|")
}

// Characters erased one after the other are one step, and so is each word
// deleted, each cut to the start or the end, and each paste. Once the cursor was
// moved, what follows is another step; moving it is none.
func TestUndoSteps(t *testing.T) {
	l := newTestLine(t, "", false).typed("abcdef").press(eraseKey, eraseKey, eraseKey).is("abc|")
	l.typed("x").is("abcx|")
	l.press(undoKey).is("abc|").press(undoKey).is("abcdef|").press(undoKey).is("|")

	l = newTestLine(t, "", false).typed("abcd").press(leftKey, leftKey).typed("xy").is("abxy|cd")
	l.press(undoKey).is("ab|cd").press(undoKey).is("|")
	l.press(redoKey, redoKey).is("abxy|cd")

	l = newTestLine(t, "one two three", false).press(ctrlKey('w'), ctrlKey('w')).is("one |")
	l.press(undoKey).is("one two |").press(undoKey).is("one two three|")

	l.press(leftKey, leftKey, ctrlKey('u')).is("|ee")
	l.press(ctrlKey('k')).is("|")
	l.press(undoKey).is("|ee").press(undoKey).is("one two thr|ee")

	l = newTestLine(t, "", false).typed("ab")
	l.in.InsertString("cd")
	l.in.InsertString("ef")
	l.typed("gh").is("abcdefgh|")
	l.press(undoKey).is("abcdef|").press(undoKey).is("abcd|").press(undoKey).is("ab|").press(undoKey).is("|")
}

// A proposed text that is replaced, cleared or moved in comes back selected as
// it was.
func TestUndoSelection(t *testing.T) {
	l := newTestLine(t, "proposed", true).is("[proposed]")
	l.press(undoKey, redoKey).is("[proposed]")

	l.typed("mine").is("mine|").press(undoKey).is("[proposed]")
	l.press(redoKey).is("mine|").press(undoKey)
	l.typed("other").is("other|").press(undoKey).is("[proposed]")

	l.press(eraseKey).is("|").press(undoKey).is("[proposed]")

	l.in.InsertString("pasted")
	l.is("pasted|").press(undoKey).is("[proposed]")

	l.press(leftKey).is("|proposed").typed("re").is("re|proposed")
	l.press(undoKey).is("|proposed").press(undoKey).is("|proposed")
}

// The other keys that undo and redo.
func TestUndoKeys(t *testing.T) {
	for _, undo := range []tea.KeyPressMsg{
		{Code: '_', Mod: tea.ModCtrl}, {Code: '/', Mod: tea.ModCtrl}, {Code: 'z', Mod: tea.ModSuper},
	} {
		newTestLine(t, "", false).typed("a").press(undo).is("|")
	}

	for _, redo := range []tea.KeyPressMsg{
		{Code: 'z', Mod: tea.ModCtrl | tea.ModShift}, {Code: 'z', Mod: tea.ModSuper | tea.ModShift},
	} {
		newTestLine(t, "", false).typed("a").press(undoKey, redo).is("a|")
	}
}

// A line remembers so many steps and no more, and one opened anew none.
func TestUndoForgets(t *testing.T) {
	l := newTestLine(t, "", false).typed(strings.Repeat("a ", maxUndo+10))

	for range maxUndo + 10 {
		l.press(undoKey)
	}

	l.is(strings.Repeat("a ", 10) + "|")

	l.in.SetValue("new")
	l.press(undoKey).is("new|").press(redoKey).is("new|")
}

// A model is copied with each key: undoing in one leaves the others as they are.
func TestUndoCopies(t *testing.T) {
	g := got.T(t)
	m := typeStr(New(newAPI(newStore(g, t))), "one two three")

	back := send(send(m, undoKey), undoKey)
	g.Eq(typeStr(back, "x y").pick.input.Value(), "one x y")
	g.Eq(send(back, redoKey).pick.input.Value(), "one two ")
	g.Eq(send(m, undoKey).pick.input.Value(), "one two ")
	g.Eq(m.pick.input.Value(), "one two three")
}

// In the menu's filter, undo lists what the filter listed before.
func TestUndoFilter(t *testing.T) {
	g := got.T(t)
	m := New(newAPI(newStore(g, t)))
	all := len(m.pick.list.Items())

	m = typeStr(m, "help")
	g.Lt(len(m.pick.list.Items()), all)

	m = send(m, undoKey)
	g.Eq(m.pick.input.Value(), "")
	g.Len(m.pick.list.Items(), all)

	m = send(m, redoKey)
	g.Eq(m.pick.input.Value(), "help")
	g.Lt(len(m.pick.list.Items()), all)

	// The next list is typed in anew.
	m = send(typeStr(send(m, undoKey), "/use-namespace"), keyEnterMsg)
	g.Eq(m.pickFor, pickUseNamespace)
	g.Eq(send(m, undoKey).pick.input.Value(), "")
}

// In a prompt, undo goes back to the name proposed, selected, and a prompt
// opened next knows nothing of it.
func TestUndoPrompt(t *testing.T) {
	g := got.T(t)

	m := send(send(New(newAPI(newStore(g, t))), ctrlKey('t')), keyEnterMsg)
	g.Eq(m.input.Value(), "default-name")
	g.True(m.input.selected)

	m = send(typeStr(m, "mine"), undoKey)
	g.Eq(m.input.Value(), "default-name")
	g.True(m.input.selected)

	m = send(m, redoKey)
	g.Eq(m.input.Value(), "mine")

	esc := tea.KeyPressMsg{Code: tea.KeyEscape}
	m = send(send(m, esc), keyEnterMsg)
	g.Eq(m.input.Value(), "default-name")
	g.Eq(send(m, redoKey).input.Value(), "default-name")
}

// Picking a directory, undo goes back from what Tab and the arrows filled in to
// what was typed, and from inside a directory entered to it.
func TestUndoDirPicker(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	app, lib := filepath.Join(root, "app"), filepath.Join(root, "lib")
	g.E(os.Mkdir(filepath.Join(app, "x"), 0o755))

	m, _ := newSessionMenu(newStore(g, t), root)
	m = typeStr(send(m, ctrlKey('t')), root+"/")
	listed := []string{root, app, lib}
	g.Eq(rows(m), listed)

	m = send(send(m, keyDownMsg), keyDownMsg)
	g.Eq(m.pick.input.Value(), lib+"/")

	m = send(m, undoKey)
	g.Eq(m.pick.input.Value(), root+"/")
	g.False(m.tabbing)
	g.Eq(rows(m), listed)

	// Into app, and on to x in it.
	m = send(send(m, keyDownMsg), keyTabMsg)
	g.Eq(rows(m), []string{app, filepath.Join(app, "x")})
	m = send(m, keyDownMsg)
	g.Eq(m.pick.input.Value(), filepath.Join(app, "x")+"/")

	m = send(m, undoKey)
	g.Eq(m.pick.input.Value(), app+"/")
	g.Eq(rows(m), []string{app, filepath.Join(app, "x")})
	m = send(m, undoKey)
	g.Eq(m.pick.input.Value(), root+"/")
	g.Eq(rows(m), listed)
	m = send(m, redoKey)
	g.Eq(m.pick.input.Value(), app+"/")
}

// What a pager searches for is typed in a line like the others.
func TestUndoPagerSearch(t *testing.T) {
	tp := newTestPager(t, 80, 11, PageText{Open: textOf(numbered(100))})

	tp.press('/')
	tp.press([]rune("line 77")...)
	tp.update(undoKey)
	tp.True(strings.HasPrefix(tp.foot(), "/line "))
	tp.press('5', tea.KeyEnter)
	tp.shows("line 5", "line 14", "14%")

	tp.press('/')
	tp.update(undoKey)
	tp.Eq(tp.p.ask.in.Value(), "")
}

// Undo counts characters, not bytes: the cursor comes back to where it was among
// wide ones, and a step in the middle of a line leaves the rest as it is.
func TestUndoWideCharacters(t *testing.T) {
	l := newTestLine(t, "", false).typed("かな é 👩 ok")
	at := func(text string, col int) {
		l.Helper()
		l.Eq(l.in.Value(), text)
		l.Desc("%s", text).Eq(l.in.Column(), col)
	}

	at("かな é 👩 ok", 9)
	l.press(undoKey)
	at("かな é 👩 ", 7)

	l.press(redoKey, leftKey, leftKey, leftKey, leftKey).typed("x")
	at("かな é x👩 ok", 6)
	l.press(undoKey)
	at("かな é 👩 ok", 5)

	l.press(eraseKey, eraseKey)
	at("かな👩 ok"[:0]+"かな 👩 ok"[:len("かな")]+" 👩 ok", 3)
}
