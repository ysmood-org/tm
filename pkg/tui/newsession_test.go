package tui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// dirTree makes a directory with subdirectories app, lib and .git and a file
// notes, and returns its path with symlinks resolved, the form the picker
// lists.
func dirTree(t *testing.T) string {
	g := got.T(t)

	// Not t.TempDir: the picker fuzzy-matches a directory's whole path, and the
	// letters of a temporary directory's — the test's name, and on macOS a hash
	// that differs by machine — match what a test types on one machine and not
	// on another. This one's are "/tmp/" and digits.
	root, err := os.MkdirTemp(shortTempDir(), "")
	g.E(err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	root, err = filepath.EvalSymlinks(root)
	g.E(err)

	for _, d := range []string{"app", "lib", ".git"} {
		g.E(os.Mkdir(filepath.Join(root, d), 0o755))
	}

	g.E(os.WriteFile(filepath.Join(root, "notes"), nil, 0o644))

	return root
}

// shortTempDir is where dirTree makes its trees: /tmp, where there is one.
func shortTempDir() string {
	if fi, err := os.Stat("/tmp"); err == nil && fi.IsDir() {
		return "/tmp"
	}

	return os.TempDir()
}

// newSessionMenu is a menu started in dir, knowing zoxide's directories as
// zoxide, and the sessions it asked to create.
func newSessionMenu(st *store.Store, dir string, zoxide ...string) (Model, *[]proto.CreateSession) {
	created := &[]proto.CreateSession{}
	api := newAPI(st)
	api.created = func(req proto.CreateSession) { *created = append(*created, req) }

	m := New(api).WithOrigin(Origin{Cwd: dir}).WithDirHistory(func() []string { return zoxide })

	// Wide enough for the temporary directories' long paths.
	return send(m, tea.WindowSizeMsg{Width: 400, Height: 40}), created
}

// /new-session first asks where the session starts: the directory the user
// is in already on top, even ahead of directories used more recently, then
// the sessions' directories, the recent ones and zoxide's — each once.
func TestNewSessionDirPicker(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	app, lib := filepath.Join(root, "app"), filepath.Join(root, "lib")

	st := newStore(g, t)
	g.E(st.SaveSession(store.Session{ID: "w", Name: "front", Namespace: nsDefault, Cwd: app}))
	g.E(st.SaveSession(store.Session{ID: "x", Name: "back", Namespace: nsDefault, Cwd: app}))
	// One that forwards a port works in no directory: where it runs isn't listed.
	g.E(st.SaveSession(store.Session{
		ID: "f", Name: sessWeb, Namespace: nsDefault, Cwd: filepath.Dir(root), Forward: &proto.Forward{},
	}))

	m, created := newSessionMenu(st, root, lib, root, filepath.Join(root, "gone"))
	m = m.WithRecent([]string{dirKey(lib), dirKey(filepath.Join(root, "gone"))}, nil)

	m = send(m, ctrlKey('t'))
	g.Eq(m.pickFor, pickNewSessionDir)
	g.Eq(rows(m), []string{root, lib, app})
	g.Has(m.View().Content, "New session in:")
	g.Has(m.View().Content, "session: back, front")

	// Enter takes the highlighted directory, Enter again the proposed name.
	m = send(send(m, keyDownMsg), keyEnterMsg)
	g.Eq(m.mode, modeInput)
	g.Has(ansi.Strip(m.View().Content), "in "+lib)

	send(m, keyEnterMsg)
	g.Len(*created, 1)
	g.Eq((*created)[0].Cwd, lib)
}

// A menu open over a session starts the new one where that session's shell
// is working, as tmux's new-window -c "#{pane_current_path}" does.
func TestNewSessionDefaultsToCurrentSessionDir(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	app := filepath.Join(root, "app")

	st := newStore(g, t)
	g.E(st.SaveSession(store.Session{ID: curID, Name: curName, Namespace: nsDefault, Cwd: app}))

	m, created := newSessionMenu(st, root)
	m = m.WithCurrentSession(nsDefault, curID, curName)

	m = send(m, ctrlKey('t'))
	g.Eq(rows(m)[0], app)
	g.Has(m.View().Content, "current session")

	send(send(m, keyEnterMsg), keyEnterMsg)
	g.Eq((*created)[0].Cwd, app)
}

// A query that is a path browses the file system: the directory it names and
// its parent's subdirectories that start with its last element, hidden ones
// only when asked for; Tab completes the highlighted one, as a shell does.
func TestNewSessionDirBrowse(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)

	m, created := newSessionMenu(newStore(g, t), root)
	m = send(m, ctrlKey('t'))

	m = typeStr(m, root+"/")
	g.Eq(rows(m), []string{root, filepath.Join(root, "app"), filepath.Join(root, "lib")})

	m = typeStr(m, "l")
	g.Eq(rows(m), []string{filepath.Join(root, "lib")})

	// The name is fuzzy-matched, not only from its start: "ib" is lib.
	m = send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = typeStr(m, "ib")
	g.Eq(rows(m), []string{filepath.Join(root, "lib")})
	m = send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})

	m = send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = typeStr(m, ".")
	g.Eq(rows(m), []string{filepath.Join(root, ".git")})

	// Tab fills the lone match in, its "/" not confirmed yet; Tab again
	// confirms it, listing what is inside.
	app := filepath.Join(root, "app")
	g.E(os.Mkdir(filepath.Join(app, "x"), 0o755))

	m.pick.setQuery(root + "/a")
	m = send(m, tea.KeyPressMsg{Code: tea.KeyTab})
	g.Eq(m.pick.input.Value(), app+"/")
	g.True(m.tabbing)
	g.Eq(rows(m), []string{app})

	m = send(m, tea.KeyPressMsg{Code: tea.KeyTab})
	g.Eq(m.pick.input.Value(), app+"/")
	g.False(m.tabbing)
	g.Eq(rows(m), []string{app, filepath.Join(app, "x")})

	send(send(m, keyEnterMsg), keyEnterMsg)
	g.Eq((*created)[0].Cwd, filepath.Join(root, "app"))
}

