package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/transfer"
	"github.com/ysmood-org/tm/pkg/tui"
)

// copyItem carries out a /copy (see tui.ActionCopy): it copies plan's file or
// folder between this machine and the other one, showing on one line how far
// it is, and leaves what came of it — what was copied, or why not — on that
// line, in the scrollback. Ctrl-C stops the copy; what had arrived is removed.
//
// over is the session the menu was open over, if any. Its screen is still up,
// so the line is drawn below its prompt, as the menu was, and then moved above
// it, where the menu's own notices go (see promptGuard).
func copyItem(api client.API, plan tui.Copy, over string) {
	onLine(over, plan.Name, attach.CopyingNotice, func(line *copyLine) string {
		stat, err := runCopy(api, plan, line)

		return copyNotice(plan, stat, err)
	})
}

// onLine runs what takes a while with the menu out of the way — a /copy, a
// /export-history — on a terminal line of its own: doing says how far it is
// with name while run runs, and what run returns stays on the line.
func onLine(over, name string, doing func(name, progress string) string, run func(*copyLine) string) {
	guard := openMenuOverSession(over)

	width, _, werr := term.GetSize(os.Stdout.Fd())
	if werr != nil || width <= 0 {
		width = 80
	}

	// Said at once: counting what a large folder holds, and reaching the
	// other machine, both come before the first byte.
	line := &copyLine{name: name, width: width, doing: doing, out: os.Stdout}
	line.draw(doing(name, "..."))

	notice := run(line)
	line.end(notice)

	if guard.active {
		// The cursor is on the last of the notice's rows.
		rows := line.wrap(notice)
		guard.restorePrompt(rows, len(rows), line.most)
	} else {
		_, _ = os.Stdout.WriteString("\r\n")
	}
}

// errCopyStopped is a copy the user stopped with Ctrl-C.
var errCopyStopped = errors.New("stopped")

// runCopy copies plan's item, telling line how far it is.
func runCopy(api client.API, plan tui.Copy, line *copyLine) (proto.CopyStat, error) {
	// Ctrl-C stops the copy rather than tm: closing the stream ends it at
	// both ends, and the receiving one removes what had arrived.
	var (
		mu      sync.Mutex
		stream  *proto.Conn
		stopped atomic.Bool
	)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)

	done := make(chan struct{})

	defer func() {
		signal.Stop(sig)
		close(done)
	}()

	go func() {
		select {
		case <-sig:
			stopped.Store(true)

			mu.Lock()
			if stream != nil {
				_ = stream.Close()
			}
			mu.Unlock()
		case <-done:
		}
	}()

	open := func(req proto.CopyReq) (*proto.Conn, proto.CopyStat, error) {
		c, stat, err := api.Copy(req)
		if err != nil {
			return nil, stat, err
		}

		mu.Lock()
		stream = c
		mu.Unlock()

		if stopped.Load() {
			_ = c.Close()
		}

		return c, stat, nil
	}

	stat, err := copyOver(plan, open, line)
	if stopped.Load() {
		err = errCopyStopped
	}

	return stat, err
}

// copyOver copies plan's item over the stream open opens: sent from this
// machine, or received on it.
func copyOver(
	plan tui.Copy, open func(proto.CopyReq) (*proto.Conn, proto.CopyStat, error), line *copyLine,
) (proto.CopyStat, error) {
	if plan.Upload {
		total, err := transfer.Scan(plan.Src)
		if err != nil {
			return proto.CopyStat{}, err
		}

		c, _, err := open(proto.CopyReq{
			NS: plan.NS, Upload: true, Path: plan.Dir, Name: plan.Name, Overwrite: plan.Overwrite,
		})
		if err != nil {
			return proto.CopyStat{}, err
		}

		defer func() { _ = c.Close() }()

		return transfer.Send(c, plan.Src, line.progress(total.Bytes))
	}

	rcv, err := transfer.Prepare(plan.Dir, plan.Name, plan.Overwrite)
	if err != nil {
		return proto.CopyStat{}, err
	}

	c, total, err := open(proto.CopyReq{NS: plan.NS, Path: plan.Src})
	if err != nil {
		return proto.CopyStat{}, err
	}

	defer func() { _ = c.Close() }()

	return rcv.Run(c, line.progress(total.Bytes))
}

