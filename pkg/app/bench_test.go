//go:build unix

package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/proto"
)

// These benchmarks run the real binary, server and workers, and time what the
// user waits for. "far" is the same with the session on another machine, which
// is this one too: what a tunnel adds, but for the link's own round trip.

// after waits for want among what the terminal was sent past mark, and looks far
// more often than waitFor does, whose pauses would be most of what is timed. It
// looks at the end alone of a long output.
func (tm *term) after(mark int, want string) {
	tm.Helper()

	for deadline := time.Now().Add(waitTimeout); ; time.Sleep(20 * time.Microsecond) {
		out := tm.out.String()
		if strings.Contains(out[min(len(out), max(mark, len(out)-8<<10)):], want) {
			return
		}

		if time.Now().After(deadline) {
			tm.Logf("never saw %q", want)
			tm.FailNow()
		}
	}
}

// nearAndFar runs bench on session "aaa" of this machine, and of another.
func nearAndFar(b *testing.B, bench func(b *testing.B, e *tmEnv, ns string)) {
	b.Helper()

	b.Run("near", func(b *testing.B) {
		e := setupTM(b)
		e.spawn("aaa")
		bench(b, e, e.ns)
	})

	b.Run("far", func(b *testing.B) {
		there, here, addr := sharedPair(b)
		connect(there, here, addr)
		here.env = append(here.env, config.EnvNamespace+"="+there.ns)
		bench(b, here, there.ns)
	})
}

// How long tm takes to have its menu drawn, from the shell, by how many sessions
// there are.
func BenchmarkOpen(b *testing.B) {
	for _, n := range []int{1, 30} {
		b.Run(fmt.Sprintf("%dsessions", n), func(b *testing.B) {
			e := setupTM(b)

			for i := range n {
				e.spawn(fmt.Sprintf("s%d", i))
			}

			for b.Loop() {
				// Making a terminal takes as long as all the rest.
				b.StopTimer()

				tm := e.start()

				b.StartTimer()

				tm.after(0, "> s")

				b.StopTimer()
				tm.write(keyCtrlC)
				tm.waitExit()
				b.StartTimer()
			}
		})
	}
}

// How long after a key is pressed in the menu what it does is drawn: the cursor
// going down a row and up again, pressed at any point of a frame.
func BenchmarkMenuKey(b *testing.B) {
	e := setupTM(b)
	e.spawn("aaa", "bbb")

	tm := e.start()
	tm.must("bbb")
	tm.quiet()

	for i := 0; b.Loop(); i++ {
		b.StopTimer()
		time.Sleep(time.Duration(i%17) * time.Millisecond)
		b.StartTimer()

		mark := tm.mark()

		if i%2 == 0 {
			tm.write("\x0e") // Ctrl-N
			tm.after(mark, "bbb")
		} else {
			tm.write("\x10") // Ctrl-P
			tm.after(mark, "aaa")
		}
	}
}

// How long after a key is pressed in a session its echo is on the terminal.
func BenchmarkEcho(b *testing.B) {
	nearAndFar(b, func(b *testing.B, e *tmEnv, _ string) {
		b.Helper()

		tm := e.attachRelay("aaa")
		tm.write("cat" + keyEnter)
		tm.quiet()

		// A character, then its erasing, so that the line stays short.
		for i := 0; b.Loop(); i++ {
			mark := tm.mark()

			if i%2 == 0 {
				tm.write("x")
				tm.after(mark, "x")
			} else {
				tm.write("\x7f")
				tm.after(mark, "\b \b")
			}
		}
	})
}

// How long a session takes to be on the screen of a terminal that attaches.
func BenchmarkAttach(b *testing.B) {
	nearAndFar(b, func(b *testing.B, e *tmEnv, ns string) {
		b.Helper()

		c := e.client()

		for b.Loop() {
			t, err := c.Attach(ns, "aaa", proto.Attach{Replay: true, Cols: 80, Rows: 24})
			e.E(err)

			for {
				mt, _, err := t.Read()
				e.E(err)

				if mt == proto.MsgOutput {
					break
				}
			}

			b.StopTimer()

			_ = t.Close()

			b.StartTimer()
		}
	})
}

// How fast a program in a session gets rid of what it prints, with a terminal
// attached: it is not to wait for one that is slower.
func BenchmarkFlood(b *testing.B) {
	const size = 16 << 20

	var log strings.Builder
	for i := 0; log.Len() < size; i++ {
		_, _ = fmt.Fprintf(&log, "2026-01-02 15:04:05 INFO request %d served in %dms\n", i, i%97)
	}

	nearAndFar(b, func(b *testing.B, e *tmEnv, _ string) {
		b.Helper()

		path := filepath.Join(e.shortDir(), "log")
		e.E(os.WriteFile(path, []byte(log.String()), 0o600))

		tm := e.attachRelay("aaa")

		b.SetBytes(int64(log.Len()))

		for i := 0; b.Loop(); i++ {
			mark := tm.mark()
			tm.write(fmt.Sprintf("cat %s; echo END-$((%d+1))%s", path, i, keyEnter))
			tm.after(mark, fmt.Sprintf("END-%d", i+1))
		}
	})
}