// The proposed name is selected whole, as a text field selects its default:
// typing or pasting replaces it, a delete clears it, and the cursor keys keep
// it to edit — Left at its start, Right, End and Tab at its end. Esc goes back
// to the directory.
func TestNewSessionNameSelected(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	m, _ := newSessionMenu(newStore(g, t), root)

	named := func() Model {
		g.Helper()

		n := send(send(m, ctrlKey('t')), keyEnterMsg)
		g.True(n.input.selected)
		g.Eq(n.input.Value(), "default-name")

		return n
	}

	g.Eq(typeStr(named(), "x").input.Value(), "x")
	g.Eq(send(named(), tea.KeyPressMsg{Code: tea.KeyBackspace}).input.Value(), "")
	g.Eq(send(named(), ctrlKey('w')).input.Value(), "")
	g.Eq(send(named(), tea.PasteMsg{Content: "pasted"}).input.Value(), "pasted")

	left := send(named(), tea.KeyPressMsg{Code: tea.KeyLeft})
	g.False(left.input.selected)
	g.Eq(left.input.Column(), 0)
	g.Eq(typeStr(left, "my-").input.Value(), "my-default-name")

	for _, k := range []tea.KeyPressMsg{{Code: tea.KeyRight}, {Code: tea.KeyEnd}, {Code: tea.KeyTab}} {
		end := send(named(), k)
		g.False(end.input.selected)
		g.Eq(typeStr(end, "-2").input.Value(), "default-name-2")
	}

	back := send(named(), tea.KeyPressMsg{Code: tea.KeyEscape})
	g.Eq(back.mode, modePick)
	g.Eq(back.pickFor, pickNewSessionDir)

	// Esc in the directory picker leaves /new-session.
	g.Eq(send(back, tea.KeyPressMsg{Code: tea.KeyEscape}).pickFor, pickMenu)
}

