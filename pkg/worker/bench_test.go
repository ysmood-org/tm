package worker

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ysmood/got"
)

// outputs is what programs print, by kind: about 64 KiB of each.
func outputs() map[string][]byte {
	repeat := func(line func(i int) string) []byte {
		var b strings.Builder
		for i := 0; b.Len() < 64<<10; i++ {
			b.WriteString(line(i))
		}

		return []byte(b.String())
	}

	return map[string][]byte{
		"log": repeat(func(i int) string {
			return fmt.Sprintf("2026-01-02 15:04:05 INFO request %d served in %dms\r\n", i, i%97)
		}),
		"colors": repeat(func(i int) string {
			return fmt.Sprintf("\x1b[1;32mok\x1b[0m \x1b[38;5;%dmpkg/%d\x1b[0m \x1b[2m0.%ds\x1b[0m\r\n", i%256, i, i%1000)
		}),
		// A full-screen program that draws all of its screen each time.
		"redraw": repeat(func(i int) string {
			return fmt.Sprintf("\x1b[%d;1H\x1b[K\x1b[7m%4d\x1b[0m %s", i%40+1, i, strings.Repeat("=", i%100))
		}),
		"wide": repeat(func(i int) string {
			return fmt.Sprintf("%d ターミナルノガメンニデルモジ \U0001F680\r\n", i)
		}),
		// One line with no end: what a minified file or base64 looks like.
		"oneline": repeat(func(int) string { return "abcdefghijklmnopqrstuvwxyz0123456789" }),
	}
}

// How fast a session takes what its program prints: the program waits for it
// when it prints faster.
func BenchmarkScrollbackWrite(b *testing.B) {
	all := outputs()

	for _, name := range slices.Sorted(maps.Keys(all)) {
		b.Run(name, func(b *testing.B) {
			out := all[name]

			s, err := newScrollback(filepath.Join(b.TempDir(), "log"), 120, 40)
			got.T(b).E(err)

			defer func() { _ = s.Close() }()

			b.SetBytes(int64(len(out)))

			for b.Loop() {
				s.Write(out)
			}
		})
	}
}

// How long the screen takes to be painted, for each terminal that attaches, and
// each that fell behind.
func BenchmarkScreenPaint(b *testing.B) {
	for _, size := range [][2]int{{80, 24}, {240, 70}} {
		b.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(b *testing.B) {
			s := newScreen(size[0], size[1])
			s.write(outputs()["colors"])

			for b.Loop() {
				s.paint()
			}
		})
	}
}

// How long a terminal that is resized holds up the session, which wraps its
// lines anew.
func BenchmarkScreenResize(b *testing.B) {
	s := newScreen(120, 40)
	s.write(outputs()["colors"])

	for i := 0; b.Loop(); i++ {
		s.resize(120-i%2*40, 40)
	}
}

// How long one look of a `tm session wait` for a text takes, which is one every
// waitTick while the session prints, by how much it printed since the wait began.
func BenchmarkWaitLook(b *testing.B) {
	pattern := regexp.MustCompile(`build (succeeded|failed)`)

	for _, kib := range []int{1, 64, 1024} {
		b.Run(fmt.Sprintf("%dKiB", kib), func(b *testing.B) {
			s, err := newScrollback(filepath.Join(b.TempDir(), "log"), 120, 40)
			got.T(b).E(err)

			defer func() { _ = s.Close() }()

			w := s.Watch()
			log := outputs()["log"]

			for n := 0; n < kib<<10; n += 1 << 10 {
				s.Write(log[n%(32<<10):][:1<<10])
			}

			for b.Loop() {
				if pattern.MatchString(s.Answer(w)) {
					b.Fatal("nothing of the kind was printed")
				}
			}
		})
	}
}
