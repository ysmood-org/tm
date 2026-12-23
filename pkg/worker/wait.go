package worker

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/ysmood-org/tm/pkg/proc"
	"github.com/ysmood-org/tm/pkg/proto"
)

// This file is the waiting a drive does once it has typed (see proto.Drive):
// for the session to print something, to go quiet, or to have its command
// over. The worker waits, since it has the screen: it sees every chunk the
// session prints, so nothing is missed between two looks.

const (
	// waitTick is how often a wait looks: at the text when the session printed
	// since the last look, and at the clock. A flood of output so costs a
	// render a tick, not one a chunk.
	waitTick = 20 * time.Millisecond
	// doneQuiet is how long a session must print nothing, its shell having its
	// terminal back all the while, before its command counts as over: the time
	// a shell takes to start what was typed, and to print its prompt after it.
	doneQuiet = 200 * time.Millisecond
)

// wait is what one drive waits for.
type wait struct {
	pattern *regexp.Regexp
	idle    time.Duration
	done    bool

	// view is the wait's view of the screen, from where it began (see
	// watch.go).
	view *watch

	// chunks counts the chunks the session printed since the wait began, and
	// last is when the latest came. w.mu guards both.
	chunks int
	last   time.Time

	// back is when the shell got its terminal back, as last seen, or when the
	// wait began (see over).
	back time.Time
}

// errNoForeground refuses a wait for a command to be over where there is no
// telling: a wait that could never end is worse than none.
var errNoForeground = errors.New(
	"can't tell when a command is over here: wait for what it prints (--for), or for it to go quiet (--idle)")

// newWait is the wait d asks for, nil when it waits for nothing.
func (w *Worker) newWait(d proto.Drive) (*wait, error) {
	if !d.Waits() {
		return nil, nil //nolint:nilnil // no wait is not an error
	}

	wt := &wait{idle: d.Idle, done: d.Done}

	if d.For != "" {
		re, err := proto.Pattern(d.For)
		if err != nil {
			return nil, errors.New("not a regular expression: " + err.Error())
		}

		wt.pattern = re
	}

	if d.Done && proc.Foreground(w.pty.PID()) <= 0 {
		return nil, errNoForeground
	}

	return wt, nil
}

// watch has wt see what the session prints from now on.
func (w *Worker) watch(wt *wait) {
	w.mu.Lock()
	defer w.mu.Unlock()

	wt.view = w.sb.Watch()
	wt.last = time.Now()
	w.waits = append(w.waits, wt)
}

// unwatch ends what watch began.
func (w *Worker) unwatch(wt *wait) {
	w.mu.Lock()
	defer w.mu.Unlock()

	for i, c := range w.waits {
		if c == wt {
			w.waits = append(w.waits[:i], w.waits[i+1:]...)

			break
		}
	}

	w.sb.Unwatch(wt.view)
}

// printed tells the waits the session printed a chunk. ptyLoop calls it, with
// w.mu held.
func (w *Worker) printed(now time.Time) {
	for _, wt := range w.waits {
		wt.chunks++
		wt.last = now
	}
}

// await waits for what wt waits for, until deadline, and reports what came of
// it. typed says the drive typed something first: quiet and done then count
// from when it was typed, and the line it was typed on is not matched.
func (w *Worker) await(wt *wait, typed bool, deadline <-chan time.Time) proto.Driven {
	w.mu.Lock()
	wt.last = time.Now()
	wt.back = wt.last
	w.mu.Unlock()

	tick := time.NewTicker(waitTick)
	defer tick.Stop()

	seen := 0

	for {
		select {
		case <-w.done:
			return wt.result(w, proto.DriveExited)
		case <-deadline:
			return wt.result(w, proto.DriveTimeout)
		case now := <-tick.C:
			w.mu.Lock()
			chunks, quiet := wt.chunks, now.Sub(wt.last)
			w.mu.Unlock()

			// Only what was printed since the wait began can match, so there
			// is nothing to look at until something was.
			if wt.pattern != nil && chunks != seen {
				seen = chunks

				if wt.matches(w, typed) {
					return wt.result(w, proto.DriveMatched)
				}
			}

			if wt.idle > 0 && quiet >= wt.idle {
				return wt.result(w, proto.DriveQuiet)
			}

			if wt.done && wt.over(proc.Foreground(w.pty.PID()) == w.pty.PID(), quiet, time.Now()) {
				return wt.result(w, proto.DriveDone)
			}
		}
	}
}

// over reports whether the command waited for is over at now, when the session
// has printed nothing for quiet: whether the shell has had its terminal, as has
// says it does now, for doneQuiet with nothing printed. Both count: a command
// may have printed nothing for long by the time the shell has its terminal back,
// which says nothing of the prompt that is to come.
func (wt *wait) over(has bool, quiet time.Duration, now time.Time) bool {
	if !has {
		wt.back = now

		return false
	}

	return min(quiet, now.Sub(wt.back)) >= doneQuiet
}

// matches reports whether what the session printed since wt began matches
// its pattern. After something was typed, the line it was typed on is left
// out: it holds the echo of what was typed, which the pattern is no doubt
// in — `echo done` is typed to wait for "done". Inside a full-screen app
// there is no such line, and the whole screen is matched.
func (wt *wait) matches(w *Worker, typed bool) bool {
	if typed {
		return wt.pattern.MatchString(w.sb.Answer(wt.view))
	}

	text, _, _ := w.sb.Since(wt.view)

	return wt.pattern.MatchString(text)
}

// result is what a drive that ends with outcome reports: with a wait, the
// text the session printed since it began, or the end of it.
func (wt *wait) result(w *Worker, outcome string) proto.Driven {
	out := proto.Driven{Outcome: outcome}

	if wt == nil || wt.view == nil {
		return out
	}

	out.Text, _, out.Cut = w.sb.Since(wt.view)

	if len(out.Text) > proto.MaxDrivenText {
		// From a line's start.
		tail := out.Text[len(out.Text)-proto.MaxDrivenText:]
		if i := strings.IndexByte(tail, '\n'); i >= 0 {
			tail = tail[i+1:]
		}

		out.Text, out.Cut = tail, true
	}

	return out
}