// The name of a new session is what was typed, less the space around it, its
// lines pasted as one; with none the prompt stays, saying why, and makes nothing.
func TestNewSessionNameTyped(t *testing.T) {
	g := got.T(t)

	// named is the menu at the name prompt, with nothing in it.
	named := func() (Model, *[]proto.CreateSession) {
		m, created := newSessionMenu(newStore(g, t), dirTree(t))
		m = send(send(send(m, ctrlKey('t')), keyEnterMsg), tea.KeyPressMsg{Code: tea.KeyBackspace})
		g.Eq(m.mode, modeInput)
		g.Eq(m.input.Value(), "")

		return m, created
	}

	for _, blank := range []string{"", "   "} {
		m, created := named()
		m = send(typeStr(m, blank), keyEnterMsg)
		g.Desc("%q", blank).Eq(m.mode, modeInput)
		g.Has(m.headerTitle(), emptyName)
		g.False(m.quit)
		g.Len(*created, 0)

		// A name typed then is taken.
		m = send(typeStr(m, "web"), keyEnterMsg)
		g.True(m.quit)
		g.Len(*created, 1)
		g.Eq((*created)[0].Name, "web")
	}

	for _, name := range []string{"two words", "é かな", "/status", "q"} {
		m, created := named()
		g.True(send(typeStr(m, " "+name+" "), keyEnterMsg).quit)
		g.Len(*created, 1)
		g.Eq((*created)[0].Name, name)
	}

	m, created := named()
	send(send(m, tea.PasteMsg{Content: "pasted\n"}), keyEnterMsg)
	g.Len(*created, 1)
	g.Eq((*created)[0].Name, "pasted")

	// A wide character is deleted whole.
	m, _ = named()
	g.Eq(send(typeStr(m, "aか"), tea.KeyPressMsg{Code: tea.KeyBackspace}).input.Value(), "a")
}

// A session that can't be started leaves the menu up, saying why.
func TestNewSessionFails(t *testing.T) {
	g := got.T(t)

	m := New(failingAPI{newAPI(newStore(g, t))}).WithOrigin(Origin{Cwd: dirTree(t)})
	m = send(send(send(m, ctrlKey('t')), keyEnterMsg), keyEnterMsg)
	g.False(m.quit)
	g.Eq(m.mode, modePick)
	g.Eq(m.pickFor, pickMenu)
	g.Has(m.headerTitle(), "failed to start session: no shell")
}

// failingAPI is a test menu's API that starts no session.
type failingAPI struct{ fakeAPI }

func (failingAPI) CreateSession(proto.CreateSession) (proto.Session, error) {
	return proto.Session{}, errors.New("no shell")
}

// A paste goes on from the directory Tab filled in, as typing does: what is
// shown is what is there, the "/" no longer waiting to be confirmed, and one
// typed next is one more.
func TestNewSessionDirPasteAfterTab(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	inside := filepath.Join(root, "app", "sub")
	g.E(os.MkdirAll(filepath.Join(inside, "deep"), 0o755))

	m, created := newSessionMenu(newStore(g, t), root)
	m = send(typeStr(send(m, ctrlKey('t')), root+"/a"), keyTabMsg)
	g.True(m.tabbing)

	m = send(m, tea.PasteMsg{Content: "sub\n"})
	g.False(m.tabbing)
	g.Eq(m.pick.input.Value(), inside)
	g.Has(ansi.Strip(m.View().Content), "New session in: "+inside+" \n")
	g.Eq(rows(m), []string{inside})

	m = typeStr(m, "/")
	g.Eq(m.pick.input.Value(), inside+"/")
	g.Eq(rows(m), []string{inside, filepath.Join(inside, "deep")})

	// Undone, it is back at what Tab filled in, and then at what was typed.
	m = send(send(m, undoKey), undoKey)
	g.Eq(m.pick.input.Value(), filepath.Join(root, "app")+"/")
	m = send(m, undoKey)
	g.Eq(m.pick.input.Value(), root+"/a")

	send(send(send(m, tea.PasteMsg{Content: "pp/sub"}), keyEnterMsg), keyEnterMsg)

	g.Len(*created, 1)
	g.Eq((*created)[0].Cwd, inside)
}