// copyNotice is what a copy leaves in the scrollback: what was copied, where
// to and how much of it, or why it wasn't.
func copyNotice(plan tui.Copy, stat proto.CopyStat, err error) string {
	if err != nil {
		return attach.CopyFailedNotice(plan.Name, copyFailure(plan, err))
	}

	return attach.CopiedNotice(plan.Name, copyDetail(plan, stat))
}

// copyFailure is why a copy came to nothing, in words.
func copyFailure(plan tui.Copy, err error) string {
	switch {
	case errors.Is(err, errCopyStopped):
		return "stopped"
	case strings.Contains(err.Error(), "unknown stream kind"):
		// The other machine's tm is from before /copy.
		return "the tm on " + plan.Label + " is too old to copy with: upgrade it"
	}

	return err.Error()
}

// copyDetail is what a copy that went through did: how much went where, and
// what it left out.
func copyDetail(plan tui.Copy, stat proto.CopyStat) string {
	// How much comes first: it is what a glance at the line is for, before a
	// long path or machine name.
	noun := " files, "
	if stat.Files == 1 {
		noun = " file, "
	}

	detail := "(" + strconv.Itoa(stat.Files) + noun + tui.HumanBytes(stat.Bytes) + ") "

	if plan.Upload {
		detail += "to " + plan.Label + ":" + plan.Dir
	} else {
		detail += "from " + plan.Label + " to " + plan.Dir
	}

	if len(stat.Skipped) > 0 {
		detail += ", left out: " + strings.Join(stat.Skipped, ", ")

		if stat.SkippedMore > 0 {
			detail += " and " + strconv.Itoa(stat.SkippedMore) + " more"
		}
	}

	return detail
}

// copyLine is the terminal line a copy draws itself on: how far it is while
// it runs, redrawn in place, and then what came of it. A line longer than the
// terminal is wide — a long name, or a long path — wraps to the rows below.
// An export of a history draws itself the same way (see onLine): doing is
// what the line says while either is under way.
type copyLine struct {
	name  string
	width int
	doing func(name, progress string) string
	// out is the terminal the line is drawn on; with none nothing is drawn,
	// for a copy nobody watches.
	out io.Writer

	mu   sync.Mutex
	last time.Time
	// rows is how many rows the line took when it was last drawn, and most
	// the most it ever took.
	rows, most int
}

// progressEvery is how often a copy under way redraws its line.
const progressEvery = 100 * time.Millisecond

// progress is what a copy of total bytes calls with how many it has done.
func (l *copyLine) progress(total int64) func(done int64) {
	return func(done int64) {
		l.mu.Lock()
		defer l.mu.Unlock()

		if time.Since(l.last) < progressEvery {
			return
		}

		l.last = time.Now()

		text := tui.HumanBytes(done)
		if total > 0 {
			text += " of " + tui.HumanBytes(total) + fmt.Sprintf(" (%d%%)", min(100, done*100/total))
		}

		l.draw(l.doing(l.name, text))
	}
}

// wrap breaks text into the rows it takes on the terminal. The line is
// redrawn in place, and moving it above a prompt counts rows, so the rows are
// broken here, a cell short of the width, rather than left to the terminal,
// whose own wrapping can't be counted on.
func (l *copyLine) wrap(text string) []string {
	return tui.WrapLine(text, l.width-1)
}

// draw redraws the line as text, from the first of the rows it took last
// time.
func (l *copyLine) draw(text string) {
	if l.out == nil {
		return
	}

	var b strings.Builder

	b.WriteString("\r")

	if l.rows > 1 {
		b.WriteString("\x1b[" + strconv.Itoa(l.rows-1) + "A")
	}

	rows := l.wrap(text)
	l.rows = len(rows)
	l.most = max(l.most, l.rows)

	b.WriteString("\x1b[J" + strings.Join(rows, "\r\n"))

	_, _ = io.WriteString(l.out, b.String())
}

// end leaves the line as notice, for good.
func (l *copyLine) end(notice string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.draw(notice)
}

// CopyArgs is what `tm copy` was asked for.
type CopyArgs struct {
	// From is the file or folder to copy and To the directory it goes into.
	// One of the two is on another machine, written <namespace>:<path>.
	From, To string
	// As is what the item is called where it goes, when not what it is called
	// where it comes from, and Replace lets it take the place of what is
	// called that there already.
	As      string
	Replace bool
}

