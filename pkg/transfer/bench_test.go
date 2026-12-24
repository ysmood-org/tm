//go:build unix

package transfer_test

import (
	"crypto/rand"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/ysmood/got"
)

// How fast a file, and a folder of many small ones, are copied, but for the link
// between.
func BenchmarkCopy(b *testing.B) {
	for _, c := range []struct {
		name        string
		files, size int
	}{{"one64MiB", 1, 64 << 20}, {"1000of4KiB", 1000, 4 << 10}} {
		b.Run(c.name, func(b *testing.B) {
			g := got.T(b)
			src := filepath.Join(b.TempDir(), proj)
			data := make([]byte, c.size)
			_, _ = rand.Read(data)

			for i := range c.files {
				write(g, filepath.Join(src, fmt.Sprintf("d%d", i%20), fmt.Sprintf("f%d", i)), data, 0o644)
			}

			b.SetBytes(int64(c.files * c.size))

			dst := b.TempDir()

			for b.Loop() {
				o := copyTo(g, src, dst, out, true)
				g.E(o.err)
				g.E(o.sendErr)
			}
		})
	}
}