// A path typed from "~" browses the home directory of this machine, and what is
// in it is shown so; the session starts in the directory it is.
func TestNewSessionDirHome(t *testing.T) {
	g := got.T(t)
	home := dirTree(t)
	g.Setenv("HOME", home)

	if got, err := os.UserHomeDir(); err != nil || got != home {
		g.Skip("the home directory isn't HOME's here")
	}

	m, created := newSessionMenu(newStore(g, t), filepath.Dir(home))
	m = send(m, ctrlKey('t'))

	m = typeStr(m, "~/")
	g.Eq(rows(m), []string{"~", "~/app", "~/lib"})

	m = send(typeStr(m, "li"), keyEnterMsg)
	g.Eq(m.mode, modeInput)
	g.Has(ansi.Strip(m.View().Content), "in ~/lib")

	// Back at the directories, "~" alone is the home directory itself.
	m = send(typeStr(send(m, tea.KeyPressMsg{Code: tea.KeyEscape}), "~"), keyEnterMsg)
	send(m, keyEnterMsg)
	g.Len(*created, 1)
	g.Eq((*created)[0].Cwd, home)
}

// A path typed that names nothing lists nothing, and Enter on it starts no
// session anywhere else; what is typed can be put right.
func TestNewSessionDirMissing(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	m, created := newSessionMenu(newStore(g, t), root)

	m = typeStr(send(m, ctrlKey('t')), root+"/nothing/")
	g.Len(rows(m), 0)

	m = send(m, keyEnterMsg)
	g.Eq(m.pickFor, pickNewSessionDir)
	g.Eq(m.mode, modePick)

	// A file is no directory to start in.
	for range "nothing/" {
		m = send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}

	m = send(typeStr(m, "notes"), keyEnterMsg)
	g.Eq(m.mode, modePick)

	for range "notes" {
		m = send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}

	m = send(send(typeStr(m, "app"), keyEnterMsg), keyEnterMsg)
	g.True(m.quit)
	g.Len(*created, 1)
	g.Eq((*created)[0].Cwd, filepath.Join(root, "app"))
}

// The directories of the other machine in these tests (see devboxDirs), and
// a file there.
const (
	farHome  = "/home/far"
	farCode  = "~/code" // in farHome, as it is shown
	farSrv   = "/srv"
	farData  = "/srv/data"
	farJobs  = "/srv/jobs"
	farSite  = "/srv/site"
	farTodo  = "/srv/todo"
	farTools = "/opt/tools"
)

// farMenu is a menu started in dir, knowing a namespace of another machine,
// whose directories are as far says, with a session in farSite.
func farMenu(g got.G, t *testing.T, dir string, far *farMachine) (Model, *[]proto.CreateSession) {
	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))
	g.E(st.SaveSession(store.Session{ID: "r", Name: sessFar, Namespace: nsFar, Cwd: farSite}))

	created := &[]proto.CreateSession{}
	api := newAPI(st)
	api.far = far
	api.created = func(req proto.CreateSession) { *created = append(*created, req) }

	m := New(api).WithOrigin(Origin{Cwd: dir}).WithDirHistory(func() []string { return []string{dir} })

	return send(m, tea.WindowSizeMsg{Width: 400, Height: 40}), created
}

// step is send, returning what the menu then asks to have done in the
// background too.
func step(m Model, msg tea.Msg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)

	return next.(Model), cmd
}

// sendFar is send, with what the menu then asks another machine for answered
// and delivered, as Bubble Tea does in the background.
func sendFar(m Model, msg tea.Msg) Model {
	return deliver(step(m, msg))
}

func deliver(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}

	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			m = deliver(m, c)
		}
	case farMsg, answered:
		m = sendFar(m, msg)
	}

	return m
}

