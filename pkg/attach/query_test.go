//go:build unix

package attach

import (
	"strings"
	"testing"

	"github.com/ysmood/got"
)

// The queries a terminal would print are taken out of the output, however the
// chunks split them, and everything else reaches it as it was.
func TestModeQueriesStrip(t *testing.T) {
	g := got.T(t)

	check := func(want string, chunks ...string) {
		g.Helper()

		q := &modeQueries{drop: true}

		var out strings.Builder
		for _, c := range chunks {
			_, _ = out.Write(q.strip([]byte(c)))
		}

		g.Eq(out.String(), want)
	}

	// What lazygit starts with: of its queries, only the ones for a mode go.
	check("\x1b[18t\x1b[?u\x1b[?4m\x1b[>q\x1b[c\x1b[?1049h",
		"\x1b[18t\x1b[?2048$p\x1b[?1000$p\x1b[?1006$p\x1b[?9001$p\x1b[?u\x1b[?4m\x1b[>q\x1b[c\x1b[?1049h")

	check("ab", "a\x1b[4$pb") // an ANSI mode's, without the "?"
	check("plain $p text", "plain $p text")
	check("\x1b[1;1;2;2$z\x1b[!p", "\x1b[1;1;2;2$z\x1b[!p") // neither is a query
	check("\x1b\x1b[31mred", "\x1b\x1b[31mred")

	// Split anywhere, a query goes and another sequence stays whole.
	for _, seq := range []struct{ in, out string }{{"\x1b[?2048$p", ""}, {"\x1b[?2004h", "\x1b[?2004h"}} {
		for i := range len(seq.in) {
			check("a"+seq.out+"b", "a"+seq.in[:i], seq.in[i:]+"b")
		}

		check("a"+seq.out+"b", append(append([]string{"a"}, strings.Split(seq.in, "")...), "b")...)
	}

	// What can't be a query is not held back for long.
	long := "\x1b[" + strings.Repeat("1", 2*maxHeldQuery)
	check(long, long)
}

// A terminal that answers the queries, or ignores them, gets them.
func TestModeQueriesForwarded(t *testing.T) {
	g := got.T(t)

	const query = "a\x1b[?2048$pb\x1b[?20"

	g.Eq(string((&modeQueries{}).strip([]byte(query))), query)
}

// What is held of one stream's end is not put before the next one's output.
func TestModeQueriesReset(t *testing.T) {
	g := got.T(t)

	q := &modeQueries{drop: true}
	g.Eq(string(q.strip([]byte("a\x1b[?20"))), "a")
	q.reset()
	g.Eq(string(q.strip([]byte("b"))), "b")
}
