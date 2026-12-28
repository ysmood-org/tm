// Package tui implements the interactive Bubble Tea menu: a fuzzy-filterable
// list of commands and sessions. Selecting a session (or creating one) records
// what to do (see Result) and quits; app.Run carries it out — attaching the
// relay or, inside a session, switching it — once the menu has torn down, so the
// inline picker is erased from the screen first. The menu itself runs no relay.
//
// Every menu — the main list, the kill/rename/clear choosers, the namespace
// chooser — is the same type-to-filter picker (see picker.go), so they share keys
// and behavior. All text entry — the picker's filter and the free-text prompts
// (naming a session) — is a single-line textarea built by newInput.
package tui

import (
	"context"
	"maps"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"unicode"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/dirs"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/service"
)

// Origin is where the client running the menu was started: the directory,
// environment and shell a session it creates starts from, so the session looks
// like it was started from that terminal.
type Origin struct {
	Cwd   string
	Env   []string
	Shell string
}

// Action is what the user resolved the menu to when it exited; app.Run carries
// it out after the menu has torn down (so the picker is erased from the screen
// first).
type Action int

const (
	// ActionNone means the user cancelled the menu (esc or Ctrl-C). At the top
	// level app.Run leaves tm; when the menu was opened from within a session (via
	// Ctrl-\) app.Run instead resumes that session.
	ActionNone Action = iota
	// ActionAttach means run the relay for Result.ID on this terminal (the menu
	// was not launched from within a session).
	ActionAttach
	// ActionSwitch means hand the current session's relay to Result.ID (the menu
	// was launched from within a session, so picking another moves this terminal
	// there instead of nesting a new relay).
	ActionSwitch
	// ActionDetach is the /detach-session command: from within a session it
	// returns to the top-level menu (the session keeps running); at the top level,
	// where there is no session to detach from, app.Run leaves tm.
	ActionDetach
	// ActionExit is the explicit /exit command: leave tm from anywhere with every
	// session still running. Unlike ActionNone (esc/Ctrl-C/Ctrl-D) it never resumes
	// the current session, so /exit leaves tm even from a menu opened mid-session.
	ActionExit
	// ActionKillCurrent is /kill-session aimed at the session this menu is framed
	// inside (Result.ID). Unlike killing a background session — done inline while
	// the menu stays open — ending the current one takes the screen (and, for a tm
	// run from within the session's shell, this very process) with it, so the menu
	// quits and app.Run tears the relay down around the kill.
	ActionKillCurrent
	// ActionServerStopped means the server was stopped on purpose while the menu
	// was open (`tm server stop`): app.Run leaves tm, since nothing restarts
	// the server until tm runs again.
	ActionServerStopped
	// ActionUpgraded means /self-upgrade installed release Result.Version and
	// restarted the server from it: app.Run starts tm again, from the new binary.
	ActionUpgraded
	// ActionHistory is /history aimed at Result.ID: page that session's recorded
	// scrollback log, the way `git show` opens its output in a pager.
	// Unlike a clear — done inline — the pager takes over the whole terminal, so
	// (like an attach) the menu quits and app.Run runs the pager (see ShowPages)
	// after it has torn down, then reopens the menu.
	ActionHistory
	// ActionPage is /help, /status, /ping, /inspect-namespace or /inspect-session:
	// page Result.Page, or Result.Live — the screen, rendered — as /history does. They are pages rather than
	// menu screens because the menu renders inline, and an inline view taller than
	// the terminal loses its top rows, out of reach; the pager scrolls instead. Like
	// ActionHistory, the menu quits and app.Run runs the pager after it has torn
	// down, then reopens the menu.
	ActionPage
	// ActionCopy is /copy: copy Result.Copy between this machine and another.
	// A copy can take long, and says on the terminal how far it is, so, like
	// the pagers, the menu quits and app.Run copies once it has torn down, then
	// reopens the menu.
	ActionCopy
	// ActionExport is /export-history: save the history of session Result.Export
	// names to a file. A history can be long, and one from another machine slow
	// to arrive, so, like a copy, the menu quits and app.Run writes the file once
	// it has torn down, saying on the terminal how far it is, then reopens the
	// menu.
	ActionExport
	// ActionServiceInstall is /service install where installing asks the user
	// something first — on Linux, whether to turn lingering on, which can take
	// sudo, and its password. Only the terminal can ask that, so the menu quits
	// and app.Run installs there, as `tm service install` does, then reopens the
	// menu.
	ActionServiceInstall
)

// Result is the menu's outcome: what to do, and which session it applies to —
// its namespace and id — or, for ActionUpgraded, the release now installed, or,
// for ActionPage, the text to page, or, for ActionCopy, what to copy, or, for
// ActionExport, what to export.
type Result struct {
	Action  Action
	NS      string
	ID      string
	Version string
	Page    string
	// Live is the text to page in place of Page when that changes while it is
	// looked at (see PageText.Live).
	Live   func(ctx context.Context, show func(text string))
	Copy   Copy
	Export Export
	// Back is the list the menu reopens in once an action that only borrows
	// the terminal is over.
	Back List
}

// List is one of the menu's lists, and the rows the cursor was on in it and in
// those it was opened from: where the menu left off (see Result.Back and
// Model.WithList). The zero List is the main menu, on its first row.
type List struct {
	pick    pickPurpose
	cursors map[pickPurpose]string // see Model.cursors
}

type cmdID int

const (
	cmdNewSession cmdID = iota
	cmdRenameSession
	cmdKillSession
	cmdClearHistory
	cmdHistory
	cmdExportHistory
	cmdInspectSession
	cmdDetachSession
	cmdExit
	cmdUseNamespace
	cmdDropNamespace
	cmdRenameNamespace
	cmdInspectNamespace
	cmdShareNamespace
	cmdConnect
	cmdPassNamespaces
	cmdPing
	cmdCopy
	cmdForwardPort
	cmdStatus
	cmdService
	cmdStopServer
	cmdUpgrade
	cmdRemoteUpgrade
	cmdConfig
	cmdRemoteConfig
	cmdCopySettings
	cmdHelp
)

type paletteCmd struct {
	id    cmdID
	label string
	// key is the key press that runs this command directly from the main menu
	// (matched against tea.KeyPressMsg.String()); hint is how that key is shown
	// beside the label. Both are empty for commands with no shortcut.
	key  string
	hint string
	// brief is what the command does, in a few words, shown dimmed after its
	// label; /help says more. It is short enough for the row not to wrap on a
	// phone (see TestModelCommandBriefsFitPhone).
	brief string
}

// palette holds the fixed commands. The /labels are fuzzy-matched like
// everything else (see rankItems), so typing the letters of a command in order
// surfaces it — "ds" finds /detach-session, "un" finds /use-namespace. Some
// also carry a direct shortcut (see cmdForKey), shown dimmed beside the label.
var palette = []paletteCmd{
	{cmdNewSession, "/new-session", "ctrl+t", "Ctrl-T", "start a session"},
	{cmdRenameSession, "/rename-session", "", "", "rename a session"},
	{cmdKillSession, "/kill-session", "", "", "end and delete a session"},
	{cmdHistory, "/history", "", "", "page session scrollback"},
	{cmdExportHistory, "/export-history", "", "", "save session scrollback"},
	{cmdClearHistory, "/clear-history", "", "", "wipe session scrollback"},
	{cmdDetachSession, "/detach-session", "ctrl+\\", "Ctrl-\\", "back to the menu"},
	{cmdExit, "/exit", "", "", "leave tm"},
	{cmdUseNamespace, "/use-namespace", "ctrl+g", "Ctrl-G", "switch or create"},
	{cmdDropNamespace, "/drop-namespace", "", "", "delete a namespace"},
	{cmdRenameNamespace, "/rename-namespace", "", "", "rename a namespace"},
	{cmdInspectNamespace, "/inspect-namespace", "", "", "how a namespace is doing"},
	{cmdInspectSession, "/inspect-session", "", "", "how a session is doing"},
	{cmdShareNamespace, "/share-namespace", "", "", "share with other machines"},
	{cmdConnect, "/connect", "", "", "add a shared namespace"},
	{cmdPassNamespaces, "/pass-namespaces", "", "", "from a machine to another"},
	{cmdPing, "/ping", "", "", "see if machines answer"},
	{cmdCopy, "/copy", "", "", "files between machines"},
	{cmdForwardPort, "/forward-port", "", "", "a port between machines"},
	{cmdStatus, "/status", "", "", "sessions, disk, server"},
	{cmdService, "/service", "", "", "start the server at login"},
	{cmdStopServer, "/stop-server", "", "", "sessions keep running"},
	{cmdUpgrade, "/self-upgrade", "", "", "install the latest tm"},
	{cmdRemoteUpgrade, "/remote-upgrade", "", "", "other machines' tm"},
	{cmdConfig, "/configure", "", "", "change tm's settings"},
	{cmdRemoteConfig, "/remote-configure", "", "", "other machines' settings"},
	{cmdCopySettings, "/copy-settings", "", "", "from a machine to others"},
	{cmdHelp, "/help", "", "", "keys and commands"},
}

// Commands is the commands the menu lists, as it labels them: "/new-session".
func Commands() []string {
	out := make([]string, 0, len(palette))
	for _, c := range palette {
		out = append(out, c.label)
	}

	return out
}

// paletteWidth is the widest command label, which every command's brief
// description lines up after.
var paletteWidth = sync.OnceValue(func() int {
	w := 0
	for _, c := range palette {
		w = max(w, lipgloss.Width(c.label))
	}

	return w
})

// cmdForKey maps a key press to the palette command it triggers directly, if
// any. It backs the main-menu shortcuts (see updatePick), so a key like Ctrl-\
// runs /detach-session without moving the cursor onto it first.
func cmdForKey(key string) (cmdID, bool) {
	for _, c := range palette {
		if c.key != "" && c.key == key {
			return c.id, true
		}
	}

	return 0, false
}

// menuPayload is the data attached to a main-menu row: either a command or a
// session.
type menuPayload struct {
	isCmd bool
	cmdID cmdID
	sess  proto.Session
}

// nsPayload is the data attached to a row of a namespace chooser: the
// namespace's id, and the label it is shown with.
type nsPayload struct{ id, label string }

// newNamespacePayload is the /use-namespace picker's "create" row: choosing it
// makes the typed namespace and switches to it. It folds what was a separate
// /new-namespace command into /use-namespace — typing a name no namespace has
// yet surfaces this row (see showNamespaces).
type newNamespacePayload struct{ name string }

// sessPayload is the data attached to a row of any session chooser — rename,
// kill, clear history, history (see showSessions): the session the command acts
// on (its namespace and id), its name, which prefills the rename prompt, and its
// label (see client.SessionNames), which names it in the notice printed
// afterwards.
type sessPayload struct{ ns, id, name, label string }

// currentHint marks the session this menu is framed inside in choosers that
// keep it (rename, kill, clear history), so it reads apart from the others —
// and picking it in the kill chooser, which also ends what is on this
// terminal, is a deliberate act.
const currentHint = "current"

// incompatibleHint marks a session an older tm started: its worker speaks
// another protocol, so it can't be attached to, only killed.
const incompatibleHint = "incompatible (old tm)"

// stoppedHint marks a session that doesn't run: its worker died and couldn't be
// restarted (see proto.Session.Stopped). Attaching to it tries again.
const stoppedHint = "stopped"

type mode int

const (
	modePick     mode = iota // a type-to-filter menu (main, namespace)
	modeInput                // a free-text prompt
	modeService              // what a /service action did
	modeUpgrade              // what /self-upgrade did, or that it is running
	modeProgress             // how far what other machines were asked to do is, which is waited out
)

// pickPurpose says what the active picker selects, so Enter dispatches correctly.
type pickPurpose int

const (
	pickMenu pickPurpose = iota
	pickRenameSession
	pickKillSession
	pickClearHistory
	pickHistory
	pickExportHistory
	pickInspectSession
	pickExportFormat
	pickExportDest
	pickExportOverwrite
	pickUseNamespace
	pickDropNamespace
	pickRenameNamespace
	pickInspectNamespace
	pickShare
	pickMachines
	pickMachinesToo
	pickPassTo
	pickPassNamespaces
	pickService
	pickSetting
	pickPing
	pickCopyFrom
	pickCopyWhich
	pickCopyTo
	pickInstallOn
	pickConnectFar
	pickNewSessionDir
	pickCopyWay
	pickCopySource
	pickCopyDest
	pickCopyOverwrite
	pickForwardWay
	pickForwardTarget
	pickUseConnected
)

