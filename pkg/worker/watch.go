package worker

import (
	"bytes"
	"strings"
)

// This file is how a wait reads what a session printed since it began (see
// wait.go), as plain text, a logical line a line.
//
// The session's screen is not a stream: lines scroll off it, and a program
// rewrites what is on it. So a wait marks the row the cursor is on when it
// begins — by a number that names the row however far it scrolls (see
// screen.pushed) — and what was printed since is the rows from that one down:
// those that left the screen, kept as they leave, then those still on it.

// watchCap is how much text of rows that left the screen a watch keeps: the
// oldest of it is dropped past that.
const watchCap = 1 << 20

// watch is one wait's view of the screen. The scrollback's lock guards it.
type watch struct {
	// mark names the row the wait began on, and col the column of the cursor
	// there: what was on that row before it is not text printed since.
	mark int64
	col  int
	// resizes and clears are the screen's counts of them when mark was taken.
	resizes, clears int
	// anew reports that the row the wait began on was cleared with nothing on it
	// kept, so that mark is the first row of what was printed after that.
	anew bool
	// gone is the text of the rows from mark down that have left the screen,
	// and cut that its start was dropped (see watchCap).
	gone []byte
	cut  bool
}

// Watch begins a watch at the cursor: Since then gives what was printed from
// here on. Unwatch ends it.
func (s *scrollback) Watch() *watch {
	s.mu.Lock()
	defer s.mu.Unlock()

	w := &watch{}
	s.remark(w)

	// The main screen's cursor is where the text printed next goes, also for a
	// session inside a full-screen app, whose own cursor is the alt screen's.
	y, x := s.scr.y, s.scr.x
	if s.scr.onAlt {
		y, x = s.scr.altSaved.y, s.scr.altSaved.x
	}

	w.mark += int64(y)
	w.col = x

	s.watches = append(s.watches, w)
	s.scr.tap = s.tapRow

	return w
}

// remark has w begin at the top of the screen as it is now.
func (s *scrollback) remark(w *watch) {
	w.mark, w.col, w.resizes, w.clears = s.scr.pushed, 0, s.scr.resizes, s.scr.clears
}

// afterClear has w begin at the top of the screen when it was cleared since w
// was marked, unless the row w began on left it with text on it, which is kept.
// That row was blank then, below all the text: what is printed after a clear
// may be above it.
func (s *scrollback) afterClear(w *watch) {
	if w.clears == s.scr.clears {
		return
	}

	w.clears = s.scr.clears

	if w.mark >= s.scr.cleared {
		w.mark, w.col, w.anew = s.scr.cleared, 0, true
	}
}

// Unwatch ends watch w.
func (s *scrollback) Unwatch(w *watch) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, c := range s.watches {
		if c == w {
			s.watches = append(s.watches[:i], s.watches[i+1:]...)

			break
		}
	}

	if len(s.watches) == 0 {
		s.scr.tap = nil
	}
}

// tapRow keeps a row leaving the main screen for the watches it is theirs
// to keep: the rows from their mark down. The screen calls it (see
// screen.tap), under the scrollback's lock.
func (s *scrollback) tapRow(n int64, r *row) {
	for _, w := range s.watches {
		s.afterClear(w)

		if n < w.mark {
			continue
		}

		from := 0
		if n == w.mark {
			from = w.col
		}

		w.gone = plainRow(w.gone, r, from)

		if len(w.gone) > watchCap {
			// From a line's start, so what is kept is whole lines.
			drop := len(w.gone) - watchCap/2
			if i := bytes.IndexByte(w.gone[drop:], '\n'); i >= 0 {
				drop += i + 1
			}

			w.gone = append(w.gone[:0], w.gone[drop:]...)
			w.cut = true
		}
	}
}

// Since is what the session printed since watch w began, as plain text: each
// logical line a line, the rows the terminal wrapped joined, and the blanks a
// line ends with left out. alt reports that the session is inside a
// full-screen app, where the text is what that app's screen shows — all of
// it, since such an app paints where it likes. cut reports that the start of
// the text was dropped.
//
// A resize re-wraps the screen's rows, after which the row w began on can't
// be told: w then begins at the top of the screen.
func (s *scrollback) Since(w *watch) (text string, alt, cut bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.since(w)
}

// Answer is what the session printed since watch w began less the line w began
// on, which what was typed then is echoed on. Inside a full-screen app there is
// no such line, nor is there after the screen was cleared with nothing on it.
func (s *scrollback) Answer(w *watch) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	text, alt, _ := s.since(w)
	if !alt && !w.anew {
		_, text, _ = strings.Cut(text, "\n")
	}

	return text
}

// since is Since, with the scrollback's lock held.
func (s *scrollback) since(w *watch) (text string, alt, cut bool) {
	if w.resizes != s.scr.resizes {
		s.remark(w)
	}

	s.afterClear(w)

	if s.scr.onAlt {
		return string(plainRows(nil, s.scr.alt, 0)), true, false
	}

	out := append([]byte(nil), w.gone...)
	from := int(max(w.mark-s.scr.pushed, 0))

	if from < len(s.scr.main) {
		col := 0
		if w.mark >= s.scr.pushed {
			col = w.col
		}

		out = plainRows(out, s.scr.main[from:], col)
	}

	return string(out), false, w.cut
}

// plainRows appends the text of rows g, down to the last with any, to dst.
// The first starts at column col.
func plainRows(dst []byte, g []row, col int) []byte {
	last := lastTextRow(g)

	for y := 0; y <= last; y++ {
		dst = plainRow(dst, &g[y], col)
		col = 0

		// A row that wraps onto one with nothing on it ends its line here.
		if g[y].wrapped && y == last {
			dst = append(dst, '\n')
		}
	}

	return dst
}

// plainRow appends row r's text from column from to dst, and the line end,
// unless the row runs on into the next (see row.wrapped): then its blanks
// are text, where otherwise those it ends with are a terminal's padding.
func plainRow(dst []byte, r *row, from int) []byte {
	end := len(r.cells)

	if !r.wrapped {
		for end > 0 && (r.cells[end-1].text == "" || r.cells[end-1].text == " ") {
			end--
		}
	}

	for i := min(from, end); i < end; i++ {
		switch c := &r.cells[i]; {
		case c.width == 0: // a wide character's right half
		case c.text == "":
			dst = append(dst, ' ')
		default:
			dst = append(dst, c.text...)
		}
	}

	if !r.wrapped {
		dst = append(dst, '\n')
	}

	return dst
}