// CopyCommand is `tm copy`: a file or a folder copied to or from the machine
// of a namespace connected from it, as the menu's /copy copies one. How far
// it is shows on stderr, when that is a terminal, and Ctrl-C stops it.
func CopyCommand(o CopyArgs) error {
	fromNS, fromPath, fromFar := farPath(o.From)
	toNS, toPath, toFar := farPath(o.To)

	if fromFar == toFar {
		return usagef("one of the two is on another machine, written <namespace>:<path>: %s, %s", o.From, o.To)
	}

	plan := tui.Copy{Upload: toFar, Name: o.As, Overwrite: o.Replace}
	nsVal := fromNS

	var err error

	if plan.Upload {
		nsVal, plan.Dir = toNS, farAbs(toPath)

		if plan.Src, err = filepath.Abs(o.From); err != nil {
			return err
		}
	} else {
		plan.Src = farAbs(fromPath)

		if plan.Dir, err = filepath.Abs(o.To); err != nil {
			return err
		}
	}

	if plan.Name == "" {
		// Before anything is read: what has no name of its own is a whole home
		// directory, or disk, which is seldom what was meant.
		if plan.Name = lastElem(plan.Src); slices.Contains([]string{"", "~", ".", ".."}, plan.Name) {
			return usagef("%s has no name to be copied under: give it one with --as", o.From)
		}
	}

	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, nsVal)
		if err != nil {
			return err
		}

		if !ns.IsRemote() {
			return usagef("namespace %s is this machine's: a copy goes to or from another", ns.Name)
		}

		if err := reach(c, ns); err != nil {
			return err
		}

		plan.NS, plan.Label = ns.ID, ns.Name

		return copyWatched(c, plan)
	})
}

// copyWatched carries plan out, drawing how far it is on stderr when someone
// can see it there, and leaving what came of it on that line. What a copy
// left out is said whoever watches.
func copyWatched(c *client.Client, plan tui.Copy) error {
	line := &copyLine{name: plan.Name, doing: copyingLine}

	if term.IsTerminal(os.Stderr.Fd()) {
		line.out = os.Stderr

		if line.width, _, _ = term.GetSize(os.Stderr.Fd()); line.width <= 0 {
			line.width = 80
		}

		line.draw(copyingLine(plan.Name, "..."))
	}

	stat, err := runCopy(c, plan, line)
	if err != nil {
		line.end("")

		return errors.New(copyFailure(plan, err))
	}

	done := "copied " + plan.Name + " " + copyDetail(plan, stat)

	switch {
	case line.out != nil:
		line.end(done)

		_, _ = io.WriteString(os.Stderr, "\n")
	case len(stat.Skipped) > 0:
		_, _ = io.WriteString(os.Stderr, done+"\n")
	}

	return nil
}

// copyingLine is the line of a `tm copy` under way.
func copyingLine(name, progress string) string {
	return "copying " + name + " " + progress
}

// farPath takes a side of a copy apart: one on another machine is written
// <namespace>:<path>, as scp writes it, so what comes before the colon holds
// no slash — "./a:b" is a file of this machine — and is no drive letter of
// Windows.
func farPath(arg string) (ns, path string, far bool) {
	ns, path, far = strings.Cut(arg, ":")
	if !far || ns == "" || strings.ContainsAny(ns, `/\`) || (runtime.GOOS == "windows" && len(ns) == 1) {
		return "", arg, false
	}

	return ns, path, true
}

// farAbs is path on the other machine as that machine takes it: absolute, or
// from the home directory there, which is where a path that isn't starts.
func farAbs(path string) string {
	switch {
	case path == "", path == "~":
		return "~"
	case strings.HasPrefix(path, "/"), strings.HasPrefix(path, "~/"), winAbs(path):
		return path
	}

	return "~/" + path
}

// winAbs reports whether path is an absolute path of a Windows machine: one
// that starts at a drive, or at a share.
func winAbs(path string) bool {
	return strings.HasPrefix(path, `\\`) || (len(path) > 2 && path[1] == ':' && (path[2] == '\\' || path[2] == '/'))
}

// lastElem is what the item at path is called, on whichever machine: the
// last element of the path, after either kind of slash.
func lastElem(path string) string {
	path = strings.TrimRight(path, `/\`)

	return path[strings.LastIndexAny(path, `/\`)+1:]
}
