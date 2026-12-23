package naming_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/naming"
	"github.com/ysmood/got"
)

// Inside a git repository the name is still the directory's own, not the
// repository's.
func TestGenerateInGitRepo(t *testing.T) {
	g := got.T(t)
	repo := filepath.Join(t.TempDir(), "group", "myrepo")
	g.E(os.MkdirAll(filepath.Join(repo, ".git"), 0o700))
	deep := filepath.Join(repo, "pkg", "deep")
	g.E(os.MkdirAll(deep, 0o700))

	g.Eq(naming.Generate(deep, time.Unix(0, 0)), "pkg/deep")
	g.Eq(naming.Generate(repo, time.Unix(0, 0)), "group/myrepo")
}

func TestGenerateFromCwd(t *testing.T) {
	g := got.T(t)
	dir := filepath.Join(t.TempDir(), "group", "project-x")
	g.E(os.MkdirAll(dir, 0o700))

	g.Eq(naming.Generate(dir, time.Unix(0, 0)), "group/project-x")
}

func TestGenerateFromTime(t *testing.T) {
	g := got.T(t)
	when := time.Date(2026, 6, 29, 1, 2, 3, 0, time.UTC)
	g.Eq(naming.Generate("", when), "2026-06-29-010203")
}

// A directory near the root, one written with a slash at its end, and one of any
// characters each give a name; the root has none to give.
func TestGenerateOddPaths(t *testing.T) {
	g := got.T(t)
	when := time.Date(2026, 6, 29, 1, 2, 3, 0, time.UTC)

	for cwd, want := range map[string]string{
		"/srv": "srv", "/srv/": "srv", "/srv/app/": "srv/app", "/srv/app//": "srv/app", "/srv/x/../app": "srv/app",
		"/a//b": "a/b", "/my work/é かな": "my work/é かな",
		"/srv/.config": "srv/.config", "/srv/a\nb\t": "srv/a b ", "/": "2026-06-29-010203", ".": "2026-06-29-010203",
	} {
		g.Desc("%q", cwd).Eq(naming.Generate(filepath.FromSlash(cwd), when), filepath.FromSlash(want))
	}
}

func TestUnique(t *testing.T) {
	g := got.T(t)
	taken := map[string]bool{"web": true, "web-2": true}

	g.Eq(naming.Unique("web", taken), "web-3")
	g.Eq(naming.Unique("api", taken), "api")

	// The first number free is taken, and a name that ends in one is a name.
	g.Eq(naming.Unique("web", map[string]bool{"web": true, "web-3": true}), "web-2")
	g.Eq(naming.Unique("web-2", taken), "web-2-2")
}