// emptyName is what a prompt for a name says when nothing was typed.
const emptyName = "name cannot be empty"

type inputPurpose int

const (
	inputNewSession inputPurpose = iota
	inputRenameSession
	inputRenameNamespace
	inputConnect
	inputNameConnected
	inputForwardListen
	inputForwardName
	inputExportName
	inputSetting
	inputSudo
)

// Model is the Bubble Tea menu model.
type Model struct {
	api    client.API
	origin Origin
	// ns is the id of the namespace the menu is filtered to, or
	// proto.AllNamespaces for every session.
	ns string
	// saveNS remembers the namespace the user switches to, so the next tm opens
	// in it (see WithSaveNamespace); nil remembers nothing.
	saveNS func(ns string)
	// useRecent remembers that a row was used (see Recent); nil remembers
	// nothing. The picker holds what was used, most recent first.
	useRecent func(key string)
	// nsList is every namespace, and nsNames maps each one's id to the label it
	// is shown with (see client.DisplayNames). Both are refreshed whenever the
	// lists are rebuilt.
	nsList  []proto.Namespace
	nsNames map[string]string
	// events delivers the server's change events, or is nil when the API pushes
	// none (see waitEvent). closed ends the wait for them once the menu is done
	// (see Close).
	events <-chan proto.Event
	closed chan struct{}

	// curSession is the label of the session this tm is running inside (see
	// client.SessionNames), or "" when not launched from within a session. Shown
	// in the header as a nesting hint, and refreshed with the lists (see
	// refreshCurrent).
	curSession string
	// curSessionID is the id of that session, used to hide it from the attach list
	// (re-attaching to the session you are already in is a no-op), and
	// curSessionNS the namespace it lives in.
	curSessionID string
	curSessionNS string

	mode mode

	pick    picker
	pickFor pickPurpose
	// cursors is the row the cursor was on in each list when it was left (see
	// pickerItem.id), which going back to the list puts it on again (see
	// noteCursor and restoreCursor). The copies of a Model share it, so it is
	// replaced, never written to.
	cursors map[pickPurpose]string

	input        lineInput
	inputPurpose inputPurpose

	pendingNS string // the namespace of the session awaiting a new name
	pendingID string // session (or namespace) awaiting a new name
	// renameDirect is set while the session awaiting a new name was picked on
	// the main menu, with Ctrl-R, rather than from /rename-session's chooser:
	// it is where esc goes back to (see inputBack).
	renameDirect bool
	// newDir is the directory picked for the session being made, which its
	// name prompt shows and the session starts in (see showNewSessionDir).
	// dirHistory is the directories the user goes to often, which
	// the directory picker offers (see WithDirHistory).
	newDir     string
	dirHistory func() []string
	// tabbing is set while Tab steps through the directory picker's rows,
	// which stay as they were when it started (see completeDir).
	tabbing bool
	// dirNS is the namespace whose machine the directory picker looks at, ""
	// for this machine, and pickFiles is set while it lists files beside the
	// directories. far is what it has heard of other machines' directories
	// (see farDirs).
	dirNS     string
	pickFiles bool
	far       *farDirs
	// plan is the /copy being put together (see copy.go), and fwd the
	// /forward-port (see forward.go).
	plan Copy
	// export is the /export-history being put together (see export.go), and
	// exportDir the directory picked for its file.
	export    Export
	exportDir string
	fwd       forwardPlan
	// pass is the /pass-namespaces, the /copy-settings or the remote-install of
	// /service under way (see pass.go), and passGen
	// counts them, so what one that was given up still answers is told apart.
	pass    *passWalk
	passGen int
	// fleet is the /remote-upgrade or /remote-configure under way (see fleet.go),
	// and fleetGen numbers them likewise.
	fleet    *fleetWalk
	fleetGen int
	// sudo is the machines /service's remote-install asks for passwords for (see
	// remoteservice.go).
	sudo sudoWalk
	// conf is the /configure or /remote-configure being put together (see config.go).
	conf configPlan

	// pendingName is that session's (or namespace's) label as the rename prompt
	// opened, kept so the notice printed afterwards can name both sides of the
	// change.
	pendingName string

	// homes is the user's home directory on this machine, shown as "~" at the
	// head of the directories in the lists (see sessionDir), in each form it
	// has (see dirs.Homes).
	homes []string

	// width is the terminal width, used to size the boxes and the picker
	// content inside them (see setSize, box), and height how many rows it has, 0
	// when that isn't known, which the picker's list is kept within (see listRoom).
	width, height int

	// result is what the menu resolved to; app.Run reads it via Result after the
	// program exits and carries it out (attach, switch, or nothing).
	result Result

	// notices are the lines printed above the picker while this menu was open
	// (renames, kills, cleared histories — see printNotice). app.Run reads them
	// via Notices after the program exits: a menu opened over a session draws
	// below the shell's prompt, so tea.Println lands them below it too, where the
	// resumed session would overwrite them — the caller repositions them above
	// the prompt instead (see promptGuard).
	notices []string

	// below is the most rows the menu has taken at once — the notices it
	// printed, then its picker — since it opened (see Below).
	below int

	// stats is what the /status page shows, snapshotted when it opens.
	stats stats

	// address is the shared namespace address the address page last showed.
	address string
	// letIn is the machines let into the namespace the menu is in, as they were
	// listed to remove some, and removing the ids of those selected (see
	// openMachines).
	letIn    []proto.LetInMachine
	removing []string

	// svc is the login service /service manages, nil when there is none. The
	// action it last ran, and what that said, are what the service screen
	// shows; serviceBusy is set while the action runs.
	svc           Service
	serviceAction service.Action
	serviceLines  []string
	serviceBusy   bool

	// connecting is set while a /connect runs (see connect). joined is the
	// namespace it added, while the menu asks what to call it and whether to
	// use it.
	connecting bool
	joined     proto.Namespace

	// renaming is set while a namespace of another machine is being renamed
	// there (see renameNamespace).
	renaming bool

	// asked is what the menu waits for another machine to do or to say before
	// it goes on, nil for nothing, and held the keys pressed meanwhile (see
	// look and change).
	asked *request
	held  []tea.Msg

	// inspecting is the namespace /inspect-namespace, or Ctrl-I in
	// /use-namespace's list, is asking about.
	inspecting string

	// upgrader is what /self-upgrade installs the latest release with, nil when this
	// tm can't (see WithUpgrader). upgradeLines is what the upgrade screen
	// says once it is done; upgradeBusy is set while it runs.
	upgrader     Upgrader
	upgradeLines []string
	upgradeBusy  bool

	// clipboard reads the system clipboard for Ctrl-V (see readClipboard).
	clipboard func() (string, error)

	status string
	quit   bool
}

const (
	// minBoxWidth keeps a box drawable before the first WindowSizeMsg arrives and
	// on very narrow terminals.
	minBoxWidth = 24
	// ruleGlyph is what a box's horizontal edges are drawn with, and ruleLead
	// how many of them come before a title in the top one.
	ruleGlyph = "-"
	ruleLead  = 2
)

// Option is what a menu is made with that says which rows it opens with, or in
// what order: New lists them once every one is applied, as asking the server
// for them is most of what opening the menu takes.
type Option func(m *Model)

// New builds the menu model over api. It opens in the default namespace, unless
// one of opts says otherwise.
func New(api client.API, opts ...Option) Model {
	m := Model{
		api: api, input: newInput(menuPrompt), pick: newPicker(), clipboard: clipboard.ReadAll,
		closed: make(chan struct{}), dirHistory: dirs.Zoxide, far: newFarDirs(),
	}
	if sub, ok := api.(client.Subscriber); ok {
		m.events = sub.Events()
	}

	m.ns = m.defaultNamespace()
	m.homes = dirs.Homes()
	m.setSize(80, 0) // a sane default until the first WindowSizeMsg

	for _, opt := range opts {
		opt(&m)
	}

	m.showMenu()

	return m
}

// setSize records the terminal's size, h being 0 when it isn't known, and sizes
// the picker's input and list to it: a box has no sides, so its rows have all of
// the width.
func (m *Model) setSize(w, h int) {
	if w < minBoxWidth {
		w = minBoxWidth
	}

	m.width, m.height = w, h
	m.pick.setSize(w, m.listRoom(pickRows))
	m.input.SetWidth(w)
}

// newInput builds the single-line textarea used for every text field: the
// picker's filter and the free-text prompts. textarea is multi-line by nature,
// so it is pinned to one row with newlines disabled and the cursor-line
// highlight, line numbers and blink stripped for a plain "prompt text" look.
func newInput(prompt string) lineInput {
	ta := textarea.New()
	ta.Prompt = prompt
	ta.ShowLineNumbers = false
	ta.MaxHeight = 1
	ta.SetHeight(1)
	ta.KeyMap.InsertNewline.SetEnabled(false)
	// Ctrl-V is the menu's (see readClipboard): the textarea's own reads the
	// clipboard into a message of its own, which the menu would not route back.
	ta.KeyMap.Paste.SetEnabled(false)

	azure := lipgloss.Color("#00e6cb")

	s := ta.Styles()
	s.Cursor.Blink = false
	s.Focused.CursorLine = lipgloss.NewStyle()
	s.Blurred.CursorLine = lipgloss.NewStyle()
	s.Focused.Prompt = s.Focused.Prompt.Foreground(azure)
	s.Blurred.Prompt = s.Blurred.Prompt.Foreground(azure)
	ta.SetStyles(s)

	return lineInput{Model: ta}
}

// isWordRune reports whether r belongs to a word as wordKey sees them: letters
// and digits, the way readline's backward-word/forward-word define words.
func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// prevWordStart and nextWordEnd scan from col to the readline word boundary on
// either side: back to the start of the word to the left, forward past the end
// of the word to the right (see isWordRune).
func prevWordStart(val []rune, col int) int {
	for col > 0 && !isWordRune(val[col-1]) {
		col--
	}

	for col > 0 && isWordRune(val[col-1]) {
		col--
	}

	return col
}

func nextWordEnd(val []rune, col int) int {
	for col < len(val) && !isWordRune(val[col]) {
		col++
	}

	for col < len(val) && isWordRune(val[col]) {
		col++
	}

	return col
}

// wordKey intercepts the word keys for a single-line input, reporting whether
// it consumed the key: motion — option/alt+arrow, their ESC b/f forms
// (Terminal.app, VS Code), and the ctrl/meta+arrow variants other terminals
// send — and deletion — option+backspace and alt+d/alt+delete, with the same
// ctrl/meta variants. The textarea's built-in word handling breaks on
// whitespace alone, and the values these inputs hold — session names, filter
// queries — separate words with punctuation ("ysmood/tm-2"), so its word
// motion read as jump-to-start/end and its word deletes ate the whole value.
// A word here is readline's — a run of letters and digits — so a delete over
// "test/test" takes only the last "test". Ctrl-W is included: it is what
// several terminals (iTerm2's natural-editing preset among them) send for
// option+backspace, so it must not fall through to the textarea's
// whitespace-only delete.
func wordKey(in *textarea.Model, msg tea.KeyPressMsg) bool {
	val := []rune(in.Value())
	col := max(0, min(in.Column(), len(val)))

	switch msg.String() {
	case "alt+left", "alt+b", "ctrl+left", "meta+left":
		in.SetCursorColumn(prevWordStart(val, col))
	case "alt+right", "alt+f", "ctrl+right", "meta+right":
		in.SetCursorColumn(nextWordEnd(val, col))
	case "alt+backspace", "ctrl+backspace", "meta+backspace", "ctrl+w":
		start := prevWordStart(val, col)
		in.SetValue(string(val[:start]) + string(val[col:]))
		in.SetCursorColumn(start)
	case "alt+delete", "alt+d", "ctrl+delete", "meta+delete":
		in.SetValue(string(val[:col]) + string(val[nextWordEnd(val, col):]))
		in.SetCursorColumn(col)
	default:
		return false
	}

	return true
}

