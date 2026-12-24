package tui

import (
	"io"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"golang.org/x/term"
)

// shareAction is a row of the /share-namespace chooser.
type shareAction int

const (
	shareStart shareAction = iota
	shareShow
	shareRotate
	shareStop
)

// showShare opens /share-namespace for the namespace the menu is in: a chooser
// whose rows depend on whether it is shared yet. Only a namespace of this
// machine can be shared, so the "*" view and remote namespaces say so instead.
func (m *Model) showShare() {
	ns, ok := m.nsByID(m.ns)

	switch {
	case !ok:
		m.status = "pick a namespace to share first (ctrl+g)"

		return
	case ns.IsRemote():
		m.status = "only a namespace of this machine can be shared"

		return
	}

	label := m.nsLabel(ns.ID)

	var items []pickerItem
	if ns.Shared {
		items = []pickerItem{
			{
				label: "show the address of " + label, text: "show address", key: "share:show",
				desc: "lets in one more machine", brief: true, payload: shareShow,
			},
			{
				label: "rotate the address", text: "rotate address",
				desc: "shuts out every machine let in", brief: true, payload: shareRotate,
			},
			{
				label: "stop sharing " + label, text: "stop sharing",
				desc: "cuts everyone off", brief: true, payload: shareStop,
			},
		}
	} else {
		items = []pickerItem{{
			label: "share " + label, text: "share", key: "share:start",
			desc: "machines you let in can use its shells", brief: true, payload: shareStart,
		}}
	}

	alignDescs(items)
	m.openPicker(pickShare, "Share namespace:", items)
}

// selectShare carries out a row of the /share-namespace chooser. Sharing,
// showing and rotating show the address on a page of its own (see
// addressPage), then return to the chooser, which has the rows of a shared
// namespace by then, with the cursor on the first, which shows the address: any
// key leaves the page, and one more Enter must not rotate the address just
// shown. Stopping returns to the main menu at once.
func (m Model) selectShare(a shareAction) (tea.Model, tea.Cmd) {
	api, ns, label := m.api, m.ns, m.nsLabel(m.ns)

	// Sharing waits for the namespace to be reachable from other machines.
	return m.change(true, a.doing(label), func() answer {
		addr, err := a.do(api, ns)

		return func(m Model) (tea.Model, tea.Cmd) {
			switch {
			case err != nil:
				m.status = err.Error()
			case a == shareStop:
				m.status = "stopped sharing " + label
			}

			m.showMenu()

			if addr == "" {
				return m, nil
			}

			m.address = addr
			m.showShare()

			return m, tea.Exec(m.addressPage(addr), func(err error) tea.Msg { return addressDone{err} })
		}
	})
}

// do carries out a on namespace ns, and returns the address to show, if any.
func (a shareAction) do(api client.NamespaceAPI, ns string) (addr string, err error) {
	switch a {
	case shareRotate:
		return api.RotateNamespace(ns)
	case shareStop:
		return "", api.UnshareNamespace(ns)
	case shareStart, shareShow:
	}

	return api.ShareNamespace(ns)
}

// doing is what the header says while a is carried out on the namespace called
// label.
func (a shareAction) doing(label string) string {
	switch a {
	case shareStart:
		return "sharing " + label
	case shareRotate:
		return "rotating the address of " + label
	case shareStop:
		return "ending the sharing of " + label
	case shareShow:
	}

	return "getting the address of " + label
}

// addressDone is the address page closing; err is why it couldn't show.
type addressDone struct{ err error }

// onAddressDone is back on the chooser from the address page.
func (m Model) onAddressDone(msg addressDone) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.status = "show the address: " + msg.err.Error()
	}

	m.namespaces()

	return m, nil
}

// addressPage is the page that shows the address of the namespace the menu is
// in, addr, which updates whether the namespace still lets a machine in.
func (m Model) addressPage(addr string) *addressPage {
	return newAddressPage(m.api, m.ns, m.nsLabel(m.ns), addr)
}

// ShowAddress shows addr, the address of namespace ns, which is called
// label, on the page /share-namespace shows it on, for a command that shares
// a namespace: on the terminal in and out are, until a key is pressed.
func ShowAddress(api client.NamespaceAPI, ns, label, addr string, in io.Reader, out io.Writer) error {
	p := newAddressPage(api, ns, label, addr)
	p.in, p.out = in, out

	return p.Run()
}

// newAddressPage is the page that shows addr, the address of namespace ns,
// called label.
func newAddressPage(api client.NamespaceAPI, ns, label, addr string) *addressPage {
	return &addressPage{
		label: label,
		addr:  addr,
		window: func() string {
			list, err := api.Namespaces()
			if err == nil {
				for _, n := range list {
					if n.ID == ns && n.State == proto.StateLettingIn {
						return "The first machine to connect in the next 3 minutes is let in, for good."
					}
				}
			}

			return "The window has closed: show the address again to let in another machine."
		},
	}
}

// addressPage shows a shared namespace's address — the one place tm ever shows
// it — on a page of its own, which the menu runs with the terminal to itself
// (see tea.Exec). The address is one plain line the terminal wraps by itself,
// with nothing around it, so dragging over it or triple-clicking it copies the
// address and nothing else. The page is drawn in the alternate screen, as a
// pager's is, so the address doesn't stay in the scrollback; and it says
// whether the namespace still lets a machine in, as that changes.
type addressPage struct {
	label, addr string
	// window says whether the namespace lets a machine in now.
	window func() string

	in  io.Reader
	out io.Writer
}

func (p *addressPage) SetStdin(r io.Reader)  { p.in = r }
func (p *addressPage) SetStdout(w io.Writer) { p.out = w }
func (p *addressPage) SetStderr(io.Writer)   {}

