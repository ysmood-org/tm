//go:build !windows

package config_test

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood/got"
)

// shortDir is a new directory whose path leaves room for a socket's, which
// t.TempDir's may not.
func shortDir(g got.G) string {
	dir, err := os.MkdirTemp("/tmp", "tmcfg")
	g.E(err)
	g.Cleanup(func() { _ = os.RemoveAll(dir) })

	return dir
}

// The runtime directory must be a real directory, private to the user: anything
// else could let another user plant the socket tm dials.
func TestCheckRuntime(t *testing.T) {
	g := got.T(t)
	root := shortDir(g)

	fresh := config.Paths{Home: root, Runtime: filepath.Join(root, "fresh")}
	g.E(fresh.CheckRuntime()) // created 0700

	info, err := os.Stat(fresh.Runtime)
	g.E(err)
	g.Eq(info.Mode().Perm(), os.FileMode(0o700))

	open := filepath.Join(root, "open")
	g.E(os.Mkdir(open, 0o700))
	g.E(os.Chmod(open, 0o755))
	g.Err(config.Paths{Home: root, Runtime: open}.CheckRuntime())

	link := filepath.Join(root, "link")
	g.E(os.Symlink(fresh.Runtime, link))
	g.Err(config.Paths{Home: root, Runtime: link}.CheckRuntime())

	file := filepath.Join(root, "file")
	g.E(os.WriteFile(file, nil, 0o600))
	g.Err(config.Paths{Home: root, Runtime: file}.CheckRuntime())
}

// A runtime directory whose path leaves no room for a session's socket is
// refused, saying how long one may be, and one of that length is fine.
func TestCheckRuntimeTooLong(t *testing.T) {
	g := got.T(t)
	root := shortDir(g)

	at := func(length int) config.Paths {
		return config.Paths{Home: root, Runtime: filepath.Join(root, strings.Repeat("x", length-len(root)-1))}
	}

	var most int

	err := at(100).CheckRuntime()
	g.Has(err.Error(), "too long for sockets: set TM_RUNTIME to one of ")
	_, allowed, _ := strings.Cut(err.Error(), "to one of ")
	_, err = fmt.Sscanf(allowed, "%d characters", &most)
	g.E(err)

	g.Err(at(most + 1).CheckRuntime())

	p := at(most)
	g.E(p.CheckRuntime())

	ln, err := net.Listen("unix", p.SockFile("5230bc34-f374-4378-bad2-ecd0538dc769"))
	g.E(err)
	g.E(ln.Close())
}