// framesPerSecond is how often the menu and the pager may draw: the most Bubble
// Tea does. What a key does waits for the next frame, and so does the first one.
const framesPerSecond = 120

// NewProgram is the program that runs the menu, or the pager, m.
func NewProgram(m tea.Model) *tea.Program {
	return tea.NewProgram(m, tea.WithFPS(framesPerSecond))
}

// Init satisfies tea.Model.
func (m Model) Init() tea.Cmd { return m.waitEvent() }

// eventMsg carries a change event from the server into the menu.
type eventMsg proto.Event

// waitEvent waits for the next change event, when the API pushes them (see
// client.Subscriber), so the menu updates live — a session made, renamed or
// ended from another terminal, or another machine, shows up at once.
func (m Model) waitEvent() tea.Cmd {
	if m.events == nil {
		return nil
	}

	ch, closed := m.events, m.closed

	return func() tea.Msg {
		select {
		case ev, ok := <-ch:
			if !ok {
				return nil
			}

			return eventMsg(ev)
		case <-closed:
			return nil
		}
	}
}

// Close stops the menu waiting for change events, once its program has
// returned, and tells the server it shows no namespace any more. The events
// come on the API's one channel, which every menu tm opens reads in turn, and
// Bubble Tea leaves a command running when its program quits: without this,
// the wait of a menu that was left for a session would take the next event
// from the menu opened after it, which would then miss the change — a session
// that ended while attached, say.
func (m Model) Close() {
	m.watch("")

	if m.closed == nil {
		return
	}

	select {
	case <-m.closed:
	default:
		close(m.closed)
	}
}

// onEvent refreshes what the menu shows after a change event. Only the lists
// are refetched, with the query and cursor kept; a prompt or a screen being
// read is left alone. A server that stopped ends the menu.
func (m Model) onEvent(ev eventMsg) (tea.Model, tea.Cmd) {
	if ev.Kind == proto.EventBye && ev.Reason == proto.ByeStopping {
		m.result = Result{Action: ActionServerStopped}
		m.quit = true

		return m, tea.Quit
	}

	m.namespaces()
	m.refreshCurrent()

	if m.mode == modePick && m.pickFor == pickMenu {
		m.pick.refresh(m.menuItems())
	}

	return m, m.waitEvent()
}

// menuItems builds the main menu: the sessions in the active namespace first
// (attaching is the common action, so they sit at the top and the cursor starts
// on one), followed by the fixed commands, each group led by what was used
// most recently (see rankItems). Ranking is independent of this order,
// so fuzzy-typing a command's letters still surfaces it. The session
// this tm is running inside is left out — you are already attached to it, so
// re-selecting it would do nothing useful.
func (m *Model) menuItems() []pickerItem {
	items := make([]pickerItem, 0, len(palette)+8)

	sessions, _ := m.api.Sessions(m.ns)
	names := client.SessionNames(sessions)

	for _, s := range sessions {
		if s.ID == m.curSessionID {
			continue
		}

		item := m.sessionRow(s, names)
		item.payload = menuPayload{sess: s}

		switch {
		case s.Incompatible:
			item.hint = incompatibleHint
		case s.Stopped != "":
			item.hint = stoppedHint
		}

		items = append(items, item)
	}

	alignDescs(items)

	for _, c := range palette {
		if !m.offers(c.id) {
			continue
		}

		item := pickerItem{
			label:      c.label,
			isCmd:      true,
			hint:       c.hint,
			desc:       c.brief,
			brief:      true,
			labelWidth: paletteWidth(),
			key:        commandKey(c),
			payload:    menuPayload{isCmd: true, cmdID: c.id},
		}
		// /exit's keys, top level only (esc resumes the session when the menu is
		// open over one). Ctrl-\ always leaves — with no session to detach from it
		// falls through to /exit — and esc and Ctrl-D (VEOF) end the menu on an
		// empty filter, but Ctrl-D is a no-op once a query is typed — so react to
		// the query and drop it once there is content.
		if c.id == cmdExit && m.curSession == "" {
			item.hintFn = func(query string) string {
				if query == "" {
					return "Ctrl-\\, esc or Ctrl-D"
				}

				return "Ctrl-\\ or esc"
			}
		}

		items = append(items, item)
	}

	return items
}

// sessionRow is how a session reads as a list row: its label among the listed
// sessions (see client.SessionNames), carrying its namespace in the "*" (all
// sessions) view where names from different namespaces sit side by side — one
// on another machine after its mark, as in the header (see remoteMark). A query
// finds it by its directory too, and in that view by its namespace and the host
// that one is on.
func (m *Model) sessionRow(s proto.Session, names map[string]string) pickerItem {
	name, dir := names[s.ID], m.sessionDir(s)
	it := pickerItem{
		label: name, text: name, also: []string{dir}, desc: dir, descForward: s.Forward != nil, key: sessionKey(s.ID),
		peer: s.Peer != "",
	}

	if m.ns != proto.AllNamespaces {
		return it
	}

	ns := m.nsLabel(s.Namespace)
	it.also = append(it.also, ns)

	if n, ok := m.nsByID(s.Namespace); ok && n.IsRemote() {
		it.also = append(it.also, hostOf(n)...)
		it.mark, it.markAt = markOf(n), len(name+"  (")
		ns = it.mark.glyph() + " " + ns
	}

	it.label = name + "  (" + ns + ")"

	return it
}

// refreshCurrent relabels the session this menu is framed inside, which a rename
// changes, and so does another session of its namespace taking or giving up the
// same name.
func (m *Model) refreshCurrent() {
	if m.curSession != "" {
		m.curSession = m.sessionName(m.curSessionNS, m.curSessionID, m.curSession)
	}
}

// sessionName is the label of session id (see client.SessionLabel), or name
// when it can't be looked up.
func (m *Model) sessionName(ns, id, name string) string {
	if l, err := client.SessionLabel(m.api, ns, id); err == nil {
		return l
	}

	return name
}

// offers reports whether the menu lists command id as things are.
func (m *Model) offers(id cmdID) bool {
	switch id {
	case cmdDetachSession:
		// /detach-session only makes sense from within a session: at the top level
		// there is nothing to detach from, so the row is dropped and its Ctrl-\ key
		// acts as /exit instead (see cmdForKey's caller), advertised on that row.
		return m.curSession != ""
	case cmdCopy:
		// /copy is between this machine and another: with no namespace of
		// another machine connected there is nowhere to copy to or from.
		return len(m.copyTargets()) > 0
	case cmdForwardPort:
		// /forward-port is between this machine and another, likewise.
		return len(m.copyTargets()) > 0
	case cmdPassNamespaces, cmdPing, cmdCopySettings, cmdRemoteUpgrade, cmdRemoteConfig:
		// /pass-namespaces and /copy-settings are between machines, likewise, and
		// /remote-upgrade and /remote-configure are for the others.
		return len(m.remotes()) > 0
	default:
		return true
	}
}

// namespaces lists every namespace, refreshing the labels they are shown with.
func (m *Model) namespaces() []proto.Namespace {
	list, err := m.api.Namespaces()
	if err != nil {
		m.status = err.Error()
	}

	m.nsList = list
	m.nsNames = client.DisplayNames(list)

	return list
}

// nsLabel is how the namespace with the given id is shown: its display name, "*"
// for the all-sessions view, or the id itself when it is unknown.
func (m *Model) nsLabel(id string) string {
	if id == proto.AllNamespaces {
		return id
	}

	if m.nsNames == nil {
		m.namespaces()
	}

	if l, ok := m.nsNames[id]; ok {
		return l
	}

	return id
}

// sessionDir is the directory a session's row shows after its name: where its
// shell is working now (see proto.Session.Cwd), with the home directory
// abbreviated to "~": that of the session's own machine, which says which it
// is. An older tm there doesn't, and the path is shown whole.
func (m *Model) sessionDir(s proto.Session) string {
	// One that forwards a port has no directory to speak of: what it forwards
	// is what tells it from the others.
	if s.Forward != nil {
		return m.forwardOf(s)
	}

	if m.remoteNS(s.Namespace) != "" {
		return dirs.Short(s.Cwd, []string{s.Home}, anySep)
	}

	return dirs.Short(s.Cwd, m.homes, string(filepath.Separator))
}

// showMenu returns to the main command/session list.
func (m *Model) showMenu() {
	m.watch(m.ns)
	m.namespaces()
	m.refreshCurrent()
	m.mode = modePick
	m.pickFor = pickMenu
	m.pick.setItems(m.menuItems())
	m.pick.setNarrow(commandsOnly)
}

// watch tells the server which namespace the menu shows, ns, or "" that it
// shows none any more (see Close): a namespace of another machine stays
// connected while a menu shows it, and is let go a while after.
func (m *Model) watch(ns string) {
	if sub, ok := m.api.(client.Subscriber); ok {
		sub.Watch(ns)
	}
}

// commandsOnly narrows the main menu to its commands once the query starts
// with "/", which every command does: the sessions leave the list, and "/"
// alone lists all the commands, most recently used first. With nothing to
// tell them apart from, the commands are drawn in a name's color rather than
// dimmed.
func commandsOnly(query string, all []pickerItem) (string, []pickerItem) {
	if !strings.HasPrefix(query, "/") {
		return query, all
	}

	cmds := slices.DeleteFunc(slices.Clone(all), func(it pickerItem) bool { return !it.isCmd })
	for i := range cmds {
		cmds[i].plain = true
	}

	if query == "/" {
		query = ""
	}

	return query, cmds
}

// openPicker lists items to pick from for p. The prompt says what is being done,
// since the command that opened the list is no longer on screen: only the main
// menu, which does nothing by itself, has tm's own (menuPrompt).
func (m *Model) openPicker(p pickPurpose, prompt string, items []pickerItem) {
	m.mode = modePick
	m.pickFor = p
	m.pick.setItems(items)
	m.pick.input.Prompt = prompt + " "
}

// chooserPrompts is what the session and the namespace choosers ask for (see
// showSessions and showNamespaces).
var chooserPrompts = map[pickPurpose]string{
	pickRenameSession:    "Rename session:",
	pickKillSession:      "Kill session:",
	pickClearHistory:     "Clear history of:",
	pickHistory:          "Show history of:",
	pickExportHistory:    "Export history of:",
	pickInspectSession:   "Inspect session:",
	pickUseNamespace:     "Use namespace:",
	pickDropNamespace:    "Drop namespace:",
	pickRenameNamespace:  "Rename namespace:",
	pickInspectNamespace: "Inspect namespace:",
}

// showSessions opens one of the session choosers — the pickers that ask which
// session a command acts on: /rename-session, /kill-session, /clear-history,
// /history, /export-history, /inspect-session. All of them list the same thing (every session in the active
// namespace), so they are one picker parameterized by what the pick is for.
//
// Unlike the main attach list they keep the session this tm is running inside,
// marked "current". That is deliberate for each: renaming or clearing the
// session you are in is the common case (a secret was just echoed there) and
// neither disturbs what is on screen; paging your own history restores
// the terminal on quit; and killing it, which does end what this terminal shows
// (see ActionKillCurrent), is how a stuck shell gets put down without leaving it
// first.
//
// It reports false when the namespace holds no sessions, so the caller says so
// rather than opening an empty picker.
func (m *Model) showSessions(p pickPurpose) bool {
	sessions, _ := m.api.Sessions(m.ns)
	if len(sessions) == 0 {
		return false
	}

	items := make([]pickerItem, 0, len(sessions))
	names := client.SessionNames(sessions)

	for _, s := range sessions {
		item := m.sessionRow(s, names)
		item.payload = sessPayload{ns: s.Namespace, id: s.ID, name: s.Name, label: names[s.ID]}

		switch {
		case s.ID == m.curSessionID:
			item.hint = currentHint
		case s.Stopped != "":
			item.hint = stoppedHint
		}

		items = append(items, item)
	}

	alignDescs(items)
	m.openPicker(p, chooserPrompts[p], items)

	return true
}

