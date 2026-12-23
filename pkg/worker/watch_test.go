package worker

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysmood/got"
)

// watched is a scrollback of a cols x rows screen that printed before, with a
// watch begun where that left the cursor.
func watched(t *testing.T, cols, rows int, before string) (got.G, *scrollback, *watch) {
	g := got.T(t)

	sb, err := newScrollback(filepath.Join(t.TempDir(), "std.log"), cols, rows)
	g.E(err)
	g.Cleanup(func() { _ = sb.Close() })

	sb.Write([]byte(before))

	return g, sb, sb.Watch()
}

// since is the text sb printed since w began.
func since(sb *scrollback, w *watch) string {
	text, _, _ := sb.Since(w)

	return text
}

// What was printed since a watch began is the rows from the cursor's on: not
// what was above it, nor what was before it on its row, however far it all
// scrolls.
func TestWatchSince(t *testing.T) {
	g, sb, w := watched(t, 20, 4, "old one\r\nold two\r\n$ ")

	g.Eq(since(sb, w), "\n")

	sb.Write([]byte("echo hi\r\n$ "))
	g.Eq(since(sb, w), "echo hi\n$\n")

	// Far past the screen's height: the rows that left it are kept.
	var want strings.Builder

	want.WriteString("echo hi\n$ seq\n")
	sb.Write([]byte("seq\r\n"))

	for i := range 50 {
		line := "line " + string(rune('a'+i%26))
		sb.Write([]byte(line + "\r\n"))
		want.WriteString(line + "\n")
	}

	sb.Write([]byte("$ "))
	g.Eq(since(sb, w), want.String()+"$\n")

	// A clear keeps the screen as history, and the watch has it.
	sb.Write([]byte("\x1b[H\x1b[2Jafter"))
	g.Eq(since(sb, w), want.String()+"$\nafter\n")

	// Another watch begins at the cursor as it is now.
	w2 := sb.Watch()
	sb.Write([]byte(" more\r\nnext"))
	g.Eq(since(sb, w2), " more\nnext\n")

	sb.Unwatch(w)
	sb.Unwatch(w2)
	g.Nil(sb.scr.tap)
}

// Programs that run on, tsc --watch for one, clear the screen each time they
// print: by a reset of the terminal, or an erase of all of it. What they print
// then is seen, from the top row on, also when the cursor was far below the last
// text as the watch began; and so are the rows that scroll off after that.
func TestWatchAcrossClears(t *testing.T) {
	for _, clr := range []string{"\x1bc", "\x1b[H\x1b[2J", "\x1b[2J\x1b[3J\x1b[H", "\x1b[H\x1b[J"} {
		g, sb, w := watched(t, 20, 6, "$ ")

		sb.Write([]byte("tsc\r\nbuilding" + clr + "one\r\n"))
		g.Desc("%q", clr).Eq(since(sb, w), "tsc\nbuilding\none\n")
		g.Desc("%q", clr).Eq(sb.Answer(w), "building\none\n")

		sb.Write([]byte(clr + "two\r\n"))
		g.Desc("%q", clr).Eq(since(sb, w), "tsc\nbuilding\none\ntwo\n")
		sb.Unwatch(w)

		// Begun with the cursor two blank rows below what it printed.
		sb.Write([]byte("0 errors\r\n\r\n\r\n"))
		w = sb.Watch()
		sb.Write([]byte(clr + "1 error\r\nin a.ts\r\n"))
		g.Desc("%q", clr).Eq(since(sb, w), "1 error\nin a.ts\n")
		// Nothing was typed on the first row of that.
		g.Desc("%q", clr).Eq(sb.Answer(w), "1 error\nin a.ts\n")

		sb.Write([]byte("b\r\nc\r\nd\r\ne\r\nf\r\ng"))
		g.Desc("%q", clr).Eq(since(sb, w), "1 error\nin a.ts\nb\nc\nd\ne\nf\ng\n")
		sb.Unwatch(w)

		// A resize after a reset is one like any other. The first line is what was
		// left of the row it began on, behind the g: nothing.
		w = sb.Watch()
		sb.Write([]byte(clr))
		sb.Resize(30, 6)
		sb.Write([]byte("resized"))
		g.Desc("%q", clr).Eq(since(sb, w), "\nresized\n")
		sb.Unwatch(w)
	}
}

// A line the terminal wrapped is one line, on the screen and once it left it.
func TestWatchJoinsWrappedRows(t *testing.T) {
	g, sb, w := watched(t, 10, 3, "$ ")

	sb.Write([]byte("0123456789abcdef BUILD OK\r\n"))
	g.Eq(since(sb, w), "0123456789abcdef BUILD OK\n")

	sb.Write([]byte("x\r\ny\r\nz\r\n"))
	g.Eq(since(sb, w), "0123456789abcdef BUILD OK\nx\ny\nz\n")
}

// Inside a full-screen app the text is that app's screen; back out of it, the
// watch is where it was.
func TestWatchAltScreen(t *testing.T) {
	g, sb, w := watched(t, 20, 4, "$ ")

	sb.Write([]byte("top\r\n\x1b[?1049h\x1b[H\x1b[2JLoad: 0.10\r\nStatus: ready"))

	text, alt, _ := sb.Since(w)
	g.True(alt)
	g.Eq(text, "Load: 0.10\nStatus: ready\n")

	sb.Write([]byte("\x1b[?1049l$ "))

	text, alt, _ = sb.Since(w)
	g.False(alt)
	g.Eq(text, "top\n$\n")

	// One begun inside the app is at the main screen's cursor once out of it.
	sb.Write([]byte("vi\r\n\x1b[?1049h\x1b[H\x1b[2Jfile"))
	w2 := sb.Watch()
	sb.Write([]byte("\x1b[?1049lsaved\r\n$ "))
	g.Eq(since(sb, w2), "saved\n$\n")
}

// A resize re-wraps the rows, so the row a watch began on can't be told: it
// begins at the top of the screen then, and loses nothing printed since.
func TestWatchResize(t *testing.T) {
	g, sb, w := watched(t, 20, 4, "old\r\n$ ")

	sb.Write([]byte("new one\r\n"))
	sb.Resize(10, 4)
	sb.Write([]byte("new two\r\n"))

	g.Eq(since(sb, w), "old\n$ new one\nnew two\n")
}

// What left the screen is kept only so far back: the oldest is dropped, from a
// line's start, and the watch says so.
func TestWatchCap(t *testing.T) {
	g, sb, w := watched(t, 80, 4, "$ ")

	line := strings.Repeat("x", 70) + "\r\n"
	for range watchCap/70 + 100 {
		sb.Write([]byte(line))
	}

	text, _, cut := sb.Since(w)
	g.True(cut)
	g.Lt(len(text), watchCap+1000)
	g.True(strings.HasPrefix(text, strings.Repeat("x", 70)+"\n"))
}
