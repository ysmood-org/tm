package attach

import (
	"bytes"
	"os"
)

// printsModeQueries reports whether the terminal tm runs in prints the mode
// queries it doesn't know (see modeQueries): macOS's Terminal.app does.
//
// Programs that send the queries know to spare it them, by its TERM_PROGRAM,
// but a session's says tm (see the worker's environment), and rightly: any
// terminal may attach to the session later. Only the relay knows the one it
// writes to.
func printsModeQueries() bool { return os.Getenv("TERM_PROGRAM") == "Apple_Terminal" }

// modeQueries takes out of a session's output the queries asking the terminal
// whether it knows a mode (DECRQM: "\x1b[?2048$p"), for a terminal that prints
// their last character instead of ignoring them: lazygit, which asks about four
// as it starts, before it enters the alternate screen, left a "pppp" at the
// prompt. The program is left without an answer, as by any terminal that
// doesn't know the query.
//
// The zero value takes out nothing.
type modeQueries struct {
	drop bool
	// held is the end of the output so far when it may be the start of a query
	// the next chunk completes. It is kept from the terminal until then, which
	// shows nothing for an unfinished sequence anyway.
	held []byte
	// joined and kept are scratch, reused across chunks: held with the chunk
	// after it, and the output without its queries.
	joined, kept []byte
}

// strip returns p without its queries. The result is valid until the next call.
func (q *modeQueries) strip(p []byte) []byte {
	if !q.drop {
		return p
	}

	if len(q.held) > 0 {
		q.joined = append(append(q.joined[:0], q.held...), p...)
		q.held = q.held[:0]
		p = q.joined
	}

	q.kept = q.kept[:0]

	for {
		i := bytes.IndexByte(p, 0x1b)
		if i < 0 {
			return append(q.kept, p...)
		}

		q.kept = append(q.kept, p[:i]...)
		p = p[i:]

		n, query := scanModeQuery(p)
		if !query && n == len(p) && n <= maxHeldQuery {
			q.held = append(q.held, p...)

			return q.kept
		}

		if !query {
			q.kept = append(q.kept, p[:n]...)
		}

		p = p[n:]
	}
}

// reset forgets what is held: the stream it was the end of is over.
func (q *modeQueries) reset() { q.held = q.held[:0] }

// maxHeldQuery bounds what is held for the next chunk. A query is far shorter.
const maxHeldQuery = 64

// scanModeQuery reads the mode query p starts with, p[0] being ESC: an optional
// "?", the mode's number, "$" and "p". It returns how many bytes of p belong to
// one, and whether that is all of it; the whole of p, and false, means it may
// go on in the next chunk.
func scanModeQuery(p []byte) (n int, query bool) {
	n = 1

	if n < len(p) && p[n] == '[' {
		n++
	} else {
		return n, false
	}

	if n < len(p) && p[n] == '?' {
		n++
	}

	for n < len(p) && p[n] >= '0' && p[n] <= '9' {
		n++
	}

	if n < len(p) && p[n] == '$' {
		n++
	} else {
		return n, false
	}

	if n < len(p) && p[n] == 'p' {
		return n + 1, true
	}

	return n, false
}