// showNamespaces opens one of the namespace choosers: /use-namespace,
// /drop-namespace, /rename-namespace or /inspect-namespace. What was still being
// asked for a list opened before (see inspectNamespace) is dropped.
func (m *Model) showNamespaces(p pickPurpose) {
	m.inspecting = ""

	list := m.namespaces()
	names := make([]string, 0, len(list))

	var items []pickerItem
	if p == pickUseNamespace {
		items = append(items, pickerItem{
			label: proto.AllNamespaces, text: "* " + allNote, key: nsKey(proto.AllNamespaces),
			payload: nsPayload{id: proto.AllNamespaces, label: proto.AllNamespaces},
			desc:    strings.Join(m.inIt(proto.AllNamespaces, []string{allNote}), ", "), markAt: -1,
		})
	}

	for _, n := range list {
		names = append(names, n.Name)

		// The default namespace can't be dropped, so it is not offered.
		if p == pickDropNamespace && n.Default {
			continue
		}

		label := m.nsLabel(n.ID)
		items = append(items, pickerItem{
			label: label, also: hostOf(n), key: nsKey(n.ID), payload: nsPayload{id: n.ID, label: label},
			desc: m.nsDesc(n), mark: markOf(n), markAt: -1,
		})
	}

	alignDescs(items)
	m.openPicker(p, chooserPrompts[p], items)

	// /use-namespace also creates: typing a name no namespace has yet surfaces a
	// row that makes it and switches to it, so there is no separate /new-namespace
	// command. The row tracks the query, so it disappears once the name matches an
	// existing namespace exactly.
	if p == pickUseNamespace {
		m.pick.setExtra(func(q string) []pickerItem {
			q = strings.TrimSpace(q)
			if q == "" || slices.Contains(names, q) {
				return nil
			}

			return []pickerItem{{
				label:   "/new-namespace " + q,
				isCmd:   true,
				payload: newNamespacePayload{name: q},
			}}
		})
	}
}

// Update satisfies tea.Model. Whatever a picker found it has to ask a
// machine, handling the message, is asked once it is handled (see farDirs).
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)

	if ask := m.far.send(m.api); ask != nil {
		cmd = tea.Batch(cmd, ask)
	}

	// What was on screen when the message came, and what it leaves there.
	if after, ok := next.(Model); ok {
		after.still(msg)
		after.below = max(m.below, m.rows(), after.rows())
		next = after
	}

	return next, cmd
}

// rows is how many rows the menu takes as it is: the notices it has printed,
// which stay above its picker, then the picker.
func (m Model) rows() int {
	rows := len(m.notices)

	if content := m.View().Content; content != "" {
		rows += strings.Count(content, "\n") + 1
	}

	return rows
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		m.pick.dots.tick(msg.at)

		return m, msg.rest
	case answered:
		return m.onAnswered(msg)
	case tea.WindowSizeMsg:
		m.setSize(msg.Width, msg.Height)

		return m, nil
	case eventMsg:
		return m.onEvent(msg)
	case serviceDone:
		return m.onServiceDone(msg)
	case upgradeDone:
		return m.onUpgradeDone(msg)
	case connectDone, renameDone, inspected:
		return m.onNamespaceDone(msg)
	case passMachineMsg, passDoneMsg, fleetMachineMsg, fleetDoneMsg:
		return m.onMachineDone(msg)
	case addressDone:
		return m.onAddressDone(msg)
	case farMsg:
		return m.onFar(msg)
	case tea.PasteMsg:
		return m.onPaste(msg)
	case clipboardFailed:
		m.status = cantPaste(msg.err)

		return m, nil
	case tea.KeyPressMsg:
		return m.onKey(msg)
	}

	return m, nil
}

// onNamespaceDone takes what the command about one namespace that ran in the
// background came to.
func (m Model) onNamespaceDone(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case connectDone:
		return m.onConnectDone(msg)
	case renameDone:
		return m.onRenameDone(msg)
	case inspected:
		return m.onInspected(msg)
	}

	return m, nil
}

// onMachineDone takes what a machine that /pass-namespaces, /remote-upgrade or
// /remote-configure asked said, or did.
func (m Model) onMachineDone(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case passMachineMsg:
		return m.onPassMachine(msg)
	case passDoneMsg:
		return m.onPassDone(msg)
	case fleetMachineMsg:
		return m.onFleetMachine(msg)
	case fleetDoneMsg:
		return m.onFleetDone(msg)
	}

	return m, nil
}

// onKey handles a key press: the keys that act the same on every screen, then
// what the screen being shown does with it.
func (m Model) onKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.String() == keyCtrlC {
		m.quit = true

		return m, tea.Quit
	}

	if m.asked != nil {
		return m.whileAsked(msg), nil
	}

	if msg.String() == keyCtrlV && (m.mode == modePick || m.mode == modeInput) {
		return m, m.readClipboard()
	}

	switch m.mode {
	case modePick:
		return m.updatePick(msg)
	case modeInput:
		return m.updateInput(msg)
	case modeService:
		// Any key goes back to /service's list, or to the main menu while the
		// action runs: only one does at a time.
		busy := m.serviceBusy
		m.showMenu()

		if !busy {
			m.showService()
		}

		m.restoreCursor()
	case modeUpgrade:
		// The upgrade ends by restarting tm, so it is waited out.
		if !m.upgradeBusy {
			m.showMenu()
			m.restoreCursor()
		}
	case modeProgress:
		// What is waited for on other machines takes no key but esc.
		if msg.String() == keyEsc {
			return m.back()
		}
	}

	return m, nil
}

// onPaste puts pasted text into the input that has the focus: the picker's
// filter or a prompt. Bubble Tea turns on the terminal's bracketed paste — on
// Windows too, where it asks the console for VT input — so a paste the terminal
// makes (Cmd-V, Ctrl-Shift-V, Windows Terminal's Ctrl-V, a middle click) arrives
// as one PasteMsg rather than as key presses, and so does Ctrl-V's read of the
// clipboard (see readClipboard). The screens with no input drop it. A terminal
// without bracketed paste types the text instead, which the inputs take as
// typing.
func (m Model) onPaste(msg tea.PasteMsg) (tea.Model, tea.Cmd) {
	if m.asked != nil {
		return m.whileAsked(msg), nil
	}

	text := oneLine(msg.Content)
	if text == "" {
		return m, nil
	}

	switch m.mode {
	case modePick:
		m.tabbing = false // it goes on from what Tab filled in, as typing does
		m.pick.paste(text)
	case modeInput:
		m.input.InsertString(text)
	case modeService, modeUpgrade, modeProgress:
	}

	return m, nil
}

// oneLine fits pasted text to a single-line input the way a browser's text
// field does: its line breaks are dropped, so a newline copied along with a line
// goes, and a line the terminal wrapped joins back up.
func oneLine(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

// clipboardFailed reports a Ctrl-V that could not read the clipboard.
type clipboardFailed struct{ err error }

func cantPaste(err error) string { return "can't read the clipboard: " + err.Error() }

// readClipboard reads the system clipboard for Ctrl-V and hands it on as a
// paste (see onPaste). It is for the terminals that send Ctrl-V to the app
// rather than pasting themselves, as most on Linux and Terminal.app do; it
// reads the clipboard through the system's own API on macOS and Windows, and
// through wl-paste, xclip or xsel on Linux. That is the clipboard of the machine
// tm runs on, so over ssh it is the terminal's own paste that brings the
// user's; a failed read says why in the header.
func (m Model) readClipboard() tea.Cmd { return pasteFrom(m.clipboard) }

// pasteFrom is readClipboard for the clipboard read reads.
func pasteFrom(read func() (string, error)) tea.Cmd {
	return func() tea.Msg {
		text, err := read()
		if err != nil {
			return clipboardFailed{err}
		}

		return tea.PasteMsg{Content: text}
	}
}

// attach resolves a chosen session into the menu's Result and quits. It never
// runs the relay or switches here: app.Run does that once the menu has fully torn
// down, so the inline picker is erased before the target session's output lands
// (like fzf clearing its prompt on exit). Inside a session the pick switches that
// session's relay; otherwise it attaches a relay on this terminal. Either way the
// session's last window of output is replayed on arrival — there is no history to
// choose from, so picking a session is one keypress.
func (m Model) attach(ns, id string) (Model, tea.Cmd) {
	action := ActionAttach
	if m.curSession != "" {
		action = ActionSwitch
	}

	m.use(sessionKey(id))

	m.result = Result{Action: action, NS: ns, ID: id}
	m.quit = true

	return m, tea.Quit
}

// Result reports what the user resolved the menu to. It is meaningful once the
// program has exited; app.Run reads it to attach, switch, or just leave tm.
func (m Model) Result() Result { return m.result }

// Notices reports the lines this menu printed above its picker (renames, kills,
// cleared histories), in order. Meaningful once the program has exited; app.Run
// uses them to fix the notices' position when the menu was drawn over a live
// session's prompt.
func (m Model) Notices() []string { return m.notices }

// Below reports the most rows the menu took at once while it was open, its
// notices included. A menu opened over a session draws under the shell's
// prompt, and a prompt near the bottom of the terminal is scrolled up to make
// that room; app.Run finds from this where the prompt went (see promptGuard).
// A picker that was replaced before it was drawn counts too, so this is never
// less than what was on screen.
func (m Model) Below() int { return max(m.below, m.rows()) }

// printNotice prints line above the picker, where it stays in the scrollback.
// tea.Println lands the line unmanaged by the program, so it survives the
// picker's redraws and its teardown — the same trail the attach/detach notices
// leave. The line is recorded too (see Notices): a menu opened over a session
// draws below the shell's prompt, so tea.Println lands it below the prompt as
// well, where the resumed session's next output would overwrite it — app.Run
// repositions the recorded rows above the prompt instead. A line longer than
// the terminal is wide is broken into rows here (see WrapLine), a cell short
// of the width, and recorded row by row: that repositioning counts rows, and
// what the terminal's own wrapping would make of the line can't be counted on.
func (m *Model) printNotice(line string) tea.Cmd {
	rows := WrapLine(line, m.width-1)
	m.notices = append(m.notices, rows...)

	return tea.Println(strings.Join(rows, "\n"))
}

// WithSize lays the menu out for a terminal of w columns and h rows from its
// first frame on. Bubble Tea says how large the terminal is only after it has
// laid out a first frame, for the 80 columns a menu not told otherwise assumes,
// and any number of rows: what wraps at 80 and not at the real width, or doesn't
// fit in the real height, makes that frame taller than the menu is, and — when it
// is drawn before the real one replaces it — scrolls the screen further than the
// menu needs.
func (m Model) WithSize(w, h int) Model {
	m.setSize(w, h)

	return m
}

// WithStatus returns the model with a status line set, used to carry a note
// (e.g. a reaped dead session) into a freshly opened menu.
func (m Model) WithStatus(s string) Model {
	m.status = s

	return m
}

// InNamespace opens the menu filtered to ns instead of the default namespace:
// the one TM_NAMESPACE names, the one the menu was last switched to, or the one
// a menu this tm showed before ended in. New sessions created from the menu then
// land in ns (see targetNamespace). A namespace that is gone — dropped meanwhile
// — leaves the menu in the default one.
func InNamespace(ns string) Option {
	return func(m *Model) {
		if _, ok := m.nsByID(ns); ok || ns == proto.AllNamespaces {
			m.ns = ns
		}
	}
}

// WithList opens the menu in list l, as its command opens it, with the cursor
// on the row it was on: leaving what a row showed — a page, a history — goes
// back to the list the row was picked from (see Result.Back), and esc goes on
// from there. A list that has nothing left to show is the main menu instead.
func (m Model) WithList(l List) Model {
	m.cursors = l.cursors

	switch l.pick {
	case pickUseNamespace, pickInspectNamespace:
		m.showNamespaces(l.pick)
	case pickInspectSession, pickHistory:
		m.showSessions(l.pick)
	case pickService:
		m.showService()
	case pickPing:
		m.showPing()
	default:
	}

	m.restoreCursor()

	return m
}

// here is the list the menu is in, for it to reopen in (see WithList).
func (m Model) here() List { return List{pick: m.pickFor, cursors: m.cursors} }

// noteCursor notes the row with id as the one the cursor was on in the list
// shown, for the way back to it.
func (m *Model) noteCursor(id string) {
	cursors := make(map[pickPurpose]string, len(m.cursors)+1)
	maps.Copy(cursors, m.cursors)
	cursors[m.pickFor] = id
	m.cursors = cursors
}

// restoreCursor puts the cursor of the list just gone back to on the row it was
// on when the list was left, wherever that is now: having been used, it may
// lead the list. When it is gone, the cursor stays on the first row.
func (m *Model) restoreCursor() { m.pick.restore(m.cursors[m.pickFor]) }

// WithSaveNamespace gives the menu what remembers the namespace the user
// switches to — by picking or creating one, connecting to one, or dropping the
// one the menu is in — so the next tm opens in it.
func (m Model) WithSaveNamespace(save func(ns string)) Model {
	m.saveNS = save

	return m
}

// Namespace is the namespace the menu ended in: its id, or proto.AllNamespaces.
// app.Run reopens the next menu in it, so returning from a session keeps the
// namespace on screen.
func (m Model) Namespace() string { return m.ns }

// useNamespace switches the menu to namespace ns at the user's request, and
// remembers it for the next tm.
func (m *Model) useNamespace(ns string) {
	m.ns = ns
	m.use(nsKey(ns))

	if m.saveNS != nil {
		m.saveNS(ns)
	}
}

// WithOrigin records where the client running the menu was started, which is
// what a session it creates starts from.
func (m Model) WithOrigin(o Origin) Model {
	m.origin = o

	return m
}

// OverSession frames the menu as running inside the given session (in
// namespace ns): the header hint, hiding the current session from the list, and
// esc meaning "back to it". app.Run sets it for a tm launched from a session's
// shell ($TM_SESSION), and when Ctrl-\ reopens the menu from the relay.
//
// The menu stays in the namespace it was in, whichever namespace the session
// is of: only the user switches it (see useNamespace), and attaching to a
// session of another — one /forward-port starts, one picked in the "*" view —
// is no switch. A tm launched from a session's shell opens in the session's
// namespace all the same, which TM_NAMESPACE there names.
func OverSession(ns, id, name string) Option {
	return func(m *Model) { m.curSessionNS, m.curSessionID, m.curSession = ns, id, name }
}

// Key names compared against tea.KeyMsg.String().
const (
	keyEsc   = "esc"
	keyEnter = "enter"
	keyCtrlC = "ctrl+c"
	keyCtrlD = "ctrl+d"
	keyCtrlI = "ctrl+i"
	keyCtrlR = "ctrl+r"
	keyCtrlV = "ctrl+v"
	keyTab   = "tab"
	keyHome  = "home"
	keyEnd   = "end"

	keyBackspace = "backspace"
	keyDelete    = "delete"
)

func (m Model) updatePick(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Whatever the key opens, going back from it is to this row.
	it, _ := m.pick.selected()
	m.noteCursor(it.id())
	m.pick.awaited = ""

	// Command shortcuts fire only on the main menu, where the /commands
	// live; the scrollback and namespace sub-pickers keep these keys for
	// navigation and text entry. Checked before the picker sees the key so a
	// shortcut acts even mid-query (e.g. Ctrl-\ detaches while a filter is typed).
	if m.pickFor == pickMenu {
		if id, ok := cmdForKey(msg.String()); ok {
			// At the top level /detach-session is not offered — there is nothing to
			// detach from — so its Ctrl-\ runs /exit, the binding the menu advertises
			// on that row.
			if id == cmdDetachSession && m.curSession == "" {
				id = cmdExit
			}

			return m.selectMenu(menuPayload{isCmd: true, cmdID: id})
		}
	}

	if next, cmd, ok := m.highlightedKey(msg); ok {
		return next, cmd
	}

	if m.dirPicking() && m.dirPickKey(msg) {
		return m, nil
	}

	action, cmd := m.pick.update(msg)
	if m.pick.multi && action == pickNothing {
		m.status = m.pick.multiHint()
	}

	switch action {
	case pickCanceled:
		return m.back()
	case pickSelected:
		it, ok := m.pick.selected()
		if !ok {
			m.noRow()

			return m, nil
		}

		return m.selectPicked(it)
	case pickNothing:
	}

	return m, cmd
}

// highlightedKey handles the keys that act on what the cursor is on, reporting
// whether msg is one: Ctrl-R and Ctrl-I on the main menu (see
// highlightedSessionKey), and Ctrl-I in /use-namespace's list.
func (m Model) highlightedKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd, bool) {
	key := msg.String()

	switch {
	case m.pickFor == pickMenu && (key == keyCtrlR || inspectKey(key)):
		next, cmd := m.highlightedSessionKey(key)

		return next, cmd, true
	case m.pickFor == pickUseNamespace && inspectKey(key):
		next, cmd := m.inspectHighlightedNamespace()

		return next, cmd, true
	}

	return m, nil, false
}