// pageRefresh is how often the address page checks on the window, and on the
// terminal's size.
const pageRefresh = time.Second

// Run shows the page until a key is pressed.
func (p *addressPage) Run() error {
	fd := -1

	if f, ok := p.in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fd = int(f.Fd())

		old, err := term.MakeRaw(fd)
		if err != nil {
			return err
		}

		defer func() { _ = term.Restore(fd, old) }()
	}

	_, _ = io.WriteString(p.out, ansi.SetModeAltScreenSaveCursor+ansi.HideCursor)
	defer func() { _, _ = io.WriteString(p.out, ansi.ShowCursor+ansi.ResetModeAltScreenSaveCursor) }()

	key := make(chan struct{})

	go func() {
		_, _ = p.in.Read(make([]byte, 64))

		close(key)
	}()

	size := func() int {
		if fd < 0 {
			return 0
		}

		w, _, _ := term.GetSize(fd)

		return w
	}

	window, width := p.window(), size()
	p.draw(window)

	tick := time.NewTicker(pageRefresh)
	defer tick.Stop()

	for {
		select {
		case <-key:
			return nil
		case <-tick.C:
			// A terminal resized redraws wrapped lines its own way: draw again.
			if w, wd := p.window(), size(); w != window || wd != width {
				window, width = w, wd
				p.draw(window)
			}
		}
	}
}

// draw paints the page: the address alone on its line, between blank ones.
func (p *addressPage) draw(window string) {
	lines := []string{
		"Address of " + p.label + ":",
		"",
		p.addr,
		"",
		"On another machine, run /connect in tm and paste it.",
		window,
		"Machines let in can use this namespace's shells, as you.",
		"Keep the address private. Rotating it shuts every machine out.",
		"",
		"Press any key to go back.",
	}

	_, _ = io.WriteString(p.out, ansi.CursorHomePosition+ansi.EraseEntireScreen+strings.Join(lines, "\r\n"))
}

// nsByID finds a namespace among those the menu last fetched.
func (m Model) nsByID(id string) (proto.Namespace, bool) {
	for _, n := range m.nsList {
		if n.ID == id {
			return n, true
		}
	}

	return proto.Namespace{}, false
}

// remoteMark is the mark a namespace on another machine is shown with, before
// its name or its machine's: "@", green while the machine is connected, and a
// dim "x" in its place while it can't be reached. Until that is known — the
// connection is coming up, or was let go, as nothing needed it — the "@" is
// dim.
type remoteMark int

const (
	// markNone: not a namespace on another machine.
	markNone remoteMark = iota
	markOnline
	markConnecting
	markOffline
)

// markOf is the mark of namespace n.
func markOf(n proto.Namespace) remoteMark {
	switch {
	case !n.IsRemote():
		return markNone
	case n.State == "":
		return markOnline
	case n.State == proto.StateConnecting, n.State == proto.StateIdle:
		return markConnecting
	default:
		return markOffline
	}
}

// glyph is the mark's character, "" for no mark.
func (k remoteMark) glyph() string {
	switch k {
	case markOnline, markConnecting:
		return "@"
	case markOffline:
		return "x"
	case markNone:
	}

	return ""
}

// style is the mark's color.
func (k remoteMark) style() lipgloss.Style {
	if k == markOnline {
		return styles().online
	}

	return styles().dim
}

// render is the mark in its color.
func (k remoteMark) render() string { return k.style().Render(k.glyph()) }

// nsDesc is what a namespace's row says after its name, the same in every
// list: for a remote one its mark (see remoteMark) and the hostname of the
// machine it lives on, "@ devbox", which its name, being the user's to change,
// may not tell; for the default one, which stands for this machine, that it is
// the current one's; that a local one is shared; how it is doing; and whether
// the menu is in it.
func (m *Model) nsDesc(n proto.Namespace) string {
	parts := hostOf(n)

	if n.Default && !n.IsRemote() {
		parts = append(parts, machineNote)
	}

	if note := nsNote(n); note != "" {
		parts = append(parts, note)
	}

	return strings.TrimSpace(markOf(n).glyph() + " " + strings.Join(m.inIt(n.ID, parts), ", "))
}

// inIt is parts, what the row of namespace ns says, with that the menu is in it
// when it is.
func (m *Model) inIt(ns string, parts []string) []string {
	if ns == m.ns {
		return append(parts, currentHint)
	}

	return parts
}

// hostOf is the hostname of the machine a remote namespace lives on, for its row
// to show (see nsDesc) and a query to find it by (see pickerItem.also), or
// none for a local one.
func hostOf(n proto.Namespace) []string {
	if n.Remote == nil || n.Remote.Host == "" {
		return nil
	}

	return []string{n.Remote.Host}
}

// sharedNote says that a namespace of this machine is shared, machineNote that
// one is this machine's own, and allNote what "*" lists.
const (
	sharedNote  = "shared"
	machineNote = "current machine"
	allNote     = "all sessions"
)

// keywords is what is underlined where it is said (see keywordSpans).
var keywords = []string{currentHint, sharedNote, machineNote, allNote}

// nsNote is what the header says after a namespace's name: that a local one is
// shared, and how it is doing.
func nsNote(n proto.Namespace) string {
	var parts []string

	if n.Shared && !n.IsRemote() {
		parts = append(parts, sharedNote)
	}

	// One that isn't connected because nothing needs it has nothing to say:
	// it connects when picked.
	if n.State != "" && n.State != proto.StateIdle {
		parts = append(parts, n.State)
	}

	return strings.Join(parts, ", ")
}
