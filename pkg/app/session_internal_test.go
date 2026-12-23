package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ysmood/got"
)

// Where `tm session new` starts a session, for what --cwd holds: here a relative
// directory is from where tm runs, on another machine from the home directory
// there.
func TestStartDir(t *testing.T) {
	g := got.T(t)

	const started = "/where/tm/started"

	wd, err := os.Getwd()
	g.E(err)
	home, err := os.UserHomeDir()
	g.E(err)

	for dir, want := range map[string]string{
		"": started, ".": wd, "a/../b/": filepath.Join(wd, "b"), "~": home, "~/a/": filepath.Join(home, "a"),
		// The shell knows other users' homes; to tm it is a name like any other.
		"~else": filepath.Join(wd, "~else"),
	} {
		got, err := startDir(dir, started, false)
		g.E(err)
		g.Desc("%q", dir).Eq(got, want)
	}

	for dir, want := range map[string]string{
		"": "", "/srv/a": "/srv/a", "~": "~", "~/a": "~/a", "a/b": "~/a/b", `C:\a`: `C:\a`,
	} {
		got, err := startDir(dir, started, true)
		g.E(err)
		g.Desc("%q", dir).Eq(got, want)
	}

	_, err = startDir("", "", false)
	g.Has(err.Error(), "the directory tm is run in is gone")
}