// highlightedSessionKey acts on the session the cursor is on, on the main menu:
// Ctrl-R asks for its new name and Ctrl-I pages how it is doing, as picking it
// from the chooser of /rename-session or /inspect-session does. On a command
// they do nothing.
func (m Model) highlightedSessionKey(key string) (tea.Model, tea.Cmd) {
	it, ok := m.pick.selected()
	if !ok {
		return m, nil
	}

	row, ok := it.payload.(menuPayload)
	if !ok || row.isCmd {
		return m, nil
	}

	m.use(it.key)

	s := row.sess
	p := sessPayload{ns: s.Namespace, id: s.ID, name: s.Name, label: m.sessionName(s.Namespace, s.ID, s.Name)}

	if key == keyCtrlR {
		m.askSessionName(p)
		m.renameDirect = true

		return m, nil
	}

	return m.inspectSession(p)
}

// inspectKey reports whether key is Ctrl-I, which inspects what the cursor is
// on, on the main menu and in /use-namespace's list. Most terminals send it as
// Tab, which does nothing else in either, so Tab is taken as it.
func inspectKey(key string) bool { return key == keyCtrlI || key == keyTab }

// inspectHighlightedNamespace is Ctrl-I in /use-namespace's list: it pages how
// the namespace the cursor is on is doing, as picking it from
// /inspect-namespace's list does. On the rows that are no namespace — "*", and
// the one that creates one — it does nothing.
func (m Model) inspectHighlightedNamespace() (tea.Model, tea.Cmd) {
	it, ok := m.pick.selected()
	if !ok {
		return m, nil
	}

	p, ok := it.payload.(nsPayload)
	if !ok || p.id == proto.AllNamespaces {
		return m, nil
	}

	m.use(it.key)

	return m.inspectNamespace(p)
}

// askSessionName asks for the new name of session p, the one it has filled in.
func (m *Model) askSessionName(p sessPayload) {
	m.pendingNS, m.pendingID, m.pendingName = p.ns, p.id, p.label
	m.renameDirect = false
	m.enterInput(inputRenameSession, "Rename session to:", p.name)
}

func (m Model) selectPicked(it pickerItem) (tea.Model, tea.Cmd) {
	m.use(it.key)

	// Each picker holds one payload type, set right where its items are built,
	// so these assertions hold by construction; the ok-checks just keep the
	// dispatch total.
	switch m.pickFor {
	case pickMenu:
		if p, ok := it.payload.(menuPayload); ok {
			return m.selectMenu(p)
		}
	case pickRenameSession, pickKillSession, pickClearHistory, pickHistory, pickExportHistory, pickInspectSession:
		if p, ok := it.payload.(sessPayload); ok {
			return m.selectSession(p)
		}
	case pickUseNamespace:
		return m.selectNamespace(it.payload)
	case pickDropNamespace, pickRenameNamespace, pickInspectNamespace:
		if p, ok := it.payload.(nsPayload); ok {
			return m.selectNamespaceTarget(p)
		}
	case pickShare:
		if a, ok := it.payload.(shareAction); ok {
			return m.selectShare(a)
		}
	case pickMachines:
		return m.selectMachines()
	case pickMachinesToo:
		too, _ := it.payload.(bool)

		return m.removeMachines(too)
	case pickService:
		return m.selectServiceRow(it.payload)
	case pickSetting, pickPing:
		return m.selectSettingOrPing(it.payload)
	case pickNewSessionDir, pickCopyWay, pickCopySource, pickCopyDest, pickCopyOverwrite,
		pickPassTo, pickPassNamespaces, pickCopyFrom, pickCopyWhich, pickCopyTo, pickInstallOn,
		pickConnectFar, pickForwardWay, pickForwardTarget, pickExportFormat, pickExportDest, pickExportOverwrite,
		pickUseConnected:
		return m.selectStep(it.payload)
	}

	return m, nil
}

// selectSettingOrPing takes the row picked in the list of settings, or in /ping's.
func (m Model) selectSettingOrPing(payload any) (tea.Model, tea.Cmd) {
	switch p := payload.(type) {
	case proto.Setting:
		return m.selectSetting(p)
	case string:
		return m.ping(p)
	}

	return m, nil
}

// selectStep takes the row picked in a step of /new-session, /copy,
// /forward-port, /pass-namespaces, /copy-settings, /service's remote-install,
// /export-history or /connect, and opens the next.
func (m Model) selectStep(payload any) (tea.Model, tea.Cmd) {
	switch m.pickFor {
	case pickUseConnected:
		use, _ := payload.(bool)
		m.useConnected(use)

		return m, nil
	case pickNewSessionDir:
		return m.selectNewSessionDir(payload)
	case pickPassTo, pickPassNamespaces:
		return m.selectPass(payload)
	case pickCopyFrom, pickCopyWhich, pickCopyTo:
		return m.selectCopySettings(payload)
	case pickInstallOn:
		return m.installSelected()
	case pickConnectFar:
		use, _ := payload.(bool)

		return m.connectFar(use)
	case pickForwardWay, pickForwardTarget:
		m.selectForward(payload)

		return m, nil
	case pickExportFormat, pickExportDest, pickExportOverwrite:
		return m.selectExport(payload)
	default:
		return m.selectCopy(payload)
	}
}

// selectSession carries out a pick from one of the session choosers (see
// showSessions), dispatching on what that chooser was opened for: a rename opens
// the name prompt prefilled with the current name, the rest act on the session.
func (m Model) selectSession(p sessPayload) (tea.Model, tea.Cmd) {
	switch m.pickFor {
	case pickRenameSession:
		m.askSessionName(p)
	case pickKillSession:
		return m.killSession(p)
	case pickClearHistory:
		return m.clearHistory(p)
	case pickHistory:
		return m.viewHistory(p)
	case pickExportHistory:
		return m.exportHistory(p)
	case pickInspectSession:
		return m.inspectSession(p)
	case pickMenu, pickUseNamespace, pickDropNamespace, pickRenameNamespace, pickInspectNamespace,
		pickShare, pickMachines, pickMachinesToo, pickService, pickSetting, pickPing, pickPassTo, pickPassNamespaces,
		pickCopyFrom, pickCopyWhich, pickCopyTo, pickInstallOn, pickConnectFar, pickForwardWay, pickForwardTarget,
		pickExportFormat, pickExportDest, pickExportOverwrite,
		pickNewSessionDir, pickCopyWay, pickCopySource, pickCopyDest, pickCopyOverwrite, pickUseConnected:
		// Not session choosers; selectPicked never routes them here.
	}

	return m, nil
}

// selectNamespaceTarget does to the namespace picked what its chooser is for:
// to drop, rename or inspect it.
func (m Model) selectNamespaceTarget(p nsPayload) (tea.Model, tea.Cmd) {
	switch m.pickFor {
	case pickDropNamespace:
		return m.dropNamespace(p)
	case pickInspectNamespace:
		return m.inspectNamespace(p)
	}

	m.pendingID, m.pendingName = p.id, p.label
	m.enterInput(inputRenameNamespace, "Rename namespace to:", m.nsName(p.id))

	return m, nil
}

// selectNamespace handles a row picked from the /use-namespace chooser: the
// create row makes the typed namespace and switches to it, an existing name
// just switches.
func (m Model) selectNamespace(payload any) (tea.Model, tea.Cmd) {
	switch pl := payload.(type) {
	case newNamespacePayload:
		return m.createNamespace(pl.name)
	case nsPayload:
		m.useNamespace(pl.id)
		m.status = "" // the header names the namespace now
		m.showMenu()
	}

	return m, nil
}