func typeFar(m Model, s string) Model {
	for _, r := range s {
		m = sendFar(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	return m
}

// devboxDirs is the directories of the other machine in these tests: farSrv
// holds farData, farJobs, farSite and the file farTodo, and the home
// directory holds code.
func devboxDirs() *farMachine {
	base := filepath.Base

	return &farMachine{
		known: proto.Dirs{Home: farHome, Recent: []string{farData}, Often: []string{farTools, farSite}},
		lists: map[string]proto.DirList{
			farSrv: {
				Path: farSrv, Dirs: []string{".git", base(farData), base(farJobs), base(farSite)},
				Files: []string{base(farTodo)},
			},
			"~": {Path: farHome, Dirs: []string{"code"}, Files: []string{".profile"}},
		},
	}
}

// A session in a namespace on another machine starts in a directory of that
// machine, picked as one of this machine is: its sessions' directories, then —
// once it has said them — its home directory, where sessions were started
// there lately and its zoxide's; this machine's are left out. A path browses
// its file system.
func TestNewSessionDirRemote(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	far := devboxDirs()

	m, created := farMenu(g, t, root, far)
	m = m.WithNamespace(nsFar).WithRecent([]string{dirKey(filepath.Join(root, "lib"))}, nil)

	// What this machine knows is listed at once, the rest as it arrives.
	m, asking := step(m, ctrlKey('t'))
	g.Eq(rows(m), []string{farSite, ellipsis})
	g.Has(ansi.Strip(m.View().Content), ellipsis+"        asking "+nsFar)

	m = deliver(m, asking)
	g.Eq(rows(m), []string{farSite, "~", farData, farTools})

	// A directory is asked about once, and browsed from what came back.
	m = typeFar(m, farSrv)

	m, asking = step(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	g.Eq(rows(m), []string{ellipsis})

	m = deliver(m, asking)
	g.Eq(rows(m), []string{farSrv, farData, farJobs, farSite})

	// The name is fuzzy-matched, as on this machine: "ob" is jobs.
	m = typeFar(m, "ob")
	g.Eq(rows(m), []string{farJobs})
	g.Eq(far.asked, []string{"/", farSrv})

	// "~" is the other machine's home directory, there and in what is shown.
	m.pick.setQuery("")
	m = typeFar(m, "~/")
	g.Eq(rows(m), []string{"~", farCode})

	m = sendFar(m, tea.KeyPressMsg{Code: tea.KeyDown})
	g.Eq(m.pick.input.Value(), "~/code/")

	sendFar(sendFar(m, keyEnterMsg), keyEnterMsg)
	g.Eq((*created)[0].Cwd, farHome+"/code")
}

// A session on another machine shows its directory from "~" when it is in the
// home directory there, in every list, whatever the home is here: the main
// menu, the choosers, the "*" view, and the directory picker before the
// machine was asked for anything. One that isn't, or that an older tm lists
// without saying, is shown whole.
func TestRemoteSessionDirFromHome(t *testing.T) {
	g := got.T(t)

	const here = "/home/here"

	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))

	for id, s := range map[string]store.Session{
		"in": {Cwd: farHome + "/code", Home: farHome}, "at": {Cwd: farHome, Home: farHome},
		"out": {Cwd: farSrv}, "old": {Cwd: here + "/x"},
	} {
		s.ID, s.Name, s.Namespace = id, id, nsFar
		g.E(st.SaveSession(s))
	}

	m := New(newAPI(st))
	m.homes = []string{here}
	m = send(m, tea.WindowSizeMsg{Width: 200, Height: 40})

	descs := func(m Model) map[string]string {
		out := map[string]string{}

		for _, it := range m.pick.all {
			if !it.isCmd {
				out[it.text] = it.desc
			}
		}

		return out
	}
	want := map[string]string{"in": farCode, "at": "~", "out": farSrv, "old": here + "/x"}

	far := m.WithNamespace(nsFar)
	g.Eq(descs(far), want)
	g.Eq(descs(m.WithNamespace(proto.AllNamespaces)), want)
	g.Eq(descs(send(typeStr(far, "/kill-session"), keyEnterMsg)), want)

	listed := rows(send(far, ctrlKey('t')))
	slices.Sort(listed)
	g.Eq(listed, []string{ellipsis, here + "/x", farSrv, "~", farCode})
}

// A machine that can't say what a directory holds — an older tm, a directory
// that isn't there — gets a typed absolute path as it is.
func TestNewSessionDirRemoteUnknown(t *testing.T) {
	g := got.T(t)

	m, created := farMenu(g, t, dirTree(t), &farMachine{})
	m = sendFar(m.WithNamespace(nsFar), ctrlKey('t'))
	g.Eq(rows(m), []string{farSite})

	// A "~" only that machine could make sense of.
	m = typeFar(m, farCode)
	g.Len(rows(m), 0)

	m.pick.setQuery("")
	m = typeFar(m, farSrv+"/other")
	g.Eq(rows(m), []string{farSrv + "/other"})

	sendFar(sendFar(m, keyEnterMsg), keyEnterMsg)
	g.Eq((*created)[0].Cwd, farSrv+"/other")
}

// Ctrl-N and Ctrl-P, and the arrows, step through the directories filling each in, the list
// staying put, round and round; Tab fills the highlighted one in, its "/" not
// confirmed yet, and confirms it when pressed again, listing what is inside.
func TestNewSessionDirTabCycles(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	app, lib := filepath.Join(root, "app"), filepath.Join(root, "lib")

	m, created := newSessionMenu(newStore(g, t), root)
	m = send(m, ctrlKey('t'))
	m = typeStr(m, root+"/")
	all := []string{root, app, lib}
	g.Eq(rows(m), all)

	press := func(msg tea.KeyPressMsg, want string) {
		g.Helper()

		m = send(m, msg)
		g.Eq(m.pick.input.Value(), want+"/")
		g.True(m.tabbing)
		g.Eq(rows(m), all)

		it, _ := m.pick.selected()
		g.Eq(it.label, want)
	}

	press(tea.KeyPressMsg{Code: tea.KeyTab}, root) // fills in the highlighted row
	press(ctrlKey('n'), app)
	press(ctrlKey('n'), lib)
	press(ctrlKey('n'), root) // round again
	press(ctrlKey('p'), lib)
	press(tea.KeyPressMsg{Code: tea.KeyUp}, app) // the arrows, the same
	press(keyDownMsg, lib)
	press(ctrlKey('j'), root) // and Ctrl-J and Ctrl-K
	press(ctrlKey('k'), lib)

	// Tab again confirms it.
	confirmed := send(m, tea.KeyPressMsg{Code: tea.KeyTab})
	g.False(confirmed.tabbing)
	g.Eq(confirmed.pick.input.Value(), lib+"/")

	// The "/" filled in is drawn dim until it is confirmed: typing "/" does
	// that, without a second one, and lists what is inside.
	sub := filepath.Join(lib, "sub")
	g.E(os.Mkdir(sub, 0o755))
	g.Has(m.View().Content, lib+styles().dim.Render("/"))

	m = typeStr(m, "/")
	g.Eq(m.pick.input.Value(), lib+"/")
	g.False(m.tabbing)
	g.Eq(rows(m), []string{lib, sub})
	g.False(strings.Contains(m.View().Content, styles().dim.Render("/")))

	// Typing on goes on from there.
	m = typeStr(m, "s")
	g.Eq(rows(m), []string{sub})

	send(send(m, keyEnterMsg), keyEnterMsg)
	g.Eq((*created)[0].Cwd, sub)
}

// Words that aren't a path fuzzy-match the listed directories' whole paths,
// so a folder above a directory finds it as well as its name does.
func TestNewSessionDirMatchWholePath(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)
	infra := filepath.Join(root, "crustdata", "carbon-infra")
	g.E(os.MkdirAll(infra, 0o755))

	match := func(q string) []string {
		g.Helper()

		m, _ := newSessionMenu(newStore(g, t), root, filepath.Join(root, "app"), infra)

		return rows(typeStr(send(m, ctrlKey('t')), q))
	}

	g.Eq(match("crust"), []string{infra})
	g.Eq(match("infra"), []string{infra})
}