// openChooser opens the session-target sub-picker for p (rename, kill, clear,
// history, export, inspect — see showSessions), or sets emptyMsg as the status when the namespace
// holds no sessions to act on, so the command says so rather than opening an
// empty picker.
func (m *Model) openChooser(p pickPurpose, emptyMsg string) {
	if !m.showSessions(p) {
		m.status = emptyMsg
	}
}

// sessionChoosers is the commands that first ask which session they act on
// (a rename then prompts for the name): the chooser each opens, and what it
// says when there is no session to pick.
var sessionChoosers = map[cmdID]struct {
	pick  pickPurpose
	empty string
}{
	cmdRenameSession:  {pickRenameSession, "no sessions to rename"},
	cmdKillSession:    {pickKillSession, "no sessions to kill"},
	cmdClearHistory:   {pickClearHistory, "no sessions to clear"},
	cmdHistory:        {pickHistory, "no sessions to view"},
	cmdExportHistory:  {pickExportHistory, "no sessions to export"},
	cmdInspectSession: {pickInspectSession, "no sessions to inspect"},
}

func (m Model) selectMenu(p menuPayload) (tea.Model, tea.Cmd) {
	if !p.isCmd {
		if p.sess.Peer != "" {
			m.status = p.sess.Name + " runs on " + p.sess.Peer + ": it can only be looked at here (Ctrl-I)"

			return m, nil
		}

		return m.attach(p.sess.Namespace, p.sess.ID)
	}

	switch p.cmdID {
	case cmdNewSession:
		m.showNewSessionDir()
	case cmdRenameSession, cmdKillSession, cmdClearHistory, cmdHistory, cmdExportHistory, cmdInspectSession:
		// Each of these opens a chooser to pick the session to act on first, or
		// notes there is nothing to pick.
		c := sessionChoosers[p.cmdID]
		m.openChooser(c.pick, c.empty)
	case cmdDetachSession:
		// Detach from the current session back to the top-level menu (the session
		// keeps running); app.Run carries that out. Reported as ActionDetach — not a
		// plain cancel — so a menu opened mid-session with Ctrl-\ detaches here while
		// esc resumes the session. To leave tm entirely, use /exit.
		m.result = Result{Action: ActionDetach}
		m.quit = true

		return m, tea.Quit
	case cmdExit:
		// Leave tm from anywhere (ActionExit), sessions still running. Distinct from
		// esc/Ctrl-C/Ctrl-D (ActionNone), which resume the current session when the
		// menu was opened over one; selecting /exit leaves tm even from there.
		m.result = Result{Action: ActionExit}
		m.quit = true

		return m, tea.Quit
	case cmdUseNamespace, cmdDropNamespace, cmdRenameNamespace, cmdInspectNamespace, cmdShareNamespace,
		cmdConnect:
		m.selectNamespaceCmd(p.cmdID)
	case cmdPassNamespaces:
		return m.showPass()
	case cmdPing:
		m.showPing()
	case cmdCopySettings:
		return m.showCopySettings()
	case cmdCopy:
		m.showCopyWays()
	case cmdForwardPort:
		m.showForwardWays()
	case cmdStatus, cmdService, cmdStopServer, cmdConfig, cmdRemoteConfig, cmdUpgrade, cmdRemoteUpgrade:
		return m.selectServerCmd(p.cmdID)
	case cmdHelp:
		return m.page(m.viewHelp(), m.here())
	}

	return m, nil
}

// page records text as the page to show and quits, so app.Run pages it once
// the menu has torn down (see ActionPage), and reopens the menu in back.
func (m Model) page(text string, back List) (Model, tea.Cmd) {
	m.result = Result{Action: ActionPage, Page: text, Back: back}
	m.quit = true

	return m, tea.Quit
}

// selectServerCmd carries out one of the commands about tm itself: its
// status, its login service, its server, its settings and its version.
func (m Model) selectServerCmd(id cmdID) (tea.Model, tea.Cmd) {
	switch id {
	case cmdStatus:
		return m.showStatus()
	case cmdService:
		m.showService()
	case cmdStopServer:
		return m.stopServer()
	case cmdConfig, cmdRemoteConfig:
		m.showConfig(id == cmdRemoteConfig)
	case cmdUpgrade:
		return m.showUpgrade()
	case cmdRemoteUpgrade:
		return m.showRemoteUpgrade()
	}

	return m, nil
}

// selectNamespaceCmd opens what one of the namespace commands works with.
func (m *Model) selectNamespaceCmd(id cmdID) {
	switch id {
	case cmdUseNamespace:
		m.showNamespaces(pickUseNamespace)
	case cmdDropNamespace:
		m.showNamespaces(pickDropNamespace)
	case cmdRenameNamespace:
		m.showNamespaces(pickRenameNamespace)
	case cmdInspectNamespace:
		m.showNamespaces(pickInspectNamespace)
	case cmdShareNamespace:
		m.showShare()
	case cmdConnect:
		m.enterInput(inputConnect, "Connect to address:", "")
	}
}

// killSession ends the chosen session: the controller asks its worker to shut
// down, which terminates the shell and removes the session's files. The menu
// then returns to the main list — rebuilt, so the session is gone from it — and
// the kill is printed above the picker (like a rename), where it stays in the
// scrollback.
//
// The session this menu is framed inside is the exception: killing it also ends
// what this terminal is showing, so instead of killing inline the menu quits
// with ActionKillCurrent and app.Run tears the relay down around the kill.
func (m Model) killSession(p sessPayload) (tea.Model, tea.Cmd) {
	if p.id == m.curSessionID {
		m.result = Result{Action: ActionKillCurrent, NS: p.ns, ID: p.id}
		m.quit = true

		return m, tea.Quit
	}

	api := m.api

	return m.change(m.remoteNS(p.ns) != "", "killing "+p.label, func() answer {
		err := api.KillSession(p.ns, p.id)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				m.status = "failed to kill session: " + err.Error()
			}

			m.showMenu()

			if err != nil {
				return m, nil
			}

			return m, m.printNotice(attach.KilledSessionNotice(p.label))
		}
	})
}

// clearHistory wipes the chosen session's recorded history: the controller asks
// its worker to empty the in-memory scrollback and truncate the log file, so
// nothing of the session's past (say, a secret echoed to the terminal) can be
// replayed on a later attach. The session keeps running and — unlike a kill —
// clearing disturbs nothing on screen, so even the current session is handled
// inline: the menu returns to the main list and the wipe is printed above it,
// where it stays in the scrollback.
func (m Model) clearHistory(p sessPayload) (tea.Model, tea.Cmd) {
	api := m.api

	return m.change(m.remoteNS(p.ns) != "", "clearing the history of "+p.label, func() answer {
		err := api.ClearHistory(p.ns, p.id)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				m.status = "failed to clear history: " + err.Error()
			}

			m.showMenu()

			if err != nil {
				return m, nil
			}

			return m, m.printNotice(attach.ClearedHistoryNotice(p.label))
		}
	})
}

// viewHistory records the /history pick and quits so app.Run can page the
// chosen session's recorded scrollback log once the menu has torn down.
// Like attach it does no work here: the pager takes over the whole terminal, so
// it can only run after Bubble Tea has released it (see ActionHistory).
func (m Model) viewHistory(p sessPayload) (tea.Model, tea.Cmd) {
	m.result = Result{Action: ActionHistory, NS: p.ns, ID: p.id, Back: m.here()}
	m.quit = true

	return m, tea.Quit
}

// createNamespace makes ns and switches the active view to it. It backs the
// /use-namespace picker's create row (choosing a typed name no namespace has
// yet), so creating and switching are one step.
func (m Model) createNamespace(name string) (tea.Model, tea.Cmd) {
	if ns, err := m.api.CreateNamespace(name); err != nil {
		m.status = err.Error()
	} else {
		m.useNamespace(ns.ID)
		m.status = "created" // the header names it
	}

	m.showMenu()

	return m, nil
}

func (m Model) dropNamespace(p nsPayload) (tea.Model, tea.Cmd) {
	if err := m.api.DropNamespace(p.id); err != nil {
		m.status = err.Error()
	} else {
		if m.ns == p.id {
			m.useNamespace(m.defaultNamespace())
		}

		m.status = "dropped namespace: " + p.label
	}

	m.showMenu()

	return m, nil
}

// nsName is the bare name of the namespace with the given id (what a rename
// starts from), or "" when it is unknown.
func (m Model) nsName(id string) string {
	for _, n := range m.nsList {
		if n.ID == id {
			return n.Name
		}
	}

	return ""
}

// defaultNamespace is the id of the namespace tm starts in.
func (m *Model) defaultNamespace() string {
	def, _ := client.DefaultNamespace(m.namespaces())

	return def.ID
}

// targetNamespace is the namespace new sessions land in; "*" is a view, so new
// sessions there default to the default namespace.
func (m Model) targetNamespace() string {
	if m.ns == proto.AllNamespaces {
		return m.defaultNamespace()
	}

	return m.ns
}

func (m *Model) enterInput(p inputPurpose, prompt, value string) {
	m.mode = modeInput
	m.inputPurpose = p
	m.input.Prompt = prompt + " "
	m.input.SetValue(value)
	m.input.masked = false
	_ = m.input.Focus()
}

// back is esc, and Ctrl-D on an empty line, which do the same on every screen
// that takes them: they go back one step. In a command made of steps that is
// the step before the one shown, opened as the command first opened it — a
// prompt of /forward-port's with what was typed there — but for the cursor,
// which is on the row it was on (see restoreCursor). From a command's first
// step it is the main menu, and from the main menu it is out of it: the
// session the menu is open over resumes, or tm ends, its sessions still
// running.
func (m Model) back() (tea.Model, tea.Cmd) {
	if m.mode == modePick && m.pickFor == pickMenu {
		m.quit = true

		return m, tea.Quit
	}

	// A question of askSudo's: esc goes on to the next.
	if m.sudo.fleetWalk != nil {
		return m.skipSudo()
	}

	// What the header said was about the step left.
	m.status = ""

	switch m.mode {
	case modePick:
		m.pickBack()
	case modeInput:
		m.inputBack()
	case modeProgress:
		m.progressBack()
	case modeService, modeUpgrade:
		// What a command did: any key leaves these (see onKey).
	}

	if m.mode == modePick {
		m.restoreCursor()
	}

	return m, nil
}

// progressBack gives up what is waited for on other machines (see back),
// while that is still finding out what there is: which machines there are to
// upgrade or to configure, or what those in reach of a /pass-namespaces, a
// /copy-settings or /service's remote-install have connected. Once they are asked
// to do it they are waited out: what was asked of other machines can't be taken
// back.
func (m *Model) progressBack() {
	// The one shown (see viewProgress).
	if w := m.fleet; w != nil {
		switch {
		case w.giveUp != nil:
			m.fleet = nil
			w.giveUp(m)
		case w.jobs == nil:
			m.fleet = nil
			m.showMenu()
		}

		return
	}

	if m.pass != nil && m.pass.jobs == nil {
		m.leavePass()
	}
}

// pickBack opens the step before the list shown (see back).
func (m *Model) pickBack() {
	switch m.pickFor {
	case pickCopySource:
		m.showCopyWays()
	case pickCopyDest:
		m.showCopySource()
	case pickCopyOverwrite:
		m.showCopyDest()
	case pickExportFormat:
		// The sessions may all have ended since one was picked.
		if !m.showSessions(pickExportHistory) {
			m.showMenu()
		}
	case pickExportDest:
		m.showExportFormat()
	case pickExportOverwrite:
		m.askExportName(baseName(m.export.Path))
	case pickPassNamespaces:
		m.showPassTo()
	case pickMachines, pickMachinesToo:
		m.machinesBack()
	case pickCopyWhich, pickCopyTo:
		m.copySettingsBack()
	case pickPassTo, pickCopyFrom, pickInstallOn:
		m.leavePass()
	case pickForwardTarget:
		m.showForwardWays()
	case pickUseConnected:
		m.useConnected(false) // esc stays, as the default does
	case pickMenu, pickRenameSession, pickKillSession, pickClearHistory, pickHistory, pickExportHistory,
		pickInspectSession, pickUseNamespace, pickDropNamespace, pickRenameNamespace, pickInspectNamespace, pickShare,
		pickService, pickSetting, pickPing, pickNewSessionDir,
		pickCopyWay, pickForwardWay, pickConnectFar:
		m.showMenu()
	}
}

// inputBack opens the step before the prompt shown (see back).
func (m *Model) inputBack() {
	switch m.inputPurpose {
	case inputNewSession:
		m.showNewSessionDir()
	case inputForwardName:
		m.askForward(inputForwardListen)
	case inputForwardListen:
		m.showForwardTargets()
	case inputRenameSession:
		// The sessions may all have ended since one was picked.
		if m.renameDirect || !m.showSessions(pickRenameSession) {
			m.showMenu()
		}
	case inputRenameNamespace:
		m.showNamespaces(pickRenameNamespace)
	case inputExportName:
		m.showExportDest()
	case inputSetting:
		m.listSettings()
	case inputConnect:
		m.showMenu()
	case inputNameConnected:
		// The namespace is added by now: esc leaves it as it is, and the menu
		// where it was.
		m.useConnected(false)
	case inputSudo:
		// It goes on rather than back (see back).
	}
}

func (m Model) updateInput(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case keyEsc:
		return m.back()
	case keyCtrlD:
		// Ctrl-D (VEOF) backs out like esc, but only on an empty prompt; with text
		// typed it does nothing.
		if m.input.Value() == "" {
			return m.back()
		}

		return m, nil
	case keyEnter:
		if m.inputPurpose == inputSudo {
			return m.submitSudo(m.input.Value()) // spaces and all
		}

		return m.submitInput(strings.TrimSpace(m.input.Value()))
	}

	cmd := m.input.key(msg)

	return m, cmd
}

func (m Model) submitInput(val string) (tea.Model, tea.Cmd) {
	switch m.inputPurpose {
	case inputNewSession:
		if val == "" {
			m.status = emptyName

			return m, nil
		}

		return m.startSession(proto.CreateSession{
			NS: m.targetNamespace(), Name: val,
			Cwd: m.newDir, Env: m.origin.Env, Shell: m.origin.Shell,
		})
	case inputRenameSession:
		return m.renameSession(val)
	case inputRenameNamespace, inputNameConnected:
		return m.renameNamespace(val)
	case inputConnect:
		return m.connect(val)
	case inputForwardListen, inputForwardName:
		return m.submitForward(val)
	case inputSetting:
		return m.submitSetting(val)
	case inputExportName:
		return m.submitExportName(val)
	case inputSudo:
		// A password is taken as it is typed (see updateInput).
	}

	return m, nil
}

// startSession starts the session req asks for and attaches to it. One of this
// machine is started and attached to in the same step, so the menu tears down
// straight from the name prompt to the new session — no intermediate frame:
// Bubble Tea is mid-update here, so it never repaints the menu in between.
//
// The attach replays the session's window, which is what makes the shell's
// first prompt show up: the worker reports ready as soon as the shell starts,
// which can be after it has already printed its prompt into the log — common
// on Linux, rare on macOS — so without a replay the prompt is recorded but
// never sent, and the new session opens to a blank screen until the user
// presses Enter. A brand-new session's window is just that prompt, so the
// replay shows nothing more.
func (m Model) startSession(req proto.CreateSession) (tea.Model, tea.Cmd) {
	api := m.api

	return m.change(m.remoteNS(req.NS) != "", "starting "+req.Name, func() answer {
		sess, err := api.CreateSession(req)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				m.status = "failed to start session: " + err.Error()
				m.showMenu()

				return m, nil
			}

			return m.attach(sess.Namespace, sess.ID)
		}
	})
}

// renameSession renames the session picked to name. A rejected name (empty, or
// one a sibling session already holds) leaves the prompt open with the typed
// text intact — the header carries the reason — so the user can edit it rather
// than start over; esc backs out.
func (m Model) renameSession(name string) (tea.Model, tea.Cmd) {
	api, ns, id, old := m.api, m.pendingNS, m.pendingID, m.pendingName

	return m.change(m.remoteNS(ns) != "", "renaming "+old, func() answer {
		err := api.RenameSession(ns, id, name)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				m.status = err.Error()

				return m, nil
			}

			renamed := m.sessionName(ns, id, name)
			m.showMenu() // rebuild the list, and the header, so the session reads by its new name

			if old == renamed {
				return m, nil // submitted the name it already had: nothing happened, say nothing
			}

			return m, m.printNotice(attach.RenamedSessionNotice(old, renamed))
		}
	})
}

// connectDone carries the outcome of a /connect back from the background,
// where it ran: reaching another machine can take seconds, or — when it can't
// be reached — the server's whole dial timeout.
type connectDone struct {
	ns  proto.Namespace
	err error
}

// connect adds the remote namespace whose address was pasted, in the
// background, with the prompt kept open and saying so meanwhile.
func (m Model) connect(addr string) (tea.Model, tea.Cmd) {
	if addr == "" {
		m.status = "paste the address /share-namespace shows on the other machine"

		return m, nil
	}

	if m.connecting {
		return m, nil
	}

	m.connecting = true
	m.status = "connecting" + ellipsis
	api := m.api

	return m, patient(func() tea.Msg {
		ns, err := api.Connect(addr)

		return connectDone{ns: ns, err: err}
	})
}

// onConnectDone asks what to call the namespace /connect added. A refused
// address leaves the prompt open with the reason in the header; either way, a
// user who left the prompt meanwhile just sees the outcome in the header, in
// the namespace they were in.
func (m Model) onConnectDone(msg connectDone) (tea.Model, tea.Cmd) {
	m.connecting = false

	if msg.err != nil {
		m.status = msg.err.Error()

		return m, nil
	}

	m.joined = msg.ns
	m.namespaces()
	m.status = m.connectedStatus()

	if m.mode == modeInput && m.inputPurpose == inputConnect {
		m.askNameConnected()

		return m, nil
	}

	if m.mode == modePick && m.pickFor == pickMenu {
		m.pick.refresh(m.menuItems())
	}

	return m, nil
}

// askNameConnected opens /connect's second step: what to call the namespace it
// added. The name it has is filled in, selected whole, so enter keeps it.
func (m *Model) askNameConnected() {
	m.pendingID, m.pendingName = m.joined.ID, m.nsLabel(m.joined.ID)
	m.enterInput(inputNameConnected, "Rename namespace to:", m.joined.Name)
	m.input.selected = m.joined.Name != ""
}

// viewNameConnected is the prompt of askNameConnected, over what a new name
// changes: a namespace has one name, on every machine.
func (m Model) viewNameConnected() string {
	return m.headerBox([]string{
		m.selectableInput() + "\n" + styles().dim.Render("enter keeps the name; a new one changes it on its own machine too"),
	})
}

// askUseConnected opens /connect's third and last step: whether to switch to the
// namespace it added. Staying is on top, so enter takes it, as esc does.
func (m *Model) askUseConnected() {
	m.openPicker(pickUseConnected, "Use "+m.nsLabel(m.joined.ID)+"?", []pickerItem{
		{label: "no", desc: "stay in " + m.nsLabel(m.ns), brief: true, payload: false},
		{label: "yes", desc: "switch to it", brief: true, payload: true},
	})
}

// useConnected answers askUseConnected: it switches to the namespace /connect
// added when use is set, and goes back to the menu, which says what was
// connected to either way.
func (m *Model) useConnected(use bool) {
	if use {
		m.useNamespace(m.joined.ID)
	}

	m.showMenu()
	m.status = m.connectedStatus()
}

// connectedStatus says which namespace /connect added, and on which machine.
func (m *Model) connectedStatus() string {
	s := "connected to " + m.nsLabel(m.joined.ID)
	if m.joined.Remote != nil {
		s += " on " + m.joined.Remote.Host
	}

	return s
}

// renameDone carries how renaming namespace id, which lives on another
// machine, went back from the background.
type renameDone struct {
	id  string
	err error
}

// renameNamespace renames the namespace picked in the /rename-namespace
// chooser, or the one /connect added. A rejected name keeps the prompt open
// with the reason in the header, as a session rename does. One that lives on
// another machine is renamed there, in the background, with the prompt kept
// open and saying so: that machine may have to be connected first.
func (m Model) renameNamespace(val string) (tea.Model, tea.Cmd) {
	if m.renaming {
		return m, nil
	}

	if val == "" {
		m.status = emptyName

		return m, nil
	}

	id, api := m.pendingID, m.api

	n, known := m.nsByID(id)

	switch {
	case known && n.Name == val:
		// The name it has: there is nothing to ask of the machine it is on.
		return m.renamedNamespace()
	case known && !n.IsRemote():
		return m.onRenameDone(renameDone{id: id, err: api.RenameNamespace(id, val)})
	}

	m.renaming = true
	m.status = "renaming" + ellipsis

	return m, patient(func() tea.Msg { return renameDone{id: id, err: api.RenameNamespace(id, val)} })
}

// onRenameDone goes on from the prompt a namespace was renamed in. A user who
// left it meanwhile just sees the outcome in the header.
func (m Model) onRenameDone(msg renameDone) (tea.Model, tea.Cmd) {
	m.renaming = false

	if msg.err != nil {
		m.status = msg.err.Error()

		return m, nil
	}

	asking := m.inputPurpose == inputRenameNamespace || m.inputPurpose == inputNameConnected
	if m.mode == modeInput && asking && m.pendingID == msg.id {
		return m.renamedNamespace()
	}

	m.namespaces()
	m.status = "renamed namespace: " + m.nsLabel(msg.id)

	if m.mode == modePick && m.pickFor == pickMenu {
		m.pick.refresh(m.menuItems())
	}

	return m, nil
}

// renamedNamespace is what follows the prompt a namespace was renamed in, or
// kept its name in: /connect's next step, or the menu, which says what changed.
func (m Model) renamedNamespace() (tea.Model, tea.Cmd) {
	if m.inputPurpose == inputNameConnected {
		m.namespaces()
		m.askUseConnected()
		m.status = m.connectedStatus()

		return m, nil
	}

	m.showMenu()

	if m.nsLabel(m.pendingID) != m.pendingName {
		m.status = "renamed namespace: " + m.pendingName + " -> " + m.nsLabel(m.pendingID)
	}

	return m, nil
}

// View satisfies tea.Model. The menu renders inline (not in the alternate
// screen) so opening it does not blank the current session's screen: the picker
// appears beneath the existing output, and on a switch the target session's
// history replays right after it instead of onto a cleared screen.
func (m Model) View() tea.View {
	if m.quit {
		return tea.View{}
	}

	content := m.viewPick()

	switch m.mode {
	case modeInput:
		content = m.viewInput()

		switch m.inputPurpose {
		case inputNewSession:
			content = m.viewNewSessionName()
		case inputForwardListen, inputForwardName:
			content = m.viewForward()
		case inputExportName:
			content = m.viewExportName()
		case inputSetting:
			content = m.viewSetting()
		case inputNameConnected:
			content = m.viewNameConnected()
		case inputSudo:
			content = m.viewSudo()
		case inputRenameSession, inputRenameNamespace, inputConnect:
		}
	case modeService:
		content = m.viewService()
	case modeUpgrade:
		content = m.viewUpgrade()
	case modeProgress:
		content = m.viewProgress()
	}

	return tea.View{Content: content, AltScreen: false}
}

// maxRows caps the inline picker's list height so a long session list stays
// compact rather than pushing the screen above it out of view; beyond it the
// list pages internally as the cursor moves (see newPicker).
const maxRows = 10

// pickRows is how many rows viewPick draws around the list when nothing of it
// wraps: the header's rule, the input line, and the rules on either side of the
// list.
const pickRows = 4

// listRoom is how many lines the picker's list has when what is drawn around it
// takes the given number of rows: maxRows, or what is left of a terminal too
// short for that, whose top rows — the line typed on, and the row the cursor is
// on — would otherwise not be drawn at all, a frame taller than the terminal
// losing those. The row above the menu, a session's prompt or the command line,
// stays in view while the list has a line to spare for it.
func (m *Model) listRoom(around int) int {
	if m.height <= 0 {
		return maxRows
	}

	return max(1, min(maxRows, m.height-around-1))
}

// viewPick frames the menu as two stacked boxes sharing a divider: the query box
// (its top rule titled with the session/namespace/status header) above the list
// box, matching the inline picker layout.
func (m Model) viewPick() string {
	input := m.inputView(m.pick.input)
	if m.dirPicking() && m.tabbing {
		input = m.dirInputView()
	}

	// The rows around the list: more than pickRows when the header, or what is
	// typed, takes several.
	around := lipgloss.Height(m.headerBox([]string{input, " "})) - 1

	return m.headerBox([]string{input, m.pick.listView(m.listRoom(around))})
}

// headerBox is box under the menu's header: the session (when nested) and the
// active namespace, then any transient status note, in the top rule. What
// is too long for the rule is not cut: a status that doesn't fit beside the
// rest goes into a section of its own on top, wrapped, and so does the whole
// header when a long name makes the rest too long by itself.
func (m Model) headerBox(sections []string) string {
	title, status := m.headerParts()
	full, room := m.headerTitle(), m.titleRoom()

	if lipgloss.Width(full) <= room {
		return m.box(full, sections)
	}

	// The status by itself, under the rest in the rule, or all of it.
	inside := full
	if status != "" && lipgloss.Width(title) <= room {
		inside = status
	} else {
		title = ""
	}

	rows := WrapLine(inside, m.width)
	rows = rows[:min(len(rows), maxStatusRows)]

	return m.box(title, append([]string{strings.Join(rows, "\n")}, sections...))
}

// headerTitle is the menu's header on one line: the session (when nested),
// the active namespace, and any transient status note.
func (m Model) headerTitle() string {
	title, status := m.headerParts()
	if status == "" {
		return title
	}

	return title + styles().dim.Render(" | ") + status
}

// headerParts is the menu's header: the session (when nested) and the active
// namespace, and any transient status note, apart (see headerBox). A remote
// namespace has its mark before its name (see remoteMark); its host is left
// to /status and the choosers.
func (m Model) headerParts() (title, status string) {
	th := styles()

	name, note, mark := m.nsLabel(m.ns), "", ""
	if ns, ok := m.nsByID(m.ns); ok {
		if ns.IsRemote() {
			mark = markOf(ns).render() + " "
		}

		note = nsNote(ns)
	}

	title = th.dim.Render("namespace: ") + mark + th.item.Render(name)
	if note != "" {
		title += " " + renderSpans(keywordSpans(note, th.dim))
	}

	if m.curSession != "" {
		title = th.dim.Render("session: ") + th.item.Render(m.curSession) + th.dim.Render(" | ") + title
	}

	if m.status != "" {
		status = th.status.Render(m.moving(m.status))
	}

	return title, status
}

// box stacks one or more sections between horizontal rules: one on top with
// the title in it, a divider between sections, and one at the bottom. It has
// no sides — a row's text has the terminal's whole width, and a line that goes
// on under a row (see pickerItem.rowView) is marked by the only upright there
// is. Every menu view is framed with it; the width is m.width, and a line too
// long for it goes on in the rows below (see WrapLine) rather than being cut.
func (m Model) box(title string, sections []string) string {
	rule := styles().box.Render(strings.Repeat(ruleGlyph, m.width))

	var b strings.Builder

	b.WriteString(m.topRule(title))

	for i, sec := range sections {
		if i > 0 {
			b.WriteString("\n")
			b.WriteString(rule)
		}

		for ln := range strings.SplitSeq(sec, "\n") {
			for _, row := range WrapLine(ln, m.width) {
				b.WriteString("\n")
				b.WriteString(row)
			}
		}
	}

	b.WriteString("\n")
	b.WriteString(rule)

	return b.String()
}

// titleRoom is the cells the box's top rule has for a title: its width less
// the stretch of rule before the title, the spaces around it, and one cell of
// rule after it.
func (m Model) titleRoom() int {
	return m.width - ruleLead - 2 - 1
}

// topRule builds the box's top edge with the title sitting just after its
// start and the rule running out to the right. A title too long for it is cut
// — the box's own titles are short, and the menu's header, which may not be,
// is fitted first (see headerBox) — and with no title the edge is plain.
func (m Model) topRule(title string) string {
	th := styles()

	if title == "" {
		return th.box.Render(strings.Repeat(ruleGlyph, m.width))
	}

	title = ansi.Truncate(title, max(0, m.titleRoom()), ellipsis)
	label := " " + title + " "
	fill := max(0, m.width-ruleLead-lipgloss.Width(label))

	return th.box.Render(strings.Repeat(ruleGlyph, ruleLead)) + label + th.box.Render(strings.Repeat(ruleGlyph, fill))
}

// helpCommands is the rows of /help's list of commands, the first of which
// says what picking a session does: switchHint.
func helpCommands(switchHint string) [][2]string {
	return [][2]string{
		{"<session>", switchHint},
		{"/new-session", "pick where a new session starts (a path browses), then name it and start it"},
		{"/rename-session", "rename a session; it keeps running"},
		{"/kill-session", "end a session's shell and delete it (the current one too)"},
		{"/clear-history", "wipe a session's recorded scrollback (its log file), e.g. leaked secrets"},
		{"/history", "page a session's recorded scrollback (like git show)"},
		{"/export-history", "save a session's recorded scrollback to a file: as plain text or with its colors, " +
			"in a directory picked, under a name that can be changed"},
		{"/detach-session", "detach back to the menu; the session keeps running (shown inside a session)"},
		{"/exit", "leave tm; every session keeps running"},
		{"/use-namespace", "switch namespace, or type a new name to create one (* shows all)"},
		{"/drop-namespace", "delete a namespace; its sessions move to the default one"},
		{"/rename-namespace", "rename a namespace"},
		{"/inspect-namespace", "show how a namespace is doing: the machine it is on and how that is reached, " +
			"whether it is shared, and its sessions"},
		{"/inspect-session", "show how a session is doing: whether it runs, the machine and namespace it is in, " +
			"its shell, where it works now, its processes, when it started and what it holds on disk"},
		{"/share-namespace", "share this namespace with other machines, remove some of them, or stop"},
		{"/connect", "add a namespace another machine shared, from its address"},
		{"/pass-namespaces", "have a machine connect namespaces another has, to use them without the machines " +
			"between: pick the machine, then the namespaces (space selects, tab starts a range for it)"},
		{"/ping", "see whether the machine of a namespace answers, how fast, and how it is reached, connecting it " +
			"first, again and again while you look; * pings every one (shown once one is connected)"},
		{"/copy", "copy a file or folder to the machine of a connected namespace, or from it " +
			"(shown once one is connected)"},
		{"/forward-port", "forward a port, tcp and udp, to the machine of a connected namespace, or from it, " +
			"picked from what listens there or typed: a session listed in that namespace does it, and its " +
			"screen says what the port carries"},
		{"/status", "show how many sessions run and how much disk they use"},
		{"/service", "start the server at login, stop doing so, or see whether it does; or have other machines " +
			"in reach start theirs, or update how they do (shown once one is connected)"},
		{"/stop-server", "stop tm's server and leave; sessions keep running, and tm starts it again"},
		{"/self-upgrade", "install tm's latest release, restart the server from it, and reopen tm"},
		{"/remote-upgrade", "have the machine of every connected namespace do the same to its tm " +
			"(shown once one is connected)"},
		{"/configure", "change how tm works on this machine: " + settingNames()},
		{"/remote-configure", "change a setting on the machine of every connected namespace " +
			"(shown once one is connected)"},
		{"/copy-settings", "copy how a machine's tm is set to others, any in reach: pick the machine, then the " +
			"settings, then those to copy them to (space selects, tab starts a range for it)"},
		{"/help", "show this help"},
	}
}

// viewHelp renders the detailed help the /help command pages (see ActionPage).
// It documents the keys and what each command does — kept off the main menu so
// that screen stays uncluttered (see viewPick).
func (m Model) viewHelp() string {
	var b strings.Builder

	section := func(title string, rows [][2]string) { m.writeSection(&b, title, rows) }

	section("Keys", [][2]string{
		{"up/down", "move the cursor (also Ctrl-P/N or Ctrl-K/J)"},
		{"Ctrl-H/L", "to the top or bottom of the page; again for the page before or after (also PgUp/PgDn)"},
		{"type", "fuzzy-filter the list, by name, a session's directory or a namespace's host"},
		{"/", "as the first letter: list only the commands"},
		{"enter", "select the highlighted row"},
		{"esc", "go back a step; from the main menu: resume the session, or leave tm"},
		{"Ctrl-C", "quit"},
		{`Ctrl-\`, "open this menu from a session; detach back to the menu; at the top level: leave tm"},
		{"Ctrl-T", "new session (from the main menu): pick where it starts, then name it"},
		{"tab", "picking a directory (a new session's, a copy's): fill it in; again, or /, to enter it"},
		{"down/up", "picking a directory: to the next or previous one, filled in " +
			"(also Ctrl-N/P, Ctrl-J/K)"},
		{"Ctrl-R", "rename the highlighted session (from the main menu)"},
		{"Ctrl-I", "inspect the highlighted session (from the main menu) or namespace (from /use-namespace); also tab"},
		{"Ctrl-G", "use namespace (from the main menu)"},
		{"Ctrl-D", "like esc when the filter is empty (EOF)"},
		{"Ctrl-V", "paste the clipboard; the terminal's own paste works too"},
		{"Ctrl-Z/Y", "undo and redo what was typed, wherever you type (Ctrl-_ undoes too)"},
	})

	switchHint := "attach to a session"
	if m.curSession != "" {
		switchHint = "switch this terminal to a session"
	}

	section("Commands", helpCommands(switchHint))

	version, repo := buildInfo()
	section("About", [][2]string{
		{"version", version},
		{"repo", repo},
	})

	return m.box("tm - help", []string{strings.TrimRight(b.String(), "\n")})
}

// buildInfo reports the module version and GitHub repo URL recorded in the
// binary at build time, via debug.ReadBuildInfo. Go stamps the version from the
// VCS tag for `go install`ed builds; a plain `go build` from a checkout reports
// "(devel)". The repo URL is derived from the main module path.
func buildInfo() (version, repo string) {
	version, repo = "unknown", "https://github.com/ysmood-org/tm"

	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version, repo
	}

	if info.Main.Version != "" {
		version = info.Main.Version
	}

	if info.Main.Path != "" {
		repo = "https://" + info.Main.Path
	}

	return version, repo
}

// viewInput frames the active free-text prompt (naming a session, a custom line
// count) in the same box as the menu, its header carried in the top rule.
func (m Model) viewInput() string {
	return m.headerBox([]string{m.inputView(m.input)})
}

type theme struct {
	dim     lipgloss.Style
	sel     lipgloss.Style
	cmd     lipgloss.Style
	key     lipgloss.Style
	desc    lipgloss.Style
	status  lipgloss.Style
	session lipgloss.Style
	item    lipgloss.Style
	box     lipgloss.Style
	online  lipgloss.Style
	arrow   lipgloss.Style
	listen  lipgloss.Style
}

// styles builds the lipgloss styles once, on first render.
var styles = sync.OnceValue(func() theme {
	return theme{
		dim: lipgloss.NewStyle().Faint(true),
		sel: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12")),
		cmd: lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		// A dimmer grey than cmd for the shortcut hints, so a key like "Ctrl-\"
		// recedes behind its command label (see pickerDelegate.Render).
		key: lipgloss.NewStyle().Foreground(lipgloss.Color("240")),
		// The grey of a row's secondary text (a session's directory): lighter than
		// key, since a path is read rather than glanced at, but well below the
		// white of the name it follows.
		desc:    lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		status:  lipgloss.NewStyle().Foreground(lipgloss.Color("11")),
		session: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("10")),
		item:    lipgloss.NewStyle().Foreground(lipgloss.Color("15")),
		box:     lipgloss.NewStyle().Foreground(lipgloss.Color("240")),
		// The green of a machine that is connected (see remoteMark).
		online: lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
		// The cyan of a forwarded port's arrow, and the underline of the word
		// that says where it listens (see forwardSpans).
		arrow:  lipgloss.NewStyle().Foreground(lipgloss.Color("14")),
		listen: lipgloss.NewStyle().Underline(true),
	}
})
